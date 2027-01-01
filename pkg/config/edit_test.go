// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Without a rule parser, rules are taken as written (trimmed).
func TestValidRuleUnset(t *testing.T) {
	old := ValidatePermissionRule
	ValidatePermissionRule = nil
	t.Cleanup(func() { ValidatePermissionRule = old })
	got, err := validRule("allow", "  anything  ")
	require.NoError(t, err)
	assert.Equal(t, "anything", got)
}

// Removing a rule under one effect leaves the same rule under the others;
// no effect removes it from every list (scan N26-desktop-1#15).
func TestRemovePermissionRuleFrom(t *testing.T) {
	seed := func(t *testing.T) {
		t.Helper()
		keysEnv(t)
		for _, r := range [][2]string{{"allow", "shell(make)"}, {"ask", "shell(git push *)"}, {"deny", "shell(git push *)"}} {
			_, _, err := AddPermissionRule("", "", r[0], r[1])
			require.NoError(t, err)
		}
	}
	for name, tc := range map[string]struct {
		effect           string
		removed          int
		allow, ask, deny []string
	}{
		"ask alone":  {effect: "ask", removed: 1, allow: []string{"shell(make)"}, deny: []string{"shell(git push *)"}},
		"deny alone": {effect: "deny", removed: 1, allow: []string{"shell(make)"}, ask: []string{"shell(git push *)"}},
		"every list": {removed: 2, allow: []string{"shell(make)"}},
		"not there":  {effect: "allow", removed: 0, allow: []string{"shell(make)"}, ask: []string{"shell(git push *)"}, deny: []string{"shell(git push *)"}},
	} {
		t.Run(name, func(t *testing.T) {
			seed(t)
			_, n, err := RemovePermissionRuleFrom("", "", "shell(git push *)", tc.effect)
			require.NoError(t, err)
			assert.Equal(t, tc.removed, n)
			p, _, err := ScopePermissions("", "")
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.allow, p.Allow)
			assert.ElementsMatch(t, tc.ask, p.Ask)
			assert.ElementsMatch(t, tc.deny, p.Deny)
		})
	}

	t.Run("bad effect", func(t *testing.T) {
		seed(t)
		_, n, err := RemovePermissionRuleFrom("", "", "shell(git push *)", "maybe")
		require.ErrorContains(t, err, "unknown permission effect")
		assert.Equal(t, 0, n)
		p, _, err := ScopePermissions("", "")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"shell(make)"}, p.Allow)
		assert.ElementsMatch(t, []string{"shell(git push *)"}, p.Ask)
		assert.ElementsMatch(t, []string{"shell(git push *)"}, p.Deny)
	})
}

// Rule edits refuse bad rules and effects, keep a rule that's there
// already, and report a settings file they can't read.
func TestPermissionRuleErrors(t *testing.T) {
	keysEnv(t)
	fakeRuleCheck(t)
	_, _, err := AddPermissionRule("", "", "allow", "bad(x)")
	assert.ErrorContains(t, err, "invalid permission rule")
	_, _, err = AddPermissionRule("", "", "maybe", "shell(x)")
	assert.ErrorContains(t, err, "unknown permission effect")
	_, err = SavePermissionRules(ConfigDir(""), "maybe", nil)
	assert.ErrorContains(t, err, "unknown permission effect")

	_, _, err = AddPermissionRule("", "", "allow", "shell(make)")
	require.NoError(t, err)
	path, canonical, err := AddPermissionRule("", "", "allow", "shell(make)")
	require.NoError(t, err)
	assert.Equal(t, "shell(make)", canonical)
	p, _, err := ScopePermissions("", "")
	require.NoError(t, err)
	assert.Equal(t, []string{"shell(make)"}, p.Allow, "kept once")

	require.NoError(t, os.WriteFile(path, []byte("[[permissions"), 0o600))
	_, _, err = ScopePermissions("", "")
	assert.Error(t, err)
	_, _, err = AddPermissionRule("", "", "allow", "shell(x)")
	assert.Error(t, err)
	_, _, err = RemovePermissionRule("", "", "shell(x)")
	assert.Error(t, err)

	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	_, _, err = ScopePermissions("", "")
	assert.ErrorContains(t, err, "no settings directory")
}

