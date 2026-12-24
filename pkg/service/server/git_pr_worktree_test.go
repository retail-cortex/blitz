// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// GetDiff supports session, git, branch (auto-detected and explicit base_ref),
// and commit scopes.
// Implements: DESK-03, DSK-118
func TestGetDiffScopes(t *testing.T) {
	requireGit(t)
	ws, files := newGitClients(t)
	ctx := context.Background()

	dir := t.TempDir()
	runTestGit(t, dir, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\n"), 0o644))
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-qm", "initial")

	runTestGit(t, dir, "checkout", "-qb", "feat/diff-scopes")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v2\n"), 0o644))
	runTestGit(t, dir, "commit", "-qam", "branch change")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("uncommitted\n"), 0o644))

	// Session scope returns empty when no agent edits occurred.
	sess, err := ws.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: dir, Scope: "session"}))
	require.NoError(t, err)
	assert.Empty(t, sess.Msg.Diff)

	// Git scope shows uncommitted changes.
	uncommitted, err := ws.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: dir, Scope: "git"}))
	require.NoError(t, err)
	assert.Contains(t, uncommitted.Msg.Diff, "+uncommitted")

	// Branch scope auto-detects main and shows committed branch changes.
	br, err := ws.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: dir, Scope: "branch"}))
	require.NoError(t, err)
	assert.Equal(t, "main", br.Msg.BaseRef)
	assert.Contains(t, br.Msg.Diff, "+v2")
	assert.NotContains(t, br.Msg.Diff, "+uncommitted")

	// Commit scope returns the specified commit's diff.
	hist, err := files.GetFileHistory(ctx, connect.NewRequest(&pb.GetFileHistoryRequest{Workspace: dir, Path: "", Limit: 10}))
	require.NoError(t, err)
	require.NotEmpty(t, hist.Msg.Revisions)
	cm, err := ws.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: dir, Scope: "commit", Commit: hist.Msg.Revisions[0].Commit}))
	require.NoError(t, err)
	assert.Contains(t, cm.Msg.Diff, "+v2")

	// Validation errors.
	_, err = ws.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: dir, Scope: "commit"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = ws.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: dir, Scope: "bogus"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestWorktreesAndSettleCommand(t *testing.T) {
	requireGit(t)
	storageDir := t.TempDir()
	c, s := serve(t, func(cfg *config.Config) {
		cfg.Session.StorageDir = storageDir
	}, text("hi"))
	ctx := context.Background()

	_, err := c.workspaces.ListWorktrees(ctx, connect.NewRequest(&pb.ListWorktreesRequest{Workspace: t.TempDir()}))
	assert.Error(t, err)

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	runTestGit(t, dir, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644))
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-qm", "initial")

	opened, err := c.sessions.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{
		Workspace:    dir,
		Worktree:     true,
		WorktreeName: "wt-one",
	}))
	require.NoError(t, err)
	wtPath := opened.Msg.Session.WorktreePath
	require.NotEmpty(t, wtPath)

	stream, err := c.sessions.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{
		Workspace: wtPath,
		SessionId: opened.Msg.Session.Id,
		Turn:      &pb.Turn{Text: "hello wt"},
	}))
	require.NoError(t, err)
	for stream.Receive() {
	}
	require.NoError(t, stream.Err())

	w, ok := s.lookupOpenWorkspace(dir)
	require.True(t, ok)
	w.Config().Worktree.SettleCommand = "exit 1"
	_, err = c.workspaces.SettleWorktree(ctx, connect.NewRequest(&pb.SettleWorktreeRequest{Workspace: dir, Name: "wt-one"}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "WORKTREE_HOOK_FAILED", info.Reason)

	w.Config().Worktree.SettleCommand = "echo settled-ok"
	settled, err := c.workspaces.SettleWorktree(ctx, connect.NewRequest(&pb.SettleWorktreeRequest{
		Workspace:    dir,
		Name:         "wt-one",
		DeleteBranch: true,
	}))
	require.NoError(t, err)
	assert.Contains(t, settled.Msg.HookOutput, "settled-ok")

	listed, err := c.sessions.ListSessions(ctx, connect.NewRequest(&pb.ListSessionsRequest{Workspace: dir, All: true}))
	require.NoError(t, err)
	var found *pb.SessionInfo
	for _, item := range listed.Msg.Sessions {
		if item.Id == opened.Msg.Session.Id {
			found = item
			break
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, "settled", found.Lifecycle)
}

func TestPullRequestErrorMappingAndConversion(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		code   connect.Code
		reason string
	}{
		{"not a repo", engine.ErrNotARepository, connect.CodeFailedPrecondition, "NOT_A_REPOSITORY"},
		{"no remote", engine.ErrNoRemote, connect.CodeFailedPrecondition, "NO_REMOTE"},
		{"empty pr title", engine.ErrEmptyPRTitle, connect.CodeInvalidArgument, "EMPTY_PR_TITLE"},
		{"pr unavailable", engine.ErrPRUnavailable, connect.CodeFailedPrecondition, "PR_UNAVAILABLE"},
		{"pr not found", engine.ErrPRNotFound, connect.CodeNotFound, "PR_NOT_FOUND"},
		{"generic git error", errors.New("boom"), connect.CodeFailedPrecondition, "GIT_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapped := prError(fmt.Errorf("wrapped: %w", tc.err))
			code, info := errorReason(t, mapped)
			assert.Equal(t, tc.code, code)
			assert.Equal(t, tc.reason, info.Reason)
		})
	}

	assert.Nil(t, pullRequestInfoMsg(nil))
	now := time.Now().UTC()
	msg := pullRequestInfoMsg(&engine.PullRequestInfo{
		Number:         99,
		Title:          "Fix",
		Body:           "Details",
		URL:            "https://github.com/o/r/pull/99",
		State:          "OPEN",
		Draft:          true,
		HeadBranch:     "feat/x",
		BaseBranch:     "main",
		Author:         "alice",
		ReviewDecision: "APPROVED",
		Mergeable:      "MERGEABLE",
		DiffSummary:    "1 file changed",
		Updated:        now,
		Checks: []engine.PullRequestCheck{
			{Name: "ci", Status: "completed", Conclusion: "success", DetailsURL: "https://ci", Summary: "ok"},
		},
		Comments: []engine.PullRequestComment{
			{ID: "c1", Author: "bob", Body: "lgtm", Path: "a.go", Line: 10, URL: "https://c", Created: now, Resolved: false},
		},
	})
	assert.Equal(t, int32(99), msg.Number)
	require.Len(t, msg.Checks, 1)
	assert.Equal(t, "ci", msg.Checks[0].Name)
	require.Len(t, msg.Comments, 1)
	assert.Equal(t, "c1", msg.Comments[0].Id)
}

