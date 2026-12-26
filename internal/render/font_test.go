package render

import (
	"encoding/binary"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func assertTopStrokeIntact(t *testing.T, style FontStyle, label string) {
	t.Helper()
	w, h := 32, 32
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillRect(img, 0, 0, w, h, paletteWhite)
	drawStyledText(img, style, 4, 22, "天", paletteBlack)

	firstRow := -1
	rowInk := make([]int, h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			px := img.RGBAAt(x, y)
			if px != paletteWhite && px != paletteBlack {
				t.Fatalf("%s: unexpected anti-aliased pixel %+v at (%d,%d)", label, px, x, y)
			}
			if px == paletteBlack {
				rowInk[y]++
				if firstRow == -1 {
					firstRow = y
				}
			}
		}
	}
	if firstRow == -1 {
		t.Fatalf("%s: rendered glyph '天' had zero ink pixels", label)
	}
	// Top horizontal bar of '天' should be wide (>= 5px) within the top 2 ink rows.
	topBarMax := rowInk[firstRow]
	if firstRow+1 < h && rowInk[firstRow+1] > topBarMax {
		topBarMax = rowInk[firstRow+1]
	}
	if topBarMax < 5 {
		t.Fatalf("%s: top horizontal bar of '天' truncated (firstRow=%d, rowInk=%v)", label, firstRow, rowInk[firstRow:min(h, firstRow+5)])
	}
}

func TestLoadFonts_EmbeddedPixelMode(t *testing.T) {
	fonts, err := LoadFonts("")
	if err != nil {
		t.Fatalf("LoadFonts(\"\") err: %v", err)
	}
	if !fonts.IsPixel() {
		t.Fatalf("expected IsPixel()=true for embedded default fonts")
	}

	roles := []TextRole{RoleHero, RoleBody, RoleBadge, RoleMeta, RoleMetaBold}
	for _, role := range roles {
		st, err := fonts.Style(role)
		if err != nil {
			t.Fatalf("Style(%d) err: %v", role, err)
		}
		if st.Face == nil {
			t.Fatalf("Style(%d) returned nil Face", role)
		}
	}

	// Render full sample string and ensure zero anti-aliased gray pixels
	img := image.NewRGBA(image.Rect(0, 0, 260, 48))
	fillRect(img, 0, 0, 260, 48, paletteWhite)
	bodyStyle, _ := fonts.Style(RoleBody)
	metaStyle, _ := fonts.Style(RoleMeta)
	drawStyledText(img, bodyStyle, 4, 20, "6天 星期六 硬件模拟器搭建", paletteBlack)
	drawStyledText(img, metaStyle, 4, 40, "6天 星期六 硬件模拟器搭建", paletteBlack)

	for y := 0; y < 48; y++ {
		for x := 0; x < 260; x++ {
			px := img.RGBAAt(x, y)
			if px != paletteWhite && px != paletteBlack {
				t.Fatalf("unexpected non-binary pixel %+v at (%d,%d)", px, x, y)
			}
		}
	}

	assertTopStrokeIntact(t, bodyStyle, "pixel RoleBody")
	assertTopStrokeIntact(t, metaStyle, "pixel RoleMeta")
}

func shiftSFNTTableOffsets(sfntBytes []byte, baseOff uint32) []byte {
	out := append([]byte(nil), sfntBytes...)
	numTables := int(binary.BigEndian.Uint16(out[4:6]))
	for i := 0; i < numTables; i++ {
		rec := out[12+i*16:]
		orig := binary.BigEndian.Uint32(rec[8:12])
		binary.BigEndian.PutUint32(rec[8:12], orig+baseOff)
	}
	return out
}

