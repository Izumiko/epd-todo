//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func defaultBaseDir() string {
	exePath, err := os.Executable()
	if err != nil {
		return "."
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	exeDir := filepath.Clean(filepath.Dir(exePath))
	if isDirInsideTemp(exeDir) {
		return "."
	}
	return exeDir
}

func isRunningFromTemp() bool {
	exePath, err := os.Executable()
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	return isDirInsideTemp(filepath.Dir(exePath))
}

func isDirInsideTemp(dir string) bool {
	tmp := os.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}
	p := strings.ToLower(filepath.Clean(tmp))
	c := strings.ToLower(filepath.Clean(dir))
	if c == p {
		return true
	}
	if !strings.HasSuffix(p, string(filepath.Separator)) {
		p += string(filepath.Separator)
	}
	return strings.HasPrefix(c, p)
}

func defaultLogPath(baseDir string) string {
	return filepath.Join(baseDir, "epd-todo.log")
}

func acquireSingleInstance(name string) (func(), bool, error) {
	mutexName, err := windows.UTF16PtrFromString("Local\\" + name)
	if err != nil {
		return func() {}, false, err
	}
	h, err := windows.CreateMutex(nil, false, mutexName)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
			return func() {}, true, nil
		}
		return func() {}, false, err
	}
	return func() { _ = windows.CloseHandle(h) }, false, nil
}

func openTarget(target string) error {
	t := strings.TrimSpace(target)
	if t == "" {
		return errors.New("empty target")
	}
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(t)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verbPtr, filePtr, nil, nil, windows.SW_SHOWNORMAL)
}
