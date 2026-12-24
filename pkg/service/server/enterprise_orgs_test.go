// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testAWSSecretKey = "AKIAIOSFODNN7EXAMPLE" // blitz:allow-secret

func runEnterpriseGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{
		"-C", dir, "-c", "user.name=Ana", "-c", "user.email=ana@acme.com",
		"-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false",
	}, args...)...).CombinedOutput()
	require.NoError(t, err, "%s", out)
	return strings.TrimSpace(string(out))
}

func assertOrgWorkspaceCloneAndCredentials(t *testing.T, fx enterpriseFixture, home, token string, ws *pb.OrgWorkspace) {
	t.Helper()
	ctx := context.Background()

	opened, err := fx.c.OpenOrgWorkspace(ctx, connect.NewRequest(&pb.OpenOrgWorkspaceRequest{Handle: "plans"}))
	require.NoError(t, err)
	assert.True(t, opened.Msg.Cloned)
	assert.FileExists(t, filepath.Join(ws.Dir, "README.md"))
	helper, err := exec.Command("git", "-C", ws.Dir, "config", "credential."+fx.org.URL+".helper").Output()
	require.NoError(t, err)
	assert.Contains(t, string(helper), "BLITZ_TEST_TOKEN", "the clone's own settings name the helper")
	again, err := fx.c.OpenOrgWorkspace(ctx, connect.NewRequest(&pb.OpenOrgWorkspaceRequest{Handle: "plans"}))
	require.NoError(t, err)
	assert.False(t, again.Msg.Cloned, "opened from the clone")

	assert.Equal(t, "NOT_FOUND", reason(t, unary(fx.c.OpenOrgWorkspace, &pb.OpenOrgWorkspaceRequest{Handle: "nope"})))

	made, err := fx.c.CreateOrgWorkspace(ctx, connect.NewRequest(&pb.CreateOrgWorkspaceRequest{Name: "Q4 Launch"}))
	require.NoError(t, err)
	assert.Equal(t, "q4-launch", made.Msg.Workspace.Handle)
	assert.Equal(t, "owner", made.Msg.Workspace.Role)

	t.Setenv("BLITZ_TEST_TOKEN", "not-a-token")
	assert.Equal(t, "CLONE_FAILED", reason(t, unary(fx.c.OpenOrgWorkspace, &pb.OpenOrgWorkspaceRequest{Handle: "q4-launch"})))
	assert.NoDirExists(t, filepath.Join(home, "Blitz", "Acme Assist", "q4-launch"), "nothing half-cloned left")

	host := strings.TrimPrefix(fx.org.URL, "http://")
	cred, err := fx.c.GitCredential(ctx, connect.NewRequest(&pb.GitCredentialRequest{Host: host}))
	require.NoError(t, err)
	assert.True(t, cred.Msg.Ok)
	assert.Equal(t, token, cred.Msg.Password)
	other, err := fx.c.GitCredential(ctx, connect.NewRequest(&pb.GitCredentialRequest{Host: "github.com"}))
	require.NoError(t, err)
	assert.False(t, other.Msg.Ok)
	for _, tc := range []struct {
		protocol string
		ok       bool
	}{{"http", true}, {"https", false}, {"", true}} {
		got, err := fx.c.GitCredential(ctx, connect.NewRequest(&pb.GitCredentialRequest{Host: host, Protocol: tc.protocol}))
		require.NoError(t, err)
		assert.Equal(t, tc.ok, got.Msg.Ok, "asked over %q", tc.protocol)
	}
	_, err = fx.c.EnterpriseSignOut(ctx, connect.NewRequest(&pb.EnterpriseSignOutRequest{}))
	require.NoError(t, err)
	out, err := fx.c.GitCredential(ctx, connect.NewRequest(&pb.GitCredentialRequest{Host: host}))
	require.NoError(t, err)
	assert.False(t, out.Msg.Ok, "signed out: nothing, so Git says to sign in")
}

