// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeStarterPluginFixture(t *testing.T) string {
	t.Helper()
	return writePluginFixture(t, filepath.Join(t.TempDir(), "starter"), map[string]string{
		"plugin.toml":          "name = \"starter\"\nversion = \"1.0.0\"\ndescription = \"Starter kit\"\nauthor = \"Retail Cortex\"\nhomepage = \"https://example.com\"\n",
		"cli.toml":             testPluginCLI,
		"cli/main.py":          testPluginPy,
		"skills/demo/SKILL.md": "---\nname: demo\ndescription: Demo skill\n---\nUse it.\n",
		"commands/hello.md":    "---\ndescription: Say hello\n---\nHello!\n",
		"agents/helper.md":     "---\nname: helper\ndescription: Helps\ntools: [read_file]\n---\nHelp.\n",
		"hooks.toml":           "[[stop]]\ncommand = \"echo done\"\n",
		"mcp.toml":             "[[servers]]\nname = \"docs\"\nurl = \"https://example.com/mcp\"\n",
	})
}

func verifyPluginPreviewAndInstall(t *testing.T, cfgClient pb.ConfigServiceClient, cfgDir, src string) *pb.InstalledPlugin {
	t.Helper()
	ctx := context.Background()

	preview, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: src, Confirm: false}))
	require.NoError(t, err)
	assert.True(t, preview.Msg.NeedsConfirm)
	assert.Nil(t, preview.Msg.Plugin)
	require.NotNil(t, preview.Msg.Review)
	assert.Equal(t, "starter", preview.Msg.Review.Name)
	assert.Equal(t, "1.0.0", preview.Msg.Review.Version)
	assert.True(t, preview.Msg.Review.RunsCode)
	assert.NotEmpty(t, preview.Msg.Review.Hash)
	require.NotNil(t, preview.Msg.Review.Cli)
	assert.Equal(t, "python", preview.Msg.Review.Cli.Runtime)
	assert.Len(t, preview.Msg.Review.Cli.Commands, 2)
	assert.Equal(t, []string{"demo"}, preview.Msg.Review.Skills)
	assert.Equal(t, []string{"hello"}, preview.Msg.Review.Commands)
	assert.Equal(t, []string{"helper"}, preview.Msg.Review.Agents)
	assert.NotEmpty(t, preview.Msg.Review.Hooks)
	assert.NotEmpty(t, preview.Msg.Review.McpServers)

	// Confirm still not installed.
	listed, err := cfgClient.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	require.NoError(t, err)
	assert.Empty(t, listed.Msg.Plugins)

	// Wrong expected_hash -> PLUGIN_HASH_MISMATCH.
	_, err = cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source: src, Confirm: true, ExpectedHash: "sha256:wrong",
	}))
	assert.Equal(t, "PLUGIN_HASH_MISMATCH", reasonOf(err))

	// Matching hash -> installs into cfgDir/plugins.
	installed, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source: src, Confirm: true, ExpectedHash: preview.Msg.Review.Hash,
	}))
	require.NoError(t, err)
	assert.False(t, installed.Msg.NeedsConfirm)
	require.NotNil(t, installed.Msg.Plugin)
	assert.Equal(t, "starter", installed.Msg.Plugin.Name)
	assert.True(t, installed.Msg.Plugin.Enabled)
	assert.False(t, installed.Msg.Plugin.Trusted)
	assert.True(t, installed.Msg.Plugin.ReviewWrites)
	assert.False(t, installed.Msg.Plugin.AllowAgentTools)
	assert.True(t, filepath.IsAbs(installed.Msg.Plugin.Dir))
	assert.Contains(t, installed.Msg.Plugin.Dir, cfgDir)
	return installed.Msg.Plugin
}

