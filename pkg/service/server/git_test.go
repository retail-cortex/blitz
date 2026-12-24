// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/engine"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
}

func isolateGitConfig(t *testing.T) {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(empty, nil, 0o644))
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func runTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

func newGitClients(t *testing.T) (pb.WorkspaceServiceClient, pb.FileServiceClient) {
	t.Helper()
	_, s := serve(t, nil, text("hi"))
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL), pb.NewFileServiceClient(http.DefaultClient, srv.URL)
}

// A folder that isn't a repository says so, with git installed, and
// InitGitRepo makes it one; without git, NO_GIT.
func TestInitGitRepo(t *testing.T) {
	requireGit(t)
	ws, _ := newGitClients(t)
	ctx := context.Background()

	t.Run("a folder", func(t *testing.T) {
		dir := t.TempDir()
		st, err := ws.GetGitStatus(ctx, connect.NewRequest(&pb.GetGitStatusRequest{Workspace: dir}))
		require.NoError(t, err)
		assert.True(t, st.Msg.Git)
		assert.False(t, st.Msg.Repo)
		res, err := ws.InitGitRepo(ctx, connect.NewRequest(&pb.InitGitRepoRequest{Workspace: dir}))
		require.NoError(t, err)
		assert.True(t, res.Msg.Status.Repo)
		assert.NotEmpty(t, res.Msg.Status.Branch)
		d, err := ws.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: dir, Git: true}))
		require.NoError(t, err, "git diff in the new repository")
		assert.Contains(t, d.Msg.Diff, ".githooks/pre-commit", "only the secrets hook, to commit")
		h, err := ws.InstallSecretHook(ctx, connect.NewRequest(&pb.InstallSecretHookRequest{Workspace: dir}))
		require.NoError(t, err)
		assert.Equal(t, "present", h.Msg.Status)
		assert.FileExists(t, h.Msg.Path)
	})
	t.Run("the secrets hook where it can't go", func(t *testing.T) {
		dir := t.TempDir()
		runTestGit(t, dir, "init", "-q")
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".githooks"), nil, 0o644))
		_, err := ws.InstallSecretHook(ctx, connect.NewRequest(&pb.InstallSecretHookRequest{Workspace: dir}))
		assert.Error(t, err)
		assert.NotEqual(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "a repository, just not writable there")
	})
	t.Run("the secrets hook outside a repository", func(t *testing.T) {
		_, err := ws.InstallSecretHook(ctx, connect.NewRequest(&pb.InstallSecretHookRequest{Workspace: t.TempDir()}))
		code, info := errorReason(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, code)
		assert.Equal(t, "NOT_A_REPOSITORY", info.Reason)
	})
	t.Run("no git", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("PATH", t.TempDir())
		_, err := ws.InitGitRepo(ctx, connect.NewRequest(&pb.InitGitRepoRequest{Workspace: dir}))
		code, info := errorReason(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, code)
		assert.Equal(t, "NO_GIT", info.Reason)
	})
}

