package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"mnemonic-scanner/internal/notifier"
	"mnemonic-scanner/internal/scanner"
	"mnemonic-scanner/internal/state"
)

type config struct {
	dir         string
	interval    time.Duration
	concurrency int
	token       string
	chat        string
	statePath   string
	once        bool
	dryRun      bool
	maxTextLen  int
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[scan] ")

	cfg := config{}
	flag.StringVar(&cfg.dir, "dir", envStr("SCAN_DIR", "/pics"), "directory to scan (recursive)")
	flag.DurationVar(&cfg.interval, "interval", envDur("SCAN_INTERVAL", 5*time.Minute), "poll interval between scans")
	flag.IntVar(&cfg.concurrency, "concurrency", envInt("SCAN_CONCURRENCY", 4), "parallel OCR workers")
	flag.StringVar(&cfg.token, "token", envStr("TG_BOT_TOKEN", ""), "telegram bot token")
	flag.StringVar(&cfg.chat, "chat", envStr("TG_CHAT_ID", ""), "telegram chat id")
	flag.StringVar(&cfg.statePath, "state", envStr("STATE_PATH", "/state/state.json"), "state file path")
	flag.BoolVar(&cfg.once, "once", false, "scan once and exit")
	flag.BoolVar(&cfg.dryRun, "dry-run", envBool("SCAN_DRY_RUN", false), "scan and log hits without pushing")
	flag.Parse()

	if cfg.concurrency < 1 {
		cfg.concurrency = 1
	}
	if cfg.interval < 10*time.Second {
		cfg.interval = 10 * time.Second
	}

	if err := run(cfg); err != nil {
		log.Fatalf("fatal: %v", err)
	}
}