// The organization's workspaces: listed with where each would be cloned,
// cloned through the service with Blitz's credential helper set in the
// clone, opened from the clone after, made anew, and Git's credential
// answered for the service's host only (EN-60, EN-61, EN-65).
func TestOrgWorkspaces(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	fx.org.AddWorkspace(t, "plans", "Plans", "editor")
	ctx := context.Background()

	assert.Equal(t, "NOT_CONNECTED", reason(t, unary(fx.c.ListOrgWorkspaces, &pb.ListOrgWorkspacesRequest{})))
	_, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL}))
	require.NoError(t, err)
	assert.Equal(t, "NOT_SIGNED_IN", reason(t, unary(fx.c.ListOrgWorkspaces, &pb.ListOrgWorkspacesRequest{})))
	enterpriseDeviceSignIn(t, fx.c)

	list, err := fx.c.ListOrgWorkspaces(ctx, connect.NewRequest(&pb.ListOrgWorkspacesRequest{}))
	require.NoError(t, err)
	home, _ := os.UserHomeDir()
	assert.Equal(t, "Acme Assist", list.Msg.Organization)
	require.Len(t, list.Msg.Workspaces, 1)
	ws := list.Msg.Workspaces[0]
	assert.Equal(t, "editor", ws.Role)
	assert.Equal(t, filepath.Join(home, "Blitz", "Acme Assist", "plans"), ws.Dir)
	assert.False(t, ws.Cloned)

	token := setEnterpriseTestGitHelper(t, fx.s)

	// Someone's own files where the clone would go are left as they are.
	require.NoError(t, os.MkdirAll(ws.Dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws.Dir, "mine.md"), []byte("Mine."), 0o644))
	assert.Equal(t, "FOLDER_IN_THE_WAY", reason(t, unary(fx.c.OpenOrgWorkspace, &pb.OpenOrgWorkspaceRequest{Handle: "plans"})))
	mine, err := os.ReadFile(filepath.Join(ws.Dir, "mine.md"))
	require.NoError(t, err)
	assert.Equal(t, "Mine.", string(mine))
	assert.NoDirExists(t, filepath.Join(ws.Dir, ".git"))
	beside, err := filepath.Glob(filepath.Join(filepath.Dir(ws.Dir), ".plans-*"))
	require.NoError(t, err)
	assert.Empty(t, beside, "the clone beside it is gone")
	require.NoError(t, os.RemoveAll(ws.Dir))

	assertOrgWorkspaceCloneAndCredentials(t, fx, home, token, ws)
}

func assertOrgSyncPushAndConflict(t *testing.T, fx enterpriseFixture, dir, bare string, state func() string) {
	t.Helper()
	ctx := context.Background()
	other := t.TempDir()
	runBo := func(d string, args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", d, "-c", "user.name=Bo", "-c", "user.email=bo@acme.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	boDir := filepath.Join(other, "bo")
	runBo(other, "clone", "-q", bare, "bo")
	require.NoError(t, os.WriteFile(filepath.Join(boDir, "bo.md"), []byte("Bo's"), 0o644))
	runBo(boDir, "add", "-A")
	runBo(boDir, "commit", "-q", "-m", "Bo: edited bo.md")
	runBo(boDir, "push", "-q", "origin", "main")
	fx.org.Pushes <- "plans"
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "bo.md")); return err == nil }, 10*time.Second, 20*time.Millisecond, "Bo's change came in")

	none, err := fx.c.GetOrgSync(ctx, connect.NewRequest(&pb.GetOrgSyncRequest{Workspace: t.TempDir()}))
	require.NoError(t, err)
	assert.Empty(t, none.Msg.State, "not one kept in step")

	// Bo and Ana change the same lines at once: both versions are kept, and
	// the agent's next turn is told so, once (EN-63).
	runBo(boDir, "pull", "-q", "origin", "main")
	require.NoError(t, os.WriteFile(filepath.Join(boDir, "plan.md"), []byte("Bo's plan."), 0o644))
	runBo(boDir, "commit", "-q", "-am", "Bo: edited plan.md")
	runBo(boDir, "push", "-q", "origin", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plan.md"), []byte("Ana's plan."), 0o644))
	require.Eventually(t, func() bool { return state() == "conflicts" }, 10*time.Second, 20*time.Millisecond, "both versions kept")
	note := fx.s.conflictNote(dir)
	assert.Contains(t, note, "- plan.md (the shared version) and plan (conflict, Ana).md (this person's)")
	assert.Empty(t, fx.s.conflictNote(dir), "told once")
	assert.Empty(t, fx.s.conflictNote(t.TempDir()), "not one kept in step")
}