// The commit dialog's calls: DraftCommit stages everything when asked and
// returns the files and the model's message; Commit commits them, and
// refuses an empty index.
func TestCommit(t *testing.T) {
	requireGit(t)
	ws, _ := newGitClients(t)
	ctx := context.Background()
	dir := t.TempDir()

	for _, call := range []func() error{
		func() error { return unary(ws.DraftCommit, &pb.DraftCommitRequest{Workspace: "relative/dir"}) },
		func() error { return unary(ws.Commit, &pb.CommitRequest{Workspace: "relative/dir", Message: "x"}) },
	} {
		assert.Error(t, call(), "a workspace must be an absolute folder")
	}

	_, err := ws.DraftCommit(ctx, connect.NewRequest(&pb.DraftCommitRequest{Workspace: dir}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "NOT_A_REPOSITORY", info.Reason)

	runTestGit(t, dir, "init", "-q")
	runTestGit(t, dir, "config", "user.email", "t@t")
	runTestGit(t, dir, "config", "user.name", "t")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cart.go"), []byte("package cart\n"), 0o644))

	d, err := ws.DraftCommit(ctx, connect.NewRequest(&pb.DraftCommitRequest{Workspace: dir, StageAll: true}))
	require.NoError(t, err)
	require.Len(t, d.Msg.Files, 1)
	assert.Equal(t, "cart.go", d.Msg.Files[0].Path)
	assert.Equal(t, "A", d.Msg.Files[0].Status)
	assert.NotEmpty(t, d.Msg.Message, "the test model's draft")

	c, err := ws.Commit(ctx, connect.NewRequest(&pb.CommitRequest{Workspace: dir, Message: "Add the cart"}))
	require.NoError(t, err)
	assert.NotEmpty(t, c.Msg.Hash)
	assert.Equal(t, "Add the cart", c.Msg.Subject)

	_, err = ws.Commit(ctx, connect.NewRequest(&pb.CommitRequest{Workspace: dir, Message: "again"}))
	_, info = errorReason(t, err)
	assert.Equal(t, "NOTHING_STAGED", info.Reason)
}

func assertFileRevisionsAndGitignore(t *testing.T, files pb.FileServiceClient, dir string) {
	t.Helper()
	ctx := context.Background()

	h, err := files.GetFileHistory(ctx, connect.NewRequest(&pb.GetFileHistoryRequest{Workspace: dir, Path: "a.txt"}))
	require.NoError(t, err)
	require.Len(t, h.Msg.Revisions, 1)
	rev := h.Msg.Revisions[0]
	assert.Equal(t, "init", rev.Subject)
	assert.Equal(t, "a.txt", rev.Path)
	assert.NotNil(t, rev.When)
	rd, err := files.GetFileRevisionDiff(ctx, connect.NewRequest(&pb.GetFileRevisionDiffRequest{Workspace: dir, Path: "a.txt", Commit: rev.Commit}))
	require.NoError(t, err)
	assert.Contains(t, rd.Msg.Diff, "-one")
	_, err = files.GetFileRevisionDiff(ctx, connect.NewRequest(&pb.GetFileRevisionDiffRequest{Workspace: dir, Path: "a.txt", Commit: "HEAD"}))
	assert.Equal(t, "BAD_REVISION", reasonOf(err))
	_, err = files.RestoreFileRevision(ctx, connect.NewRequest(&pb.RestoreFileRevisionRequest{Workspace: dir, Path: "a.txt", Commit: rev.Commit, Version: "stale"}))
	assert.Equal(t, "FILE_CHANGED", reasonOf(err))
	rr, err := files.RestoreFileRevision(ctx, connect.NewRequest(&pb.RestoreFileRevisionRequest{Workspace: dir, Path: "a.txt", Commit: rev.Commit, Version: engine.FileVersion([]byte("two\n"))}))
	require.NoError(t, err)
	assert.Equal(t, engine.FileVersion([]byte("one\n")), rr.Msg.Version)

	all, err := files.GetFileHistory(ctx, connect.NewRequest(&pb.GetFileHistoryRequest{Workspace: dir, Path: "", Limit: 1}))
	require.NoError(t, err)
	require.Len(t, all.Msg.Revisions, 1)
	assert.Equal(t, 1, int(all.Msg.Revisions[0].Files))
	changes, err := files.GetFileRevisionDiff(ctx, connect.NewRequest(&pb.GetFileRevisionDiffRequest{Workspace: dir, Path: "", Commit: rev.Commit, Against: pb.RevisionDiff_REVISION_DIFF_PARENT}))
	require.NoError(t, err)
	assert.Contains(t, changes.Msg.Diff, "+one", "what the first commit changed")
	same, err := files.GetFileRevisionDiff(ctx, connect.NewRequest(&pb.GetFileRevisionDiffRequest{Workspace: dir, Path: "", Commit: rev.Commit, Against: pb.RevisionDiff_REVISION_DIFF_OTHER, OtherCommit: rev.Commit}))
	require.NoError(t, err)
	assert.Empty(t, same.Msg.Diff, "a commit against itself")
	preview, err := files.RestoreFileRevision(ctx, connect.NewRequest(&pb.RestoreFileRevisionRequest{Workspace: dir, Path: "", Commit: rev.Commit, Preview: true}))
	require.NoError(t, err)
	assert.Empty(t, preview.Msg.Files, "a.txt is as it was; n.txt, added since, is kept")

	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.log\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "x.log"), []byte("x"), 0o644))
	l, err := files.ListDir(ctx, connect.NewRequest(&pb.ListDirRequest{Workspace: dir, ShowHidden: true}))
	require.NoError(t, err)
	for _, e := range l.Msg.Entries {
		assert.Equal(t, e.Path == "x.log", e.Ignored, e.Path)
	}
	_, err = files.GitFileAction(ctx, connect.NewRequest(&pb.GitFileActionRequest{Workspace: dir, Path: "x.log", Action: pb.GitAction_GIT_ACTION_UNIGNORE}))
	assert.Equal(t, "IGNORED_ELSEWHERE", reasonOf(err))
	_, err = files.GitFileAction(ctx, connect.NewRequest(&pb.GitFileActionRequest{Workspace: dir, Path: "n.txt", Action: pb.GitAction_GIT_ACTION_IGNORE}))
	require.NoError(t, err)
	_, err = files.GitFileAction(ctx, connect.NewRequest(&pb.GitFileActionRequest{Workspace: dir, Path: "n.txt", Action: pb.GitAction_GIT_ACTION_UNIGNORE}))
	require.NoError(t, err)
}

