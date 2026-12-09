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

	"mnemonic-scanner/internal/archive"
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

	// Archive: scanned files are moved out of the scan dir so a big daily
	// intake cannot fill the disk.
	archiveDir string
	archiveOn  bool
	retainDays int
	pruneEvery time.Duration

	// Digest: batch hits into summary messages.
	digestSize   int
	digestGap    time.Duration
	digestPhotos bool
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[scan] ")

	cfg := config{}
	flag.StringVar(&cfg.dir, "dir", envStr("SCAN_DIR", "/pics"), "directory to scan (recursive)")
	flag.DurationVar(&cfg.interval, "interval", envDur("SCAN_INTERVAL", 5*time.Minute), "poll interval between scans")
	flag.IntVar(&cfg.concurrency, "concurrency", envInt("SCAN_CONCURRENCY", 3), "parallel OCR workers")
	flag.StringVar(&cfg.token, "token", envStr("TG_BOT_TOKEN", ""), "telegram bot token")
	flag.StringVar(&cfg.chat, "chat", envStr("TG_CHAT_ID", ""), "telegram chat id")
	flag.StringVar(&cfg.statePath, "state", envStr("STATE_PATH", "/state/state.json"), "state file path")
	flag.BoolVar(&cfg.once, "once", false, "scan once and exit")
	flag.BoolVar(&cfg.dryRun, "dry-run", envBool("SCAN_DRY_RUN", false), "scan and log hits without pushing")

	flag.StringVar(&cfg.archiveDir, "archive-dir", envStr("ARCHIVE_DIR", "/archive"), "where processed images are moved")
	flag.BoolVar(&cfg.archiveOn, "archive", envBool("ARCHIVE_ON", true), "move processed images out of the scan dir")
	flag.IntVar(&cfg.retainDays, "retain-days", envInt("RETAIN_DAYS", 2), "how many days of archives to keep (0 = forever)")
	flag.DurationVar(&cfg.pruneEvery, "prune-every", envDur("PRUNE_EVERY", time.Hour), "how often to prune old archives")

	flag.IntVar(&cfg.digestSize, "digest-size", envInt("DIGEST_SIZE", 20), "flush the digest at this many hits")
	flag.DurationVar(&cfg.digestGap, "digest-interval", envDur("DIGEST_INTERVAL", 10*time.Minute), "flush the digest after this long")
	flag.BoolVar(&cfg.digestPhotos, "digest-photos", envBool("DIGEST_PHOTOS", true), "attach the image to each hit")
	flag.Parse()

	if cfg.concurrency < 1 {
		cfg.concurrency = 1
	}
	if cfg.interval < 10*time.Second {
		cfg.interval = 10 * time.Second
	}
	if cfg.digestSize < 1 {
		cfg.digestSize = 1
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

	mover := &archive.Mover{
		Root:       cfg.archiveDir,
		RetainDays: cfg.retainDays,
		Enabled:    cfg.archiveOn,
	}

	digest := notifier.NewDigest()
	digest.FlushAt = cfg.digestSize
	digest.Interval = cfg.digestGap

	log.Printf("scan dir=%s interval=%s concurrency=%d state=%s known=%d dry_run=%v",
		cfg.dir, cfg.interval, cfg.concurrency, cfg.statePath, st.Len(), cfg.dryRun)
	log.Printf("archive dir=%s enabled=%v retain=%dd prune_every=%s",
		cfg.archiveDir, cfg.archiveOn, cfg.retainDays, cfg.pruneEvery)
	log.Printf("digest size=%d interval=%s photos=%v", cfg.digestSize, cfg.digestGap, cfg.digestPhotos)

	var tg *notifier.Telegram
	if !cfg.dryRun {
		tg = notifier.New(cfg.token, cfg.chat)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	engine := &Engine{
		cfg:    cfg,
		conv:   conv,
		ocr:    ocr,
		st:     st,
		tg:     tg,
		mover:  mover,
		digest: digest,
	}

	// Initial prune so a restart after downtime reclaims space immediately.
	if n := mover.Prune(time.Now()); n > 0 {
		log.Printf("startup prune removed %d files", n)
	}
	lastPrune := time.Now()

	for {
		start := time.Now()
		stats, err := engine.Cycle(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("cycle error: %v", err)
		}
		log.Printf("cycle done in %s: scanned=%d hit=%d errors=%d skipped=%d moved=%d",
			time.Since(start).Round(time.Millisecond),
			stats.Scanned, stats.Hits, stats.Errors, stats.Skipped, stats.Moved)

		if cfg.once {
			// Flush whatever is buffered before exiting.
			engine.FlushDigest(ctx)
			return nil
		}

		if time.Since(lastPrune) >= cfg.pruneEvery {
			if n := mover.Prune(time.Now()); n > 0 {
				log.Printf("prune removed %d files", n)
			}
			lastPrune = time.Now()
		}

		select {
		case <-ctx.Done():
			log.Printf("shutdown: signal received, flushing digest")
			engine.FlushDigest(context.Background())
			return nil
		case <-time.After(cfg.interval):
		}
	}
}

// Engine holds one scan cycle's dependencies so tests can drive it directly.
type Engine struct {
	cfg    config
	conv   *scanner.Converter
	ocr    *scanner.Tesseract
	st     *state.Store
	tg     *notifier.Telegram
	mover  *archive.Mover
	digest *notifier.Digest
}

type Stats struct {
	Scanned  int
	Hits     int
	Suspects int
	Errors   int
	Skipped  int
	Moved    int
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
		file    scanner.File
		hits    []scanner.Hit
		suspect *scanner.Suspicion
		err     error
	}

	jobs := make(chan scanner.File)
	results := make(chan result)
	var wg sync.WaitGroup

	for i := 0; i < e.cfg.concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range jobs {
				hits, suspect, err := e.processFile(ctx, f)
				results <- result{file: f, hits: hits, suspect: suspect, err: err}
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

		suspect := false
		if hit {
			for range r.hits {
				st.Hits++
			}
		} else if r.suspect != nil {
			suspect = true
			st.Suspects++
		} else {
			log.Printf("clean %s", r.file.Path)
		}

		e.st.Mark(r.file.Path, r.file.MTime, r.file.Size, hit || suspect, words)

		// Move the file out, then remember where it went. The digest sends the
		// image later, so it must point at the post-move path or the attachment
		// read fails with ENOENT.
		imgPath := r.file.Path
		if e.mover != nil && e.mover.Enabled {
			if dst, err := e.mover.Move(r.file.Path); err != nil {
				log.Printf("archive move failed for %s: %v", r.file.Path, err)
			} else {
				st.Moved++
				if dst != "" {
					imgPath = dst
				}
			}
		}

		if hit {
			for _, h := range r.hits {
				e.report(ctx, r.file, imgPath, h)
			}
		} else if suspect {
			e.reportSuspect(ctx, r.file, imgPath, r.suspect)
		}
	}

	if err := e.st.Save(); err != nil {
		return st, fmt.Errorf("save state: %w", err)
	}

	// Flush the digest when the batch filled it. Total, not Len: suspected
	// entries count toward the flush threshold too.
	if e.digest != nil && e.digest.Total() >= e.cfg.digestSize {
		e.FlushDigest(ctx)
	}
	return st, nil
}

