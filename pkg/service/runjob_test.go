// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package service

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/enterprise"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	"github.com/retail-cortex/blitz/pkg/urn"
)

func TestJobFromEnv(t *testing.T) {
	full := map[string]string{
		envService: "https://blitz.acme.com", envRun: "r1", envSecret: "s",
		envClone: "https://blitz.acme.com/git/plans.git", envJob: "digest", envDeadline: "2026-11-02T10:00:00Z",
	}
	with := func(k, v string) func(string) string {
		return func(name string) string {
			if name == k {
				return v
			}
			return full[name]
		}
	}
	j, err := JobFromEnv(with("", ""))
	require.NoError(t, err)
	assert.Equal(t, Job{
		Service: "https://blitz.acme.com", Run: "r1", Secret: "s",
		CloneURL: "https://blitz.acme.com/git/plans.git", Name: "digest",
		Deadline: time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC),
	}, j)
	for name, c := range map[string]struct{ k, v, err string }{
		"no secret":      {envSecret, "", envSecret + " unset"},
		"a path":         {envJob, "../x", "isn't a job's name"},
		"a bad deadline": {envDeadline, "soon", "isn't a time"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := JobFromEnv(with(c.k, c.v))
			assert.ErrorContains(t, err, c.err)
		})
	}
	_, err = JobFromEnv(with(envDeadline, ""))
	assert.NoError(t, err, "no deadline")

	const (
		ws  = "9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b"
		job = "51aa7e10-0b6c-4c2a-8d1e-2f3a4b5c6d7e"
		run = "e8030f9a-7b1c-4d2e-a3f4-5b6c7d8e9f01"
		ana = "7c1e0d2a-3b4c-4d5e-8f6a-7b8c9d0e1f2a"
	)
	full[envRun], full[envRunAs], full[envArtifacts] = run, ana, "urn:blitz:artifacts:"+ws+":"+job+":"+run
	full[envResume], full[envAnswer], full[envNote], full[envRequest] = "s-1", "deny", "Not today.", `{"tool":"run_shell_command","detail":"make deploy"}`
	j, err = JobFromEnv(with("", ""))
	require.NoError(t, err)
	assert.Equal(t, ana, j.RunAs)
	assert.Equal(t, "s-1", j.Resume)
	assert.Equal(t, "make deploy", j.Request.Detail)
	assert.Contains(t, resumePrompt(j), "denied your request (run_shell_command: make deploy). They said: \"Not today.\"")
	assert.Equal(t, []string{ws, job, run}, j.Artifacts.IDs)
	for name, c := range map[string]struct{ k, v, err string }{
		"not a person's ID":            {envRunAs, "ana", "isn't a person's ID"},
		"not a name":                   {envArtifacts, "artifacts", "isn't this run's artifacts"},
		"another run's":                {envArtifacts, "urn:blitz:artifacts:" + ws + ":" + job + ":" + job, "isn't this run's artifacts"},
		"a job's, not a run's":         {envArtifacts, "urn:blitz:artifacts:" + ws + ":" + job, "isn't this run's artifacts"},
		"an answer of neither":         {envAnswer, "maybe", "approve or deny"},
		"resumed by a service too old": {envArtifacts, "", "too old to resume"},
		"no request answered":          {envRequest, "{}", "isn't the request answered"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := JobFromEnv(with(c.k, c.v))
			assert.ErrorContains(t, err, c.err)
		})
	}
}

type jobTestFixture struct {
	t *testing.T
	s *enterprisetest.Service
}

func newJobTestFixture(t *testing.T, workers map[string]string) *jobTestFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	p := enterprisetest.NewProvider(t)
	s := enterprisetest.NewService(t, p.URL)
	s.AddWorkspace(t, "plans", "Plans", "owner")
	oldMax := maxRunFiles
	t.Cleanup(func() { maxRunFiles = oldMax })
	maxRunFiles, s.MaxRunFiles = 30, 30

	f := &jobTestFixture{t: t, s: s}
	work := t.TempDir()
	f.git(work, "clone", "--quiet", s.Repo("plans"), ".")
	for name, spec := range workers {
		require.NoError(t, os.MkdirAll(filepath.Join(work, ".agents", "workers", name), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(work, ".agents", "workers", name, "WORKER.md"), []byte(spec), 0o644))
	}
	f.git(work, "add", "-A")
	f.git(work, "commit", "--quiet", "-m", "Jobs")
	f.git(work, "push", "--quiet", "origin", "HEAD:main")
	return f
}