// A cloned workspace with sync on is kept in step by the service: an edit
// is saved and shared, and a push announced on its stream comes in
// (EN-62, EN-64).
func TestOrgSync(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	fx.s.ent.syncEvery, fx.s.ent.syncQuiet, fx.s.ent.syncPoll = 50*time.Millisecond, 50*time.Millisecond, 20*time.Millisecond
	fx.org.AddWorkspace(t, "plans", "Plans", "editor")
	ctx := context.Background()

	connectAndSignInEnterprise(t, fx)
	setEnterpriseTestGitHelper(t, fx.s)

	opened, err := fx.c.OpenOrgWorkspace(ctx, connect.NewRequest(&pb.OpenOrgWorkspaceRequest{Handle: "plans"}))
	require.NoError(t, err)
	dir := opened.Msg.Dir
	state := func() string {
		st, err := fx.c.GetOrgSync(ctx, connect.NewRequest(&pb.GetOrgSyncRequest{Workspace: dir}))
		require.NoError(t, err)
		return st.Msg.State
	}
	require.Eventually(t, func() bool { return state() == "saved" }, 10*time.Second, 20*time.Millisecond, "kept in step once cloned")

	fx.org.Mu.Lock()
	fx.org.ListDown = true
	fx.org.Mu.Unlock()
	time.Sleep(10 * fx.s.ent.syncEvery)
	assert.NotEmpty(t, state(), "still syncing while the list can't be read")
	fx.org.Mu.Lock()
	fx.org.ListDown = false
	fx.org.Mu.Unlock()
	require.Eventually(t, func() bool { return state() == "saved" }, 10*time.Second, 20*time.Millisecond, "saved again once it answers")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "plan.md"), []byte("Ship it."), 0o644))
	bare := fx.org.Repo("plans")
	lastSave := func() string {
		out, _ := exec.Command("git", "-C", bare, "log", "-1", "--format=%s", "main").Output()
		return strings.TrimSpace(string(out))
	}
	require.Eventually(t, func() bool { return lastSave() == "Ana: edited plan.md" }, 10*time.Second, 20*time.Millisecond, "saved and shared")

	assertOrgSyncPushAndConflict(t, fx, dir, bare, state)
}

// The organization workspaces' calls when it can't work: not connected,
// settings the service can't use, the organization's service down.
func TestOrgWorkspacesFailures(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	ctx := context.Background()

	for name, call := range map[string]func() error{
		"create": func() error { return unary(fx.c.CreateOrgWorkspace, &pb.CreateOrgWorkspaceRequest{Name: "x"}) },
		"open":   func() error { return unary(fx.c.OpenOrgWorkspace, &pb.OpenOrgWorkspaceRequest{Handle: "x"}) },
	} {
		assert.Equal(t, "NOT_CONNECTED", reason(t, call()), name)
	}
	cred, err := fx.c.GitCredential(ctx, connect.NewRequest(&pb.GitCredentialRequest{Host: "blitz.acme.com"}))
	require.NoError(t, err)
	assert.False(t, cred.Msg.Ok, "not connected: nothing")
	st, err := fx.c.GetOrgSync(ctx, connect.NewRequest(&pb.GetOrgSyncRequest{Workspace: "/no/such/folder"}))
	require.NoError(t, err)
	assert.Empty(t, st.Msg.State)

	home, _ := os.UserHomeDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".blitz"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte("[enterprise\n"), 0o600))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(unary(fx.c.ListOrgWorkspaces, &pb.ListOrgWorkspacesRequest{})))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte("[enterprise]\nurl = \"http://evil.example\"\n"), 0o600))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(unary(fx.c.ListOrgWorkspaces, &pb.ListOrgWorkspacesRequest{})))
	require.NoError(t, os.Remove(filepath.Join(home, ".blitz", ".env.toml")))

	connectAndSignInEnterprise(t, fx)
	fx.org.Close()
	for name, call := range map[string]func() error{
		"list":   func() error { return unary(fx.c.ListOrgWorkspaces, &pb.ListOrgWorkspacesRequest{}) },
		"create": func() error { return unary(fx.c.CreateOrgWorkspace, &pb.CreateOrgWorkspaceRequest{Name: "x"}) },
		"open":   func() error { return unary(fx.c.OpenOrgWorkspace, &pb.OpenOrgWorkspaceRequest{Handle: "x"}) },
	} {
		assert.Error(t, call(), name)
	}
	assert.Equal(t, "!\"x\" git-credential", fmt.Sprintf("!%q git-credential", "x"))
	fx.s.ent.gitHelper = ""
	assert.Contains(t, fx.s.gitHelper(), "git-credential", "this program's, by default")
}

