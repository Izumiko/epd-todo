package config

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestStore_DefaultsOnMissingFiles(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "config.json"), filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("NewStore err: %v", err)
	}

	cfg := store.GetConfig()
	if cfg.ListenAddr != "127.0.0.1:8080" {
		t.Fatalf("ListenAddr = %q, want 127.0.0.1:8080", cfg.ListenAddr)
	}
	if !cfg.AutoSync {
		t.Fatalf("AutoSync = false, want true")
	}
	if cfg.PollIntervalMinutes != 15 {
		t.Fatalf("PollIntervalMinutes = %d, want 15", cfg.PollIntervalMinutes)
	}
	if cfg.DeviceName != "NRF_EPD_9D05" {
		t.Fatalf("DeviceName = %q, want NRF_EPD_9D05", cfg.DeviceName)
	}
	if cfg.MaxTasks != 8 {
		t.Fatalf("MaxTasks = %d, want 8", cfg.MaxTasks)
	}
	if cfg.Image.Width != 400 || cfg.Image.Height != 300 || cfg.Image.ColorMode != "BWR" || cfg.Image.Dither != "none" {
		t.Fatalf("unexpected default ImageConfig: %+v", cfg.Image)
	}
}

func TestStore_SaveAndReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "sub", "config.json")
	statePath := filepath.Join(dir, "sub", "state.json")

	store, err := NewStore(cfgPath, statePath)
	if err != nil {
		t.Fatalf("NewStore err: %v", err)
	}

	want := DefaultConfig()
	want.VikunjaURL = "https://todo.example.com/"
	want.VikunjaToken = "tk_abc123"
	want.ProxyURL = "http://127.0.0.1:7890"
	want.ProjectIDs = []int64{2, 5}
	want.PollIntervalMinutes = 10
	want.AutoSync = false
	want.Image.Dither = "floydSteinberg"
	want.Image.Contrast = 1.2

	if err := store.SaveConfig(want); err != nil {
		t.Fatalf("SaveConfig err: %v", err)
	}

	now := time.Date(2026, 12, 26, 21, 30, 0, 0, time.UTC)
	if err := store.UpdateState(func(s *State) {
		s.LastDigest = "deadbeef"
		s.LastPushAt = now
		s.LastDeviceVersion = "v1.10-gr5513"
		s.LastSlotCount = 7
	}); err != nil {
		t.Fatalf("UpdateState err: %v", err)
	}

	reloaded, err := NewStore(cfgPath, statePath)
	if err != nil {
		t.Fatalf("reload NewStore err: %v", err)
	}

	got := reloaded.GetConfig()
	if got.VikunjaURL != "https://todo.example.com" {
		t.Fatalf("VikunjaURL = %q, want trimmed trailing slash", got.VikunjaURL)
	}
	if got.VikunjaToken != "tk_abc123" || got.ProxyURL != "http://127.0.0.1:7890" || len(got.ProjectIDs) != 2 || got.ProjectIDs[1] != 5 {
		t.Fatalf("unexpected reloaded config: %+v", got)
	}
	if got.AutoSync {
		t.Fatalf("AutoSync = true, want false")
	}

	st := reloaded.GetState()
	if st.LastDigest != "deadbeef" || !st.LastPushAt.Equal(now) || st.LastSlotCount != 7 {
		t.Fatalf("unexpected reloaded state: %+v", st)
	}
}

func TestStore_ValidationErrors(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "config.json"), filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("NewStore err: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{
			name:   "poll interval zero",
			mutate: func(c *Config) { c.PollIntervalMinutes = 0 },
		},
		{
			name:   "poll interval too large",
			mutate: func(c *Config) { c.PollIntervalMinutes = 2000 },
		},
		{
			name:   "invalid color mode",
			mutate: func(c *Config) { c.Image.ColorMode = "RGB" },
		},
		{
			name:   "invalid dither",
			mutate: func(c *Config) { c.Image.Dither = "magic" },
		},
		{
			name:   "invalid contrast",
			mutate: func(c *Config) { c.Image.Contrast = 5.0 },
		},
		{
			name:   "invalid brightness",
			mutate: func(c *Config) { c.Image.Brightness = 0.1 },
		},
		{
			name:   "invalid max tasks",
			mutate: func(c *Config) { c.MaxTasks = 0 },
		},
		{
			name:   "invalid proxy scheme",
			mutate: func(c *Config) { c.ProxyURL = "ftp://127.0.0.1:21" },
		},
		{
			name:   "invalid proxy missing host",
			mutate: func(c *Config) { c.ProxyURL = "http://" },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.mutate(&cfg)
			if err := store.SaveConfig(cfg); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}

	// Valid socks5 proxy should succeed
	socks := DefaultConfig()
	socks.ProxyURL = "socks5://127.0.0.1:7891"
	if err := store.SaveConfig(socks); err != nil {
		t.Fatalf("valid socks5 proxy rejected: %v", err)
	}
}

func TestNewHTTPClient_RoutesViaProxy(t *testing.T) {
	var proxiedTarget string
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxiedTarget = r.URL.String()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied-ok"))
	}))
	defer proxySrv.Close()

	client := NewHTTPClient(proxySrv.URL, 5*time.Second)
	resp, err := client.Get("http://example.invalid/api/v1/projects")
	if err != nil {
		t.Fatalf("client.Get via proxy err: %v", err)
	}
	resp.Body.Close()

	if proxiedTarget != "http://example.invalid/api/v1/projects" {
		t.Fatalf("proxiedTarget = %q, want http://example.invalid/api/v1/projects", proxiedTarget)
	}
}
