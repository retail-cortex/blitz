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
	writable := existing(spec.WritableDirs)
	readOnly := existing(spec.ReadOnlyDirs)
	gitRO := gitControlFiles(writable)
	scratchRO := resolvedScratchReadOnlyDir(spec)
	filteredBlockedDirs := make([]string, 0, len(blockedDirs))
	for _, d := range blockedDirs {
		if scratchRO != "" && canonicalPath(d) == scratchRO {
			continue
		}
		filteredBlockedDirs = append(filteredBlockedDirs, d)
	}
	if scratchRO != "" {
		if _, err := os.Stat(scratchRO); err != nil {
			scratchRO = ""
		}
	}
	extra := hideServiceSockets(nil)
	for _, s := range resolvedAllowedUnixSockets(spec) {
		if _, err := os.Lstat(s); err == nil {
			// Implements: PIDX-13 — bind-mount only each explicitly allowed
			// per-lease Unix socket path without exposing ~/.blitz/run.
			extra = append(extra, "--bind", s, s)
		}
	}
	return bwrapArgsPure(bwrap, writable, readOnly, gitRO, blockedFiles, filteredBlockedDirs, scratchRO, nil, extra, spec.AllowNetwork)
}

// isStrictSubpath reports whether child lies strictly beneath parent using
// either POSIX '/' or Windows '\' path separators.
func isStrictSubpath(child, parent string) bool {
	if child == "" || parent == "" {
		return false
	}
	if parent == "/" {
		return len(child) > 1 && child[0] == '/'
	}
	parent = strings.TrimRight(parent, `/\`)
	if len(child) <= len(parent)+1 || !strings.HasPrefix(child, parent) {
		return false
	}
	sep := child[len(parent)]
	return sep == '/' || sep == '\\'
}

// appendBlockedDirMounts appends --tmpfs/--remount-ro masks for blockedDirs,
// interleaving any nested scratchRO or extraRO read-only bind mounts before
// each ancestor's --remount-ro so bubblewrap can create mountpoints inside the
// tmpfs.
func appendBlockedDirMounts(args, blockedDirs []string, scratchRO string, extraRO []string) ([]string, bool, []bool) {
	boundExtraRO := make([]bool, len(extraRO))
	scratchBound := false
	for _, d := range blockedDirs {
		if scratchRO != "" && d == scratchRO {
			continue
		}
		args = append(args, "--tmpfs", d)
		if scratchRO != "" && isStrictSubpath(scratchRO, d) {
			args = append(args, "--ro-bind", scratchRO, scratchRO)
			scratchBound = true
		}
		for i, ro := range extraRO {
			if isStrictSubpath(ro, d) {
				args = append(args, "--ro-bind", ro, ro)
				boundExtraRO[i] = true
			}
		}
		args = append(args, "--remount-ro", d)
	}
	return args, scratchBound, boundExtraRO
}

// bwrapArgsPure assembles a bubblewrap command line from pre-validated paths
// without probing the host filesystem, allowing both native Linux bwrap and
// WSL-hosted bwrap (Implements: SEC-01, SEC-08) to share identical confinement
// flags. When a blockedDirs entry is an ancestor of an extraRO (or scratchRO)
// path, the nested read-only bind is emitted after --tmpfs and before
// --remount-ro so bubblewrap can create the mountpoint inside the tmpfs. The
// returned slice ends with "--"; append the command to run.
func bwrapArgsPure(bwrap string, writable, readOnly, gitRO, blockedFiles, blockedDirs []string, scratchRO string, extraRO, extraArgs []string, allowNetwork bool) []string {
	args := []string{bwrap, "--die-with-parent", "--ro-bind", "/", "/", "--dev-bind", "/dev", "/dev"}
	for _, d := range writable {
		args = append(args, "--bind", d, d)
	}
	for _, d := range readOnly {
		args = append(args, "--ro-bind", d, d)
	}
	// git's config, hooks and attributes stay the person's (SH-23b).
	for _, f := range gitRO {
		args = append(args, "--ro-bind", f, f)
	}
	for _, f := range blockedFiles {
		args = append(args, "--ro-bind", "/dev/null", f)
	}
	var scratchBound bool
	var boundExtraRO []bool
	args, scratchBound, boundExtraRO = appendBlockedDirMounts(args, blockedDirs, scratchRO, extraRO)
	if scratchRO != "" && !scratchBound {
		// Implements: SCR-13 — opt-in read-only mount for this workspace's
		// scratches directory only; never writable, never global scratches.
		args = append(args, "--ro-bind", scratchRO, scratchRO)
	}
	for i, ro := range extraRO {
		if !boundExtraRO[i] {
			args = append(args, "--ro-bind", ro, ro)
		}
	}
	args = append(args, extraArgs...)
	if !allowNetwork {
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
