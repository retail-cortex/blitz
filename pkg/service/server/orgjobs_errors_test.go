// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/enterprise"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openOrgPlansWorkspace(t *testing.T, s *Server, c pb.ConfigServiceClient, org *enterprisetest.Service) string {
	t.Helper()
	org.AddWorkspace(t, "plans", "Plans", "editor")
	org.Mu.Lock()
	ws := org.Workspaces["plans"]
	ws.Sync = false
	org.Workspaces["plans"] = ws
	org.Mu.Unlock()
	opened, err := c.OpenOrgWorkspace(context.Background(), connect.NewRequest(&pb.OpenOrgWorkspaceRequest{Handle: "plans"}))
	require.NoError(t, err)
	dir := opened.Msg.Dir
	for _, kv := range [][2]string{{"user.name", "Ana"}, {"user.email", "ana@acme.com"}} {
		cmd := exec.Command("git", "-C", dir, "config", kv[0], kv[1])
		require.NoError(t, cmd.Run())
	}
	return dir
}

func TestOrgJobsHelperEdgeCases(t *testing.T) {
	t.Run("ok2 propagates error", func(t *testing.T) {
		res, err := ok2((*pb.GetServiceJobResponse)(nil), errors.New("boom"))
		assert.Nil(t, res)
		assert.EqualError(t, err, "boom")
	})

	t.Run("byModel breaks cost ties alphabetically", func(t *testing.T) {
		got := byModel(map[string]enterprise.Used{
			"z-model": {CostUSD: 1.5},
			"a-model": {CostUSD: 1.5},
		})
		require.Len(t, got, 2)
		assert.Equal(t, "a-model", got[0].Model)
		assert.Equal(t, "z-model", got[1].Model)
	})

	t.Run("syncState ignores relative path", func(t *testing.T) {
		_, s := serve(t, nil)
		st, why := s.syncState("relative")
		assert.Empty(t, st)
		assert.Empty(t, why)
	})

	t.Run("corrupt config fails orgRemote mergeRun and whyNotServiceJob", func(t *testing.T) {
		s, _, _ := connectSignedInOrg(t)
		ctx := context.Background()
		entClient, _, err := s.orgClient()
		require.NoError(t, err)
		cfgPath := filepath.Join(config.ConfigDir(s.configDir), ".env.toml")
		require.NoError(t, os.WriteFile(cfgPath, []byte("[[[ broken"), 0o600))

		_, _, err = s.orgRemote(entClient, "plans")
		assert.Error(t, err)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(s.mergeRun(ctx, entClient, t.TempDir(), "plans", "b")))
		why, _ := s.whyNotServiceJob(ctx, entClient, t.TempDir(), "plans", "digest", "")
		assert.Equal(t, "not_read", why.Reason)
	})
}

