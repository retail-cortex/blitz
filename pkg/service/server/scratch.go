// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/scratch"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// scratchService implements ScratchService over pkg/scratch
// (.agents/specs/020-scratch-pad.md; Implements: SCR-01..SCR-10).
type scratchService struct{ s *Server }

// maxScratchWatchers caps concurrent WatchScratches streams so clients cannot
// exhaust OS file descriptors / fsnotify watches. Variable so tests can lower it.
var maxScratchWatchers = 32

func (s *Server) acquireScratchWatch() bool {
	for {
		cur := s.scratchWatchers.Load()
		if int(cur) >= maxScratchWatchers {
			return false
		}
		if s.scratchWatchers.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (s *Server) releaseScratchWatch() {
	s.scratchWatchers.Add(-1)
}

// scratchError maps pkg/scratch sentinel errors to Connect codes and ErrorInfo
// reasons (Implements: SCR-01..SCR-10).
func scratchError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, scratch.ErrInvalidWorkspace):
		return apiError(connect.CodeInvalidArgument, "INVALID_WORKSPACE", err)
	case errors.Is(err, scratch.ErrInvalidScope),
		errors.Is(err, scratch.ErrInvalidName),
		errors.Is(err, scratch.ErrInvalidExtension):
		return apiError(connect.CodeInvalidArgument, "INVALID_ARGUMENT", err)
	case errors.Is(err, scratch.ErrNotFound):
		return apiError(connect.CodeNotFound, "FILE_NOT_FOUND", err)
	case errors.Is(err, scratch.ErrAlreadyExists):
		return apiError(connect.CodeAlreadyExists, "FILE_EXISTS", err)
	case errors.Is(err, scratch.ErrBufferNonEmpty):
		// Implements: SCR-10.
		return apiError(connect.CodeFailedPrecondition, "BUFFER_NON_EMPTY", err, "buffer", "buffer_1.txt")
	}
	return toAPI(err)
}

func scratchScopeFromProto(s pb.ScratchScope) (scratch.Scope, error) {
	switch s {
	case pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE:
		return scratch.ScopeWorkspace, nil
	case pb.ScratchScope_SCRATCH_SCOPE_GLOBAL:
		return scratch.ScopeGlobal, nil
	default:
		return "", fmt.Errorf("%w: %v", scratch.ErrInvalidScope, s)
	}
}

func scratchScopeToProto(s scratch.Scope) pb.ScratchScope {
	switch s {
	case scratch.ScopeWorkspace:
		return pb.ScratchScope_SCRATCH_SCOPE_WORKSPACE
	case scratch.ScopeGlobal:
		return pb.ScratchScope_SCRATCH_SCOPE_GLOBAL
	default:
		return pb.ScratchScope_SCRATCH_SCOPE_UNSPECIFIED
	}
}

func scratchRefFromProto(r *pb.ScratchRef) (scratch.Ref, error) {
	if r == nil {
		return scratch.Ref{}, fmt.Errorf("%w: scratch ref is required", scratch.ErrInvalidScope)
	}
	sc, err := scratchScopeFromProto(r.Scope)
	if err != nil {
		return scratch.Ref{}, err
	}
	return scratch.Ref{Scope: sc, WorkspaceID: r.WorkspaceId, Name: r.Name}, nil
}

func scratchEntryToProto(e scratch.Entry) *pb.ScratchEntry {
	return &pb.ScratchEntry{
		Ref: &pb.ScratchRef{
			Scope:       scratchScopeToProto(e.Ref.Scope),
			WorkspaceId: e.Ref.WorkspaceID,
			Name:        e.Ref.Name,
		},
		Extension:  e.Extension,
		LanguageId: e.LanguageID,
		SizeBytes:  e.SizeBytes,
		UpdatedAt:  timestamp(e.UpdatedAt),
		Path:       e.Path,
	}
}

func scratchEventTypeToProto(t scratch.EventType) pb.WatchScratchesResponse_EventType {
	switch t {
	case scratch.EventCreated:
		return pb.WatchScratchesResponse_EVENT_TYPE_CREATED
	case scratch.EventUpdated:
		return pb.WatchScratchesResponse_EVENT_TYPE_UPDATED
	case scratch.EventDeleted:
		return pb.WatchScratchesResponse_EVENT_TYPE_DELETED
	default:
		return pb.WatchScratchesResponse_EVENT_TYPE_UNSPECIFIED
	}
}

