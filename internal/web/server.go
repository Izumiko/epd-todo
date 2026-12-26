package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"

	"epd-todo/internal/config"
	"epd-todo/internal/holiday"
	"epd-todo/internal/render"
	"epd-todo/internal/scheduler"
	"epd-todo/internal/vikunja"
)

//go:embed static/*
var staticFS embed.FS

// Server exposes the embedded Web UI and JSON/PNG control endpoints.
type Server struct {
	store      *config.Store
	sched      *scheduler.Service
	holidays   *holiday.Service
	projectsFn func(ctx context.Context, baseURL, token, proxyURL string) ([]vikunja.Project, error)
}

// NewServer constructs a web Server.
func NewServer(
	store *config.Store,
	sched *scheduler.Service,
	holidays *holiday.Service,
	projectsFn func(ctx context.Context, baseURL, token, proxyURL string) ([]vikunja.Project, error),
) *Server {
	return &Server{
		store:      store,
		sched:      sched,
		holidays:   holidays,
		projectsFn: projectsFn,
	}
}

// Handler builds the HTTP router for API endpoints and embedded static assets.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/vikunja/projects", s.handleProjects)
	mux.HandleFunc("/api/preview.png", s.handlePreview)
	mux.HandleFunc("/api/push", s.handlePush)
	mux.HandleFunc("/api/push-image", s.handlePushImage)
	mux.HandleFunc("/api/ble/test", s.handleBLETest)
	mux.HandleFunc("/api/holidays/refresh", s.handleHolidaysRefresh)
	mux.HandleFunc("/api/status", s.handleStatus)

	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	mux.Handle("/", http.FileServer(http.FS(sub)))
	return mux
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.store.GetConfig())
	case http.MethodPut:
		var cfg config.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeError(w, http.StatusBadRequest, "JSON 解析失败: "+err.Error())
			return
		}
		prev := s.store.GetConfig()
		fontChanged := strings.TrimSpace(cfg.FontPath) != strings.TrimSpace(prev.FontPath)
		if fontChanged {
			if err := s.sched.ReloadFonts(strings.TrimSpace(cfg.FontPath)); err != nil {
				writeError(w, http.StatusBadRequest, "加载自定义字体失败: "+err.Error())
				return
			}
		}
		if err := s.store.SaveConfig(cfg); err != nil {
			if fontChanged {
				_ = s.sched.ReloadFonts(prev.FontPath)
			}
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.sched.InvalidateTaskCache()
		writeJSON(w, http.StatusOK, s.store.GetConfig())
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	cfg := s.store.GetConfig()
	baseURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if baseURL == "" {
		baseURL = cfg.VikunjaURL
	}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		token = cfg.VikunjaToken
	}
	proxyURL := strings.TrimSpace(r.URL.Query().Get("proxy"))
	if proxyURL == "" {
		proxyURL = cfg.ProxyURL
	}
	if baseURL == "" || token == "" {
		writeError(w, http.StatusBadRequest, "请先填写 Vikunja 地址和 API Token")
		return
	}
	if s.projectsFn == nil {
		writeError(w, http.StatusInternalServerError, "projects loader unavailable")
		return
	}
	projects, err := s.projectsFn(r.Context(), baseURL, token, proxyURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "加载 Vikunja 项目失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, projects)
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	override := parseTuneOverride(r)
	img, err := s.sched.RenderPreview(r.Context(), override)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handlePush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := s.sched.SyncAndPush(r.Context(), true); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"state": s.store.GetState(),
	})
}

func (s *Server) handlePushImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "解析上传表单失败: "+err.Error())
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "请选择要推送的图片文件")
		return
	}
	defer file.Close()

	src, _, err := image.Decode(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无法解码图片（支持 PNG/JPG/GIF/BMP/WEBP）: "+err.Error())
		return
	}

	cfg := s.store.GetConfig()
	opts := render.TuneOptions{
		Width:      parseIntOr(r.FormValue("width"), cfg.Image.Width),
		Height:     parseIntOr(r.FormValue("height"), cfg.Image.Height),
		ColorMode:  render.ColorMode(defaultIfEmpty(r.FormValue("colorMode"), cfg.Image.ColorMode)),
		Dither:     defaultIfEmpty(r.FormValue("dither"), "floydSteinberg"),
		Strength:   parseFloatOr(r.FormValue("strength"), 1.0),
		Brightness: parseFloatOr(r.FormValue("brightness"), 1.0),
		Contrast:   parseFloatOr(r.FormValue("contrast"), 1.2),
	}
	if opts.ColorMode != render.ColorModeBWR && opts.ColorMode != render.ColorModeBW {
		writeError(w, http.StatusBadRequest, "不支持的颜色模式")
		return
	}

	cropX := parseIntOr(r.FormValue("cropX"), 0)
	cropY := parseIntOr(r.FormValue("cropY"), 0)
	cropW := parseIntOr(r.FormValue("cropW"), 0)
	cropH := parseIntOr(r.FormValue("cropH"), 0)

	resized := render.ResizeAndCrop(src, opts.Width, opts.Height, cropX, cropY, cropW, cropH)
	if err := s.sched.PushCustomImage(r.Context(), resized, opts); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"state": s.store.GetState(),
	})
}

func (s *Server) handleBLETest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	info, err := s.sched.TestBLE(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleHolidaysRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	year := time.Now().Year()
	errCur := s.holidays.ForceRefresh(r.Context(), year)
	errNext := s.holidays.ForceRefresh(r.Context(), year+1)
	if errCur != nil && errNext != nil {
		writeError(w, http.StatusBadGateway, errors.Join(errCur, errNext).Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "year": year})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"state":     s.store.GetState(),
		"auto_sync": s.store.GetConfig().AutoSync,
		"logs":      s.sched.Logs(),
	})
}

func parseTuneOverride(r *http.Request) *render.TuneOptions {
	q := r.URL.Query()
	if len(q) == 0 {
		return nil
	}
	out := &render.TuneOptions{
		Strength: -1,
	}
	hasAny := false
	if v := q.Get("width"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 2000 {
			out.Width = n
			hasAny = true
		}
	}
	if v := q.Get("height"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 2000 {
			out.Height = n
			hasAny = true
		}
	}
	if v := q.Get("colorMode"); v == "BWR" || v == "BW" {
		out.ColorMode = render.ColorMode(v)
		hasAny = true
	}
	if v := q.Get("dither"); v != "" {
		out.Dither = v
		hasAny = true
	}
	if v := q.Get("strength"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f <= 2.0 {
			out.Strength = f
			hasAny = true
		}
	}
	if v := q.Get("brightness"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0.5 && f <= 1.5 {
			out.Brightness = f
			hasAny = true
		}
	}
	if v := q.Get("contrast"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0.5 && f <= 2.0 {
			out.Contrast = f
			hasAny = true
		}
	}
	if !hasAny {
		return nil
	}
	return out
}

func parseIntOr(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}

func parseFloatOr(s string, def float64) float64 {
	if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
		return f
	}
	return def
}

func defaultIfEmpty(s, def string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
