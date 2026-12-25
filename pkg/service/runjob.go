// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
	"github.com/retail-cortex/blitz/pkg/enterprise"
)

// JobOptions are how RunJob runs.
type JobOptions struct {
	// Config is the configuration's directory ("" for the usual).
	Config string
	// Root is where runs' folders are made (a new temporary one when "",
	// removed after): each run's is jobs/<person>/<job>/<run>/, holding the
	// clone (workspace/) and what it leaves for people (out/).
	Root string
	// Git is the git program ("git").
	Git string
	// Open opens the clone's workspace (engine.Open, trusting it: it's the
	// organization's).
	Open func(ctx context.Context, cfg *config.Config, o engine.Options) (*engine.Workspace, error)
	// Client names the runner to the service.
	Client string
}

// RunJob runs one job's run (JB-10, JB-11): it clones the workspace
// through the service as the job's owner, runs the job unattended with
// the organization's models, pushes what it changed to its own branch,
// keeps what it left in out/ and its log as its artifacts, and tells the
// service how it ended. The error is why it couldn't, which the
// service has been told too when it could be.
func RunJob(ctx context.Context, j Job, o JobOptions) error {
	if !j.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, j.Deadline)
		defer cancel()
	}
	if o.Git == "" {
		o.Git = "git"
	}
	if o.Open == nil {
		o.Open = engine.Open
	}
	c := enterprise.NewRun(j.Service, j.Run, j.Secret, enterprise.Options{Client: o.Client})
	enterprise.Register(c) // the organization's models find it by the service's address
	run := &jobRun{j: j, o: o, c: c}
	end := run.safeRun(ctx)
	// The run's end is told even when its time is up.
	tell, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	if err := c.EndRun(tell, end); err != nil {
		return fmt.Errorf("telling the organization's service how the run ended (%s): %w", end.Status, err)
	}
	if end.Status != string(api.RunSucceeded) && end.Status != enterprise.RunPaused {
		return fmt.Errorf("the run %s: %s", end.Status, end.Note)
	}
	return nil
}

// safeRun is run, a panic in it a failed run the service hears of now,
// not when its deadline passes, with the stack in the runner's log.
func (r *jobRun) safeRun(ctx context.Context) (end enterprise.RunEnd) {
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(os.Stderr, "panic: %v\n%s", p, debug.Stack())
			end = failed("Blitz stopped with an error: %v", p)
		}
	}()
	return r.run(ctx)
}

type jobRun struct {
	j        Job
	o        JobOptions
	c        *enterprise.Client
	dir      string // the clone
	out      string // what it leaves for people
	log      string // its events, one JSON a line
	sessions string // its session's folder, kept with it while it waits
	mergeTo  string // where its WORKER.md says its changes go (jobspec.MergeMain or MergeNever)
}

// errPaused ends a run that asked for more than its job allows: it waits
// for its owner's answer (spec_053 EN-43).
var errPaused = errors.New("it waits for its owner's approval")

// folder is the run's own: jobs/<person>/<job>/<run> under root, by IDs
// (spec_055_urns), with the job's name when the service gave no IDs.
func (r *jobRun) folder(root string) string {
	person, job := cmp.Or(r.j.RunAs, "owner"), r.j.Name
	if len(r.j.Artifacts.IDs) == 3 {
		job = r.j.Artifacts.IDs[1]
	}
	return filepath.Join(root, "jobs", person, job, filepath.Base(r.j.Run))
}

// outInstructions tell the job's agent where its files for people go.
const outInstructions = `This is an unattended run of a job on your organization's Blitz service. Files you make for people to read or download (reports, data, charts) go in %s: everything there is kept with the run. Changes to the workspace's own files are pushed to a branch for review.`

func failed(format string, a ...any) enterprise.RunEnd {
	return enterprise.RunEnd{Status: string(api.RunFailed), Note: fmt.Sprintf(format, a...)}
}

func (r *jobRun) run(ctx context.Context) enterprise.RunEnd {
	folder, cleanup, err := r.prepareDirs()
	if err != nil {
		return failed("%v", err)
	}
	defer cleanup()
	if err := r.cloneWorkspace(ctx); err != nil {
		return failed("%v", err)
	}
	w, onRequest, err := r.openJobWorkspace(ctx, folder)
	if err != nil {
		return failed("%v", err)
	}
	defer w.Close()
	end, done := r.executeWorker(ctx, w, onRequest)
	if done {
		return end
	}
	return r.finalizeRun(ctx, end)
}