func verifyPluginTrustAndPrefs(t *testing.T, cfgClient pb.ConfigServiceClient, cfgDir, hash string) {
	t.Helper()
	ctx := context.Background()

	rev, err := cfgClient.GetPluginReview(ctx, connect.NewRequest(&pb.GetPluginReviewRequest{Name: "starter"}))
	require.NoError(t, err)
	assert.Equal(t, hash, rev.Msg.Review.Hash)
	assert.False(t, rev.Msg.Review.Trusted)
	assert.False(t, rev.Msg.Review.HashChanged)

	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "starter", Hash: ""}))
	assert.Equal(t, "PLUGIN_HASH_MISMATCH", reasonOf(err))
	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "starter", Hash: "sha256:nope"}))
	assert.Equal(t, "PLUGIN_HASH_MISMATCH", reasonOf(err))

	trusted, err := cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "starter", Hash: rev.Msg.Review.Hash}))
	require.NoError(t, err)
	assert.True(t, trusted.Msg.Review.Trusted)
	assert.FileExists(t, filepath.Join(cfgDir, "plugin-trust.json"))

	// SetPluginPreferences updates one preference at a time without clobbering the other.
	rwOff := false
	prefRes, err := cfgClient.SetPluginPreferences(ctx, connect.NewRequest(&pb.SetPluginPreferencesRequest{
		Name: "starter", ReviewWrites: &rwOff,
	}))
	require.NoError(t, err)
	assert.False(t, prefRes.Msg.Plugin.ReviewWrites)
	assert.False(t, prefRes.Msg.Plugin.AllowAgentTools)

	allowOn := true
	prefRes, err = cfgClient.SetPluginPreferences(ctx, connect.NewRequest(&pb.SetPluginPreferencesRequest{
		Name: "starter", AllowAgentTools: &allowOn,
	}))
	require.NoError(t, err)
	assert.False(t, prefRes.Msg.Plugin.ReviewWrites)
	assert.True(t, prefRes.Msg.Plugin.AllowAgentTools)

	// SetPluginEnabled toggles enabled state.
	disRes, err := cfgClient.SetPluginEnabled(ctx, connect.NewRequest(&pb.SetPluginEnabledRequest{Name: "starter", Enabled: false}))
	require.NoError(t, err)
	assert.False(t, disRes.Msg.Plugin.Enabled)
	enRes, err := cfgClient.SetPluginEnabled(ctx, connect.NewRequest(&pb.SetPluginEnabledRequest{Name: "starter", Enabled: true}))
	require.NoError(t, err)
	assert.True(t, enRes.Msg.Plugin.Enabled)
}

func verifyPluginUpdateAndTamper(t *testing.T, cfgClient pb.ConfigServiceClient, src string) {
	t.Helper()
	ctx := context.Background()

	up, err := cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{Preview: true}))
	require.NoError(t, err)
	assert.Equal(t, []string{"starter"}, up.Msg.UpToDate)
	assert.Empty(t, up.Msg.Available)

	require.NoError(t, os.WriteFile(filepath.Join(src, "plugin.toml"),
		[]byte("name = \"starter\"\nversion = \"1.1.0\"\ndescription = \"Updated\"\n"), 0o644))
	up, err = cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{Names: []string{"starter", "ghost"}, Preview: true}))
	require.NoError(t, err)
	require.Len(t, up.Msg.Available, 1)
	assert.Equal(t, "1.1.0", up.Msg.Available[0].Version)
	assert.NotEmpty(t, up.Msg.Problems)

	up, err = cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{Names: []string{"starter"}}))
	require.NoError(t, err)
	require.Len(t, up.Msg.Updated, 1)
	assert.Equal(t, "1.1.0", up.Msg.Updated[0].Version)
	assert.False(t, up.Msg.Updated[0].ReviewWrites)
	assert.True(t, up.Msg.Updated[0].AllowAgentTools)
	assert.False(t, up.Msg.Updated[0].Trusted)

	// Trust updated version, then verify symlink & file tampering reject trust.
	rev2, err := cfgClient.GetPluginReview(ctx, connect.NewRequest(&pb.GetPluginReviewRequest{Name: "starter"}))
	require.NoError(t, err)
	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "starter", Hash: rev2.Msg.Review.Hash}))
	require.NoError(t, err)

	linkPath := filepath.Join(rev2.Msg.Review.Dir, "evil-link")
	require.NoError(t, os.Symlink(filepath.Join(rev2.Msg.Review.Dir, "plugin.toml"), linkPath))
	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "starter", Hash: rev2.Msg.Review.Hash}))
	assert.Equal(t, "PLUGIN_HASH_MISMATCH", reasonOf(err))
	require.NoError(t, os.Remove(linkPath))

	_, err = cfgClient.RevokePluginTrust(ctx, connect.NewRequest(&pb.RevokePluginTrustRequest{Name: "starter"}))
	require.NoError(t, err)
	rev3, err := cfgClient.GetPluginReview(ctx, connect.NewRequest(&pb.GetPluginReviewRequest{Name: "starter"}))
	require.NoError(t, err)
	assert.False(t, rev3.Msg.Review.Trusted)

	require.NoError(t, os.WriteFile(filepath.Join(rev2.Msg.Review.Dir, "cli/main.py"), []byte("print('tampered')\n"), 0o644))
	revTampered, err := cfgClient.GetPluginReview(ctx, connect.NewRequest(&pb.GetPluginReviewRequest{Name: "starter"}))
	require.NoError(t, err)
	assert.True(t, revTampered.Msg.Review.HashChanged)
	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "starter", Hash: revTampered.Msg.Review.Hash}))
	assert.Equal(t, "PLUGIN_HASH_MISMATCH", reasonOf(err))
}

