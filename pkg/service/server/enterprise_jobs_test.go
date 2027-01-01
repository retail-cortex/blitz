// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertServiceJobsRequireConnection(t *testing.T, c pb.ConfigServiceClient, plans string) {
	t.Helper()
	ctx := context.Background()
	sampleArtifacts := "urn:blitz:artifacts:" + strings.Repeat("9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b:", 2) + "9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b"
	for _, call := range []func() error{
		func() error {
			return unary(c.GetServiceJob, &pb.GetServiceJobRequest{Workspace: plans, Name: "digest"})
		},
		func() error { return unary(c.RunServiceJob, &pb.RunServiceJobRequest{JobId: "j1"}) },
		func() error { return unary(c.SetServiceJobEnabled, &pb.SetServiceJobEnabledRequest{JobId: "j1"}) },
		func() error { return unary(c.ListServiceJobs, &pb.ListServiceJobsRequest{}) },
		func() error { return unary(c.GetOrgUsage, &pb.GetOrgUsageRequest{}) },
		func() error { return unary(c.ListServiceApprovals, &pb.ListServiceApprovalsRequest{}) },
		func() error { return unary(c.AnswerServiceRun, &pb.AnswerServiceRunRequest{RunId: "r"}) },
		func() error {
			return unary(c.ListServiceRunFiles, &pb.ListServiceRunFilesRequest{Artifacts: sampleArtifacts})
		},
		func() error {
			return unary(c.SaveServiceRunFile, &pb.SaveServiceRunFileRequest{Urn: sampleArtifacts + "/a.txt"})
		},
	} {
		assert.Equal(t, "NOT_CONNECTED", reason(t, call()))
	}
	notYet, err := c.WatchServiceRuns(ctx, connect.NewRequest(&pb.WatchServiceRunsRequest{}))
	require.NoError(t, err)
	assert.False(t, notYet.Receive())
	assert.Equal(t, "NOT_CONNECTED", reason(t, notYet.Err()))
}

func assertServiceRunFilesAndDownloads(t *testing.T, c pb.ConfigServiceClient, home, ws, job, set string) string {
	t.Helper()
	ctx := context.Background()
	files, err := c.ListServiceRunFiles(ctx, connect.NewRequest(&pb.ListServiceRunFilesRequest{Artifacts: set}))
	require.NoError(t, err)
	require.Len(t, files.Msg.Files, 2, "never a name that isn't one")
	fileURN := files.Msg.Files[1].Urn
	assert.Equal(t, "out/sales by week.csv", files.Msg.Files[1].Path)

	for range 2 {
		_, err = c.SaveServiceRunFile(ctx, connect.NewRequest(&pb.SaveServiceRunFileRequest{Urn: fileURN}))
		require.NoError(t, err)
	}
	data, err := os.ReadFile(filepath.Join(home, "Downloads", "sales by week (2).csv"))
	require.NoError(t, err)
	assert.Equal(t, "w,s\n", string(data))

	// Larger than a run's file may be: never saved cut off (EN-42a).
	maxSave = 3
	_, err = c.SaveServiceRunFile(ctx, connect.NewRequest(&pb.SaveServiceRunFileRequest{Urn: fileURN}))
	maxSave = 100 << 20
	assert.Equal(t, "UPLOAD_TOO_LARGE", reason(t, err))
	assert.NoFileExists(t, filepath.Join(home, "Downloads", "sales by week (3).csv"), "nothing left half-saved")

	// Nowhere to save it: Downloads is a file.
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	newHome, _ := os.UserHomeDir()
	require.NoError(t, os.WriteFile(filepath.Join(newHome, "Downloads"), nil, 0o600))
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(unary(c.SaveServiceRunFile, &pb.SaveServiceRunFileRequest{Urn: fileURN})))
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	for name, call := range map[string]func() error{
		"a file's name for its run's files": func() error { return unary(c.ListServiceRunFiles, &pb.ListServiceRunFilesRequest{Artifacts: fileURN}) },
		"a run's files' name for a file":    func() error { return unary(c.SaveServiceRunFile, &pb.SaveServiceRunFileRequest{Urn: set}) },
		"not a name":                        func() error { return unary(c.SaveServiceRunFile, &pb.SaveServiceRunFileRequest{Urn: "x"}) },
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(call()))
		})
	}
	assert.Equal(t, "NOT_FOUND", reason(t, unary(c.SaveServiceRunFile, &pb.SaveServiceRunFileRequest{Urn: set + "/gone.txt"})))
	assert.Error(t, unary(c.ListServiceRunFiles, &pb.ListServiceRunFilesRequest{Artifacts: "urn:blitz:artifacts:" + ws + ":" + job + ":" + ws}))
	return fileURN
}