// validateScratchWorkspace ensures workspaceID is valid for SCRATCH_SCOPE_WORKSPACE:
// non-empty, absolute, not the internal scratch-workspace, and an existing directory
// (or already-open workspace).
func (s *Server) validateScratchWorkspace(sc scratch.Scope, workspaceID string) error {
	if sc != scratch.ScopeWorkspace {
		return nil
	}
	if workspaceID == "" || !filepath.IsAbs(workspaceID) {
		return fmt.Errorf("%w: must be an absolute path", scratch.ErrInvalidWorkspace)
	}
	if config.IsScratchWorkspace(s.configDir, workspaceID) {
		return fmt.Errorf("%w: scratch-workspace cannot host workspace scratches", scratch.ErrInvalidWorkspace)
	}
	if _, open := s.lookupOpenWorkspace(workspaceID); open {
		return nil
	}
	info, err := os.Stat(workspaceID)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("%w: %s is not an existing directory", scratch.ErrInvalidWorkspace, workspaceID)
	}
	return nil
}

// ListScratches lists scratch files in the requested workspace or global scope.
// Implements: SCR-01, SCR-02, SCR-09.
func (h scratchService) ListScratches(_ context.Context, r req[pb.ListScratchesRequest]) (*connect.Response[pb.ListScratchesResponse], error) {
	sc, err := scratchScopeFromProto(r.Msg.Scope)
	if err != nil {
		return nil, scratchError(err)
	}
	if err := h.s.validateScratchWorkspace(sc, r.Msg.WorkspaceId); err != nil {
		return nil, scratchError(err)
	}
	entries, err := h.s.scratches.List(sc, r.Msg.WorkspaceId)
	if err != nil {
		return nil, scratchError(err)
	}
	out := &pb.ListScratchesResponse{Entries: make([]*pb.ScratchEntry, 0, len(entries))}
	for _, e := range entries {
		out.Entries = append(out.Entries, scratchEntryToProto(e))
	}
	return ok(out)
}

// CreateScratch creates the next auto-numbered typed scratch file or rotating buffer.
// Implements: SCR-01, SCR-02, SCR-03, SCR-04, SCR-05, SCR-10.
func (h scratchService) CreateScratch(_ context.Context, r req[pb.CreateScratchRequest]) (*connect.Response[pb.CreateScratchResponse], error) {
	sc, err := scratchScopeFromProto(r.Msg.Scope)
	if err != nil {
		return nil, scratchError(err)
	}
	if err := h.s.validateScratchWorkspace(sc, r.Msg.WorkspaceId); err != nil {
		return nil, scratchError(err)
	}
	var entry scratch.Entry
	if r.Msg.Buffer {
		entry, err = h.s.scratches.CreateBuffer(sc, r.Msg.WorkspaceId, r.Msg.InitialContent, r.Msg.Overwrite)
	} else {
		entry, err = h.s.scratches.Create(sc, r.Msg.WorkspaceId, r.Msg.Extension, r.Msg.InitialContent)
	}
	if err != nil {
		return nil, scratchError(err)
	}
	return ok(&pb.CreateScratchResponse{Entry: scratchEntryToProto(entry)})
}

// ReadScratch reads the metadata and raw content of a scratch file.
// Implements: SCR-01, SCR-02, SCR-05.
func (h scratchService) ReadScratch(_ context.Context, r req[pb.ReadScratchRequest]) (*connect.Response[pb.ReadScratchResponse], error) {
	ref, err := h.validatedScratchRef(r.Msg.Ref)
	if err != nil {
		return nil, scratchError(err)
	}
	entry, content, err := h.s.scratches.Read(ref)
	if err != nil {
		return nil, scratchError(err)
	}
	return ok(&pb.ReadScratchResponse{Entry: scratchEntryToProto(entry), Content: content})
}

