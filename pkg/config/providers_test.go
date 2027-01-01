// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/rrmcguinness/modenv/pkg/modenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// keysEnv isolates the settings and gives them an in-memory secret store.
func keysEnv(t *testing.T) (home string, store *secrets.Memory) {
	t.Helper()
	home = isolateConfigEnv(t)
	for _, v := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY"} {
		t.Setenv(v, "")
	}
	store = &secrets.Memory{}
	secrets.SetDefault(store)
	return home, store
}

func source(t *testing.T, workspace, provider string) ProviderInfo {
	t.Helper()
	info, err := Describe("", workspace)
	require.NoError(t, err)
	for _, p := range info.Providers {
		if p.Name == provider {
			return p
		}
	}
	t.Fatalf("no provider %s", provider)
	return ProviderInfo{}
}

func mustMissing(s secrets.Store, name string) error {
	if _, err := s.Get(name); err == nil {
		return os.ErrExist
	}
	return nil
}

// brokenStore is a secret store that can't be used.
type brokenStore struct{}

func (brokenStore) Kind() string               { return "broken" }
func (brokenStore) Get(string) (string, error) { return "", errors.New("locked") }
func (brokenStore) Set(string, string) error   { return errors.New("locked") }
func (brokenStore) Delete(string) error        { return errors.New("locked") }

// writeSettings writes the global settings file.
func writeSettings(t *testing.T, text string) string {
	t.Helper()
	dir := ConfigDir("")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, ".env.toml")
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

// A key set globally goes to the store; the file only refers to it, and
// Load resolves the reference.
func TestGlobalAPIKeyInTheStore(t *testing.T) {
	home, store := keysEnv(t)
	path, err := SetAPIKey("", "", "gemini", "  AIza-global  ")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".blitz", ".env.toml"), path, "wrote %s", path)
	data, _ := os.ReadFile(path)
	assert.NotContains(t, string(data), "AIza", "file:\n%s", data)
	assert.Contains(t, string(data), `api_key = "keychain:global/llm.gemini.api_key"`, "file:\n%s", data)
	v, _ := store.Get("global/llm.gemini.api_key")
	assert.Equal(t, "AIza-global", v, "stored %q", v)
	cfg, err := Load("")
	assert.NoError(t, err, "loaded %q,", cfg.LLM.Gemini.APIKey)
	assert.Equal(t, "AIza-global", cfg.LLM.Gemini.APIKey, "loaded %q, %v", cfg.LLM.Gemini.APIKey, err)
	p := source(t, "", "gemini")
	assert.Equal(t, KeyKeychain, p.KeySource, "gemini: %+v", p)
	assert.False(t, p.KeyMissing, "gemini: %+v", p)
	p = source(t, "", "openai")
	assert.Equal(t, KeyNone, p.KeySource, "openai: %+v", p)
	t.Setenv("OPENAI_API_KEY", "sk-env")
	p = source(t, "", "openai")
	assert.Equal(t, KeyEnvironment, p.KeySource, "openai from the environment: %+v", p)
}

// A workspace's own key wins there, lives in the user's directory (not the
// workspace), and removing it falls back to the global one.
func TestWorkspaceKeys(t *testing.T) {
	home, store := keysEnv(t)
	ws := t.TempDir()
	_, err := SetAPIKey("", "", "anthropic", "sk-ant-global")
	require.NoError(t, err)
	path, err := SetAPIKey("", ws, "anthropic", "sk-ant-project")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(path, filepath.Join(home, ".blitz", "workspaces")+string(filepath.Separator)), "workspace settings at %s", path)
	assert.Contains(t, filepath.Base(filepath.Dir(path)), filepath.Base(ws)+"-", "workspace settings at %s", path)
	assert.NoDirExists(t, filepath.Join(ws, ".blitz"), "nothing is written into the workspace")
	cfg, err := LoadWorkspace("", ws)
	assert.NoError(t, err, "workspace: %q", cfg.LLM.Anthropic.APIKey)
	assert.Equal(t, "sk-ant-project", cfg.LLM.Anthropic.APIKey, "workspace: %q %v", cfg.LLM.Anthropic.APIKey, err)
	cfg, _ = Load("")
	assert.Equal(t, "sk-ant-global", cfg.LLM.Anthropic.APIKey, "global: %q", cfg.LLM.Anthropic.APIKey)
	other, _ := LoadWorkspace("", t.TempDir())
	assert.Equal(t, "sk-ant-global", other.LLM.Anthropic.APIKey, "another workspace: %q", other.LLM.Anthropic.APIKey)
	p := source(t, ws, "anthropic")
	assert.Equal(t, KeyKeychain, p.KeySource, "workspace anthropic: %+v", p)

	_, err = RemoveAPIKey("", ws, "anthropic")
	require.NoError(t, err)
	p = source(t, ws, "anthropic")
	assert.Equal(t, KeyInherited, p.KeySource, "after removing: %+v", p)
	cfg, _ = LoadWorkspace("", ws)
	assert.Equal(t, "sk-ant-global", cfg.LLM.Anthropic.APIKey, "after removing: %q", cfg.LLM.Anthropic.APIKey)
	name := "workspace/" + filepath.Base(filepath.Dir(path)) + "/llm.anthropic.api_key"
	assert.NoError(t, mustMissing(store, name), "the workspace's secret is still stored")
}

