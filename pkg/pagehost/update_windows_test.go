// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0
//go:build windows

package pagehost

import (
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/sys/windows"
)

// A file in use is told by its code, whatever language the message is in.
func TestInUse(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"sharing violation": {&os.LinkError{Op: "rename", Err: windows.ERROR_SHARING_VIOLATION}, true},
		"access denied":     {&os.LinkError{Op: "rename", Err: windows.ERROR_ACCESS_DENIED}, false},
		"the English text":  {errors.New("used by another process"), false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, inUse(tc.err))
		})
	}
}
