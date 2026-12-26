package render

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

func newSolidRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestEncodePlanes_BWR_SolidColors(t *testing.T) {
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.RGBA{R: 0, G: 0, B: 0, A: 255}
	red := color.RGBA{R: 255, G: 0, B: 0, A: 255}

	t.Run("pure white", func(t *testing.T) {
		bw, rd := EncodePlanes(newSolidRGBA(400, 300, white), ColorModeBWR)
		if len(bw) != 15000 || len(rd) != 15000 {
			t.Fatalf("unexpected plane lengths: bw=%d red=%d", len(bw), len(rd))
		}
		for i := range bw {
			if bw[i] != 0xFF || rd[i] != 0xFF {
				t.Fatalf("byte %d: got bw=0x%02X red=0x%02X, want 0xFF/0xFF", i, bw[i], rd[i])
			}
		}
	})

	t.Run("pure black", func(t *testing.T) {
		bw, rd := EncodePlanes(newSolidRGBA(400, 300, black), ColorModeBWR)
		for i := range bw {
			if bw[i] != 0x00 || rd[i] != 0xFF {
				t.Fatalf("byte %d: got bw=0x%02X red=0x%02X, want 0x00/0xFF", i, bw[i], rd[i])
			}
		}
	})

	t.Run("pure red", func(t *testing.T) {
		bw, rd := EncodePlanes(newSolidRGBA(400, 300, red), ColorModeBWR)
		for i := range bw {
			if bw[i] != 0x00 || rd[i] != 0x00 {
				t.Fatalf("byte %d: got bw=0x%02X red=0x%02X, want 0x00/0x00", i, bw[i], rd[i])
			}
		}
	})

	t.Run("BW mode returns nil red plane", func(t *testing.T) {
		bw, rd := EncodePlanes(newSolidRGBA(400, 300, white), ColorModeBW)
		if len(bw) != 15000 || rd != nil {
			t.Fatalf("got bw=%d red=%v, want 15000/nil", len(bw), rd)
		}
	})
}

func TestEncodePlanes_BitOrderMSBFirst(t *testing.T) {
	img := newSolidRGBA(16, 2, color.RGBA{R: 0, G: 0, B: 0, A: 255})
	// Pixel (0,0) white -> bit 7 (0x80) of byte 0
	img.SetRGBA(0, 0, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	// Pixel (7,0) white -> bit 0 (0x01) of byte 0
	img.SetRGBA(7, 0, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	// Pixel (8,1) red -> bit 7 of byte 3 (row 1, byte 1) = 0 in red plane
	img.SetRGBA(8, 1, color.RGBA{R: 255, G: 0, B: 0, A: 255})

	bw, rd := EncodePlanes(img, ColorModeBWR)
	if bw[0] != 0x81 {
		t.Fatalf("bw[0] = 0x%02X, want 0x81", bw[0])
	}
	if bw[1] != 0x00 {
		t.Fatalf("bw[1] = 0x%02X, want 0x00", bw[1])
	}
	if rd[0] != 0xFF || rd[1] != 0xFF || rd[2] != 0xFF {
		t.Fatalf("unexpected non-red bytes: %X", rd[:3])
	}
	if rd[3] != 0x7F {
		t.Fatalf("rd[3] = 0x%02X, want 0x7F (bit 7 cleared for red)", rd[3])
	}
}

func decompressRLEChunks(t *testing.T, chunks [][]byte) []byte {
	t.Helper()
	var out []byte
	for ci, chunk := range chunks {
		for i := 0; i < len(chunk); {
			ctrl := chunk[i]
			i++
			if ctrl&0x80 != 0 {
				if i >= len(chunk) {
					t.Fatalf("chunk %d truncated repeat token", ci)
				}
				count := int(ctrl&0x7F) + 3
				val := chunk[i]
				i++
				for k := 0; k < count; k++ {
					out = append(out, val)
				}
			} else {
				count := int(ctrl&0x7F) + 1
				if i+count > len(chunk) {
					t.Fatalf("chunk %d truncated literal token: need %d have %d", ci, count, len(chunk)-i)
				}
				out = append(out, chunk[i:i+count]...)
				i += count
			}
		}
	}
	return out
}

func TestCompressRLEChunks_RoundTripAndMTU(t *testing.T) {
	cases := []struct {
		name     string
		data     []byte
		maxChunk int
	}{
		{
			name:     "all repeat",
			data:     bytes.Repeat([]byte{0xFF}, 500),
			maxChunk: 18,
		},
		{
			name: "all literal",
			data: func() []byte {
				b := make([]byte, 200)
				for i := range b {
					b[i] = byte(i * 7)
				}
				return b
			}(),
			maxChunk: 18,
		},
		{
			name: "mixed runs large MTU",
			data: append(
				append(bytes.Repeat([]byte{0xAA}, 135), []byte{1, 2, 3, 4, 5, 5, 6}...),
				bytes.Repeat([]byte{0x00}, 260)...,
			),
			maxChunk: 242,
		},
		{
			name:     "exact chunk boundary",
			data:     []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17},
			maxChunk: 18,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunks := CompressRLEChunks(tc.data, tc.maxChunk)
			for i, ch := range chunks {
				if len(ch) == 0 || len(ch) > tc.maxChunk {
					t.Fatalf("chunk %d size %d outside [1, %d]", i, len(ch), tc.maxChunk)
				}
			}
			got := decompressRLEChunks(t, chunks)
			if !bytes.Equal(got, tc.data) {
				t.Fatalf("round-trip mismatch: got len %d, want len %d", len(got), len(tc.data))
			}
		})
	}
}
