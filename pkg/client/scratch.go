// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/socket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// ScratchClient wraps blitz.v1.ScratchService over a Connect HTTP client for
// workspace-scoped and global persistent scratch files
// (.agents/specs/020-scratch-pad.md; Implements: SCR-01, SCR-02, SCR-03, §5.2).
type ScratchClient struct {
	c pb.ScratchServiceClient
}

// AttachScratch reaches the service's ScratchService listening on sock
// (Implements: SCR-01, SCR-02, §5.2).
func AttachScratch(sock string) *ScratchClient {
	return AttachScratchHTTP(socket.Client(sock), socket.BaseURL)
}

// AttachScratchHTTP is AttachScratch over any HTTP client, e.g. in tests.
func AttachScratchHTTP(hc connect.HTTPClient, baseURL string) *ScratchClient {
	return &ScratchClient{c: pb.NewScratchServiceClient(hc, baseURL)}
}

// ListScratches lists scratch files in scope (workspaceID required when scope
// is SCRATCH_SCOPE_WORKSPACE). Implements: SCR-01, SCR-02, SCR-09, §5.2.
func (s *ScratchClient) ListScratches(ctx context.Context, scope pb.ScratchScope, workspaceID string) ([]*pb.ScratchEntry, error) {
	res, err := s.c.ListScratches(ctx, connect.NewRequest(&pb.ListScratchesRequest{
		Scope:       scope,
		WorkspaceId: workspaceID,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return res.Msg.Entries, nil
}

// CreateScratch creates the next auto-numbered typed scratch file or rotating
// plain-text buffer in scope. Implements: SCR-01, SCR-02, SCR-03, SCR-04, SCR-10, §5.2.
func (s *ScratchClient) CreateScratch(ctx context.Context, scope pb.ScratchScope, workspaceID, ext string, initialContent []byte, buffer, overwrite bool) (*pb.ScratchEntry, error) {
	res, err := s.c.CreateScratch(ctx, connect.NewRequest(&pb.CreateScratchRequest{
		Scope:          scope,
		WorkspaceId:    workspaceID,
		Extension:      ext,
		InitialContent: initialContent,
		Buffer:         buffer,
		Overwrite:      overwrite,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return res.Msg.Entry, nil
}

// ReadScratch reads the metadata and raw content of the scratch file named by
// ref. Implements: SCR-01, SCR-02, SCR-05, §5.2.
func (s *ScratchClient) ReadScratch(ctx context.Context, ref *pb.ScratchRef) (*pb.ScratchEntry, []byte, error) {
	res, err := s.c.ReadScratch(ctx, connect.NewRequest(&pb.ReadScratchRequest{Ref: ref}))
	if err != nil {
		return nil, nil, fromAPI(err)
	}
	return res.Msg.Entry, res.Msg.Content, nil
}

// WriteScratch replaces the contents of the scratch file named by ref.
// Implements: SCR-05, §5.2.
func (s *ScratchClient) WriteScratch(ctx context.Context, ref *pb.ScratchRef, content []byte) (*pb.ScratchEntry, error) {
	res, err := s.c.WriteScratch(ctx, connect.NewRequest(&pb.WriteScratchRequest{
		Ref:     ref,
		Content: content,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return res.Msg.Entry, nil
}

// RenameScratch renames the scratch file named by ref to newName, updating its
// extension and language ID when changed. Implements: SCR-06, §5.2.
func (s *ScratchClient) RenameScratch(ctx context.Context, ref *pb.ScratchRef, newName string) (*pb.ScratchEntry, error) {
	res, err := s.c.RenameScratch(ctx, connect.NewRequest(&pb.RenameScratchRequest{
		Ref:     ref,
		NewName: newName,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return res.Msg.Entry, nil
}

// DeleteScratch deletes the scratch file named by ref from disk.
// Implements: SCR-08, §5.2.
func (s *ScratchClient) DeleteScratch(ctx context.Context, ref *pb.ScratchRef) error {
	_, err := s.c.DeleteScratch(ctx, connect.NewRequest(&pb.DeleteScratchRequest{Ref: ref}))
	return fromAPI(err)
}

// TransferScratch moves (or copies when copyOnly is true) a scratch file
// between Workspace and Global scopes. Implements: SCR-07, §5.2.
func (s *ScratchClient) TransferScratch(ctx context.Context, src *pb.ScratchRef, targetScope pb.ScratchScope, targetWorkspaceID string, copyOnly bool) (*pb.ScratchEntry, error) {
	res, err := s.c.TransferScratch(ctx, connect.NewRequest(&pb.TransferScratchRequest{
		Source:            src,
		TargetScope:       targetScope,
		TargetWorkspaceId: targetWorkspaceID,
		CopyOnly:          copyOnly,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return res.Msg.Entry, nil
}

// PromoteScratch moves (or copies when copyOnly is true) a scratch file into
// targetRelPath inside workspaceID's repository, returning the workspace-relative
// path written. Implements: SCR-07, §5.2.
func (s *ScratchClient) PromoteScratch(ctx context.Context, ref *pb.ScratchRef, workspaceID, targetRelPath string, copyOnly bool) (string, error) {
	res, err := s.c.PromoteScratch(ctx, connect.NewRequest(&pb.PromoteScratchRequest{
		Ref:                ref,
		WorkspaceId:        workspaceID,
		TargetRelativePath: targetRelPath,
		CopyOnly:           copyOnly,
	}))
	if err != nil {
		return "", fromAPI(err)
	}
	return res.Msg.WorkspaceRelativePath, nil
}