func verifyPluginRemoveAndEmptyValidation(t *testing.T, cfgClient pb.ConfigServiceClient) {
	t.Helper()
	ctx := context.Background()

	_, err := cfgClient.RemovePlugin(ctx, connect.NewRequest(&pb.RemovePluginRequest{Name: "starter"}))
	require.NoError(t, err)
	_, err = cfgClient.RemovePlugin(ctx, connect.NewRequest(&pb.RemovePluginRequest{Name: "starter"}))
	assert.Equal(t, "PLUGIN_NOT_FOUND", reasonOf(err))

	for name, err := range map[string]error{
		"InstallPlugin":        unary(cfgClient.InstallPlugin, &pb.InstallPluginRequest{}),
		"SetPluginEnabled":     unary(cfgClient.SetPluginEnabled, &pb.SetPluginEnabledRequest{}),
		"RemovePlugin":         unary(cfgClient.RemovePlugin, &pb.RemovePluginRequest{}),
		"SetPluginPreferences": unary(cfgClient.SetPluginPreferences, &pb.SetPluginPreferencesRequest{}),
		"GetPluginReview":      unary(cfgClient.GetPluginReview, &pb.GetPluginReviewRequest{}),
		"TrustPlugin":          unary(cfgClient.TrustPlugin, &pb.TrustPluginRequest{}),
		"RevokePluginTrust":    unary(cfgClient.RevokePluginTrust, &pb.RevokePluginTrustRequest{}),
	} {
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), name)
	}
}

// TestPluginConfigLifecycle verifies global plugin management RPCs on
// ConfigService using an isolated configDir: two-phase InstallPlugin,
// ListInstalledPlugins, GetPluginReview, TrustPlugin, RevokePluginTrust,
// SetPluginPreferences, SetPluginEnabled, UpdatePlugins (preview & apply),
// and RemovePlugin (Implements: SRV-09, PLG-50, PLG-52, PLG-53, PLG-54, PLG-55).
func TestPluginConfigLifecycle(t *testing.T) {
	cfgDir := t.TempDir()
	cfgClient, _, s := servePlugins(t, cfgDir, nil)
	ctx := context.Background()

	// Ensure isolated configDir is respected and ~/.blitz/plugins is untouched.
	assert.Equal(t, filepath.Join(cfgDir, "plugins"), s.pluginStore().Dir)

	listed, err := cfgClient.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	require.NoError(t, err)
	assert.Empty(t, listed.Msg.Plugins)
	assert.False(t, listed.Msg.OrgPluginsOff)
	assert.Empty(t, listed.Msg.Marketplaces)

	src := writeStarterPluginFixture(t)
	inst := verifyPluginPreviewAndInstall(t, cfgClient, cfgDir, src)
	verifyPluginTrustAndPrefs(t, cfgClient, cfgDir, inst.Hash)
	verifyPluginUpdateAndTamper(t, cfgClient, src)
	verifyPluginRemoveAndEmptyValidation(t, cfgClient)
}

