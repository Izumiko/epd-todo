package render

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
)

type faceKey struct {
	size float64
	bold bool
}

// FontSet manages loaded OpenType fonts and caches sized font.Face instances.
type FontSet struct {
	regular *opentype.Font
	bold    *opentype.Font
	mu      sync.Mutex
	faces   map[faceKey]font.Face
}

// LoadFonts loads Chinese-capable TTF/OTF/TTC fonts from customPath or OS defaults.
func LoadFonts(customPath string) (*FontSet, error) {
	if p := strings.TrimSpace(customPath); p != "" {
		f, err := parseFontFile(p)
		if err != nil {
			return nil, fmt.Errorf("load custom font %s: %w", p, err)
		}
		return &FontSet{
			regular: f,
			bold:    f,
			faces:   make(map[faceKey]font.Face),
		}, nil
	}

	regCandidates, boldCandidates := defaultFontCandidates()
	reg, regPath, err := loadFirstAvailable(regCandidates)
	if err != nil {
		return nil, fmt.Errorf("no usable regular Chinese font found: %w", err)
	}
	bold, _, boldErr := loadFirstAvailable(boldCandidates)
	if boldErr != nil {
		bold = reg
		_ = regPath
	}

	return &FontSet{
		regular: reg,
		bold:    bold,
		faces:   make(map[faceKey]font.Face),
	}, nil
}

// Face returns a cached font.Face for the given pixel size and weight.
func (f *FontSet) Face(size float64, bold bool) (font.Face, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	key := faceKey{size: size, bold: bold}
	if fc, ok := f.faces[key]; ok {
		return fc, nil
	}

	src := f.regular
	if bold && f.bold != nil {
		src = f.bold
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

func defaultFontCandidates() (regular []string, bold []string) {
	switch runtime.GOOS {
	case "windows":
		winFonts := filepath.Join(os.Getenv("WINDIR"), "Fonts")
		if winFonts == "Fonts" {
			winFonts = `C:\Windows\Fonts`
		}
		regular = []string{
			filepath.Join(winFonts, "msyh.ttc"),
			filepath.Join(winFonts, "simhei.ttf"),
			filepath.Join(winFonts, "simsun.ttc"),
		}
		bold = []string{
			filepath.Join(winFonts, "msyhbd.ttc"),
			filepath.Join(winFonts, "simhei.ttf"),
		}
	default:
		regular = []string{
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/truetype/noto/NotoSansCJKsc-Regular.otf",
			"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
			"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
			"/usr/share/fonts/wenquanyi/wqy-zenhei/wqy-zenhei.ttc",
		}
		bold = []string{
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Bold.ttc",
			"/usr/share/fonts/truetype/noto/NotoSansCJKsc-Bold.otf",
			"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Bold.ttc",
		}
	}
	return regular, bold
}

func loadFirstAvailable(paths []string) (*opentype.Font, string, error) {
	var errs []error
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		f, err := parseFontFile(p)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		return f, p, nil
	}
	if len(errs) > 0 {
		return nil, "", errors.Join(errs...)
	}
	return nil, "", errors.New("checked OS font paths did not exist")
}

func parseFontFile(path string) (*opentype.Font, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(filepath.Ext(path), ".ttc") {
		coll, err := opentype.ParseCollection(data)
		if err != nil {
			return nil, err
		}
		return coll.Font(0)
	}
	f, err := opentype.Parse(data)
	if err != nil {
		if coll, cerr := opentype.ParseCollection(data); cerr == nil {
			return coll.Font(0)
		}
		return nil, err
	}
	return f, nil
}
