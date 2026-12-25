// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func seedSessionTurn(t *testing.T, sessions pb.SessionServiceClient, dir, prompt string) string {
	t.Helper()
	ctx := context.Background()
	sess, err := sessions.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	stream, err := sessions.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{
		Workspace: dir,
		SessionId: sess.Msg.Session.Id,
		Turn:      &pb.Turn{Text: prompt},
	}))
	require.NoError(t, err)
	for stream.Receive() {
	}
	require.NoError(t, stream.Err())
	return sess.Msg.Session.Id
}

func assertLifecycleValidationErrors(t *testing.T, sessions pb.SessionServiceClient, dir, sessionID string) {
	t.Helper()
	ctx := context.Background()
	invalid := "archived"
	_, err := sessions.UpdateSessionLifecycle(ctx, connect.NewRequest(&pb.UpdateSessionLifecycleRequest{
		Workspace: dir,
		SessionId: sessionID,
		Lifecycle: &invalid,
	}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, code)
	assert.Equal(t, "INVALID_LIFECYCLE", info.Reason)

	pinned := true
	_, err = sessions.UpdateSessionLifecycle(ctx, connect.NewRequest(&pb.UpdateSessionLifecycleRequest{
		Workspace: dir,
		SessionId: "session-does-not-exist",
		Pinned:    &pinned,
	}))
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeNotFound, code)
	assert.Equal(t, "SESSION_NOT_FOUND", info.Reason)
}

func assertExpiredSnoozeAutoWakes(t *testing.T, sessions pb.SessionServiceClient, dir, s1ID, s2ID string) {
	t.Helper()
	ctx := context.Background()
	snoozed := "snoozed"
	past := time.Now().Add(-time.Minute).UTC()
	_, err := sessions.UpdateSessionLifecycle(ctx, connect.NewRequest(&pb.UpdateSessionLifecycleRequest{
		Workspace:   dir,
		SessionId:   s1ID,
		Lifecycle:   &snoozed,
		SnoozeUntil: timestamppb.New(past),
	}))
	require.NoError(t, err)

	listed, err := sessions.ListSessions(ctx, connect.NewRequest(&pb.ListSessionsRequest{Workspace: dir}))
	require.NoError(t, err)
	byID := map[string]*pb.SessionInfo{}
	for _, sess := range listed.Msg.Sessions {
		byID[sess.Id] = sess
	}
	require.Contains(t, byID, s1ID)
	assert.True(t, byID[s1ID].Pinned)
	assert.Equal(t, "", byID[s1ID].Lifecycle)
	assert.Nil(t, byID[s1ID].SnoozeUntil)
	assert.Equal(t, "settled", byID[s2ID].Lifecycle)
}

// Implements: DESK-10, SES-62, SES-63, DSK-124
func TestSessionLifecycleRPC(t *testing.T) {
	storageDir := t.TempDir()
	c, _ := serve(t, func(cfg *config.Config) {
		cfg.Session.StorageDir = storageDir
	}, text("hello-1"), text("hello-2"))
	ctx := context.Background()
	dir := t.TempDir()

	s1ID := seedSessionTurn(t, c.sessions, dir, "first chat")
	s2ID := seedSessionTurn(t, c.sessions, dir, "second chat")
	assertLifecycleValidationErrors(t, c.sessions, dir, s1ID)

	// Pin s1 and snooze it until a future time.
	pinned := true
	snoozed, settled := "snoozed", "settled"
	future := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	upd, err := c.sessions.UpdateSessionLifecycle(ctx, connect.NewRequest(&pb.UpdateSessionLifecycleRequest{
		Workspace:   dir,
		SessionId:   s1ID,
		Pinned:      &pinned,
		Lifecycle:   &snoozed,
		SnoozeUntil: timestamppb.New(future),
	}))
	require.NoError(t, err)
	assert.True(t, upd.Msg.Session.Pinned)
	assert.Equal(t, "snoozed", upd.Msg.Session.Lifecycle)
	require.NotNil(t, upd.Msg.Session.SnoozeUntil)
	assert.True(t, upd.Msg.Session.SnoozeUntil.AsTime().Equal(future))

	// Settle s2 (the newest session); default continue_latest skips settled sessions and resumes s1 (SES-63).
	upd2, err := c.sessions.UpdateSessionLifecycle(ctx, connect.NewRequest(&pb.UpdateSessionLifecycleRequest{
		Workspace: dir,
		SessionId: s2ID,
		Lifecycle: &settled,
	}))
	require.NoError(t, err)
	assert.Equal(t, "settled", upd2.Msg.Session.Lifecycle)
	assert.Nil(t, upd2.Msg.Session.SnoozeUntil)

	opened, err := c.sessions.OpenSession(ctx, connect.NewRequest(&pb.OpenSessionRequest{
		Workspace:      dir,
		ContinueLatest: true,
	}))
	require.NoError(t, err)
	assert.True(t, opened.Msg.Resumed)
	assert.Equal(t, s1ID, opened.Msg.Session.Id)

	// Explicitly loading the settled session still works and preserves its transcript (SES-63).
	loadedSettled, err := c.sessions.LoadSession(ctx, connect.NewRequest(&pb.LoadSessionRequest{
		Workspace: dir,
		Ref:       s2ID,
	}))
	require.NoError(t, err)
	assert.Equal(t, "settled", loadedSettled.Msg.Session.Lifecycle)
	assert.GreaterOrEqual(t, len(loadedSettled.Msg.Session.Messages), 2)

	// Expired snooze_until auto-wakes on ListSessions (SES-62).
	assertExpiredSnoozeAutoWakes(t, c.sessions, dir, s1ID, s2ID)
}

