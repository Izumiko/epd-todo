package render

import (
	"image"
	"image/color"
	"testing"
)

func makeGradientImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x * 255) / max(1, w-1)),
				G: uint8((y * 255) / max(1, h-1)),
				B: uint8(((x + y) * 127) / max(1, w+h-2)),
				A: 255,
			})
		}
	}
	return img
}

func isValidPalettePixel(c color.RGBA, mode ColorMode) bool {
	if c == (color.RGBA{R: 0, G: 0, B: 0, A: 255}) || c == (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		return true
	}
	if mode == ColorModeBWR && c == (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		return true
	}
	return false
}

func TestProcessImage_QuantizesStrictlyAcrossAllAlgorithms(t *testing.T) {
	src := makeGradientImage(64, 48)
	algs := []string{"none", "floydSteinberg", "atkinson", "bayer", "stucki", "jarvis"}

	for _, alg := range algs {
		t.Run("BWR_"+alg, func(t *testing.T) {
			out := ProcessImage(src, TuneOptions{
				Width:      64,
				Height:     48,
				ColorMode:  ColorModeBWR,
				Dither:     alg,
				Strength:   1.0,
				Brightness: 1.0,
				Contrast:   1.2,
			})
			for y := 0; y < 48; y++ {
				for x := 0; x < 64; x++ {
					px := out.RGBAAt(x, y)
					if !isValidPalettePixel(px, ColorModeBWR) {
						t.Fatalf("alg %s invalid BWR pixel at (%d,%d): %+v", alg, x, y, px)
					}
				}
			}
		})

		t.Run("BW_"+alg, func(t *testing.T) {
			out := ProcessImage(src, TuneOptions{
				Width:      64,
				Height:     48,
				ColorMode:  ColorModeBW,
				Dither:     alg,
				Strength:   1.0,
				Brightness: 1.0,
				Contrast:   1.0,
			})
			for y := 0; y < 48; y++ {
				for x := 0; x < 64; x++ {
					px := out.RGBAAt(x, y)
					if !isValidPalettePixel(px, ColorModeBW) {
						t.Fatalf("alg %s invalid BW pixel at (%d,%d): %+v", alg, x, y, px)
					}
				}
			}
		})
	}
}

func TestProcessImage_BrightnessAndContrast(t *testing.T) {
	mid := newSolidRGBA(4, 4, color.RGBA{R: 128, G: 128, B: 128, A: 255})

	bright := ProcessImage(mid, TuneOptions{
		ColorMode:  ColorModeBW,
		Dither:     "none",
		Brightness: 1.4,
		Contrast:   1.0,
	})
	if px := bright.RGBAAt(0, 0); px != (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("brightened mid-gray = %+v, want white", px)
	}

	dark := ProcessImage(mid, TuneOptions{
		ColorMode:  ColorModeBW,
		Dither:     "none",
		Brightness: 0.6,
		Contrast:   1.0,
	})
	if px := dark.RGBAAt(0, 0); px != (color.RGBA{R: 0, G: 0, B: 0, A: 255}) {
		t.Fatalf("darkened mid-gray = %+v, want black", px)
	}

	// Contrast pushes slightly-below-mid gray darker
	nearMid := newSolidRGBA(4, 4, color.RGBA{R: 110, G: 110, B: 110, A: 255})
	highC := ProcessImage(nearMid, TuneOptions{
		ColorMode:  ColorModeBW,
		Dither:     "none",
		Brightness: 1.0,
		Contrast:   1.5,
	})
	if px := highC.RGBAAt(0, 0); px != (color.RGBA{R: 0, G: 0, B: 0, A: 255}) {
		t.Fatalf("high-contrast 110 = %+v, want black", px)
	}
}

func TestResizeAndCrop(t *testing.T) {
	src := newSolidRGBA(100, 100, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	// Paint bottom-right quadrant red
	for y := 50; y < 100; y++ {
		for x := 50; x < 100; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}
	cropped := ResizeAndCrop(src, 40, 30, 55, 55, 40, 40)
	if cropped.Bounds().Dx() != 40 || cropped.Bounds().Dy() != 30 {
		t.Fatalf("unexpected bounds: %v", cropped.Bounds())
	}
	if px := cropped.RGBAAt(20, 15); px.R < 240 || px.G > 10 {
		t.Fatalf("expected red cropped region, got %+v", px)
	}
}
