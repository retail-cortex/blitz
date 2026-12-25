// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package terminal

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type startCall struct {
	shell, dir string
	args, env  []string
	cols, rows uint16
}

type fakeProcess struct {
	mu          sync.Mutex
	readBuf     []byte
	readClosed  bool
	readWake    chan struct{}
	written     [][]byte
	writeBlock  chan struct{}
	writeSignal chan struct{}
	writeErr    error
	resizes     [][2]uint16
	resizeErr   error
	waitDone    chan struct{}
	exitCode    int
	waitErr     error
	hangUps     int
	kills       int
	closes      int
	ignoreHUP   bool
	holdPTYOpen bool
	closed      chan struct{}
}

func newFakeProcess() *fakeProcess {
	return &fakeProcess{
		readWake: make(chan struct{}),
		waitDone: make(chan struct{}),
		closed:   make(chan struct{}),
	}
}

func (f *fakeProcess) wakeReadLocked() {
	close(f.readWake)
	f.readWake = make(chan struct{})
}

func (f *fakeProcess) emit(s string) {
	f.mu.Lock()
	f.readBuf = append(f.readBuf, s...)
	f.wakeReadLocked()
	f.mu.Unlock()
}

func (f *fakeProcess) closeRead() {
	f.mu.Lock()
	f.readClosed = true
	f.wakeReadLocked()
	f.mu.Unlock()
}

func (f *fakeProcess) exit(code int, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-f.waitDone:
		return
	default:
	}
	f.exitCode, f.waitErr = code, err
	close(f.waitDone)
	if !f.holdPTYOpen {
		f.readClosed = true
		f.wakeReadLocked()
	}
}

func (f *fakeProcess) Read(p []byte) (int, error) {
	for {
		f.mu.Lock()
		if len(f.readBuf) > 0 {
			n := copy(p, f.readBuf)
			f.readBuf = f.readBuf[n:]
			f.mu.Unlock()
			return n, nil
		}
		if f.readClosed {
			f.mu.Unlock()
			return 0, io.EOF
		}
		wake := f.readWake
		f.mu.Unlock()
		<-wake
	}
}

func (f *fakeProcess) Write(p []byte) (int, error) {
	f.mu.Lock()
	block, sig, closed := f.writeBlock, f.writeSignal, f.closed
	f.mu.Unlock()
	if sig != nil {
		select {
		case sig <- struct{}{}:
		default:
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-closed:
			return 0, io.ErrClosedPipe
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	f.written = append(f.written, slices.Clone(p))
	return len(p), nil
}

func (f *fakeProcess) Resize(cols, rows uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes = append(f.resizes, [2]uint16{cols, rows})
	return f.resizeErr
}

func (f *fakeProcess) Wait() (int, error) {
	<-f.waitDone
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exitCode, f.waitErr
}

func (f *fakeProcess) HangUp() {
	f.mu.Lock()
	f.hangUps++
	ignore := f.ignoreHUP
	f.mu.Unlock()
	if !ignore {
		f.exit(129, nil)
	}
}

func (f *fakeProcess) Kill() {
	f.mu.Lock()
	f.kills++
	f.mu.Unlock()
	f.exit(137, nil)
}

func (f *fakeProcess) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	f.readClosed = true
	f.wakeReadLocked()
	select {
	case <-f.closed:
	default:
		close(f.closed)
	}
	return nil
}

func (f *fakeProcess) writtenData() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.written))
	for i, b := range f.written {
		out[i] = string(b)
	}
	return out
}

func (f *fakeProcess) counts() (hangUps, kills, closes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hangUps, f.kills, f.closes
}

func useFakeStart(t *testing.T, fn func(string, []string, string, []string, uint16, uint16) (process, error)) {
	t.Helper()
	old := start
	start = fn
	t.Cleanup(func() { start = old })
}

func useFakeTimeouts(t *testing.T, wt, kill, drain time.Duration) {
	t.Helper()
	oldW, oldK, oldD := WriteTimeout, killAfter, drainFor
	WriteTimeout, killAfter, drainFor = wt, kill, drain
	t.Cleanup(func() { WriteTimeout, killAfter, drainFor = oldW, oldK, oldD })
}

func openFakeTerm(t *testing.T, m *Manager, o Options, fp *fakeProcess) (*Terminal, *startCall) {
	t.Helper()
	var got startCall
	useFakeStart(t, func(shell string, args []string, dir string, env []string, cols, rows uint16) (process, error) {
		got = startCall{shell: shell, args: slices.Clone(args), dir: dir, env: slices.Clone(env), cols: cols, rows: rows}
		return fp, nil
	})
	term, err := m.Open(o)
	require.NoError(t, err)
	return term, &got
}

func newFakeTerm(t *testing.T, scrollback int, configure ...func(*fakeProcess)) (*Manager, *Terminal, *fakeProcess) {
	t.Helper()
	m := NewManager(1, scrollback)
	t.Cleanup(m.CloseAll)
	fp := newFakeProcess()
	for _, fn := range configure {
		fn(fp)
	}
	term, _ := openFakeTerm(t, m, Options{Dir: "/w", Shell: "/bin/sh"}, fp)
	return m, term, fp
}

func fillInputQueue(t *testing.T, term *Terminal, fp *fakeProcess) {
	t.Helper()
	require.NoError(t, term.Write([]byte("first")))
	waitDone(t, fp.writeSignal)
	for range inputQueue {
		require.NoError(t, term.Write([]byte("q")))
	}
}

func waitDone(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for channel")
	}
}

func collectWatch(t *testing.T, term *Terminal, from int64) (string, []Chunk) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var b strings.Builder
	var chunks []Chunk
	err := term.Watch(ctx, from, func(c Chunk) error {
		b.Write(c.Data)
		chunks = append(chunks, c)
		return nil
	})
	require.NoError(t, err)
	return b.String(), chunks
}