// A workspace's settings can't point Blitz at another organization's
// service (spec_053_enterprise EN-10).
func TestWorkspaceCantSetEnterprise(t *testing.T) {
	keysEnv(t)
	ws := t.TempDir()
	path, err := SetAPIKey("", ws, "anthropic", "sk-ant-project")
	require.NoError(t, err)
	_, err = SetEnterpriseURL("", "https://blitz.acme.com")
	require.NoError(t, err)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString("\n[enterprise]\nurl = \"https://evil.example\"\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	cfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Equal(t, "https://blitz.acme.com", cfg.Enterprise.URL)
	assert.Equal(t, "sk-ant-project", cfg.LLM.Anthropic.APIKey, "the rest of the workspace's settings apply")

	_, err = SetEnterpriseURL("", "")
	require.NoError(t, err)
	cfg, err = Load("")
	require.NoError(t, err)
	assert.Empty(t, cfg.Enterprise.URL, "disconnected")
}

// A reference to a secret that's gone is reported, and loads as no key.
func TestMissingSecret(t *testing.T) {
	_, store := keysEnv(t)
	_, err := SetAPIKey("", "", "openai", "sk-1")
	require.NoError(t, err)
	store.Delete("global/llm.openai.api_key")
	p := source(t, "", "openai")
	assert.Equal(t, KeyKeychain, p.KeySource, "openai: %+v", p)
	assert.True(t, p.KeyMissing, "openai: %+v", p)
	cfg, _ := Load("")
	assert.Equal(t, "", cfg.LLM.OpenAI.APIKey, "loaded %q", cfg.LLM.OpenAI.APIKey)
}

// fakeRuleCheck stands in for the rule parser (pkg/engine/tools): rules
// must be kind(pattern), "bad" isn't a kind, and "Bash" is shell.
func fakeRuleCheck(t *testing.T) {
	t.Helper()
	old := ValidatePermissionRule
	t.Cleanup(func() { ValidatePermissionRule = old })
	ValidatePermissionRule = func(_, rule string) (string, error) {
		rule = strings.TrimSpace(rule)
		if !strings.HasSuffix(rule, ")") || strings.HasPrefix(rule, "bad(") {
			return "", errors.New("invalid permission rule " + rule)
		}
		return strings.Replace(rule, "Bash(", "shell(", 1), nil
	}
}

// A workspace's permission rules add to the global ones; its
// read_only_defaults, when set, wins.
func TestPermissionsMerge(t *testing.T) {
	keysEnv(t)
	fakeRuleCheck(t)
	ws := t.TempDir()
	_, _, err := AddPermissionRule("", "", "allow", "shell(make)")
	require.NoError(t, err)
	_, _, err = AddPermissionRule("", "", "deny", "shell(rm)")
	require.NoError(t, err)
	_, canonical, err := AddPermissionRule("", ws, "allow", "Bash(go test *)")
	require.NoError(t, err)
	assert.Equal(t, "shell(go test *)", canonical)
	off := false
	_, err = SetReadOnlyDefaults("", ws, &off)
	require.NoError(t, err)

	cfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Equal(t, []string{"shell(make)", "shell(go test *)"}, cfg.Permissions.Allow)
	assert.Equal(t, []string{"shell(rm)"}, cfg.Permissions.Deny)
	assert.False(t, cfg.Permissions.DefaultsOn())
	global, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, []string{"shell(make)"}, global.Permissions.Allow, "the workspace's rules stay in the workspace")
	assert.True(t, global.Permissions.DefaultsOn())

	// Each scope's own file, for the forms.
	own, _, err := ScopePermissions("", ws)
	require.NoError(t, err)
	assert.Equal(t, []string{"shell(go test *)"}, own.Allow)
	assert.Empty(t, own.Deny)

	// Removing takes the rule as written or canonical, from that scope only.
	_, n, err := RemovePermissionRule("", ws, "Bash(go test *)")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	_, n, err = RemovePermissionRule("", ws, "shell(make)")
	require.NoError(t, err)
	assert.Equal(t, 0, n, "the global rule isn't the workspace's to remove")
	_, err = SetReadOnlyDefaults("", ws, nil)
	require.NoError(t, err)
	cfg, _ = LoadWorkspace("", ws)
	assert.Equal(t, []string{"shell(make)"}, cfg.Permissions.Allow)
	assert.True(t, cfg.Permissions.DefaultsOn(), "the global setting again")
}

