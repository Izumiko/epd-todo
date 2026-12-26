package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ImageConfig defines canvas size and epdiy.cn-style image tuning parameters.
type ImageConfig struct {
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	ColorMode  string  `json:"color_mode"`
	Dither     string  `json:"dither"`
	Strength   float64 `json:"strength"`
	Brightness float64 `json:"brightness"`
	Contrast   float64 `json:"contrast"`
}

// Config holds user-editable daemon configuration persisted in config.json.
type Config struct {
	ListenAddr          string      `json:"listen_addr"`
	AutoSync            bool        `json:"auto_sync"`
	PollIntervalMinutes int         `json:"poll_interval_minutes"`
	DeviceName          string      `json:"device_name"`
	DeviceAddress       string      `json:"device_address"`
	Slot                int         `json:"slot"`
	VikunjaURL          string      `json:"vikunja_url"`
	VikunjaToken        string      `json:"vikunja_token"`
	ProxyURL            string      `json:"proxy_url"`
	ProjectIDs          []int64     `json:"project_ids"`
	MaxTasks            int         `json:"max_tasks"`
	FontPath            string      `json:"font_path"`
	Image               ImageConfig `json:"image"`
}

// State holds runtime daemon telemetry persisted in state.json.
type State struct {
	LastDigest        string    `json:"last_digest"`
	LastPushAt        time.Time `json:"last_push_at"`
	LastSyncAt        time.Time `json:"last_sync_at"`
	LastBatteryMv     int       `json:"last_battery_mv"`
	LastDeviceVersion string    `json:"last_device_version"`
	LastSlotCount     int       `json:"last_slot_count"`
	LastError         string    `json:"last_error"`
}

// DefaultConfig returns sensible defaults for a 4.2" BWR NRF_EPD_9D05 display.
func DefaultConfig() Config {
	return Config{
		ListenAddr:          "127.0.0.1:8080",
		AutoSync:            true,
		PollIntervalMinutes: 15,
		DeviceName:          "NRF_EPD_9D05",
		Slot:                0,
		MaxTasks:            8,
		Image: ImageConfig{
			Width:      400,
			Height:     300,
			ColorMode:  "BWR",
			Dither:     "none",
			Strength:   1.0,
			Brightness: 1.0,
			Contrast:   1.0,
		},
	}
}

// Store provides thread-safe access and atomic JSON persistence for Config and State.
type Store struct {
	mu         sync.RWMutex
	configPath string
	statePath  string
	cfg        Config
	state      State
}

