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

// Tesseract runs three passes over each image. A mnemonic on a photo is often
// scaled down, low contrast and laid out in a column: one pass finds it, the
// others catch what that pass drops.
type Tesseract struct {
	Bin     string
	Langs   string
	PSM     []int
	Timeout time.Duration

	// Regions enables the crop pass. Each entry costs one OCR run on a cropped,
	// upscaled, sharpened copy of the image. Nil disables it.
	Regions []Region
	// RegionScale is the upscale factor for cropped regions.
	RegionScale int
	// MaxTotal caps the wall time spent OCRing a single image across all passes.
	MaxTotal time.Duration
}

func NewTesseract() *Tesseract {
	bin := "tesseract"
	if p, err := exec.LookPath(bin); err == nil {
		bin = p
	}
	return &Tesseract{
		Bin:         bin,
		Langs:       "eng",
		PSM:         []int{6, 4, 11},
		Timeout:     60 * time.Second,
		Regions:     SeedRegions,
		RegionScale: 3,
		MaxTotal:    120 * time.Second,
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

// Text runs every configured pass and concatenates the results, separated by a
// sentinel line. Match splits on that sentinel and matches each pass
// independently: a phrase that happens to end one pass and start the next would
// otherwise produce a phantom window straddling the join.
//
// The sentinel is a run of '~' because tokenize maps every non a-z character to
// a space, so it can never survive into a word run.
const PassSeparator = "~~~pass~~~"

func (t *Tesseract) Text(ctx context.Context, imgPath string) (string, error) {
	// Overall deadline: a dense photo can otherwise run every pass and take
	// minutes per file. Partial results are still useful.
	if t.MaxTotal > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.MaxTotal)
		defer cancel()
	}

	var sb strings.Builder
	var lastErr error
	ok := 0
	total := 0

	emit := func(p ocrPass) {
		total++
		txt, err := t.run(ctx, p.path, p.psm)
		if err != nil {
			lastErr = err
			return
		}
		ok++
		if ok > 1 {
			sb.WriteString("\n" + PassSeparator + "\n")
		}
		sb.WriteString(txt)
		sb.WriteString("\n")
	}

	// Pass 1: the full image at every configured PSM. Cheapest, and covers
	// clean screenshots outright.
	for _, psm := range t.PSM {
		if ctx.Err() != nil {
			break
		}
		emit(ocrPass{imgPath, psm, fmt.Sprintf("full-psm%d", psm)})
	}

	// Pass 2: full image, greyscale + autocontrast + 2x + sharpen.
	if ctx.Err() == nil {
		if p, cleanup, err := t.renderFull(imgPath, 2); err == nil {
			defer cleanup()
			emit(ocrPass{p, 6, "full-enhanced"})
		}
	}

	// Pass 3: crop candidates. A photo of a seed screen has the word grid
	// somewhere in the middle band; cropping to it removes the chrome that
	// makes tesseract hallucinate. This is the pass that recovers images the
	// full-frame runs cannot read.
	if len(t.Regions) > 0 {
		if p, cleanup, err := t.renderRegions(imgPath); err == nil {
			for _, item := range p {
				if ctx.Err() != nil {
					break
				}
				emit(ocrPass{item.path, 6, item.desc})
			}
			cleanup()
		}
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

func (t *Tesseract) run(parent context.Context, imgPath string, psm int) (string, error) {
	ctx, cancel := context.WithTimeout(parent, t.Timeout)
	defer cancel()

	args := []string{imgPath, "stdout", "-l", t.Langs, "--psm", fmt.Sprintf("%d", psm)}
	cmd := exec.CommandContext(ctx, t.Bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("tesseract timeout psm=%d", psm)
		}
		return "", fmt.Errorf("tesseract psm=%d: %v: %s", psm, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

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
