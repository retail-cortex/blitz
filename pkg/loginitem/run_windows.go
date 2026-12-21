// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package loginitem

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// runKey is where Windows keeps this user's programs to start at login.
const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// runValue is the tray's value in runKey.
const runValue = "Blitz"

// runPath names the tray's start-at-login entry: a value in the registry.
func runPath() string { return `HKCU\` + runKey + `\` + runValue }

// runInstalled reports whether the tray's value is in runKey.
func runInstalled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue)
	return err == nil
}

// runProgram is the program the tray's value runs ("" when there's none).
func runProgram() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runValue)
	if err != nil {
		return ""
	}
	return strings.Trim(v, `"`) // installRun's quotes; backslashes are the path's
}

// installRun starts bin at login: its value in runKey, quoted, as paths
// with spaces need.
func installRun(bin string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(runValue, `"`+bin+`"`)
}

// uninstallRun removes the tray's value (none is fine).
func uninstallRun() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(runValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
