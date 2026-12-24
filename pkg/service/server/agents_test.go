// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentFilesErrorsAndThinkingBudget(t *testing.T) {
	c, _ := serve(t, nil)
	ctx := context.Background()
	ws := t.TempDir()

	t.Run("SetAgentEnabled invalid workspace", func(t *testing.T) {
		_, err := c.workspaces.SetAgentEnabled(ctx, connect.NewRequest(&pb.SetAgentEnabledRequest{
			Workspace: "relative",
			Name:      "helper",
			Enabled:   true,
		}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})

	t.Run("SaveAgentFile nil agent", func(t *testing.T) {
		_, err := c.workspaces.SaveAgentFile(ctx, connect.NewRequest(&pb.SaveAgentFileRequest{
			Workspace: ws,
			Scope:     pb.AgentScope_AGENT_SCOPE_WORKSPACE,
		}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})

	t.Run("ThinkingBudget round-trip", func(t *testing.T) {
		budget := int32(2048)
		saved, err := c.workspaces.SaveAgentFile(ctx, connect.NewRequest(&pb.SaveAgentFileRequest{
			Workspace: ws,
			Scope:     pb.AgentScope_AGENT_SCOPE_WORKSPACE,
			Agent: &pb.AgentDefinition{
				Name:           "thinker",
				Description:    "Thinks deeply",
				Prompt:         "Think carefully.",
				ThinkingBudget: &budget,
			},
		}))
		require.NoError(t, err)
		require.NotNil(t, saved.Msg.File)
		require.NotNil(t, saved.Msg.File.Agent.ThinkingBudget)
		assert.Equal(t, int32(2048), *saved.Msg.File.Agent.ThinkingBudget)

		listed, err := c.workspaces.ListAgentFiles(ctx, connect.NewRequest(&pb.ListAgentFilesRequest{
			Workspace: ws,
			Scope:     pb.AgentScope_AGENT_SCOPE_WORKSPACE,
		}))
		require.NoError(t, err)
		require.Len(t, listed.Msg.Files, 1)
		require.NotNil(t, listed.Msg.Files[0].Agent.ThinkingBudget)
		assert.Equal(t, int32(2048), *listed.Msg.Files[0].Agent.ThinkingBudget)
	})

	t.Run("unreadable agents dir fails ListAgentFiles and SaveAgentFile", func(t *testing.T) {
		badWS := t.TempDir()
		agentsPath := filepath.Join(badWS, config.ProjectAgentsDir)
		require.NoError(t, os.MkdirAll(agentsPath, 0o700))
		require.NoError(t, os.Chmod(agentsPath, 0o000))
		t.Cleanup(func() { _ = os.Chmod(agentsPath, 0o700) })

		_, err := c.workspaces.ListAgentFiles(ctx, connect.NewRequest(&pb.ListAgentFilesRequest{
			Workspace: badWS,
			Scope:     pb.AgentScope_AGENT_SCOPE_WORKSPACE,
		}))
		assert.Error(t, err)

		_, err = c.workspaces.SaveAgentFile(ctx, connect.NewRequest(&pb.SaveAgentFileRequest{
			Workspace: badWS,
			Scope:     pb.AgentScope_AGENT_SCOPE_WORKSPACE,
			Agent:     &pb.AgentDefinition{Name: "a1", Description: "d", Prompt: "p"},
		}))
		assert.Error(t, err)
	})
}
