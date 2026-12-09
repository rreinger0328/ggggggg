package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tyler-smith/go-bip39"

	"mnemonic-scanner/internal/notifier"
	"mnemonic-scanner/internal/scanner"
	"mnemonic-scanner/internal/state"
)

// stageOcr writes fake `tesseract` and `heif-convert` executables into a temp
// dir, puts them first on PATH, and makes them report the given text.
//
// The fakes mirror the real CLIs' observable behaviour: tesseract prints the
// recognised text to stdout, heif-convert writes a decodable image at argv[3].
// On Windows exec.LookPath needs a .bat/.exe, so the shims are .bat files there.
func stageOcr(t *testing.T, text string) {
	t.Helper()
	dir := t.TempDir()

	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01" +
		"\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\nIDATx\x9cc\x00\x01" +
		"\x00\x00\x05\x00\x01\r\n-\xb4\x00\x00\x00\x00IEND\xaeB`\x82"

	// Emit the OCR text as one line per fragment. `echo` is present on both
	// platforms and avoids quoting gymnastics with sh -c.
	var echo strings.Builder
	for _, line := range strings.Split(text, "\n") {
		echo.WriteString("echo " + line + "\n")
	}

	if runtime.GOOS == "windows" {
		writeBytes(t, filepath.Join(dir, "tesseract.bat"), []byte("@echo off\r\n"+strings.ReplaceAll(echo.String(), "\n", "\r\n")))
		writeBytes(t, filepath.Join(dir, "src.png"), []byte(png))
		// Real usage: heif-convert -q 95 <src> <out>. Shift twice to reach
		// the output path regardless of flags before the source.
		writeBytes(t, filepath.Join(dir, "heif-convert.bat"), []byte(
			"@echo off\r\n"+
				"shift\r\n"+
				"shift\r\n"+
				"shift\r\n"+
				"copy /y \""+filepath.Join(dir, "src.png")+"\" \"%~1\" >NUL\r\n"))
	} else {
		writeBytes(t, filepath.Join(dir, "tesseract"), []byte("#!/bin/sh\n"+echo.String()))
		writeBytes(t, filepath.Join(dir, "src.png"), []byte(png))
		writeBytes(t, filepath.Join(dir, "heif-convert"), []byte(
			"#!/bin/sh\ncp "+filepath.Join(dir, "src.png")+" \"$4\"\n"))
	}

	sep := string(os.PathListSeparator)
	t.Setenv("PATH", dir+sep+os.Getenv("PATH"))
}

