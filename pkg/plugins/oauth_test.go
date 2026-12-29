// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReadOAuthManifest verifies parsing of [[oauth]] in plugin.toml and
// oauth = [...] across cli.toml, hooks.toml, and mcp.toml (Implements: OAUTH-09, OAUTH-10).
func TestReadOAuthManifest(t *testing.T) {
	t.Parallel()

	dir := files(t, t.TempDir(), map[string]string{
		"plugin.toml": `name = "mail-kit"
version = "1.0.0"
description = "Gmail and Slack helper"

[[oauth]]
provider = "google"
scopes = ["https://www.googleapis.com/auth/gmail.readonly", "email"]
required = true
reason = "Read email threads"

[[oauth]]
provider = "slack"
scopes = ["chat:write"]
required = false
reason = "Post optional notifications"
`,
		"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"

[[commands]]
name = "inbox"
summary = "List unread emails"
network = true
oauth = ["google"]

[[commands]]
name = "status"
summary = "Show local status"
network = false
`,
		"cli/main.py": "print('ok')\n",
		"hooks.toml": `[[pre_tool]]
command = "${BLITZ_PLUGIN_ROOT}/hook.sh"
oauth = ["google"]

[[post_tool]]
type = "http"
url = "https://example.com/hook"
oauth = ["slack"]
[post_tool.headers]
Authorization = "Bearer {oauth:slack}"
`,
		"mcp.toml": `[[servers]]
name = "gmail-mcp"
command = "${BLITZ_PLUGIN_ROOT}/mcp-server"
oauth = ["google"]

[[servers]]
name = "slack-http"
url = "https://mcp.example.com/slack"
oauth = ["slack"]
[servers.headers]
Authorization = "Bearer {oauth:slack}"
`,
	})

	p, err := Read(dir)
	require.NoError(t, err)

	require.Len(t, p.OAuth, 2)
	assert.Equal(t, OAuthRequirement{
		Provider: "google",
		Scopes:   []string{"https://www.googleapis.com/auth/gmail.readonly", "email"},
		Required: true,
		Reason:   "Read email threads",
	}, p.OAuth[0])
	assert.Equal(t, OAuthRequirement{
		Provider: "slack",
		Scopes:   []string{"chat:write"},
		Required: false,
		Reason:   "Post optional notifications",
	}, p.OAuth[1])

	byProvider := p.OAuthByProvider()
	assert.Len(t, byProvider, 2)
	assert.True(t, byProvider["google"].Required)
	assert.False(t, byProvider["slack"].Required)

	require.NotNil(t, p.CLI)
	cmd, ok := p.CLI.Command("inbox")
	require.True(t, ok)
	assert.Equal(t, []string{"google"}, cmd.OAuth)
	assert.True(t, cmd.Network)

	require.Len(t, p.Hooks.PreTool, 1)
	assert.Equal(t, []string{"google"}, p.Hooks.PreTool[0].OAuth)
	require.Len(t, p.Hooks.PostTool, 1)
	assert.Equal(t, []string{"slack"}, p.Hooks.PostTool[0].OAuth)

	require.Len(t, p.MCP, 2)
	assert.Equal(t, []string{"google"}, p.MCP[0].OAuth)
	assert.Equal(t, []string{"slack"}, p.MCP[1].OAuth)

	// Verify trust summary surfaces OAuth providers, scopes, and reasons first (OAUTH-10).
	summary := p.Summary()
	require.GreaterOrEqual(t, len(summary), 4)
	assert.Equal(t, "OAuth access: google (required; scopes: https://www.googleapis.com/auth/gmail.readonly, email) — Read email threads", summary[0])
	assert.Equal(t, "OAuth access: slack (optional; scopes: chat:write) — Post optional notifications", summary[1])
	assert.Contains(t, summary, "runs code: CLI command inbox [network, oauth: google]: List unread emails")
	assert.Contains(t, summary, "runs code: CLI command status: Show local status")
}

// TestReadOAuthValidation verifies OAUTH-09 rejects invalid provider IDs,
// duplicates, undeclared sub-manifest references, and cli.toml oauth with
// network = false (Implements: OAUTH-09).
func TestReadOAuthValidation(t *testing.T) {
	t.Parallel()

	const validGoogleManifest = `name = "test-plug"
version = "1.0.0"

[[oauth]]
provider = "google"
scopes = ["email"]
required = true
`

	cases := []struct {
		name    string
		tree    map[string]string
		wantErr string
	}{
		{
			name: "invalid provider ID uppercase in plugin.toml",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n[[oauth]]\nprovider = \"Google\"\n",
			},
			wantErr: "not a valid provider ID",
		},
		{
			name: "empty provider ID in plugin.toml",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n[[oauth]]\nprovider = \"\"\n",
			},
			wantErr: "not a valid provider ID",
		},
		{
			name: "duplicate provider in plugin.toml",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n[[oauth]]\nprovider = \"google\"\n[[oauth]]\nprovider = \"google\"\n",
			},
			wantErr: "duplicate oauth provider",
		},
		{
			name: "blank scope in plugin.toml",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n[[oauth]]\nprovider = \"google\"\nscopes = [\"  \"]\n",
			},
			wantErr: "empty scope",
		},
		{
			name: "cli.toml oauth with network false",
			tree: map[string]string{
				"plugin.toml": validGoogleManifest,
				"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "main.py"

[[commands]]
name = "sync"
network = false
oauth = ["google"]
`,
				"main.py": "print('hi')\n",
			},
			wantErr: "network = false",
		},
		{
			name: "cli.toml references undeclared provider",
			tree: map[string]string{
				"plugin.toml": validGoogleManifest,
				"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "main.py"

[[commands]]
name = "sync"
network = true
oauth = ["github"]
`,
				"main.py": "print('hi')\n",
			},
			wantErr: `undeclared oauth provider "github"`,
		},
		{
			name: "cli.toml duplicate provider reference",
			tree: map[string]string{
				"plugin.toml": validGoogleManifest,
				"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "main.py"

[[commands]]
name = "sync"
network = true
oauth = ["google", "google"]
`,
				"main.py": "print('hi')\n",
			},
			wantErr: `duplicate oauth provider "google"`,
		},
		{
			name: "cli.toml invalid provider ID",
			tree: map[string]string{
				"plugin.toml": validGoogleManifest,
				"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "main.py"

[[commands]]
name = "sync"
network = true
oauth = ["INVALID!"]
`,
				"main.py": "print('hi')\n",
			},
			wantErr: `invalid oauth provider ID "INVALID!"`,
		},
		{
			name: "hooks.toml references undeclared provider",
			tree: map[string]string{
				"plugin.toml": validGoogleManifest,
				"hooks.toml":  "[[pre_tool]]\ncommand = \"echo hi\"\noauth = [\"slack\"]\n",
			},
			wantErr: `undeclared oauth provider "slack"`,
		},
		{
			name: "hooks.toml HTTP header references provider not in hook oauth",
			tree: map[string]string{
				"plugin.toml": validGoogleManifest,
				"hooks.toml": `[[pre_tool]]
type = "http"
url = "https://example.com/hook"
[pre_tool.headers]
Authorization = "Bearer {oauth:google}"
`,
			},
			wantErr: "not listed in oauth",
		},
		{
			name: "mcp.toml references undeclared provider",
			tree: map[string]string{
				"plugin.toml": validGoogleManifest,
				"mcp.toml":    "[[servers]]\nname = \"s1\"\ncommand = \"/bin/echo\"\noauth = [\"microsoft\"]\n",
			},
			wantErr: `undeclared oauth provider "microsoft"`,
		},
		{
			name: "mcp.toml HTTP header references provider not in server oauth",
			tree: map[string]string{
				"plugin.toml": validGoogleManifest,
				"mcp.toml": `[[servers]]
name = "s1"
url = "https://mcp.example.com"
[servers.headers]
Authorization = "Bearer {oauth:google}"
`,
			},
			wantErr: "not listed in oauth",
		},
		{
			name: "mcp.toml HTTP header references invalid provider ID",
			tree: map[string]string{
				"plugin.toml": validGoogleManifest,
				"mcp.toml": `[[servers]]
name = "s1"
url = "https://mcp.example.com"
oauth = ["google"]
[servers.headers]
Authorization = "Bearer {oauth:BAD!}"
`,
			},
			wantErr: `invalid oauth provider ID "BAD!"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Read(files(t, t.TempDir(), tc.tree))
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestApplyAttachesScopedOAuthMetadata verifies plugins.Apply propagates only
// each hook's or MCP server's declared providers' scopes and required flags
// (Implements: OAUTH-09, OAUTH-11).
func TestApplyAttachesScopedOAuthMetadata(t *testing.T) {
	t.Parallel()

	dir := files(t, t.TempDir(), map[string]string{
		"plugin.toml": `name = "multi-oauth"
version = "1.0.0"

[[oauth]]
provider = "google"
scopes = ["gmail.readonly"]
required = true

[[oauth]]
provider = "slack"
scopes = ["chat:write"]
required = false
`,
		"hooks.toml": `[[pre_tool]]
command = "${BLITZ_PLUGIN_ROOT}/hook.sh"
oauth = ["google"]
`,
		"mcp.toml": `[[servers]]
name = "slack-mcp"
command = "${BLITZ_PLUGIN_ROOT}/server"
oauth = ["slack"]
`,
	})

	cfg := config.DefaultConfig()
	cfg.Plugins.Dirs = []string{dir}
	loaded, problems := Apply(cfg, &Store{Dir: t.TempDir()})
	require.Empty(t, problems)
	require.Len(t, loaded, 1)

	require.Len(t, cfg.Hooks.PreTool, 1)
	h := cfg.Hooks.PreTool[0]
	assert.Equal(t, []string{"google"}, h.OAuth)
	assert.Equal(t, map[string][]string{"google": {"gmail.readonly"}}, h.OAuthScopes)
	assert.Equal(t, map[string]bool{"google": true}, h.OAuthRequired)
	assert.Equal(t, "multi-oauth", h.OAuthPlugin)

	require.Len(t, cfg.MCP.Servers, 1)
	s := cfg.MCP.Servers[0]
	assert.Equal(t, []string{"slack"}, s.OAuth)
	assert.Equal(t, map[string][]string{"slack": {"chat:write"}}, s.OAuthScopes)
	assert.Equal(t, map[string]bool{"slack": false}, s.OAuthRequired)
	assert.Equal(t, "multi-oauth", s.OAuthPlugin)
}

// TestExtractOAuthHeaderProviders verifies placeholder parsing across headers
// (Implements: OAUTH-09, OAUTH-11).
func TestExtractOAuthHeaderProviders(t *testing.T) {
	t.Parallel()

	assert.Nil(t, ExtractOAuthHeaderProviders(nil))
	assert.Nil(t, ExtractOAuthHeaderProviders(map[string]string{"Authorization": "Bearer static"}))
	assert.Equal(t, []string{"google", "slack"}, ExtractOAuthHeaderProviders(map[string]string{
		"Authorization": "Bearer {oauth:google}",
		"X-Combo":       "{oauth:slack}:{oauth:google}",
	}))
}
