package scanner

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	// Decoders registered for camera JPEGs, screenshots and web exports.
	_ "image/gif"
)

// Tesseract runs OCR in escalating tiers. Clean screenshots resolve in the
// first tier in a couple of seconds; only images that still look like they
// might hold a phrase pay for the expensive crop passes.
type Tesseract struct {
	Bin     string
	Langs   string
	PSM     []int
	Timeout time.Duration

	// Regions enables the crop tier. Each entry costs one OCR run on a cropped,
	// upscaled, sharpened copy of the image. Nil disables it.
	Regions []Region
	// RegionScale is the upscale factor for cropped regions.
	RegionScale int
	// MaxTotal caps the wall time spent OCRing a single image across all tiers.
	MaxTotal time.Duration
	// MinWordsForCrops is the prefilter: the fast tier must yield at least this
	// many BIP39 list words before the crop tier runs. Ordinary photos produce
	// a handful at most, so this skips the expensive tier for ~90% of files.
	MinWordsForCrops int
}

func NewTesseract() *Tesseract {
	bin := "tesseract"
	if p, err := exec.LookPath(bin); err == nil {
		bin = p
	}
	return &Tesseract{
		Bin:   bin,
		Langs: "eng",
		// psm 6 (block) catches the common case; 11 is last because sparse-text
		// mode is by far the most expensive on a large photo.
		PSM:     []int{6, 4, 11},
		Timeout: 45 * time.Second,
		// 8 vCPU / 16 GB target: four workers, each peaking around 200-300 MB
		// while a crop at 2x is encoded, plus the scratch tmpfs.
		Regions:     SeedRegions,
		RegionScale: 2,
		// Wall clock per image. Four workers at this cap keep throughput
		// predictable under load: 10k images/day needs ~5h at 7s per image.
		MaxTotal: 90 * time.Second,
		// Prefilter floor. Below six list words the crop tier cannot help:
		// twelve-word phrases need at least that many to be present.
		MinWordsForCrops: 6,
	}
}

func (t *Tesseract) Available() bool {
	_, err := exec.LookPath(t.Bin)
	return err == nil
}

type ocrPass struct {
	path string
	psm  int
	desc string
}

// Text runs the fast tier only and concatenates the results, separated by a
// sentinel line. Kept for callers that want raw text without the crop tier.
//
// The sentinel is a run of '~' because tokenize maps every non a-z character to
// a space, so it can never survive into a word run.
const PassSeparator = "~~~pass~~~"

// Extract returns the first mnemonic found, running OCR tiers in order and
// stopping as soon as something matches. The concatenated text of every pass
// that ran is returned alongside, so the caller can look for a near-miss.
//
// This is the difference between 4s and 60s per image at scale: a clean
// screenshot hits in the first tier and never touches the crop passes.
func (t *Tesseract) Extract(ctx context.Context, imgPath string) ([]Hit, string, error) {
	deadline := time.Time{}
	if t.MaxTotal > 0 {
		deadline = time.Now().Add(t.MaxTotal)
	}
	expired := func() bool {
		return !deadline.IsZero() && time.Now().After(deadline)
	}

	var lastErr error
	var all strings.Builder

	// tier runs passes in order, returning as soon as one matches. Every pass
	// that produces text is appended to all, whether or not it matched.
	tier := func(passes []ocrPass) []Hit {
		for _, p := range passes {
			if ctx.Err() != nil || expired() {
				return nil
			}
			txt, err := t.run(ctx, p.path, p.psm, deadline)
			if err != nil {
				lastErr = err
				continue
			}
			all.WriteString(txt)
			all.WriteString("\n" + PassSeparator + "\n")
			if hits := Match(txt); len(hits) > 0 {
				return hits
			}
		}
		return nil
	}

	// Tier 1: the full frame. Covers clean screenshots outright.
	fast := make([]ocrPass, 0, len(t.PSM)+1)
	for _, psm := range t.PSM {
		fast = append(fast, ocrPass{imgPath, psm, fmt.Sprintf("full-psm%d", psm)})
	}
	if hits := tier(fast); len(hits) > 0 {
		return hits, all.String(), nil
	}

	// Tier 1.5: contrast-stretched, upscaled, sharpened full frame.
	if !expired() && ctx.Err() == nil {
		if p, cleanup, err := t.renderFull(imgPath, 2); err == nil {
			defer cleanup()
			if hits := tier([]ocrPass{{p, 6, "full-enhanced"}}); len(hits) > 0 {
				return hits, all.String(), nil
			}
		}
	}

	// Prefilter: only pay for the crop tier when the cheap passes suggest the
	// image has a word grid in it at all.
	if len(t.Regions) == 0 || expired() || ctx.Err() != nil {
		if all.Len() == 0 && lastErr != nil {
			return nil, "", lastErr
		}
		return nil, all.String(), nil
	}
	if !t.looksLikeWordGrid(ctx, imgPath, deadline) {
		return nil, all.String(), nil
	}

	// Tier 2: crop candidates.
	if p, cleanup, err := t.renderRegions(imgPath); err == nil {
		defer cleanup()
		passes := make([]ocrPass, 0, len(p))
		for _, item := range p {
			passes = append(passes, ocrPass{item.path, 6, item.desc})
		}
		if hits := tier(passes); len(hits) > 0 {
			return hits, all.String(), nil
		}
	}

	if all.Len() == 0 && lastErr != nil {
		return nil, "", lastErr
	}
	return nil, all.String(), nil
}

