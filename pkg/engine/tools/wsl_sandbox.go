// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/wsl"
)

// wslProbeScript verifies that bubblewrap works inside WSL and discovers
// existing WSL-native secret directories and files under $HOME in a single
// startup round-trip (Implements: SEC-01, SEC-08).
const wslProbeScript = `bwrap --ro-bind / / --dev-bind /dev /dev -- /bin/true || exit $?; printf "%s\n" "$HOME"; for p in "$HOME/.ssh" "$HOME/.aws" "$HOME/.gnupg" "$HOME/.config/gcloud" "$HOME/.azure" "$HOME/.kube" "$HOME/.docker/config.json" "$HOME/.netrc" "$HOME/.blitz/.env.toml" "$HOME/.blitz"/.env.*.toml; do if [ -d "$p" ]; then printf "D:%s\n" "$p"; elif [ -f "$p" ]; then printf "F:%s\n" "$p"; fi; done`

// isWSLExePath reports whether exe refers to the WSL launcher (matching
// wslPath case-insensitively or having base name "wsl" / "wsl.exe").
func isWSLExePath(exe, wslPath string) bool {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return false
	}
	if wp := strings.TrimSpace(wslPath); wp != "" && strings.EqualFold(exe, wp) {
		return true
	}
	base := strings.ToLower(path.Base(strings.ReplaceAll(exe, `\`, "/")))
	return strings.TrimSuffix(base, ".exe") == "wsl"
}

// isWSLExecArgv reports whether argv is a wsl.exe invocation containing
// "--exec" with at least one inner command argument after it
// (Implements: SEC-08).
func isWSLExecArgv(argv []string, wslPath string) (execIdx int, ok bool) {
	if len(argv) == 0 || !isWSLExePath(argv[0], wslPath) {
		return -1, false
	}
	idx := slices.Index(argv[1:], "--exec")
	if idx < 0 {
		return -1, false
	}
	execIdx = idx + 1
	if execIdx+1 >= len(argv) {
		return -1, false
	}
	return execIdx, true
}

// wslSecretSubdirs are the standard WSL-native secret directories under $HOME
// masked when wslBwrapArgs is called with a non-empty wslHome.
var wslSecretSubdirs = []string{
	".ssh",
	".aws",
	".gnupg",
	".config/gcloud",
	".azure",
	".kube",
}

// wslProbeRunner executes the WSL bubblewrap startup probe; replaced in tests.
var wslProbeRunner = runWSLProbe

func runWSLProbe(ctx context.Context, wslPath string, args []string) ([]byte, error) {
	return exec.CommandContext(ctx, wslPath, args...).CombinedOutput()
}

type wslExtraROKey struct{}

// withWSLExtraRO attaches host or WSL paths that should be mounted read-only
// into a single WSL bubblewrap command (for example, a per-command copied
// credential directory; Implements: SEC-08).
func withWSLExtraRO(ctx context.Context, dirs ...string) context.Context {
	var clean []string
	for _, d := range dirs {
		if d = strings.TrimSpace(d); d != "" {
			clean = append(clean, d)
		}
	}
	if len(clean) == 0 {
		return ctx
	}
	existing := wslExtraROFrom(ctx)
	merged := make([]string, 0, len(existing)+len(clean))
	merged = append(merged, existing...)
	merged = append(merged, clean...)
	return context.WithValue(ctx, wslExtraROKey{}, merged)
}

func wslExtraROFrom(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	dirs, _ := ctx.Value(wslExtraROKey{}).([]string)
	return dirs
}

// translateWSLPath converts a Windows host path (drive or WSL UNC) to a Linux
// path inside WSL, or passes through an already-POSIX absolute path. Relative
// and non-WSL UNC paths return ("", false).
func translateWSLPath(p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", false
	}
	if strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") {
		return path.Clean(p), true
	}
	wslPath, _, ok := wsl.ToWSLPath(p)
	return wslPath, ok
}

// translateWSLPaths translates paths into deduplicated Linux paths inside WSL,
// preserving order and dropping untranslatable entries.
func translateWSLPaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	out := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, raw := range paths {
		p, ok := translateWSLPath(raw)
		if !ok || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func appendUniquePath(dst []string, items ...string) []string {
	for _, item := range items {
		if item == "" || slices.Contains(dst, item) {
			continue
		}
		dst = append(dst, item)
	}
	return dst
}

// parseWSLProbeOutput parses the stdout of wslProbeScript into WSL $HOME plus
// existing secret directory and file paths.
func parseWSLProbeOutput(out []byte) (home string, dirs, files []string) {
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "D:"):
			if p := strings.TrimSpace(strings.TrimPrefix(line, "D:")); strings.HasPrefix(p, "/") {
				dirs = appendUniquePath(dirs, path.Clean(p))
			}
		case strings.HasPrefix(line, "F:"):
			if p := strings.TrimSpace(strings.TrimPrefix(line, "F:")); strings.HasPrefix(p, "/") {
				files = appendUniquePath(files, path.Clean(p))
			}
		case home == "" && strings.HasPrefix(line, "/"):
			home = path.Clean(line)
		}
	}
	return home, dirs, files
}

// wslBwrapArgs builds a Bubblewrap command line for execution inside WSL
// (Implements: SEC-01, SEC-08). All Windows paths are translated via
// pkg/wsl.ToWSLPath (untranslatable paths are skipped), Linux /tmp and
// /var/tmp are mounted writable, git control files stay read-only, WSL-native
// secret stores under wslHome are masked when wslHome is non-empty, and extraRO
// directories are bind-mounted read-only after blocked-dir masks.
func wslBwrapArgs(spec OSSandboxSpec, wslHome string, blockedFiles, blockedDirs, extraRO []string) []string {
	writable := translateWSLPaths(spec.WritableDirs)
	writable = appendUniquePath(writable, "/tmp", "/var/tmp")

	readOnly := translateWSLPaths(spec.ReadOnlyDirs)
	gitRO := translateWSLPaths(gitControlFiles(existing(spec.WritableDirs)))
	files := translateWSLPaths(blockedFiles)
	dirs := translateWSLPaths(blockedDirs)

	if home := strings.TrimSpace(wslHome); strings.HasPrefix(home, "/") && !strings.HasPrefix(home, "//") {
		cleanHome := path.Clean(home)
		for _, sub := range wslSecretSubdirs {
			dirs = appendUniquePath(dirs, path.Join(cleanHome, sub))
		}
	}

	var scratchRO string
	if rawScratch := resolvedScratchReadOnlyDir(spec); rawScratch != "" {
		if p, ok := translateWSLPath(rawScratch); ok {
			scratchRO = p
		}
	}

	return bwrapArgsPure("bwrap", writable, readOnly, gitRO, files, dirs, scratchRO, translateWSLPaths(extraRO), nil, spec.AllowNetwork)
}

// probeWSLBwrap runs the single startup probe inside WSL (or returns cached
// results from spec.shared keyed by distro) to confirm bwrap works and
// discover existing WSL-native secret files and directories.
func probeWSLBwrap(spec OSSandboxSpec, wslPath string) (secretDirs, secretFiles []string, err error) {
	distro := strings.TrimSpace(spec.WSLDistro)
	if distro != "" && !wsl.ValidDistro(distro) {
		return nil, nil, fmt.Errorf("invalid WSL distro name %q", distro)
	}
	cacheKey := strings.ToLower(distro)
	if spec.shared != nil {
		spec.shared.mu.Lock()
		cached, ok := spec.shared.wslProbes[cacheKey]
		spec.shared.mu.Unlock()
		if ok {
			return slices.Clone(cached.secretDirs), slices.Clone(cached.secretFiles), nil
		}
	}

	probeArgs := make([]string, 0, 6)
	if distro != "" {
		probeArgs = append(probeArgs, "-d", distro)
	}
	probeArgs = append(probeArgs, "--exec", "sh", "-c", wslProbeScript)

	pctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	out, err := wslProbeRunner(pctx, wslPath, probeArgs)
	cancel()
	if err != nil {
		installCmd := "wsl -- sudo apt-get install -y bubblewrap"
		if distro != "" {
			installCmd = fmt.Sprintf("wsl -d %s -- sudo apt-get install -y bubblewrap", distro)
		}
		return nil, nil, fmt.Errorf("bubblewrap (bwrap) probe failed in WSL: %v: %s (install bubblewrap in WSL: %s)", err, bytes.TrimSpace(out), installCmd)
	}

	_, secretDirs, secretFiles = parseWSLProbeOutput(out)
	if spec.shared != nil {
		spec.shared.mu.Lock()
		if spec.shared.wslProbes == nil {
			spec.shared.wslProbes = make(map[string]wslProbeCache)
		}
		spec.shared.wslProbes[cacheKey] = wslProbeCache{
			secretDirs:  slices.Clone(secretDirs),
			secretFiles: slices.Clone(secretFiles),
		}
		spec.shared.mu.Unlock()
	}
	return secretDirs, secretFiles, nil
}

// wslSandbox sets up Bubblewrap-in-WSL confinement for Windows ShellWSL
// commands (Implements: SEC-01, SEC-08). It probes bwrap inside the target
// distro once, discovers existing WSL-native secret paths, and returns a
// wrapper that splices bwrap right after "--exec" in wsl.exe invocations.
// Non-WSL commands (such as native Windows MCP stdio servers or Args-based
// plugin hooks sharing this OSSandbox) are returned untouched so nativePrepare
// confines them with a Windows restricted token.
func wslSandbox(spec OSSandboxSpec) (sandboxWrapper, error) {
	wslPath := strings.TrimSpace(spec.WSLPath)
	if wslPath == "" {
		var err error
		wslPath, err = findWSLExe(lookPath)
		if err != nil {
			return nil, fmt.Errorf("wsl.exe not found for WSL sandbox: %w", err)
		}
	}

	secretDirs, secretFiles, err := probeWSLBwrap(spec, wslPath)
	if err != nil {
		return nil, err
	}

	scan := newBlockedScan(spec)
	if spec.shared != nil {
		scan = spec.shared.blockedScan(spec)
	}
	if spec.setLimitWarning != nil {
		spec.setLimitWarning(scan.LimitWarning)
	}
	roots := spec.scanRoots()

	return func(ctx context.Context, argv []string) ([]string, error) {
		execIdx, ok := isWSLExecArgv(argv, wslPath)
		if !ok {
			return argv, nil
		}
		files, dirs, err := scan.expandIn(ctx, roots)
		if err != nil {
			return nil, err
		}
		if note := scan.limitNote(); note != "" {
			if tell := turnNotices(ctx); tell != nil {
				tell(note)
			}
		}
		allFiles := append(slices.Clone(files), secretFiles...)
		allDirs := append(slices.Clone(dirs), secretDirs...)

		turnSpec := spec
		if roScratch := effectiveScratchReadOnlyDir(spec, ctx); roScratch != "" {
			// Implements: SCR-13 — opt-in read-only bind for this workspace's
			// scratches directory only.
			turnSpec.ScratchReadOnlyDir = roScratch
		}
		bwrap := wslBwrapArgs(turnSpec, "", allFiles, allDirs, wslExtraROFrom(ctx))

		prefix := argv[:execIdx+1]
		inner := argv[execIdx+1:]
		out := make([]string, 0, len(prefix)+len(bwrap)+len(inner))
		out = append(out, prefix...)
		out = append(out, bwrap...)
		out = append(out, inner...)
		return out, nil
	}, nil
}
