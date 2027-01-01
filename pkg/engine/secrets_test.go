// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0
package engine

import (
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MCP servers' env and header values naming secrets get their values;
// the settings they came from keep the names.
func TestMCPWithSecrets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	secrets.SetDefault(&secrets.Memory{})
	dir := t.TempDir()
	v := config.Vault("")
	require.NoError(t, v.Set(secrets.GlobalScope, "gh", "global-gh-token"))
	require.NoError(t, v.Set(config.SecretScope("", dir), "db", "workspace-db-pass"))

	in := []config.MCPServerConfig{
		{Name: "github", Command: "x", Env: map[string]string{"GITHUB_TOKEN": "{secrets:gh}", "PLAIN": "1"}},
		{Name: "api", URL: "https://x", Headers: map[string]string{"Authorization": "Bearer {secrets:db}", "X-Global": "{secrets:global:gh}", "X-Missing": "{secrets:workspace:gh}"}},
		{Name: "none", Command: "y"},
	}
	out := mcpWithSecrets(in, dir)
	assert.Equal(t, "global-gh-token", out[0].Env["GITHUB_TOKEN"])
	assert.Equal(t, "1", out[0].Env["PLAIN"])
	assert.Equal(t, "Bearer workspace-db-pass", out[1].Headers["Authorization"])
	assert.Equal(t, "global-gh-token", out[1].Headers["X-Global"])
	assert.Equal(t, "{secrets:workspace:gh}", out[1].Headers["X-Missing"], "the workspace has no gh of its own")
	assert.Equal(t, "{secrets:gh}", in[0].Env["GITHUB_TOKEN"], "the settings keep the name")
	assert.Nil(t, out[2].Env)
}
