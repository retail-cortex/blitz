// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/worktree"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// Implements: DESK-07, SRV-06, SES-60, SES-61
func (h workspaceService) ListWorktrees(ctx context.Context, r req[pb.ListWorktreesRequest]) (*connect.Response[pb.ListWorktreesResponse], error) {
	msg, err := reqMsg(r)
	if err != nil {
		return nil, err
	}
	w, err := h.s.workspace(ctx, msg.Workspace)
	if err != nil {
		return nil, err
	}
	list, err := worktree.List(w.Dir())
	if err != nil {
		return nil, worktreeError(err)
	}
	out := &pb.ListWorktreesResponse{Worktrees: make([]*pb.WorktreeInfo, 0, len(list))}
	for _, wt := range list {
		out.Worktrees = append(out.Worktrees, worktreeMsg(w.Dir(), wt))
	}
	return ok(out)
}

// Implements: DESK-07, SRV-06, SES-60, SES-61
func (h workspaceService) CreateWorktree(ctx context.Context, r req[pb.CreateWorktreeRequest]) (*connect.Response[pb.CreateWorktreeResponse], error) {
	msg, err := reqMsg(r)
	if err != nil {
		return nil, err
	}
	w, err := h.s.workspace(ctx, msg.Workspace)
	if err != nil {
		return nil, err
	}
	wt, _, hookOut, err := h.s.createAndOpenWorktree(ctx, w, msg.Name, msg.Ref)
	if err != nil {
		return nil, err
	}
	return ok(&pb.CreateWorktreeResponse{Worktree: worktreeMsg(w.Dir(), wt), HookOutput: hookOut})
}

// Implements: DESK-07, SRV-06, SES-60, SES-61
func (h workspaceService) SettleWorktree(ctx context.Context, r req[pb.SettleWorktreeRequest]) (*connect.Response[pb.SettleWorktreeResponse], error) {
	msg, err := reqMsg(r)
	if err != nil {
		return nil, err
	}
	w, err := h.s.workspace(ctx, msg.Workspace)
	if err != nil {
		return nil, err
	}
	target, err := findWorktree(w.Dir(), msg.Name)
	if err != nil {
		return nil, err
	}
	wtW, open := h.s.lookupOpenWorkspace(target.Path)
	if err := checkWorktreeSettleable(target, wtW, open, msg.Force); err != nil {
		return nil, err
	}
	hookOut, err := runWorktreeSettleHook(ctx, w, wtW, open, target)
	if err != nil {
		return nil, err
	}
	if open {
		if err := h.s.closeWorkspace(target.Path); err != nil {
			return nil, err
		}
	}
	if err := worktree.SettleWithOptions(w.Dir(), target.Name, worktree.SettleOptions{
		Force:             msg.Force,
		DeleteBranch:      msg.DeleteBranch,
		ForceDeleteBranch: msg.ForceDeleteBranch,
	}); err != nil {
		return nil, worktreeError(err)
	}
	markWorktreeSessionsSettled(w, target)
	return ok(&pb.SettleWorktreeResponse{HookOutput: hookOut})
}

func findWorktree(dir, rawName string) (*worktree.Worktree, error) {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return nil, apiError(connect.CodeInvalidArgument, "INVALID_WORKTREE_NAME", errors.New("worktree name is required"))
	}
	list, err := worktree.List(dir)
	if err != nil {
		return nil, worktreeError(err)
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i], nil
		}
	}
	return nil, worktreeError(fmt.Errorf("%w %q", worktree.ErrNotFound, name))
}

func checkWorktreeSettleable(target *worktree.Worktree, wtW *workspace, open, force bool) error {
	if open && wtW.Busy() {
		return apiError(connect.CodeFailedPrecondition, "TURN_RUNNING", errTurnRunning, "workspace", target.Path)
	}
	if open && wtW.Terminals() != nil && wtW.Terminals().Running() > 0 {
		return apiError(connect.CodeFailedPrecondition, "TERMINALS_RUNNING", errTerminalsRunning, "workspace", target.Path)
	}
	if !force && !target.Missing && worktree.Dirty(*target) {
		return worktreeError(fmt.Errorf("worktree %q: %w", target.Name, worktree.ErrDirty))
	}
	return nil
}

