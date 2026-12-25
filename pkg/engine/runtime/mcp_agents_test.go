// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/tool/mcptoolset"
)

func inMemoryServer(t *testing.T, name string) *mcptoolset.Config {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: name}, func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil, nil
	})
	ct, st := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ss, err := server.Connect(ctx, st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { ss.Close() }) // ends the client session over the pipe too
	return &mcptoolset.Config{Transport: ct}
}

func TestMCPToolsReachChosenSubAgentOnly(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{}, textContent("root reply"), textContent("kitten reply"))
	ts, err := mcptoolset.New(*inMemoryServer(t, "run_e2e_tests"))
	require.NoError(t, err)
	f.tools.SetMCP(tools.NewMCPManagerFromToolsets([]tools.MCPToolset{{
		Config: config.MCPServerConfig{Name: "sentinel", Agents: []string{"sentinel"}, Prefix: "sentinel"}, Toolset: ts,
	}}, nil))
	require.NoError(t, f.eng.Rebuild(context.Background()))

	_, err = collect(t, f.eng, "s", "hello")
	require.NoError(t, err)
	_, ok := f.llm.Requests[0].Tools["sentinel__run_e2e_tests"]
	assert.False(t, ok, "primary agent was offered a server scoped to sentinel")
	_, err = f.eng.InvokeSubagent(context.Background(), "sentinel", "run the tests")
	require.NoError(t, err)
	_, ok = f.llm.Requests[1].Tools["sentinel__run_e2e_tests"]
	assert.True(t, ok, "sentinel not offered its MCP tool; tools: %v", keys(f.llm.Requests[1].Tools))
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
