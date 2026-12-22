// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build darwin

package tools

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
)

const sandboxExec = "/usr/bin/sandbox-exec"

// nativeSandbox uses macOS Seatbelt via sandbox-exec. It probes the profile
// once, since sandbox-exec can be unusable (e.g. inside another sandbox).
func nativeSandbox(spec OSSandboxSpec) (sandboxWrapper, error) {
	if _, err := os.Stat(sandboxExec); err != nil {
		return nil, fmt.Errorf("%s not found", sandboxExec)
	}
	profile := seatbeltProfile(spec)
	if spec.shared == nil || !spec.shared.probed.Load() {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		out, err := exec.CommandContext(ctx, sandboxExec, "-p", profile, "/usr/bin/true").CombinedOutput()
		cancel()
		if err != nil {
			return nil, fmt.Errorf("sandbox-exec probe failed: %v: %s", err, bytes.TrimSpace(out))
		}
		if spec.shared != nil {
			spec.shared.probed.Store(true)
		}
	}
	baseRO := resolvedScratchReadOnlyDir(spec)
	return func(ctx context.Context, argv []string) ([]string, error) {
		p := profile
		if roScratch := effectiveScratchReadOnlyDir(spec, ctx); roScratch != baseRO {
			// Implements: SCR-13 — render a turn-scoped profile permitting
			// read-only access to this workspace's scratches directory only.
			turnSpec := spec
			turnSpec.ScratchReadOnlyDir = roScratch
			p = seatbeltProfile(turnSpec)
		}
		return append([]string{sandboxExec, "-p", p}, argv...), nil
	}, nil
}

// sandboxHint says how to do without the sandbox when it's required and
// unavailable.
const sandboxHint = "Set sandbox.shell = \"auto\" in ~/.blitz/.env.toml to run commands unsandboxed"