// looksLikeWordGrid reports whether the fast tier's text contains enough BIP39
// list words to be worth the crop passes.
//
// One cheap OCR run on the raw image: no rendering, no extra passes. A photo of
// a beach yields a handful of list words at most ("see", "out", "this"), while a
// seed screen yields ten or more.
func (t *Tesseract) looksLikeWordGrid(ctx context.Context, imgPath string, deadline time.Time) bool {
	if t.MinWordsForCrops <= 0 {
		return true
	}
	txt, err := t.run(ctx, imgPath, 6, deadline)
	if err != nil {
		return false
	}
	return countWordlistWords(txt) >= t.MinWordsForCrops
}

// Text runs the fast tier and concatenates the results, separated by the pass
// sentinel. Used where the caller wants the raw OCR text rather than matches.
func (t *Tesseract) Text(ctx context.Context, imgPath string) (string, error) {
	deadline := time.Time{}
	if t.MaxTotal > 0 {
		deadline = time.Now().Add(t.MaxTotal)
	}

	var sb strings.Builder
	var lastErr error
	ok := 0

	passes := make([]ocrPass, 0, len(t.PSM)+2)
	for _, psm := range t.PSM {
		passes = append(passes, ocrPass{imgPath, psm, fmt.Sprintf("full-psm%d", psm)})
	}
	if p, cleanup, err := t.renderFull(imgPath, 2); err == nil {
		defer cleanup()
		passes = append(passes, ocrPass{p, 6, "full-enhanced"})
	}
	if len(t.Regions) > 0 {
		if p, cleanup, err := t.renderRegions(imgPath); err == nil {
			defer cleanup()
			for _, item := range p {
				passes = append(passes, ocrPass{item.path, 6, item.desc})
			}
		}
	}

	for _, p := range passes {
		if ctx.Err() != nil {
			break
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			break
		}
		txt, err := t.run(ctx, p.path, p.psm, deadline)
		if err != nil {
			lastErr = err
			continue
		}
		ok++
		if ok > 1 {
			sb.WriteString("\n" + PassSeparator + "\n")
		}
		sb.WriteString(txt)
		sb.WriteString("\n")
	}

	if ok == 0 {
		if lastErr == nil {
			lastErr = fmt.Errorf("no OCR pass produced output")
		}
		return "", lastErr
	}
	return sb.String(), nil
}

// renderFull writes a contrast-stretched, scaled, sharpened copy of the image.
func (t *Tesseract) renderFull(imgPath string, scale int) (string, func(), error) {
	f, err := os.Open(imgPath)
	if err != nil {
		return "", func() {}, err
	}
	defer f.Close()

	src, _, err := image.Decode(f)
	if err != nil {
		return "", func() {}, err
	}

	// Cap the long edge so a 12MP photo at 2x does not blow memory.
	b := src.Bounds()
	maxLong := 6000
	s := scale
	if b.Dx()*s > maxLong || b.Dy()*s > maxLong {
		s = 1
	}

	g := grayWithPadding(src, s, 100)
	unsharp(g, 2, 150)

	p, err := writePNG(g)
	return p, func() { os.Remove(p) }, err
}

