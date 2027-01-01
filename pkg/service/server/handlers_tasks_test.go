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
	"google.golang.org/adk/v2/model"
)

// approveAll runs a turn in a new session, approving every request for
// good, and returns the session's ID.
func approveAll(t *testing.T, c every, dir, prompt string) string {
	t.Helper()
	ctx := context.Background()
	s, err := c.sessions.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	stream, err := c.sessions.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{Workspace: dir, SessionId: s.Msg.Session.Id, Turn: &pb.Turn{Text: prompt}}))
	require.NoError(t, err)
	for stream.Receive() {
		if ar := stream.Msg().Event.GetApprovalRequest(); ar != nil {
			_, err := c.sessions.Approve(ctx, connect.NewRequest(&pb.ApproveRequest{Workspace: dir, RequestId: ar.RequestId, Decision: pb.Decision_DECISION_ALWAYS}))
			assert.NoError(t, err, "approve")
		}
		if f := stream.Msg().Event.GetFinished(); f != nil {
			assert.Nil(t, f.Error, "turn %q", prompt)
		}
	}
	require.NoError(t, stream.Err())
	return s.Msg.Session.Id
}

// Approvals revoked whose file can't be written are revoked for now and
// reported as APPROVALS_STILL_SAVED, with the count.
func TestRevokeApprovalsStillSaved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	create := call("create_file", map[string]any{"path": "made.txt", "content": "hi\n"})
	approvalsDir := t.TempDir()
	c, _ := serveEvery(t, func(cfg *config.Config) {
		cfg.Blitz.AutoApprove, cfg.Blitz.PermissionMode = false, "default"
		cfg.Tools.ApprovalsFile = filepath.Join(approvalsDir, "approvals.json")
	}, create, text("made"))
	w := c.workspaces
	ctx := context.Background()
	dir := t.TempDir()

	approveAll(t, c, dir, "make a file")
	require.NoError(t, os.Chmod(approvalsDir, 0o500))
	t.Cleanup(func() { os.Chmod(approvalsDir, 0o700) })

	res, err := w.RevokeApprovals(ctx, connect.NewRequest(&pb.RevokeApprovalsRequest{Workspace: dir, All: true}))
	require.NoError(t, err)
	assert.Positive(t, res.Msg.Revoked)
	require.NotNil(t, res.Msg.Error)
	assert.Equal(t, "APPROVALS_STILL_SAVED", res.Msg.Error.Reason)
	assert.Contains(t, res.Msg.Error.Message, "come back at the next start")
}

// A turn's file changes over the API: checkpoints, the session's diff,
// standing approvals, and undoing them, with UNDO_CONFLICT when a file
// changed since and NOTHING_TO_UNDO reported once there's nothing left.
func TestChangesOverTheAPI(t *testing.T) {
	create := call("create_file", map[string]any{"path": "made.txt", "content": "hi\n"})
	c, _ := serveEvery(t, func(cfg *config.Config) { cfg.Blitz.AutoApprove, cfg.Blitz.PermissionMode = false, "default" }, create, text("made"), create, text("made again"))
	w := c.workspaces
	ctx := context.Background()
	dir := t.TempDir()

	approveAll(t, c, dir, "make a file")
	cps, err := w.ListCheckpoints(ctx, connect.NewRequest(&pb.ListCheckpointsRequest{Workspace: dir}))
	require.NoError(t, err)
	require.Len(t, cps.Msg.Checkpoints, 1)
	assert.Equal(t, []string{"made.txt"}, cps.Msg.Checkpoints[0].Files)
	diff, err := w.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Contains(t, diff.Msg.Diff, "made.txt")
	approvals, err := w.ListApprovals(ctx, connect.NewRequest(&pb.ListApprovalsRequest{Workspace: dir}))
	require.NoError(t, err)
	require.NotEmpty(t, approvals.Msg.Approvals, "an approval for good is kept")
	cleared, err := w.RevokeApprovals(ctx, connect.NewRequest(&pb.RevokeApprovalsRequest{Workspace: dir, All: true}))
	require.NoError(t, err)
	assert.Equal(t, int32(len(approvals.Msg.Approvals)), cleared.Msg.Revoked, "every approval")
	revoked, err := w.RevokeApprovals(ctx, connect.NewRequest(&pb.RevokeApprovalsRequest{Workspace: dir, Keys: []string{approvals.Msg.Approvals[0].Key}}))
	require.NoError(t, err)
	assert.Equal(t, int32(1), revoked.Msg.Revoked, "the keys given")

	undone, err := w.Undo(ctx, connect.NewRequest(&pb.UndoRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, []string{"made.txt"}, undone.Msg.Restored)
	assert.Nil(t, undone.Msg.Error)
	assert.NoFileExists(t, filepath.Join(dir, "made.txt"))
	again, err := w.Undo(ctx, connect.NewRequest(&pb.UndoRequest{Workspace: dir}))
	require.NoError(t, err, "nothing to undo is reported in the response")
	assert.Equal(t, "NOTHING_TO_UNDO", again.Msg.Error.GetReason())

	approveAll(t, c, dir, "make it again")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "made.txt"), []byte("edited since\n"), 0o644))
	assert.Equal(t, "UNDO_CONFLICT", reason(t, unary(w.Undo, &pb.UndoRequest{Workspace: dir})))
	forced, err := w.Undo(ctx, connect.NewRequest(&pb.UndoRequest{Workspace: dir, Force: true}))
	require.NoError(t, err)
	assert.Equal(t, []string{"made.txt"}, forced.Msg.Restored)
}

