// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package terminal

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFakeManagerOpenDefaults(t *testing.T) {
	t.Setenv("SHELL", "/bin/zsh")
	for _, tc := range []struct {
		name               string
		opts               Options
		wantSh             string
		wantArgs           []string
		wantCols, wantRows uint16
	}{
		{"all defaults", Options{Dir: "/work", Version: "2.0"}, "/bin/zsh", []string{"-l"}, 80, 24},
		{"explicit options", Options{Dir: "/app", Shell: "/bin/sh", Args: []string{"-i"}, Cols: 120, Rows: 40}, "/bin/sh", []string{"-i"}, 120, 40},
		{"zero cols uses default size", Options{Dir: "/app", Shell: "/bin/sh", Rows: 30}, "/bin/sh", []string{"-l"}, 80, 24},
		{"zero rows uses default size", Options{Dir: "/app", Shell: "/bin/sh", Cols: 100}, "/bin/sh", []string{"-l"}, 80, 24},
		{"empty non-nil args preserved", Options{Dir: "/app", Shell: "/bin/sh", Args: []string{}, Cols: 90, Rows: 25}, "/bin/sh", []string{}, 90, 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewManager(0, 0)
			t.Cleanup(m.CloseAll)
			term, got := openFakeTerm(t, m, tc.opts, newFakeProcess())
			assert.Equal(t, tc.wantSh, got.shell)
			assert.Equal(t, tc.wantArgs, got.args)
			assert.Equal(t, tc.opts.Dir, got.dir)
			assert.Equal(t, tc.wantCols, got.cols)
			assert.Equal(t, tc.wantRows, got.rows)
			assert.Contains(t, got.env, "TERM=xterm-256color")
			assert.True(t, strings.HasPrefix(term.Info().ID, "term-"))
			assert.Equal(t, 1, m.Running())
		})
	}
}

func TestFakeManagerOpenErrors(t *testing.T) {
	errBoom := errors.New("start failed")
	for _, tc := range []struct {
		name    string
		setup   func(*testing.T) *Manager
		wantErr error
	}{
		{"start returns error", func(t *testing.T) *Manager {
			t.Helper()
			useFakeStart(t, func(string, []string, string, []string, uint16, uint16) (process, error) { return nil, errBoom })
			return NewManager(2, 64)
		}, errBoom},
		{"manager already closed", func(t *testing.T) *Manager {
			t.Helper()
			m := NewManager(2, 64)
			m.CloseAll()
			return m
		}, ErrClosed},
		{"manager at max capacity", func(t *testing.T) *Manager {
			t.Helper()
			m, _, _ := newFakeTerm(t, 64)
			return m
		}, ErrTooMany},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.setup(t).Open(Options{Dir: "/w", Shell: "/bin/sh"})
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestFakeManagerOpenConcurrent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		interfere func(*testing.T, *Manager)
		wantErr   error
	}{
		{"closed while start is running", func(t *testing.T, m *Manager) { t.Helper(); m.CloseAll() }, ErrClosed},
		{"limit reached while start is running", func(t *testing.T, m *Manager) {
			t.Helper()
			_, err := m.Open(Options{Dir: "/w", Shell: "/bin/sh"})
			require.NoError(t, err)
		}, ErrTooMany},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewManager(1, 64)
			t.Cleanup(m.CloseAll)
			firstFP, started, release := newFakeProcess(), make(chan struct{}), make(chan struct{})
			var once sync.Once
			useFakeStart(t, func(string, []string, string, []string, uint16, uint16) (process, error) {
				blocked := false
				once.Do(func() { blocked = true })
				if blocked {
					close(started)
					<-release
					return firstFP, nil
				}
				return newFakeProcess(), nil
			})
			errCh := make(chan error, 1)
			go func() {
				_, err := m.Open(Options{Dir: "/w", Shell: "/bin/sh"})
				errCh <- err
			}()
			waitDone(t, started)
			tc.interfere(t, m)
			close(release)

			assert.ErrorIs(t, <-errCh, tc.wantErr)
			_, kills, closes := firstFP.counts()
			assert.Equal(t, 1, kills)
			assert.GreaterOrEqual(t, closes, 1)
		})
	}
}

