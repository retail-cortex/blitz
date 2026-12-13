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
	"fmt"
	"strings"

	"connectrpc.com/connect"
	acp "github.com/coder/acp-go-sdk"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

const (
	authMethodBlitzLogin = acp.AuthMethodId("blitz-login")
	authMethodLocal      = acp.AuthMethodId("local")
	authMethodEnterprise = acp.AuthMethodId("enterprise")
)

// supportsTerminalAuth detects whether the ACP client advertises terminal auth
// via either the standard clientCapabilities.auth.terminal flag or the
// agentclientprotocol/registry client's _meta["terminal-auth"] flag
// (Implements: ACP-02).
func supportsTerminalAuth(caps acp.ClientCapabilities) bool {
	if caps.Auth.Terminal {
		return true
	}
	var enabled bool
	if err := caps.Meta.Get("terminal-auth", &enabled); err == nil && enabled {
		return true
	}
	return false
}

// authMethodsForCaps builds the ACP AuthMethods list advertised in Initialize
// and AUTH_REQUIRED (-32000) responses for caps (Implements: ACP-02).
func authMethodsForCaps(caps acp.ClientCapabilities) []acp.AuthMethod {
	if supportsTerminalAuth(caps) {
		return []acp.AuthMethod{
			{
				Terminal: &acp.AuthMethodTerminalInline{
					Id:          authMethodBlitzLogin,
					Name:        "Sign in or configure provider",
					Description: acp.Ptr("Interactive terminal setup for API keys, cloud sign-in, Ollama, or Enterprise"),
					Type:        "terminal",
					Args:        []string{"login"},
				},
			},
		}
	}
	return []acp.AuthMethod{
		{
			Agent: &acp.AuthMethodAgent{
				Id:          authMethodLocal,
				Name:        "Use local Blitz configuration",
				Description: acp.Ptr("Verify an existing local provider, API key, or Enterprise sign-in (configure with `blitz login`)"),
			},
		},
	}
}

// CheckAuth verifies via blitzd's ConfigService that at least one usable LLM
// provider or signed-in Enterprise connection is configured. When Config is
// nil (such as in unit tests that omit it) or DescribeConfig is unavailable,
// CheckAuth succeeds without gating (Implements: ACP-02).
func (c *Core) CheckAuth(ctx context.Context, cwd string) error {
	if c == nil || c.clients.Config == nil {
		return nil
	}

	globalChecked, globalReady := c.describeScopeReady(ctx, "")
	if globalReady {
		return nil
	}

	wsChecked := false
	if dir, err := c.resolveCwd(cwd); err == nil && dir != "" {
		var wsReady bool
		wsChecked, wsReady = c.describeScopeReady(ctx, dir)
		if wsReady {
			return nil
		}
	}
	if !globalChecked && !wsChecked {
		return nil
	}

	entResp, err := c.clients.Config.GetEnterprise(ctx, connect.NewRequest(&pb.GetEnterpriseRequest{}))
	if err == nil && entResp != nil && entResp.Msg.GetState().GetSignedIn() {
		return nil
	}
	return ErrAuthRequired
}

func (c *Core) describeScopeReady(ctx context.Context, workspace string) (checked, ready bool) {
	resp, err := c.clients.Config.DescribeConfig(ctx, connect.NewRequest(&pb.DescribeConfigRequest{
		Workspace: workspace,
	}))
	if err != nil || resp == nil || resp.Msg == nil {
		return false, false
	}
	return true, describeHasReadyProvider(resp.Msg)
}

// AuthenticateEnterprise verifies or triggers an Enterprise sign-in through
// blitzd's ConfigService (Implements: ACP-02).
func (c *Core) AuthenticateEnterprise(ctx context.Context) error {
	if c == nil || c.clients.Config == nil {
		return nil
	}
	entResp, err := c.clients.Config.GetEnterprise(ctx, connect.NewRequest(&pb.GetEnterpriseRequest{}))
	if err != nil {
		return fmt.Errorf("get enterprise state: %w", err)
	}
	st := entResp.Msg.GetState()
	if st.GetSignedIn() {
		return nil
	}
	if strings.TrimSpace(st.GetUrl()) == "" {
		return ErrAuthRequired
	}
	stream, err := c.clients.Config.EnterpriseSignIn(ctx, connect.NewRequest(&pb.EnterpriseSignInRequest{
		Device: false,
	}))
	if err != nil {
		return fmt.Errorf("enterprise sign-in: %w", err)
	}
	defer func() { _ = stream.Close() }()

	for stream.Receive() {
		msg := stream.Msg()
		if msg.GetDone() && msg.GetState().GetSignedIn() {
			return nil
		}
	}
	if err := stream.Err(); err != nil {
		return fmt.Errorf("enterprise sign-in: %w", err)
	}
	return ErrAuthRequired
}

// describeHasReadyProvider reports whether a DescribeConfigResponse indicates
// at least one configured, usable LLM provider (API key/env/ADC/OAuth, local
// Ollama, cloud credential-chain provider, or custom API gateway).
func describeHasReadyProvider(resp *pb.DescribeConfigResponse) bool {
	if resp == nil {
		return false
	}
	for _, p := range resp.GetProviders() {
		if providerConfigReady(p) {
			return true
		}
	}
	if isKeylessProvider(resp.GetProvider()) {
		return true
	}
	for _, p := range resp.GetActiveProviders() {
		if isKeylessProvider(p) {
			return true
		}
	}
	for p, m := range resp.GetModels() {
		if isKeylessProvider(p) && strings.TrimSpace(m) != "" {
			return true
		}
	}
	if api := resp.GetApi(); api != nil && strings.TrimSpace(api.GetBaseUrl()) != "" {
		return true
	}
	return false
}

func providerConfigReady(p *pb.ProviderConfig) bool {
	if p == nil {
		return false
	}
	if ks := p.GetKeySource(); ks != pb.KeySource_KEY_SOURCE_UNSPECIFIED && ks != pb.KeySource_KEY_SOURCE_NONE && !p.GetKeyMissing() {
		return true
	}
	if auth := strings.ToLower(strings.TrimSpace(p.GetAuth())); auth != "" && auth != "api_key" {
		return true
	}
	return false
}

func isKeylessProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "ollama", "bedrock", "azure", "vertex-anthropic", "antigravity", "claude-acp":
		return true
	default:
		return false
	}
}
