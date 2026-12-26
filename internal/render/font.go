package render

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"unicode/utf16"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
)

//go:embed fonts/ChillBitmap_16px.ttf
var embeddedChillBitmap16 []byte

//go:embed fonts/fusion-pixel-12px-proportional-zh_hans.ttf
var embeddedFusionPixel12 []byte

// TextRole identifies a semantic typography slot on the e-ink Todo canvas.
type TextRole int

const (
	RoleHero     TextRole = iota // Header big date (MM月DD日)
	RoleBody                     // Lunar lines, Todo task titles, empty state
	RoleBadge                    // Left status badge (周六·休)
	RoleMeta                     // Sub-date, battery, device name, status summary/time, [project], due label
	RoleMetaBold                 // Priority tag (!中/!低/!高) & bold small metadata
)

// FontStyle pairs a sized font.Face with crisp 1-bit rasterization rules.
type FontStyle struct {
	Face      font.Face
	FauxBold  bool
	Threshold uint8
}

type fontSlot uint8

const (
	slotPixel16 fontSlot = iota
	slotPixel12
	slotRegular
	slotBold
)

type faceKey struct {
	slot fontSlot
	size float64
}

// FontSet manages embedded pixel bitmap fonts (default) or a user-supplied OpenType/TTC font.
type FontSet struct {
	isPixel       bool
	pixel16       *opentype.Font
	pixel12       *opentype.Font
	regular       *opentype.Font
	bold          *opentype.Font
	hasNativeBold bool
	mu            sync.Mutex
	faces         map[faceKey]font.Face
}

// LoadFonts loads the embedded pixel fonts when customPath is empty, or parses customPath
// (supporting TTF, OTF, TTC, and >256-subfont SuperTTC collections).
func LoadFonts(customPath string) (*FontSet, error) {
	if p := strings.TrimSpace(customPath); p != "" {
		reg, bold, hasBold, err := parseCustomFont(p)
		if err != nil {
			return nil, fmt.Errorf("load custom font %s: %w", p, err)
		}
		return &FontSet{
			isPixel:       false,
			regular:       reg,
			bold:          bold,
			hasNativeBold: hasBold,
			faces:         make(map[faceKey]font.Face),
		}, nil
	}

	p16, err := opentype.Parse(embeddedChillBitmap16)
	if err != nil {
		return nil, fmt.Errorf("parse embedded ChillBitmap 16px: %w", err)
	}
	p12, err := opentype.Parse(embeddedFusionPixel12)
	if err != nil {
		return nil, fmt.Errorf("parse embedded Fusion Pixel 12px: %w", err)
	}
	return &FontSet{
		isPixel: true,
		pixel16: p16,
		pixel12: p12,
		faces:   make(map[faceKey]font.Face),
	}, nil
}

// IsPixel reports whether this FontSet uses the built-in pixel bitmap fonts.
func (f *FontSet) IsPixel() bool {
	return f != nil && f.isPixel
}

// Style returns the resolved FontStyle (sized face, faux-bold flag, and 1-bit alpha threshold)
// for a semantic TextRole.
func (f *FontSet) Style(role TextRole) (FontStyle, error) {
	if f == nil {
		return FontStyle{}, errors.New("font set is nil")
	}
	if f.isPixel {
		switch role {
		case RoleHero:
			fc, err := f.faceFor(slotPixel12, 24)
			return FontStyle{Face: fc, Threshold: 128}, err
		case RoleBody, RoleBadge:
			fc, err := f.faceFor(slotPixel16, 16)
			return FontStyle{Face: fc, Threshold: 128}, err
		case RoleMeta, RoleMetaBold:
			fc, err := f.faceFor(slotPixel12, 12)
			return FontStyle{Face: fc, Threshold: 128}, err
		default:
			fc, err := f.faceFor(slotPixel16, 16)
			return FontStyle{Face: fc, Threshold: 128}, err
		}
	}

	switch role {
	case RoleHero:
		fc, err := f.faceFor(slotBold, 24)
		return FontStyle{Face: fc, FauxBold: !f.hasNativeBold, Threshold: 72}, err
	case RoleBody:
		fc, err := f.faceFor(slotRegular, 15)
		return FontStyle{Face: fc, Threshold: 72}, err
	case RoleBadge:
		fc, err := f.faceFor(slotBold, 14)
		return FontStyle{Face: fc, FauxBold: !f.hasNativeBold, Threshold: 72}, err
	case RoleMeta:
		fc, err := f.faceFor(slotRegular, 13)
		return FontStyle{Face: fc, Threshold: 72}, err
	case RoleMetaBold:
		fc, err := f.faceFor(slotBold, 13)
		return FontStyle{Face: fc, FauxBold: !f.hasNativeBold, Threshold: 72}, err
	default:
		fc, err := f.faceFor(slotRegular, 15)
		return FontStyle{Face: fc, Threshold: 72}, err
	}
}