func TestFakeManagerLifecycle(t *testing.T) {
	m := NewManager(3, 64)
	useFakeStart(t, func(string, []string, string, []string, uint16, uint16) (process, error) {
		return newFakeProcess(), nil
	})
	assert.Zero(t, m.Running())

	t1, err := m.Open(Options{Dir: "/1", Shell: "/bin/sh"})
	require.NoError(t, err)
	t2, err := m.Open(Options{Dir: "/2", Shell: "/bin/sh"})
	require.NoError(t, err)
	t3, err := m.Open(Options{Dir: "/3", Shell: "/bin/sh"})
	require.NoError(t, err)

	assert.Equal(t, 3, m.Running())
	got, err := m.Get(t2.Info().ID)
	require.NoError(t, err)
	assert.Same(t, t2, got)
	_, err = m.Get("term-missing")
	assert.ErrorIs(t, err, ErrUnknown)
	assert.Equal(t, []string{t1.Info().ID, t2.Info().ID, t3.Info().ID}, ids(m.List()))

	require.NoError(t, m.Close(t2.Info().ID))
	assert.ErrorIs(t, m.Close(t2.Info().ID), ErrUnknown)
	assert.Equal(t, 2, m.Running())
	assert.Equal(t, []string{t1.Info().ID, t3.Info().ID}, ids(m.List()))

	m.CloseAll()
	assert.Zero(t, m.Running())
	assert.Empty(t, m.List())
	waitDone(t, t1.Done())
	waitDone(t, t3.Done())
}

func TestFakeTerminalWrite(t *testing.T) {
	t.Run("normal write clones input and rejects oversized", func(t *testing.T) {
		_, term, fp := newFakeTerm(t, 64, func(fp *fakeProcess) { fp.writeSignal = make(chan struct{}, 1) })
		buf := []byte("hello")
		require.NoError(t, term.Write(buf))
		buf[0] = 'X'
		waitDone(t, fp.writeSignal)
		require.Eventually(t, func() bool { return len(fp.writtenData()) == 1 }, time.Second, 5*time.Millisecond)
		assert.Equal(t, []string{"hello"}, fp.writtenData())
		assert.Error(t, term.Write(make([]byte, MaxWrite+1)))
	})

	t.Run("write to exited terminal returns ErrExited", func(t *testing.T) {
		_, term, fp := newFakeTerm(t, 64)
		fp.exit(0, nil)
		waitDone(t, term.Done())
		assert.ErrorIs(t, term.Write([]byte("late")), ErrExited)
	})

	t.Run("full queue times out with ErrNotReading", func(t *testing.T) {
		useFakeTimeouts(t, 25*time.Millisecond, 50*time.Millisecond, 50*time.Millisecond)
		_, term, fp := newFakeTerm(t, 64, func(fp *fakeProcess) {
			fp.writeBlock = make(chan struct{})
			fp.writeSignal = make(chan struct{}, 1)
		})
		fillInputQueue(t, term, fp)
		assert.ErrorIs(t, term.Write([]byte("overflow")), ErrNotReading)
	})

	t.Run("exit while blocked in full queue returns ErrExited", func(t *testing.T) {
		useFakeTimeouts(t, 2*time.Second, 50*time.Millisecond, 50*time.Millisecond)
		_, term, fp := newFakeTerm(t, 64, func(fp *fakeProcess) {
			fp.writeBlock = make(chan struct{})
			fp.writeSignal = make(chan struct{}, 1)
		})
		fillInputQueue(t, term, fp)
		errCh := make(chan error, 1)
		go func() { errCh <- term.Write([]byte("blocked")) }()
		time.Sleep(15 * time.Millisecond)
		fp.exit(0, nil)
		assert.ErrorIs(t, <-errCh, ErrExited)
	})

	t.Run("pty write error stops writer goroutine", func(t *testing.T) {
		_, term, fp := newFakeTerm(t, 64, func(fp *fakeProcess) {
			fp.writeErr = errors.New("broken pipe")
			fp.writeSignal = make(chan struct{}, 1)
		})
		require.NoError(t, term.Write([]byte("boom")))
		waitDone(t, fp.writeSignal)
	})
}

