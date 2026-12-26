package web

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"epd-todo/internal/ble"
	"epd-todo/internal/config"
	"epd-todo/internal/holiday"
	"epd-todo/internal/render"
	"epd-todo/internal/scheduler"
	"epd-todo/internal/vikunja"
)

type stubFetcher struct{}

func (stubFetcher) ListOpenTasks(ctx context.Context, projectIDs []int64, now time.Time) ([]vikunja.Task, error) {
	return []vikunja.Task{
		{ID: 1, Title: "Web预览任务", Priority: 2, ProjectName: "工作", DueDate: now, HasDueDate: true},
	}, nil
}

type stubPusher struct {
	pushCalls int
}

func (p *stubPusher) TestConnection(ctx context.Context, name, addr string) (ble.DeviceInfo, error) {
	return ble.DeviceInfo{Name: name, Version: "v1.10-gr5513", MTU: 244, SlotCount: 7}, nil
}

func (p *stubPusher) PushImage(
	ctx context.Context,
	name, addr string,
	slot int,
	renderFn func(ble.DeviceInfo) ([]byte, []byte, error),
) (ble.DeviceInfo, error) {
	p.pushCalls++
	if _, _, err := renderFn(ble.DeviceInfo{Name: name, MTU: 244}); err != nil {
		return ble.DeviceInfo{}, err
	}
	return ble.DeviceInfo{Name: name, Version: "v1.10-gr5513", MTU: 244, SlotCount: 7}, nil
}

func newTestServer(t *testing.T) (*Server, *config.Store, *stubPusher) {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"), filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.VikunjaURL = "https://todo.local"
	cfg.VikunjaToken = "tk_test"
	if err := store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	fonts, err := render.LoadFonts("")
	if err != nil {
		t.Fatalf("LoadFonts: %v", err)
	}
	hol := holiday.NewService(filepath.Join(dir, "data"), nil)
	pusher := &stubPusher{}
	sched := scheduler.NewService(store, hol, fonts, pusher, func(url, token, proxyURL string) scheduler.TaskFetcher {
		return stubFetcher{}
	})

	srv := NewServer(store, sched, hol, func(ctx context.Context, baseURL, token, proxyURL string) ([]vikunja.Project, error) {
		return []vikunja.Project{{ID: 1, Title: "工作"}, {ID: 2, Title: "任务"}}, nil
	})
	return srv, store, pusher
}

