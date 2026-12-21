// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !darwin

package main

// menuBarOnly does nothing here: only macOS has a Dock (dock_darwin.go).
func menuBarOnly() {}
