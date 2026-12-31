// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/plugins"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// directTestScriptBox executes plugin commands directly inside Bazel's test
// sandbox where nested OS sandboxes are unavailable.
type directTestScriptBox struct{}

func (directTestScriptBox) Name() string { return "direct-test" }

func (directTestScriptBox) Run(ctx context.Context, req tools.ScriptRequest) (tools.ScriptResult, error) {
	cmd := exec.CommandContext(ctx, req.Argv[0], req.Argv[1:]...)
	cmd.Dir = req.Dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}, req.Env...)
	cmd.Stdin = req.Stdin
	cmd.Stdout = req.Stdout
	cmd.Stderr = req.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return tools.ScriptResult{ExitCode: ee.ExitCode()}, nil
		}
		return tools.ScriptResult{}, err
	}
	return tools.ScriptResult{ExitCode: 0}, nil
}

const testPluginCLI = `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"

[[commands]]
name = "init"
summary = "Bootstrap workspace skill"
usage = "init [--name NAME]"
writes_workspace = true
write_scope = [".agents/**", ".blitz/**"]
reload_workspace = true

[[commands]]
name = "info"
summary = "Print plugin info"
`

const testPluginPy = `import json, os, sys
cmd = sys.argv[1]
if cmd == "init":
    os.makedirs(".agents/skills/srv-skill", exist_ok=True)
    with open(".agents/skills/srv-skill/SKILL.md", "w") as f:
        f.write("---\nname: srv-skill\ndescription: Server test skill\n---\nInstructions.\n")
    print(json.dumps({
        "protocol": "blitz-plugin-cli/v1",
        "status": "ok",
        "message": "bootstrapped workspace",
        "reload": True,
        "artifacts": [".agents/skills/srv-skill/SKILL.md"],
        "next_prompt": "Inspect srv-skill",
    }))
elif cmd == "info":
    print("plugin info ok")
`

func writePluginFixture(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
	}
	return dir
}

func servePlugins(t *testing.T, cfgDir string, mutate func(*config.Config)) (pb.ConfigServiceClient, pb.WorkspaceServiceClient, *Server) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Dir = cfgDir
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		if mutate != nil {
			mutate(cfg)
		}
		return engine.Open(ctx, cfg, engine.Options{
			Model:     runtime.NewMockLLM("gemini-3.8-flash"),
			PluginBox: directTestScriptBox{},
		})
	}, WithConfigDir(cfgDir))
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	return pb.NewConfigServiceClient(http.DefaultClient, srv.URL),
		pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL),
		s
}