func runWorktreeSettleHook(ctx context.Context, w, wtW *workspace, open bool, target *worktree.Worktree) (string, error) {
	if target.Missing {
		return "", nil
	}
	settleCmd := strings.TrimSpace(w.Config().Worktree.SettleCommand)
	if open && settleCmd == "" {
		settleCmd = strings.TrimSpace(wtW.Config().Worktree.SettleCommand)
	}
	if settleCmd == "" {
		return "", nil
	}
	runner := w
	if open {
		runner = wtW
	}
	hookOut, err := runner.RunSandboxedCommand(ctx, target.Path, settleCmd)
	if err != nil {
		return "", apiError(connect.CodeFailedPrecondition, "WORKTREE_HOOK_FAILED", fmt.Errorf("worktree settle_command: %w", err))
	}
	return hookOut, nil
}

// markWorktreeSessionsSettled marks sessions belonging to the settled worktree
// as settled (Implements: DESK-10, SES-63).
func markWorktreeSessionsSettled(w *workspace, target *worktree.Worktree) {
	sessions, err := w.ListSessions(false)
	if err != nil {
		return
	}
	settled := "settled"
	for _, sess := range sessions {
		if sess.Worktree == target.Name || (target.Path != "" && sess.WorktreePath == target.Path) {
			_, _ = w.UpdateSessionLifecycle(sess.ID, nil, &settled, nil)
		}
	}
}

// createAndOpenWorktree creates a git worktree under parent's repository root,
// opens its own isolated *workspace handle in s.workspaces, and runs any
// trusted [worktree] setup_command strictly inside its OS sandbox
// (Implements: DESK-07, SRV-06, SES-60, SES-61).
func (s *Server) createAndOpenWorktree(ctx context.Context, parent *workspace, name, ref string) (worktree.Worktree, *workspace, string, error) {
	wt, err := worktree.Create(parent.Dir(), name, ref)
	if err != nil {
		return worktree.Worktree{}, nil, "", worktreeError(err)
	}
	wtW, err := s.workspace(ctx, wt.Path)
	if err != nil {
		_, _ = worktree.Remove(parent.Dir(), wt.Name, true)
		return worktree.Worktree{}, nil, "", err
	}
	setupCmd := strings.TrimSpace(wtW.Config().Worktree.SetupCommand)
	if setupCmd == "" {
		setupCmd = strings.TrimSpace(parent.Config().Worktree.SetupCommand)
	}
	var hookOut string
	if setupCmd != "" {
		hookOut, err = wtW.RunSandboxedCommand(ctx, wt.Path, setupCmd)
		if err != nil {
			return wt, wtW, hookOut, apiError(connect.CodeFailedPrecondition, "WORKTREE_HOOK_FAILED", fmt.Errorf("worktree setup_command: %w", err))
		}
	}
	return wt, wtW, hookOut, nil
}

func worktreeMsg(root string, wt worktree.Worktree) *pb.WorktreeInfo {
	info := &pb.WorktreeInfo{
		Name:    wt.Name,
		Path:    wt.Path,
		Branch:  wt.Branch,
		Missing: wt.Missing,
	}
	if !wt.Missing {
		info.Dirty = worktree.Dirty(wt)
	}
	ahead, subject := worktree.Ahead(root, wt)
	info.CommitsAhead = int32(ahead)
	info.Subject = subject
	return info
}

func worktreeError(err error) error {
	switch {
	case errors.Is(err, worktree.ErrNotRepo):
		return apiError(connect.CodeFailedPrecondition, "NOT_A_REPOSITORY", err)
	case errors.Is(err, worktree.ErrExists):
		return apiError(connect.CodeAlreadyExists, "WORKTREE_EXISTS", err)
	case errors.Is(err, worktree.ErrInvalidName):
		return apiError(connect.CodeInvalidArgument, "INVALID_WORKTREE_NAME", err)
	case errors.Is(err, worktree.ErrNotFound):
		return apiError(connect.CodeNotFound, "WORKTREE_NOT_FOUND", err)
	case errors.Is(err, worktree.ErrDirty):
		return apiError(connect.CodeFailedPrecondition, "WORKTREE_DIRTY", err)
	default:
		return apiError(connect.CodeFailedPrecondition, "GIT_FAILED", err)
	}
}
