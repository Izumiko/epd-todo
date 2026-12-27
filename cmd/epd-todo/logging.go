package main

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"epd-todo/internal/config"
)

const maxLogFileSize = 2 * 1024 * 1024 // 2 MiB

// bestEffortMultiWriter writes to primary first and propagates only its error.
// Secondary failures (e.g. detached stderr under -H=windowsgui) are ignored.
type bestEffortMultiWriter struct {
	primary   io.Writer
	secondary io.Writer
}

func (w *bestEffortMultiWriter) Write(p []byte) (int, error) {
	if w.primary != nil {
		n, err := w.primary.Write(p)
		if w.secondary != nil {
			_, _ = w.secondary.Write(p)
		}
		return n, err
	}
	if w.secondary != nil {
		_, _ = w.secondary.Write(p)
	}
	return len(p), nil
}

func setupLogging(logPath string) (*os.File, func(), error) {
	p := strings.TrimSpace(logPath)
	if p == "" || p == "-" {
		log.SetOutput(os.Stderr)
		return nil, func() {}, nil
	}

	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return nil, func() {}, fmt.Errorf("create log dir: %w", err)
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if info, err := os.Stat(p); err == nil && info.Size() > maxLogFileSize {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}

	f, err := os.OpenFile(p, flags, 0644)
	if err != nil {
		return nil, func() {}, err
	}

	log.SetOutput(&bestEffortMultiWriter{
		primary:   f,
		secondary: os.Stderr,
	})
	return f, func() { _ = f.Close() }, nil
}

func writeDiagOutput(mode string, jsonOut []byte, diagErr error, logFile *os.File) {
	trimmed := bytes.TrimRight(jsonOut, "\r\n")
	_, _ = fmt.Fprintf(os.Stdout, "%s\n", trimmed)
	if diagErr != nil {
		_, _ = fmt.Fprintf(os.Stderr, "%s error: %v\n", mode, diagErr)
	}
	if logFile != nil {
		_, _ = fmt.Fprintf(logFile, "=== %s (%s) ===\n%s\n", mode, time.Now().Format(time.RFC3339), trimmed)
		if diagErr != nil {
			_, _ = fmt.Fprintf(logFile, "%s error: %v\n", mode, diagErr)
		}
		_ = logFile.Sync()
	}
}

func webUIURL(listenAddr string) string {
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

func formatTrayStatus(st config.State, syncing bool, webURL string) (menuText, tooltip string) {
	if syncing {
		return "状态: 正在同步并推送...", "epd-todo - 正在同步并推送"
	}
	if errText := strings.TrimSpace(st.LastError); errText != "" {
		return "状态: 错误 - " + truncateRunes(errText, 28), truncateRunes("epd-todo - 错误: "+errText, 96)
	}
	if !st.LastPushAt.IsZero() {
		ts := st.LastPushAt.Local().Format("01-02 15:04")
		if st.LastBatteryMv > 0 {
			bat := fmt.Sprintf("%.2fV", float64(st.LastBatteryMv)/1000.0)
			return fmt.Sprintf("状态: 已推图 %s (%s)", ts, bat), fmt.Sprintf("epd-todo - 已推图 %s (%s)", ts, bat)
		}
		return "状态: 已推图 " + ts, "epd-todo - 已推图 " + ts
	}
	if !st.LastSyncAt.IsZero() {
		ts := st.LastSyncAt.Local().Format("01-02 15:04")
		return "状态: 已同步 " + ts + " (无变化)", "epd-todo - 已同步 " + ts
	}
	hostLabel := strings.TrimPrefix(strings.TrimPrefix(webURL, "http://"), "https://")
	return truncateRunes("状态: 就绪 ("+hostLabel+")", 48), truncateRunes("epd-todo - 就绪 ("+webURL+")", 96)
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
