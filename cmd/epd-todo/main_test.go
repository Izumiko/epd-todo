package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"epd-todo/internal/config"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("invalid handle")
}

func TestWebUIURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"127.0.0.1:8080", "http://127.0.0.1:8080"},
		{":8080", "http://127.0.0.1:8080"},
		{"0.0.0.0:9090", "http://127.0.0.1:9090"},
		{"[::]:8080", "http://127.0.0.1:8080"},
		{"localhost:8080", "http://localhost:8080"},
		{"", "http://127.0.0.1:8080"},
	}
	for _, tc := range cases {
		if got := webUIURL(tc.in); got != tc.want {
			t.Errorf("webUIURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBestEffortMultiWriter(t *testing.T) {
	var primary bytes.Buffer
	w := &bestEffortMultiWriter{
		primary:   &primary,
		secondary: failingWriter{},
	}
	msg := []byte("hello log\n")
	n, err := w.Write(msg)
	if err != nil {
		t.Fatalf("expected nil error when secondary fails, got %v", err)
	}
	if n != len(msg) {
		t.Fatalf("wrote %d bytes, want %d", n, len(msg))
	}
	if primary.String() != string(msg) {
		t.Fatalf("primary got %q, want %q", primary.String(), string(msg))
	}

	primary.Reset()
	var secondary bytes.Buffer
	w2 := &bestEffortMultiWriter{
		primary:   &primary,
		secondary: &secondary,
	}
	if _, err := w2.Write(msg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if primary.String() != string(msg) || secondary.String() != string(msg) {
		t.Fatalf("expected both writers to receive %q, got %q / %q", msg, primary.String(), secondary.String())
	}
}

func TestSetupLoggingAppendAndTruncate(t *testing.T) {
	prevOut := log.Writer()
	t.Cleanup(func() { log.SetOutput(prevOut) })

	dir := t.TempDir()
	logPath := filepath.Join(dir, "sub", "epd-todo.log")

	f, closeFn, err := setupLogging(logPath)
	if err != nil {
		t.Fatalf("setupLogging create failed: %v", err)
	}
	if f == nil {
		t.Fatal("expected non-nil log file")
	}
	log.Println("line-1")
	closeFn()

	f2, closeFn2, err := setupLogging(logPath)
	if err != nil {
		t.Fatalf("setupLogging append failed: %v", err)
	}
	log.Println("line-2")
	closeFn2()
	_ = f2

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "line-1") || !strings.Contains(text, "line-2") {
		t.Fatalf("expected appended lines in log file, got %q", text)
	}

	// Oversized file should be truncated on next setupLogging.
	oversized := bytes.Repeat([]byte("A"), maxLogFileSize+64)
	if err := os.WriteFile(logPath, oversized, 0644); err != nil {
		t.Fatalf("write oversized log: %v", err)
	}

	_, closeFn3, err := setupLogging(logPath)
	if err != nil {
		t.Fatalf("setupLogging truncate failed: %v", err)
	}
	log.Println("fresh-line")
	closeFn3()

	dataAfter, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read truncated log: %v", err)
	}
	if len(dataAfter) >= maxLogFileSize {
		t.Fatalf("expected log truncation, size=%d", len(dataAfter))
	}
	if !strings.Contains(string(dataAfter), "fresh-line") {
		t.Fatalf("expected fresh-line after truncation, got %q", string(dataAfter))
	}
}

func TestWriteDiagOutput(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "diag.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		t.Fatalf("open diag log: %v", err)
	}
	defer f.Close()

	payload := []byte("{\n  \"name\": \"NRF_EPD_9D05\"\n}")
	writeDiagOutput("ble-test", payload, errors.New("connect timeout"), f)

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read diag log: %v", err)
	}
	got := string(data)
	if !strings.Contains(got, "=== ble-test (") {
		t.Fatalf("missing diagnostic header in %q", got)
	}
	if !strings.Contains(got, "\"name\": \"NRF_EPD_9D05\"") {
		t.Fatalf("missing JSON payload in %q", got)
	}
	if !strings.Contains(got, "ble-test error: connect timeout") {
		t.Fatalf("missing error line in %q", got)
	}
}

func TestFormatTrayStatus(t *testing.T) {
	longErr := strings.Repeat("连接蓝牙墨水屏设备超时失败", 12)
	pushTime := time.Date(2026, 12, 27, 13, 45, 0, 0, time.Local)
	syncTime := time.Date(2026, 12, 27, 14, 0, 0, 0, time.Local)

	cases := []struct {
		name     string
		st       config.State
		syncing  bool
		wantMenu string
	}{
		{
			name:     "syncing",
			st:       config.State{LastError: "old error"},
			syncing:  true,
			wantMenu: "正在同步并推送",
		},
		{
			name:     "error truncated",
			st:       config.State{LastError: longErr},
			wantMenu: "错误 - ",
		},
		{
			name:     "pushed with battery",
			st:       config.State{LastPushAt: pushTime, LastBatteryMv: 3020},
			wantMenu: "3.02V",
		},
		{
			name:     "synced only",
			st:       config.State{LastSyncAt: syncTime},
			wantMenu: "已同步",
		},
		{
			name:     "idle",
			st:       config.State{},
			wantMenu: "就绪 (127.0.0.1:8080)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			menuText, tooltip := formatTrayStatus(tc.st, tc.syncing, "http://127.0.0.1:8080")
			if !strings.Contains(menuText, tc.wantMenu) {
				t.Fatalf("menuText = %q, want substring %q", menuText, tc.wantMenu)
			}
			if utf8.RuneCountInString(tooltip) > 120 {
				t.Fatalf("tooltip rune count %d exceeds 120: %q", utf8.RuneCountInString(tooltip), tooltip)
			}
			if u16Len := len(utf16.Encode([]rune(tooltip))); u16Len > 127 {
				t.Fatalf("tooltip UTF-16 length %d exceeds Win32 limit 127", u16Len)
			}
		})
	}
}

func TestTrayIconValidICO(t *testing.T) {
	data, err := os.ReadFile("icon.ico")
	if err != nil {
		t.Fatalf("read icon.ico: %v", err)
	}
	if len(data) < 22 {
		t.Fatalf("icon.ico too small: %d bytes", len(data))
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	typ := binary.LittleEndian.Uint16(data[2:4])
	count := binary.LittleEndian.Uint16(data[4:6])
	if reserved != 0 || typ != 1 {
		t.Fatalf("invalid ICO header: reserved=%d type=%d", reserved, typ)
	}
	if count < 2 {
		t.Fatalf("expected at least 2 icon resolutions, got %d", count)
	}
}
