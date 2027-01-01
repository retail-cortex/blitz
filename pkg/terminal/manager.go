// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package terminal

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/wsl"
)

// Options are how a terminal starts.
type Options struct {
	// Dir is the folder it starts in (absolute).
	Dir string
	// Shell is the program to run; "" for the person's login shell.
	Shell string
	// Args are the shell's arguments; nil for a login shell's ("-l"; on
	// Windows "-NoLogo" for PowerShell, none for cmd).
	Args []string
	// Env is its environment; nil for the service's (TRM-01's additions
	// are made either way).
	Env []string
	// Cols and Rows are its size; 0 for 80×24.
	Cols, Rows uint16
	// Version is Blitz's, as TERM_PROGRAM_VERSION.
	Version string
}

// Info is a terminal as the window lists it.
type Info struct {
	ID       string
	Dir      string
	Shell    string
	Started  time.Time
	Exited   bool
	ExitCode int
}

// Manager keeps a workspace's terminals.
type Manager struct {
	max        int
	scrollback int

	mu     sync.Mutex
	terms  map[string]*Terminal
	order  []string
	closed bool
}

// NewManager is a manager keeping at most max terminals, each with
// scrollback bytes of output (0 for each's default).
func NewManager(max, scrollback int) *Manager {
	if max <= 0 {
		max = DefaultMax
	}
	if scrollback <= 0 {
		scrollback = DefaultScrollback
	}
	return &Manager{max: max, scrollback: scrollback, terms: map[string]*Terminal{}}
}

// Open starts a terminal (TRM-01, TRM-10).
func (m *Manager) Open(o Options) (*Terminal, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrClosed
	}
	if len(m.terms) >= m.max {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: at most %d", ErrTooMany, m.max)
	}
	m.mu.Unlock()

	shell := o.Shell
	if shell == "" {
		shell = LoginShell()
	}
	args := o.Args
	if args == nil {
		args = defaultArgs(shell)
	}
	cols, rows := o.Cols, o.Rows
	if cols == 0 || rows == 0 {
		cols, rows = 80, 24
	}
	env := Environment(o.Env, o.Version)
	if shellBaseName(shell) == "wsl" {
		env = wsl.MergeWSLENV(env, wslTerminalEnv...)
	}
	p, err := start(shell, args, o.Dir, env, cols, rows)
	if err != nil {
		return nil, err
	}
	t := &Terminal{
		info: Info{ID: newID(), Dir: o.Dir, Shell: shell, Started: time.Now()},
		pty:  p, limit: m.scrollback, done: make(chan struct{}), changed: make(chan struct{}),
		in: make(chan []byte, inputQueue),
	}
	m.mu.Lock()
	// Counted again as it's kept: opens at once each passed the check
	// before any was kept (security review terminal#5).
	tooMany := len(m.terms) >= m.max
	if m.closed || tooMany { // closed while it started, or the limit reached meanwhile
		m.mu.Unlock()
		// Its reader and waiter aren't started, so t.close() would wait for
		// them for ever (security review terminal#2): ended here instead.
		p.Kill()
		_, _ = p.Wait()
		go func() { _, _ = io.Copy(io.Discard, p) }() // a console that closes once its output is read
		_ = p.Close()
		if tooMany {
			return nil, fmt.Errorf("%w (%d)", ErrTooMany, m.max)
		}
		return nil, ErrClosed
	}
	m.terms[t.info.ID] = t
	m.order = append(m.order, t.info.ID)
	m.mu.Unlock()
	go t.read()
	go t.wait()
	go t.write()
	return t, nil
}

// Running is how many terminals are open.
func (m *Manager) Running() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.terms)
}

// Get is terminal id.
func (m *Manager) Get(id string) (*Terminal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.terms[id]
	if !ok {
		return nil, ErrUnknown
	}
	return t, nil
}

// List is the terminals, oldest first.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.terms[id].Info())
	}
	return out
}

// Close ends terminal id (TRM-03).
func (m *Manager) Close(id string) error {
	m.mu.Lock()
	t, ok := m.terms[id]
	if ok {
		delete(m.terms, id)
		m.order = slices.DeleteFunc(m.order, func(x string) bool { return x == id })
	}
	m.mu.Unlock()
	if !ok {
		return ErrUnknown
	}
	t.close()
	return nil
}

// CloseAll ends every terminal; none opens after it (the workspace closed).
func (m *Manager) CloseAll() {
	m.mu.Lock()
	m.closed = true
	terms := make([]*Terminal, 0, len(m.terms))
	for _, id := range m.order {
		terms = append(terms, m.terms[id])
	}
	m.terms, m.order = map[string]*Terminal{}, nil
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, t := range terms {
		wg.Go(t.close)
	}
	wg.Wait()
}

func newID() string {
	b := make([]byte, 6)
	_, _ = io.ReadFull(rand.Reader, b)
	return "term-" + hex.EncodeToString(b)
}