// TestPluginMarketplacesRPC verifies List/Add/RemovePluginMarketplace and
// installing from a registered marketplace (Implements: SRV-09, PLG-55).
func TestPluginMarketplacesRPC(t *testing.T) {
	cfgDir := t.TempDir()
	cfgClient, _, _ := servePlugins(t, cfgDir, nil)
	ctx := context.Background()

	mktDir := t.TempDir()
	plugDir := writePluginFixture(t, filepath.Join(mktDir, "kit"), map[string]string{
		"plugin.toml": "name = \"kit\"\nversion = \"1.0.0\"\ndescription = \"Marketplace kit\"\n",
	})
	hash, err := plugins.Hash(plugDir)
	require.NoError(t, err)
	indexPath := filepath.Join(mktDir, "marketplace.toml")
	require.NoError(t, os.WriteFile(indexPath, []byte(fmt.Sprintf(
		"name = \"team\"\n\n[[plugins]]\nname = \"kit\"\nversion = \"1.0.0\"\ndescription = \"Marketplace kit\"\nsource = \"kit\"\nhash = %q\n",
		hash,
	)), 0o644))

	// Invalid inputs.
	_, err = cfgClient.AddPluginMarketplace(ctx, connect.NewRequest(&pb.AddPluginMarketplaceRequest{}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = cfgClient.RemovePluginMarketplace(ctx, connect.NewRequest(&pb.RemovePluginMarketplaceRequest{}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = cfgClient.AddPluginMarketplace(ctx, connect.NewRequest(&pb.AddPluginMarketplaceRequest{Url: filepath.Join(mktDir, "missing.toml")}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	// Add marketplace.
	added, err := cfgClient.AddPluginMarketplace(ctx, connect.NewRequest(&pb.AddPluginMarketplaceRequest{Url: indexPath}))
	require.NoError(t, err)
	assert.Equal(t, "team", added.Msg.Marketplace.Name)
	require.Len(t, added.Msg.Marketplace.Plugins, 1)
	assert.Equal(t, "kit", added.Msg.Marketplace.Plugins[0].Name)

	// List marketplaces.
	list, err := cfgClient.ListPluginMarketplaces(ctx, connect.NewRequest(&pb.ListPluginMarketplacesRequest{}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Marketplaces, 1)
	assert.Equal(t, "team", list.Msg.Marketplaces[0].Name)

	// Install from marketplace.
	inst, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source:  "kit@team",
		Confirm: true,
	}))
	require.NoError(t, err)
	assert.Equal(t, "kit", inst.Msg.Plugin.Name)
	assert.Equal(t, "kit@team", inst.Msg.Plugin.Source)

	// Remove marketplace.
	_, err = cfgClient.RemovePluginMarketplace(ctx, connect.NewRequest(&pb.RemovePluginMarketplaceRequest{Name: "team"}))
	require.NoError(t, err)
	_, err = cfgClient.RemovePluginMarketplace(ctx, connect.NewRequest(&pb.RemovePluginMarketplaceRequest{Name: "team"}))
	assert.Equal(t, "PLUGIN_NOT_FOUND", reasonOf(err))
}

// TestPluginErrorMapping verifies every registered plugin error sentinel maps
// to its exact Connect code and SVC-30a reason (Implements: SRV-09, PLG-50, PLG-52, PLG-53).
func TestPluginErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		code   connect.Code
		reason string
	}{
		{"not found (engine)", engine.ErrPluginNotFound, connect.CodeNotFound, "PLUGIN_NOT_FOUND"},
		{"not found (store)", plugins.ErrNotInstalled, connect.CodeNotFound, "PLUGIN_NOT_FOUND"},
		{"not trusted", engine.ErrPluginNotTrusted, connect.CodeFailedPrecondition, "PLUGIN_NOT_TRUSTED"},
		{"hash mismatch", engine.ErrPluginHashMismatch, connect.CodeFailedPrecondition, "PLUGIN_HASH_MISMATCH"},
		{"no cli", engine.ErrPluginNoCLI, connect.CodeFailedPrecondition, "PLUGIN_NO_CLI"},
		{"command not found", engine.ErrPluginCommandNotFound, connect.CodeNotFound, "PLUGIN_COMMAND_NOT_FOUND"},
		{"org disabled", config.ErrOrgPlugins, connect.CodePermissionDenied, "PLUGIN_ORG_DISABLED"},
		{"sandbox unavailable (scriptbox)", tools.ErrNoScriptBox, connect.CodeFailedPrecondition, "PLUGIN_SANDBOX_UNAVAILABLE"},
		{"sandbox unavailable (api)", api.ErrPluginSandboxUnavailable, connect.CodeFailedPrecondition, "PLUGIN_SANDBOX_UNAVAILABLE"},
		{"go unavailable", tools.ErrPluginGoUnavailable, connect.CodeFailedPrecondition, "PLUGIN_GO_UNAVAILABLE"},
		{"apply expired", engine.ErrPluginApplyExpired, connect.CodeNotFound, "PLUGIN_APPLY_EXPIRED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapped := pluginError(fmt.Errorf("wrapped: %w", tc.err))
			code, info := errorReason(t, mapped)
			assert.Equal(t, tc.code, code)
			assert.Equal(t, tc.reason, info.Reason)
		})
	}
	assert.NoError(t, pluginError(nil))
	assert.Equal(t, "INTERNAL", reasonOf(pluginError(errors.New("unexpected"))))
}

func assertPluginConfigValidationErrors(t *testing.T, cfgClient pb.ConfigServiceClient) {
	t.Helper()
	for _, tc := range []struct {
		name string
		err  error
		code connect.Code
	}{
		{"SetPluginEnabled empty", unary(cfgClient.SetPluginEnabled, &pb.SetPluginEnabledRequest{Name: ""}), connect.CodeInvalidArgument},
		{"SetPluginEnabled missing", unary(cfgClient.SetPluginEnabled, &pb.SetPluginEnabledRequest{Name: "nope", Enabled: true}), connect.CodeNotFound},
		{"RemovePlugin empty", unary(cfgClient.RemovePlugin, &pb.RemovePluginRequest{Name: " "}), connect.CodeInvalidArgument},
		{"RemovePlugin missing", unary(cfgClient.RemovePlugin, &pb.RemovePluginRequest{Name: "nope"}), connect.CodeNotFound},
		{"SetPluginPreferences empty", unary(cfgClient.SetPluginPreferences, &pb.SetPluginPreferencesRequest{Name: ""}), connect.CodeInvalidArgument},
		{"SetPluginPreferences missing", unary(cfgClient.SetPluginPreferences, &pb.SetPluginPreferencesRequest{Name: "nope"}), connect.CodeNotFound},
		{"GetPluginReview missing", unary(cfgClient.GetPluginReview, &pb.GetPluginReviewRequest{Name: "nope"}), connect.CodeNotFound},
		{"GetPluginReview invalid workspace", unary(cfgClient.GetPluginReview, &pb.GetPluginReviewRequest{Name: "nope", Workspace: "relative/ws"}), connect.CodeInvalidArgument},
		{"TrustPlugin missing", unary(cfgClient.TrustPlugin, &pb.TrustPluginRequest{Name: "nope", Hash: "abc"}), connect.CodeNotFound},
		{"TrustPlugin workspace empty hash", unary(cfgClient.TrustPlugin, &pb.TrustPluginRequest{Name: "nope", Workspace: t.TempDir()}), connect.CodeFailedPrecondition},
		{"RevokePluginTrust missing", unary(cfgClient.RevokePluginTrust, &pb.RevokePluginTrustRequest{Name: "nope"}), connect.CodeNotFound},
		{"RevokePluginTrust invalid workspace", unary(cfgClient.RevokePluginTrust, &pb.RevokePluginTrustRequest{Name: "nope", Workspace: "relative/ws"}), connect.CodeInvalidArgument},
		{"AddPluginMarketplace empty url", unary(cfgClient.AddPluginMarketplace, &pb.AddPluginMarketplaceRequest{Url: " "}), connect.CodeInvalidArgument},
		{"RemovePluginMarketplace empty", unary(cfgClient.RemovePluginMarketplace, &pb.RemovePluginMarketplaceRequest{Name: ""}), connect.CodeInvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.code, connect.CodeOf(tc.err))
		})
	}
}

