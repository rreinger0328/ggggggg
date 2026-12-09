package scanner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Converter turns any supported image into a plain JPEG decodeable by
// tesseract. HEIC needs libheif; everything else passes through untouched.
type Converter struct {
	HeifConvert string        // binary name or absolute path
	Quality     int           // 0-100, used for HEIC only
	Timeout     time.Duration // per-file conversion ceiling
}

func NewConverter() *Converter {
	bin := "heif-convert"
	if p, err := exec.LookPath(bin); err == nil {
		bin = p
	}
	return &Converter{HeifConvert: bin, Quality: 95, Timeout: 30 * time.Second}
}

// Available reports whether the HEIC backend is installed.
func (c *Converter) Available() bool {
	_, err := exec.LookPath(c.HeifConvert)
	return err == nil
}

// Prepare returns a readable JPEG path plus a cleanup func. Non-HEIC input is
// returned as-is with a no-op cleanup, so callers never branch.
func (c *Converter) Prepare(ctx context.Context, src string) (string, func(), error) {
	ext := strings.ToLower(filepath.Ext(src))
	if ext != ".heic" && ext != ".heif" && ext != ".hif" {
		return src, func() {}, nil
	}

	// heif-convert writes <out> plus, for multi-image files, <out>-1.jpg etc.
	outF, err := os.CreateTemp("", "heic-*.jpg")
	if err != nil {
		return "", func() {}, fmt.Errorf("create temp: %w", err)
	}
	out := outF.Name()
	outF.Close()
	os.Remove(out) // heif-convert wants to create the file itself

	cctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, c.HeifConvert,
		"-q", fmt.Sprintf("%d", c.Quality), src, out)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = nil

	runErr := cmd.Run()

	cleanup := func() {
		os.Remove(out)
		// Sibling frames produced by multi-frame HEIC.
		base := strings.TrimSuffix(out, filepath.Ext(out))
		if siblings, gerr := filepath.Glob(base + "-*" + filepath.Ext(out)); gerr == nil {
			for _, s := range siblings {
				os.Remove(s)
			}
		}
	}

	if runErr != nil {
		cleanup()
		if cctx.Err() != nil {
			return "", func() {}, fmt.Errorf("heif-convert timeout after %s", c.Timeout)
		}
		return "", func() {}, fmt.Errorf("heif-convert: %v: %s", runErr, strings.TrimSpace(stderr.String()))
	}

	if _, serr := os.Stat(out); serr != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("heif-convert produced no output: %w", serr)
	}
	return out, cleanup, nil
}