func (f *FontSet) faceFor(slot fontSlot, size float64) (font.Face, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	key := faceKey{slot: slot, size: size}
	if fc, ok := f.faces[key]; ok {
		return fc, nil
	}

	var src *opentype.Font
	switch slot {
	case slotPixel16:
		src = f.pixel16
	case slotPixel12:
		src = f.pixel12
	case slotBold:
		if f.bold != nil {
			src = f.bold
		} else {
			src = f.regular
		}
	default:
		src = f.regular
	}
	if src == nil {
		return nil, fmt.Errorf("font slot %d not initialized", slot)
	}

	fc, err := opentype.NewFace(src, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return nil, err
	}
	f.faces[key] = fc
	return fc, nil
}

type ttcFontMeta struct {
	offset    uint32
	family    string
	subfamily string
}

func parseCustomFont(path string) (regular, bold *opentype.Font, hasNativeBold bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, false, err
	}
	if len(data) >= 12 && string(data[:4]) == "ttcf" {
		return parseTTC(data)
	}
	f, err := opentype.Parse(data)
	if err != nil {
		return nil, nil, false, err
	}
	return f, f, false, nil
}

// parseTTC parses a TrueType Collection (including >256-subfont SuperTTCs rejected by sfnt.ParseCollection)
// by inspecting each subfont's name table and extracting only the best Regular and Bold subfonts.
func parseTTC(data []byte) (regular, bold *opentype.Font, hasNativeBold bool, err error) {
	if len(data) < 12 || string(data[:4]) != "ttcf" {
		return nil, nil, false, errors.New("invalid TTC header")
	}
	numFonts := binary.BigEndian.Uint32(data[8:12])
	if numFonts == 0 {
		return nil, nil, false, errors.New("empty TTC collection")
	}
	if uint64(numFonts) > uint64(len(data)-12)/4 {
		return nil, nil, false, fmt.Errorf("TTC numFonts %d exceeds file bounds", numFonts)
	}

	metas := make([]ttcFontMeta, int(numFonts))
	for i := range metas {
		off := binary.BigEndian.Uint32(data[12+i*4:])
		fam, sub := readTTCFontMeta(data, off)
		metas[i] = ttcFontMeta{
			offset:    off,
			family:    fam,
			subfamily: sub,
		}
	}

	regIdx, boldIdx := selectTTCSubfonts(metas)

	regBytes, err := extractTTCFont(data, metas[regIdx].offset)
	if err != nil {
		return nil, nil, false, fmt.Errorf("extract TTC regular subfont %d: %w", regIdx, err)
	}
	regular, err = opentype.Parse(regBytes)
	if err != nil {
		return nil, nil, false, fmt.Errorf("parse TTC regular subfont %d: %w", regIdx, err)
	}

	if boldIdx >= 0 && boldIdx != regIdx {
		if boldBytes, berr := extractTTCFont(data, metas[boldIdx].offset); berr == nil {
			if bf, perr := opentype.Parse(boldBytes); perr == nil {
				return regular, bf, true, nil
			}
		}
	}
	return regular, regular, false, nil
}