// editConfigFile refuses no directory, a file it can't read, and a directory it can't make or write.
func TestEditConfigFileErrors(t *testing.T) {
	keep := func(doc string) string { return doc }
	ok := func(map[string]any) error { return nil }
	_, err := editConfigFile("", keep, ok)
	assert.ErrorContains(t, err, "no configuration directory")

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".env.toml"), 0o700))
	_, err = editConfigFile(dir, keep, ok)
	assert.Error(t, err, "the settings file is a directory")

	if os.Geteuid() != 0 { // root writes anywhere
		ro := filepath.Join(t.TempDir(), "ro")
		require.NoError(t, os.Mkdir(ro, 0o500))
		_, err = editConfigFile(filepath.Join(ro, "sub"), keep, ok)
		assert.Error(t, err, "a directory it can't make")
		_, err = editConfigFile(ro, keep, ok)
		assert.Error(t, err, "a directory it can't write")
	}
}

// A trailing comment is kept when a value is replaced, even after a
// string with an escaped quote.
func TestSetTOMLKeyKeepsComment(t *testing.T) {
	doc := "[ui]\nlocale = \"a\\\"b\" # mine\n"
	assert.Equal(t, "[ui]\nlocale = \"es\"   # mine\n", setTOMLKey(doc, "ui", "locale", `"es"`))
}

// Forgetting an unknown workspace is fine; a decision that can't be saved
// is reported.
func TestTrustStoreErrors(t *testing.T) {
	dir := t.TempDir()
	s := OpenTrustStore(dir)
	assert.NoError(t, s.Forget("/nowhere"))

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "trust.json", "x"), 0o700))
	assert.ErrorContains(t, s.Set("/w", "h", true), "saving the trust decision")

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	assert.Error(t, OpenTrustStore(filepath.Join(file, "sub")).Set("/w", "h", true), "a directory it can't make")
	if os.Geteuid() != 0 {
		ro := filepath.Join(t.TempDir(), "ro")
		require.NoError(t, os.Mkdir(ro, 0o500))
		assert.Error(t, OpenTrustStore(ro).Set("/w", "h", true), "a directory it can't write")
	}
}

// Small accessors: memory notes default on, hooks describe what they run,
// and the language servers follow the settings.
func TestFeatureAccessors(t *testing.T) {
	off := false
	assert.True(t, MemoryConfig{}.AutoOn())
	assert.False(t, MemoryConfig{Auto: &off}.AutoOn())

	assert.Equal(t, HookCommand, HookConfig{}.Kind())
	assert.Equal(t, "POST https://x", HookConfig{Type: HookHTTP, URL: "https://x"}.Describe())
	assert.Equal(t, "POST https://x (headers X-A, X-B; environment variables ANTHROPIC_API_KEY)",
		HookConfig{Type: HookHTTP, URL: "https://x", Headers: map[string]string{"X-B": "b", "X-A": "$ANTHROPIC_API_KEY"}, AllowedEnvVars: []string{"ANTHROPIC_API_KEY"}}.Describe(),
		"what leaves the computer is shown before trust (N26 api-client-config#2)")
	assert.Equal(t, "prompt: check", HookConfig{Type: HookPrompt, Prompt: "check"}.Describe())
	assert.Equal(t, "a b", HookConfig{Command: "ignored", Args: []string{"a", "b"}}.Describe())
	assert.Equal(t, "run.sh", HookConfig{Command: "run.sh"}.Describe())
	assert.Len(t, HooksConfig{PreTool: []HookConfig{{}}, Stop: []HookConfig{{}, {}}}.All(), 3)

	cfg := DefaultConfig()
	cfg.LSP = map[string]LSPServerConfig{
		"go":     {Command: []string{"my-gopls"}, WSL: "Ubuntu-24.04"},
		"rust":   {WSL: "default"},
		"python": {Disabled: true},
		"zig":    {Command: []string{"zls"}, Extensions: []string{".zig"}, WSL: "true"},
		"empty":  {Command: []string{"x"}},
	}
	got := cfg.LSPServers()
	assert.Equal(t, []string{"my-gopls"}, got["go"].Command)
	assert.Equal(t, DefaultLSPServers["go"].Extensions, got["go"].Extensions)
	assert.Equal(t, "Ubuntu-24.04", got["go"].WSL)
	assert.Equal(t, DefaultLSPServers["rust"].Command, got["rust"].Command)
	assert.Equal(t, DefaultLSPServers["rust"].Extensions, got["rust"].Extensions)
	assert.Equal(t, "default", got["rust"].WSL)
	assert.Equal(t, DefaultLSPServers["r"], got["r"])
	assert.Equal(t, DefaultLSPServers["starlark"], got["starlark"])
	assert.Equal(t, []string{"starpls"}, got["starlark"].Command)
	assert.NotContains(t, got, "python")
	assert.NotContains(t, got, "empty", "no extensions")
	assert.Equal(t, []string{".zig"}, got["zig"].Extensions)
	assert.Equal(t, "true", got["zig"].WSL)

	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	assert.Equal(t, ".blitz", Dir())
}

