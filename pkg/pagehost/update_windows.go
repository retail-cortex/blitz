// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0
//go:build windows

package pagehost

import (
	"errors"

	"golang.org/x/sys/windows"
)

// inUse reports whether err is Windows refusing a file another process
// holds open (a previous updater still running). It reads the error's
// code, not its text: the text is in the system's language.
func inUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
