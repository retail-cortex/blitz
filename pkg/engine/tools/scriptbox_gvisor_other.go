// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !linux

package tools

import "errors"

func newGVisorBox(ScriptBoxConfig) (ScriptBox, error) {
	return nil, errors.New("gVisor runs only on Linux")
}
