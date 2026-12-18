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

// Proves STWD-01 and STWD-02: WorkspaceService.StewardSpecs exposes structured
// findings, drift, and summary over Connect RPC.
func TestStewardSpecsRPC(t *testing.T) {
	c, _ := serve(t, nil)
	ctx := context.Background()

	_, err := c.workspaces.StewardSpecs(ctx, connect.NewRequest(&pb.StewardSpecsRequest{Workspace: "relative"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	dir := t.TempDir()
	specDir := filepath.Join(dir, ".agents", "specs")
	require.NoError(t, os.MkdirAll(specDir, 0o755))
	specPath := ".agents/specs/011-steward.md"
	require.NoError(t, os.WriteFile(filepath.Join(specDir, "011-steward.md"), []byte("# 011. Steward\nStatus: approved\n- **STWD-01** Structured report.\nDone when: tests pass.\n"), 0o644))

	// Untraced requirement fails steward.
	res, err := c.workspaces.StewardSpecs(ctx, connect.NewRequest(&pb.StewardSpecsRequest{
		Workspace: dir,
		Paths:     []string{specPath},
		Critique:  "off",
	}))
	require.NoError(t, err)
	require.NotNil(t, res.Msg.Summary)
	assert.False(t, res.Msg.Summary.Passed)
	assert.EqualValues(t, 1, res.Msg.Summary.UntracedCount)
	require.Len(t, res.Msg.Findings, 1)
	assert.Equal(t, "missing-traceability", res.Msg.Findings[0].Code)

	// Trace requirement -> passes steward.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main // STWD-01\n"), 0o644))
	res, err = c.workspaces.StewardSpecs(ctx, connect.NewRequest(&pb.StewardSpecsRequest{
		Workspace: dir,
		Paths:     []string{specPath},
		Critique:  "off",
	}))
	require.NoError(t, err)
	require.NotNil(t, res.Msg.Summary)
	assert.True(t, res.Msg.Summary.Passed)
	assert.Empty(t, res.Msg.Findings)

	// Invalid spec path surfaces as CodeInvalidArgument via specError.
	_, err = c.workspaces.StewardSpecs(ctx, connect.NewRequest(&pb.StewardSpecsRequest{
		Workspace: dir,
		Paths:     []string{".agents/specs/README.md"},
		Critique:  "off",
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}
