// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
)

type blockingLLM struct {
	started chan struct{}
	release chan struct{}
	err     error
}

func (b *blockingLLM) Name() string                     { return "blocking" }
func (b *blockingLLM) Capabilities() model.Capabilities { return model.Capabilities{} }

func (b *blockingLLM) GenerateContent(ctx context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if b.started != nil {
			select {
			case <-b.started:
			default:
				close(b.started)
			}
		}
		if b.release != nil {
			select {
			case <-b.release:
			case <-ctx.Done():
				yield(nil, ctx.Err())
				return
			}
		}
		if b.err != nil {
			yield(nil, b.err)
			return
		}
		yield(&model.LLMResponse{Content: text("done"), TurnComplete: true}, nil)
	}
}

func TestMoveWorkerToService(t *testing.T) {
	c, _ := serveWorkers(t, time.Hour, text("ok"))
	ctx := context.Background()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	addWorker(t, dir, "local", "---\nschedule: daily at 6 AM\n---\nCheck http://localhost:3000.\n")

	t.Run("unknown worker returns error", func(t *testing.T) {
		_, err := c.MoveWorkerToService(ctx, connect.NewRequest(&pb.MoveWorkerToServiceRequest{
			Workspace: dir,
			Name:      "nope",
		}))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	})

	t.Run("reports problems without force", func(t *testing.T) {
		res, err := c.MoveWorkerToService(ctx, connect.NewRequest(&pb.MoveWorkerToServiceRequest{
			Workspace: dir,
			Name:      "local",
			Force:     false,
		}))
		require.NoError(t, err)
		assert.False(t, res.Msg.Moved)
		assert.NotEmpty(t, res.Msg.Problems)
	})

	t.Run("moves with force", func(t *testing.T) {
		res, err := c.MoveWorkerToService(ctx, connect.NewRequest(&pb.MoveWorkerToServiceRequest{
			Workspace: dir,
			Name:      "local",
			Force:     true,
		}))
		require.NoError(t, err)
		assert.True(t, res.Msg.Moved)
		require.NotNil(t, res.Msg.Worker)
		assert.Equal(t, "service", res.Msg.Worker.RunsOn)
	})
}

func TestWorkerLiveRunConflictsAndWatchCancel(t *testing.T) {
	llm := &blockingLLM{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	c, _ := serveSchedulerWith(t, time.Hour, false, llm)
	ctx := context.Background()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	addWorker(t, dir, "slow", "---\nschedule: daily at 6 AM\n---\nWait.\n")

	list, err := c.ListWorkers(ctx, connect.NewRequest(&pb.ListWorkersRequest{Workspace: dir}))
	require.NoError(t, err)
	_, err = c.EnableWorker(ctx, connect.NewRequest(&pb.EnableWorkerRequest{
		Workspace: dir,
		Name:      "slow",
		Hash:      list.Msg.Workers[0].Hash,
	}))
	require.NoError(t, err)

	started, err := c.RunWorker(ctx, connect.NewRequest(&pb.RunWorkerRequest{Workspace: dir, Name: "slow"}))
	require.NoError(t, err)
	<-llm.started

	_, err = c.DeleteWorker(ctx, connect.NewRequest(&pb.DeleteWorkerRequest{Workspace: dir, Name: "slow"}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = c.ForgetWorkspaceWorkers(ctx, connect.NewRequest(&pb.ForgetWorkspaceWorkersRequest{Workspace: dir}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	wctx, cancel := context.WithCancel(ctx)
	stream, err := c.WatchWorkerRun(wctx, connect.NewRequest(&pb.WatchWorkerRunRequest{RunId: started.Msg.Run.Id}))
	require.NoError(t, err)
	time.AfterFunc(30*time.Millisecond, cancel)
	for stream.Receive() {
	}
	_ = stream.Close()

	close(llm.release)
	require.Eventually(t, func() bool {
		got, err := c.GetWorkerRun(ctx, connect.NewRequest(&pb.GetWorkerRunRequest{RunId: started.Msg.Run.Id}))
		return err == nil && got.Msg.Run.Status != pb.RunStatus_RUN_STATUS_RUNNING
	}, 5*time.Second, 20*time.Millisecond)
}

func TestRewriteWorkerModelError(t *testing.T) {
	llm := &blockingLLM{err: errors.New("model offline")}
	c, _ := serveSchedulerWith(t, time.Hour, false, llm)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	res, err := c.RewriteWorker(context.Background(), connect.NewRequest(&pb.RewriteWorkerRequest{
		Workspace: dir,
		Worker:    &pb.WorkerDefinition{Name: "deps", Prompt: "Check deps."},
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, res.Msg.Problem)
}

func TestListAllWorkersProblemAndForgetErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	storeDir := t.TempDir()
	store, err := workers.OpenStore(filepath.Join(storeDir, "workers.json"))
	require.NoError(t, err)
	tmpDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	badFile := filepath.Join(tmpDir, "not-a-dir")
	require.NoError(t, os.WriteFile(badFile, []byte("x"), 0o600))
	require.NoError(t, store.Enable(badFile, &workers.Worker{Name: "w1", Hash: "sha256:abc"}, "sha256:abc"))

	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{Model: &blockingLLM{}, Workers: store})
	}, WithScheduler(SchedulerConfig{
		Store:         store,
		Runs:          workers.OpenRunLog(filepath.Join(t.TempDir(), "runs")),
		MaxConcurrent: 1,
		Rescan:        time.Hour,
	}))
	t.Cleanup(func() { s.Close() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	c := pb.NewWorkerServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()

	all, err := c.ListAllWorkers(ctx, connect.NewRequest(&pb.ListAllWorkersRequest{}))
	require.NoError(t, err)
	idx := slices.IndexFunc(all.Msg.Workspaces, func(g *pb.WorkspaceWorkers) bool {
		return g.Workspace == badFile
	})
	require.NotEqual(t, -1, idx)
	assert.NotEmpty(t, all.Msg.Workspaces[idx].Problem)

	require.NoError(t, os.Chmod(storeDir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(storeDir, 0o700) })
	_, err = c.ForgetWorkspaceWorkers(ctx, connect.NewRequest(&pb.ForgetWorkspaceWorkersRequest{Workspace: badFile}))
	assert.Error(t, err)
}