// FlushDigest sends whatever is buffered as one summary message.
func (e *Engine) FlushDigest(ctx context.Context) {
	if e.digest == nil || e.digest.Total() == 0 {
		return
	}
	if e.cfg.dryRun || e.tg == nil {
		msg := e.digest.Take(time.Now())
		if msg != "" {
			log.Printf("DIGEST (dry-run)\n%s", msg)
		}
		return
	}
	n := e.digest.Total()
	res, err := e.digest.Send(ctx, e.tg, time.Now(), e.cfg.digestPhotos)
	if err != nil {
		log.Printf("digest push failed (%d queued): %v", n, err)
		return
	}
	log.Printf("digest pushed: %d hits (photos=%d text=%d)", n, res.Photos, res.TextMessages)
}

// processFile converts if needed, OCRs, and matches. Temporary artefacts are
// released before returning so a long batch never fills /tmp.
//
// A clean result is checked for a near-miss: an image that yields many BIP39
// words but no valid phrase is almost certainly a seed screen that OCR could
// not fully read, and it is worth surfacing as suspected rather than discarded.
func (e *Engine) processFile(ctx context.Context, f scanner.File) ([]scanner.Hit, *scanner.Suspicion, error) {
	imgPath, cleanup, err := e.conv.Prepare(ctx, f.Path)
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()

	hits, text, err := e.ocr.Extract(ctx, imgPath)
	if err != nil {
		return nil, nil, err
	}
	if len(hits) > 0 || text == "" {
		return hits, nil, nil
	}
	return nil, scanner.Suspect(text), nil
}

// report queues one confirmed hit into the digest.
func (e *Engine) report(ctx context.Context, f scanner.File, imgPath string, h scanner.Hit) {
	if e.cfg.dryRun || e.tg == nil {
		log.Printf("HIT (dry-run) %s (%d words)", f.Path, h.Count)
		return
	}
	if e.digest == nil {
		return
	}
	full := e.digest.Add(notifier.Entry{
		File:  f.Name,
		Path:  imgPath,
		Words: h.Words,
		Count: h.Count,
		At:    time.Now(),
	})
	log.Printf("hit queued %s (%d words), digest=%d", f.Path, h.Count, e.digest.Len())

	if full {
		e.FlushDigest(ctx)
	}
}

// reportSuspect queues a near-miss separately from confirmed hits.
func (e *Engine) reportSuspect(ctx context.Context, f scanner.File, imgPath string, s *scanner.Suspicion) {
	if s == nil {
		return
	}
	if e.cfg.dryRun || e.tg == nil {
		log.Printf("SUSPECT (dry-run) %s (longest=%d listwords=%d)", f.Path, s.Longest, s.ListWords)
		return
	}
	if e.digest == nil {
		return
	}
	full := e.digest.AddSuspicious(notifier.Entry{
		File:      f.Name,
		Path:      imgPath,
		Words:     s.Words,
		Longest:   s.Longest,
		ListWords: s.ListWords,
		At:        time.Now(),
	})
	log.Printf("suspect queued %s (longest=%d listwords=%d), digest=%d",
		f.Path, s.Longest, s.ListWords, e.digest.Suspects())

	if full {
		e.FlushDigest(ctx)
	}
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