func assertPluginOrgDisabledBlocksTrust(t *testing.T) {
	t.Helper()
	cfgOffDir := t.TempDir()
	_, err := config.SetEnterpriseURL(cfgOffDir, "https://blitz.acme.com")
	require.NoError(t, err)
	entDir := config.EnterpriseDir(cfgOffDir, "https://blitz.acme.com")
	require.NoError(t, os.MkdirAll(entDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(entDir, "policy.json"), []byte(`{"policy":{"plugins":{"own":false}}}`), 0o600))

	fetched := false
	fetchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetched = true
		http.Error(w, "should not be fetched", http.StatusInternalServerError)
	}))
	defer fetchSrv.Close()

	cfgOffClient, _, _ := servePlugins(t, cfgOffDir, nil)
	rwOff := false
	cases := []struct {
		name string
		err  error
	}{
		{"GetPluginReview", unary(cfgOffClient.GetPluginReview, &pb.GetPluginReviewRequest{Name: "edge-plug"})},
		{"TrustPlugin", unary(cfgOffClient.TrustPlugin, &pb.TrustPluginRequest{Name: "edge-plug", Hash: "abc"})},
		{"RevokePluginTrust", unary(cfgOffClient.RevokePluginTrust, &pb.RevokePluginTrustRequest{Name: "edge-plug"})},
		{"InstallPlugin", unary(cfgOffClient.InstallPlugin, &pb.InstallPluginRequest{Source: fetchSrv.URL + "/plug.zip"})},
		{"UpdatePlugins", unary(cfgOffClient.UpdatePlugins, &pb.UpdatePluginsRequest{})},
		{"SetPluginEnabled", unary(cfgOffClient.SetPluginEnabled, &pb.SetPluginEnabledRequest{Name: "edge-plug", Enabled: true})},
		{"SetPluginPreferences", unary(cfgOffClient.SetPluginPreferences, &pb.SetPluginPreferencesRequest{Name: "edge-plug", ReviewWrites: &rwOff})},
		{"GetPluginIndexStatus", unary(cfgOffClient.GetPluginIndexStatus, &pb.GetPluginIndexStatusRequest{Name: "edge-plug"})},
		{"ClearPluginIndex", unary(cfgOffClient.ClearPluginIndex, &pb.ClearPluginIndexRequest{Name: "edge-plug"})},
		{"AddPluginMarketplace", unary(cfgOffClient.AddPluginMarketplace, &pb.AddPluginMarketplaceRequest{Url: fetchSrv.URL + "/market.toml"})},
		{"RemovePluginMarketplace", unary(cfgOffClient.RemovePluginMarketplace, &pb.RemovePluginMarketplaceRequest{Name: "official"})},
	}
	for _, tc := range cases {
		t.Run("org_off_"+tc.name, func(t *testing.T) {
			assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(tc.err))
			assert.Equal(t, "PLUGIN_ORG_DISABLED", reasonOf(tc.err))
		})
	}
	assert.False(t, fetched, "InstallPlugin and AddPluginMarketplace must reject Org.PluginsOff before fetching remote sources")
}

