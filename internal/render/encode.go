package render

import (
	"image"
	"math"
)

// ColorMode defines the e-ink display color mode.
type ColorMode string

const (
	ColorModeBWR ColorMode = "BWR"
	ColorModeBW  ColorMode = "BW"
)

// EncodePlanes packs an image into SSD1619 row-major MSB-first bit planes.
//
// Wire polarity (verified against epdiy.cn and tsl0922/EPD-nRF5 SSD16xx.c):
//   - BW plane:  1 = White, 0 = Black (round(0.299R + 0.587G + 0.114B) >= 140)
//   - Red plane: 0 = Red,   1 = Non-Red (R > 160 && R > G && R > B)
//
// For ColorModeBW, redPlane is nil.
func EncodePlanes(img image.Image, mode ColorMode) (bwPlane []byte, redPlane []byte) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	rowBytes := (w + 7) / 8
	planeSize := rowBytes * h

	bwPlane = make([]byte, planeSize)
	if mode == ColorModeBWR {
		redPlane = make([]byte, planeSize)
	}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r16, g16, b16, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			r := float64(r16 >> 8)
			g := float64(g16 >> 8)
			bl := float64(b16 >> 8)

			byteIdx := y*rowBytes + x/8
			bitMask := byte(1 << uint(7-(x%8)))

			luma := math.Round(0.299*r + 0.587*g + 0.114*bl)
			if luma >= 140 {
				bwPlane[byteIdx] |= bitMask
			}

			if redPlane != nil {
				isRed := r > 160 && r > g && r > bl
				if !isRed {
					redPlane[byteIdx] |= bitMask
				}
			}
		}
	}

	return bwPlane, redPlane
}

// CompressRLEChunks compresses raw plane bytes into BLE-MTU-sized RLE chunks
// matching epdiy.cn and tsl0922/EPD-nRF5 v1.10 rleCompressMTU.
//
// Token encoding:
//   - Repeat run (len 3..130): [0x80 | (len-3), value]
//   - Literal run (len 1..min(maxChunk-1, 128)): [len-1, bytes...]
func CompressRLEChunks(data []byte, maxChunk int) [][]byte {
	if len(data) == 0 {
		return nil
	}
	if maxChunk < 2 {
		maxChunk = 2
	}

	var chunks [][]byte
	cur := make([]byte, 0, maxChunk)
	flush := func() {
		if len(cur) > 0 {
			out := make([]byte, len(cur))
			copy(out, cur)
			chunks = append(chunks, out)
			cur = cur[:0]
		}
	}

	n := len(data)
	i := 0
	for i < n {
		runLen := 1
		for i+runLen < n && data[i+runLen] == data[i] && runLen < 130 {
			runLen++
		}

		if runLen >= 3 {
			if len(cur)+2 > maxChunk {
				flush()
			}
			cur = append(cur, byte(0x80|(runLen-3)), data[i])
			i += runLen
			continue
		}

		if maxChunk-len(cur) < 2 {
			flush()
		}
		availLit := maxChunk - len(cur) - 1
		if availLit > 128 {
			availLit = 128
		}

		litStart := i
		litLen := 0
		for i < n && litLen < availLit {
			if i+2 < n && data[i] == data[i+1] && data[i] == data[i+2] {
				break
			}
			i++
			litLen++
		}

		if litLen > 0 {
			cur = append(cur, byte(litLen-1))
			cur = append(cur, data[litStart:litStart+litLen]...)
		}
	}
	flush()

	return chunks
}
