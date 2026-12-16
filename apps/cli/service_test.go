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

package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/loginitem"
	"github.com/retail-cortex/blitz/pkg/socket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"net/http"
)

func TestServiceInstallAndUninstall(t *testing.T) {
	if goruntime.GOOS != "darwin" && goruntime.GOOS != "linux" {
		t.Skip("login items are only supported on macOS and Linux")
	}
	isolate(t)
	// The login item runs blitzd, found on PATH here.
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "blitzd"), []byte("#!/bin/sh\n"), 0o755))
	t.Setenv("PATH", bin)
	var ran []string
	old := loginitem.RunSystem
	loginitem.RunSystem = func(name string, args ...string) error {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil
	}
	t.Cleanup(func() { loginitem.RunSystem = old })

	var out bytes.Buffer
	require.NoError(t, serviceInstall(&out))
	path, _ := loginitem.Path()
	data, err := os.ReadFile(path)
	require.NoError(t, err, "login item not written")
	unit := string(data)
	assert.Contains(t, unit, filepath.Join(bin, "blitzd"), "unit doesn't run blitzd:\n%s", unit)
	switch goruntime.GOOS {
	case "darwin":
		dec := xml.NewDecoder(strings.NewReader(unit))
		for {
			if _, err := dec.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("plist isn't well-formed: %v", err)
			}
		}
		assert.Len(t, ran, 2, "ran %q", ran)
		assert.True(t, strings.HasPrefix(ran[1], "launchctl bootstrap gui/"), "ran %q", ran)
	case "linux":
		assert.Len(t, ran, 3, "ran %q", ran)
		assert.Equal(t, "systemctl --user enable blitz.service", ran[1], "ran %q", ran)
		assert.Equal(t, "systemctl --user restart blitz.service", ran[2], "ran %q", ran)
	}
	out.Reset()
	serviceStatus(&out)
	assert.Contains(t, out.String(), "login item: installed", "status:\n%s", out.String())

	ran = nil
	require.NoError(t, serviceUninstall(&out))
	_, err = os.Stat(path)
	assert.ErrorIs(t, err, fs.ErrNotExist, "login item left behind")
	assert.NotEqual(t, 0, len(ran), "the service wasn't stopped")
}

// A key only exported in the shell won't reach a login item.
func TestKeysOnlyInEnvironment(t *testing.T) {
	isolate(t)
	got := keysOnlyInEnvironment()
	assert.Len(t, got, 0, "no keys: %v", got)
	t.Setenv("OPENAI_API_KEY", "sk-test-only-in-shell")
	got = keysOnlyInEnvironment()
	assert.Len(t, got, 1, "shell-only key: %v", got)
	assert.Equal(t, "OPENAI_API_KEY", got[0], "shell-only key: %v", got)
	assert.Equal(t, "sk-test-only-in-shell", os.Getenv("OPENAI_API_KEY"), "the environment wasn't restored")
}

// fakeSystem records the system commands the login item runs, failing
// with err.
func fakeSystem(t *testing.T, err error) *[]string {
	t.Helper()
	var ran []string
	old := loginitem.RunSystem
	loginitem.RunSystem = func(name string, args ...string) error {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return err
	}
	t.Cleanup(func() { loginitem.RunSystem = old })
	return &ran
}

// blitzdOnPath puts a blitzd script running body on PATH (alone).
func blitzdOnPath(t *testing.T, body string) {
	t.Helper()
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "blitzd"), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	t.Setenv("PATH", bin)
}