type shareFunc func(dir, name string, personal bool) (*connect.Response[pb.ShareWithOrganizationResponse], error)

func assertShareSecretAndSubdirRefusals(t *testing.T, org *enterprisetest.Service, share shareFunc) {
	t.Helper()
	t.Run("a key in its history", func(t *testing.T) {
		leaky := t.TempDir()
		runEnterpriseGit(t, leaky, "init", "-q")
		require.NoError(t, os.WriteFile(filepath.Join(leaky, "config.py"), []byte("KEY = '"+testAWSSecretKey+"'\n"), 0o644))
		runEnterpriseGit(t, leaky, "add", "-A")
		runEnterpriseGit(t, leaky, "commit", "-q", "-m", "first")
		runEnterpriseGit(t, leaky, "rm", "-q", "config.py")
		runEnterpriseGit(t, leaky, "commit", "-q", "-m", "gone")
		_, err := share(leaky, "Leaky", false)
		code, info := errorReason(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, code)
		assert.Equal(t, "SECRETS_FOUND", info.Reason)
		assert.Contains(t, err.Error(), "config.py:1")
		org.Mu.Lock()
		_, made := org.Workspaces["leaky"]
		org.Mu.Unlock()
		assert.False(t, made, "nothing made")
	})

	t.Run("a key not yet committed", func(t *testing.T) {
		repo := t.TempDir()
		runEnterpriseGit(t, repo, "init", "-q")
		require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("Hello.\n"), 0o644))
		runEnterpriseGit(t, repo, "add", "-A")
		runEnterpriseGit(t, repo, "commit", "-q", "-m", "first")
		head := runEnterpriseGit(t, repo, "rev-parse", "HEAD")
		plain := t.TempDir()
		for _, tc := range []struct {
			name, dir, file string
			check           func(t *testing.T)
		}{
			{"an untracked file", repo, ".env", func(t *testing.T) {
				assert.Equal(t, head, runEnterpriseGit(t, repo, "rev-parse", "HEAD"), "no commit made")
				assert.Equal(t, "?? .env", runEnterpriseGit(t, repo, "status", "--porcelain"))
			}},
			{"a changed file", repo, "README.md", func(t *testing.T) {
				assert.Equal(t, head, runEnterpriseGit(t, repo, "rev-parse", "HEAD"), "no commit made")
			}},
			{"a folder that isn't a repository", plain, "config.py", func(t *testing.T) {
				assert.NoDirExists(t, filepath.Join(plain, ".git"), "left as it was")
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				require.NoError(t, os.WriteFile(filepath.Join(tc.dir, tc.file), []byte("KEY = '"+testAWSSecretKey+"'\n"), 0o644))
				defer runEnterpriseGit(t, repo, "checkout", "-q", "--", "README.md")
				_, err := share(tc.dir, "Unsaved", false)
				assert.Equal(t, "SECRETS_FOUND", reason(t, err))
				assert.Contains(t, err.Error(), tc.file+":1")
				tc.check(t)
				require.NoError(t, os.Remove(filepath.Join(tc.dir, tc.file)))
			})
		}
		org.Mu.Lock()
		_, made := org.Workspaces["unsaved"]
		org.Mu.Unlock()
		assert.False(t, made, "nothing made")
	})

	t.Run("inside another repository", func(t *testing.T) {
		outer := t.TempDir()
		runEnterpriseGit(t, outer, "init", "-q")
		inner := filepath.Join(outer, "sub")
		require.NoError(t, os.MkdirAll(inner, 0o755))
		_, err := share(inner, "Sub", false)
		assert.Equal(t, "INSIDE_REPOSITORY", reason(t, err))
		_, err = share(filepath.Join(outer, "nope"), "Nope", false)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})
}