func assertActiveSessionAwake(t *testing.T, ctx context.Context, sessions pb.SessionServiceClient, dir string) {
	t.Helper()
	active, err := sessions.GetActiveSession(ctx, connect.NewRequest(&pb.GetActiveSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, "", active.Msg.Session.Lifecycle)
	assert.Nil(t, active.Msg.Session.SnoozeUntil)
}

func runSnoozeAutoWakeCase(t *testing.T, future time.Time, turnID string, toolCall *genai.Content) {
	t.Helper()
	storageDir := t.TempDir()
	c, _ := serve(t, func(cfg *config.Config) {
		cfg.Session.StorageDir = storageDir
		cfg.Blitz.AutoApprove = false
		cfg.Blitz.PermissionMode = "default"
	}, text("seed"), toolCall, text("done"))
	ctx := context.Background()
	dir := t.TempDir()

	id := seedSessionTurn(t, c.sessions, dir, "seed")
	snoozed := "snoozed"
	_, err := c.sessions.UpdateSessionLifecycle(ctx, connect.NewRequest(&pb.UpdateSessionLifecycleRequest{
		Workspace:   dir,
		SessionId:   id,
		Lifecycle:   &snoozed,
		SnoozeUntil: timestamppb.New(future),
	}))
	require.NoError(t, err)

	stream, err := c.sessions.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{
		Workspace: dir,
		SessionId: id,
		TurnId:    turnID,
		Turn:      &pb.Turn{Text: "trigger wake"},
	}))
	require.NoError(t, err)
	sawPrompt := false
	for stream.Receive() {
		ev := stream.Msg().Event
		if ar := ev.GetApprovalRequest(); ar != nil {
			sawPrompt = true
			assertActiveSessionAwake(t, ctx, c.sessions, dir)
			_, aerr := c.sessions.Approve(ctx, connect.NewRequest(&pb.ApproveRequest{
				Workspace: dir,
				RequestId: ar.RequestId,
				Decision:  pb.Decision_DECISION_DENY,
			}))
			require.NoError(t, aerr)
		}
		if q := ev.GetQuestion(); q != nil {
			sawPrompt = true
			assertActiveSessionAwake(t, ctx, c.sessions, dir)
			_, aerr := c.sessions.Answer(ctx, connect.NewRequest(&pb.AnswerRequest{
				Workspace: dir,
				RequestId: q.RequestId,
				Answer:    "yes",
			}))
			require.NoError(t, aerr)
		}
	}
	require.NoError(t, stream.Err())
	assert.True(t, sawPrompt)
}