func TestParseTTC_SupportsOver256Subfonts(t *testing.T) {
	// Build a valid TTC containing 260 offset entries pointing to embedded SFNT fonts,
	// exceeding golang.org/x/image/font/sfnt.ParseCollection's 256-font limit.
	const numFonts = 260
	headerSize := 12 + numFonts*4
	font1Off := uint32(headerSize)
	font2Off := uint32(headerSize + len(embeddedFusionPixel12))

	buf := make([]byte, headerSize+len(embeddedFusionPixel12)+len(embeddedChillBitmap16))
	copy(buf[0:4], "ttcf")
	binary.BigEndian.PutUint32(buf[4:8], 0x00010000)
	binary.BigEndian.PutUint32(buf[8:12], numFonts)
	for i := 0; i < numFonts; i++ {
		off := font1Off
		if i == numFonts-1 {
			off = font2Off
		}
		binary.BigEndian.PutUint32(buf[12+i*4:], off)
	}
	copy(buf[font1Off:], shiftSFNTTableOffsets(embeddedFusionPixel12, font1Off))
	copy(buf[font2Off:], shiftSFNTTableOffsets(embeddedChillBitmap16, font2Off))

	reg, bold, hasBold, err := parseTTC(buf)
	if err != nil {
		t.Fatalf("parseTTC(>256 fonts) err: %v", err)
	}
	if reg == nil || bold == nil {
		t.Fatalf("expected non-nil fonts from parseTTC")
	}
	_ = hasBold

	// Also verify selectTTCSubfonts prefers Simplified Chinese Regular & matching Bold over ExtraLight/Italic.
	metas := []ttcFontMeta{
		{offset: 100, family: "Sarasa Gothic CL", subfamily: "ExtraLight"},
		{offset: 200, family: "Sarasa Gothic SC", subfamily: "Italic"},
		{offset: 300, family: "Sarasa Gothic SC", subfamily: "Regular"},
		{offset: 400, family: "Sarasa Gothic SC", subfamily: "Bold"},
		{offset: 500, family: "Sarasa Gothic TC", subfamily: "Regular"},
	}
	regIdx, boldIdx := selectTTCSubfonts(metas)
	if regIdx != 2 {
		t.Fatalf("selectTTCSubfonts regIdx = %d, want 2 (Sarasa Gothic SC Regular)", regIdx)
	}
	if boldIdx != 3 {
		t.Fatalf("selectTTCSubfonts boldIdx = %d, want 3 (Sarasa Gothic SC Bold)", boldIdx)
	}
}

func TestLoadFonts_CustomPaths(t *testing.T) {
	customTTF := filepath.Join("fonts", "ChillBitmap_16px.ttf")
	fonts, err := LoadFonts(customTTF)
	if err != nil {
		t.Fatalf("LoadFonts(%s) err: %v", customTTF, err)
	}
	if fonts.IsPixel() {
		t.Fatalf("expected IsPixel()=false for explicit custom path")
	}
	metaStyle, err := fonts.Style(RoleMeta)
	if err != nil {
		t.Fatalf("Style(RoleMeta) err: %v", err)
	}
	assertTopStrokeIntact(t, metaStyle, "custom ChillBitmap RoleMeta")

	if _, err := LoadFonts(filepath.Join(t.TempDir(), "nonexistent.ttf")); err == nil {
		t.Fatalf("expected error for missing custom font file")
	}

	// Optional OS / user font integration checks when present on the host machine.
	for _, candidate := range []string{
		`C:\Windows\Fonts\msyh.ttc`,
		`C:\Users\Songtao\AppData\Local\Microsoft\Windows\Fonts\Sarasa-SuperTTC-Unhinted.ttc`,
	} {
		if _, statErr := os.Stat(candidate); statErr != nil {
			continue
		}
		t.Run(filepath.Base(candidate), func(t *testing.T) {
			f, err := LoadFonts(candidate)
			if err != nil {
				t.Fatalf("LoadFonts(%s) err: %v", candidate, err)
			}
			if f.IsPixel() {
				t.Fatalf("expected IsPixel()=false")
			}
			st, err := f.Style(RoleMeta)
			if err != nil {
				t.Fatalf("Style(RoleMeta) err: %v", err)
			}
			assertTopStrokeIntact(t, st, filepath.Base(candidate)+" RoleMeta")
		})
	}
}

func TestDrawStyledText_FauxBoldWidensGlyph(t *testing.T) {
	fonts, err := LoadFonts(filepath.Join("fonts", "ChillBitmap_16px.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := fonts.Style(RoleMetaBold)
	if err != nil {
		t.Fatal(err)
	}
	if !st.FauxBold {
		t.Fatalf("expected FauxBold=true for single-weight TTF")
	}

	regStyle, _ := fonts.Style(RoleMeta)
	wReg := measureStyledText(regStyle, "!中")
	wBold := measureStyledText(st, "!中")
	if wBold != wReg+1 {
		t.Fatalf("expected FauxBold width %d = reg %d + 1", wBold, wReg)
	}

	img := image.NewRGBA(image.Rect(0, 0, 40, 24))
	fillRect(img, 0, 0, 40, 24, paletteWhite)
	drawStyledText(img, st, 2, 18, "!中", color.RGBA{R: 255, G: 0, B: 0, A: 255})
	redCount := 0
	for y := 0; y < 24; y++ {
		for x := 0; x < 40; x++ {
			if img.RGBAAt(x, y) == paletteRed {
				redCount++
			}
		}
	}
	if redCount == 0 {
		t.Fatalf("expected red pixels from FauxBold drawStyledText")
	}
}
