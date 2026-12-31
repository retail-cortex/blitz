// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package terminal runs the person's shell in a pseudo-terminal for the
// window's terminal tab (spec_062_terminal): one Manager a workspace, each
// Terminal keeping its recent output as scrollback that a watcher replays
// from an offset, so a window that reloads picks a terminal up as it was.
//
// A terminal is the person's, not the agent's: it runs outside the agent's
// sandbox and nothing of its text reaches a model or the logs (TRM-02).
package terminal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/wsl"
)

// Limits (TRM-05).
const (
	// DefaultMax is how many terminals a workspace keeps at once.
	DefaultMax = 10
	// DefaultScrollback is how many bytes of output a terminal keeps.
	DefaultScrollback = 2 << 20
	// MaxWrite is the most input one write takes.
	MaxWrite = 64 << 10
	// maxSize is the most columns or rows a terminal takes.
	maxSize = 1000
)

// Errors a caller tells apart.
var (
	// ErrUnknown is a terminal that isn't there (or was closed).
	ErrUnknown = errors.New("no such terminal")
	// ErrTooMany is a terminal past the workspace's limit.
	ErrTooMany = errors.New("too many terminals")
	// ErrUnsupported is a platform without pseudo-terminals.
	ErrUnsupported = errors.New("terminals aren't supported on this system yet")
	// ErrClosed is a manager whose workspace has closed.
	ErrClosed = errors.New("the workspace's terminals are closed")
	// ErrNotReading is input the shell hasn't taken for WriteTimeout: what
	// runs in it isn't reading (a hung program, an ssh whose network went),
	// so its input is full (TRM-13a).
	ErrNotReading = errors.New("the terminal isn't taking input: what runs in it isn't reading")
	// ErrExited is input for a shell that has exited.
	ErrExited = errors.New("the terminal's shell has exited")
)

// WriteTimeout is how long input waits for room in the shell's input
// before the write fails with ErrNotReading (TRM-13a); a variable for
// tests.
var WriteTimeout = 5 * time.Second

// inputQueue is how many writes wait behind one the PTY is taking.
const inputQueue = 64

// killAfter is how long a closed terminal's shell has to end after its
// hangup before it's killed (TRM-03); a variable for tests.
var killAfter = 2 * time.Second

// drainFor is how long the output is read after the shell exits, when the
// PTY stays open (a background process holds it).
var drainFor = 200 * time.Millisecond

// process is a shell started in a pseudo-terminal: its output (Read) and
// input (Write), and the shell itself. Close comes after Wait.
type process interface {
	io.ReadWriter
	// Resize sets the pseudo-terminal's size.
	Resize(cols, rows uint16) error
	// Close closes the pseudo-terminal, which ends a Read in progress.
	Close() error
	// Wait waits for the shell to exit, for its exit code.
	Wait() (int, error)
	// HangUp asks the shell to end, as closing a terminal window does.
	HangUp()
	// Kill ends the shell and what it started.
	Kill()
}

// start starts shell in a pseudo-terminal of cols×rows (ErrUnsupported
// where there are none); a variable for tests.
var start = startPTY

// Terminal is one shell in a pseudo-terminal.
type Terminal struct {
	pty   process
	limit int

	mu      sync.Mutex
	info    Info
	buf     []byte // the last output, at most limit bytes
	end     int64  // the offset after buf's last byte, from the start
	changed chan struct{}
	readEOF bool
	done    chan struct{} // closed when the shell has exited and its output is read
	once    sync.Once
	in      chan []byte // input for the writer, in order (TRM-13a)
}

// Info is the terminal as the window lists it.
func (t *Terminal) Info() Info {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.info
}

// Write writes to the shell's input (TRM-13), through the terminal's
// writer: a PTY whose input is full blocks its writer, never the caller,
// who gets ErrNotReading once the queue has had no room for WriteTimeout
// (TRM-13a).
func (t *Terminal) Write(p []byte) error {
	if len(p) > MaxWrite {
		return fmt.Errorf("at most %d bytes a write", MaxWrite)
	}
	// Done first: the queue may have room once the writer has stopped,
	// and select picks at random.
	select {
	case <-t.done:
		return ErrExited
	default:
	}
	timer := time.NewTimer(WriteTimeout)
	defer timer.Stop()
	select {
	case t.in <- slices.Clone(p):
		return nil
	case <-t.done:
		return ErrExited
	case <-timer.C:
		return ErrNotReading
	}
}

// write gives the queued input to the PTY until the shell is done; a
// write the shell isn't reading blocks here, and ends when the PTY closes.
func (t *Terminal) write() {
	for {
		select {
		case p := <-t.in:
			if _, err := t.pty.Write(p); err != nil {
				return
			}
		case <-t.done:
			return
		}
	}
}