// NewStore loads configPath and statePath (using defaults if missing).
func NewStore(configPath, statePath string) (*Store, error) {
	s := &Store{
		configPath: configPath,
		statePath:  statePath,
		cfg:        DefaultConfig(),
	}

	if data, err := os.ReadFile(configPath); err == nil {
		loaded := DefaultConfig()
		if err := json.Unmarshal(data, &loaded); err != nil {
			return nil, fmt.Errorf("parse %s: %w", configPath, err)
		}
		if err := validateAndNormalize(&loaded); err != nil {
			return nil, fmt.Errorf("invalid config in %s: %w", configPath, err)
		}
		s.cfg = loaded
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", configPath, err)
	}

	if data, err := os.ReadFile(statePath); err == nil {
		if err := json.Unmarshal(data, &s.state); err != nil {
			return nil, fmt.Errorf("parse %s: %w", statePath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", statePath, err)
	}

	return s, nil
}

// GetConfig returns a copy of the current configuration.
func (s *Store) GetConfig() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.cfg
	if len(s.cfg.ProjectIDs) > 0 {
		cp.ProjectIDs = append([]int64(nil), s.cfg.ProjectIDs...)
	}
	return cp
}

// SaveConfig validates and atomically writes cfg to disk.
func (s *Store) SaveConfig(cfg Config) error {
	if err := validateAndNormalize(&cfg); err != nil {
		return err
	}
	cp := cfg
	if len(cfg.ProjectIDs) > 0 {
		cp.ProjectIDs = append([]int64(nil), cfg.ProjectIDs...)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeJSONAtomic(s.configPath, cp); err != nil {
		return err
	}
	s.cfg = cp
	return nil
}

// GetState returns a copy of the current runtime state.
func (s *Store) GetState() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

// UpdateState applies fn to the state and persists it atomically.
func (s *Store) UpdateState(fn func(*State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	fn(&next)
	if err := writeJSONAtomic(s.statePath, next); err != nil {
		return err
	}
	s.state = next
	return nil
}

func validateAndNormalize(cfg *Config) error {
	cfg.ListenAddr = strings.TrimSpace(cfg.ListenAddr)
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:8080"
	}
	cfg.VikunjaURL = strings.TrimRight(strings.TrimSpace(cfg.VikunjaURL), "/")
	cfg.VikunjaToken = strings.TrimSpace(cfg.VikunjaToken)
	cfg.ProxyURL = strings.TrimSpace(cfg.ProxyURL)
	if cfg.ProxyURL != "" {
		u, err := url.Parse(cfg.ProxyURL)
		if err != nil || u.Host == "" {
			return fmt.Errorf("invalid proxy_url %q", cfg.ProxyURL)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			return fmt.Errorf("unsupported proxy_url scheme %q (use http/https/socks5)", u.Scheme)
		}
	}
	cfg.DeviceName = strings.TrimSpace(cfg.DeviceName)
	cfg.DeviceAddress = strings.TrimSpace(cfg.DeviceAddress)
	cfg.FontPath = strings.TrimSpace(cfg.FontPath)

	if cfg.PollIntervalMinutes < 1 || cfg.PollIntervalMinutes > 1440 {
		return fmt.Errorf("poll_interval_minutes must be between 1 and 1440, got %d", cfg.PollIntervalMinutes)
	}
	if cfg.MaxTasks < 1 || cfg.MaxTasks > 20 {
		return fmt.Errorf("max_tasks must be between 1 and 20, got %d", cfg.MaxTasks)
	}
	if cfg.Slot < -1 || cfg.Slot > 15 {
		return fmt.Errorf("slot must be between -1 and 15, got %d", cfg.Slot)
	}
	if cfg.Image.Width <= 0 || cfg.Image.Width > 2000 || cfg.Image.Height <= 0 || cfg.Image.Height > 2000 {
		return fmt.Errorf("invalid image dimensions %dx%d", cfg.Image.Width, cfg.Image.Height)
	}
	switch cfg.Image.ColorMode {
	case "BWR", "BW":
	default:
		return fmt.Errorf("unsupported color_mode %q", cfg.Image.ColorMode)
	}
	switch cfg.Image.Dither {
	case "none", "floydSteinberg", "atkinson", "bayer", "stucki", "jarvis":
	default:
		return fmt.Errorf("unsupported dither algorithm %q", cfg.Image.Dither)
	}
	if cfg.Image.Strength < 0.0 || cfg.Image.Strength > 2.0 {
		return fmt.Errorf("strength must be in [0.0, 2.0], got %v", cfg.Image.Strength)
	}
	if cfg.Image.Brightness < 0.5 || cfg.Image.Brightness > 1.5 {
		return fmt.Errorf("brightness must be in [0.5, 1.5], got %v", cfg.Image.Brightness)
	}
	if cfg.Image.Contrast < 0.5 || cfg.Image.Contrast > 2.0 {
		return fmt.Errorf("contrast must be in [0.5, 2.0], got %v", cfg.Image.Contrast)
	}
	return nil
}

// NewHTTPClient creates an http.Client using proxyURL when non-empty (http/https/socks5),
// or falling back to environment proxy variables otherwise.
func NewHTTPClient(proxyURL string, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if raw := strings.TrimSpace(proxyURL); raw != "" {
		if u, err := url.Parse(raw); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

func writeJSONAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create dir %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp to %s: %w", path, err)
	}
	cleanup = false
	return nil
}
