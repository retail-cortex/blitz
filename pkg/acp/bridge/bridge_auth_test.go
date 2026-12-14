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

package bridge

import (
	"context"
	"encoding/json"
	"testing"

	"connectrpc.com/connect"
	acp "github.com/coder/acp-go-sdk"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertAuthRequiredWithTerminalMethod(t *testing.T, err error) {
	t.Helper()
	var re *acp.RequestError
	require.ErrorAs(t, err, &re)
	assert.Equal(t, -32000, re.Code)

	var data struct {
		AuthMethods []acp.AuthMethod `json:"authMethods"`
	}
	require.NoError(t, json.Unmarshal(re.Data, &data))
	require.Len(t, data.AuthMethods, 1)
	require.NotNil(t, data.AuthMethods[0].Terminal)
	assert.Equal(t, authMethodBlitzLogin, data.AuthMethods[0].Terminal.Id)
	assert.Equal(t, "terminal", data.AuthMethods[0].Terminal.Type)
	assert.Equal(t, []string{"login"}, data.AuthMethods[0].Terminal.Args)
}

// TestACPInitializeAuthMethodsNegotiation verifies that Initialize advertises
// terminal auth (blitz-login) when either clientCapabilities.auth.terminal or
// clientCapabilities._meta["terminal-auth"] is true, and falls back to the
// local agent auth method otherwise (Implements: ACP-02).
func TestACPInitializeAuthMethodsNegotiation(t *testing.T) {
	cases := []struct {
		name  string
		caps  acp.ClientCapabilities
		check func(*testing.T, []acp.AuthMethod)
	}{
		{
			name: "standard auth.terminal capability",
			caps: acp.ClientCapabilities{
				Auth: acp.AuthCapabilities{Terminal: true},
			},
			check: func(t *testing.T, methods []acp.AuthMethod) {
				require.Len(t, methods, 1)
				require.NotNil(t, methods[0].Terminal)
				assert.Equal(t, authMethodBlitzLogin, methods[0].Terminal.Id)
				assert.Equal(t, "terminal", methods[0].Terminal.Type)
				assert.Equal(t, []string{"login"}, methods[0].Terminal.Args)
			},
		},
		{
			name: "registry client _meta terminal-auth capability",
			caps: acp.ClientCapabilities{
				Terminal: true,
				Meta:     acp.Meta{"terminal-auth": json.RawMessage("true")},
			},
			check: func(t *testing.T, methods []acp.AuthMethod) {
				require.Len(t, methods, 1)
				require.NotNil(t, methods[0].Terminal)
				assert.Equal(t, authMethodBlitzLogin, methods[0].Terminal.Id)
				assert.Equal(t, "terminal", methods[0].Terminal.Type)
				assert.Equal(t, []string{"login"}, methods[0].Terminal.Args)
			},
		},
		{
			name: "without terminal auth advertises local agent method",
			caps: acp.ClientCapabilities{Terminal: true},
			check: func(t *testing.T, methods []acp.AuthMethod) {
				require.Len(t, methods, 1)
				assert.Nil(t, methods[0].Terminal)
				require.NotNil(t, methods[0].Agent)
				assert.Equal(t, authMethodLocal, methods[0].Agent.Id)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := startACPHarnessWithAuth(t, false, nil)
			resp, err := h.conn.Initialize(context.Background(), acp.InitializeRequest{
				ProtocolVersion:    acp.ProtocolVersionNumber,
				ClientCapabilities: tc.caps,
			})
			require.NoError(t, err)
			tc.check(t, resp.AuthMethods)
		})
	}
}

// TestACPAuthRequiredGatingAndRecovery verifies that an unconfigured daemon
// gates session/new, session/prompt, and authenticate with AUTH_REQUIRED
// (-32000) carrying authMethods, and succeeds once a provider is configured
// (Implements: ACP-02).
func TestACPAuthRequiredGatingAndRecovery(t *testing.T) {
	h := startACPHarnessWithAuth(t, false, nil, modelText("Authenticated!"))
	ctx := context.Background()

	// Initialize with the ACP registry client's _meta["terminal-auth"] payload.
	initResp, err := h.conn.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientCapabilities: acp.ClientCapabilities{
			Terminal: true,
			Meta:     acp.Meta{"terminal-auth": json.RawMessage("true")},
		},
	})
	require.NoError(t, err)
	require.Len(t, initResp.AuthMethods, 1)
	require.NotNil(t, initResp.AuthMethods[0].Terminal)

	// Unconfigured: session/new, session/prompt, and authenticate all return -32000.
	_, err = h.conn.NewSession(ctx, acp.NewSessionRequest{
		Cwd:        h.workspaceDir,
		McpServers: []acp.McpServer{},
	})
	assertAuthRequiredWithTerminalMethod(t, err)

	_, err = h.conn.Prompt(ctx, acp.PromptRequest{
		SessionId: "s-unauth",
		Prompt:    []acp.ContentBlock{acp.TextBlock("hello")},
	})
	assertAuthRequiredWithTerminalMethod(t, err)

	_, err = h.conn.Authenticate(ctx, acp.AuthenticateRequest{MethodId: authMethodLocal})
	assertAuthRequiredWithTerminalMethod(t, err)

	_, err = h.conn.Authenticate(ctx, acp.AuthenticateRequest{MethodId: authMethodEnterprise})
	assertAuthRequiredWithTerminalMethod(t, err)

	// Unknown auth method is rejected with InvalidParams (-32602).
	_, err = h.conn.Authenticate(ctx, acp.AuthenticateRequest{MethodId: "nonexistent"})
	var invalidErr *acp.RequestError
	require.ErrorAs(t, err, &invalidErr)
	assert.Equal(t, -32602, invalidErr.Code)

	// Configure a provider (simulating `blitz login` saving ollama or an API key).
	_, err = h.configClient.SetProvider(ctx, connect.NewRequest(&pb.SetProviderRequest{
		Provider: "ollama",
	}))
	require.NoError(t, err)

	// Now authenticate, session/new, and session/prompt all succeed.
	_, err = h.conn.Authenticate(ctx, acp.AuthenticateRequest{MethodId: authMethodLocal})
	require.NoError(t, err)

	sess, err := h.conn.NewSession(ctx, acp.NewSessionRequest{
		Cwd:        h.workspaceDir,
		McpServers: []acp.McpServer{},
	})
	require.NoError(t, err)
	require.NotEmpty(t, sess.SessionId)

	promptResp, err := h.conn.Prompt(ctx, acp.PromptRequest{
		SessionId: sess.SessionId,
		Prompt:    []acp.ContentBlock{acp.TextBlock("hello")},
	})
	require.NoError(t, err)
	assert.Equal(t, acp.StopReasonEndTurn, promptResp.StopReason)
}