// Resize sets the terminal's size (TRM-11).
func (t *Terminal) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 || cols > maxSize || rows > maxSize {
		return fmt.Errorf("a size of %d×%d: 1 to %d each", cols, rows, maxSize)
	}
	return t.pty.Resize(cols, rows)
}

// Chunk is output a watcher is sent: Data ends at Offset (counted from the
// terminal's start); Skipped is output before Data that was no longer in
// the scrollback (older than it, or come and gone while the watcher was
// behind); Exited ends the stream with the shell's exit code.
type Chunk struct {
	Data     []byte
	Offset   int64
	Skipped  int64
	Exited   bool
	ExitCode int
}

// Watch sends the output after from, then each new output as it comes,
// until the shell exits (a last Chunk with Exited) or ctx ends (TRM-12).
func (t *Terminal) Watch(ctx context.Context, from int64, send func(Chunk) error) error {
	from = max(from, 0)
	for {
		t.mu.Lock()
		start := t.end - int64(len(t.buf))
		var c Chunk
		if from < start { // older than the scrollback, or a watcher that fell behind
			c.Skipped = start - from
			from = start
		}
		if from < t.end {
			c.Data = slices.Clone(t.buf[from-start:])
			from = t.end
		}
		c.Offset = from
		changed, exited := t.changed, t.readEOF && t.info.Exited
		code := t.info.ExitCode
		t.mu.Unlock()
		if len(c.Data) > 0 || c.Skipped > 0 {
			if err := send(c); err != nil {
				return err
			}
		}
		if exited {
			return send(Chunk{Offset: from, Exited: true, ExitCode: code})
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// Done is closed when the shell has exited and its output is read.
func (t *Terminal) Done() <-chan struct{} { return t.done }

// read keeps the shell's output as scrollback and wakes the watchers.
func (t *Terminal) read() {
	b := make([]byte, 32<<10)
	for {
		n, err := t.pty.Read(b)
		if n > 0 {
			t.mu.Lock()
			t.buf = append(t.buf, b[:n]...)
			if over := len(t.buf) - t.limit; over > 0 {
				t.buf = slices.Clone(t.buf[over:]) // a fresh array: the old one goes
			}
			t.end += int64(n)
			t.wake()
			t.mu.Unlock()
		}
		if err != nil {
			t.mu.Lock()
			t.readEOF = true
			t.wake()
			t.mu.Unlock()
			t.finish()
			return
		}
	}
}

// wait records the shell's exit code when it exits.
func (t *Terminal) wait() {
	code, err := t.pty.Wait()
	if err != nil {
		code = -1
	}
	t.mu.Lock()
	t.info.Exited, t.info.ExitCode = true, code
	t.wake()
	t.mu.Unlock()
	t.finish()
}

// finish closes done once the shell has exited and its output is read. A
// process the shell left running in the background can hold the PTY open,
// so the read never ends by itself: a moment after the shell exits, the
// PTY is closed, which ends it with what was read.
func (t *Terminal) finish() {
	t.mu.Lock()
	exited, eof := t.info.Exited, t.readEOF
	if exited && !eof {
		d := drainFor
		t.mu.Unlock()
		time.AfterFunc(d, func() {
			t.mu.Lock()
			eof := t.readEOF
			t.mu.Unlock()
			if !eof {
				_ = t.pty.Close()
			}
		})
		return
	}
	if exited && eof {
		t.once.Do(func() { close(t.done) })
	}
	t.mu.Unlock()
}

// exited reports whether the shell has ended and been waited for.
func (t *Terminal) exited() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.info.Exited
}

// wake tells the watchers there's news; t.mu is held.
func (t *Terminal) wake() {
	close(t.changed)
	t.changed = make(chan struct{})
}

// close hangs the shell up, kills it if it hasn't ended in killAfter, and
// waits for it.
func (t *Terminal) close() {
	// Only a live shell is signalled: once it's reaped and its group is
	// empty, the group's ID may be another's (security review
	// terminal#6).
	if !t.exited() {
		t.pty.HangUp()
	}
	select {
	case <-t.done:
	case <-time.After(killAfter):
		if !t.exited() {
			t.pty.Kill()
		}
		<-t.done
	}
	_ = t.pty.Close()
}

// currentGOOS is the target operating system; a variable for tests.
var currentGOOS = runtime.GOOS

// Testability seams for shell resolution.
var (
	termLookPath   = exec.LookPath
	termFileExists = regularFileExists
)

func regularFileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// wslTerminalEnv are the WSLENV entries forwarded into WSL interactive
// terminals so terminal type, truecolor, program metadata, and UTF-8 reach the
// Linux shell (TRM-50a).
var wslTerminalEnv = []string{
	"TERM/u",
	"COLORTERM/u",
	"TERM_PROGRAM/u",
	"TERM_PROGRAM_VERSION/u",
	"LANG/u",
}

// LoginShell is the person's shell: $SHELL, else zsh on macOS and bash
// elsewhere (TRM-01). On Windows, where $SHELL is at most Git Bash's own,
// it's PowerShell 7 (pwsh), else Windows PowerShell, else cmd (TRM-50).
func LoginShell() string {
	if currentGOOS == "windows" {
		return windowsShell()
	}
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	if currentGOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/bash"
}

// ResolveShell resolves a configured terminal shell (tools.terminal_shell or a
// per-request override) into the executable path, launch arguments, and any
// extra environment entries to merge into the PTY process (Implements: TRM-50a).
func ResolveShell(setting, dir string) (shell string, args []string, extraEnv []string, err error) {
	s := strings.TrimSpace(setting)
	if s == "" {
		sh := LoginShell()
		return sh, defaultArgs(sh), nil, nil
	}
	if distro, ok := wsl.ParseSpec(s); ok {
		return resolveWSLShell(distro, dir)
	}
	if len(s) >= 4 && strings.EqualFold(s[:4], "wsl:") {
		return "", nil, nil, fmt.Errorf("invalid WSL shell specification %q: distro name must match [A-Za-z0-9._-]+", setting)
	}
	resolved, err := resolveExplicitShell(s)
	if err != nil {
		return "", nil, nil, err
	}
	return resolved, defaultArgs(resolved), nil, nil
}

func resolveWSLShell(distro, dir string) (string, []string, []string, error) {
	exe, err := wsl.FindExe(termLookPath)
	if err != nil {
		return "", nil, nil, err
	}
	args := []string{}
	cdDir := dir
	if dir != "" {
		wslDir, dirDistro, ok := wsl.ToWSLPath(dir)
		if distro == "" && ok && dirDistro != "" {
			distro = dirDistro
			cdDir = wslDir
		} else if distro != "" && ok && dirDistro != "" && strings.EqualFold(dirDistro, distro) {
			cdDir = wslDir
		}
	}
	if distro != "" {
		args = append(args, "-d", distro)
	}
	if cdDir != "" {
		args = append(args, "--cd", cdDir)
	}
	extraEnv := []string{"WSLENV=" + strings.Join(wslTerminalEnv, ":")}
	return exe, args, extraEnv, nil
}

func resolveExplicitShell(s string) (string, error) {
	if strings.ContainsAny(s, `/\`) {
		if termFileExists(s) {
			return s, nil
		}
		if resolved, err := termLookPath(s); err == nil && resolved != "" {
			return resolved, nil
		}
		return "", fmt.Errorf("terminal shell %q not found: %w", s, os.ErrNotExist)
	}
	if currentGOOS == "windows" && strings.EqualFold(s, "bash") {
		if gitBash := findGitBash(); gitBash != "" {
			return gitBash, nil
		}
	}
	resolved, err := termLookPath(s)
	if err != nil {
		return "", fmt.Errorf("terminal shell %q not found: %w", s, err)
	}
	return resolved, nil
}

func findGitBash() string {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	pf = strings.TrimRight(pf, `\/`)
	for _, rel := range []string{`\Git\bin\bash.exe`, `\Git\usr\bin\bash.exe`} {
		candidate := pf + rel
		if termFileExists(candidate) {
			return candidate
		}
	}
	return ""
}

func shellBaseName(shell string) string {
	base := filepath.Base(strings.ReplaceAll(shell, `\`, "/"))
	return strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
}

// defaultArgs are shell's arguments when none are given: a login shell's
// "-l", PowerShell's "-NoLogo" (it has no login mode), none for cmd or wsl
// (passing -l to wsl.exe invokes --list and exits, TRM-50a).
func defaultArgs(shell string) []string {
	switch shellBaseName(shell) {
	case "pwsh", "powershell":
		return []string{"-NoLogo"}
	case "cmd", "wsl":
		return []string{}
	}
	return []string{"-l"}
}

// Environment is env (the service's when nil) with what a terminal adds
// (TRM-01): its type and colours, Blitz as its program, and a UTF-8
// locale when none is set.
func Environment(env []string, version string) []string {
	if env == nil {
		env = os.Environ()
	}
	out := make([]string, 0, len(env)+5)
	hasLang := false
	for _, kv := range env {
		switch key(kv) {
		case "TERM", "COLORTERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION":
			continue
		case "LANG":
			hasLang = kv != "LANG="
		}
		out = append(out, kv)
	}
	out = append(out, "TERM=xterm-256color", "COLORTERM=truecolor", "TERM_PROGRAM=Blitz", "TERM_PROGRAM_VERSION="+version)
	if !hasLang {
		out = append(out, "LANG=en_US.UTF-8")
	}
	return out
}

func key(kv string) string {
	for i := range len(kv) {
		if kv[i] == '=' {
			return kv[:i]
		}
	}
	return kv
}
