// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Proves REV-03 and REV-04: WorkspaceService RPCs list, add, and resolve
// persisted spec review comments in .agents/.ledger/, and VerifySpec surfaces
// unresolved blocking comments.
func TestSpecReviewCommentRPCs(t *testing.T) {
	c, _ := serve(t, nil)
	dir := t.TempDir()
	specDir := filepath.Join(dir, ".agents", "specs")
	require.NoError(t, os.MkdirAll(specDir, 0o755))
	specPath := ".agents/specs/010-review.md"
	require.NoError(t, os.WriteFile(filepath.Join(specDir, "010-review.md"), []byte("# 010. Review\nStatus: approved\n- **REV-01** Support inline comments.\nDone when: tests pass.\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main // REV-01\n"), 0o644))

	ctx := context.Background()

	// Invalid workspace & validation errors (REV-03).
	for name, call := range map[string]func() error{
		"ListSpecComments/bad-ws": func() error {
			_, err := c.workspaces.ListSpecComments(ctx, connect.NewRequest(&pb.ListSpecCommentsRequest{Workspace: "relative"}))
			return err
		},
		"AddSpecComment/bad-ws": func() error {
			_, err := c.workspaces.AddSpecComment(ctx, connect.NewRequest(&pb.AddSpecCommentRequest{Workspace: "relative"}))
			return err
		},
		"ResolveSpecComment/bad-ws": func() error {
			_, err := c.workspaces.ResolveSpecComment(ctx, connect.NewRequest(&pb.ResolveSpecCommentRequest{Workspace: "relative"}))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(call()))
		})
	}

	_, err := c.workspaces.AddSpecComment(ctx, connect.NewRequest(&pb.AddSpecCommentRequest{Workspace: dir, Path: specPath, Body: "  "}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = c.workspaces.ListSpecComments(ctx, connect.NewRequest(&pb.ListSpecCommentsRequest{Workspace: dir, Path: "not-a-spec.md"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = c.workspaces.ResolveSpecComment(ctx, connect.NewRequest(&pb.ResolveSpecCommentRequest{Workspace: dir, Path: specPath, Id: "missing", Resolved: true}))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	// Add blocking comment (REV-03).
	added, err := c.workspaces.AddSpecComment(ctx, connect.NewRequest(&pb.AddSpecCommentRequest{
		Workspace:     dir,
		Path:          specPath,
		RequirementId: "REV-01",
		StartLine:     3,
		EndLine:       3,
		Snippet:       "- **REV-01** Support inline comments.",
		Body:          "Specify attachment format.",
		Author:        "reviewer",
		Blocking:      true,
	}))
	require.NoError(t, err)
	cm := added.Msg.Comment
	require.NotNil(t, cm)
	assert.NotEmpty(t, cm.Id)
	assert.Equal(t, "010-review.md", cm.Spec)
	assert.Equal(t, "REV-01", cm.RequirementId)
	assert.True(t, cm.Blocking)
	assert.False(t, cm.Resolved)
	assert.NotNil(t, cm.CreatedAt)

	// ListSpecs reflects unresolved & blocking counts (REV-04).
	specsRes, err := c.workspaces.ListSpecs(ctx, connect.NewRequest(&pb.ListSpecsRequest{Workspace: dir}))
	require.NoError(t, err)
	require.Len(t, specsRes.Msg.Specs, 1)
	assert.EqualValues(t, 1, specsRes.Msg.Specs[0].UnresolvedComments)
	assert.EqualValues(t, 1, specsRes.Msg.Specs[0].BlockingComments)

	// VerifySpec surfaces unresolved blocking comment (REV-04).
	ver, err := c.workspaces.VerifySpec(ctx, connect.NewRequest(&pb.VerifySpecRequest{Workspace: dir, Path: specPath}))
	require.NoError(t, err)
	require.Len(t, ver.Msg.BlockingComments, 1)
	assert.Equal(t, cm.Id, ver.Msg.BlockingComments[0].Id)

	// List comments returns it.
	listed, err := c.workspaces.ListSpecComments(ctx, connect.NewRequest(&pb.ListSpecCommentsRequest{Workspace: dir, Path: specPath, IncludeResolved: false}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.Comments, 1)

	// Resolve comment -> hidden from unresolved list and clears VerifySpec blocking list (REV-03, REV-04).
	resolved, err := c.workspaces.ResolveSpecComment(ctx, connect.NewRequest(&pb.ResolveSpecCommentRequest{
		Workspace:  dir,
		Path:       specPath,
		Id:         cm.Id,
		Resolved:   true,
		Resolution: "Reused review_comment attachment",
	}))
	require.NoError(t, err)
	assert.True(t, resolved.Msg.Comment.Resolved)
	assert.Equal(t, "Reused review_comment attachment", resolved.Msg.Comment.Resolution)
	assert.NotNil(t, resolved.Msg.Comment.ResolvedAt)

	openRes, err := c.workspaces.ListSpecComments(ctx, connect.NewRequest(&pb.ListSpecCommentsRequest{Workspace: dir, Path: specPath, IncludeResolved: false}))
	require.NoError(t, err)
	assert.Empty(t, openRes.Msg.Comments)

	allRes, err := c.workspaces.ListSpecComments(ctx, connect.NewRequest(&pb.ListSpecCommentsRequest{Workspace: dir, Path: specPath, IncludeResolved: true}))
	require.NoError(t, err)
	require.Len(t, allRes.Msg.Comments, 1)

	ver, err = c.workspaces.VerifySpec(ctx, connect.NewRequest(&pb.VerifySpecRequest{Workspace: dir, Path: specPath}))
	require.NoError(t, err)
	assert.Empty(t, ver.Msg.BlockingComments)
}