func assertWatchServiceRunsStream(t *testing.T, fx enterpriseFixture, plans, job, run string) {
	t.Helper()
	ctx := context.Background()
	fx.org.Mu.Lock()
	fx.org.Going = []enterprisetest.GoingRun{
		{ServiceRun: enterprisetest.ServiceRun{ID: run, Status: "running"}, Job: job, JobName: "digest", Workspace: "plans"},
		{ServiceRun: enterprisetest.ServiceRun{ID: "odd"}, Workspace: "../x"},
	}
	fx.org.Mu.Unlock()

	wctx, stopWatch := context.WithCancel(ctx)
	watch, err := fx.c.WatchServiceRuns(wctx, connect.NewRequest(&pb.WatchServiceRunsRequest{}))
	require.NoError(t, err)
	require.True(t, watch.Receive(), watch.Err())
	require.Len(t, watch.Msg().Runs, 1, "never a handle that isn't one")
	assert.Equal(t, plans, watch.Msg().Runs[0].Dir)
	assert.Equal(t, "digest", watch.Msg().Runs[0].JobName)
	assert.Nil(t, watch.Msg().Change)
	assert.True(t, watch.Msg().Listed)

	fx.org.RunChanges <- enterprisetest.RunChange{Run: "x", Workspace: "../x", Status: "running"}
	fx.org.RunChanges <- enterprisetest.RunChange{Run: run, Job: job, Workspace: "plans", Status: "succeeded"}
	require.True(t, watch.Receive(), watch.Err())
	require.NotNil(t, watch.Msg().Change, "the odd one isn't sent")
	assert.Equal(t, job, watch.Msg().Change.JobId)

	defer func(d time.Duration) { watchRunsRetry = d }(watchRunsRetry)
	watchRunsRetry = 20 * time.Millisecond
	fx.org.EndRunStreams <- struct{}{}
	require.True(t, watch.Receive(), watch.Err())
	assert.Nil(t, watch.Msg().Change, "the list again")
	assert.Len(t, watch.Msg().Runs, 1)

	fx.org.Mu.Lock()
	fx.org.JobsRefused = true
	fx.org.Mu.Unlock()
	fx.org.EndRunStreams <- struct{}{}
	for watch.Receive() {
	}
	assert.Equal(t, "FEATURE_OFF", reason(t, watch.Err()))
	fx.org.Mu.Lock()
	fx.org.JobsRefused = false
	fx.org.Mu.Unlock()
	stopWatch()
	_ = watch.Close()
}

