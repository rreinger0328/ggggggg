package scanner

import (
	"image"
	"image/color"
	"math"
)

// Region is a crop expressed as fractions of the source image, so the same
// setting works at any resolution. X1/Y1 are the top-left corner, X2/Y2 the
// bottom-right; all in [0,1].
type Region struct {
	X1, Y1, X2, Y2 float64
	Name           string
}

// SeedRegions are the crop candidates that matter for photos of a seed phrase
// screen. A phone photo puts the word grid somewhere in the middle band and the
// surrounding chrome -- status bar, buttons, keyboard, desk -- is pure noise to
// tesseract. Cropping to the grid is worth more than any threshold tweak.
//
// The set is deliberately small: each region costs one OCR pass, and a miss is
// cheap while a hit anywhere in the list is what matters. Order is most likely
// first so a good image short-circuits early.
var SeedRegions = []Region{
	{Name: "grid-upper", X1: 0.10, Y1: 0.20, X2: 0.90, Y2: 0.58},
	{Name: "grid-mid", X1: 0.12, Y1: 0.25, X2: 0.88, Y2: 0.62},
	{Name: "grid-tight", X1: 0.15, Y1: 0.30, X2: 0.80, Y2: 0.55},
	{Name: "grid-wide", X1: 0.05, Y1: 0.15, X2: 0.95, Y2: 0.70},
	{Name: "grid-lower", X1: 0.10, Y1: 0.35, X2: 0.88, Y2: 0.60},
	{Name: "grid-center", X1: 0.08, Y1: 0.22, X2: 0.92, Y2: 0.52},
}

// cropRegion returns the sub-image of src for r. Bounds are clamped so a region
// that runs off the edge is trimmed rather than panicking.
//
// Deliberately avoids the SubImage type assertion: not every image.Image
// implementation provides it (decoders wrapped in decorators do not), and a
// failed assertion would panic mid-scan. Copying the rectangle always works.
func cropRegion(src image.Image, r Region) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return src
	}

	x1 := b.Min.X + int(math.Round(r.X1*float64(w)))
	y1 := b.Min.Y + int(math.Round(r.Y1*float64(h)))
	x2 := b.Min.X + int(math.Round(r.X2*float64(w)))
	y2 := b.Min.Y + int(math.Round(r.Y2*float64(h)))

	if x1 < b.Min.X {
		x1 = b.Min.X
	}
	if y1 < b.Min.Y {
		y1 = b.Min.Y
	}
	if x2 > b.Max.X {
		x2 = b.Max.X
	}
	if y2 > b.Max.Y {
		y2 = b.Max.Y
	}
	if x2 <= x1 || y2 <= y1 {
		return src
	}

	dst := image.NewRGBA(image.Rect(0, 0, x2-x1, y2-y1))
	for y := y1; y < y2; y++ {
		for x := x1; x < x2; x++ {
			dst.Set(x-x1, y-y1, src.At(x, y))
		}
	}
	return dst
}

// grayWithPadding renders src as greyscale, scaled by factor with automatic
// contrast stretch, and surrounded by a white border.
//
// The border is not cosmetic. Tesseract's layout analysis clips words that touch
// the image edge; a cropped region almost always cuts a word partially, and a
// white margin gives the recogniser room to see it as a whole token.
func grayWithPadding(src image.Image, scale int, border int) *image.Gray {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 || scale < 1 {
		return image.NewGray(image.Rect(0, 0, 1, 1))
	}

	// Collect luminance first so the contrast stretch can see the real range.
	lum := make([]uint8, w*h)
	var lo, hi uint8 = 255, 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bb, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			if a != 0 && a != 0xffff {
				r = r * 0xffff / a
				g = g * 0xffff / a
				bb = bb * 0xffff / a
			}
			v := uint8((299*uint32(r) + 587*uint32(g) + 114*uint32(bb)) / 1000 >> 8)
			lum[y*w+x] = v
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
	}

	// Autocontrast: map [lo,hi] to [0,255]. On a low-contrast screen photo this
	// is the difference between "pay" and "lazy".
	//
	// Only skip when the image is effectively flat (span 0): stretching a
	// two-value range amplifies JPEG noise into black speckle. Anything with a
	// real gradient gets stretched, including narrow ranges -- a washed-out
	// photo of a white screen is exactly that case.
	span := int(hi) - int(lo)
	stretch := func(v uint8) uint8 {
		if span < 8 {
			// Flat or nearly flat: nothing meaningful to stretch.
			return v
		}
		out := (int(v) - int(lo)) * 255 / span
		if out < 0 {
			out = 0
		}
		if out > 255 {
			out = 255
		}
		return uint8(out)
	}

	outW := w*scale + border*2
	outH := h*scale + border*2
	dst := image.NewGray(image.Rect(0, 0, outW, outH))

	// White border.
	for i := range dst.Pix {
		dst.Pix[i] = 255
	}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := stretch(lum[y*w+x])
			for dy := 0; dy < scale; dy++ {
				row := dst.PixOffset(border+x*scale, border+y*scale+dy)
				for dx := 0; dx < scale; dx++ {
					dst.Pix[row+dx] = v
				}
			}
		}
	}
	return dst
}

// unsharp applies an unsharp mask in place. Radius is in pixels of the scaled
// image; amount is a percentage as in ImageMagick.
func unsharp(g *image.Gray, radius int, amount float64) {
	if radius < 1 || amount <= 0 {
		return
	}
	w, h := g.Bounds().Dx(), g.Bounds().Dy()

	// Box blur as the low-pass. Cheap, and a box is close enough to a gaussian
	// at this radius for text.
	blur := make([]float64, w*h)
	tmp := make([]float64, w*h)

	// Horizontal pass.
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum, n float64
			for dx := -radius; dx <= radius; dx++ {
				xx := x + dx
				if xx < 0 || xx >= w {
					continue
				}
				sum += float64(g.Pix[y*g.Stride+xx])
				n++
			}
			tmp[y*w+x] = sum / n
		}
	}
	// Vertical pass.
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum, n float64
			for dy := -radius; dy <= radius; dy++ {
				yy := y + dy
				if yy < 0 || yy >= h {
					continue
				}
				sum += tmp[yy*w+x]
				n++
			}
			blur[y*w+x] = sum / n
		}
	}

	a := amount / 100.0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			orig := float64(g.Pix[y*g.Stride+x])
			v := orig + a*(orig-blur[y*w+x])
			if v < 0 {
				v = 0
			}
			if v > 255 {
				v = 255
			}
			g.Pix[y*g.Stride+x] = uint8(v)
		}
	}
}

var _ = color.Gray{}