func TestGetServiceJobFoundAfterReadNow(t *testing.T) {
	s, c, org := connectSignedInOrg(t)
	dir := openOrgPlansWorkspace(t, s, c, org)
	ctx := context.Background()

	p := filepath.Join(dir, ".agents", "workers", "digest", "WORKER.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("---\nruns_on: service\nschedule: Daily at 6 AM\n---\nRun.\n"), 0o644))
	for _, args := range [][]string{
		{"-C", dir, "add", "-A"},
		{"-C", dir, "commit", "-qm", "add digest"},
		{"-C", dir, "push", "-q", "origin", "HEAD:main"},
	} {
		require.NoError(t, exec.Command("git", args...).Run())
	}

	got, err := c.GetServiceJob(ctx, connect.NewRequest(&pb.GetServiceJobRequest{
		Workspace: dir,
		Name:      "digest",
		Path:      p,
	}))
	require.NoError(t, err)
	assert.True(t, got.Msg.Found)
	require.NotNil(t, got.Msg.Job)
	assert.Equal(t, "job-digest", got.Msg.Job.Id)
}

func TestOrgJobsListUsageNoticesEdgeCases(t *testing.T) {
	t.Run("not connected fails notices", func(t *testing.T) {
		_, s := serve(t, nil)
		srv := httptest.NewServer(s.Handler())
		t.Cleanup(srv.Close)
		c := pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
		ctx := context.Background()

		_, err := c.GetOrgNotices(ctx, connect.NewRequest(&pb.GetOrgNoticesRequest{}))
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		_, err = c.SetOrgNotices(ctx, connect.NewRequest(&pb.SetOrgNoticesRequest{Notices: &pb.OrgNotices{}}))
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	})

	t.Run("filters invalid handles sets NextRun and handles service errors", func(t *testing.T) {
		s, c, org := connectSignedInOrg(t)
		ctx := context.Background()
		next := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
		org.Mu.Lock()
		org.Waiting = []enterprisetest.GoingRun{{Workspace: "../bad", Job: "j1"}}
		org.ServiceJobs = []enterprisetest.ServiceJob{
			{ID: "bad", Workspace: "../bad", Name: "bad"},
			{ID: "good", Workspace: "plans", Name: "good", Enabled: true, NextRun: &next},
		}
		org.Mu.Unlock()

		approvals, err := c.ListServiceApprovals(ctx, connect.NewRequest(&pb.ListServiceApprovalsRequest{}))
		require.NoError(t, err)
		assert.Empty(t, approvals.Msg.Runs)

		jobs, err := c.ListServiceJobs(ctx, connect.NewRequest(&pb.ListServiceJobsRequest{}))
		require.NoError(t, err)
		require.Len(t, jobs.Msg.Jobs, 1)
		assert.NotNil(t, jobs.Msg.Jobs[0].NextRun)

		entClient, _, err := s.orgClient()
		require.NoError(t, err)
		_, err = (configService{s: s}).serviceJob(ctx, entClient, []enterprise.ServiceJob{
			{ID: "missing-job", Workspace: "plans", Name: "ghost"},
		}, "plans", "ghost")
		assert.Error(t, err)

		org.Close()
		_, err = c.GetOrgUsage(ctx, connect.NewRequest(&pb.GetOrgUsageRequest{}))
		assert.Error(t, err)
		_, err = c.GetOrgNotices(ctx, connect.NewRequest(&pb.GetOrgNoticesRequest{}))
		assert.Error(t, err)
	})
}

func TestPushServiceJobErrors(t *testing.T) {
	t.Run("failing pre-commit hook returns PUSH_FAILED", func(t *testing.T) {
		s, c, org := connectSignedInOrg(t)
		dir := openOrgPlansWorkspace(t, s, c, org)
		p := filepath.Join(dir, ".agents", "workers", "digest", "WORKER.md")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("---\nruns_on: service\n---\nGo.\n"), 0o644))
		hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
		require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755))

		_, err := c.PushServiceJob(context.Background(), connect.NewRequest(&pb.PushServiceJobRequest{
			Workspace: dir,
			Name:      "digest",
		}))
		_, info := errorReason(t, err)
		assert.Equal(t, "PUSH_FAILED", info.Reason)
	})

	t.Run("jobs refused after push logs read error and returns GetServiceJob error", func(t *testing.T) {
		s, c, org := connectSignedInOrg(t)
		dir := openOrgPlansWorkspace(t, s, c, org)
		p := filepath.Join(dir, ".agents", "workers", "digest", "WORKER.md")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("---\nruns_on: service\n---\nGo.\n"), 0o644))
		org.Mu.Lock()
		org.JobsRefused = true
		org.Mu.Unlock()

		_, err := c.PushServiceJob(context.Background(), connect.NewRequest(&pb.PushServiceJobRequest{
			Workspace: dir,
			Name:      "digest",
		}))
		assert.Error(t, err)
	})
}

func TestSaveServiceRunFileErrors(t *testing.T) {
	_, c, org := connectSignedInOrg(t)
	ctx := context.Background()
	id := "9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b"
	fileURN := "urn:blitz:artifacts:" + id + ":" + id + ":" + id + "/report.txt"
	org.Mu.Lock()
	org.Contents = map[string]string{fileURN: "hello report"}
	org.Mu.Unlock()

	t.Run("empty HOME fails UserHomeDir", func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
		_, err := c.SaveServiceRunFile(ctx, connect.NewRequest(&pb.SaveServiceRunFileRequest{Urn: fileURN}))
		assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	})

	t.Run("read-only Downloads fails createUnique", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		dl := filepath.Join(home, "Downloads")
		require.NoError(t, os.MkdirAll(dl, 0o700))
		require.NoError(t, os.Chmod(dl, 0o500))
		t.Cleanup(func() { _ = os.Chmod(dl, 0o700) })

		_, err := c.SaveServiceRunFile(ctx, connect.NewRequest(&pb.SaveServiceRunFileRequest{Urn: fileURN}))
		assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	})
}

func TestWatchServiceRunsCancellation(t *testing.T) {
	origRetry := watchRunsRetry
	t.Cleanup(func() { watchRunsRetry = origRetry })

	t.Run("cancels while following stream", func(t *testing.T) {
		_, c, _ := connectSignedInOrg(t)
		ctx, cancel := context.WithCancel(context.Background())
		stream, err := c.WatchServiceRuns(ctx, connect.NewRequest(&pb.WatchServiceRunsRequest{}))
		require.NoError(t, err)
		require.True(t, stream.Receive())
		cancel()
		for stream.Receive() {
		}
		_ = stream.Close()
	})

	t.Run("cancels while waiting to retry", func(t *testing.T) {
		watchRunsRetry = 5 * time.Second
		_, c, org := connectSignedInOrg(t)
		ctx, cancel := context.WithCancel(context.Background())
		stream, err := c.WatchServiceRuns(ctx, connect.NewRequest(&pb.WatchServiceRunsRequest{}))
		require.NoError(t, err)
		require.True(t, stream.Receive())
		org.EndRunStreams <- struct{}{}
		time.Sleep(50 * time.Millisecond)
		cancel()
		for stream.Receive() {
		}
		_ = stream.Close()
	})
}