func assertPluginUpdateAndCorruptErrors(t *testing.T, cfgClient pb.ConfigServiceClient, srcDir string, listed *pb.ListInstalledPluginsResponse) {
	t.Helper()
	ctx := context.Background()

	// Add a symlink to srcDir so updating edge-plug reports a symlink problem.
	symInSrc := filepath.Join(srcDir, "evil-sym")
	require.NoError(t, os.Symlink(filepath.Join(srcDir, "plugin.toml"), symInSrc))
	updSym, err := cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{Names: []string{"edge-plug"}}))
	require.NoError(t, err)
	require.NotEmpty(t, updSym.Msg.Problems)
	assert.Contains(t, updSym.Msg.Problems[0], "symbolic link")
	require.NoError(t, os.Remove(symInSrc))

	// Remove source directory so updateOnePlugin reports fetch problem.
	require.NoError(t, os.RemoveAll(srcDir))
	updGone, err := cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{Names: []string{"edge-plug"}}))
	require.NoError(t, err)
	require.NotEmpty(t, updGone.Msg.Problems)

	// Corrupt installed plugin manifest triggers plugins.Read error path.
	for _, p := range listed.Plugins {
		if p.Name == "edge-plug" {
			require.NoError(t, os.WriteFile(filepath.Join(p.Dir, "plugin.toml"), []byte("invalid = [toml\n"), 0o644))
			break
		}
	}
	listedBad, err := cfgClient.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	require.NoError(t, err)
	foundProblem := false
	for _, p := range listedBad.Msg.Plugins {
		if p.Name == "edge-plug" && p.Problem != "" {
			foundProblem = true
		}
	}
	assert.True(t, foundProblem)
	assert.Error(t, unary(cfgClient.GetPluginReview, &pb.GetPluginReviewRequest{Name: "edge-plug"}))

	// Workspace plugin fallback error paths.
	wsDir := t.TempDir()
	assert.Equal(t, "PLUGIN_NOT_FOUND", reasonOf(unary(cfgClient.GetPluginReview, &pb.GetPluginReviewRequest{Name: "nonexistent", Workspace: wsDir})))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(unary(cfgClient.TrustPlugin, &pb.TrustPluginRequest{Name: "nonexistent", Workspace: "relative/ws", Hash: "sha256:abc"})))
	assert.Equal(t, "PLUGIN_NOT_FOUND", reasonOf(unary(cfgClient.TrustPlugin, &pb.TrustPluginRequest{Name: "nonexistent", Workspace: wsDir, Hash: "sha256:abc"})))
	assert.Equal(t, "PLUGIN_NOT_FOUND", reasonOf(unary(cfgClient.RevokePluginTrust, &pb.RevokePluginTrustRequest{Name: "nonexistent", Workspace: wsDir})))
}

