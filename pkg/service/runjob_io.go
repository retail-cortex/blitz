// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/enterprise"
	"github.com/retail-cortex/blitz/pkg/jobspec"
	"github.com/retail-cortex/blitz/pkg/runmerge"
	"github.com/retail-cortex/blitz/pkg/urn"
)

// maxRunFiles is how many files the service keeps a run, its log and
// session among them (a variable for tests).
var maxRunFiles = 1000

// How long a job's runner waits, past the run's own time limit for all
// but the first (spec_009_jobs JB-10, JB-30).
const (
	endTimeout   = 30 * time.Second // to tell the service how the run ended
	keepTimeout  = 10 * time.Minute // to keep its files
	pushTimeout  = 2 * time.Minute  // to push its changes to their branch
	mergeTimeout = 2 * time.Minute  // to add them to main
)

// git runs git in the clone with the run's access token, for the service.
func (r *jobRun) git(ctx context.Context, args ...string) ([]byte, error) {
	token, err := r.c.AccessToken(ctx)
	if err != nil {
		return nil, err
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x:" + token))
	cmd := exec.CommandContext(ctx, r.o.Git, args...)
	cmd.Dir = r.dir
	// The header goes in git's environment, not its command line, which
	// anyone on the computer can read while git runs.
	cmd.Env = append(gitConfigEnv(os.Environ(), "http.extraHeader", "Authorization: Basic "+basic), "GIT_TERMINAL_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		// Never the header: it carries the token.
		return out.Bytes(), fmt.Errorf("git %s: %w: %s", args[0], err, bytes.TrimSpace(out.Bytes()))
	}
	return out.Bytes(), nil
}

// gitConfigEnv is env with key=value added to git's configuration through
// GIT_CONFIG_COUNT, after any settings env has there already.
func gitConfigEnv(env []string, key, value string) []string {
	n := 0
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_COUNT="); ok {
			n, _ = strconv.Atoi(v)
		}
	}
	return append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, value), fmt.Sprintf("GIT_CONFIG_COUNT=%d", n+1))
}

// keep uploads what the run left for people (out/, as out/<path>), its
// log (events.jsonl) and its session (session/<path>, for a paused run to
// go on in, EN-43) as its artifacts (JB-30): at most maxRunFiles in all,
// out/'s files after the others, so the log and the session are never the
// ones left out.
func (r *jobRun) keep(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx) // a run past its time still keeps its files
	ctx, cancel := context.WithTimeout(ctx, keepTimeout)
	defer cancel()
	var errs []error
	put := func(path, name string) {
		if err := r.uploadArtifact(ctx, path, name); err != nil {
			errs = append(errs, err)
		}
	}
	put(r.log, "events.jsonl")
	session, err := collectRegularFiles(r.sessions, maxRunFiles-1)
	if err != nil {
		errs = append(errs, err)
	}
	session = session[:min(len(session), maxRunFiles-1)]
	for _, path := range session {
		rel, _ := filepath.Rel(r.sessions, path)
		put(path, "session/"+filepath.ToSlash(rel))
	}
	room := maxRunFiles - 1 - len(session)
	out, err := collectRegularFiles(r.out, room)
	if err != nil {
		errs = append(errs, err)
	}
	if len(out) > room {
		out = out[:room]
		errs = append(errs, fmt.Errorf("more than %d files in out/ (a run keeps %d, its log and session among them): the first %d were kept", room, maxRunFiles, room))
	}
	for _, path := range out {
		rel, _ := filepath.Rel(r.out, path)
		put(path, "out/"+filepath.ToSlash(rel))
	}
	return errors.Join(errs...)
}

func (r *jobRun) uploadArtifact(ctx context.Context, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := r.c.KeepArtifact(ctx, name, f, mime.TypeByExtension(filepath.Ext(name))); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// collectRegularFiles returns the regular files under dir (never a link out of
// the run's folder), at most limit+1 of them.
func collectRegularFiles(dir string, limit int) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case !d.Type().IsRegular():
			return nil
		case len(out) > limit:
			return fs.SkipAll
		}
		out = append(out, path)
		return nil
	})
	return out, err
}

// push commits what the run changed and pushes it to the run's own branch,
// blitz/jobs/<job>/<run> (JB-10): its name, or "" when nothing changed.
func (r *jobRun) push(ctx context.Context) (string, error) {
	ctx = context.WithoutCancel(ctx) // a run past its time still keeps its work
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	if _, err := r.git(ctx, "add", "-A"); err != nil {
		return "", err
	}
	if out, err := r.git(ctx, "status", "--porcelain"); err != nil || len(bytes.TrimSpace(out)) == 0 {
		return "", err
	}
	if _, err := r.git(ctx, "-c", "user.name=Blitz job "+r.j.Name, "-c", "user.email=jobs@blitz.invalid",
		"commit", "--quiet", "-m", fmt.Sprintf("%s: run %s", r.j.Name, r.j.Run)); err != nil {
		return "", err
	}
	branch := r.branch()
	if _, err := r.git(ctx, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return "", err
	}
	return branch, nil
}

// merge adds a succeeded run's changes to main as its job says (JB-10):
// whether they're on main, or why not.
func (r *jobRun) merge(ctx context.Context, branch string) (bool, string) {
	if r.mergeTo == jobspec.MergeNever {
		return false, "its job keeps its changes on their branch (merge: never)"
	}
	ctx = context.WithoutCancel(ctx) // a run at its time limit still adds its work
	ctx, cancel := context.WithTimeout(ctx, mergeTimeout)
	defer cancel()
	if err := runmerge.IntoMain(ctx, r.git, "origin", branch, "Blitz job "+r.j.Name); err != nil {
		return false, err.Error()
	}
	return true, ""
}

// branch is the run's own branch.
func (r *jobRun) branch() string { return "blitz/jobs/" + r.j.Name + "/" + r.j.Run }

// restore puts a paused run's session back where it was (its files under
// session/ in the run's artifacts).
func (r *jobRun) restore(ctx context.Context) error {
	items, err := r.c.Children(ctx, r.j.Artifacts.String())
	if err != nil {
		return err
	}
	for _, it := range items {
		if err := r.restoreSessionItem(ctx, it); err != nil {
			return err
		}
	}
	return nil
}

func (r *jobRun) restoreSessionItem(ctx context.Context, it enterprise.Resource) error {
	n, err := urn.Parse(it.URN)
	if err != nil {
		return nil
	}
	rel, ok := strings.CutPrefix(n.Path, "session/")
	if !ok {
		return nil
	}
	path := filepath.Join(r.sessions, filepath.FromSlash(rel))
	if !strings.HasPrefix(path, r.sessions+string(filepath.Separator)) {
		return nil // never outside its folder
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	body, err := r.c.OpenResource(ctx, n.String())
	if err != nil {
		return err
	}
	defer body.Close()
	return writeFileFromReader(path, body)
}

func writeFileFromReader(path string, body io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
