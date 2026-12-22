// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows

package wininstall

import "errors"

// errNotWindows: the registry is Windows'.
var errNotWindows = errors.New("the list of installed programs is on Windows only")

// WriteEntry writes the app's entry in Add or remove programs (Windows only).
func WriteEntry(Entry) error { return errNotWindows }

// DeleteEntry removes the app's entry (Windows only).
func DeleteEntry() error { return errNotWindows }

// InstallLocation is the folder the app's entry names: none but on Windows.
func InstallLocation() string { return "" }

// SetDisplayVersion updates the entry's version (nothing to do but on Windows).
func SetDisplayVersion(string) error { return nil }
