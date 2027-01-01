// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/retail-cortex/blitz/pkg/terminal"
)

// Terminals are the workspace's terminals (spec_062_terminal), made when
// first asked for and closed with the workspace (TRM-03).
func (w *Workspace) Terminals() *terminal.Manager {
	w.termsMu.Lock()
	defer w.termsMu.Unlock()
	if w.terms == nil {
		w.terms = terminal.NewManager(0, 0)
	}
	return w.terms
}

// OpenTerminal starts the person's shell in dir, a folder in the workspace
// ("" for the workspace itself), at cols×rows (TRM-01, TRM-04). version is
// Blitz's, for TERM_PROGRAM_VERSION.
func (w *Workspace) OpenTerminal(dir string, cols, rows uint16, version string) (*terminal.Terminal, error) {
	return w.OpenTerminalWithShell(dir, "", cols, rows, version)
}

// OpenTerminalWithShell starts a terminal in dir, a folder in the workspace
// ("" for the workspace itself), at cols×rows using shellOverride when
// non-empty, else tools.terminal_shell, else the platform default login shell
// (Implements: TRM-01, TRM-04, TRM-50a).
func (w *Workspace) OpenTerminalWithShell(dir, shellOverride string, cols, rows uint16, version string) (*terminal.Terminal, error) {
	real, err := w.resolveTerminalDir(dir)
	if err != nil {
		return nil, err
	}
	shellSetting := strings.TrimSpace(shellOverride)
	if shellSetting == "" {
		shellSetting = strings.TrimSpace(w.settings().Tools.TerminalShell)
	}
	shell, args, extraEnv, err := terminal.ResolveShell(shellSetting, real)
	if err != nil {
		return nil, err
	}
	var env []string
	if len(extraEnv) > 0 {
		env = append(os.Environ(), extraEnv...)
	}
	// The folder checked is the folder the shell starts in (security
	// review terminal#7): a link swapped in after can't move it.
	t, err := w.Terminals().Open(terminal.Options{
		Dir:     real,
		Shell:   shell,
		Args:    args,
		Env:     env,
		Cols:    cols,
		Rows:    rows,
		Version: version,
	})
	if err != nil {
		return nil, err
	}
	info := t.Info()
	slog.Info("terminal opened", "workspace", w.Dir(), "dir", dir, "shell", info.Shell) // never its text (TRM-02)
	go func() {
		<-t.Done()
		slog.Info("terminal ended", "workspace", w.Dir(), "exit_code", t.Info().ExitCode)
	}()
	return t, nil
}

func (w *Workspace) resolveTerminalDir(dir string) (string, error) {
	abs := w.Dir()
	rootDir := w.Dir()
	if strings.TrimSpace(dir) != "" {
		rel, _, external, _, err := w.resolveUserPath(dir)
		if err != nil {
			return "", err
		}
		if external {
			abs = rel
			if rd := w.files().UserRootDir(rel); rd != "" {
				rootDir = filepath.FromSlash(rd)
			}
		} else {
			abs = filepath.Join(abs, rel)
		}
	}
	// A link in the root mustn't start a shell outside it.
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadPath, err)
	}
	root, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return "", err
	}
	sepRoot := strings.TrimSuffix(root, string(filepath.Separator)) + string(filepath.Separator)
	if real != root && !strings.HasPrefix(real, sepRoot) {
		return "", fmt.Errorf("%w: %s is outside the workspace", ErrBadPath, dir)
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%w: %s isn't a folder", ErrBadPath, dir)
	}
	return real, nil
}

// TerminalDir formats a terminal working directory abs for RPC responses:
// "" for the primary workspace root, workspace-relative slash path inside the
// primary root, canonical slash-form path inside a configured external root,
// or "" if abs is outside configured workspace roots.
func (w *Workspace) TerminalDir(abs string) string {
	_, slash, _, external, _, err := w.files().ResolveUserPath(abs)
	if err != nil {
		return ""
	}
	if !external && slash == "." {
		return ""
	}
	return slash
}

// closeTerminals ends the workspace's terminals as it closes.
func (w *Workspace) closeTerminals() {
	w.termsMu.Lock()
	// A closed manager stays, so Terminals() after Close opens none
	// (security review terminal#4).
	if w.terms == nil {
		w.terms = terminal.NewManager(0, 0)
	}
	m := w.terms
	w.termsMu.Unlock()
	m.CloseAll()
}