func readTTCFontMeta(data []byte, fontOff uint32) (family, subfamily string) {
	if uint64(fontOff)+12 > uint64(len(data)) {
		return "", ""
	}
	off := int(fontOff)
	numTables := int(binary.BigEndian.Uint16(data[off+4:]))
	dirOff := off + 12
	if dirOff+numTables*16 > len(data) {
		return "", ""
	}

	var nameOff, nameLen uint32
	for i := 0; i < numTables; i++ {
		rec := data[dirOff+i*16:]
		if string(rec[:4]) == "name" {
			nameOff = binary.BigEndian.Uint32(rec[8:])
			nameLen = binary.BigEndian.Uint32(rec[12:])
			break
		}
	}
	if nameLen < 6 || uint64(nameOff)+uint64(nameLen) > uint64(len(data)) {
		return "", ""
	}

	tbl := data[int(nameOff) : int(nameOff)+int(nameLen)]
	count := int(binary.BigEndian.Uint16(tbl[2:]))
	strOff := int(binary.BigEndian.Uint16(tbl[4:]))
	if 6+count*12 > len(tbl) || strOff > len(tbl) {
		return "", ""
	}

	var fam1, sub2, fam16, sub17 string
	pick := func(cur, cand string, plat, lang uint16) string {
		cand = strings.TrimSpace(cand)
		if cand == "" {
			return cur
		}
		if plat == 3 && lang == 0x0409 {
			return cand
		}
		if cur == "" {
			return cand
		}
		return cur
	}

	for i := 0; i < count; i++ {
		rec := tbl[6+i*12:]
		plat := binary.BigEndian.Uint16(rec[0:])
		lang := binary.BigEndian.Uint16(rec[4:])
		nid := binary.BigEndian.Uint16(rec[6:])
		l := int(binary.BigEndian.Uint16(rec[8:]))
		o := int(binary.BigEndian.Uint16(rec[10:]))
		if strOff+o+l > len(tbl) {
			continue
		}
		s := decodeNameString(tbl[strOff+o:strOff+o+l], plat)
		switch nid {
		case 1:
			fam1 = pick(fam1, s, plat, lang)
		case 2:
			sub2 = pick(sub2, s, plat, lang)
		case 16:
			fam16 = pick(fam16, s, plat, lang)
		case 17:
			sub17 = pick(sub17, s, plat, lang)
		}
	}

	family = fam16
	if family == "" {
		family = fam1
	}
	subfamily = sub17
	if subfamily == "" {
		subfamily = sub2
	}
	return family, subfamily
}

func decodeNameString(b []byte, platformID uint16) string {
	switch platformID {
	case 0, 3:
		if len(b)%2 != 0 {
			return ""
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = binary.BigEndian.Uint16(b[i*2:])
		}
		return string(utf16.Decode(u))
	case 1:
		return string(b)
	default:
		return ""
	}
}

func selectTTCSubfonts(metas []ttcFontMeta) (regIdx, boldIdx int) {
	if len(metas) == 0 {
		return 0, -1
	}
	boldIdx = -1

	bestScore := -1 << 30
	for i, m := range metas {
		score := scoreRegularSubfont(m.family, m.subfamily)
		if score > bestScore {
			bestScore = score
			regIdx = i
		}
	}

	regFam := strings.ToLower(strings.TrimSpace(metas[regIdx].family))
	bestBoldScore := 0
	for i, m := range metas {
		if i == regIdx {
			continue
		}
		score := scoreBoldSubfont(regFam, m.family, m.subfamily)
		if score > bestBoldScore {
			bestBoldScore = score
			boldIdx = i
		}
	}
	return regIdx, boldIdx
}

func isItalicStyle(subLower string) bool {
	return strings.Contains(subLower, "italic") || strings.Contains(subLower, "oblique")
}