// regionImage is one rendered crop.
type regionImage struct {
	path string
	desc string
}

// renderRegions writes one PNG per crop candidate.
func (t *Tesseract) renderRegions(imgPath string) ([]regionImage, func(), error) {
	f, err := os.Open(imgPath)
	if err != nil {
		return nil, func() {}, err
	}
	defer f.Close()

	src, _, err := image.Decode(f)
	if err != nil {
		return nil, func() {}, err
	}

	scale := t.RegionScale
	if scale < 2 {
		scale = 2
	}

	out := make([]regionImage, 0, len(t.Regions))
	cleanup := func() {
		for _, r := range out {
			os.Remove(r.path)
		}
	}

	for _, rg := range t.Regions {
		sub := cropRegion(src, rg)
		g := grayWithPadding(sub, scale, 100)
		unsharp(g, 2, 200)

		p, werr := writePNG(g)
		if werr != nil {
			cleanup()
			return nil, func() {}, werr
		}
		out = append(out, regionImage{path: p, desc: rg.Name})
	}
	return out, cleanup, nil
}

func writePNG(img image.Image) (string, error) {
	f, err := os.CreateTemp("", "ocr-*.png")
	if err != nil {
		return "", err
	}
	name := f.Name()
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

// run executes one tesseract pass, bounded by both the per-pass timeout and the
// caller's overall deadline.
//
// The overall deadline matters: a per-pass 60s limit alone lets an image spend
// 60s on each of ten passes when the machine is loaded, so MaxTotal must
// actually shorten later passes rather than only being checked between them.
func (t *Tesseract) run(parent context.Context, imgPath string, psm int, deadline time.Time) (string, error) {
	timeout := t.Timeout
	if !deadline.IsZero() {
		remain := time.Until(deadline)
		if remain <= 0 {
			return "", errBudgetExhausted
		}
		if remain < timeout {
			timeout = remain
		}
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	args := []string{imgPath, "stdout", "-l", t.Langs, "--psm", fmt.Sprintf("%d", psm)}
	cmd := exec.CommandContext(ctx, t.Bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	// Pin every tesseract process to one thread.
	//
	// tesseract is built with OpenMP and defaults to one thread per core. With
	// N workers outside, that is N×C threads on C cores: massive oversubscription
	// that starves the memory-bandwidth-bound passes. Measured on 8 vCPU with 7
	// workers: psm 4 blew its 45s timeout on 7 of 10 images, while the same 10
	// images at 1 worker finished in 34s with no errors. One thread per process
	// makes the outside worker count the only parallelism, which is what the
	// queue already controls.
	cmd.Env = append(os.Environ(),
		"OMP_THREAD_LIMIT=1",
		"OMP_NUM_THREADS=1",
	)

	err := cmd.Run()
	if err != nil {
		if deadline.IsZero() || time.Now().Before(deadline) {
			if parent.Err() != nil {
				return "", parent.Err()
			}
		}
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("tesseract timeout psm=%d after %s", psm, timeout.Round(time.Millisecond))
		}
		if ctx.Err() == context.Canceled {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("tesseract psm=%d: %v: %s", psm, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// errBudgetExhausted means the per-image wall clock ran out before this pass
// could start. Callers treat it like a timeout: partial results are still used.
var errBudgetExhausted = fmt.Errorf("image budget exhausted")

// thumbnail is unused by the current push path (no photo upload) but keeps a
// JPEG decoder warm for format checks in tests.
func thumbnail(imgPath string, maxDim int) (string, error) {
	f, err := os.Open(imgPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	src, _, err := image.Decode(f)
	if err != nil {
		return "", err
	}
	b := src.Bounds()
	if b.Dx() <= maxDim && b.Dy() <= maxDim {
		return imgPath, nil
	}
	outF, err := os.CreateTemp("", "thumb-*.jpg")
	if err != nil {
		return "", err
	}
	defer outF.Close()
	if err := jpeg.Encode(outF, src, &jpeg.Options{Quality: 80}); err != nil {
		os.Remove(outF.Name())
		return "", err
	}
	return outF.Name(), nil
}

func ext(p string) string { return strings.ToLower(filepath.Ext(p)) }