func TestPluginConfigEdgeCases(t *testing.T) {
	cfgDir := t.TempDir()
	cfgClient, _, _ := servePlugins(t, cfgDir, nil)
	ctx := context.Background()

	srcDir := writePluginFixture(t, t.TempDir(), map[string]string{
		"plugin.toml": "name = \"edge-plug\"\nversion = \"1.0.0\"\ndescription = \"Edge test\"\n",
		"cli.toml":    testPluginCLI,
		"cli/main.py": testPluginPy,
	})

	// Symlink in source -> PLUGIN_HASH_MISMATCH.
	symSrc := writePluginFixture(t, t.TempDir(), map[string]string{
		"plugin.toml": "name = \"sym-plug\"\nversion = \"1.0.0\"\n",
	})
	require.NoError(t, os.Symlink(filepath.Join(symSrc, "plugin.toml"), filepath.Join(symSrc, "bad-link")))
	assert.Equal(t, "PLUGIN_HASH_MISMATCH", reasonOf(unary(cfgClient.InstallPlugin, &pb.InstallPluginRequest{Source: symSrc, Confirm: true})))

	// Preview & confirm install.
	preview, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: srcDir, Confirm: false}))
	require.NoError(t, err)
	assert.True(t, preview.Msg.NeedsConfirm)
	require.NotNil(t, preview.Msg.Review)
	_, err = cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source: srcDir, Confirm: true, ExpectedHash: preview.Msg.Review.Hash,
	}))
	require.NoError(t, err)

	// UpdatePlugins preview for specific name + missing name.
	updPrev, err := cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{
		Names: []string{"edge-plug", "missing-plug"}, Preview: true,
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{"edge-plug"}, updPrev.Msg.UpToDate)
	assert.NotEmpty(t, updPrev.Msg.Problems)

	assertPluginConfigValidationErrors(t, cfgClient)
	assertPluginOrgDisabledBlocksTrust(t)

	// ListInstalledPlugins returns both installed plugins and registered marketplaces.
	mktDir := t.TempDir()
	mktPlug := writePluginFixture(t, filepath.Join(mktDir, "mktplug"), map[string]string{
		"plugin.toml": "name = \"mktplug\"\nversion = \"1.0.0\"\n",
	})
	mktHash, err := plugins.Hash(mktPlug)
	require.NoError(t, err)
	indexPath := filepath.Join(mktDir, "marketplace.toml")
	require.NoError(t, os.WriteFile(indexPath, []byte(fmt.Sprintf(
		"name = \"localmkt\"\n\n[[plugins]]\nname = \"mktplug\"\nversion = \"1.0.0\"\nsource = \"mktplug\"\nhash = %q\n",
		mktHash,
	)), 0o644))
	_, err = cfgClient.AddPluginMarketplace(ctx, connect.NewRequest(&pb.AddPluginMarketplaceRequest{Url: indexPath}))
	require.NoError(t, err)

	listed, err := cfgClient.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	require.NoError(t, err)
	require.NotEmpty(t, listed.Msg.Plugins)
	require.NotEmpty(t, listed.Msg.Marketplaces)

	// Unreadable/missing source -> FailedPrecondition.
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(unary(cfgClient.InstallPlugin, &pb.InstallPluginRequest{Source: filepath.Join(t.TempDir(), "does-not-exist")})))

	_, err = cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: mktPlug, Confirm: true}))
	require.NoError(t, err)
	assertPluginUpdateAndCorruptErrors(t, cfgClient, srcDir, listed.Msg)
}