func assertServiceJobsUsageApprovalsAndRefusal(t *testing.T, fx enterpriseFixture, home, plans, job, run, fileURN string) {
	t.Helper()
	ctx := context.Background()
	fx.org.Mu.Lock()
	fx.org.Waiting = []enterprisetest.GoingRun{{
		ServiceRun: enterprisetest.ServiceRun{ID: run, Status: "paused", Pending: map[string]string{"tool": "run_shell_command", "kind": "shell", "detail": "make deploy"}},
		Job:        job,
		JobName:    "digest",
		Workspace:  "plans",
	}}
	fx.org.Usage = map[string]any{
		"today":       map[string]any{"claude": map[string]any{"requests": 3, "input_tokens": 1200, "output_tokens": 300, "cost_usd": 0.05}, "gemini": map[string]any{"requests": 9, "cost_usd": 0.20}},
		"month":       map[string]any{"claude": map[string]any{"requests": 30, "cost_usd": 1.5}},
		"limits":      []any{map[string]any{"scope_kind": "person", "period": "day", "unit": "usd", "amount_usd": 5.0, "used": map[string]any{"cost_usd": 0.25}, "resets": "2026-11-03T00:00:00Z"}},
		"rate_limits": []any{map[string]any{"model": "claude", "person_rpm": 10}},
		"prompt_logs": true,
	}
	fx.org.Mu.Unlock()

	usage, err := fx.c.GetOrgUsage(ctx, connect.NewRequest(&pb.GetOrgUsageRequest{}))
	require.NoError(t, err)
	require.Len(t, usage.Msg.Today, 2)
	assert.Equal(t, "gemini", usage.Msg.Today[0].Model, "the costliest first")
	require.Len(t, usage.Msg.Limits, 1)
	assert.InDelta(t, 0.25, usage.Msg.Limits[0].Used.CostUsd, 1e-9)
	assert.Equal(t, int32(10), usage.Msg.RateLimits[0].PersonRpm)
	assert.True(t, usage.Msg.PromptLogs)

	jobs, err := fx.c.ListServiceJobs(ctx, connect.NewRequest(&pb.ListServiceJobsRequest{}))
	require.NoError(t, err)
	require.Len(t, jobs.Msg.Jobs, 3)
	assert.Equal(t, plans, jobs.Msg.Jobs[0].Dir)
	assert.True(t, jobs.Msg.Jobs[2].Organization, "the organization's own (EN-45)")
	assert.Empty(t, jobs.Msg.Jobs[2].Dir)
	assert.Equal(t, "The week's orders", jobs.Msg.Jobs[2].Description)

	waiting, err := fx.c.ListServiceApprovals(ctx, connect.NewRequest(&pb.ListServiceApprovalsRequest{}))
	require.NoError(t, err)
	require.Len(t, waiting.Msg.Runs, 1)
	assert.Equal(t, "make deploy", waiting.Msg.Runs[0].Run.Pending.Detail)
	assert.Equal(t, plans, waiting.Msg.Runs[0].Dir)
	answered, err := fx.c.AnswerServiceRun(ctx, connect.NewRequest(&pb.AnswerServiceRunRequest{RunId: run, Approve: true, Note: "Go ahead."}))
	require.NoError(t, err)
	assert.Equal(t, "running", answered.Msg.Run.Status)
	fx.org.Mu.Lock()
	assert.Equal(t, map[string]any{"approve": true, "note": "Go ahead."}, fx.org.Answers[run])
	fx.org.Mu.Unlock()
	assert.Equal(t, "ANSWERED", reason(t, unary(fx.c.AnswerServiceRun, &pb.AnswerServiceRunRequest{RunId: run, Approve: false})))

	require.NoError(t, os.RemoveAll(filepath.Join(home, "Downloads")))
	require.NoError(t, os.WriteFile(filepath.Join(home, "Downloads"), nil, 0o600))
	assert.Equal(t, "INTERNAL", reason(t, unary(fx.c.SaveServiceRunFile, &pb.SaveServiceRunFileRequest{Urn: fileURN})))

	fx.org.Mu.Lock()
	fx.org.JobsRefused = true
	fx.org.Mu.Unlock()
	assert.Equal(t, "FEATURE_OFF", reason(t, unary(fx.c.GetServiceJob, &pb.GetServiceJobRequest{Workspace: plans, Name: "digest"})))
	assert.Equal(t, "FEATURE_OFF", reason(t, unary(fx.c.ListServiceApprovals, &pb.ListServiceApprovalsRequest{})))
	assert.Equal(t, "FEATURE_OFF", reason(t, unary(fx.c.ListServiceJobs, &pb.ListServiceJobsRequest{})))
	assert.Equal(t, "FEATURE_OFF", reason(t, unary(fx.c.AnswerServiceRun, &pb.AnswerServiceRunRequest{RunId: run})))
	refused, err := fx.c.WatchServiceRuns(ctx, connect.NewRequest(&pb.WatchServiceRunsRequest{}))
	require.NoError(t, err)
	assert.False(t, refused.Receive())
	assert.Equal(t, "FEATURE_OFF", reason(t, refused.Err()))
}