func verifyWorkspacePluginStagingAndApply(t *testing.T, cfgClient pb.ConfigServiceClient, wsClient pb.WorkspaceServiceClient, wsDir string) {
	t.Helper()
	ctx := context.Background()

	// Writes_workspace command with review_writes=true -> staged diff + apply_token.
	stagedRes, err := wsClient.RunPluginCommand(ctx, connect.NewRequest(&pb.RunPluginCommandRequest{
		Workspace: wsDir, Plugin: "boot", Command: "init",
	}))
	require.NoError(t, err)
	assert.True(t, stagedRes.Msg.Staged)
	assert.NotEmpty(t, stagedRes.Msg.ApplyToken)
	assert.Contains(t, stagedRes.Msg.Diff, "+name: srv-skill")
	assert.Equal(t, "ok", stagedRes.Msg.Status)
	assert.Equal(t, "bootstrapped workspace", stagedRes.Msg.Message)
	assert.Equal(t, []string{".agents/skills/srv-skill/SKILL.md"}, stagedRes.Msg.Artifacts)
	assert.Equal(t, "Inspect srv-skill", stagedRes.Msg.NextPrompt)

	// Discard staged changes (confirm=false); reusing token returns PLUGIN_APPLY_EXPIRED.
	discarded, err := wsClient.ApplyPluginChanges(ctx, connect.NewRequest(&pb.ApplyPluginChangesRequest{
		Workspace: wsDir, ApplyToken: stagedRes.Msg.ApplyToken, Confirm: false,
	}))
	require.NoError(t, err)
	assert.False(t, discarded.Msg.Applied)
	_, err = wsClient.ApplyPluginChanges(ctx, connect.NewRequest(&pb.ApplyPluginChangesRequest{
		Workspace: wsDir, ApplyToken: stagedRes.Msg.ApplyToken, Confirm: true,
	}))
	assert.Equal(t, "PLUGIN_APPLY_EXPIRED", reasonOf(err))

	// Re-run and confirm apply -> files written and Workspace.Reload ran.
	stagedRes2, err := wsClient.RunPluginCommand(ctx, connect.NewRequest(&pb.RunPluginCommandRequest{
		Workspace: wsDir, Plugin: "boot", Command: "init",
	}))
	require.NoError(t, err)
	applied, err := wsClient.ApplyPluginChanges(ctx, connect.NewRequest(&pb.ApplyPluginChangesRequest{
		Workspace: wsDir, ApplyToken: stagedRes2.Msg.ApplyToken, Confirm: true,
	}))
	require.NoError(t, err)
	assert.True(t, applied.Msg.Applied)
	assert.Contains(t, applied.Msg.ChangedFiles, ".agents/skills/srv-skill/SKILL.md")
	assert.Contains(t, applied.Msg.ReloadedSummary, "skill")
	require.NotNil(t, applied.Msg.Reloaded)
	assert.GreaterOrEqual(t, applied.Msg.Reloaded.Skills, int32(1))

	// Toggle review_writes=false -> direct apply without staging.
	rwOff := false
	_, err = cfgClient.SetPluginPreferences(ctx, connect.NewRequest(&pb.SetPluginPreferencesRequest{
		Name: "boot", ReviewWrites: &rwOff,
	}))
	require.NoError(t, err)
	direct, err := wsClient.RunPluginCommand(ctx, connect.NewRequest(&pb.RunPluginCommandRequest{
		Workspace: wsDir, Plugin: "boot", Command: "init",
	}))
	require.NoError(t, err)
	assert.False(t, direct.Msg.Staged)
	assert.Empty(t, direct.Msg.ApplyToken)
}

