// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/images"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// canonical is the key a workspace is kept under: its absolute directory
// with symlinks resolved, so two spellings share one workspace.
func canonical(dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("workspace %q is not an absolute directory", dir)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(dir))
	if err != nil {
		return "", err
	}
	return real, nil
}

// workspace returns the open workspace for dir, opening it on first use.
func (s *Server) workspace(ctx context.Context, dir string) (*workspace, error) {
	// Ensure ~/.blitz/scratch-workspace exists on demand for project-less
	// Desktop scratch threads (Implements: DESK-10, DSK-124).
	if config.IsScratchWorkspace(s.configDir, dir) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, apiError(connect.CodeFailedPrecondition, "OPEN_FAILED", err, "workspace", dir)
		}
	}
	key, err := canonical(dir)
	if err != nil {
		return nil, apiError(connect.CodeInvalidArgument, "INVALID_WORKSPACE", err, "workspace", dir)
	}
	// Opening can be slow (models, MCP servers): other workspaces don't
	// wait for it, and callers for the same one share it.
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, apiError(connect.CodeUnavailable, "SHUTTING_DOWN", errServerClosed)
	}
	if w, ok := s.workspaces[key]; ok {
		s.mu.Unlock()
		return w, nil
	}
	op, ok := s.opening[key]
	if !ok {
		op = &opening{done: make(chan struct{})}
		s.opening[key] = op
		s.opens.Go("open-workspace:"+key, func() { s.openWorkspace(key, op) })
	}
	s.mu.Unlock()
	select {
	case <-op.done:
		return op.w, op.err
	case <-ctx.Done():
		return nil, connect.NewError(connect.CodeCanceled, ctx.Err())
	}
}

// openWorkspace opens the workspace for key and settles op. It doesn't use
// the first caller's context: others may be waiting on it.
func (s *Server) openWorkspace(key string, op *opening) {
	defer func() {
		if op.w == nil && op.err == nil {
			s.mu.Lock()
			if s.opening[key] == op {
				delete(s.opening, key)
			}
			s.mu.Unlock()
			op.err = apiError(connect.CodeInternal, "OPEN_FAILED", errors.New("workspace open failed unexpectedly"), "workspace", key)
		}
		close(op.done)
	}()
	aw, err := s.open(context.Background(), key)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.opening, key)
	switch {
	case errors.Is(err, api.ErrWorkspaceBusy):
		op.err = apiError(connect.CodeFailedPrecondition, "WORKSPACE_BUSY", err, "workspace", key)
		return
	case errors.Is(err, api.ErrSandboxUnavailable):
		op.err = apiError(connect.CodeFailedPrecondition, "SANDBOX_UNAVAILABLE", err, "workspace", key)
		return
	case err != nil:
		op.err = apiError(connect.CodeFailedPrecondition, "OPEN_FAILED", err, "workspace", key)
		return
	case s.closed:
		aw.Close()
		op.err = apiError(connect.CodeUnavailable, "SHUTTING_DOWN", errServerClosed)
		return
	}
	// Approvals and questions go to the client running the turn.
	aw.Tools().Hooks().SetApprover(s.broker.approve)
	aw.Tools().Hooks().SetUserPrompter(s.broker.question)
	stopProcWatch := aw.OnProcessChange(s.notifyProcWatchers)
	op.w = &workspace{Workspace: aw, images: map[string]*images.Image{}, stopProcWatch: stopProcWatch}
	s.workspaces[key] = op.w
	s.notifyProcWatchers()
}

// errTurnRunning refuses to close a workspace while a turn runs in it:
// closing would cut the turn off, maybe another client's.
var errTurnRunning = errors.New("a turn is running in this workspace")

// errTerminalsRunning refuses to close a workspace while terminals are
// open in it: closing would end their shells.
var errTerminalsRunning = errors.New("terminals are open in this workspace")

// closeWorkspace closes and forgets the workspace for dir, if open.
func (s *Server) closeWorkspace(dir string) error {
	key, err := canonical(dir)
	if err != nil {
		return apiError(connect.CodeInvalidArgument, "INVALID_WORKSPACE", err, "workspace", dir)
	}
	s.mu.Lock()
	w, ok := s.workspaces[key]
	if ok && w.Busy() {
		s.mu.Unlock()
		return apiError(connect.CodeFailedPrecondition, "TURN_RUNNING", errTurnRunning, "workspace", dir)
	}
	// Closing ends its terminals' shells, a build or an editor in one too
	// (security review terminal#3): a trust decision then applies when
	// the workspace next opens.
	if ok && w.Terminals() != nil && w.Terminals().Running() > 0 {
		s.mu.Unlock()
		return apiError(connect.CodeFailedPrecondition, "TERMINALS_RUNNING", errTerminalsRunning, "workspace", dir)
	}
	delete(s.workspaces, key)
	s.mu.Unlock()
	if !ok {
		return nil
	}
	return w.Close()
}