func TestFakeTerminalResize(t *testing.T) {
	errResize := errors.New("ioctl failed")
	wantErr := func(t *testing.T, err error, _ *fakeProcess) { t.Helper(); assert.Error(t, err) }
	for _, tc := range []struct {
		name       string
		cols, rows uint16
		resizeErr  error
		check      func(*testing.T, error, *fakeProcess)
	}{
		{"valid size", 120, 40, nil, func(t *testing.T, err error, fp *fakeProcess) {
			t.Helper()
			require.NoError(t, err)
			fp.mu.Lock()
			defer fp.mu.Unlock()
			assert.Equal(t, [][2]uint16{{120, 40}}, fp.resizes)
		}},
		{"pty resize error propagated", 80, 24, errResize, func(t *testing.T, err error, _ *fakeProcess) {
			t.Helper()
			assert.ErrorIs(t, err, errResize)
		}},
		{"zero cols rejected", 0, 24, nil, wantErr},
		{"zero rows rejected", 80, 0, nil, wantErr},
		{"cols over maxSize rejected", maxSize + 1, 24, nil, wantErr},
		{"rows over maxSize rejected", 80, maxSize + 1, nil, wantErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, term, fp := newFakeTerm(t, 64, func(fp *fakeProcess) { fp.resizeErr = tc.resizeErr })
			tc.check(t, term.Resize(tc.cols, tc.rows), fp)
		})
	}
}

func TestFakeTerminalWatch(t *testing.T) {
	t.Run("streams output clamps negative offset and sends exit", func(t *testing.T) {
		_, term, fp := newFakeTerm(t, 64)
		go func() {
			fp.emit("hello ")
			time.Sleep(10 * time.Millisecond)
			fp.emit("world")
			fp.exit(7, nil)
		}()
		out, chunks := collectWatch(t, term, -5)
		assert.Equal(t, "hello world", out)
		last := chunks[len(chunks)-1]
		assert.True(t, last.Exited)
		assert.Equal(t, 7, last.ExitCode)
		assert.Equal(t, int64(11), last.Offset)
	})

	t.Run("scrollback truncation reports skipped and offset catchup", func(t *testing.T) {
		_, term, fp := newFakeTerm(t, 10)
		fp.emit("0123456789abcdefghij")
		fp.exit(0, nil)
		waitDone(t, term.Done())

		out, chunks := collectWatch(t, term, 0)
		assert.Equal(t, "abcdefghij", out)
		require.Len(t, chunks, 2)
		assert.Equal(t, int64(10), chunks[0].Skipped)
		assert.Equal(t, int64(20), chunks[0].Offset)
		assert.True(t, chunks[1].Exited)

		tail, tailChunks := collectWatch(t, term, 15)
		assert.Equal(t, "fghij", tail)
		assert.Zero(t, tailChunks[0].Skipped)
	})

	t.Run("send error and context cancellation stop watch", func(t *testing.T) {
		_, term, fp := newFakeTerm(t, 64)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		assert.ErrorIs(t, term.Watch(ctx, 0, func(Chunk) error { return nil }), context.Canceled)

		errSend := errors.New("stream broken")
		fp.emit("data")
		fp.exit(0, nil)
		waitDone(t, term.Done())
		assert.ErrorIs(t, term.Watch(t.Context(), 0, func(Chunk) error { return errSend }), errSend)
	})
}

