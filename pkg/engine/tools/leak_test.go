// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"fmt"
	"os"
	"testing"

	"github.com/retail-cortex/blitz/pkg/engine/lsp/lsptest"
	"go.uber.org/goleak"
)

// No test may leave a goroutine running. Tests get a home directory of
// their own: what Blitz keeps under ~/.blitz (checkpoints, approvals) must
// not reach the real one.
func TestMain(m *testing.M) {
	lsptest.MaybeServe() // the lsp tests' fake language server
	maybeDial()          // the socket tests' client, run under the sandbox
	home, err := os.MkdirTemp("", "blitz-tools-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	os.Setenv("MODENV_PREFIX", "")
	code := m.Run()
	os.RemoveAll(home)
	if code == 0 {
		if err := goleak.Find(); err != nil {
			fmt.Fprintf(os.Stderr, "goleak: %v\n", err)
			code = 1
		}
	}
	os.Exit(code)
}