// openDirs returns the open workspaces' directories, sorted.
func (s *Server) openDirs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for dir := range s.workspaces {
		out = append(out, dir)
	}
	slices.Sort(out)
	return out
}

type callerContextKey struct{}

type remotePolicyContextKey struct{}

type remotePolicy struct {
	allowDecisionAlways bool
}

// WithRemotePolicy marks ctx as originating from a remote client and sets
// whether DECISION_ALWAYS approvals are permitted (default false; Implements: REM-01).
func WithRemotePolicy(ctx context.Context, allowDecisionAlways bool) context.Context {
	return context.WithValue(ctx, remotePolicyContextKey{}, remotePolicy{allowDecisionAlways: allowDecisionAlways})
}

// isRemote reports whether ctx originated from a remote-control client.
func isRemote(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	_, ok := ctx.Value(remotePolicyContextKey{}).(remotePolicy)
	return ok
}

// allowDecisionAlways reports whether a remote caller on ctx is permitted to
// submit DECISION_ALWAYS approvals (Implements: REM-01).
func allowDecisionAlways(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	p, ok := ctx.Value(remotePolicyContextKey{}).(remotePolicy)
	return ok && p.allowDecisionAlways
}

// WithRemoteStatus attaches a callback reporting live remote-control bridge
// connectivity state in GetServiceInfo (Implements: REM-03).
func WithRemoteStatus(fn func() *pb.RemoteBridgeStatus) Option {
	return func(s *Server) {
		s.remoteStatus = fn
	}
}

// WithCaller returns a child context carrying an authenticated caller identity
// for service-level audit logging.
func WithCaller(ctx context.Context, caller string) context.Context {
	return context.WithValue(ctx, callerContextKey{}, strings.TrimSpace(caller))
}

// callerFromContext returns the authenticated caller identity, or "local"
// for direct local socket connections.
func callerFromContext(ctx context.Context) string {
	if ctx != nil {
		if caller, ok := ctx.Value(callerContextKey{}).(string); ok && strings.TrimSpace(caller) != "" {
			return strings.TrimSpace(caller)
		}
	}
	return "local"
}

// WithCLIAddDirs records launch-time --add-dir roots supplied to blitzd so
// WorkspaceService.ListExternalDirs can surface ephemeral CLI roots without
// persisting them into settings files.
func WithCLIAddDirs(dirs []string) Option {
	return func(s *Server) {
		s.cliAddDirs = slices.Clone(dirs)
	}
}

// lookupOpenWorkspace returns the already-open workspace matching dir without
// opening a closed workspace.
func (s *Server) lookupOpenWorkspace(dir string) (*workspace, bool) {
	key, err := canonical(dir)
	if err != nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.workspaces[key]
	return w, ok
}

// openWorkspacesForScope returns open workspaces affected by a config write in
// scope dir (all open workspaces when dir == "", else only the matching root).
func (s *Server) openWorkspacesForScope(dir string) []*workspace {
	key := ""
	if dir != "" {
		c, err := canonical(dir)
		if err != nil {
			key = filepath.Clean(dir)
		} else {
			key = c
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*workspace
	for d, w := range s.workspaces {
		if dir == "" || d == key {
			out = append(out, w)
		}
	}
	return out
}

// keepImage remembers an image for later turns and returns its message.
func (w *workspace) keepImage(img *images.Image) *pb.Image {
	w.mu.Lock()
	w.images[img.SHA256] = img
	w.touchImage(img.SHA256)
	for len(w.order) > keptImages {
		delete(w.images, w.order[0])
		w.order = w.order[1:]
	}
	w.mu.Unlock()
	return imageMsg(img)
}

// image returns a kept image by ID.
func (w *workspace) image(id string) (*images.Image, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	img, ok := w.images[id]
	if !ok {
		return nil, apiError(connect.CodeNotFound, "UNKNOWN_IMAGE", fmt.Errorf("no image %q: load or add it first", id), "id", id)
	}
	w.touchImage(id)
	return img, nil
}

// touchImage makes id the most recently used image. w.mu is held.
func (w *workspace) touchImage(id string) {
	w.order = slices.DeleteFunc(w.order, func(o string) bool { return o == id })
	w.order = append(w.order, id)
}