func waitForOrgSyncSaved(t *testing.T, fx enterpriseFixture, notes string) {
	t.Helper()
	ctx := context.Background()
	synced := assert.EventuallyWithT(t, func(ct *assert.CollectT) {
		st, err := fx.c.GetOrgSync(ctx, connect.NewRequest(&pb.GetOrgSyncRequest{Workspace: notes}))
		require.NoError(ct, err)
		if st.Msg.State != "" {
			assert.Equal(ct, "saved", st.Msg.State, "its sync's state")
			return
		}
		fx.s.ent.syncs.mu.Lock()
		running := slices.Collect(maps.Keys(fx.s.ent.syncs.running))
		fx.s.ent.syncs.mu.Unlock()
		l, lerr := fx.c.ListOrgWorkspaces(ctx, connect.NewRequest(&pb.ListOrgWorkspacesRequest{}))
		var listed []string
		if lerr == nil {
			for _, w := range l.Msg.Workspaces {
				listed = append(listed, fmt.Sprintf("%s=%s sync=%v", w.Handle, w.Dir, w.Sync))
			}
		}
		_, gerr := os.Stat(filepath.Join(notes, ".git"))
		ct.Errorf("no sync for %s (.git: %v); running %v; listed %v (%v)", notes, gerr, running, listed, lerr)
	}, 30*time.Second, 20*time.Millisecond)
	if synced {
		return
	}
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	for g := range strings.SplitSeq(string(buf), "\n\n") {
		if strings.Contains(g, "orgsync") || strings.Contains(g, "os/exec") {
			t.Log(g)
		}
	}
	t.FailNow()
}

func assertShareWhatCanGoWrong(t *testing.T, fx enterpriseFixture, notes, token string, share shareFunc) {
	t.Helper()
	ctx := context.Background()
	folder := func(files map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		for name, data := range files {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644))
		}
		return dir
	}
	defer func(n int, size int64) { maxShareScan, largeShareFile = n, size }(maxShareScan, largeShareFile)
	maxShareScan = 1
	big := folder(map[string]string{"data.csv": "a,b,c\n1,2,3\n", "notes.md": "x"})
	runEnterpriseGit(t, big, "init", "-q")
	runEnterpriseGit(t, big, "remote", "add", "organization", "https://old.example/x.git")
	_, err := share(big, "Big", false)
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "SECRETS_UNCHECKED", info.Reason)
	assert.Equal(t, "1", info.Metadata["max_files"])
	assert.ErrorContains(t, err, "more than 1 files")
	_, noHead := exec.Command("git", "-C", big, "rev-parse", "--verify", "-q", "HEAD").Output()
	assert.Error(t, noHead, "nothing committed")

	long := folder(map[string]string{"a.md": "a"})
	runEnterpriseGit(t, long, "init", "-q")
	runEnterpriseGit(t, long, "add", "-A")
	runEnterpriseGit(t, long, "commit", "-q", "-m", "first")
	require.NoError(t, os.WriteFile(filepath.Join(long, "b.md"), []byte("b"), 0o644))
	runEnterpriseGit(t, long, "add", "-A")
	runEnterpriseGit(t, long, "commit", "-q", "-m", "second")
	_, err = share(long, "Long", false)
	assert.Equal(t, "SECRETS_UNCHECKED", reason(t, err), "a history past the limit")

	maxShareScan, largeShareFile = 50_000, 4
	made, err := share(big, "Big", false)
	require.NoError(t, err)
	assert.Contains(t, strings.Join(made.Msg.Notes, " "), "data.csv is 0 MB")
	assert.Equal(t, fx.org.URL+"/git/big.git", runEnterpriseGit(t, big, "remote", "get-url", "organization"))
	maxShareScan, largeShareFile = 50_000, 50<<20

	_, err = share(folder(map[string]string{"a.md": "a"}), "Big", false)
	assert.Error(t, err)

	t.Setenv("BLITZ_TEST_TOKEN", "not a token")
	refused := folder(map[string]string{"b.md": "b"})
	_, err = share(refused, "Refused", false)
	_, info = errorReason(t, err)
	assert.Equal(t, "PUSH_FAILED", info.Reason)
	assert.Equal(t, "refused", info.Metadata["handle"])
	assert.Equal(t, refused, sharedFor(fx.org.URL)["refused"].Dir, "recorded before it's sent")
	t.Setenv("BLITZ_TEST_TOKEN", token)
	_, err = share(refused, "Refused", false)
	assert.Equal(t, "ALREADY_SHARED", reason(t, err))
	require.Eventually(t, func() bool {
		if _, err := fx.c.SaveOrgSync(ctx, connect.NewRequest(&pb.SaveOrgSyncRequest{Workspace: refused})); err != nil {
			return false
		}
		out, _ := exec.Command("git", "-C", fx.org.Repo("refused"), "show", "main:b.md").Output()
		return string(out) == "b"
	}, 30*time.Second, 50*time.Millisecond, "sent by its sync")

	require.NoError(t, os.WriteFile(sharedPath(), []byte("not JSON"), 0o600))
	assert.Nil(t, sharedFor(fx.org.URL))
	assert.Error(t, addShared(fx.org.URL, "x", sharedFolder{Dir: "/x"}))
	_, err = share(folder(map[string]string{"c.md": "c"}), "Unrecorded", false)
	assert.Equal(t, "INTERNAL", reason(t, err))
	require.NoError(t, os.Remove(sharedPath()))
	require.NoError(t, addShared(fx.org.URL, "~ana/home", sharedFolder{Dir: notes, Remote: "organization"}))
}