func TestServer_ConfigRoundTripAndStatus(t *testing.T) {
	srv, _, _ := newTestServer(t)
	h := srv.Handler()

	// GET /
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "epd-todo") {
		t.Fatalf("GET / = %d, expected HTML with epd-todo", rec.Code)
	}

	// PUT /api/config
	updated := config.DefaultConfig()
	updated.VikunjaURL = "https://todo.local"
	updated.VikunjaToken = "tk_test"
	updated.PollIntervalMinutes = 30
	updated.MaxTasks = 6
	updated.Image.Dither = "atkinson"
	body, _ := json.Marshal(updated)

	putReq := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(body))
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/config = %d: %s", putRec.Code, putRec.Body.String())
	}

	// GET /api/config
	getReq := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/config = %d", getRec.Code)
	}
	var got config.Config
	if err := json.NewDecoder(getRec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.PollIntervalMinutes != 30 || got.MaxTasks != 6 || got.Image.Dither != "atkinson" {
		t.Fatalf("unexpected saved config: %+v", got)
	}

	// GET /api/status and /api/vikunja/projects
	stRec := httptest.NewRecorder()
	h.ServeHTTP(stRec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if stRec.Code != http.StatusOK || !strings.Contains(stRec.Body.String(), `"auto_sync"`) {
		t.Fatalf("GET /api/status = %d: %s", stRec.Code, stRec.Body.String())
	}

	prRec := httptest.NewRecorder()
	h.ServeHTTP(prRec, httptest.NewRequest(http.MethodGet, "/api/vikunja/projects", nil))
	if prRec.Code != http.StatusOK || !strings.Contains(prRec.Body.String(), "工作") {
		t.Fatalf("GET /api/vikunja/projects = %d: %s", prRec.Code, prRec.Body.String())
	}
}

func TestServer_PreviewPNG(t *testing.T) {
	srv, _, _ := newTestServer(t)
	h := srv.Handler()

	req := httptest.NewRequest(http.MethodGet, "/api/preview.png?dither=none&contrast=1.1", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/preview.png = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
	img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("png.Decode err: %v", err)
	}
	if img.Bounds().Dx() != 400 || img.Bounds().Dy() != 300 {
		t.Fatalf("preview bounds = %v, want 400x300", img.Bounds())
	}
}

func TestServer_CustomImagePushDoesNotMutateTodoConfig(t *testing.T) {
	// Review Focus #5: POST /api/push-image must NOT mutate persisted Todo config or AutoSync.
	srv, store, pusher := newTestServer(t)
	h := srv.Handler()

	sample := image.NewRGBA(image.Rect(0, 0, 80, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 80; x++ {
			sample.SetRGBA(x, y, color.RGBA{R: 180, G: 90, B: 60, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, sample); err != nil {
		t.Fatal(err)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "photo.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(pngBuf.Bytes())
	_ = mw.WriteField("dither", "floydSteinberg")
	_ = mw.WriteField("contrast", "1.2")
	_ = mw.WriteField("brightness", "1.1")
	_ = mw.WriteField("strength", "1.0")
	_ = mw.WriteField("colorMode", "BWR")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/push-image", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/push-image = %d: %s", rec.Code, rec.Body.String())
	}
	if pusher.pushCalls != 1 {
		t.Fatalf("pushCalls = %d, want 1", pusher.pushCalls)
	}

	cfg := store.GetConfig()
	if cfg.Image.Dither != "none" || cfg.Image.Contrast != 1.0 || cfg.Image.Brightness != 1.0 || !cfg.AutoSync {
		t.Fatalf("custom image push mutated Todo config: %+v", cfg)
	}
}

func TestServer_FontPathHotReloadValidation(t *testing.T) {
	srv, store, _ := newTestServer(t)
	h := srv.Handler()

	// Invalid font path must return 400 and leave saved config intact.
	badCfg := store.GetConfig()
	badCfg.FontPath = filepath.Join(t.TempDir(), "does-not-exist.ttf")
	badBody, _ := json.Marshal(badCfg)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(badBody)))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("PUT invalid font_path = %d, want 400: %s", badRec.Code, badRec.Body.String())
	}
	if store.GetConfig().FontPath != "" {
		t.Fatalf("failed PUT mutated FontPath: %q", store.GetConfig().FontPath)
	}

	// Valid custom font path must succeed and render preview cleanly.
	customCfg := store.GetConfig()
	customCfg.FontPath = filepath.Join("..", "render", "fonts", "ChillBitmap_16px.ttf")
	customBody, _ := json.Marshal(customCfg)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(customBody)))
	if okRec.Code != http.StatusOK {
		t.Fatalf("PUT valid font_path = %d: %s", okRec.Code, okRec.Body.String())
	}

	prevRec := httptest.NewRecorder()
	h.ServeHTTP(prevRec, httptest.NewRequest(http.MethodGet, "/api/preview.png", nil))
	if prevRec.Code != http.StatusOK {
		t.Fatalf("GET /api/preview.png after custom font = %d: %s", prevRec.Code, prevRec.Body.String())
	}

	// Clearing font_path must hot-reload back to embedded pixel fonts.
	clearCfg := store.GetConfig()
	clearCfg.FontPath = ""
	clearBody, _ := json.Marshal(clearCfg)
	clrRec := httptest.NewRecorder()
	h.ServeHTTP(clrRec, httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(clearBody)))
	if clrRec.Code != http.StatusOK {
		t.Fatalf("PUT cleared font_path = %d: %s", clrRec.Code, clrRec.Body.String())
	}
}