// WriteScratch atomically updates the content of a scratch file.
// Implements: SCR-05.
func (h scratchService) WriteScratch(_ context.Context, r req[pb.WriteScratchRequest]) (*connect.Response[pb.WriteScratchResponse], error) {
	ref, err := h.validatedScratchRef(r.Msg.Ref)
	if err != nil {
		return nil, scratchError(err)
	}
	entry, err := h.s.scratches.Write(ref, r.Msg.Content)
	if err != nil {
		return nil, scratchError(err)
	}
	return ok(&pb.WriteScratchResponse{Entry: scratchEntryToProto(entry)})
}

// RenameScratch renames a scratch file and refreshes its extension/language.
// Implements: SCR-06.
func (h scratchService) RenameScratch(_ context.Context, r req[pb.RenameScratchRequest]) (*connect.Response[pb.RenameScratchResponse], error) {
	ref, err := h.validatedScratchRef(r.Msg.Ref)
	if err != nil {
		return nil, scratchError(err)
	}
	entry, err := h.s.scratches.Rename(ref, r.Msg.NewName)
	if err != nil {
		return nil, scratchError(err)
	}
	return ok(&pb.RenameScratchResponse{Entry: scratchEntryToProto(entry)})
}

// DeleteScratch removes a scratch file from disk.
// Implements: SCR-08.
func (h scratchService) DeleteScratch(_ context.Context, r req[pb.DeleteScratchRequest]) (*connect.Response[pb.DeleteScratchResponse], error) {
	ref, err := h.validatedScratchRef(r.Msg.Ref)
	if err != nil {
		return nil, scratchError(err)
	}
	if err := h.s.scratches.Delete(ref); err != nil {
		return nil, scratchError(err)
	}
	return ok(&pb.DeleteScratchResponse{})
}

// TransferScratch moves or copies a scratch file between Workspace and Global scopes.
// Implements: SCR-07.
func (h scratchService) TransferScratch(_ context.Context, r req[pb.TransferScratchRequest]) (*connect.Response[pb.TransferScratchResponse], error) {
	src, err := h.validatedScratchRef(r.Msg.Source)
	if err != nil {
		return nil, scratchError(err)
	}
	dstScope, err := scratchScopeFromProto(r.Msg.TargetScope)
	if err != nil {
		return nil, scratchError(err)
	}
	if err := h.s.validateScratchWorkspace(dstScope, r.Msg.TargetWorkspaceId); err != nil {
		return nil, scratchError(err)
	}
	entry, err := h.s.scratches.Transfer(src, dstScope, r.Msg.TargetWorkspaceId, r.Msg.CopyOnly)
	if err != nil {
		return nil, scratchError(err)
	}
	return ok(&pb.TransferScratchResponse{Entry: scratchEntryToProto(entry)})
}

// PromoteScratch moves or copies a scratch file atomically into a workspace repository.
// Implements: SCR-07.
func (h scratchService) PromoteScratch(ctx context.Context, r req[pb.PromoteScratchRequest]) (*connect.Response[pb.PromoteScratchResponse], error) {
	ref, err := h.validatedScratchRef(r.Msg.Ref)
	if err != nil {
		return nil, scratchError(err)
	}
	if config.IsScratchWorkspace(h.s.configDir, r.Msg.WorkspaceId) {
		return nil, scratchError(fmt.Errorf("%w: scratch-workspace cannot be promoted into", scratch.ErrInvalidWorkspace))
	}
	w, err := h.s.workspace(ctx, r.Msg.WorkspaceId)
	if err != nil {
		return nil, err
	}
	rel, slash, err := validatePromoteTargetPath(r.Msg.TargetRelativePath)
	if err != nil {
		return nil, err
	}
	_, data, err := h.s.scratches.Read(ref)
	if err != nil {
		return nil, scratchError(err)
	}
	if err := writePromotedFile(ctx, w, rel, slash, data); err != nil {
		return nil, err
	}
	if !r.Msg.CopyOnly {
		if err := h.s.scratches.Delete(ref); err != nil {
			return nil, scratchError(err)
		}
	}
	return ok(&pb.PromoteScratchResponse{WorkspaceRelativePath: slash})
}

