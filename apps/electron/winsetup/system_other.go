// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows

package main

import (
	"errors"

	"github.com/retail-cortex/blitz/pkg/wininstall"
)

// otherSystem stands in elsewhere: the setup program is Windows'.
type otherSystem struct{}

func newSystem() system { return otherSystem{} }

var errWindowsOnly = errors.New("the setup program runs on Windows only")

func (otherSystem) Self() (string, error)             { return "", errWindowsOnly }
func (otherSystem) LocalAppData() string              { return "" }
func (otherSystem) TempDir() string                   { return "" }
func (otherSystem) StopApp(string) error              { return errWindowsOnly }
func (otherSystem) StartMenu() string                 { return "" }
func (otherSystem) Desktop() string                   { return "" }
func (otherSystem) Shortcut(string, string) error     { return errWindowsOnly }
func (otherSystem) WriteEntry(wininstall.Entry) error { return errWindowsOnly }
func (otherSystem) DeleteEntry() error                { return errWindowsOnly }
func (otherSystem) InstalledRoot() string             { return "" }
func (otherSystem) RemoveRunValue() error             { return errWindowsOnly }
func (otherSystem) RemoveFromPath(string) error       { return errWindowsOnly }
func (otherSystem) Start(string, ...string) error     { return errWindowsOnly }
func (otherSystem) Ask(string) bool                   { return false }
func (otherSystem) Tell(string, bool)                 {}
func (otherSystem) DeleteLater(string)                {}