// What the desktop's Files tree and Changes view see as files are staged:
// each file's flag says how much of it is staged, and the git diff holds
// every change since the last commit, new files too.
func TestStagedFlagsAndDiff(t *testing.T) {
	requireGit(t)
	ws, files := newGitClients(t)
	ctx := context.Background()
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644))
	}
	runTestGit(t, dir, "init", "-q")
	write("a.txt", "one\n")
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-qm", "init")
	write("a.txt", "two\n")
	write("n.txt", "new\n")
	flags := func() map[string]string {
		t.Helper()
		l, err := files.ListDir(ctx, connect.NewRequest(&pb.ListDirRequest{Workspace: dir}))
		require.NoError(t, err)
		out := map[string]string{}
		for _, e := range l.Msg.Entries {
			out[e.Path] = e.Git + "/" + e.Staged
		}
		return out
	}
	assert.Equal(t, map[string]string{"a.txt": "modified/", "n.txt": "untracked/"}, flags())

	_, err := files.GitFileAction(ctx, connect.NewRequest(&pb.GitFileActionRequest{Workspace: dir, Path: "a.txt", Action: pb.GitAction_GIT_ACTION_STAGE}))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a.txt": "modified/all", "n.txt": "untracked/"}, flags())

	d, err := ws.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: dir, Git: true}))
	require.NoError(t, err)
	assert.Contains(t, d.Msg.Diff, "+two", "a staged change")
	assert.Contains(t, d.Msg.Diff, "+new", "a new file")

	assertFileRevisionsAndGitignore(t, files, dir)
}

func TestCommitError(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{engine.ErrNotARepository, "NOT_A_REPOSITORY"},
		{engine.ErrNothingStaged, "NOTHING_STAGED"},
		{fmt.Errorf("wrapped: %w", engine.ErrEmptyMessage), "EMPTY_MESSAGE"},
		{errors.New("hook failed"), "GIT_FAILED"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			assert.Equal(t, tt.want, reasonOf(commitError(tt.err)))
		})
	}
}

func commitTextFile(t *testing.T, dir, content string, push bool) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte(content), 0o644))
	runTestGit(t, dir, "commit", "-qam", content)
	if push {
		runTestGit(t, dir, "push", "-q")
	}
}

func setupDivergedGitRepos(t *testing.T) (dir, other string) {
	t.Helper()
	bare, dir, other := t.TempDir(), t.TempDir(), t.TempDir()
	runTestGit(t, bare, "init", "-q", "--bare", "-b", "main")
	runTestGit(t, dir, "init", "-q", "-b", "main")
	runTestGit(t, dir, "config", "user.email", "t@t")
	runTestGit(t, dir, "config", "user.name", "t")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("one\n"), 0o644))
	runTestGit(t, dir, "add", "f.txt")
	runTestGit(t, dir, "commit", "-qm", "init")
	runTestGit(t, dir, "remote", "add", "origin", bare)
	runTestGit(t, dir, "push", "-q", "-u", "origin", "main")
	runTestGit(t, other, "clone", "-q", bare, ".")
	commitTextFile(t, other, "theirs\n", true)
	commitTextFile(t, dir, "mine\n", false)
	return dir, other
}