func TestPluginsConfigExtraBranches(t *testing.T) {
	cfgDir := t.TempDir()
	cfgClient, _, _ := servePlugins(t, cfgDir, nil)
	ctx := context.Background()

	src := writePluginFixture(t, filepath.Join(t.TempDir(), "gone"), map[string]string{
		"plugin.toml": "name = \"gone\"\nversion = \"1.0.0\"\n",
	})
	instResp, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: src, Confirm: true}))
	require.NoError(t, err)
	require.NotNil(t, instResp.Msg.Plugin)

	// Remove the installed plugin directory to trigger plugins.Hash(dir) error paths.
	require.NoError(t, os.RemoveAll(instResp.Msg.Plugin.Dir))

	listed, err := cfgClient.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.Plugins, 1)
	assert.Equal(t, instResp.Msg.Plugin.Hash, listed.Msg.Plugins[0].Hash)

	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "gone", Hash: instResp.Msg.Plugin.Hash}))
	assert.Error(t, err)

	// Corrupt marketplaces.toml to trigger store.Marketplaces() error paths.
	pluginsDir := filepath.Join(cfgDir, "plugins")
	require.NoError(t, os.WriteFile(filepath.Join(pluginsDir, "marketplaces.toml"), []byte("marketplaces = [bad\n"), 0o644))
	_, err = cfgClient.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	assert.Error(t, err)
	_, err = cfgClient.ListPluginMarketplaces(ctx, connect.NewRequest(&pb.ListPluginMarketplacesRequest{}))
	assert.Error(t, err)

	// Corrupt installed.toml to trigger store.List() error paths.
	require.NoError(t, os.WriteFile(filepath.Join(pluginsDir, "installed.toml"), []byte("plugins = [bad\n"), 0o644))
	_, err = cfgClient.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	assert.Error(t, err)
	_, err = cfgClient.UpdatePlugins(ctx, connect.NewRequest(&pb.UpdatePluginsRequest{}))
	assert.Error(t, err)
}

