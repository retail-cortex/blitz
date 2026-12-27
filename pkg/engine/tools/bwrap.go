// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"os"
	"path/filepath"
	"strings"
)

// bwrapArgs builds a bubblewrap command line mirroring the Seatbelt profile:
// the filesystem is read-only except WritableDirs, ReadOnlyDirs stay
// read-only even inside writable ones, blocked files are replaced by
// /dev/null and blocked directories by an empty read-only tmpfs, and the
// network namespace is unshared when network access is off. The returned
// slice ends with "--"; append the command to run.
func bwrapArgs(bwrap string, spec OSSandboxSpec, blockedFiles, blockedDirs []string) []string {
	args := []string{bwrap, "--die-with-parent", "--ro-bind", "/", "/", "--dev-bind", "/dev", "/dev"}
	for _, d := range existing(spec.WritableDirs) {
		args = append(args, "--bind", d, d)
	}
	for _, d := range existing(spec.ReadOnlyDirs) {
		args = append(args, "--ro-bind", d, d)
	}
	// git's config, hooks and attributes stay the person's (SH-23b).
	for _, f := range gitControlFiles(existing(spec.WritableDirs)) {
		args = append(args, "--ro-bind", f, f)
	}
	for _, f := range blockedFiles {
		args = append(args, "--ro-bind", "/dev/null", f)
	}
	scratchRO := resolvedScratchReadOnlyDir(spec)
	for _, d := range blockedDirs {
		if scratchRO != "" && canonicalPath(d) == scratchRO {
			continue
		}
		args = append(args, "--tmpfs", d, "--remount-ro", d)
	}
	if scratchRO != "" {
		if _, err := os.Stat(scratchRO); err == nil {
			// Implements: SCR-13 — opt-in read-only mount for this workspace's
			// scratches directory only; never writable, never global scratches.
			args = append(args, "--ro-bind", scratchRO, scratchRO)
		}
	}
	args = hideServiceSockets(args)
	for _, s := range resolvedAllowedUnixSockets(spec) {
		if _, err := os.Lstat(s); err == nil {
			// Implements: PIDX-13 — bind-mount only each explicitly allowed
			// per-lease Unix socket path without exposing ~/.blitz/run.
			args = append(args, "--bind", s, s)
		}
	}
	if !spec.AllowNetwork {
		args = append(args, "--unshare-net")
	}
	return append(args, "--")
}

// hideServiceSockets keeps commands from the service's sockets (spec_007
// SH-23a): unsharing the network doesn't stop a connect to a socket on
// disk. Blitz's run folder becomes an empty read-only tmpfs, with the
// copies of credentials bound back in, and each socket elsewhere is
// replaced by /dev/null (a mount point can't be moved away either).
func hideServiceSockets(args []string) []string {
	dirs, socks := serviceSockets()
	creds, _ := credentialsDir()
	var hidden []string
	for _, d := range existing(dirs) {
		args = append(args, "--tmpfs", d)
		if c := creds; c != "" && strings.HasPrefix(c, d+string(filepath.Separator)) && len(existing([]string{c})) == 1 {
			args = append(args, "--ro-bind", c, c)
		}
		args = append(args, "--remount-ro", d)
		hidden = append(hidden, d)
	}
	for _, s := range socks {
		if _, err := os.Lstat(s); err != nil || under(s, hidden) {
			continue
		}
		args = append(args, "--ro-bind", "/dev/null", s)
	}
	return args
}

// under reports whether p lies inside one of dirs.
func under(p string, dirs []string) bool {
	for _, d := range dirs {
		if strings.HasPrefix(p, d+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func existing(dirs []string) []string {
	var out []string
	for _, d := range dirs {
		if _, err := os.Stat(d); err == nil {
			out = append(out, d)
		}
	}
	return out
}