func verifyWorkspacePluginDirTrustAndErrors(t *testing.T, cfgClient pb.ConfigServiceClient, wsClient pb.WorkspaceServiceClient, wsDir string) {
	t.Helper()
	ctx := context.Background()

	// --plugin-dir plugin review, trust, and revoke via workspace fallback.
	devRev, err := cfgClient.GetPluginReview(ctx, connect.NewRequest(&pb.GetPluginReviewRequest{Name: "devplug", Workspace: wsDir}))
	require.NoError(t, err)
	assert.Equal(t, "devplug", devRev.Msg.Review.Name)
	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "devplug", Hash: "", Workspace: wsDir}))
	assert.Equal(t, "PLUGIN_HASH_MISMATCH", reasonOf(err))
	devTrusted, err := cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "devplug", Hash: devRev.Msg.Review.Hash, Workspace: wsDir}))
	require.NoError(t, err)
	assert.True(t, devTrusted.Msg.Review.Trusted)
	_, err = cfgClient.RevokePluginTrust(ctx, connect.NewRequest(&pb.RevokePluginTrustRequest{Name: "devplug", Workspace: wsDir}))
	require.NoError(t, err)

	// Error codes on WorkspaceService plugin RPCs.
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(unary(wsClient.RunPluginCommand, &pb.RunPluginCommandRequest{Workspace: wsDir, Plugin: "", Command: "init"})))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(unary(wsClient.RunPluginCommand, &pb.RunPluginCommandRequest{Workspace: wsDir, Plugin: "boot", Command: ""})))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(unary(wsClient.ApplyPluginChanges, &pb.ApplyPluginChangesRequest{Workspace: wsDir})))
	assert.Equal(t, "PLUGIN_NOT_FOUND", reasonOf(unary(wsClient.RunPluginCommand, &pb.RunPluginCommandRequest{Workspace: wsDir, Plugin: "missing", Command: "init"})))
	assert.Equal(t, "PLUGIN_NO_CLI", reasonOf(unary(wsClient.RunPluginCommand, &pb.RunPluginCommandRequest{Workspace: wsDir, Plugin: "nocli", Command: "init"})))
	assert.Equal(t, "PLUGIN_COMMAND_NOT_FOUND", reasonOf(unary(wsClient.RunPluginCommand, &pb.RunPluginCommandRequest{Workspace: wsDir, Plugin: "boot", Command: "nope"})))
}

// TestWorkspacePluginRunAndApply verifies ListWorkspacePlugins, RunPluginCommand
// (untrusted -> review, staged diff -> discard/apply + reload, direct apply when
// review_writes=false), ApplyPluginChanges, and --plugin-dir trust resolution
// (Implements: SRV-09, PLG-50, PLG-52, PLG-53, PLG-54).
func TestWorkspacePluginRunAndApply(t *testing.T) {
	if _, err := tools.SystemPython(); err != nil {
		t.Skip(err)
	}
	cfgDir := t.TempDir()
	devDir := writePluginFixture(t, filepath.Join(t.TempDir(), "devplug"), map[string]string{
		"plugin.toml": "name = \"devplug\"\nversion = \"0.1.0\"\n",
		"cli.toml":    testPluginCLI,
		"cli/main.py": testPluginPy,
	})
	cfgClient, wsClient, _ := servePlugins(t, cfgDir, func(cfg *config.Config) {
		cfg.Plugins.Dirs = []string{devDir}
	})
	ctx := context.Background()

	cliSrc := writePluginFixture(t, filepath.Join(t.TempDir(), "boot"), map[string]string{
		"plugin.toml": "name = \"boot\"\nversion = \"1.0.0\"\ndescription = \"Bootstrap plugin\"\n",
		"cli.toml":    testPluginCLI,
		"cli/main.py": testPluginPy,
	})
	_, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: cliSrc, Confirm: true}))
	require.NoError(t, err)
	noCLISrc := writePluginFixture(t, filepath.Join(t.TempDir(), "nocli"), map[string]string{
		"plugin.toml": "name = \"nocli\"\nversion = \"1.0.0\"\n",
	})
	_, err = cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: noCLISrc, Confirm: true}))
	require.NoError(t, err)

	wsDir := t.TempDir()
	wsList, err := wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	assert.False(t, wsList.Msg.OrgPluginsOff)
	require.Len(t, wsList.Msg.Plugins, 3)

	untrusted, err := wsClient.RunPluginCommand(ctx, connect.NewRequest(&pb.RunPluginCommandRequest{
		Workspace: wsDir, Plugin: "boot", Command: "init",
	}))
	require.NoError(t, err)
	assert.True(t, untrusted.Msg.NeedsTrust)
	require.NotNil(t, untrusted.Msg.Review)
	assert.Equal(t, "boot", untrusted.Msg.Review.Name)

	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "boot", Hash: untrusted.Msg.Review.Hash}))
	require.NoError(t, err)

	infoRes, err := wsClient.RunPluginCommand(ctx, connect.NewRequest(&pb.RunPluginCommandRequest{
		Workspace: wsDir, Plugin: "boot", Command: "info",
	}))
	require.NoError(t, err)
	assert.False(t, infoRes.Msg.NeedsTrust)
	assert.False(t, infoRes.Msg.Staged)
	assert.EqualValues(t, 0, infoRes.Msg.ExitCode)
	assert.Contains(t, infoRes.Msg.Stdout, "plugin info ok")

	verifyWorkspacePluginStagingAndApply(t, cfgClient, wsClient, wsDir)
	verifyWorkspacePluginDirTrustAndErrors(t, cfgClient, wsClient, wsDir)
}