// blitz service install, status and uninstall, as commands: keys only in
// the shell are named, and a failure to start it is an error.
func TestServiceCommands(t *testing.T) {
	if goruntime.GOOS != "darwin" && goruntime.GOOS != "linux" {
		t.Skip("login items are only supported on macOS and Linux")
	}
	isolate(t)
	t.Setenv("BLITZ_SOCKET", filepath.Join(t.TempDir(), "none.sock"))
	t.Setenv("GEMINI_API_KEY", "AIza-shell-only")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-shell-only")

	t.Setenv("PATH", t.TempDir())
	_, err := runCLI(t, "service", "install")
	assert.Equal(t, exitUsage, exitCodeFor(err), "no blitzd: %v", err)

	blitzdOnPath(t, "exit 0")
	fakeSystem(t, nil)
	out, err := runCLI(t, "service", "install")
	require.NoError(t, err, out)
	assert.Contains(t, out, "GEMINI_API_KEY, ANTHROPIC_API_KEY are only in your shell's environment")
	assert.Contains(t, out, "put them in")
	out, err = runCLI(t, "service", "status")
	require.NoError(t, err)
	assert.Contains(t, out, "service:    not running")
	out, err = runCLI(t, "service", "uninstall")
	require.NoError(t, err)
	assert.Contains(t, out, "no longer starts at login")

	fakeSystem(t, errors.New("systemctl failed"))
	_, err = runCLI(t, "service", "install")
	assert.ErrorContains(t, err, "systemctl failed")
}

// The commands the CLI's hints name exist (N26 cli-2#2): blitz service
// restart after an MCP server or plugin changes, or an update, and the
// commands that set up a provider.
func TestHintsNameRealCommands(t *testing.T) {
	root := newRootCommand()
	for _, path := range [][]string{{"service", "restart"}, {"config", "set-key"}, {"auth", "login"}} {
		t.Run(strings.Join(path, " "), func(t *testing.T) {
			cmd, rest, err := root.Find(path)
			require.NoError(t, err)
			assert.Empty(t, rest)
			assert.Equal(t, path[len(path)-1], cmd.Name())
		})
	}
}

// blitz service restart restarts the login item's service, or, without
// one, stops the running service and starts it again on demand; with none
// running it says so (N26 cli-2#2).
func TestServiceRestart(t *testing.T) {
	t.Run("none running", func(t *testing.T) {
		isolate(t)
		out, err := runCLI(t, "service", "restart")
		require.NoError(t, err)
		assert.Contains(t, out, "isn't running")
	})
	t.Run("started on demand", func(t *testing.T) {
		isolate(t)
		sock, err := ensureService(context.Background())
		require.NoError(t, err)
		started := 0
		inner := startShared
		startShared = func(ctx context.Context, s string) error { started++; return inner(ctx, s) }
		t.Cleanup(func() { startShared = inner })
		out, err := runCLI(t, "service", "restart")
		require.NoError(t, err, out)
		assert.Contains(t, out, "restarted")
		assert.Equal(t, 1, started, "started again once")
		assert.True(t, socket.Running(sock))
	})
	t.Run("login item", func(t *testing.T) {
		if goruntime.GOOS != "darwin" && goruntime.GOOS != "linux" {
			t.Skip("login items are only supported on macOS and Linux")
		}
		isolate(t)
		startService(t) // the login item's, answering again at once
		blitzdOnPath(t, "exit 0")
		fakeSystem(t, nil)
		_, err := runCLI(t, "service", "install")
		require.NoError(t, err)
		ran := fakeSystem(t, nil)
		out, err := runCLI(t, "service", "restart")
		require.NoError(t, err, out)
		assert.Contains(t, out, "restarted")
		want := "systemctl --user restart blitz.service"
		if goruntime.GOOS == "darwin" {
			want = "launchctl kickstart -k gui/"
		}
		require.NotEmpty(t, *ran)
		assert.True(t, strings.HasPrefix((*ran)[len(*ran)-1], want), "ran %q", *ran)
	})
}

// A settings file that doesn't load names no keys.
func TestKeysOnlyInEnvironmentBrokenSettings(t *testing.T) {
	home := isolate(t)
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".blitz"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte("[llm\n"), 0o600))
	t.Setenv("OPENAI_API_KEY", "sk-x")
	assert.Empty(t, keysOnlyInEnvironment())
	assert.Equal(t, "sk-x", os.Getenv("OPENAI_API_KEY"), "the environment wasn't restored")
}