func run(cfg config) error {
	// Preflight: about the toolchain, before any file is touched.
	conv := scanner.NewConverter()
	if !conv.Available() {
		return fmt.Errorf("HEIC backend missing: %q not found on PATH (install libheif-examples)", conv.HeifConvert)
	}
	ocr := scanner.NewTesseract()
	if !ocr.Available() {
		return fmt.Errorf("OCR backend missing: %q not found on PATH (install tesseract-ocr)", ocr.Bin)
	}

	if !cfg.dryRun {
		if cfg.token == "" || cfg.chat == "" {
			return fmt.Errorf("TG_BOT_TOKEN and TG_CHAT_ID are required unless -dry-run")
		}
	}

	if fi, err := os.Stat(cfg.dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("scan dir %q unusable: %v", cfg.dir, err)
	}

	st, err := state.Load(cfg.statePath)
	if err != nil {
		return fmt.Errorf("load state %q: %w", cfg.statePath, err)
	}
	log.Printf("scan dir=%s interval=%s concurrency=%d state=%s known=%d dry_run=%v",
		cfg.dir, cfg.interval, cfg.concurrency, cfg.statePath, st.Len(), cfg.dryRun)

	var tg *notifier.Telegram
	if !cfg.dryRun {
		tg = notifier.New(cfg.token, cfg.chat)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	engine := &Engine{
		cfg:  cfg,
		conv: conv,
		ocr:  ocr,
		st:   st,
		tg:   tg,
	}

	for {
		start := time.Now()
		stats, err := engine.Cycle(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("cycle error: %v", err)
		}
		log.Printf("cycle done in %s: scanned=%d hit=%d errors=%d skipped=%d",
			time.Since(start).Round(time.Millisecond),
			stats.Scanned, stats.Hits, stats.Errors, stats.Skipped)

		if cfg.once {
			return nil
		}
		select {
		case <-ctx.Done():
			log.Printf("shutdown: signal received")
			return nil
		case <-time.After(cfg.interval):
		}
	}
}

// Engine holds one scan cycle's dependencies so tests can drive it directly.
type Engine struct {
	cfg  config
	conv *scanner.Converter
	ocr  *scanner.Tesseract
	st   *state.Store
	tg   *notifier.Telegram
}

type Stats struct {
	Scanned int
	Hits    int
	Errors  int
	Skipped int
}

func (e *Engine) Cycle(ctx context.Context) (Stats, error) {
	var st Stats

	files, err := scanner.Walk(e.cfg.dir)
	if err != nil {
		return st, fmt.Errorf("walk: %w", err)
	}

	// Filter to unseen files before spinning up workers: a settled directory
	// costs one stat pass per poll and no OCR at all.
	pending := make([]scanner.File, 0, len(files))
	for _, f := range files {
		if e.st.Seen(f.Path, f.MTime, f.Size) {
			st.Skipped++
			continue
		}
		pending = append(pending, f)
	}
	if len(pending) == 0 {
		return st, nil
	}
	log.Printf("pending files: %d", len(pending))

	type result struct {
		file scanner.File
		hits []scanner.Hit
		err  error
	}

	jobs := make(chan scanner.File)
	results := make(chan result)
	var wg sync.WaitGroup

	for i := 0; i < e.cfg.concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range jobs {
				hits, err := e.processFile(ctx, f)
				results <- result{file: f, hits: hits, err: err}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for _, f := range pending {
			select {
			case <-ctx.Done():
				return
			case jobs <- f:
			}
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	// One writer of state and one pusher of messages: keeps the state file and
	// the telegram rate limit coherent without extra locking.
	for r := range results {
		st.Scanned++
		if r.err != nil {
			st.Errors++
			log.Printf("error %s: %v", r.file.Name, r.err)
			// Deliberately not marked: a transient OCR failure retries next poll.
			continue
		}

		hit := len(r.hits) > 0
		words := 0
		if hit {
			words = r.hits[0].Count
		}

		if hit {
			for _, h := range r.hits {
				st.Hits++
				e.report(ctx, r.file, h)
			}
		} else {
			log.Printf("clean %s", r.file.Path)
		}

		e.st.Mark(r.file.Path, r.file.MTime, r.file.Size, hit, words)
	}

	if err := e.st.Save(); err != nil {
		return st, fmt.Errorf("save state: %w", err)
	}
	return st, nil
}

// processFile converts if needed, OCRs, and matches. Temporary artefacts are
// released before returning so a long batch never fills /tmp.
func (e *Engine) processFile(ctx context.Context, f scanner.File) ([]scanner.Hit, error) {
	imgPath, cleanup, err := e.conv.Prepare(ctx, f.Path)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	text, err := e.ocr.Text(ctx, imgPath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	return scanner.Match(text), nil
}

// report pushes one hit. Push failures are logged, not fatal: the file stays
// marked so a broken bot does not rescan a whole library every five minutes.
func (e *Engine) report(ctx context.Context, f scanner.File, h scanner.Hit) {
	msg := buildMessage(f, h)
	if e.cfg.dryRun || e.tg == nil {
		log.Printf("HIT (dry-run) %s\n%s", f.Path, msg)
		return
	}
	if err := e.tg.Send(ctx, msg); err != nil {
		log.Printf("push failed for %s: %v", f.Path, err)
		return
	}
	log.Printf("pushed %s (%d words)", f.Path, h.Count)
}

func buildMessage(f scanner.File, h scanner.Hit) string {
	var sb strings.Builder
	sb.WriteString("助记词命中\n")
	sb.WriteString("文件: " + f.Name + "\n")
	sb.WriteString("路径: " + f.Path + "\n")
	fmt.Fprintf(&sb, "词数: %d\n", h.Count)
	sb.WriteString("词组: " + strings.Join(h.Words, " "))
	return sb.String()
}

func envStr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return def
}

func envDur(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	switch strings.ToLower(os.Getenv(key)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

var _ = atomic.Bool{}     // reserved for live progress counters
var _ = filepath.Base("") // keeps the import for platform-specific builds