func openWorkspaceHasPluginCmd(t *testing.T, s *Server, wsDir, source, name string) bool {
	t.Helper()
	w, err := s.workspace(context.Background(), wsDir)
	require.NoError(t, err)
	for _, c := range w.ListCommands() {
		if c.Name == name && c.Source == source {
			return true
		}
	}
	return false
}

func verifyHotReloadInstallAndRun(t *testing.T, cfgClient pb.ConfigServiceClient, wsClient pb.WorkspaceServiceClient, s *Server, wsDir, src string) {
	t.Helper()
	ctx := context.Background()

	preview, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: src, Confirm: false}))
	require.NoError(t, err)
	assert.True(t, preview.Msg.NeedsConfirm)
	wsList, err := wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	assert.Empty(t, wsList.Msg.Plugins)

	instResp, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source: src, Confirm: true, ExpectedHash: preview.Msg.Review.Hash,
	}))
	require.NoError(t, err)
	require.NotNil(t, instResp.Msg.Plugin)

	wsList, err = wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	require.Len(t, wsList.Msg.Plugins, 1)
	assert.Equal(t, "hotkit", wsList.Msg.Plugins[0].Name)
	assert.Equal(t, "1.0.0", wsList.Msg.Plugins[0].Version)
	// Untrusted plugin components are withheld until global trust is granted (PLG-52).
	assert.False(t, openWorkspaceHasPluginCmd(t, s, wsDir, "plugin hotkit", "hotcmd"))
	w, err := s.workspace(ctx, wsDir)
	require.NoError(t, err)
	_, ok := w.Skills().Get("hot-s")
	assert.False(t, ok)
	_, ok = w.Agents().Get("hotagent")
	assert.False(t, ok)

	untrusted, err := wsClient.RunPluginCommand(ctx, connect.NewRequest(&pb.RunPluginCommandRequest{
		Workspace: wsDir, Plugin: "hotkit", Command: "info",
	}))
	require.NoError(t, err)
	assert.True(t, untrusted.Msg.NeedsTrust)

	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "hotkit", Hash: untrusted.Msg.Review.Hash}))
	require.NoError(t, err)
	assert.True(t, openWorkspaceHasPluginCmd(t, s, wsDir, "plugin hotkit", "hotcmd"))
	_, ok = w.Skills().Get("hot-s")
	assert.True(t, ok)
	_, ok = w.Agents().Get("hotagent")
	assert.True(t, ok)
	allowOn := true
	_, err = cfgClient.SetPluginPreferences(ctx, connect.NewRequest(&pb.SetPluginPreferencesRequest{Name: "hotkit", AllowAgentTools: &allowOn}))
	require.NoError(t, err)
	assert.Len(t, w.EligiblePlugins(), 1)

	infoRes, err := wsClient.RunPluginCommand(ctx, connect.NewRequest(&pb.RunPluginCommandRequest{
		Workspace: wsDir, Plugin: "hotkit", Command: "info",
	}))
	require.NoError(t, err)
	assert.False(t, infoRes.Msg.NeedsTrust)
	assert.Contains(t, infoRes.Msg.Stdout, "plugin info ok")
}

