// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows

package pagehost

// The registry is Windows's (cli_winpath.go): elsewhere there's none.
func registryUserPath() (string, error)   { return "", errNotWindows }
func registrySystemPath() (string, error) { return "", errNotWindows }
func registrySetUserPath(string) error    { return errNotWindows }
func announcePathChange()                 {}