func (f *jobTestFixture) git(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Ana", "-c", "user.email=ana@acme.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(f.t, err, "%s", out)
	return string(out)
}

func (f *jobTestFixture) job(run, name string) Job {
	f.s.Mu.Lock()
	f.s.Runs[run] = "secret-" + run
	f.s.Mu.Unlock()
	return Job{
		Service: f.s.URL, Run: run, Secret: "secret-" + run,
		CloneURL: f.s.URL + "/git/plans.git", Name: name, Deadline: time.Now().Add(time.Minute),
	}
}

func (f *jobTestFixture) ended(run string) map[string]any {
	f.s.Mu.Lock()
	defer f.s.Mu.Unlock()
	return f.s.Ends[run]
}

func (f *jobTestFixture) openMock(change bool) func(context.Context, *config.Config, engine.Options) (*engine.Workspace, error) {
	return func(ctx context.Context, cfg *config.Config, o engine.Options) (*engine.Workspace, error) {
		assert.Equal(f.t, f.s.URL, cfg.Enterprise.URL, "the organization's models")
		assert.True(f.t, o.TrustProject)
		cfg.Session.StorageDir = f.t.TempDir()
		if change {
			require.NoError(f.t, os.WriteFile(filepath.Join(cfg.Tools.WorkspaceDir, "digest.md"), []byte("# Digest\n\n"+cfg.Tools.WorkspaceDir+"\n"), 0o644))
			out := cfg.Sandbox.AllowedPaths[len(cfg.Sandbox.AllowedPaths)-1]
			assert.Contains(f.t, o.AppendSystemPrompt, out)
			require.NoError(f.t, os.MkdirAll(filepath.Join(out, "charts"), 0o700))
			require.NoError(f.t, os.WriteFile(filepath.Join(out, "charts", "sales by week.csv"), []byte("week,sales\n"), 0o644))
		}
		o.Model = runtime.NewMockLLM("m", genai.NewContentFromText("The digest is written.", genai.RoleModel))
		return engine.Open(ctx, cfg, o)
	}
}

func (f *jobTestFixture) opener(responses ...*genai.Content) func(context.Context, *config.Config, engine.Options) (*engine.Workspace, error) {
	return func(ctx context.Context, cfg *config.Config, o engine.Options) (*engine.Workspace, error) {
		o.Model = runtime.NewMockLLM("m", responses...)
		return engine.Open(ctx, cfg, o)
	}
}

func standardJobWorkers() map[string]string {
	return map[string]string{
		"digest": "---\nschedule: Daily at 6 AM\nruns_on: service\n---\nWrite the digest.\n",
		"odd":    "---\nschedule: Daily at 6 AM\nruns_on: moon\n---\nOdd.\n",
	}
}