// A job in an organization workspace with runs_on: service shows the
// service's runs of it (EN-42): found by the clone's folder and the job's
// name, run now, switched off, and a run's files listed and saved in
// Downloads, a second copy beside the first.
func TestServiceJobs(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	ctx := context.Background()
	home, _ := os.UserHomeDir()
	plans := filepath.Join(home, "Blitz", "Acme Assist", "plans")

	assertServiceJobsRequireConnection(t, fx.c, plans)
	_, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL}))
	require.NoError(t, err)
	assert.Equal(t, "NOT_SIGNED_IN", reason(t, unary(fx.c.GetServiceJob, &pb.GetServiceJobRequest{Workspace: plans, Name: "digest"})))
	enterpriseDeviceSignIn(t, fx.c)

	const (
		ws  = "9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b"
		job = "51aa7e10-0b6c-4c2a-8d1e-2f3a4b5c6d7e"
		run = "e8030f9a-7b1c-4d2e-a3f4-5b6c7d8e9f01"
	)
	set := "urn:blitz:artifacts:" + ws + ":" + job + ":" + run
	fx.org.Mu.Lock()
	fx.org.ServiceJobs = []enterprisetest.ServiceJob{
		{ID: job, URN: "urn:blitz:jobs:" + job, Workspace: "plans", Name: "digest", Schedule: "Daily at 6 AM", Enabled: true},
		{ID: "other", Workspace: "q4", Name: "digest"},
		{ID: "oj1", Workspace: "organization", Name: "weekly", Description: "The week's orders", Organization: true},
	}
	fx.org.ServiceRuns = map[string][]enterprisetest.ServiceRun{job: {{ID: run, Status: "succeeded", Trigger: "schedule", Branch: "blitz/jobs/digest/" + run, Artifacts: set, Output: "Done."}}}
	fx.org.Files = map[string][]enterprisetest.File{set: {
		{URN: set + "/events.jsonl", Title: "events.jsonl", Size: 10},
		{URN: set + "/out/sales%20by%20week.csv", Title: "out/sales by week.csv", MediaType: "text/csv", Size: 4},
		{URN: "not a name", Title: "odd"},
	}}
	fx.org.Contents = map[string]string{set + "/out/sales%20by%20week.csv": "w,s\n"}
	fx.org.Mu.Unlock()

	got, err := fx.c.GetServiceJob(ctx, connect.NewRequest(&pb.GetServiceJobRequest{Workspace: plans, Name: "digest"}))
	require.NoError(t, err)
	require.True(t, got.Msg.Found)
	assert.Equal(t, job, got.Msg.Job.Id)
	require.Len(t, got.Msg.Runs, 1)
	assert.Equal(t, "blitz/jobs/digest/"+run, got.Msg.Runs[0].Branch)
	assert.Equal(t, set, got.Msg.Runs[0].Artifacts)

	got, err = fx.c.GetServiceJob(ctx, connect.NewRequest(&pb.GetServiceJobRequest{Workspace: plans, Name: "tidy"}))
	require.NoError(t, err)
	assert.False(t, got.Msg.Found, "not read from main yet")
	assert.Equal(t, "NOT_ORG_WORKSPACE", reason(t, unary(fx.c.GetServiceJob, &pb.GetServiceJobRequest{Workspace: t.TempDir(), Name: "digest"})))

	started, err := fx.c.RunServiceJob(ctx, connect.NewRequest(&pb.RunServiceJobRequest{JobId: job}))
	require.NoError(t, err)
	assert.Equal(t, "running", started.Msg.Run.Status)
	assert.Error(t, unary(fx.c.RunServiceJob, &pb.RunServiceJobRequest{JobId: "nope"}))
	require.NoError(t, unary(fx.c.SetServiceJobEnabled, &pb.SetServiceJobEnabledRequest{JobId: job, Enabled: false}))
	assert.Error(t, unary(fx.c.SetServiceJobEnabled, &pb.SetServiceJobEnabledRequest{JobId: "nope"}))

	fileURN := assertServiceRunFilesAndDownloads(t, fx.c, home, ws, job, set)
	assertWatchServiceRunsStream(t, fx, plans, job, run)
	assertServiceJobsUsageApprovalsAndRefusal(t, fx, home, plans, job, run, fileURN)
}
