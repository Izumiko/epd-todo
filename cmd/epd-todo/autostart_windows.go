//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	autoStartRegPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	autoStartRegName = "epd-todo"
)

func currentExePath() (string, error) {
	exePath, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Clean(exePath), nil
}

func isAutoStartEnabled() (bool, error) {
	exePath, err := currentExePath()
	if err != nil {
		return false, err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, autoStartRegPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer k.Close()

	val, _, err := k.GetStringValue(autoStartRegName)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	regPath := filepath.Clean(strings.Trim(strings.TrimSpace(val), `"`))
	return strings.EqualFold(regPath, exePath), nil
}

func setAutoStart(enabled bool) error {
	if enabled {
		if isRunningFromTemp() {
			return errors.New("当前为 go run 临时运行模式，请先编译为 exe 后再开启开机自启动")
		}
		exePath, err := currentExePath()
		if err != nil {
			return err
		}
		k, _, err := registry.CreateKey(registry.CURRENT_USER, autoStartRegPath, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		return k.SetStringValue(autoStartRegName, fmt.Sprintf(`"%s"`, exePath))
	}

	k, err := registry.OpenKey(registry.CURRENT_USER, autoStartRegPath, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(autoStartRegName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