func (r *jobRun) prepareDirs() (string, func(), error) {
	root := r.o.Root
	cleanup := func() {}
	if root == "" {
		tmp, err := os.MkdirTemp("", "blitz-job-")
		if err != nil {
			return "", cleanup, fmt.Errorf("a folder to clone into: %v", err)
		}
		cleanup = func() { os.RemoveAll(tmp) }
		root = tmp
	}
	folder := r.folder(root)
	r.dir, r.out, r.log = filepath.Join(folder, "workspace"), filepath.Join(folder, "out"), filepath.Join(folder, "events.jsonl")
	r.sessions = filepath.Join(folder, "sessions")
	for _, d := range []string{r.dir, r.out, r.sessions} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			cleanup()
			return "", func() {}, fmt.Errorf("a folder to clone into: %v", err)
		}
	}
	return folder, cleanup, nil
}

func (r *jobRun) cloneWorkspace(ctx context.Context) error {
	// A paused run goes on from its own branch, where its changes so far
	// are, with its session as it was.
	from := "main"
	if r.j.Resume != "" {
		if err := r.restore(ctx); err != nil {
			return fmt.Errorf("its session, to go on: %v", err)
		}
		if _, err := r.git(ctx, "ls-remote", "--exit-code", "--heads", r.j.CloneURL, r.branch()); err == nil {
			from = r.branch()
		}
	}
	if _, err := r.git(ctx, "clone", "--quiet", "--branch", from, "--single-branch", r.j.CloneURL, "."); err != nil {
		return fmt.Errorf("cloning the workspace: %v", err)
	}
	return nil
}

func (r *jobRun) openJobWorkspace(ctx context.Context, folder string) (*engine.Workspace, string, error) {
	cfg, err := config.LoadWorkspace(r.o.Config, r.dir)
	if err != nil {
		return nil, "", fmt.Errorf("the workspace's settings: %v", err)
	}
	cfg.Tools.WorkspaceDir = r.dir
	cfg.Enterprise.URL = r.j.Service
	cfg.Sandbox.AllowedPaths = append(cfg.Sandbox.AllowedPaths, r.out)
	cfg.Session.StorageDir = r.sessions
	store, err := workers.OpenStore(filepath.Join(folder, "workers.json"))
	if err != nil {
		return nil, "", fmt.Errorf("the jobs' record: %v", err)
	}
	w, err := r.o.Open(ctx, cfg, engine.Options{
		Workers:            store,
		TrustProject:       true,
		AppendSystemPrompt: fmt.Sprintf(outInstructions, r.out),
		Warn:               func(msg string) { slog.Warn(msg, "job", r.j.Name) },
	})
	if err != nil {
		return nil, "", fmt.Errorf("opening the workspace: %v", err)
	}
	onRequest, err := r.enableJobWorker(w)
	if err != nil {
		w.Close()
		return nil, "", err
	}
	return w, onRequest, nil
}

func (r *jobRun) enableJobWorker(w *engine.Workspace) (string, error) {
	list, err := w.ListWorkers()
	if err != nil {
		return "", fmt.Errorf("reading the workspace's jobs: %v", err)
	}
	var hash, onRequest string
	for _, info := range list {
		if info.Name == r.j.Name {
			hash, onRequest, r.mergeTo = info.Hash, info.OnRequest, info.Merge
			if len(info.Problems) > 0 {
				return "", fmt.Errorf("the job doesn't read: %s", strings.Join(info.Problems, "; "))
			}
		}
	}
	if hash == "" {
		return "", fmt.Errorf("the workspace's main has no job %q", r.j.Name)
	}
	if _, err := w.EnableWorker(r.j.Name, hash); err != nil {
		return "", fmt.Errorf("the job: %v", err)
	}
	return onRequest, nil
}

type workerRunState struct {
	mu       sync.Mutex
	pending  *enterprise.Request
	approved bool
	session  string
}