// Choosing an agent that doesn't exist is UNKNOWN_AGENT, naming it, not
// an internal error.
func TestUnknownAgentOverTheAPI(t *testing.T) {
	c, _ := serveEvery(t, nil)
	_, err := c.workspaces.SetAgent(context.Background(), connect.NewRequest(&pb.SetAgentRequest{Workspace: t.TempDir(), Name: "ghost"}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeNotFound, code)
	assert.Equal(t, "UNKNOWN_AGENT", info.Reason)
	assert.Equal(t, "ghost", info.Metadata["name"])
}

func TestProcessesOverTheAPI(t *testing.T) {
	start := call("run_shell_command", map[string]any{"command": "echo started; sleep 30", "background": true})
	c, _ := serveEvery(t, func(cfg *config.Config) { cfg.Blitz.AutoApprove, cfg.Blitz.PermissionMode = false, "default" }, start, text("started"))
	w := c.workspaces
	ctx := context.Background()
	dir := t.TempDir()

	id := approveAll(t, c, dir, "start it")
	mine := []string{id}
	list, err := w.ListProcesses(ctx, connect.NewRequest(&pb.ListProcessesRequest{Workspace: dir, SessionIds: mine}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Processes, 1)
	p := list.Msg.Processes[0]
	assert.True(t, p.Running)
	var out *pb.GetProcessOutputResponse
	require.Eventually(t, func() bool {
		res, err := w.GetProcessOutput(ctx, connect.NewRequest(&pb.GetProcessOutputRequest{Workspace: dir, SessionIds: mine, Id: p.Id}))
		out = res.Msg
		return err == nil && out.Output != ""
	}, 10*time.Second, 20*time.Millisecond)
	assert.Contains(t, out.Output, "started")
	for name, call := range map[string]func() error{
		"output": func() error {
			return unary(w.GetProcessOutput, &pb.GetProcessOutputRequest{Workspace: dir, SessionIds: []string{"other"}, Id: p.Id})
		},
		"kill": func() error {
			return unary(w.KillProcess, &pb.KillProcessRequest{Workspace: dir, SessionIds: []string{"other"}, Id: p.Id})
		},
	} {
		t.Run("another session's "+name, func(t *testing.T) {
			assert.Equal(t, "UNKNOWN_PROCESS", reason(t, call()))
		})
	}
	all, err := w.ListRunningProcesses(ctx, connect.NewRequest(&pb.ListRunningProcessesRequest{}))
	require.NoError(t, err)
	require.Len(t, all.Msg.Processes, 1)
	assert.Equal(t, p.Id, all.Msg.Processes[0].Process.Id)
	assert.NotEmpty(t, all.Msg.Processes[0].Workspace)
	assert.Equal(t, id, all.Msg.Processes[0].Process.SessionId, "who started it")
	anyOut, err := w.GetProcessOutput(ctx, connect.NewRequest(&pb.GetProcessOutputRequest{Workspace: dir, Id: p.Id, AnySession: true}))
	require.NoError(t, err)
	assert.Contains(t, anyOut.Msg.Output, "started")
	assert.Equal(t, "UNKNOWN_PROCESS", reason(t, unary(w.GetProcessOutput, &pb.GetProcessOutputRequest{Workspace: dir, Id: 999, AnySession: true})))

	defer func(every time.Duration) { watchProcessesEvery = every }(watchProcessesEvery)
	watchProcessesEvery = 10 * time.Millisecond
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	watch, err := w.WatchProcesses(watchCtx, connect.NewRequest(&pb.WatchProcessesRequest{Workspace: dir}))
	require.NoError(t, err)
	require.True(t, watch.Receive(), "%v", watch.Err())
	require.Len(t, watch.Msg().Processes, 1)
	assert.Equal(t, p.Id, watch.Msg().Processes[0].Process.Id)
	assert.True(t, watch.Msg().Listed, "told from a keepalive")
	elsewhere, err := w.WatchProcesses(watchCtx, connect.NewRequest(&pb.WatchProcessesRequest{Workspace: t.TempDir()}))
	require.NoError(t, err)
	require.True(t, elsewhere.Receive(), "%v", elsewhere.Err())
	assert.Empty(t, elsewhere.Msg().Processes, "another workspace's")
	assert.True(t, elsewhere.Msg().Listed, "an empty list is still a list")

	killed, err := w.KillProcess(ctx, connect.NewRequest(&pb.KillProcessRequest{Workspace: dir, Id: p.Id, AnySession: true}))
	require.NoError(t, err)
	assert.Equal(t, p.Id, killed.Msg.Process.Id)
	assert.False(t, killed.Msg.Process.Running)
	require.True(t, watch.Receive(), "%v", watch.Err())
	assert.Empty(t, watch.Msg().Processes, "the stop is streamed")
	stopWatch()
	all, err = w.ListRunningProcesses(ctx, connect.NewRequest(&pb.ListRunningProcessesRequest{}))
	require.NoError(t, err)
	assert.Empty(t, all.Msg.Processes, "stopped")
	assert.Equal(t, "UNKNOWN_PROCESS", reason(t, unary(w.KillProcess, &pb.KillProcessRequest{Workspace: dir, Id: 999, AnySession: true})))
	_, err = w.TakeProcessNotices(ctx, connect.NewRequest(&pb.TakeProcessNoticesRequest{Workspace: dir, SessionId: id}))
	assert.NoError(t, err)
}

// WatchProcesses delivers newly started and stopped background processes
// immediately via ProcessManager change notifications without waiting for the
// periodic polling ticker.
func TestWatchProcessesPushesImmediately(t *testing.T) {
	start := call("run_shell_command", map[string]any{"command": "sleep 30", "background": true})
	c, s := serveEvery(t, func(cfg *config.Config) { cfg.Blitz.AutoApprove, cfg.Blitz.PermissionMode = false, "default" }, start, text("started"))
	ch, unsub := s.subscribeProcWatchers()
	defer unsub()
	s.notifyProcWatchers()
	s.notifyProcWatchers()
	<-ch
	w := c.workspaces
	ctx := context.Background()
	dir := t.TempDir()

	defer func(every time.Duration) { watchProcessesEvery = every }(watchProcessesEvery)
	watchProcessesEvery = 30 * time.Second

	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	watch, err := w.WatchProcesses(watchCtx, connect.NewRequest(&pb.WatchProcessesRequest{Workspace: ""}))
	require.NoError(t, err)
	require.True(t, watch.Receive(), "%v", watch.Err())
	assert.Empty(t, watch.Msg().Processes)

	_ = approveAll(t, c, dir, "start it")
	recvNext := func(deadline time.Time) []*pb.WorkspaceProcess {
		t.Helper()
		done := make(chan bool, 1)
		go func() { done <- watch.Receive() }()
		select {
		case ok := <-done:
			require.True(t, ok, "%v", watch.Err())
			return watch.Msg().Processes
		case <-time.After(time.Until(deadline)):
			t.Fatal("WatchProcesses did not push process update immediately")
			return nil
		}
	}
	var pid int32
	deadline := time.Now().Add(5 * time.Second)
	for {
		procs := recvNext(deadline)
		if len(procs) == 1 && procs[0].Process.Command == "sleep 30" {
			pid = procs[0].Process.Id
			break
		}
	}

	_, err = w.KillProcess(ctx, connect.NewRequest(&pb.KillProcessRequest{Workspace: dir, Id: pid, AnySession: true}))
	require.NoError(t, err)
	deadline = time.Now().Add(5 * time.Second)
	for {
		if len(recvNext(deadline)) == 0 {
			break
		}
	}
}

func readTaskEventsBeforeReady(t *testing.T, stream *connect.ServerStreamForClient[pb.WatchTasksResponse]) ([]string, *pb.ApprovalRequest) {
	t.Helper()
	var before []string
	var asked *pb.ApprovalRequest
	for stream.Receive() {
		ev := stream.Msg().Event
		if ev.GetReady() {
			break
		}
		if task := ev.GetTask(); task != nil {
			before = append(before, "task:"+task.State)
		}
		if req := ev.GetApprovalRequest(); req != nil {
			before = append(before, "request")
			asked = req
		}
	}
	return before, asked
}

func waitForTaskResolvedDoneAndSettings(t *testing.T, stream *connect.ServerStreamForClient[pb.WatchTasksResponse], requestID string) {
	t.Helper()
	resolved, done, changed := false, false, false
	for !(resolved && done && changed) && stream.Receive() {
		ev := stream.Msg().Event
		resolved = resolved || ev.GetResolved() == requestID
		done = done || ev.GetTask().GetState() == "done"
		changed = changed || ev.GetSettingsChanged()
	}
	assert.True(t, resolved, "resolved: %v", stream.Err())
	assert.True(t, done, "done: %v", stream.Err())
	assert.True(t, changed, "settings changed: %v", stream.Err())
}

// A background task's life over WatchTasks: a watcher that joins late gets
// the active task and its waiting request before Ready, then the task's
// events as an Approve naming the workspace answers it, and a settings
// change; the task is read and listed, and stopping it once ended is
// harmless.
func TestWatchingBackgroundTasks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	start := call("invoke_agent", map[string]any{"agent_name": "sentinel", "prompt": "make a file", "background": true})
	create := call("create_file", map[string]any{"path": "made.txt", "content": "hi\n"})
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		cfg.AgentModels = map[string]string{"sentinel": "gemini/sentinel-model"}
		return engine.Open(ctx, cfg, engine.Options{
			Model: runtime.NewMockLLM("gemini-3.8-flash", start, text("started")),
			NewModel: func(context.Context, *config.Config, string) (model.LLM, error) {
				return runtime.NewMockLLM("sentinel-model", create, text("made it")), nil
			},
		})
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	sessions := pb.NewSessionServiceClient(http.DefaultClient, srv.URL)
	w := pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()
	dir := t.TempDir()

	sess, err := sessions.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	id := sess.Msg.Session.Id
	require.NoError(t, streamErr(sessions.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{Workspace: dir, SessionId: id, Turn: &pb.Turn{Text: "go"}}))))
	mine := []string{id}
	require.Eventually(t, func() bool {
		res, err := w.ListTaskRequests(ctx, connect.NewRequest(&pb.ListTaskRequestsRequest{Workspace: dir, SessionIds: mine}))
		return err == nil && len(res.Msg.Requests) == 1
	}, 10*time.Second, 20*time.Millisecond, "the task never asked")

	watchCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	stream, err := w.WatchTasks(watchCtx, connect.NewRequest(&pb.WatchTasksRequest{Workspace: dir, SessionIds: mine}))
	require.NoError(t, err)
	defer stream.Close()
	before, asked := readTaskEventsBeforeReady(t, stream)
	require.NotNil(t, asked, "before ready: %v", before)
	assert.Equal(t, "task-1", asked.TaskId)
	assert.Contains(t, before, "request")

	_, err = sessions.Approve(ctx, connect.NewRequest(&pb.ApproveRequest{Workspace: dir, RequestId: asked.RequestId, Decision: pb.Decision_DECISION_ONCE}))
	require.NoError(t, err, "a task's request answered by the workspace")
	_, err = w.AddPermissionRule(ctx, connect.NewRequest(&pb.AddPermissionRuleRequest{Workspace: dir, Effect: "deny", Rule: "shell(rm)", Save: true, Scope: "workspace"}))
	require.NoError(t, err)
	waitForTaskResolvedDoneAndSettings(t, stream, asked.RequestId)

	task, err := w.GetTask(ctx, connect.NewRequest(&pb.GetTaskRequest{Workspace: dir, SessionIds: mine, Id: "task-1"}))
	require.NoError(t, err)
	assert.Equal(t, "made it", task.Msg.Task.Result)
	list, err := w.ListTasks(ctx, connect.NewRequest(&pb.ListTasksRequest{Workspace: dir, SessionIds: mine}))
	require.NoError(t, err)
	assert.Len(t, list.Msg.Tasks, 1)
	stopped, err := w.StopTask(ctx, connect.NewRequest(&pb.StopTaskRequest{Workspace: dir, SessionIds: mine, Id: "task-1"}))
	require.NoError(t, err)
	assert.Equal(t, "done", stopped.Msg.Task.State)
	assert.Equal(t, "UNKNOWN_TASK", reason(t, unary(w.GetTask, &pb.GetTaskRequest{Workspace: dir, Id: "task-1"})), "no sessions named: none, not every one")
}
