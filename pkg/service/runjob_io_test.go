// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/enterprise"
	"github.com/retail-cortex/blitz/pkg/urn"
)

// The run's token goes to git in its environment, after any settings the
// environment has already, never on its command line (which anyone on the
// computer can read).
func TestGitConfigEnv(t *testing.T) {
	cases := []struct {
		name string
		env  []string
		want []string
	}{
		{"none before", []string{"HOME=/h"}, []string{"HOME=/h", "GIT_CONFIG_KEY_0=k", "GIT_CONFIG_VALUE_0=v", "GIT_CONFIG_COUNT=1"}},
		{"one before", []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=a", "GIT_CONFIG_VALUE_0=b"},
			[]string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=a", "GIT_CONFIG_VALUE_0=b", "GIT_CONFIG_KEY_1=k", "GIT_CONFIG_VALUE_1=v", "GIT_CONFIG_COUNT=2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, gitConfigEnv(tc.env, "k", "v"))
		})
	}
}

func TestClassifyRunEnd(t *testing.T) {
	pausedCtx, stopPaused := context.WithCancelCause(context.Background())
	stopPaused(errPaused)
	deadlineCtx, stopDeadline := context.WithCancelCause(context.Background())
	stopDeadline(context.DeadlineExceeded)
	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), enterprise.ServiceRun{}.Created)
	defer cancelExpired()

	pending := &enterprise.Request{Tool: "run_shell_command", Detail: "deploy"}
	cases := []struct {
		name       string
		ctx        context.Context
		runCtx     context.Context
		result     api.Run
		err        error
		wantStatus string
		wantNote   string
		wantDone   bool
	}{
		{"paused", context.Background(), pausedCtx, api.Run{Status: api.RunStopped}, nil, enterprise.RunPaused, errPaused.Error(), false},
		{"error without status", context.Background(), context.Background(), api.Run{}, errors.New("boom"), string(api.RunFailed), "running the job: boom", true},
		{"succeeded", context.Background(), context.Background(), api.Run{Status: api.RunSucceeded}, nil, string(api.RunSucceeded), "", false},
		{"deadline exceeded", expiredCtx, deadlineCtx, api.Run{Status: api.RunFailed, Error: "ctx"}, nil, string(api.RunStopped), "it ran past its time limit", false},
		{"stopped without deadline", context.Background(), context.Background(), api.Run{Status: api.RunStopped, Error: "cancelled"}, nil, string(api.RunStopped), "cancelled", false},
		{"failed with message", context.Background(), context.Background(), api.Run{Status: api.RunFailed, Error: "model error"}, nil, string(api.RunFailed), "model error", false},
		{"failed fallback status", context.Background(), context.Background(), api.Run{Status: api.RunFailed}, nil, string(api.RunFailed), string(api.RunFailed), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			end, done := classifyRunEnd(tc.ctx, tc.runCtx, tc.result, tc.err, "out", pending, "sess-1")
			assert.Equal(t, tc.wantStatus, end.Status)
			assert.Equal(t, tc.wantNote, end.Note)
			assert.Equal(t, tc.wantDone, done)
		})
	}
}

func TestJobRunWorkspaceAndLogErrors(t *testing.T) {
	f := newJobTestFixture(t, standardJobWorkers())
	ctx := context.Background()

	t.Run("bad workspace config fails before opening", func(t *testing.T) {
		cfgDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(cfgDir, ".env.toml"), []byte("[blitz\n"), 0o600))
		err := RunJob(ctx, f.job("r-badcfg", "digest"), JobOptions{Config: cfgDir, Open: f.openMock(false)})
		require.ErrorContains(t, err, "the workspace's settings")
	})

	t.Run("bad workers.json fails openJobWorkspace", func(t *testing.T) {
		root := t.TempDir()
		j := f.job("r-badstore", "digest")
		r := &jobRun{j: j, o: JobOptions{Config: t.TempDir(), Root: root, Open: f.openMock(false)}}
		folder := r.folder(root)
		require.NoError(t, os.MkdirAll(folder, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(folder, "workers.json"), []byte("{"), 0o600))
		err := RunJob(ctx, j, JobOptions{Config: t.TempDir(), Root: root, Open: f.openMock(false)})
		require.ErrorContains(t, err, "the jobs' record")
	})

	t.Run("unwritable events.jsonl fails executeWorker", func(t *testing.T) {
		root := t.TempDir()
		j := f.job("r-badlog", "digest")
		r := &jobRun{j: j, o: JobOptions{Config: t.TempDir(), Root: root, Open: f.openMock(false)}}
		folder := r.folder(root)
		// Create events.jsonl as a directory so OpenFile fails.
		require.NoError(t, os.MkdirAll(filepath.Join(folder, "events.jsonl"), 0o700))
		err := RunJob(ctx, j, JobOptions{Config: t.TempDir(), Root: root, Open: f.openMock(false)})
		require.ErrorContains(t, err, "the run's log")
	})
}

