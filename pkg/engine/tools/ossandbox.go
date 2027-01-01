// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
)

// ShellSandboxMode selects OS-level sandboxing for shell commands.
type ShellSandboxMode string

const (
	// SandboxAuto sandboxes shell commands when the platform supports it.
	SandboxAuto ShellSandboxMode = "auto"
	// SandboxRequired refuses to start unless shell commands can be sandboxed.
	SandboxRequired ShellSandboxMode = "required"
	// SandboxOff runs shell commands without an OS sandbox.
	SandboxOff ShellSandboxMode = "off"
)

// OSSandboxSpec describes what sandboxed commands may do. Reads are allowed
// everywhere except blocked paths; writes only under WritableDirs.
type OSSandboxSpec struct {
	Mode         ShellSandboxMode
	WritableDirs []string // canonical absolute directories
	ReadOnlyDirs []string // never writable, even when inside a writable dir
	// ScratchReadOnlyDir, when non-empty, is the canonical path to the
	// workspace's scratches directory explicitly mounted read-only for a turn
	// (Implements: SCR-13). It is never writable and never holds global scratches.
	ScratchReadOnlyDir string
	// WorkspaceScratchDir, when non-empty, restricts opt-in read-only scratch
	// mounting (ScratchReadOnlyDir or WithScratchReadOnlyDir) to this single
	// workspace's canonical scratches directory (Implements: SCR-13).
	WorkspaceScratchDir string
	// GlobalScratchDir is the configured global scratches directory, which is
	// never mounted into the OS sandbox (Implements: SCR-13).
	GlobalScratchDir string
	// ScanDirs are the directories walked on Linux to discover relative or
	// bare-name blocked paths (e.g. workspace roots). When nil, WritableDirs
	// + ReadOnlyDirs are scanned.
	ScanDirs     []string
	Blocked      *PathMatcher
	AllowNetwork bool
	// AllowUnixSockets lists explicit Unix domain socket paths the sandboxed
	// process may connect to even when AllowNetwork is false (e.g. a per-lease
	// PluginIndexBroker socket). Paths under ~/.blitz/run or matching guarded
	// service sockets are always rejected (Implements: PIDX-13).
	AllowUnixSockets []string
	// ShellKind is the command shell kind (e.g. ShellWSL routes Windows
	// sandboxing through Bubblewrap inside WSL instead of a restricted token;
	// Implements: SEC-08).
	ShellKind string
	// WSLDistro is the WSL distribution name when ShellKind == ShellWSL (empty
	// for the default WSL distribution).
	WSLDistro string
	// WSLPath is the optional resolved wsl.exe path when ShellKind == ShellWSL.
	WSLPath string

	// shared, when set, is kept by the caller across sandboxes it builds
	// one after another (a skill script box, one per run): the platform
	// is probed once, and bubblewrap's blocked-path scan is reused.
	shared *sharedSandbox
	// setLimitWarning lets a platform wrapper register a read-only callback
	// exposing tripped scan caps without altering nativeSandbox signatures.
	setLimitWarning func(func() string)
}

type scratchReadOnlyDirKey struct{}

// WithScratchReadOnlyDir opts sandboxed commands executed with ctx into
// read-only access to dir (the current workspace's scratches directory) for
// one turn (Implements: SCR-13). Global scratches and other workspaces'
// scratches are rejected by the OS sandbox.
func WithScratchReadOnlyDir(ctx context.Context, dir string) context.Context {
	if strings.TrimSpace(dir) == "" {
		return ctx
	}
	return context.WithValue(ctx, scratchReadOnlyDirKey{}, dir)
}

func scratchReadOnlyDirFrom(ctx context.Context) string {
	dir, _ := ctx.Value(scratchReadOnlyDirKey{}).(string)
	return dir
}