func verifyHotReloadUpdateToggleRemove(t *testing.T, cfgClient pb.ConfigServiceClient, wsClient pb.WorkspaceServiceClient, s *Server, wsDir, src string) {
	t.Helper()
	ctx := context.Background()
	w, err := s.workspace(ctx, wsDir)
	require.NoError(t, err)

	// UpdatePlugins preview does NOT alter open workspace; apply updates immediately.
	writePluginFixture(t, src, map[string]string{
		"plugin.toml":           "name = \"hotkit\"\nversion = \"1.1.0\"\ndescription = \"Hot v2\"\n",
		"skills/hot-s/SKILL.md": "---\nname: hot-s\ndescription: Hot skill v2\n---\nUpdated.\n",
	})
	upPreview, err := cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{Names: []string{"hotkit"}, Preview: true}))
	require.NoError(t, err)
	require.Len(t, upPreview.Msg.Available, 1)
	wsList, err := wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	require.Len(t, wsList.Msg.Plugins, 1)
	assert.Equal(t, "1.0.0", wsList.Msg.Plugins[0].Version)

	upApply, err := cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{Names: []string{"hotkit"}}))
	require.NoError(t, err)
	require.Len(t, upApply.Msg.Updated, 1)
	wsList, err = wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	require.Len(t, wsList.Msg.Plugins, 1)
	assert.Equal(t, "1.1.0", wsList.Msg.Plugins[0].Version)
	assert.False(t, wsList.Msg.Plugins[0].Trusted)
	// Updated untrusted plugin withholds skills/commands until re-trusted (PLG-52).
	_, ok := w.Skills().Get("hot-s")
	assert.False(t, ok)

	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "hotkit", Hash: wsList.Msg.Plugins[0].Hash}))
	require.NoError(t, err)
	sk, ok := w.Skills().Get("hot-s")
	require.True(t, ok)
	assert.Equal(t, "Hot skill v2", sk.Description)

	// SetPluginEnabled(false) hides plugin from open workspace; true restores it.
	_, err = cfgClient.SetPluginEnabled(ctx, connect.NewRequest(&pb.SetPluginEnabledRequest{Name: "hotkit", Enabled: false}))
	require.NoError(t, err)
	wsList, err = wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	assert.Empty(t, wsList.Msg.Plugins)
	assert.False(t, openWorkspaceHasPluginCmd(t, s, wsDir, "plugin hotkit", "hotcmd"))
	_, ok = w.Skills().Get("hot-s")
	assert.False(t, ok)
	_, ok = w.Agents().Get("hotagent")
	assert.False(t, ok)
	assert.Equal(t, "PLUGIN_NOT_FOUND", reasonOf(unary(wsClient.RunPluginCommand, &pb.RunPluginCommandRequest{Workspace: wsDir, Plugin: "hotkit", Command: "info"})))

	_, err = cfgClient.SetPluginEnabled(ctx, connect.NewRequest(&pb.SetPluginEnabledRequest{Name: "hotkit", Enabled: true}))
	require.NoError(t, err)
	wsList, err = wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	require.Len(t, wsList.Msg.Plugins, 1)
	assert.Equal(t, "1.1.0", wsList.Msg.Plugins[0].Version)
	assert.True(t, openWorkspaceHasPluginCmd(t, s, wsDir, "plugin hotkit", "hotcmd"))

	// RemovePlugin immediately removes plugin from open workspace.
	_, err = cfgClient.RemovePlugin(ctx, connect.NewRequest(&pb.RemovePluginRequest{Name: "hotkit"}))
	require.NoError(t, err)
	wsList, err = wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	assert.Empty(t, wsList.Msg.Plugins)
	assert.False(t, openWorkspaceHasPluginCmd(t, s, wsDir, "plugin hotkit", "hotcmd"))
	_, ok = w.Skills().Get("hot-s")
	assert.False(t, ok)
	_, ok = w.Agents().Get("hotagent")
	assert.False(t, ok)
}