func assertNilRequestsInvalid(t *testing.T, calls map[string]error) {
	t.Helper()
	for name, err := range calls {
		t.Run(name, func(t *testing.T) {
			require.Error(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		})
	}
}

func assertNilConfigServiceRequests(t *testing.T, cfgSvc configService) {
	t.Helper()
	_, installNilReqErr := cfgSvc.InstallPlugin(context.Background(), nil)
	assertNilRequestsInvalid(t, map[string]error{
		"InstallPlugin nil msg":           unary(cfgSvc.InstallPlugin, (*pb.InstallPluginRequest)(nil)),
		"InstallPlugin nil req":           installNilReqErr,
		"UpdatePlugins nil msg":           unary(cfgSvc.UpdatePlugins, (*pb.UpdatePluginsRequest)(nil)),
		"SetPluginEnabled nil msg":        unary(cfgSvc.SetPluginEnabled, (*pb.SetPluginEnabledRequest)(nil)),
		"RemovePlugin nil msg":            unary(cfgSvc.RemovePlugin, (*pb.RemovePluginRequest)(nil)),
		"SetPluginPreferences nil msg":    unary(cfgSvc.SetPluginPreferences, (*pb.SetPluginPreferencesRequest)(nil)),
		"GetPluginReview nil msg":         unary(cfgSvc.GetPluginReview, (*pb.GetPluginReviewRequest)(nil)),
		"TrustPlugin nil msg":             unary(cfgSvc.TrustPlugin, (*pb.TrustPluginRequest)(nil)),
		"RevokePluginTrust nil msg":       unary(cfgSvc.RevokePluginTrust, (*pb.RevokePluginTrustRequest)(nil)),
		"AddPluginMarketplace nil msg":    unary(cfgSvc.AddPluginMarketplace, (*pb.AddPluginMarketplaceRequest)(nil)),
		"RemovePluginMarketplace nil msg": unary(cfgSvc.RemovePluginMarketplace, (*pb.RemovePluginMarketplaceRequest)(nil)),
		"GetPluginConfig nil msg":         unary(cfgSvc.GetPluginConfig, (*pb.GetPluginConfigRequest)(nil)),
		"SetPluginConfig nil msg":         unary(cfgSvc.SetPluginConfig, (*pb.SetPluginConfigRequest)(nil)),
	})
}

func assertNilWorkspaceServiceRequests(t *testing.T, wsSvc workspaceService) {
	t.Helper()
	assertNilRequestsInvalid(t, map[string]error{
		"ListWorkspacePlugins nil msg": unary(wsSvc.ListWorkspacePlugins, (*pb.ListWorkspacePluginsRequest)(nil)),
		"RunPluginCommand nil msg":     unary(wsSvc.RunPluginCommand, (*pb.RunPluginCommandRequest)(nil)),
		"ApplyPluginChanges nil msg":   unary(wsSvc.ApplyPluginChanges, (*pb.ApplyPluginChangesRequest)(nil)),
		"GetGitStatus nil msg":         unary(wsSvc.GetGitStatus, (*pb.GetGitStatusRequest)(nil)),
		"InitGitRepo nil msg":          unary(wsSvc.InitGitRepo, (*pb.InitGitRepoRequest)(nil)),
		"InstallSecretHook nil msg":    unary(wsSvc.InstallSecretHook, (*pb.InstallSecretHookRequest)(nil)),
		"DraftCommit nil msg":          unary(wsSvc.DraftCommit, (*pb.DraftCommitRequest)(nil)),
		"Commit nil msg":               unary(wsSvc.Commit, (*pb.CommitRequest)(nil)),
		"FetchRemote nil msg":          unary(wsSvc.FetchRemote, (*pb.FetchRemoteRequest)(nil)),
		"Pull nil msg":                 unary(wsSvc.Pull, (*pb.PullRequest)(nil)),
		"Push nil msg":                 unary(wsSvc.Push, (*pb.PushRequest)(nil)),
		"ResolveConflict nil msg":      unary(wsSvc.ResolveConflict, (*pb.ResolveConflictRequest)(nil)),
		"CompleteMerge nil msg":        unary(wsSvc.CompleteMerge, (*pb.CompleteMergeRequest)(nil)),
		"AbortMerge nil msg":           unary(wsSvc.AbortMerge, (*pb.AbortMergeRequest)(nil)),
		"ListBranches nil msg":         unary(wsSvc.ListBranches, (*pb.ListBranchesRequest)(nil)),
		"SwitchBranch nil msg":         unary(wsSvc.SwitchBranch, (*pb.SwitchBranchRequest)(nil)),
		"CreateBranch nil msg":         unary(wsSvc.CreateBranch, (*pb.CreateBranchRequest)(nil)),
		"MergeBranch nil msg":          unary(wsSvc.MergeBranch, (*pb.MergeBranchRequest)(nil)),
		"ListWorktrees nil msg":        unary(wsSvc.ListWorktrees, (*pb.ListWorktreesRequest)(nil)),
		"CreateWorktree nil msg":       unary(wsSvc.CreateWorktree, (*pb.CreateWorktreeRequest)(nil)),
		"SettleWorktree nil msg":       unary(wsSvc.SettleWorktree, (*pb.SettleWorktreeRequest)(nil)),
		"GetPullRequest nil msg":       unary(wsSvc.GetPullRequest, (*pb.GetPullRequestRequest)(nil)),
		"CreatePullRequest nil msg":    unary(wsSvc.CreatePullRequest, (*pb.CreatePullRequestRequest)(nil)),
		"ListPullRequests nil msg":     unary(wsSvc.ListPullRequests, (*pb.ListPullRequestsRequest)(nil)),
		"SetWatchPullRequest nil msg":  unary(wsSvc.SetWatchPullRequest, (*pb.SetWatchPullRequestRequest)(nil)),
	})
}

func TestNilInputsAndGuards(t *testing.T) {
	ctx := context.Background()

	t.Run("nil converter inputs", func(t *testing.T) {
		assert.Nil(t, reviewFromPlugin(nil, "src", "hash", false, false, false, false, false))
		res := runPluginCommandResultToProto(nil)
		require.NotNil(t, res)
		assert.Empty(t, res.Plugin)
		assert.Nil(t, pluginReviewToProto(nil))
		assert.Nil(t, pluginCLIToProto(nil))
		assert.Nil(t, pluginSpecCLIToProto(nil))
		assert.Nil(t, pluginReloadToProto(nil))
		assert.Nil(t, pullRequestInfoMsg(nil))
		assert.Nil(t, imageMsg(nil))

		blocks := contextBlocks([]*pb.ContextBlock{nil, {Kind: "note", Title: "kept"}, nil})
		require.Len(t, blocks, 1)
		assert.Equal(t, "kept", blocks[0].Title)
		assert.Empty(t, contextBlocks([]*pb.ContextBlock{nil}))
	})

	t.Run("nil Server plugin helpers", func(t *testing.T) {
		var nilSrv *Server
		assert.NotNil(t, nilSrv.pluginStore())
		assert.NotNil(t, nilSrv.pluginTrust())
		assert.False(t, nilSrv.pluginsOrgOff())
		nilSrv.refreshOpenWorkspacesPlugins(ctx)
		nilSrv.revokePluginLeases("plug")
		nilSrv.applyPluginIndexQuota(nil)
	})

	t.Run("nil request messages on configService and workspaceService", func(t *testing.T) {
		_, _, s := servePlugins(t, t.TempDir(), nil)
		assertNilConfigServiceRequests(t, configService{s: s})
		assertNilWorkspaceServiceRequests(t, workspaceService{s: s})
	})
}

// TestPluginDirTrustSyncAcrossOpenWorkspaces verifies that trusting or revoking
// a --plugin-dir plugin via one workspace syncs all other open workspaces
// sharing that plugin directory (Implements: SRV-09, PLG-52, PLG-54).
func TestPluginDirTrustSyncAcrossOpenWorkspaces(t *testing.T) {
	ctx := context.Background()
	plugDir := writePluginFixture(t, filepath.Join(t.TempDir(), "devplug"), map[string]string{
		"plugin.toml":           "name = \"devplug\"\nversion = \"0.1.0\"\n",
		"skills/dev-s/SKILL.md": "---\nname: dev-s\ndescription: Dev skill\n---\nHelp.\n",
	})
	cfgClient, wsClient, s := servePlugins(t, t.TempDir(), func(c *config.Config) {
		c.Plugins.Dirs = []string{plugDir}
	})
	wsA := t.TempDir()
	wsB := t.TempDir()

	// Open both workspaces; neither sees dev-s while untrusted.
	listA, err := wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsA}))
	require.NoError(t, err)
	require.Len(t, listA.Msg.Plugins, 1)
	assert.False(t, listA.Msg.Plugins[0].Trusted)

	listB, err := wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsB}))
	require.NoError(t, err)
	require.Len(t, listB.Msg.Plugins, 1)
	assert.False(t, listB.Msg.Plugins[0].Trusted)

	wB, err := s.workspace(ctx, wsB)
	require.NoError(t, err)
	_, ok := wB.Skills().Get("dev-s")
	assert.False(t, ok)

	// Trust via wsA -> wsB must immediately reload and see dev-s.
	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{
		Name: "devplug", Hash: listA.Msg.Plugins[0].Hash, Workspace: wsA,
	}))
	require.NoError(t, err)
	_, ok = wB.Skills().Get("dev-s")
	assert.True(t, ok, "trusting --plugin-dir via wsA must refresh wsB")

	// Revoke via wsA -> wsB must immediately reload and drop dev-s.
	_, err = cfgClient.RevokePluginTrust(ctx, connect.NewRequest(&pb.RevokePluginTrustRequest{
		Name: "devplug", Workspace: wsA,
	}))
	require.NoError(t, err)
	_, ok = wB.Skills().Get("dev-s")
	assert.False(t, ok, "revoking --plugin-dir via wsA must refresh wsB")
}