// effectiveScratchReadOnlyDir returns the validated canonical read-only
// workspace scratch directory for a command under ctx, preferring an explicit
// per-turn context grant over spec.ScratchReadOnlyDir (Implements: SCR-13).
func effectiveScratchReadOnlyDir(spec OSSandboxSpec, ctx context.Context) string {
	if dir := scratchReadOnlyDirFrom(ctx); dir != "" {
		turnSpec := spec
		turnSpec.ScratchReadOnlyDir = dir
		return resolvedScratchReadOnlyDir(turnSpec)
	}
	return resolvedScratchReadOnlyDir(spec)
}

// resolvedScratchReadOnlyDir validates spec.ScratchReadOnlyDir and returns its
// canonical absolute path when eligible for opt-in read-only mounting, or ""
// otherwise (Implements: SCR-13). Global scratches and other workspaces'
// scratches are always rejected.
func resolvedScratchReadOnlyDir(spec OSSandboxSpec) string {
	raw := strings.TrimSpace(spec.ScratchReadOnlyDir)
	if raw == "" {
		return ""
	}
	dir := canonicalPath(raw)
	if !filepath.IsAbs(dir) {
		return ""
	}
	if global := canonicalPath(spec.GlobalScratchDir); global != "" && pathEqualOrUnder(dir, global) {
		return ""
	}
	if defGlobal := canonicalPath(config.GlobalScratchDir("", "")); defGlobal != "" && pathEqualOrUnder(dir, defGlobal) {
		return ""
	}
	if allowed := canonicalPath(spec.WorkspaceScratchDir); allowed != "" && dir != allowed {
		return ""
	}
	return dir
}

func canonicalPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = filepath.Clean(config.ExpandHome(p))
	if real, err := resolveExistingPrefix(p); err == nil {
		return filepath.Clean(real)
	}
	return p
}

func pathEqualOrUnder(p, base string) bool {
	if p == "" || base == "" {
		return false
	}
	p = filepath.Clean(p)
	base = filepath.Clean(base)
	return p == base || strings.HasPrefix(p, base+string(filepath.Separator))
}

// scanRoots returns the directories to walk for blocked-path discovery.
func (s OSSandboxSpec) scanRoots() []string {
	if s.ScanDirs != nil {
		return slices.Clone(s.ScanDirs)
	}
	return append(slices.Clone(s.WritableDirs), s.ReadOnlyDirs...)
}

// wslProbeCache stores cached Bubblewrap probe results for one WSL distro.
type wslProbeCache struct {
	secretDirs  []string
	secretFiles []string
}

// sharedSandbox is what sandboxes built for the same caller share.
type sharedSandbox struct {
	probed    atomic.Bool
	scan      *blockedScan // built on first use, for the caller's blocked paths
	mu        sync.Mutex
	wslProbes map[string]wslProbeCache
}

// blockedScan returns the shared scan, made for spec's blocked paths the
// first time.
func (s *sharedSandbox) blockedScan(spec OSSandboxSpec) *blockedScan {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scan == nil {
		s.scan = newBlockedScan(OSSandboxSpec{Blocked: spec.Blocked})
	}
	return s.scan
}

// OSSandbox wraps command argv so they run under the platform sandbox
// (.agents/specs/001 OVER-02; .agents/specs/003 SEC-01, SEC-02).
type OSSandbox struct {
	mode   ShellSandboxMode
	active bool
	reason string // why it is inactive
	wrapFn sandboxWrapper
	// prepare readies a command's process where wrapping its argv can't
	// (Windows' restricted token); nil when there's nothing to do.
	prepare      func(*exec.Cmd) (func(), error)
	limitWarning func() string
	spec         OSSandboxSpec
}

// sandboxWrapper rewrites a command's argv to run it sandboxed. Getting
// ready may take a while (Linux scans for blocked paths): it stops with
// ctx's error when ctx ends first, and the command doesn't start.
type sandboxWrapper = func(ctx context.Context, argv []string) ([]string, error)

// platformSandbox returns a wrapper that sandboxes commands, or an error if
// this platform can't. Replaced in tests.
var platformSandbox = nativeSandbox