// A job's run clones its workspace through the service, pushes what it changed
// to its own branch, merges it to main, keeps out/ and events.jsonl, or skips
// pushing when nothing changed (spec_009_jobs JB-10, JB-11, JB-30).
func TestRunJobChangesAndNoChanges(t *testing.T) {
	f := newJobTestFixture(t, standardJobWorkers())
	ctx := context.Background()

	t.Run("a run that changes things", func(t *testing.T) {
		const (
			ws  = "9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b"
			id  = "51aa7e10-0b6c-4c2a-8d1e-2f3a4b5c6d7e"
			run = "e8030f9a-7b1c-4d2e-a3f4-5b6c7d8e9f01"
			ana = "7c1e0d2a-3b4c-4d5e-8f6a-7b8c9d0e1f2a"
		)
		j := f.job(run, "digest")
		j.RunAs = ana
		var err error
		j.Artifacts, err = urn.New(urn.Artifacts, ws, id, run)
		require.NoError(t, err)
		root := t.TempDir()
		require.NoError(t, RunJob(ctx, j, JobOptions{Config: t.TempDir(), Open: f.openMock(true), Root: root}))
		assert.DirExists(t, filepath.Join(root, "jobs", ana, id, run, "workspace"), "its own folder, by IDs")
		f.s.Mu.Lock()
		end, kept := f.s.Ends[run], f.s.Kept[run]
		f.s.Mu.Unlock()
		assert.Equal(t, "succeeded", end["status"])
		assert.Equal(t, "The digest is written.", end["output"])
		branch := "blitz/jobs/digest/" + run
		assert.Equal(t, branch, end["branch"], "its own branch")
		assert.Contains(t, f.git(f.s.Repo("plans"), "show", branch+":digest.md"), "# Digest")
		assert.Contains(t, f.git(f.s.Repo("plans"), "log", "-1", "--format=%s", branch), "digest: run "+run)
		assert.NotContains(t, f.git(f.s.Repo("plans"), "ls-tree", "-r", "--name-only", branch), "sales by week.csv", "out/ isn't the workspace's")
		assert.Equal(t, true, end["merged"], "on main too, as the job doesn't say otherwise")
		assert.Equal(t, f.git(f.s.Repo("plans"), "show", branch+":digest.md"), f.git(f.s.Repo("plans"), "show", "main:digest.md"))

		require.Contains(t, kept, "out/charts/sales by week.csv")
		assert.Equal(t, "week,sales\n", kept["out/charts/sales by week.csv"].Body)
		assert.Equal(t, "text/csv; charset=utf-8", kept["out/charts/sales by week.csv"].MediaType)
		require.Contains(t, kept, "events.jsonl")
		assert.Contains(t, kept["events.jsonl"].Body, "The digest is written.")
	})

	t.Run("a run that changes nothing", func(t *testing.T) {
		require.NoError(t, RunJob(ctx, f.job("r9", "digest"), JobOptions{Config: t.TempDir(), Open: f.openMock(false)}))
		f.s.Mu.Lock()
		defer f.s.Mu.Unlock()
		assert.Nil(t, f.s.Ends["r9"]["branch"], "no branch")
		assert.Contains(t, f.s.Kept["r9"], "events.jsonl")
	})
}

// Artifact limits, unreadable files, and service artifact refusals still let the run succeed (JB-30).
func TestRunJobArtifacts(t *testing.T) {
	f := newJobTestFixture(t, standardJobWorkers())
	ctx := context.Background()

	t.Run("more files than a run keeps, and one it can't read", func(t *testing.T) {
		crowd := func(ctx context.Context, cfg *config.Config, o engine.Options) (*engine.Workspace, error) {
			out := cfg.Sandbox.AllowedPaths[len(cfg.Sandbox.AllowedPaths)-1]
			for i := range maxRunFiles {
				require.NoError(t, os.WriteFile(filepath.Join(out, fmt.Sprintf("f%04d.txt", i)), nil, 0o600))
			}
			require.NoError(t, os.WriteFile(filepath.Join(out, "a-secret.txt"), []byte("x"), 0o000))
			return f.openMock(false)(ctx, cfg, o)
		}
		require.NoError(t, RunJob(ctx, f.job("r11", "digest"), JobOptions{Config: t.TempDir(), Open: crowd}), "its run still succeeds")
		f.s.Mu.Lock()
		defer f.s.Mu.Unlock()
		note, _ := f.s.Ends["r11"]["note"].(string)
		assert.Regexp(t, `more than \d+ files in out/ \(a run keeps 30, its log and session among them\)`, note)
		assert.Contains(t, note, "permission denied")
		assert.NotContains(t, note, "too_many", "never more than the service keeps")
		assert.NotContains(t, note, "session/", "its session kept")
		assert.LessOrEqual(t, len(f.s.Kept["r11"]), maxRunFiles, "never more than the service keeps")
		assert.Contains(t, f.s.Kept["r11"], "events.jsonl", "its log still kept")
	})

	t.Run("a service that keeps no files", func(t *testing.T) {
		f.s.Mu.Lock()
		f.s.KeepRefused = true
		f.s.Mu.Unlock()
		defer func() { f.s.Mu.Lock(); f.s.KeepRefused = false; f.s.Mu.Unlock() }()
		require.NoError(t, RunJob(ctx, f.job("r10", "digest"), JobOptions{Config: t.TempDir(), Open: f.openMock(true)}), "its run still succeeds")
		f.s.Mu.Lock()
		defer f.s.Mu.Unlock()
		assert.Contains(t, f.s.Ends["r10"]["note"], "some of its files weren't kept")
	})
}