func assertOrgWorkspaceForLookup(t *testing.T, fx enterpriseFixture, notes string) {
	t.Helper()
	ctx := context.Background()

	found, err := fx.c.GetServiceJob(ctx, connect.NewRequest(&pb.GetServiceJobRequest{Workspace: notes, Name: "digest"}))
	require.NoError(t, err)
	assert.False(t, found.Msg.Found)

	fx.org.AddWorkspace(t, "board", "Board", "viewer")
	home, _ := os.UserHomeDir()
	board := filepath.Join(home, "Blitz", "Acme Assist", "board")
	require.NoError(t, os.MkdirAll(board, 0o700))
	id, readOnly := fx.s.OrgWorkspaceFor(ctx, board)
	assert.Equal(t, enterprisetest.WorkspaceID("board"), id)
	assert.Contains(t, readOnly, "a Viewer of Acme Assist's workspace Board")
	id, readOnly = fx.s.OrgWorkspaceFor(ctx, notes)
	assert.Equal(t, enterprisetest.WorkspaceID("~ana/home"), id)
	assert.Empty(t, readOnly, "Ana's own")
	for _, dir := range []string{t.TempDir(), filepath.Join(t.TempDir(), "gone")} {
		id, readOnly = fx.s.OrgWorkspaceFor(ctx, dir)
		assert.Empty(t, id+readOnly, "not the organization's")
	}

	orgForWait = 20 * time.Millisecond
	fx.org.Mu.Lock()
	id, readOnly = fx.s.OrgWorkspaceFor(ctx, board)
	fx.org.Mu.Unlock()
	orgForWait = 5 * time.Second
	assert.Equal(t, enterprisetest.WorkspaceID("board"), id)
	assert.Contains(t, readOnly, "a Viewer of Acme Assist's workspace Board")
	_, err = fx.c.ListOrgWorkspaces(ctx, connect.NewRequest(&pb.ListOrgWorkspacesRequest{}))
	require.NoError(t, err, "a lookup that gave up isn't the service down")

	fx.org.Close()
	id, readOnly = fx.s.OrgWorkspaceFor(ctx, board)
	assert.Equal(t, enterprisetest.WorkspaceID("board"), id)
	assert.Contains(t, readOnly, "a Viewer of Acme Assist's workspace Board")
	id, readOnly = fx.s.OrgWorkspaceFor(ctx, t.TempDir())
	assert.Empty(t, id+readOnly, "never said: neither")
}