// platformPrepare is what readies each command's process for the sandbox
// (nil: wrapping its argv does it). Replaced in tests.
var platformPrepare = nativePrepare

// prefixWrapper returns a wrapper that prepends a fixed argv prefix.
func prefixWrapper(prefix ...string) sandboxWrapper {
	return func(_ context.Context, argv []string) ([]string, error) {
		return append(append([]string(nil), prefix...), argv...), nil
	}
}

// NewOSSandbox sets up the shell sandbox. In "required" mode an unavailable
// sandbox is an error, so the CLI fails closed at startup rather than
// silently running commands unconfined.
func NewOSSandbox(spec OSSandboxSpec) (*OSSandbox, error) {
	switch spec.Mode {
	case "":
		spec.Mode = SandboxAuto
	case SandboxAuto, SandboxRequired, SandboxOff:
	default:
		return nil, fmt.Errorf("invalid sandbox.shell mode %q (use auto, required, or off)", spec.Mode)
	}
	s := &OSSandbox{mode: spec.Mode, spec: spec}
	if spec.Mode == SandboxOff {
		s.reason = "disabled by configuration"
		return s, nil
	}
	var limitFn func() string
	if spec.setLimitWarning == nil {
		spec.setLimitWarning = func(fn func() string) { limitFn = fn }
	}
	wrap, err := platformSandbox(spec)
	if err != nil {
		if spec.Mode == SandboxRequired {
			return nil, fmt.Errorf("sandbox.shell is \"required\" but %w: %v. %s", api.ErrSandboxUnavailable, err, sandboxHint)
		}
		s.reason = err.Error()
		return s, nil
	}
	s.active, s.wrapFn, s.prepare, s.limitWarning = true, wrap, platformPrepare(spec), limitFn
	return s, nil
}

// LimitWarning returns the active OS sandbox scan-limit warning when a scan cap
// has been tripped during execution, or "" otherwise.
func (s *OSSandbox) LimitWarning() string {
	if s == nil || s.limitWarning == nil {
		return ""
	}
	return s.limitWarning()
}

// Active reports whether shell commands run sandboxed.
func (s *OSSandbox) Active() bool { return s != nil && s.active }

// Status describes the sandbox state for users.
func (s *OSSandbox) Status() string {
	switch {
	case s == nil:
		return "off"
	case s.active:
		net := "network blocked"
		if s.spec.AllowNetwork {
			net = "network allowed"
		}
		if sandboxLimits != "" && s.spec.ShellKind != ShellWSL {
			net = sandboxLimits
		}
		return fmt.Sprintf("on (writes limited to %d dirs, %s)", len(s.spec.WritableDirs), net)
	default:
		return "off: " + s.reason
	}
}

// wrapCtx is argv sandboxed, or ctx's error if ctx ends while the sandbox
// gets ready for it.
// prepareCmd readies cmd's process for the sandbox, returning what to
// release once it has ended.
func (s *OSSandbox) prepareCmd(cmd *exec.Cmd) (func(), error) {
	if !s.Active() || s.prepare == nil {
		return nil, nil
	}
	return s.prepare(cmd)
}

func (s *OSSandbox) wrapCtx(ctx context.Context, argv []string) ([]string, error) {
	if !s.Active() {
		return argv, nil
	}
	return s.wrapFn(ctx, argv)
}

// DefaultShellWritableDirs returns scratch locations commands commonly need:
// the temp dirs and the user cache dir (e.g. the Go build cache).
func DefaultShellWritableDirs() []string {
	if dirs := platformWritableDirs(); dirs != nil {
		return dirs
	}
	var dirs []string
	add := func(d string) {
		if d == "" {
			return
		}
		if real, err := canonicalDir(d); err == nil {
			dirs = append(dirs, real)
		}
	}
	tmp := os.TempDir()
	add(tmp)
	// macOS per-user temp lives in /var/folders/xx/yyy/T; its siblings (C, 0)
	// hold per-user caches that many tools write to.
	if strings.HasPrefix(tmp, "/var/folders/") || strings.HasPrefix(tmp, "/private/var/folders/") {
		add(filepath.Dir(filepath.Clean(tmp)))
	}
	add("/tmp")
	add("/var/tmp")
	if cache, err := os.UserCacheDir(); err == nil {
		add(cache)
	}
	return dirs
}