// RunJob reports failures to the service and returns clear errors across failure modes.
func TestRunJobErrors(t *testing.T) {
	f := newJobTestFixture(t, standardJobWorkers())
	ctx := context.Background()

	t.Run("a job gone from main", func(t *testing.T) {
		err := RunJob(ctx, f.job("r2", "gone"), JobOptions{Config: t.TempDir(), Open: f.openMock(false)})
		assert.ErrorContains(t, err, `has no job "gone"`)
		assert.Equal(t, "failed", f.ended("r2")["status"])
	})
	t.Run("a workspace it can't clone with default Open", func(t *testing.T) {
		j := f.job("r3", "digest")
		j.CloneURL = f.s.URL + "/git/nowhere.git"
		assert.ErrorContains(t, RunJob(ctx, j, JobOptions{Config: t.TempDir()}), "cloning the workspace")
	})
	t.Run("a job that doesn't read", func(t *testing.T) {
		assert.ErrorContains(t, RunJob(ctx, f.job("r5", "odd"), JobOptions{Config: t.TempDir(), Open: f.openMock(false)}), `runs_on "moon"`)
		assert.Equal(t, "failed", f.ended("r5")["status"])
	})
	t.Run("a panic", func(t *testing.T) {
		boom := func(context.Context, *config.Config, engine.Options) (*engine.Workspace, error) { panic("nil map") }
		err := RunJob(ctx, f.job("r13", "digest"), JobOptions{Config: t.TempDir(), Open: boom})
		require.ErrorContains(t, err, "nil map")
		assert.Equal(t, "failed", f.ended("r13")["status"], "told at once, not at the deadline")
	})
	t.Run("a workspace that doesn't open", func(t *testing.T) {
		broken := func(context.Context, *config.Config, engine.Options) (*engine.Workspace, error) {
			return nil, os.ErrPermission
		}
		assert.ErrorContains(t, RunJob(ctx, f.job("r6", "digest"), JobOptions{Config: t.TempDir(), Open: broken}), "opening the workspace")
	})
	t.Run("a folder it can't use", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		assert.ErrorContains(t, RunJob(ctx, f.job("r7", "digest"), JobOptions{Config: t.TempDir(), Open: f.openMock(false), Root: filepath.Join(file, "root")}), "a folder to clone into")
	})
	t.Run("a secret the service doesn't know", func(t *testing.T) {
		j := f.job("r4", "digest")
		j.Secret = "wrong"
		assert.ErrorContains(t, RunJob(ctx, j, JobOptions{Config: t.TempDir(), Open: f.openMock(false)}), "telling the organization's service")
	})
}

// Deadline enforcement and enterprise model registration during RunJob.
func TestRunJobTimeLimitAndModels(t *testing.T) {
	f := newJobTestFixture(t, standardJobWorkers())
	ctx := context.Background()

	t.Run("a run its time limit stops", func(t *testing.T) {
		j := f.job("r12", "digest")
		j.Deadline = time.Now().Add(2 * time.Second)
		slow := func(ctx context.Context, cfg *config.Config, o engine.Options) (*engine.Workspace, error) {
			o.Model = waiting{}
			return engine.Open(ctx, cfg, o)
		}
		err := RunJob(ctx, j, JobOptions{Config: t.TempDir(), Open: slow})
		assert.ErrorContains(t, err, "ran past its time limit")
		end := f.ended("r12")
		assert.Equal(t, "stopped", end["status"])
		assert.Equal(t, "it ran past its time limit", end["note"], "said why, not the engine's error")
	})

	t.Run("the organization's models, signed in as the run", func(t *testing.T) {
		built := errors.New("it never got there")
		real := func(ctx context.Context, cfg *config.Config, o engine.Options) (*engine.Workspace, error) {
			_, built = runtime.NewModel(ctx, cfg, "enterprise/default")
			return nil, os.ErrPermission
		}
		_ = RunJob(ctx, f.job("r16", "digest"), JobOptions{Config: t.TempDir(), Open: real})
		assert.NotContains(t, fmt.Sprint(built), "sign in", "a run has no keychain: its secret signs it in")
		assert.NotContains(t, fmt.Sprint(built), "never got there")
	})
}