// blitz serve runs blitzd with its arguments and exits as it does.
func TestServeRunsBlitzd(t *testing.T) {
	isolate(t)
	blitzdOnPath(t, `[ "$1" = "--ok" ] && exit 0; exit 3`)
	_, err := runCLI(t, "serve", "--ok")
	assert.NoError(t, err)
	_, err = runCLI(t, "serve")
	assert.Equal(t, 3, exitCodeFor(err), "%v", err)
	assert.ErrorContains(t, err, "blitzd")

	t.Setenv("PATH", t.TempDir())
	_, err = runCLI(t, "serve")
	assert.Equal(t, exitUsage, exitCodeFor(err), "%v", err)
}

func TestServiceErrorPaths(t *testing.T) {
	if goruntime.GOOS != "darwin" && goruntime.GOOS != "linux" {
		t.Skip("login items are only supported on macOS and Linux")
	}

	t.Run("uninstall failure", func(t *testing.T) {
		isolate(t)
		blitzdOnPath(t, "exit 0")
		fakeSystem(t, nil)
		_, err := runCLI(t, "service", "install")
		require.NoError(t, err)
		unitPath, err := loginitem.Path()
		require.NoError(t, err)
		unitDir := filepath.Dir(unitPath)
		require.NoError(t, os.Chmod(unitDir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(unitDir, 0o700) })
		_, err = runCLI(t, "service", "uninstall")
		assert.Error(t, err)
	})

	t.Run("restart via login item fails on restart command", func(t *testing.T) {
		isolate(t)
		blitzdOnPath(t, "exit 0")
		fakeSystem(t, nil)
		_, err := runCLI(t, "service", "install")
		require.NoError(t, err)
		fakeSystem(t, errors.New("kickstart failed"))
		_, err = runCLI(t, "service", "restart")
		assert.ErrorContains(t, err, "kickstart failed")
	})

	t.Run("restart via login item times out waiting for service", func(t *testing.T) {
		isolate(t)
		blitzdOnPath(t, "exit 0")
		fakeSystem(t, nil)
		_, err := runCLI(t, "service", "install")
		require.NoError(t, err)
		oldWait := startWait
		startWait = 80 * time.Millisecond
		t.Cleanup(func() { startWait = oldWait })
		_, err = runCLI(t, "service", "restart")
		assert.Error(t, err)
	})

	t.Run("restart on demand fails when ensureService fails", func(t *testing.T) {
		isolate(t)
		_, err := ensureService(context.Background())
		require.NoError(t, err)
		inner := startShared
		startShared = func(context.Context, string) error { return errors.New("start failed") }
		t.Cleanup(func() { startShared = inner })
		_, err = runCLI(t, "service", "restart")
		assert.ErrorContains(t, err, "start failed")
	})

	t.Run("waitStopped timeout and cancellation", func(t *testing.T) {
		isolate(t)
		sock := startService(t)
		oldWait := startWait
		startWait = 30 * time.Millisecond
		t.Cleanup(func() { startWait = oldWait })
		assert.ErrorContains(t, waitStopped(context.Background(), sock), "didn't stop within")

		startWait = 5 * time.Second
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		assert.ErrorIs(t, waitStopped(ctx, sock), context.Canceled)
	})
}

type fakeRemoteStatusService struct {
	pb.UnimplementedWorkspaceServiceHandler
}

func (fakeRemoteStatusService) GetServiceInfo(context.Context, *connect.Request[pb.GetServiceInfoRequest]) (*connect.Response[pb.GetServiceInfoResponse], error) {
	return connect.NewResponse(&pb.GetServiceInfoResponse{
		Version:      "1.6.0",
		RemoteStatus: &pb.RemoteBridgeStatus{State: "offline", Detail: "network offline"},
	}), nil
}

// TestServiceStatusShowsRemoteBridgeState verifies REM-03 in blitz service status.
func TestServiceStatusShowsRemoteBridgeState(t *testing.T) {
	isolate(t)
	dir, err := os.MkdirTemp("/tmp", "clirem")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	t.Setenv("BLITZ_SOCKET", sock)

	ln, err := socket.Listen(sock)
	require.NoError(t, err)
	mux := http.NewServeMux()
	mux.Handle(pb.NewWorkspaceServiceHandler(fakeRemoteStatusService{}))
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	var out bytes.Buffer
	require.NoError(t, serviceStatus(&out))
	assert.Contains(t, out.String(), "remote:     offline (network offline)")
}