func assertPullConflictAndPush(t *testing.T, ws pb.WorkspaceServiceClient, dir string) {
	t.Helper()
	ctx := context.Background()

	f, err := ws.FetchRemote(ctx, connect.NewRequest(&pb.FetchRemoteRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.True(t, f.Msg.Status.Remote)
	assert.Equal(t, "origin/main", f.Msg.Status.Upstream)
	assert.Equal(t, int32(1), f.Msg.Status.Ahead)
	assert.Equal(t, int32(1), f.Msg.Status.Behind)

	_, err = ws.Push(ctx, connect.NewRequest(&pb.PushRequest{Workspace: dir}))
	assert.Equal(t, "PUSH_REJECTED", reasonOf(err))
	_, err = ws.ResolveConflict(ctx, connect.NewRequest(&pb.ResolveConflictRequest{Workspace: dir, Path: "f.txt", Choice: pb.ConflictChoice_CONFLICT_CHOICE_MINE}))
	assert.Equal(t, "NO_MERGE", reasonOf(err), "no pull has stopped yet")

	plain := t.TempDir()
	_, err = ws.FetchRemote(ctx, connect.NewRequest(&pb.FetchRemoteRequest{Workspace: plain}))
	assert.Equal(t, "NOT_A_REPOSITORY", reasonOf(err))
	_, err = ws.Pull(ctx, connect.NewRequest(&pb.PullRequest{Workspace: plain}))
	assert.Equal(t, "NOT_A_REPOSITORY", reasonOf(err))

	p, err := ws.Pull(ctx, connect.NewRequest(&pb.PullRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, pb.PullOutcome_PULL_OUTCOME_CONFLICTS, p.Msg.Outcome)
	assert.Equal(t, int32(1), p.Msg.Commits)
	assert.Equal(t, pb.GitOperation_GIT_OPERATION_MERGE, p.Msg.Status.Operation)
	assert.Equal(t, []string{"f.txt"}, p.Msg.Status.Conflicts)

	_, err = ws.ResolveConflict(ctx, connect.NewRequest(&pb.ResolveConflictRequest{Workspace: dir, Path: "f.txt"}))
	assert.Equal(t, "INVALID_CHOICE", reasonOf(err))
	_, err = ws.CompleteMerge(ctx, connect.NewRequest(&pb.CompleteMergeRequest{Workspace: dir}))
	assert.Equal(t, "CONFLICTS_REMAIN", reasonOf(err))

	r, err := ws.ResolveConflict(ctx, connect.NewRequest(&pb.ResolveConflictRequest{Workspace: dir, Path: "f.txt", Choice: pb.ConflictChoice_CONFLICT_CHOICE_THEIRS}))
	require.NoError(t, err)
	assert.Empty(t, r.Msg.Status.Conflicts)
	c, err := ws.CompleteMerge(ctx, connect.NewRequest(&pb.CompleteMergeRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, pb.GitOperation_GIT_OPERATION_UNSPECIFIED, c.Msg.Status.Operation)
	got, err := os.ReadFile(filepath.Join(dir, "f.txt"))
	require.NoError(t, err)
	assert.Equal(t, "theirs\n", string(got))

	pushed, err := ws.Push(ctx, connect.NewRequest(&pb.PushRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, "origin/main", pushed.Msg.Target)
	assert.Zero(t, pushed.Msg.Status.Ahead)

	_, err = ws.AbortMerge(ctx, connect.NewRequest(&pb.AbortMergeRequest{Workspace: dir}))
	assert.Equal(t, "NO_MERGE", reasonOf(err))
}

// The Changes page's remote actions over the API: a pull that stops on a
// conflict, settled and completed, then a push; and errors with codes.
func TestPullResolvePush(t *testing.T) {
	requireGit(t)
	isolateGitConfig(t)
	dir, other := setupDivergedGitRepos(t)
	ws, _ := newGitClients(t)
	ctx := context.Background()

	assertPullConflictAndPush(t, ws, dir)

	// A merge or rebase, as the status reports it.
	runTestGit(t, other, "pull", "-q", "--no-rebase")
	commitTextFile(t, other, "theirs again\n", true)
	commitTextFile(t, dir, "mine again\n", false)
	runTestGit(t, dir, "config", "pull.rebase", "true")
	p, err := ws.Pull(ctx, connect.NewRequest(&pb.PullRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, pb.GitOperation_GIT_OPERATION_REBASE, p.Msg.Status.Operation)
	a, err := ws.AbortMerge(ctx, connect.NewRequest(&pb.AbortMergeRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, pb.GitOperation_GIT_OPERATION_UNSPECIFIED, a.Msg.Status.Operation)

	for _, call := range []func() error{
		func() error { return unary(ws.FetchRemote, &pb.FetchRemoteRequest{Workspace: "relative"}) },
		func() error { return unary(ws.Pull, &pb.PullRequest{Workspace: "relative"}) },
		func() error { return unary(ws.Push, &pb.PushRequest{Workspace: "relative"}) },
		func() error {
			return unary(ws.ResolveConflict, &pb.ResolveConflictRequest{Workspace: "relative", Choice: pb.ConflictChoice_CONFLICT_CHOICE_MINE})
		},
		func() error { return unary(ws.CompleteMerge, &pb.CompleteMergeRequest{Workspace: "relative"}) },
		func() error { return unary(ws.AbortMerge, &pb.AbortMergeRequest{Workspace: "relative"}) },
	} {
		assert.Error(t, call(), "a workspace must be an absolute folder")
	}
}

func TestRemoteError(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{&engine.RepoConfigError{Key: "core.sshcommand"}, "REPO_CONFIG_COMMAND"},
		{engine.ErrNotARepository, "NOT_A_REPOSITORY"},
		{engine.ErrNoRemote, "NO_REMOTE"},
		{engine.ErrNoUpstream, "NO_UPSTREAM"},
		{engine.ErrInProgress, "GIT_BUSY"},
		{engine.ErrPushRejected, "PUSH_REJECTED"},
		{fmt.Errorf("%w (denied)", engine.ErrRemoteAuth), "REMOTE_AUTH"},
		{engine.ErrNoOperation, "NO_MERGE"},
		{engine.ErrConflictsRemain, "CONFLICTS_REMAIN"},
		{engine.ErrMarkersRemain, "MARKERS_REMAIN"},
		{engine.ErrNotConflicted, "NOT_CONFLICTED"},
		{engine.ErrBadPath, "BAD_PATH"},
		{engine.ErrNoBranch, "NO_BRANCH"},
		{engine.ErrBranchExists, "BRANCH_EXISTS"},
		{engine.ErrBadBranchName, "BAD_BRANCH_NAME"},
		{fmt.Errorf("%w (f.txt)", engine.ErrLocalChanges), "LOCAL_CHANGES"},
		{engine.ErrMergeSelf, "MERGE_SELF"},
		{errors.New("network down"), "GIT_FAILED"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			assert.Equal(t, tt.want, reasonOf(remoteError(tt.err)))
		})
	}
}

func TestBranches(t *testing.T) {
	requireGit(t)
	isolateGitConfig(t)
	dir := t.TempDir()
	runTestGit(t, dir, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("one\n"), 0o644))
	runTestGit(t, dir, "add", "f.txt")
	runTestGit(t, dir, "commit", "-qm", "init")

	ws, _ := newGitClients(t)
	ctx := context.Background()

	c, err := ws.CreateBranch(ctx, connect.NewRequest(&pb.CreateBranchRequest{Workspace: dir, Branch: "feature"}))
	require.NoError(t, err)
	assert.Equal(t, "feature", c.Msg.Status.Branch)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("feature\n"), 0o644))
	runTestGit(t, dir, "commit", "-qam", "feature work")

	l, err := ws.ListBranches(ctx, connect.NewRequest(&pb.ListBranchesRequest{Workspace: dir}))
	require.NoError(t, err)
	require.Len(t, l.Msg.Branches, 2)
	assert.Equal(t, "feature", l.Msg.Branches[0].Name, "newest commit first")
	assert.True(t, l.Msg.Branches[0].Current)
	assert.Equal(t, "feature work", l.Msg.Branches[0].Subject)
	assert.NotNil(t, l.Msg.Branches[0].Time)

	sw, err := ws.SwitchBranch(ctx, connect.NewRequest(&pb.SwitchBranchRequest{Workspace: dir, Branch: "main"}))
	require.NoError(t, err)
	assert.Equal(t, "main", sw.Msg.Status.Branch)

	m, err := ws.MergeBranch(ctx, connect.NewRequest(&pb.MergeBranchRequest{Workspace: dir, Branch: "feature"}))
	require.NoError(t, err)
	assert.Equal(t, pb.PullOutcome_PULL_OUTCOME_FAST_FORWARD, m.Msg.Outcome)
	assert.Equal(t, int32(1), m.Msg.Commits)

	tests := []struct {
		name string
		call func() error
		want string
	}{
		{"switch to a missing branch", func() error {
			return unary(ws.SwitchBranch, &pb.SwitchBranchRequest{Workspace: dir, Branch: "nope"})
		}, "NO_BRANCH"},
		{"create a taken name", func() error {
			return unary(ws.CreateBranch, &pb.CreateBranchRequest{Workspace: dir, Branch: "feature"})
		}, "BRANCH_EXISTS"},
		{"create a bad name", func() error {
			return unary(ws.CreateBranch, &pb.CreateBranchRequest{Workspace: dir, Branch: "a..b"})
		}, "BAD_BRANCH_NAME"},
		{"merge the current branch", func() error {
			return unary(ws.MergeBranch, &pb.MergeBranchRequest{Workspace: dir, Branch: "main"})
		}, "MERGE_SELF"},
		{"list outside a repository", func() error {
			return unary(ws.ListBranches, &pb.ListBranchesRequest{Workspace: t.TempDir()})
		}, "NOT_A_REPOSITORY"},
		{"a relative workspace", func() error {
			return unary(ws.ListBranches, &pb.ListBranchesRequest{Workspace: "relative"})
		}, "INVALID_WORKSPACE"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, info := errorReason(t, tt.call())
			assert.Equal(t, tt.want, info.Reason)
		})
	}
}
