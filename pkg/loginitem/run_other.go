// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows

package loginitem

// The registry's Run key exists only on Windows (run_windows.go).

func runPath() string         { return "" }
func runInstalled() bool      { return false }
func runProgram() string      { return "" }
func installRun(string) error { return ErrUnsupported }
func uninstallRun() error     { return ErrUnsupported }
