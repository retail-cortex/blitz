// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package servicetest

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type spyT struct {
	helpers int
	fatal   string
}

func (s *spyT) Helper() { s.helpers++ }

func (s *spyT) Fatalf(format string, args ...any) {
	s.fatal = fmt.Sprintf(format, args...)
}

func TestNewAndServe(t *testing.T) {
	s := New(func(context.Context, string) (*engine.Workspace, error) { return nil, nil })
	require.NotNil(t, s)
	t.Cleanup(func() { _ = s.Close() })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ln, http.NewServeMux(), time.Second)
	}()
	cancel()
	require.NoError(t, <-done)

	mgr := oauth.NewManager()
	brk := oauth.NewTokenBroker(mgr)
	so := NewWithOAuth(func(context.Context, string) (*engine.Workspace, error) { return nil, nil }, t.TempDir(), mgr, brk)
	require.NotNil(t, so)
	require.NoError(t, so.Close())
}

func TestRunAndRunWith(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "cfg"))
	for _, tc := range []struct {
		name string
		call func(context.Context, string) error
	}{
		{
			name: "Run",
			call: Run,
		},
		{
			name: "RunWith",
			call: func(ctx context.Context, sock string) error {
				return RunWith(ctx, sock, "", RunOverrides{})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			var runErr error
			sock := filepath.Join(t.TempDir(), "blitz.sock")
			go func() {
				defer close(done)
				runErr = tc.call(ctx, sock)
			}()
			cancel()
			Stopped(t, done, 5*time.Second)
			require.NoError(t, runErr)
		})
	}
}

func TestStoppedTimeout(t *testing.T) {
	spy := &spyT{}
	never := make(chan struct{})
	Stopped(spy, never, 10*time.Millisecond)
	assert.Equal(t, 1, spy.helpers)
	assert.Contains(t, spy.fatal, "the service didn't stop within 10ms; goroutines:")
}
