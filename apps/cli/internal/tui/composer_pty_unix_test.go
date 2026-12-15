// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build darwin || linux

package tui

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func openTestPTY(t *testing.T, cols, rows uint16) (master, slave *os.File) {
	t.Helper()
	m, s, err := pty.Open()
	if err != nil {
		t.Skipf("pty unavailable: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
		_ = m.Close()
	})
	require.NoError(t, pty.Setsize(m, &pty.Winsize{Cols: cols, Rows: rows}))
	return m, s
}

func newPTYTerminalInput(t *testing.T, slave *os.File, o TerminalOptions) (*TerminalInput, <-chan struct{}) {
	t.Helper()
	fd := int(slave.Fd())
	rawTerm := newComposerKeys(fd)
	started := make(chan struct{}, 8)
	in, err := newTerminalInput(o, &terminalIO{
		stdin:    slave,
		stdout:   slave,
		stderr:   slave,
		isTTY:    func() bool { return term.IsTerminal(fd) },
		enterRaw: rawTerm.enter,
		leaveRaw: rawTerm.leave,
		getSize: func() (int, int) {
			w, h, err := term.GetSize(fd)
			if err != nil {
				return 80, 24
			}
			return w, h
		},
		ready: readyFunc(slave),
		getenv: func(k string) string {
			if k == "TERM_PROGRAM" {
				return "Ghostty"
			}
			return ""
		},
		onStart: func() {
			select {
			case started <- struct{}{}:
			default:
			}
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = in.Close() })
	return in, started
}

// End-to-end PTY test covering real termios raw mode (ICRNL cleared so \r stays
// Enter and \n stays Ctrl+J), bracketed paste of multi-line Go source code,
// paste chip rendering, clean termios restoration, and context cancellation.
func TestComposerPTYEndToEnd(t *testing.T) {
	master, slave := openTestPTY(t, 80, 24)
	fd := int(slave.Fd())

	origTermios, err := unix.IoctlGetTermios(fd, getTermios)
	require.NoError(t, err)

	// Drain master output asynchronously so writes never block on PTY buffer full.
	var captured syncBuffer
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		buf := make([]byte, 4096)
		for {
			n, rerr := master.Read(buf)
			if n > 0 {
				_, _ = captured.Write(buf[:n])
			}
			if rerr != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = slave.Close()
		_ = master.Close()
		<-drainDone
	})

	in, started := newPTYTerminalInput(t, slave, TerminalOptions{})

	// 1. Multi-line bracketed paste + Shift+Enter + Enter over a real PTY.
	goSrc := "package main\n\nfunc hello() string {\n\treturn \"world\"\n}"
	go func() {
		<-started
		_, _ = master.Write([]byte("review "))
		_, _ = master.Write([]byte("\x1b[200~" + goSrc + "\x1b[201~"))
		_, _ = master.Write([]byte("\x1b[13;2uthanks\r"))
	}()
	got, err := within(t, func() (string, error) {
		return in.ReadInput(context.Background(), "blitz › ")
	})
	require.NoError(t, err)
	assert.Equal(t, "review "+goSrc+"\nthanks", got)

	// Termios must be restored to original ICANON/ECHO/ICRNL flags on exit.
	afterTermios, err := unix.IoctlGetTermios(fd, getTermios)
	require.NoError(t, err)
	assert.Equal(t, origTermios.Lflag, afterTermios.Lflag)
	assert.Equal(t, origTermios.Iflag, afterTermios.Iflag)

	// 2. Context cancellation on an idle PTY prompt returns cleanly via select(2)
	// without closing TerminalInput or leaking goroutines.
	cctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()
	_, err = within(t, func() (string, error) {
		return in.ReadInput(cctx, "blitz › ")
	})
	require.ErrorIs(t, err, context.Canceled)

	// 3. Subsequent read works cleanly after cancellation.
	go func() {
		<-started
		_, _ = master.Write([]byte("after cancel\r"))
	}()
	got, err = within(t, func() (string, error) {
		return in.ReadInput(context.Background(), "blitz › ")
	})
	require.NoError(t, err)
	assert.Equal(t, "after cancel", got)

	// 4. AskSecret on a real PTY uses term.ReadPassword and never echoes the secret.
	go func() {
		time.Sleep(60 * time.Millisecond)
		_, _ = master.Write([]byte("top-secret-token\r"))
	}()
	secret, err := within(t, func() (string, error) {
		return in.AskSecret(context.Background(), "Secret: ")
	})
	require.NoError(t, err)
	assert.Equal(t, "top-secret-token", secret)

	captured.mu.Lock()
	screen := captured.b.String()
	captured.mu.Unlock()
	assert.Contains(t, screen, "[Pasted text #1 +5 lines]")
	assert.Contains(t, screen, seqEnableBracketedPaste)
	assert.Contains(t, screen, seqDisableBracketedPaste)
	assert.NotContains(t, screen, "top-secret-token")
	assert.True(t, strings.Contains(screen, "after cancel"))
}