// Branch retention (merge: never), protected main push failures, and rejected branch pushes.
func TestRunJobBranchesAndMerge(t *testing.T) {
	f := newJobTestFixture(t, standardJobWorkers())
	ctx := context.Background()

	t.Run("a job that keeps its changes on their branch", func(t *testing.T) {
		keep := t.TempDir()
		f.git(keep, "clone", "--quiet", f.s.Repo("plans"), ".")
		require.NoError(t, os.WriteFile(filepath.Join(keep, ".agents", "workers", "digest", "WORKER.md"),
			[]byte("---\nschedule: Daily at 6 AM\nruns_on: service\nmerge: never\n---\nWrite the digest.\n"), 0o644))
		f.git(keep, "commit", "--quiet", "-am", "Keep it on its branch")
		f.git(keep, "push", "--quiet", "origin", "HEAD:main")
		before := f.git(f.s.Repo("plans"), "rev-parse", "main")
		require.NoError(t, RunJob(ctx, f.job("r14", "digest"), JobOptions{Config: t.TempDir(), Open: f.openMock(true)}))
		end := f.ended("r14")
		assert.Nil(t, end["merged"])
		assert.Contains(t, end["merge_note"], "merge: never")
		assert.Equal(t, before, f.git(f.s.Repo("plans"), "rev-parse", "main"), "main as it was")
		f.git(keep, "revert", "--no-edit", "HEAD")
		f.git(keep, "push", "--quiet", "origin", "HEAD:main")
	})

	t.Run("main refused: kept on its branch, saying why", func(t *testing.T) {
		hook := filepath.Join(f.s.Repo("plans"), "hooks", "pre-receive")
		require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\nwhile read old new ref; do [ \"$ref\" = refs/heads/main ] && { echo main is protected >&2; exit 1; }; done; exit 0\n"), 0o755))
		defer os.Remove(hook)
		require.NoError(t, RunJob(ctx, f.job("r15", "digest"), JobOptions{Config: t.TempDir(), Open: f.openMock(true)}))
		end := f.ended("r15")
		assert.Equal(t, "succeeded", end["status"], "its work is on its branch")
		assert.Nil(t, end["merged"])
		assert.Contains(t, end["merge_note"], "pushing main")
	})

	t.Run("a push the service refuses", func(t *testing.T) {
		hook := filepath.Join(f.s.Repo("plans"), "hooks", "pre-receive")
		require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\necho no >&2\nexit 1\n"), 0o755))
		defer os.Remove(hook)
		err := RunJob(ctx, f.job("r8", "digest"), JobOptions{Config: t.TempDir(), Open: f.openMock(true)})
		assert.ErrorContains(t, err, "its changes weren't pushed")
		assert.Equal(t, "failed", f.ended("r8")["status"])
		assert.Equal(t, "The digest is written.", f.ended("r8")["output"], "its output kept")
	})
}

func pauseJobWorkers() map[string]string {
	return map[string]string{
		"release": "---\nschedule: Daily at 6 AM\nruns_on: service\n---\nWrite the release notes.\n",
		"careful": "---\nschedule: Daily at 6 AM\nruns_on: service\non_request: refuse\n---\nWrite the release notes.\n",
	}
}

func makePauseJob(t *testing.T, f *jobTestFixture, name string) (Job, string) {
	t.Helper()
	const (
		ws  = "9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b"
		id  = "51aa7e10-0b6c-4c2a-8d1e-2f3a4b5c6d7e"
		run = "e8030f9a-7b1c-4d2e-a3f4-5b6c7d8e9f01"
	)
	f.s.Mu.Lock()
	f.s.Runs[run] = "secret"
	f.s.Mu.Unlock()
	a, err := urn.New(urn.Artifacts, ws, id, run)
	require.NoError(t, err)
	return Job{
		Service: f.s.URL, Run: run, Secret: "secret", CloneURL: f.s.URL + "/git/plans.git",
		Name: name, Artifacts: a, Deadline: time.Now().Add(time.Minute),
	}, run
}