func (h scratchService) validatedScratchRef(r *pb.ScratchRef) (scratch.Ref, error) {
	ref, err := scratchRefFromProto(r)
	if err != nil {
		return scratch.Ref{}, err
	}
	if err := h.s.validateScratchWorkspace(ref.Scope, ref.WorkspaceID); err != nil {
		return scratch.Ref{}, err
	}
	return ref, nil
}

func writePromotedFile(ctx context.Context, w *workspace, rel, slash string, data []byte) error {
	if w.Tools().Workspace().UserIsReadOnly(slash) {
		return apiError(connect.CodeFailedPrecondition, "READ_ONLY", fmt.Errorf("%w: %s", tools.ErrReadOnlyPath, slash))
	}
	if err := checkPromoteTarget(w.Dir(), rel); err != nil {
		return err
	}
	if _, err := w.WriteBinaryFile(ctx, slash, data, ""); err != nil {
		return promoteWriteError(slash, err)
	}
	return nil
}

func promoteWriteError(slash string, err error) error {
	var changed *engine.FileChangedError
	if errors.As(err, &changed) {
		return apiError(connect.CodeAlreadyExists, "FILE_EXISTS", fmt.Errorf("destination %q already exists", slash))
	}
	return fileError(err)
}

func validatePromoteTargetPath(raw string) (string, string, error) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", "", apiError(connect.CodeInvalidArgument, "BAD_PATH", errors.New("target_relative_path is required"))
	}
	if filepath.IsAbs(raw) || tools.IsAbsExternalPath(raw) {
		return "", "", apiError(connect.CodeInvalidArgument, "BAD_PATH", fmt.Errorf("target path %q must be relative to the workspace", raw))
	}
	rel, err := tools.UserPath(raw)
	if err != nil {
		return "", "", apiError(connect.CodeInvalidArgument, "BAD_PATH", err)
	}
	if rel == "." || rel == "" {
		return "", "", apiError(connect.CodeInvalidArgument, "BAD_PATH", errors.New("target_relative_path must name a file"))
	}
	slash := filepath.ToSlash(rel)
	for _, part := range strings.Split(slash, "/") {
		if tools.IsGitPathComponent(part) {
			return "", "", apiError(connect.CodeInvalidArgument, "BAD_PATH", tools.ErrGitDir)
		}
	}
	return rel, slash, nil
}

func checkPromoteTarget(rootDir, rel string) error {
	slash := filepath.ToSlash(rel)
	parts := strings.Split(slash, "/")
	cur := rootDir
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return fileError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return apiError(connect.CodeInvalidArgument, "BAD_PATH", fmt.Errorf("target path %q traverses or targets a symlink", slash))
		}
		if i == len(parts)-1 {
			return apiError(connect.CodeAlreadyExists, "FILE_EXISTS", fmt.Errorf("destination %q already exists", slash))
		}
		if !info.IsDir() {
			return apiError(connect.CodeInvalidArgument, "BAD_PATH", fmt.Errorf("parent %q is not a directory", strings.Join(parts[:i+1], "/")))
		}
	}
	return nil
}

// WatchScratches streams filesystem change events for workspace and global scratches.
// Implements: SCR-05, SCR-06, SCR-08.
func (h scratchService) WatchScratches(ctx context.Context, r req[pb.WatchScratchesRequest], stream *connect.ServerStream[pb.WatchScratchesResponse]) error {
	if r.Msg.WorkspaceId != "" {
		if err := h.s.validateScratchWorkspace(scratch.ScopeWorkspace, r.Msg.WorkspaceId); err != nil {
			return scratchError(err)
		}
	}
	if !h.s.acquireScratchWatch() {
		return apiError(connect.CodeResourceExhausted, "TOO_MANY_SCRATCH_WATCHERS", errors.New("too many active scratch watch streams"))
	}
	defer h.s.releaseScratchWatch()

	err := h.s.scratches.Watch(ctx, r.Msg.WorkspaceId, func(ev scratch.WatchEvent) error {
		return stream.Send(&pb.WatchScratchesResponse{
			Type:  scratchEventTypeToProto(ev.Type),
			Entry: scratchEntryToProto(ev.Entry),
		})
	})
	if err != nil {
		return scratchError(err)
	}
	return nil
}