// seatbeltProfile renders a macOS sandbox profile for spec. Rule order
// matters: later rules override earlier ones, so blocked paths come last.
func seatbeltProfile(spec OSSandboxSpec) string {
	var sb strings.Builder
	sb.WriteString("(version 1)\n(allow default)\n(deny file-write*)\n(allow file-write*\n")
	for _, d := range spec.WritableDirs {
		fmt.Fprintf(&sb, "  (subpath %s)\n", sbplString(d))
	}
	sb.WriteString("  (literal \"/dev/null\") (literal \"/dev/zero\") (literal \"/dev/tty\") (literal \"/dev/dtracehelper\")\n")
	sb.WriteString("  (regex #\"^/dev/ttys[0-9]+$\") (regex #\"^/dev/fd/\"))\n")
	if len(spec.ReadOnlyDirs) > 0 {
		sb.WriteString("(deny file-write*\n")
		for _, d := range spec.ReadOnlyDirs {
			fmt.Fprintf(&sb, "  (subpath %s)\n", sbplString(d))
		}
		sb.WriteString(")\n")
	}
	sb.WriteString(gitControlSBPL(spec.WritableDirs))
	denyPrivateDirs(&sb, privateDirs(), append(slices.Clone(spec.WritableDirs), spec.ReadOnlyDirs...))
	if regexes := spec.Blocked.sbplRegexes(); len(regexes) > 0 {
		sb.WriteString("(deny file-read* file-write*\n")
		for _, re := range regexes {
			fmt.Fprintf(&sb, "  (regex #\"%s\")\n", strings.ReplaceAll(re, `"`, `\"`))
		}
		sb.WriteString(")\n")
	}
	if scratchRO := resolvedScratchReadOnlyDir(spec); scratchRO != "" {
		// Implements: SCR-13 — opt-in read-only access to this workspace's
		// scratches directory only; writes remain denied, and global/other
		// workspace scratches remain blocked by the deny rules above.
		fmt.Fprintf(&sb, "(allow file-read*\n  (subpath %s)\n)\n", sbplString(scratchRO))
		fmt.Fprintf(&sb, "(deny file-write*\n  (subpath %s)\n)\n", sbplString(scratchRO))
	}
	allowedSocks := resolvedAllowedUnixSockets(spec)
	if !spec.AllowNetwork {
		sb.WriteString("(deny network*)\n")
		if len(spec.AllowUnixSockets) > 0 {
			// Implements: PIDX-13 — permit only explicitly listed per-lease
			// Unix sockets when network is off (never ~/.blitz/run).
			for _, s := range allowedSocks {
				fmt.Fprintf(&sb, "(allow network-outbound (remote unix-socket (literal %s)))\n", sbplString(s))
			}
		} else {
			sb.WriteString("(allow network* (remote unix-socket))\n")
		}
	} else if len(allowedSocks) > 0 {
		for _, s := range allowedSocks {
			fmt.Fprintf(&sb, "(allow network-outbound (remote unix-socket (literal %s)))\n", sbplString(s))
		}
	}
	denyServiceSockets(&sb)
	return sb.String()
}