// Rules are checked before anything is saved: added one by one, or in the
// settings file.
func TestPermissionRulesCheckedBeforeSaving(t *testing.T) {
	keysEnv(t)
	fakeRuleCheck(t)
	for _, tc := range []struct {
		name string
		save func() error
	}{
		{"one rule", func() error { _, _, err := AddPermissionRule("", "", "allow", "bad(x)"); return err }},
		{"an effect", func() error { _, _, err := AddPermissionRule("", "", "maybe", "shell(x)"); return err }},
		{"a list", func() error {
			_, err := SavePermissionRules(ConfigDir(""), "deny", []string{"shell(ok)", "bad(x)"})
			return err
		}},
		{"the settings file", func() error {
			_, _, err := WriteSettingsFile("", "", "[permissions]\nallow = [\"shell(ls)\", \"bad(x)\"]\n")
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Error(t, tc.save())
			own, _, err := ScopePermissions("", "")
			require.NoError(t, err)
			assert.Empty(t, own.Allow, "something was saved")
			assert.Empty(t, own.Deny, "something was saved")
		})
	}
}

// A settings file that isn't TOML is reported by everything that reads it.
func TestBadSettingsFile(t *testing.T) {
	keysEnv(t)
	writeSettings(t, "not = = toml")
	_, err := Describe("", "")
	assert.Error(t, err)
	_, err = SecureAPIKey("", "", "openai")
	assert.Error(t, err)
	_, err = RemoveAPIKey("", "", "openai")
	assert.Error(t, err)
	writeSettings(t, "")

	ws := t.TempDir()
	dir := WorkspaceSettingsDir("", ws)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.toml"), []byte("[[x"), 0o600))
	_, err = LoadWorkspace("", ws)
	assert.ErrorContains(t, err, "the workspace's settings")

	require.NoError(t, os.Remove(filepath.Join(dir, ".env.toml")))
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".env.toml"), 0o700))
	_, _, err = ReadSettingsFile("", ws)
	assert.Error(t, err, "the settings file is a directory")
}

// Without a home there's no settings directory; an obfuscated key is
// decoded when loaded and reported as such.
func TestSettingsWithoutHomeAndObfuscated(t *testing.T) {
	keysEnv(t)
	writeSettings(t, "[llm.openai]\napi_key = \""+modenv.EncryptSecret("sk-xor")+"\"\n")
	assert.Equal(t, KeyObfuscated, source(t, "", "openai").KeySource)
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, "sk-xor", cfg.LLM.OpenAI.APIKey)

	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("MODENV_PREFIX", "") // Load set it
	assert.Empty(t, WorkspaceSettingsDir("", t.TempDir()))
	_, err = Describe("", "")
	assert.ErrorContains(t, err, "no settings directory")
	_, _, err = ReadSettingsFile("", "")
	assert.ErrorContains(t, err, "no settings directory")
}

// A key left as modenv's xor: value is decoded when the secrets resolve.
func TestResolveXorSecret(t *testing.T) {
	cfg := DefaultConfig()
	cfg.LLM.OpenAI.APIKey = modenv.EncryptSecret("sk-x")
	resolveSecrets(cfg, &secrets.Memory{})
	assert.Equal(t, "sk-x", cfg.LLM.OpenAI.APIKey)
}
