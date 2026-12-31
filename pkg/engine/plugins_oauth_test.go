// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	engineruntime "github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWorkspacePluginsOAuthSurfacingAndWiring verifies Workspace.Plugins(),
// Workspace.PluginReview(), and Options{OAuth, OAuthBroker} wiring end-to-end
// (Implements: OAUTH-09, OAUTH-10, OAUTH-11).
func TestWorkspacePluginsOAuthSurfacingAndWiring(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	t.Chdir(t.TempDir())
	wsDir := t.TempDir()

	binRel := fmt.Sprintf("bin/tool-%s-%s", runtime.GOOS, runtime.GOARCH)
	installCLIPlugin(t, "oauth-kit", map[string]string{
		"plugin.toml": `name = "oauth-kit"
version = "1.0.0"
description = "OAuth enabled plugin"

[[oauth]]
provider = "google"
scopes = ["https://www.googleapis.com/auth/gmail.readonly"]
required = true
reason = "Read email threads"
`,
		"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "go"
binary = "bin/tool-{os}-{arch}"

[[commands]]
name = "sync"
summary = "Sync Gmail"
network = true
oauth = ["google"]
`,
		binRel: "#!/bin/sh\n",
	})

	mgr := oauth.NewManager(
		oauth.WithStore(&secrets.Memory{}),
		oauth.WithConfigLoader(func() config.OAuthConfig { return config.OAuthConfig{} }),
	)
	broker := oauth.NewTokenBroker(mgr)
	t.Cleanup(func() { _ = broker.Close() })

	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = wsDir
	cfg.Sandbox.Shell = "off"
	cfg.Audit.Enabled = false
	cfg.Session.StorageDir = t.TempDir()
	cfg.Tools.ApprovalsFile = filepath.Join(t.TempDir(), "a.json")
	cfg.Blitz.PermissionMode = "default"

	w, err := Open(context.Background(), cfg, Options{
		Model:       engineruntime.NewMockLLM("gemini-3.8-flash"),
		NewModel:    mockModels,
		PluginBox:   directScriptBox{},
		OAuth:       mgr,
		OAuthBroker: broker,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })

	list := w.Plugins()
	require.Len(t, list, 1)
	assert.Equal(t, []api.PluginOAuthRequirement{
		{
			Provider: "google",
			Scopes:   []string{"https://www.googleapis.com/auth/gmail.readonly"},
			Required: true,
			Reason:   "Read email threads",
		},
	}, list[0].OAuth)
	require.NotNil(t, list[0].CLI)
	require.Len(t, list[0].CLI.Commands, 1)
	assert.Equal(t, []string{"google"}, list[0].CLI.Commands[0].OAuth)

	review, err := w.PluginReview("oauth-kit")
	require.NoError(t, err)
	assert.Equal(t, list[0].OAuth, review.OAuth)
	require.NotEmpty(t, review.Summary)
	assert.Contains(t, review.Summary[0], "OAuth access: google")

	require.NoError(t, w.TrustPlugin("oauth-kit", review.Hash))

	// Running the command before Google is connected MUST fail with oauth.ErrNotConnected.
	_, err = w.RunPluginCommand(context.Background(), RunPluginCommandInput{
		Plugin:  "oauth-kit",
		Command: "sync",
	})
	require.ErrorIs(t, err, oauth.ErrNotConnected)
}
