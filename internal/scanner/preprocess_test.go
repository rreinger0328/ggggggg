package scanner

import (
	"image"
	"image/color"
	"testing"
)

func synth(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// Diagonal gradient so contrast stretch has a range to work with.
			v := uint8((x + y) * 255 / (w + h))
			img.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return img
}

func TestCropRegionBounds(t *testing.T) {
	src := synth(400, 600)
	r := Region{Name: "t", X1: 0.25, Y1: 0.25, X2: 0.75, Y2: 0.75}
	got := cropRegion(src, r)
	b := got.Bounds()
	if b.Dx() != 200 || b.Dy() != 300 {
		t.Fatalf("got %dx%d, want 200x300", b.Dx(), b.Dy())
	}
}

// A region that runs past the edge must clamp, not panic.
func TestCropRegionClamps(t *testing.T) {
	src := synth(100, 100)
	for _, r := range []Region{
		{Name: "past-right", X1: 0.5, Y1: 0.5, X2: 2.0, Y2: 2.0},
		{Name: "negative", X1: -1.0, Y1: -1.0, X2: 0.5, Y2: 0.5},
		{Name: "inverted", X1: 0.8, Y1: 0.8, X2: 0.2, Y2: 0.2},
	} {
		got := cropRegion(src, r)
		if got == nil {
			t.Fatalf("%s: nil result", r.Name)
		}
		if got.Bounds().Dx() <= 0 || got.Bounds().Dy() <= 0 {
			t.Fatalf("%s: empty result %v", r.Name, got.Bounds())
		}
	}
}

// A generic image.Image (not *RGBA, no SubImage) must not panic: the decoder
// wrappers used in production return such types.
func TestCropRegionNonSubImage(t *testing.T) {
	type wrapper struct{ image.Image }
	src := wrapper{synth(80, 80)}
	got := cropRegion(src, Region{Name: "w", X1: 0.1, Y1: 0.1, X2: 0.9, Y2: 0.9})
	if got.Bounds().Dx() != 64 {
		t.Fatalf("got width %d, want 64", got.Bounds().Dx())
	}
}

func TestGrayWithPaddingAddsBorder(t *testing.T) {
	src := synth(50, 40)
	g := grayWithPadding(src, 2, 10)
	wantW := 50*2 + 20
	wantH := 40*2 + 20
	if g.Bounds().Dx() != wantW || g.Bounds().Dy() != wantH {
		t.Fatalf("got %dx%d want %dx%d", g.Bounds().Dx(), g.Bounds().Dy(), wantW, wantH)
	}
	// Corner must be white.
	if v := g.GrayAt(0, 0).Y; v != 255 {
		t.Fatalf("border not white: %d", v)
	}
}

// Autocontrast must widen a narrow range to the full 0-255 span, which is what
// turns a washed-out screen photo into readable text.
func TestGrayWithPaddingAutocontrast(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 10, 10))
	// Everything sits in a narrow band 100..120.
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			img.SetGray(x, y, color.Gray{Y: uint8(100 + x*2)})
		}
	}
	g := grayWithPadding(img, 1, 0)

	// With no border, sample the interior.
	var lo, hi uint8 = 255, 0
	for i := range g.Pix {
		if g.Pix[i] < lo {
			lo = g.Pix[i]
		}
		if g.Pix[i] > hi {
			hi = g.Pix[i]
		}
	}
	if lo > 10 || hi < 240 {
		t.Fatalf("contrast not stretched: lo=%d hi=%d", lo, hi)
	}
}

func TestGrayWithPaddingFlatImageSafe(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 4, 4))
	for i := range img.Pix {
		img.Pix[i] = 128
	}
	// Must not divide by zero or amplify noise into black/white.
	g := grayWithPadding(img, 1, 0)
	for i := range g.Pix {
		if g.Pix[i] != 128 {
			t.Fatalf("flat image altered: %d", g.Pix[i])
		}
	}
}

func TestUnsharpIncreasesEdgeContrast(t *testing.T) {
	// Half black, half white: a hard edge.
	img := image.NewGray(image.Rect(0, 0, 20, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 20; x++ {
			v := uint8(0)
			if x >= 10 {
				v = 255
			}
			img.SetGray(x, y, color.Gray{Y: v})
		}
	}
	before := img.Pix[5*img.Stride+10]

	unsharp(img, 2, 200)

	after := img.Pix[5*img.Stride+10]
	// On a hard edge the dark side should get darker.
	if after > before {
		t.Fatalf("unsharp did not steepen edge: before=%d after=%d", before, after)
	}

	// Must never overflow the frame.
	unsharp(img, 2, 200) // run twice: clamps must hold
	for i, v := range img.Pix {
		if v > 255 {
			t.Fatalf("pixel %d overflowed: %d", i, v)
		}
	}
}

func TestUnsharpNoop(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 5, 5))
	orig := append([]byte(nil), img.Pix...)
	unsharp(img, 0, 100)  // radius 0
	unsharp(img, 2, 0)    // amount 0
	unsharp(img, -1, 100) // negative radius
	for i := range orig {
		if img.Pix[i] != orig[i] {
			t.Fatalf("noop unsharp modified pixels")
		}
	}
}

func TestSeedRegionsSane(t *testing.T) {
	if len(SeedRegions) == 0 {
		t.Fatal("no seed regions configured")
	}
	for _, r := range SeedRegions {
		if r.X1 < 0 || r.Y1 < 0 || r.X2 > 1 || r.Y2 > 1 {
			t.Fatalf("%s out of range: %+v", r.Name, r)
		}
		if r.X2 <= r.X1 || r.Y2 <= r.Y1 {
			t.Fatalf("%s has non-positive area: %+v", r.Name, r)
		}
		if r.X2-r.X1 < 0.3 || r.Y2-r.Y1 < 0.15 {
			t.Fatalf("%s too small to hold a word grid: %+v", r.Name, r)
		}
	}
}
