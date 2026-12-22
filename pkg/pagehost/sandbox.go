// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pagehost

import (
	"context"

	"github.com/retail-cortex/blitz/pkg/sandboxsetup"
)

// SandboxFix is what FixSandbox did: the sandbox's state after it, and if
// it didn't work, why and the commands to run by hand.
type SandboxFix struct {
	Status   sandboxsetup.Status `json:"status"`
	Error    string              `json:"error,omitempty"`
	Commands string              `json:"commands,omitempty"`
}

// SandboxStatus is whether the OS sandbox for the agent's commands works
// here (Linux: bubblewrap; "unsupported" elsewhere, where the page hides
// the setting).
func SandboxStatus(ctx context.Context) sandboxsetup.Status { return sandboxsetup.Check(ctx) }

// FixSandbox lets bubblewrap past AppArmor's restriction with a profile
// for bwrap alone, asking for the password with the system's dialog
// (pkexec), then checks again.
func FixSandbox(ctx context.Context) SandboxFix {
	st, err := sandboxsetup.Fix(ctx, sandboxsetup.Elevation{Graphical: true})
	if err != nil {
		return SandboxFix{Status: st, Error: err.Error(), Commands: sandboxsetup.Commands(st)}
	}
	return SandboxFix{Status: st}
}