// Snoozed sessions auto-wake when a turn raises a pending approval or user question
// (Implements: DESK-10, SES-62).
func TestSessionLifecycleSnoozeAutoWakesOnApprovalAndQuestion(t *testing.T) {
	future := time.Now().Add(4 * time.Hour).UTC()
	cases := []struct {
		name     string
		turnID   string
		toolCall *genai.Content
	}{
		{
			name:     "approval direct stream",
			toolCall: call("create_file", map[string]any{"path": "wake.txt", "content": "hi\n"}),
		},
		{
			name:     "question liveTurn stream",
			turnID:   "live-wake-q",
			toolCall: call("ask_user_question", map[string]any{"question": "Proceed?", "options": []any{"yes", "no"}}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runSnoozeAutoWakeCase(t, future, tc.turnID, tc.toolCall)
		})
	}
}

// Settling a worktree automatically transitions its sessions to settled (Implements: DESK-10, SES-63).
func TestSessionLifecycleWorktreeSettleMarksSettled(t *testing.T) {
	repo := initTestGitRepo(t)
	storageDir := t.TempDir()
	c, _ := serve(t, func(cfg *config.Config) {
		cfg.Session.StorageDir = storageDir
	}, text("wt-reply"))
	ctx := context.Background()

	wtSess, err := c.sessions.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{
		Workspace:    repo,
		Worktree:     true,
		WorktreeName: "wt-settle-life",
	}))
	require.NoError(t, err)
	stream, err := c.sessions.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{
		Workspace: wtSess.Msg.Session.WorktreePath,
		SessionId: wtSess.Msg.Session.Id,
		Turn:      &pb.Turn{Text: "work in worktree"},
	}))
	require.NoError(t, err)
	for stream.Receive() {
	}
	require.NoError(t, stream.Err())

	_, err = c.workspaces.SettleWorktree(ctx, connect.NewRequest(&pb.SettleWorktreeRequest{
		Workspace:    repo,
		Name:         "wt-settle-life",
		DeleteBranch: true,
	}))
	require.NoError(t, err)

	listed, err := c.sessions.ListSessions(ctx, connect.NewRequest(&pb.ListSessionsRequest{Workspace: repo}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.Sessions, 1)
	assert.Equal(t, wtSess.Msg.Session.Id, listed.Msg.Sessions[0].Id)
	assert.Equal(t, "settled", listed.Msg.Sessions[0].Lifecycle)
}

// Scratch workspace is reported by GetServiceInfo, auto-created on first open,
// and scratch threads promote cleanly into a project workspace via MoveSession
// (Implements: DESK-10, DSK-124).
func TestScratchWorkspaceLifecycleAndPromote(t *testing.T) {
	cfgDir := t.TempDir()
	storageDir := t.TempDir()
	projectDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = storageDir
		return engine.Open(ctx, cfg, engine.Options{
			Model: runtime.NewMockLLM("gemini-3.8-flash", text("scratch reply")),
		})
	}, WithConfigDir(cfgDir))
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })

	wsClient := pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL)
	sessClient := pb.NewSessionServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()

	info, err := wsClient.GetServiceInfo(ctx, connect.NewRequest(&pb.GetServiceInfoRequest{}))
	require.NoError(t, err)
	scratchDir := info.Msg.ScratchWorkspace
	assert.Equal(t, filepath.Join(cfgDir, "scratch-workspace"), scratchDir)

	// Scratch directory does not exist yet; opening a session in it creates it on demand.
	_, statErr := os.Stat(scratchDir)
	assert.True(t, os.IsNotExist(statErr))

	scratchSess, err := sessClient.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: scratchDir}))
	require.NoError(t, err)
	st, err := sessClient.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{
		Workspace: scratchDir,
		SessionId: scratchSess.Msg.Session.Id,
		Turn:      &pb.Turn{Text: "quick scratch thought"},
	}))
	require.NoError(t, err)
	for st.Receive() {
	}
	require.NoError(t, st.Err())

	// Promote the scratch thread into projectDir via MoveSession.
	moved, err := sessClient.MoveSession(ctx, connect.NewRequest(&pb.MoveSessionRequest{
		Workspace: projectDir,
		SessionId: scratchSess.Msg.Session.Id,
	}))
	require.NoError(t, err)
	assert.Equal(t, projectDir, moved.Msg.Session.Workspace)
	assert.NotEmpty(t, moved.Msg.Session.MovedFrom)
	assert.Equal(t, scratchSess.Msg.Session.Id, moved.Msg.Session.Id)
}