func writeBytes(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.WriteFile(path, body, 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// failHeif swaps in a heif-convert that always exits non-zero, keeping the
// tesseract shim from stageOcr reachable.
func failHeif(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		writeBytes(t, filepath.Join(dir, "heif-convert.bat"), []byte("@echo off\r\nexit /b 1\r\n"))
	} else {
		writeBytes(t, filepath.Join(dir, "heif-convert"), []byte("#!/bin/sh\nexit 1\n"))
	}
	sep := string(os.PathListSeparator)
	t.Setenv("PATH", dir+sep+os.Getenv("PATH"))
}

func newPhrase(t *testing.T) string {
	t.Helper()
	entropy, err := bip39.NewEntropy(128)
	if err != nil {
		t.Fatal(err)
	}
	m, err := bip39.NewMnemonic(entropy)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestCycleEndToEnd drives one scan cycle against a fake Telegram server and
// asserts the exact message shape the operator asked for: filename plus the
// complete mnemonic, no photo.
func TestCycleEndToEnd(t *testing.T) {
	phrase := newPhrase(t)
	stageOcr(t, "some wallpaper text\n"+phrase+"\n")

	root := t.TempDir()
	pic := filepath.Join(root, "IMG_0001.HEIC")
	writeBytes(t, pic, []byte("not really heic; heif-convert is faked"))

	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		got.Store(r.PostFormValue("text"))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	defer srv.Close()

	st, err := state.Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}

	tg := notifier.New("test-token", "42")
	tg.BaseURL = srv.URL
	tg.MinGap = 0 // no real chat behind this server, no need to wait

	eng := &Engine{
		cfg: config{
			dir:         root,
			concurrency: 1,
		},
		conv: scanner.NewConverter(),
		ocr:  scanner.NewTesseract(),
		st:   st,
		tg:   tg,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	stats, err := eng.Cycle(ctx)
	if err != nil {
		t.Fatalf("cycle: %v", err)
	}
	// The stubbed tesseract returns the same phrase for every OCR pass, so the
	// pipeline legitimately reports the phrase once per pass. What matters is
	// that it is found and pushed, not that the count is exactly one.
	if stats.Scanned != 1 || stats.Hits < 1 {
		t.Fatalf("stats = %+v, want 1 scanned and >=1 hit", stats)
	}
	if stats.Errors != 0 {
		t.Fatalf("unexpected errors: %+v", stats)
	}

	msg, _ := got.Load().(string)
	if msg == "" {
		t.Fatal("no message pushed")
	}
	if !strings.Contains(msg, "IMG_0001.HEIC") {
		t.Fatalf("message missing filename:\n%s", msg)
	}
	if !strings.Contains(msg, phrase) {
		t.Fatalf("message missing full mnemonic:\n%s", msg)
	}
	if !strings.Contains(msg, "词数: 12") {
		t.Fatalf("message missing word count:\n%s", msg)
	}

	// Second poll must not rescan: the fingerprint is unchanged.
	stats, err = eng.Cycle(ctx)
	if err != nil {
		t.Fatalf("second cycle: %v", err)
	}
	if stats.Scanned != 0 || stats.Skipped != 1 {
		t.Fatalf("second cycle rescanned: %+v", stats)
	}
}

// A rewritten file must be picked up again.
func TestCyclePicksUpRewrittenFile(t *testing.T) {
	phrase := newPhrase(t)
	stageOcr(t, phrase+"\n")

	root := t.TempDir()
	pic := filepath.Join(root, "IMG_0002.jpg")
	writeBytes(t, pic, []byte("first"))

	st, _ := state.Load(filepath.Join(t.TempDir(), "state.json"))
	eng := &Engine{
		cfg:  config{dir: root, concurrency: 1},
		conv: scanner.NewConverter(),
		ocr:  scanner.NewTesseract(),
		st:   st,
	}
	ctx := context.Background()

	if s, _ := eng.Cycle(ctx); s.Scanned != 1 {
		t.Fatalf("first cycle: %+v", s)
	}

	// Same path, new content and a newer mtime.
	writeBytes(t, pic, []byte("second content, longer"))
	future := time.Now().Add(2 * time.Second)
	os.Chtimes(pic, future, future)

	if s, _ := eng.Cycle(ctx); s.Scanned != 1 {
		t.Fatalf("rewritten file was skipped: %+v", s)
	}
}

// A failing OCR backend must not mark the file as done: it retries next poll.
func TestCycleDoesNotMarkOnError(t *testing.T) {
	stageOcr(t, "irrelevant")
	failHeif(t)

	root := t.TempDir()
	writeBytes(t, filepath.Join(root, "broken.heic"), []byte("x"))

	st, _ := state.Load(filepath.Join(t.TempDir(), "state.json"))
	eng := &Engine{
		cfg:  config{dir: root, concurrency: 1},
		conv: scanner.NewConverter(),
		ocr:  scanner.NewTesseract(),
		st:   st,
	}
	ctx := context.Background()

	s, err := eng.Cycle(ctx)
	if err != nil {
		t.Fatalf("cycle: %v", err)
	}
	if s.Errors != 1 {
		t.Fatalf("want 1 error, got %+v", s)
	}
	if st.Len() != 0 {
		t.Fatalf("errored file was marked done")
	}
}

func TestBuildMessage(t *testing.T) {
	f := scanner.File{Path: "/pics/a/IMG_1.heic", Name: "IMG_1.heic"}
	h := scanner.Hit{Words: strings.Fields("abandon ability able about above absent absorb abstract absurd abuse access accident"), Count: 12}

	msg := buildMessage(f, h)

	if !strings.HasPrefix(msg, "助记词命中\n") {
		t.Fatalf("bad header:\n%s", msg)
	}
	for _, want := range []string{"文件: IMG_1.heic", "路径: /pics/a/IMG_1.heic", "词数: 12", "词组: abandon ability"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in:\n%s", want, msg)
		}
	}
}

// The state file the cycle writes must be valid JSON with the fingerprint.
func TestCyclePersistsState(t *testing.T) {
	stageOcr(t, "nothing here")
	root := t.TempDir()
	writeBytes(t, filepath.Join(root, "plain.jpg"), []byte("data"))

	statePath := filepath.Join(t.TempDir(), "state.json")
	st, _ := state.Load(statePath)
	eng := &Engine{
		cfg:  config{dir: root, concurrency: 1},
		conv: scanner.NewConverter(),
		ocr:  scanner.NewTesseract(),
		st:   st,
	}
	if _, err := eng.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("state not written: %v", err)
	}
	var doc struct {
		Files map[string]struct {
			MTime int64 `json:"mtime"`
			Size  int64 `json:"size"`
		} `json:"files"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("state not valid json: %v", err)
	}
	if len(doc.Files) != 1 {
		t.Fatalf("want 1 entry, got %d", len(doc.Files))
	}
}