func assertShareHomeAndOriginRepo(t *testing.T, fx enterpriseFixture, notes string, share shareFunc) {
	t.Helper()
	ctx := context.Background()

	shared, err := share(notes, "Home", true)
	require.NoError(t, err)
	assert.Equal(t, "~ana/home", shared.Msg.Workspace.Handle)
	assert.Equal(t, notes, shared.Msg.Workspace.Dir, "where it is")
	assert.True(t, shared.Msg.Workspace.Cloned)
	assert.Contains(t, shared.Msg.Notes[0], "committed first")
	bare := fx.org.Repo("~ana/home")
	assert.Equal(t, "Ship it.", runEnterpriseGit(t, bare, "show", "main:plan.md"))
	assert.Equal(t, fx.org.URL+"/git/~ana/home.git", runEnterpriseGit(t, notes, "remote", "get-url", "organization"))
	assert.Equal(t, "organization/main", runEnterpriseGit(t, notes, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"))
	assert.Equal(t, "\x00"+fx.s.gitHelper()+"\x00", runEnterpriseGit(t, notes, "config", "-z", "--get-all", "credential."+fx.org.URL+".helper"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.useConfigOnly")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	w := pb.NewWorkspaceServiceClient(http.DefaultClient, fx.srv.URL)
	pullCtx, cancelPull := context.WithTimeout(ctx, 20*time.Second)
	_, err = w.Pull(pullCtx, connect.NewRequest(&pb.PullRequest{Workspace: notes}))
	cancelPull()
	require.NoError(t, err)

	_, err = share(notes, "Home", true)
	assert.Equal(t, "ALREADY_SHARED", reason(t, err))
	list, err := fx.c.ListOrgWorkspaces(ctx, connect.NewRequest(&pb.ListOrgWorkspacesRequest{}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Workspaces, 1)
	assert.Equal(t, notes, list.Msg.Workspaces[0].Dir)

	waitForOrgSyncSaved(t, fx, notes)
	require.NoError(t, os.WriteFile(filepath.Join(notes, "more.md"), []byte("More."), 0o644))
	require.Eventually(t, func() bool {
		out, _ := exec.Command("git", "-C", bare, "log", "-1", "--format=%s", "main").Output()
		return strings.Contains(string(out), "more.md")
	}, 30*time.Second, 20*time.Millisecond, "its change saved and shared")

	require.NoError(t, os.WriteFile(filepath.Join(notes, "now.md"), []byte("Now."), 0o644))
	saved, err := fx.c.SaveOrgSync(ctx, connect.NewRequest(&pb.SaveOrgSyncRequest{Workspace: notes}))
	require.NoError(t, err)
	assert.Equal(t, "saved", saved.Msg.State)
	assert.False(t, saved.Msg.Failed)
	assert.Equal(t, runEnterpriseGit(t, notes, "rev-parse", "HEAD"), runEnterpriseGit(t, bare, "rev-parse", "main"))
	assert.Equal(t, "NOT_SYNCED", reason(t, unary(fx.c.SaveOrgSync, &pb.SaveOrgSyncRequest{Workspace: t.TempDir()})))

	code := t.TempDir()
	runEnterpriseGit(t, code, "init", "-q")
	runEnterpriseGit(t, code, "remote", "add", "origin", "https://github.com/acme/code.git")
	require.NoError(t, os.WriteFile(filepath.Join(code, "main.go"), []byte("package main\n"), 0o644))
	runEnterpriseGit(t, code, "add", "-A")
	runEnterpriseGit(t, code, "commit", "-q", "-m", "first")
	made, err := share(code, "Code", false)
	require.NoError(t, err)
	assert.Equal(t, "code", made.Msg.Workspace.Handle)
	assert.Empty(t, made.Msg.Notes)
	assert.Equal(t, "https://github.com/acme/code.git", runEnterpriseGit(t, code, "remote", "get-url", "origin"))
}

// A folder already on this computer shared with the organization where it
// is (EN-66): its work committed, its history checked for secrets, pushed
// to a new workspace (a personal one here), kept in step there through its
// own remote, its origin left alone; never twice, never a secret, never a
// folder inside another repository.
func TestShareWithOrganization(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	fx.s.ent.syncEvery, fx.s.ent.syncQuiet, fx.s.ent.syncPoll = 50*time.Millisecond, 50*time.Millisecond, 20*time.Millisecond
	ctx := context.Background()

	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(gitconfig, []byte("[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = false\n"), 0o644))
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	share := func(dir, name string, personal bool) (*connect.Response[pb.ShareWithOrganizationResponse], error) {
		return fx.c.ShareWithOrganization(ctx, connect.NewRequest(&pb.ShareWithOrganizationRequest{Workspace: dir, Name: name, Personal: personal}))
	}
	notes := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(notes, "plan.md"), []byte("Ship it.\n"), 0o644))

	_, err := share(notes, "Home", true)
	assert.Equal(t, "NOT_CONNECTED", reason(t, err))
	_, err = fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL}))
	require.NoError(t, err)
	_, err = share(notes, "Home", true)
	assert.Equal(t, "NOT_SIGNED_IN", reason(t, err))
	enterpriseDeviceSignIn(t, fx.c)
	token := setEnterpriseTestGitHelper(t, fx.s)

	assertShareSecretAndSubdirRefusals(t, fx.org, share)
	assertShareHomeAndOriginRepo(t, fx, notes, share)
	t.Run("what can go wrong", func(t *testing.T) { assertShareWhatCanGoWrong(t, fx, notes, token, share) })
	assertOrgWorkspaceForLookup(t, fx, notes)
}