func newFakeRunEnterprise(t *testing.T, handler http.HandlerFunc) *enterprise.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/token") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": 3600})
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return enterprise.NewRun(srv.URL, "run-1", "sec", enterprise.Options{})
}

func TestJobRunPushAndKeepErrors(t *testing.T) {
	c := newFakeRunEnterprise(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	ctx := context.Background()

	t.Run("push fails outside a git repo", func(t *testing.T) {
		r := &jobRun{j: Job{Name: "digest", Run: "r1"}, o: JobOptions{Git: "git"}, c: c, dir: t.TempDir()}
		_, err := r.push(ctx)
		require.ErrorContains(t, err, "git add")
	})

	t.Run("push fails when pre-commit hook rejects commit", func(t *testing.T) {
		dir := t.TempDir()
		runGit := func(args ...string) {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
		}
		runGit("init", "--quiet")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "file.txt"), []byte("hello"), 0o600))
		hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
		require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\necho blocked >&2\nexit 1\n"), 0o755))
		r := &jobRun{j: Job{Name: "digest", Run: "r1"}, o: JobOptions{Git: "git"}, c: c, dir: dir}
		_, err := r.push(ctx)
		require.ErrorContains(t, err, "blocked")
	})

	t.Run("keep reports missing sessions and out directories", func(t *testing.T) {
		logFile := filepath.Join(t.TempDir(), "events.jsonl")
		require.NoError(t, os.WriteFile(logFile, []byte("{}\n"), 0o600))
		r := &jobRun{
			c:        c,
			log:      logFile,
			sessions: filepath.Join(t.TempDir(), "missing-sessions"),
			out:      filepath.Join(t.TempDir(), "missing-out"),
		}
		err := r.keep(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing-sessions")
		assert.Contains(t, err.Error(), "missing-out")
	})
}

func TestJobRunRestoreEdgeCases(t *testing.T) {
	const (
		ws  = "9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b"
		job = "51aa7e10-0b6c-4c2a-8d1e-2f3a4b5c6d7e"
		run = "e8030f9a-7b1c-4d2e-a3f4-5b6c7d8e9f01"
	)
	art, err := urn.New(urn.Artifacts, ws, job, run)
	require.NoError(t, err)
	baseURN := art.String()

	noop := func(*testing.T, string) {}
	cases := []struct {
		name      string
		items     []enterprise.Resource
		contentSt int
		prep      func(t *testing.T, sessions string)
		check     func(t *testing.T, err error)
	}{
		{
			name: "skips invalid URN, non-session path, and path traversal",
			items: []enterprise.Resource{
				{URN: "not-a-urn"},
				{URN: baseURN + "/out/report.txt"},
				{URN: baseURN + "/session/../escape.txt"},
			},
			contentSt: http.StatusOK,
			prep:      noop,
			check:     func(t *testing.T, err error) { require.NoError(t, err) },
		},
		{
			name:      "OpenResource failure returns error",
			items:     []enterprise.Resource{{URN: baseURN + "/session/s1.json"}},
			contentSt: http.StatusInternalServerError,
			prep:      noop,
			check:     func(t *testing.T, err error) { require.ErrorContains(t, err, "server error") },
		},
		{
			name:      "MkdirAll failure returns error",
			items:     []enterprise.Resource{{URN: baseURN + "/session/sub/s1.json"}},
			contentSt: http.StatusOK,
			prep: func(t *testing.T, sessions string) {
				require.NoError(t, os.WriteFile(filepath.Join(sessions, "sub"), []byte("x"), 0o600))
			},
			check: func(t *testing.T, err error) { require.ErrorContains(t, err, "not a directory") },
		},
		{
			name:      "OpenFile failure returns error",
			items:     []enterprise.Resource{{URN: baseURN + "/session/blocked"}},
			contentSt: http.StatusOK,
			prep: func(t *testing.T, sessions string) {
				require.NoError(t, os.MkdirAll(filepath.Join(sessions, "blocked"), 0o700))
			},
			check: func(t *testing.T, err error) { require.ErrorContains(t, err, "is a directory") },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newFakeRunEnterprise(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Has("children") {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"items": tc.items})
					return
				}
				w.WriteHeader(tc.contentSt)
				_, _ = w.Write([]byte(`{"code":"server_error","message":"server error"}`))
			})
			sessions := t.TempDir()
			tc.prep(t, sessions)
			r := &jobRun{j: Job{Artifacts: art}, c: c, sessions: sessions}
			tc.check(t, r.restore(context.Background()))
		})
	}
}