// A run that needs more than its job allows pauses (spec_053 EN-43): it
// says what it asks for, keeps its session, and ends; answered yes, the
// same run goes on in that session, allowed that request once; answered no,
// it resumes from its branch.
func TestRunJobPauseAndResume(t *testing.T) {
	f := newJobTestFixture(t, pauseJobWorkers())
	ctx := context.Background()
	create := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "create_file", Args: map[string]any{"path": "RELEASE.md", "content": "# 2.0\n"}}}}}

	crowded := func(ctx context.Context, cfg *config.Config, o engine.Options) (*engine.Workspace, error) {
		out := cfg.Sandbox.AllowedPaths[len(cfg.Sandbox.AllowedPaths)-1]
		for i := range maxRunFiles {
			require.NoError(t, os.WriteFile(filepath.Join(out, fmt.Sprintf("f%04d.txt", i)), nil, 0o600))
		}
		return f.opener(create, genai.NewContentFromText("Waiting.", genai.RoleModel))(ctx, cfg, o)
	}
	first, run := makePauseJob(t, f, "release")
	require.NoError(t, RunJob(ctx, first, JobOptions{Config: t.TempDir(), Root: t.TempDir(), Open: crowded}))
	f.s.Mu.Lock()
	end, kept := f.s.Ends[run], f.s.Kept[run]
	f.s.Mu.Unlock()
	require.Equal(t, "paused", end["status"])
	pending := end["pending"].(map[string]any)
	assert.Equal(t, "create_file", pending["tool"])
	session, _ := end["session"].(string)
	require.NotEmpty(t, session)
	var sessionFiles int
	for path := range kept {
		if strings.HasPrefix(path, "session/") {
			sessionFiles++
		}
	}
	assert.Positive(t, sessionFiles, "its session kept")
	assert.Len(t, kept, maxRunFiles, "out/ filled what was left")
	assert.Regexp(t, `the first \d+ were kept`, end["note"], "the files left out said")

	// Approved: the same run goes on in its session, allowed that once.
	resumed, _ := makePauseJob(t, f, "release")
	resumed.Resume, resumed.Answer, resumed.Note = session, "approve", "Ship it."
	resumed.Request = &enterprise.Request{Tool: "create_file", Kind: pending["kind"].(string), Detail: pending["detail"].(string)}
	require.NoError(t, RunJob(ctx, resumed, JobOptions{Config: t.TempDir(), Root: t.TempDir(), Open: f.opener(create, genai.NewContentFromText("Released.", genai.RoleModel))}))
	end = f.ended(run)
	assert.Equal(t, "succeeded", end["status"])
	assert.Equal(t, "Released.", end["output"])
	assert.Contains(t, f.git(f.s.Repo("plans"), "show", "blitz/jobs/release/"+run+":RELEASE.md"), "# 2.0")

	// Denied: it goes on from its own branch with prior changes intact.
	again, _ := makePauseJob(t, f, "release")
	again.Resume, again.Answer, again.Request = session, "deny", resumed.Request
	var sawRelease bool
	fromBranch := func(ctx context.Context, cfg *config.Config, o engine.Options) (*engine.Workspace, error) {
		_, err := os.Stat(filepath.Join(cfg.Tools.WorkspaceDir, "RELEASE.md"))
		sawRelease = err == nil
		return f.opener(genai.NewContentFromText("Done without it.", genai.RoleModel))(ctx, cfg, o)
	}
	require.NoError(t, RunJob(ctx, again, JobOptions{Config: t.TempDir(), Open: fromBranch}))
	assert.True(t, sawRelease, "its branch, with its changes so far")
}

// Lost session prevents resume; on_request: refuse does not pause.
func TestRunJobPauseEdgeCases(t *testing.T) {
	f := newJobTestFixture(t, pauseJobWorkers())
	ctx := context.Background()
	create := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "create_file", Args: map[string]any{"path": "RELEASE.md", "content": "# 2.0\n"}}}}}

	lost, _ := makePauseJob(t, f, "release")
	other, err := urn.New(urn.Artifacts, lost.Artifacts.IDs[0], lost.Artifacts.IDs[1], "00000000-0000-4000-8000-000000000000")
	require.NoError(t, err)
	lost.Artifacts, lost.Resume, lost.Answer = other, "s-missing", "approve"
	lost.Request = &enterprise.Request{Tool: "create_file", Detail: "RELEASE.md"}
	assert.ErrorContains(t, RunJob(ctx, lost, JobOptions{Config: t.TempDir(), Open: f.opener()}), "its session, to go on")

	careful, run := makePauseJob(t, f, "careful")
	require.NoError(t, RunJob(ctx, careful, JobOptions{Config: t.TempDir(), Open: f.opener(create, genai.NewContentFromText("Couldn't write it.", genai.RoleModel))}))
	assert.Equal(t, "succeeded", f.ended(run)["status"], "refused, not paused")
}

// waiting is a model that never answers: it waits until its call is
// cancelled, as one working on a long reply would.
type waiting struct{}

func (waiting) Name() string                     { return "waiting" }
func (waiting) Capabilities() model.Capabilities { return model.Capabilities{} }

func (waiting) GenerateContent(ctx context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		<-ctx.Done()
		yield(nil, ctx.Err())
	}
}
