package scanner

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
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
}

func NewTesseract() *Tesseract {
	bin := "tesseract"
	if p, err := exec.LookPath(bin); err == nil {
		bin = p
	}
	return &Tesseract{
		Bin:     bin,
		Langs:   "eng",
		PSM:     []int{6, 4, 11},
		Timeout: 60 * time.Second,
	}
}

func (t *Tesseract) Available() bool {
	_, err := exec.LookPath(t.Bin)
	return err == nil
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
	var sb strings.Builder
	var lastErr error
	ok := 0

	passes := make([]struct {
		path string
		psm  int
	}, 0, len(t.PSM)+1)

	for _, psm := range t.PSM {
		passes = append(passes, struct {
			path string
			psm  int
		}{imgPath, psm})
	}

	// Binarised + upscaled variant defeats the low-contrast screenshot case.
	if bmp, err := preprocess(imgPath); err == nil {
		defer os.Remove(bmp)
		passes = append(passes, struct {
			path string
			psm  int
		}{bmp, 6})
	}

	for i, p := range passes {
		txt, err := t.run(ctx, p.path, p.psm)
		if err != nil {
			lastErr = err
			continue
		}
		ok++
		if i > 0 {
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

// preprocess produces a greyscale, thresholded, 2x upscaled PNG. Upscaling with
// nearest neighbour keeps glyph edges hard, which tesseract likes.
func preprocess(imgPath string) (string, error) {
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
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return "", fmt.Errorf("empty image")
	}

	// Guard: a 12MP photo upscaled 2x is 48MP of RGBA. Cap the long edge at
	// 6000px after scaling so memory stays bounded on dense batches.
	const maxLong = 6000
	scale := 2
	if w*scale > maxLong || h*scale > maxLong {
		scale = 1
	}

	dst := image.NewGray(image.Rect(0, 0, w*scale, h*scale))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.Gray{Y: 255}), image.Point{}, draw.Src)

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bb, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			// Premultiplied straight-alpha composite onto white.
			if a != 0 && a != 0xffff {
				r = r * 0xffff / a
				g = g * 0xffff / a
				bb = bb * 0xffff / a
			}
			lum := (299*uint32(r) + 587*uint32(g) + 114*uint32(bb)) / 1000
			v := uint8(lum >> 8)
			if v > 140 {
				v = 255
			} else {
				v = 0
			}
			for dy := 0; dy < scale; dy++ {
				row := dst.PixOffset(x*scale, y*scale+dy)
				for dx := 0; dx < scale; dx++ {
					dst.Pix[row+dx] = v
				}
			}
		}
	}

	outF, err := os.CreateTemp("", "ocr-*.png")
	if err != nil {
		return "", err
	}
	out := outF.Name()
	defer outF.Close()

	if err := png.Encode(outF, dst); err != nil {
		os.Remove(out)
		return "", err
	}
	return out, nil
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