// TestHookDescribeDisclosesOAuthAndIndex verifies HookConfig.Describe surfaces
// oauth and index grants across command, args, HTTP, and prompt hooks
// (Implements: PRJ-24, PLG-52, OAUTH-09, PIDX-11).
func TestHookDescribeDisclosesOAuthAndIndex(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		hook HookConfig
		want string
	}{
		{
			name: "command with oauth only",
			hook: HookConfig{Command: "hook.sh", OAuth: []string{"google"}},
			want: "hook.sh [oauth: google]",
		},
		{
			name: "args with index only",
			hook: HookConfig{Args: []string{"/bin/sh", "a.sh"}, Index: []string{"read", "write"}},
			want: "/bin/sh a.sh [index: read, write]",
		},
		{
			name: "http with headers oauth and index",
			hook: HookConfig{
				Type:    HookHTTP,
				URL:     "https://hooks.example.com",
				Headers: map[string]string{"Authorization": "Bearer {oauth:slack}"},
				OAuth:   []string{"slack"},
				Index:   []string{"read"},
			},
			want: "POST https://hooks.example.com (headers Authorization) [oauth: slack, index: read]",
		},
		{
			name: "prompt with oauth",
			hook: HookConfig{Type: HookPrompt, Prompt: "check", OAuth: []string{"github"}},
			want: "prompt: check [oauth: github]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.hook.Describe())
		})
	}
}

// TestWSLTOMLConfig verifies TOML decoding of tools.terminal_shell,
// tools.command_shell, and lsp.<lang>.wsl and their preservation in LSPServers.
func TestWSLTOMLConfig(t *testing.T) {
	dir := t.TempDir()
	tomlDoc := `
[tools]
command_shell = "wsl:Ubuntu-24.04"
terminal_shell = "wsl"

[lsp.go]
wsl = "Ubuntu-24.04"

[lsp.zig]
command = ["zls"]
extensions = [".zig"]
wsl = "default"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.toml"), []byte(tomlDoc), 0o600))
	cfg, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, "wsl:Ubuntu-24.04", cfg.Tools.CommandShell)
	assert.Equal(t, "wsl", cfg.Tools.TerminalShell)

	servers := cfg.LSPServers()
	assert.Equal(t, "Ubuntu-24.04", servers["go"].WSL)
	assert.Equal(t, DefaultLSPServers["go"].Command, servers["go"].Command)
	assert.Equal(t, DefaultLSPServers["go"].Extensions, servers["go"].Extensions)
	assert.Equal(t, "default", servers["zig"].WSL)
	assert.Equal(t, []string{"zls"}, servers["zig"].Command)
}
