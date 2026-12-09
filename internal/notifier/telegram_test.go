package notifier

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSendPostsFormFields(t *testing.T) {
	var path, chat, text string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		r.ParseForm()
		chat = r.PostFormValue("chat_id")
		text = r.PostFormValue("text")
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tg := New("TOKEN123", "-100200")
	tg.BaseURL = srv.URL
	tg.MinGap = 0

	if err := tg.Send(context.Background(), "hello 助记词"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if path != "/botTOKEN123/sendMessage" {
		t.Fatalf("wrong endpoint: %s", path)
	}
	if chat != "-100200" {
		t.Fatalf("wrong chat: %s", chat)
	}
	if text != "hello 助记词" {
		t.Fatalf("wrong text: %q", text)
	}
}

// A 4xx is fatal: retrying a bad token or bad chat only burns quota.
func TestSendFailsFastOn4xx(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
	}))
	defer srv.Close()

	tg := New("TOKEN", "nope")
	tg.BaseURL = srv.URL
	tg.MinGap = 0

	err := tg.Send(context.Background(), "x")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("error lost the description: %v", err)
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("4xx retried %d times", n)
	}
}

// A 5xx is transient: it retries and succeeds.
func TestSendRetriesOn5xx(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tg := New("TOKEN", "42")
	tg.BaseURL = srv.URL
	tg.MinGap = 0

	if err := tg.Send(context.Background(), "x"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if n := atomic.LoadInt32(&calls); n != 3 {
		t.Fatalf("want 3 attempts, got %d", n)
	}
}

// 429 honours retry_after rather than a blind backoff.
func TestSendHonoursRetryAfter(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(`{"ok":false,"description":"Too Many Requests","parameters":{"retry_after":1}}`))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tg := New("TOKEN", "42")
	tg.BaseURL = srv.URL
	tg.MinGap = 0

	start := time.Now()
	if err := tg.Send(context.Background(), "x"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("retry_after ignored, returned in %s", elapsed)
	}
}

func TestChunkTextSplitsLongMessages(t *testing.T) {
	long := strings.Repeat("word ", 2000) // ~10000 chars
	chunks := chunkText(long, 3900)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	var rejoined strings.Builder
	for _, c := range chunks {
		if len([]rune(c)) > 3900 {
			t.Fatalf("chunk over limit: %d runes", len([]rune(c)))
		}
		rejoined.WriteString(c)
	}
	if rejoined.String() != long {
		t.Fatal("chunking lost content")
	}
}

func TestChunkTextPreservesShortMessages(t *testing.T) {
	msg := "short message"
	got := chunkText(msg, 3900)
	if len(got) != 1 || got[0] != msg {
		t.Fatalf("got %v", got)
	}
}

func TestEscapeHTML(t *testing.T) {
	if got := EscapeHTML("<a&b>"); got != "&lt;a&amp;b&gt;" {
		t.Fatalf("got %s", got)
	}
}