func TestFakeTerminalReadWaitFinish(t *testing.T) {
	t.Run("wait error records exit code -1", func(t *testing.T) {
		_, term, fp := newFakeTerm(t, 64)
		fp.exit(0, errors.New("waitpid failed"))
		waitDone(t, term.Done())
		assert.True(t, term.Info().Exited)
		assert.Equal(t, -1, term.Info().ExitCode)
	})

	t.Run("read EOF before wait completes waits for shell exit", func(t *testing.T) {
		_, term, fp := newFakeTerm(t, 64)
		fp.closeRead()
		time.Sleep(15 * time.Millisecond)
		assert.False(t, term.exited())
		fp.exit(3, nil)
		waitDone(t, term.Done())
		assert.Equal(t, 3, term.Info().ExitCode)
	})

	t.Run("background process holding PTY open is drained after drainFor", func(t *testing.T) {
		useFakeTimeouts(t, time.Second, time.Second, 20*time.Millisecond)
		_, term, fp := newFakeTerm(t, 64, func(fp *fakeProcess) { fp.holdPTYOpen = true })
		fp.emit("bg")
		fp.exit(0, nil)
		waitDone(t, term.Done())
		_, _, closes := fp.counts()
		assert.GreaterOrEqual(t, closes, 1)
	})

	t.Run("EOF arriving before drainFor avoids extra close", func(t *testing.T) {
		useFakeTimeouts(t, time.Second, time.Second, 40*time.Millisecond)
		_, term, fp := newFakeTerm(t, 64, func(fp *fakeProcess) { fp.holdPTYOpen = true })
		fp.exit(0, nil)
		require.Eventually(t, term.exited, time.Second, 2*time.Millisecond)
		fp.closeRead()
		waitDone(t, term.Done())
		time.Sleep(60 * time.Millisecond)
		_, _, closes := fp.counts()
		assert.Zero(t, closes)
	})
}

func TestFakeTerminalClose(t *testing.T) {
	noop := func(*testing.T, *fakeProcess, *Terminal) {}
	for _, tc := range []struct {
		name              string
		ignoreHUP         bool
		prepare           func(*testing.T, *fakeProcess, *Terminal)
		wantHUP, wantKill int
	}{
		{"hangup ends shell", false, noop, 1, 0},
		{"ignores hangup and is killed after killAfter", true, noop, 1, 1},
		{"already exited sends no signal", false, func(t *testing.T, fp *fakeProcess, term *Terminal) {
			t.Helper()
			fp.exit(0, nil)
			waitDone(t, term.Done())
		}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useFakeTimeouts(t, time.Second, 20*time.Millisecond, 20*time.Millisecond)
			m, term, fp := newFakeTerm(t, 64, func(fp *fakeProcess) { fp.ignoreHUP = tc.ignoreHUP })
			tc.prepare(t, fp, term)
			require.NoError(t, m.Close(term.Info().ID))
			waitDone(t, term.Done())
			h, k, c := fp.counts()
			assert.Equal(t, tc.wantHUP, h)
			assert.Equal(t, tc.wantKill, k)
			assert.GreaterOrEqual(t, c, 1)
		})
	}
}

func TestFakeLoginShell(t *testing.T) {
	for _, tc := range []struct {
		name, goos, shell, want string
	}{
		{"env SHELL wins on linux", "linux", "/usr/bin/fish", "/usr/bin/fish"},
		{"darwin fallback without SHELL", "darwin", "", "/bin/zsh"},
		{"linux fallback without SHELL", "linux", "", "/bin/bash"},
		{"windows delegates to windowsShell", "windows", "/bin/sh", windowsShell()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := currentGOOS
			currentGOOS = tc.goos
			t.Cleanup(func() { currentGOOS = old })
			t.Setenv("SHELL", tc.shell)
			assert.Equal(t, tc.want, LoginShell())
		})
	}
}