// TestPluginHotReloadOpenWorkspace verifies that installing, enabling/disabling,
// updating, trusting, or removing a plugin via ConfigService RPCs immediately
// updates already-open workspaces without restarting blitzd
// (Implements: SRV-09, PLG-50, PLG-52, PLG-53, PLG-54).
func TestPluginHotReloadOpenWorkspace(t *testing.T) {
	if _, err := tools.SystemPython(); err != nil {
		t.Skip(err)
	}
	cfgClient, wsClient, s := servePlugins(t, t.TempDir(), nil)
	wsDir := t.TempDir()

	// Open workspace BEFORE any plugin is installed.
	wsList, err := wsClient.ListWorkspacePlugins(context.Background(), connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	assert.Empty(t, wsList.Msg.Plugins)

	src := writePluginFixture(t, filepath.Join(t.TempDir(), "hotkit"), map[string]string{
		"plugin.toml":           "name = \"hotkit\"\nversion = \"1.0.0\"\ndescription = \"Hot v1\"\n",
		"cli.toml":              testPluginCLI,
		"cli/main.py":           testPluginPy,
		"skills/hot-s/SKILL.md": "---\nname: hot-s\ndescription: Hot skill v1\n---\nUse it.\n",
		"commands/hotcmd.md":    "---\ndescription: Hot cmd\n---\nRun hotcmd.\n",
		"agents/hotagent.md":    "---\nname: hotagent\ndescription: Hot agent\ntools: [read_file]\n---\nHelp.\n",
	})
	verifyHotReloadInstallAndRun(t, cfgClient, wsClient, s, wsDir, src)
	verifyHotReloadUpdateToggleRemove(t, cfgClient, wsClient, s, wsDir, src)
}

// TestPluginUpdateRevokesLeases verifies that applying an update via
// UpdatePlugins immediately revokes active PluginIndexBroker and OAuth
// TokenBroker leases from the previous plugin version, while Preview does not
// (Implements: PLG-52, OAUTH-11, PIDX-12, PIDX-14).
func TestPluginUpdateRevokesLeases(t *testing.T) {
	env := newBrokerRevocationEnv(t)
	ctx := context.Background()

	plugSrc := writePluginFixture(t, filepath.Join(t.TempDir(), "leaseupd"), map[string]string{
		"plugin.toml": "name = \"leaseupd\"\nversion = \"1.0.0\"\n[index]\nsearch = true\n",
	})
	prev, err := env.cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: plugSrc}))
	require.NoError(t, err)
	_, err = env.cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source: plugSrc, Confirm: true, ExpectedHash: prev.Msg.Review.Hash,
	}))
	require.NoError(t, err)
	_, err = env.cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{
		Name: "leaseupd", Hash: prev.Msg.Review.Hash,
	}))
	require.NoError(t, err)

	// Stage a new version in the plugin source directory.
	writePluginFixture(t, plugSrc, map[string]string{
		"plugin.toml": "name = \"leaseupd\"\nversion = \"1.1.0\"\n[index]\nsearch = true\n",
	})

	il, ol := env.issueBoth(t, "leaseupd")

	// Preview must not revoke active leases.
	upPreview, err := env.cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{
		Names: []string{"leaseupd"}, Preview: true,
	}))
	require.NoError(t, err)
	require.Len(t, upPreview.Msg.Available, 1)
	assertIndexLeaseStatus(t, il, http.StatusOK)

	// Applying the update immediately revokes both index and OAuth leases.
	upApply, err := env.cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{
		Names: []string{"leaseupd"},
	}))
	require.NoError(t, err)
	require.Len(t, upApply.Msg.Updated, 1)
	assert.Equal(t, "1.1.0", upApply.Msg.Updated[0].Version)
	assertIndexLeaseStatus(t, il, http.StatusUnauthorized)
	assertOAuthLeaseStatus(t, ol, http.StatusUnauthorized)
}