func isSimplifiedChineseFamily(famLower string) bool {
	return strings.HasSuffix(famLower, " sc") ||
		strings.Contains(famLower, " sc ") ||
		strings.Contains(famLower, "hans") ||
		strings.Contains(famLower, "yahei") ||
		strings.Contains(famLower, "simhei") ||
		strings.Contains(famLower, "simsun") ||
		strings.Contains(famLower, "song") ||
		strings.Contains(famLower, "pingfang sc")
}

func scoreRegularSubfont(family, subfamily string) int {
	fam := strings.ToLower(strings.TrimSpace(family))
	sub := strings.ToLower(strings.TrimSpace(subfamily))
	score := 0

	if isItalicStyle(sub) {
		score -= 2000
	}
	if isSimplifiedChineseFamily(fam) {
		score += 500
	}
	switch {
	case strings.Contains(fam, "gothic") || strings.Contains(fam, "sans"):
		score += 80
	case strings.Contains(fam, "ui"):
		score += 60
	case strings.Contains(fam, "mono") || strings.Contains(fam, "term") || strings.Contains(fam, "fixed") || strings.Contains(fam, "slab"):
		score -= 20
	}

	switch sub {
	case "regular", "normal", "":
		score += 400
	case "medium", "book":
		score += 200
	case "light", "semibold", "demibold":
		score += 50
	case "bold":
		score -= 100
	case "extralight", "thin", "heavy", "black":
		score -= 150
	}
	return score
}

func scoreBoldSubfont(targetFamLower, family, subfamily string) int {
	fam := strings.ToLower(strings.TrimSpace(family))
	sub := strings.ToLower(strings.TrimSpace(subfamily))
	if isItalicStyle(sub) {
		return 0
	}
	if targetFamLower != "" && fam != targetFamLower {
		return 0
	}
	switch sub {
	case "bold":
		return 300
	case "semibold", "demibold":
		return 200
	case "heavy", "black":
		return 100
	default:
		return 0
	}
}

// extractTTCFont extracts a single SFNT font starting at fontOff in a TTC buffer
// into a standalone SFNT byte slice by packing its tables sequentially.
func extractTTCFont(data []byte, fontOff uint32) ([]byte, error) {
	if uint64(fontOff)+12 > uint64(len(data)) {
		return nil, fmt.Errorf("subfont offset %d out of range", fontOff)
	}
	off := int(fontOff)
	numTables := int(binary.BigEndian.Uint16(data[off+4:]))
	if numTables == 0 {
		return nil, errors.New("subfont has zero tables")
	}
	dirStart := off + 12
	dirSize := numTables * 16
	if dirStart+dirSize > len(data) {
		return nil, errors.New("subfont table directory exceeds file bounds")
	}

	type tableEntry struct {
		recOffset int
		origOff   int
		length    int
		paddedLen int
	}
	entries := make([]tableEntry, numTables)
	totalBody := 0
	for i := 0; i < numTables; i++ {
		rec := data[dirStart+i*16:]
		tOff := binary.BigEndian.Uint32(rec[8:])
		tLen := binary.BigEndian.Uint32(rec[12:])
		if uint64(tOff)+uint64(tLen) > uint64(len(data)) {
			return nil, fmt.Errorf("table %q exceeds file bounds", string(rec[:4]))
		}
		pad := (int(tLen) + 3) &^ 3
		entries[i] = tableEntry{
			recOffset: dirStart + i*16,
			origOff:   int(tOff),
			length:    int(tLen),
			paddedLen: pad,
		}
		totalBody += pad
	}

	outHeader := 12 + dirSize
	out := make([]byte, outHeader+totalBody)
	copy(out[:outHeader], data[off:off+outHeader])

	writePos := outHeader
	for i, e := range entries {
		copy(out[writePos:writePos+e.length], data[e.origOff:e.origOff+e.length])
		outRec := out[12+i*16:]
		binary.BigEndian.PutUint32(outRec[8:], uint32(writePos))
		writePos += e.paddedLen
	}
	return out, nil
}
