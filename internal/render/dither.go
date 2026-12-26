package render

import (
	"image"
	"image/color"
	"image/draw"

	xdraw "golang.org/x/image/draw"
)

// TuneOptions defines epdiy.cn-parity brightness, contrast, dithering, and palette options.
type TuneOptions struct {
	Width      int
	Height     int
	ColorMode  ColorMode
	Dither     string
	Strength   float64
	Brightness float64
	Contrast   float64
}

type diffusionTap struct {
	dx, dy int
	weight float64
}

var diffusionKernels = map[string][]diffusionTap{
	"floydSteinberg": {
		{1, 0, 7.0 / 16.0},
		{-1, 1, 3.0 / 16.0},
		{0, 1, 5.0 / 16.0},
		{1, 1, 1.0 / 16.0},
	},
	"atkinson": {
		{1, 0, 1.0 / 8.0},
		{2, 0, 1.0 / 8.0},
		{-1, 1, 1.0 / 8.0},
		{0, 1, 1.0 / 8.0},
		{1, 1, 1.0 / 8.0},
		{0, 2, 1.0 / 8.0},
	},
	"stucki": {
		{1, 0, 8.0 / 42.0}, {2, 0, 4.0 / 42.0},
		{-2, 1, 2.0 / 42.0}, {-1, 1, 4.0 / 42.0}, {0, 1, 8.0 / 42.0}, {1, 1, 4.0 / 42.0}, {2, 1, 2.0 / 42.0},
		{-2, 2, 1.0 / 42.0}, {-1, 2, 2.0 / 42.0}, {0, 2, 4.0 / 42.0}, {1, 2, 2.0 / 42.0}, {2, 2, 1.0 / 42.0},
	},
	"jarvis": {
		{1, 0, 7.0 / 48.0}, {2, 0, 5.0 / 48.0},
		{-2, 1, 3.0 / 48.0}, {-1, 1, 5.0 / 48.0}, {0, 1, 7.0 / 48.0}, {1, 1, 5.0 / 48.0}, {2, 1, 3.0 / 48.0},
		{-2, 2, 1.0 / 48.0}, {-1, 2, 3.0 / 48.0}, {0, 2, 5.0 / 48.0}, {1, 2, 3.0 / 48.0}, {2, 2, 1.0 / 48.0},
	},
}

var bayer8x8 = [8][8]int{
	{0, 32, 8, 40, 2, 34, 10, 42},
	{48, 16, 56, 24, 50, 18, 58, 26},
	{12, 44, 4, 36, 14, 46, 6, 38},
	{60, 28, 52, 20, 62, 30, 54, 22},
	{3, 35, 11, 43, 1, 33, 9, 41},
	{51, 19, 59, 27, 49, 17, 57, 25},
	{15, 47, 7, 39, 13, 45, 5, 37},
	{63, 31, 55, 23, 61, 29, 53, 21},
}

var (
	paletteBlack = color.RGBA{R: 0, G: 0, B: 0, A: 255}
	paletteWhite = color.RGBA{R: 255, G: 255, B: 255, A: 255}
	paletteRed   = color.RGBA{R: 255, G: 0, B: 0, A: 255}
)

// ResizeAndCrop optionally crops src and scales it into dstW x dstH on a white background.
func ResizeAndCrop(src image.Image, dstW, dstH int, cropX, cropY, cropW, cropH int) *image.RGBA {
	sb := src.Bounds()
	srcRect := sb
	if cropW > 0 && cropH > 0 {
		cr := image.Rect(sb.Min.X+cropX, sb.Min.Y+cropY, sb.Min.X+cropX+cropW, sb.Min.Y+cropY+cropH)
		if inter := cr.Intersect(sb); !inter.Empty() {
			srcRect = inter
		}
	}

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(paletteWhite), image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, srcRect, xdraw.Over, nil)
	return dst
}

// ProcessImage applies brightness, contrast, dithering, and BWR/BW palette quantization
// matching epdiy.cn's processing pipeline.
func ProcessImage(src image.Image, opts TuneOptions) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if opts.Width > 0 && opts.Height > 0 && (w != opts.Width || h != opts.Height) {
		src = ResizeAndCrop(src, opts.Width, opts.Height, 0, 0, 0, 0)
		b = src.Bounds()
		w, h = b.Dx(), b.Dy()
	}

	brightness := opts.Brightness
	if brightness == 0 {
		brightness = 1.0
	}
	contrast := opts.Contrast
	if contrast == 0 {
		contrast = 1.0
	}
	delta := 128.0 * (brightness - 1.0)

	buf := make([]float64, w*h*3)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r16, g16, b16, a16 := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			// Composite over white if semi-transparent
			r := float64(r16 >> 8)
			g := float64(g16 >> 8)
			bl := float64(b16 >> 8)
			if a16 < 0xFFFF {
				alpha := float64(a16) / 65535.0
				r = r*alpha + 255.0*(1.0-alpha)
				g = g*alpha + 255.0*(1.0-alpha)
				bl = bl*alpha + 255.0*(1.0-alpha)
			}

			r = clamp255((clamp255(r+delta)-128.0)*contrast + 128.0)
			g = clamp255((clamp255(g+delta)-128.0)*contrast + 128.0)
			bl = clamp255((clamp255(bl+delta)-128.0)*contrast + 128.0)

			idx := (y*w + x) * 3
			buf[idx] = r
			buf[idx+1] = g
			buf[idx+2] = bl
		}
	}

	out := image.NewRGBA(image.Rect(0, 0, w, h))
	kernel := diffusionKernels[opts.Dither]
	strength := opts.Strength

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := (y*w + x) * 3
			r, g, bl := buf[idx], buf[idx+1], buf[idx+2]

			if opts.Dither == "bayer" {
				thresh := (float64(bayer8x8[y%8][x%8]) / 64.0) * 255.0
				shift := (thresh - 127.5) * strength
				r = clamp255(r + shift)
				g = clamp255(g + shift)
				bl = clamp255(bl + shift)
			}

			chosen := matchPalette(r, g, bl, opts.ColorMode)
			out.SetRGBA(x, y, chosen)

			if len(kernel) > 0 && strength != 0 {
				errR := (r - float64(chosen.R)) * strength
				errG := (g - float64(chosen.G)) * strength
				errB := (bl - float64(chosen.B)) * strength
				for _, tap := range kernel {
					nx, ny := x+tap.dx, y+tap.dy
					if nx < 0 || nx >= w || ny < 0 || ny >= h {
						continue
					}
					nidx := (ny*w + nx) * 3
					buf[nidx] = clamp255(buf[nidx] + errR*tap.weight)
					buf[nidx+1] = clamp255(buf[nidx+1] + errG*tap.weight)
					buf[nidx+2] = clamp255(buf[nidx+2] + errB*tap.weight)
				}
			}
		}
	}

	return out
}

func matchPalette(r, g, b float64, mode ColorMode) color.RGBA {
	if mode == ColorModeBW {
		luma := 0.299*r + 0.587*g + 0.114*b
		if luma < 128.0 {
			return paletteBlack
		}
		return paletteWhite
	}

	// BWR Euclidean RGB distance matching epdiy.cn's findClosestColor("BWR")
	dBlack := r*r + g*g + b*b
	dWhite := (r-255)*(r-255) + (g-255)*(g-255) + (b-255)*(b-255)
	dRed := (r-255)*(r-255) + g*g + b*b

	if dRed <= dBlack && dRed <= dWhite {
		return paletteRed
	}
	if dBlack <= dWhite {
		return paletteBlack
	}
	return paletteWhite
}

func clamp255(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}