// resolvedAllowedUnixSockets validates spec.AllowUnixSockets and returns
// canonical absolute socket paths, strictly rejecting any path inside
// ~/.blitz/run or matching a guarded Blitz service socket (Implements: PIDX-13).
func resolvedAllowedUnixSockets(spec OSSandboxSpec) []string {
	if len(spec.AllowUnixSockets) == 0 {
		return nil
	}
	runDirs, guardedSocks := serviceSockets()
	var out []string
	add := func(p string) {
		if p == "" || !filepath.IsAbs(p) || slices.Contains(out, p) {
			return
		}
		for _, d := range runDirs {
			if pathEqualOrUnder(p, d) {
				return
			}
		}
		if slices.Contains(guardedSocks, p) {
			return
		}
		out = append(out, p)
	}
	for _, raw := range spec.AllowUnixSockets {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		expanded := filepath.Clean(config.ExpandHome(trimmed))
		if !filepath.IsAbs(expanded) {
			continue
		}
		// Reject if either the given path or its resolved canonical path
		// falls under a guarded service run dir or socket.
		canon := canonicalPath(expanded)
		blocked := false
		for _, cand := range []string{expanded, canon} {
			for _, d := range runDirs {
				if pathEqualOrUnder(cand, d) {
					blocked = true
					break
				}
			}
			if blocked || slices.Contains(guardedSocks, cand) {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		add(canon)
		if expanded != canon {
			add(expanded)
		}
	}
	return out
}

// denyServiceSockets keeps commands from connecting to the service's
// sockets and anything in Blitz's run folder, or writing (moving a socket
// away) there, whatever the network setting: last, so it wins over the
// Unix sockets allowed above. The copies of credentials in the run folder
// stay readable.
func denyServiceSockets(sb *strings.Builder) {
	dirs, socks := serviceSockets()
	if len(dirs)+len(socks) == 0 {
		return
	}
	sb.WriteString("(deny network-outbound file-write*\n")
	for _, d := range dirs {
		fmt.Fprintf(sb, "  (subpath %s)\n", sbplString(d))
	}
	for _, s := range socks {
		fmt.Fprintf(sb, "  (literal %s)\n", sbplString(s))
	}
	sb.WriteString(")\n")
}

// privateDirs are the folders macOS guards with a prompt ("Blitz would like
// to access files in your Music folder"): the user's personal folders,
// iCloud Drive, the apps' own data, and other volumes. A command that
// sweeps the disk (find /, a search for a tool) would make macOS ask on
// Blitz's behalf, once per folder and again after every update (each build
// is a new app to macOS). Commands can't read inside them, so they skip
// them instead; a workspace or allowed folder inside one stays readable.
var privateDirs = func() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return []string{"/Volumes"}
	}
	dirs := []string{"/Volumes"}
	for _, d := range []string{
		"Desktop", "Documents", "Downloads", "Movies", "Music", "Pictures",
		"Library/Mobile Documents", "Library/Mail", "Library/Messages", "Library/Calendars",
		"Library/Application Support/AddressBook", "Library/Safari",
	} {
		dirs = append(dirs, filepath.Join(home, d))
	}
	return dirs
}

// denyPrivateDirs denies reading inside each private dir (and listing it: its
// own metadata stays readable, so ls -la ~ still works), then allows again
// the roots inside one (later rules win).
func denyPrivateDirs(sb *strings.Builder, private, roots []string) {
	if len(private) == 0 {
		return
	}
	sb.WriteString("(deny file-read*\n")
	for _, d := range private {
		fmt.Fprintf(sb, "  (regex #\"^%s/\")\n", strings.ReplaceAll(regexp.QuoteMeta(d), `"`, `\"`))
	}
	sb.WriteString(")\n(deny file-read-data\n")
	for _, d := range private {
		fmt.Fprintf(sb, "  (literal %s)\n", sbplString(d))
	}
	sb.WriteString(")\n")
	var inside []string
	for _, r := range roots {
		for _, d := range private {
			if r == d || strings.HasPrefix(r, d+string(filepath.Separator)) {
				inside = append(inside, r)
				break
			}
		}
	}
	if len(inside) > 0 {
		sb.WriteString("(allow file-read*\n")
		for _, r := range inside {
			fmt.Fprintf(sb, "  (subpath %s)\n", sbplString(r))
		}
		sb.WriteString(")\n")
	}
}

func sbplString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}
