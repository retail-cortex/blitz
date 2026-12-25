// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSaveAgentModelPinsAndUnpins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env.toml")
	orig := "# my settings\n[llm]\nprovider = \"gemini\"  # keep me\n"
	os.WriteFile(path, []byte(orig), 0o600)

	steps := []struct{ agent, ref string }{
		{"sentinel", "anthropic/claude-haiku-4-5"},
		{"fabricator", "openai/gpt-5"},
		{"sentinel", "gemini-3.8-flash"}, // replace
		{"my agent", "ollama/qwen2.5-coder:7b"},
		{"fabricator", ""}, // unpin
	}
	for _, s := range steps {
		_, err := SaveAgentModel(dir, s.agent, s.ref)
		require.NoError(t, err, "%v", s)
	}
	b, _ := os.ReadFile(path)
	var got struct {
		LLM         map[string]any    `toml:"llm"`
		AgentModels map[string]string `toml:"agent_models"`
	}
	_, err := toml.Decode(string(b), &got)
	require.NoError(t, err, "invalid TOML:\n%s\n%v", b, err)
	want := map[string]string{"sentinel": "gemini-3.8-flash", "my agent": "ollama/qwen2.5-coder:7b"}
	require.Len(t, got.AgentModels, len(want), "agent_models = %v\n%s", got.AgentModels, b)
	require.Equal(t, want["sentinel"], got.AgentModels["sentinel"], "agent_models = %v\n%s", got.AgentModels, b)
	require.Equal(t, want["my agent"], got.AgentModels["my agent"], "agent_models = %v\n%s", got.AgentModels, b)
	require.Contains(t, string(b), "# my settings", "other settings or comments lost:\n%s", b)
	require.Contains(t, string(b), "# keep me", "other settings or comments lost:\n%s", b)
	require.Equal(t, "gemini", got.LLM["provider"], "other settings or comments lost:\n%s", b)
	info, _ := os.Stat(path)
	require.Equal(t, fs.FileMode(0o600), info.Mode().Perm(), "mode %v", info.Mode().Perm())
	_, err = SaveAgentModel(dir, "nobody", "")
	require.NoError(t, err, "unpinning an unpinned agent")
}

// A workspace's pins lay over the global ones agent by agent; unpinning
// one the global settings pin masks it with "" rather than deleting it.
func TestWorkspacePinsOverlayTheGlobalOnes(t *testing.T) {
	root, ws := t.TempDir(), t.TempDir()
	dir := WorkspaceSettingsDir(root, ws)
	for agent, ref := range map[string]string{"sentinel": "openai/gpt-5", "fabricator": "gemini-3.8-flash", "arbiter": "anthropic/claude-opus-5"} {
		_, err := SaveAgentModel(root, agent, ref)
		require.NoError(t, err)
	}
	_, err := SaveAgentModel(dir, "sentinel", "anthropic/claude-haiku-4-5")
	require.NoError(t, err)
	_, err = UnpinAgentModel(dir, "fabricator", true)
	require.NoError(t, err)

	cfg, err := LoadWorkspace(root, ws)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"sentinel": "anthropic/claude-haiku-4-5", "fabricator": "", "arbiter": "anthropic/claude-opus-5"}, cfg.AgentModels)
	global, err := Load(root)
	require.NoError(t, err)
	assert.Equal(t, "openai/gpt-5", global.AgentModels["sentinel"], "the global pin changed")

	// Without a global pin to mask, unpinning removes the workspace's key.
	path, err := UnpinAgentModel(dir, "sentinel", false)
	require.NoError(t, err)
	b, _ := os.ReadFile(path)
	assert.NotContains(t, string(b), "sentinel", "unpinned key left:\n%s", b)
}