func TestPullRequestAndWorktreeValidationAndWatch(t *testing.T) {
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(worktreeError(errors.New("generic"))))
	c, s := serve(t, nil)
	ctx := context.Background()
	for _, call := range []func() error{
		func() error {
			return unary(c.workspaces.ListWorktrees, &pb.ListWorktreesRequest{Workspace: "relative"})
		},
		func() error {
			return unary(c.workspaces.CreateWorktree, &pb.CreateWorktreeRequest{Workspace: "relative", Name: "wt"})
		},
		func() error {
			return unary(c.workspaces.SettleWorktree, &pb.SettleWorktreeRequest{Workspace: "relative", Name: "wt"})
		},
		func() error {
			return unary(c.workspaces.SettleWorktree, &pb.SettleWorktreeRequest{Workspace: t.TempDir(), Name: "wt"})
		},
		func() error {
			return unary(c.workspaces.GetPullRequest, &pb.GetPullRequestRequest{Workspace: "relative"})
		},
		func() error {
			return unary(c.workspaces.CreatePullRequest, &pb.CreatePullRequestRequest{Workspace: "relative"})
		},
		func() error {
			return unary(c.workspaces.ListPullRequests, &pb.ListPullRequestsRequest{Workspace: "relative"})
		},
		func() error {
			return unary(c.workspaces.SetWatchPullRequest, &pb.SetWatchPullRequestRequest{Workspace: "relative"})
		},
	} {
		assert.Error(t, call())
	}

	dir := t.TempDir()
	opened, err := c.sessions.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: dir}))
	require.NoError(t, err)

	_, err = c.workspaces.CreatePullRequest(ctx, connect.NewRequest(&pb.CreatePullRequestRequest{Workspace: dir, Title: "x"}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "NOT_A_REPOSITORY", info.Reason)

	s.prFetch = func(_ context.Context, _ *workspace, _ int) (engine.PullRequestStatus, error) {
		return engine.PullRequestStatus{}, engine.ErrPRUnavailable
	}
	_, err = c.workspaces.SetWatchPullRequest(ctx, connect.NewRequest(&pb.SetWatchPullRequestRequest{
		Workspace: dir,
		SessionId: opened.Msg.Session.Id,
		Watch:     true,
	}))
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "PR_UNAVAILABLE", info.Reason)

	s.prFetch = func(_ context.Context, _ *workspace, _ int) (engine.PullRequestStatus, error) {
		return engine.PullRequestStatus{
			Available:   true,
			PullRequest: &engine.PullRequestInfo{Number: 123, State: "OPEN"},
		}, nil
	}
	watchRes, err := c.workspaces.SetWatchPullRequest(ctx, connect.NewRequest(&pb.SetWatchPullRequestRequest{
		Workspace: dir,
		SessionId: opened.Msg.Session.Id,
		Watch:     true,
	}))
	require.NoError(t, err)
	assert.Equal(t, int32(123), watchRes.Msg.PrNumber)
	assert.True(t, watchRes.Msg.Watch)
}

func TestListPullRequestsSuccess(t *testing.T) {
	binDir := t.TempDir()
	ghScript := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "gh version 2.40.0"
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  echo "Logged in"
  exit 0
fi
if [ "$1" = "pr" ] && [ "$2" = "list" ]; then
  echo '[{"number":42,"title":"Fix bug","state":"OPEN","url":"https://github.com/org/repo/pull/42","author":{"login":"alice"},"body":"details","headRefName":"fix","baseRefName":"main","isDraft":false,"additions":10,"deletions":2}]'
  exit 0
fi
exit 1
`
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "gh"), []byte(ghScript), 0o755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	c, _ := serve(t, nil)
	ctx := context.Background()
	repo := initTestGitRepo(t)
	cmd := exec.Command("git", "remote", "add", "origin", "https://github.com/org/repo.git")
	cmd.Dir = repo
	require.NoError(t, cmd.Run())

	resp, err := c.workspaces.ListPullRequests(ctx, connect.NewRequest(&pb.ListPullRequestsRequest{
		Workspace: repo,
		Limit:     10,
	}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Items, 1)
	assert.Equal(t, int32(42), resp.Msg.Items[0].Number)
	assert.Equal(t, "Fix bug", resp.Msg.Items[0].Title)
	assert.Equal(t, "alice", resp.Msg.Items[0].Author)
}