func (r *jobRun) executeWorker(ctx context.Context, w *engine.Workspace, onRequest string) (enterprise.RunEnd, bool) {
	events, err := os.OpenFile(r.log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) // a paused run's goes on
	if err != nil {
		return failed("the run's log: %v", err), true
	}
	runCtx, stopRun := context.WithCancelCause(ctx)
	defer stopRun(nil)
	state := &workerRunState{approved: r.j.Answer == "approve"}
	var last strings.Builder
	opts := r.workerRunOptions(stopRun, onRequest, &last, json.NewEncoder(events), state)
	result, err := w.RunWorker(runCtx, r.j.Name, opts)
	_ = events.Close()
	state.mu.Lock()
	pending, session := state.pending, state.session
	state.mu.Unlock()
	return classifyRunEnd(ctx, runCtx, result, err, strings.TrimSpace(last.String()), pending, session)
}

func (r *jobRun) workerRunOptions(
	stopRun context.CancelCauseFunc,
	onRequest string,
	last *strings.Builder,
	enc *json.Encoder,
	state *workerRunState,
) engine.RunOptions {
	// What its permissions don't allow: the one request answered yes is
	// allowed, once; anything else pauses it for its owner (EN-43).
	opts := engine.RunOptions{
		Manual:  true,
		Session: r.j.Resume,
		OnStart: func(run api.Run) {
			state.mu.Lock()
			state.session = run.SessionID
			state.mu.Unlock()
		},
		OnRequest: func(_ context.Context, req api.ApprovalRequest) (api.Decision, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.approved && sameRequest(req, r.j.Request) {
				state.approved = false
				return api.DecisionOnce, nil
			}
			if state.pending == nil {
				state.pending = &enterprise.Request{Tool: req.Tool, Kind: string(req.Kind), Detail: req.Detail}
				stopRun(errPaused)
			}
			return api.DecisionDeny, nil
		},
		OnEvent: func(e api.Event) {
			// The run's output is its last message.
			if t := e.Text; t != nil && !t.Thought && !t.Partial {
				last.Reset()
				last.WriteString(t.Text)
			}
			// Its log is every event but the streamed pieces of a text.
			if e.Text == nil || !e.Text.Partial {
				_ = enc.Encode(e)
			}
		},
	}
	if r.j.Resume != "" {
		opts.Prompt = resumePrompt(r.j)
	}
	if onRequest == "refuse" { // the job's choice: refused, as on a computer
		opts.OnRequest = nil
	}
	return opts
}

func classifyRunEnd(
	ctx, runCtx context.Context,
	result api.Run,
	err error,
	output string,
	pending *enterprise.Request,
	session string,
) (enterprise.RunEnd, bool) {
	end := enterprise.RunEnd{
		Status:  string(result.Status),
		Note:    result.Error,
		Output:  output,
		CostUSD: result.CostUSD,
	}
	switch {
	case errors.Is(context.Cause(runCtx), errPaused):
		end.Status, end.Note, end.Pending, end.Session = enterprise.RunPaused, errPaused.Error(), pending, session
	case err != nil && result.Status == "":
		return failed("running the job: %v", err), true
	case result.Status == api.RunSucceeded:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		// Its deadline stopped it: said so, whatever the engine called it.
		end.Status, end.Note = string(api.RunStopped), "it ran past its time limit"
	case result.Status == api.RunStopped:
	default:
		end.Status = string(api.RunFailed)
		end.Note = strings.TrimSpace(cmp.Or(result.Error, string(result.Status)))
	}
	return end, false
}

func (r *jobRun) finalizeRun(ctx context.Context, end enterprise.RunEnd) enterprise.RunEnd {
	branch, err := r.push(ctx)
	if err != nil {
		end.Status = string(api.RunFailed)
		end.Note = strings.TrimSpace(end.Note + "; its changes weren't pushed: " + err.Error())
	}
	end.Branch = branch
	if branch != "" && end.Status == string(api.RunSucceeded) {
		end.Merged, end.MergeNote = r.merge(ctx, branch)
	}
	if err := r.keep(ctx); err != nil {
		end.Note = strings.TrimPrefix(end.Note+"; some of its files weren't kept: "+err.Error(), "; ")
	}
	return end
}
