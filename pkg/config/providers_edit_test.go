// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The form's provider, model and key are saved together, or not at all.
func TestSetProvider(t *testing.T) {
	_, store := keysEnv(t)
	ws := t.TempDir()

	// All three in a workspace: the key goes to the store, the rest to the file.
	path, err := SetProvider("", ws, ProviderChoice{Provider: "anthropic", Model: " claude-sonnet-5 ", Key: " sk-ant-project "})
	require.NoError(t, err)
	data, _ := os.ReadFile(path)
	assert.NotContains(t, string(data), "sk-ant-project", "file:\n%s", data)
	cfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Equal(t, "anthropic", cfg.LLM.Provider)
	assert.Equal(t, "claude-sonnet-5", cfg.LLM.Anthropic.Model, "the provider's own model")
	assert.Empty(t, cfg.Blitz.DefaultModel)
	assert.Equal(t, "claude-sonnet-5", cfg.ModelName())
	assert.Equal(t, "sk-ant-project", cfg.LLM.Anthropic.APIKey)

	// No key keeps the one stored; "" removes the provider and model.
	_, err = SetProvider("", ws, ProviderChoice{Provider: "anthropic", Model: "claude-opus-5-5"})
	require.NoError(t, err)
	cfg, _ = LoadWorkspace("", ws)
	assert.Equal(t, "claude-opus-5-5", cfg.ModelName())
	assert.Equal(t, "sk-ant-project", cfg.LLM.Anthropic.APIKey, "the key was kept")
	_, err = SetProvider("", ws, ProviderChoice{})
	require.NoError(t, err)
	info, _ := Describe("", ws)
	assert.Equal(t, "", info.Provider, "provider removed")
	assert.Equal(t, "", info.DefaultModel, "model removed")
	assert.Equal(t, map[string]string{"anthropic": "claude-opus-5-5", "vertex-anthropic": "claude-opus-5-5"}, info.Models, "the provider keeps its own (Claude on Vertex AI shares it)")

	_, err = SetProvider("", ws, ProviderChoice{Provider: "enterprise", Model: "enterprise/smart"})
	require.NoError(t, err)
	cfg, err = LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Equal(t, "enterprise", cfg.LLM.Provider)
	assert.Equal(t, "enterprise/smart", cfg.Blitz.DefaultModel)
	assert.Empty(t, cfg.Warnings, "no unknown [llm.enterprise] section written")

	_, err = SetProvider("", ws, ProviderChoice{Provider: "enterprise"})
	require.NoError(t, err)
	cfg, err = LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Equal(t, "enterprise", cfg.LLM.Provider)
	assert.Equal(t, "", cfg.Blitz.DefaultModel)
	assert.Equal(t, "", cfg.ModelName())
	assert.Equal(t, KeyKeychain, source(t, ws, "anthropic").KeySource, "removing the provider keeps its key")

	// Refused before anything is written.
	for _, tc := range []struct {
		name   string
		choice ProviderChoice
	}{
		{"an unknown provider", ProviderChoice{Provider: "nope", Model: "m"}},
		{"a key for a provider that takes none", ProviderChoice{Provider: "ollama", Model: "m", Key: "x"}},
		{"a key without a provider", ProviderChoice{Model: "m", Key: "x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := SetProvider("", "", tc.choice)
			assert.Error(t, err)
			info, _ := Describe("", "")
			assert.Equal(t, "", info.DefaultModel, "the model was written")
			_, err = store.Get("global/llm.ollama.api_key")
			assert.ErrorIs(t, err, secrets.ErrNotFound, "a key was stored")
		})
	}
}

// Each provider keeps its own model, so switching away and back finds it,
// and Ollama never gets OpenAI's (the 404 for "gpt-4o" after a switch).
func TestSetProviderKeepsEachModel(t *testing.T) {
	keysEnv(t)
	ws := t.TempDir()
	set := func(c ProviderChoice) *Config {
		t.Helper()
		_, err := SetProvider("", ws, c)
		require.NoError(t, err)
		cfg, err := LoadWorkspace("", ws)
		require.NoError(t, err)
		return cfg
	}
	cfg := set(ProviderChoice{Provider: "ollama", Model: "qwen2.5-coder:7b"})
	assert.Equal(t, "qwen2.5-coder:7b", cfg.LLM.Ollama.Model)
	assert.Equal(t, "qwen2.5-coder:7b", cfg.ModelName())
	cfg = set(ProviderChoice{Provider: "gemini", Model: "gemini-3.8-flash"})
	assert.Equal(t, "gemini-3.8-flash", cfg.ModelName())
	assert.Equal(t, "qwen2.5-coder:7b", cfg.LLM.Ollama.Model, "Ollama's kept")
	info, _ := Describe("", ws)
	cfg = set(ProviderChoice{Provider: "ollama", Model: info.Models["ollama"]}) // Use
	assert.Equal(t, "qwen2.5-coder:7b", cfg.ModelName(), "back on Ollama, its model")
	cfg = set(ProviderChoice{Provider: "ollama", Model: "ollama/llama3.2"})
	assert.Equal(t, "llama3.2", cfg.LLM.Ollama.Model, "its own prefix is dropped")

	// Another provider's model is the scope's, over the provider's own.
	cfg = set(ProviderChoice{Provider: "ollama", Model: "gemini/gemini-3.8-pro"})
	assert.Equal(t, "gemini/gemini-3.8-pro", cfg.Blitz.DefaultModel)
	assert.Equal(t, "llama3.2", cfg.LLM.Ollama.Model)

	// No model for Ollama is never OpenAI's default: one it has is picked.
	cfg = set(ProviderChoice{Provider: "ollama"})
	assert.Empty(t, cfg.ModelName())
	cfg.LLM.Provider = "openai"
	assert.Equal(t, DefaultOpenAIModel, cfg.ModelName())
}

// How a provider signs in: an API key, Google Cloud's ADC or an ant profile.
func TestSetAuth(t *testing.T) {
	keysEnv(t)
	ws := t.TempDir()

	for _, tc := range []struct {
		name     string
		provider string
		auth     ProviderAuth
		want     ProviderInfo
		err      string
	}{
		{name: "Gemini with ADC", provider: "gemini", auth: ProviderAuth{Method: AuthADC, ProjectID: " my-project ", Location: "us-central1"},
			want: ProviderInfo{Auth: AuthADC, ProjectID: "my-project", Location: "us-central1"}},
		{name: "Gemini with a Google account", provider: "gemini", auth: ProviderAuth{Method: AuthOAuth, ProjectID: "my-project", Location: "us-central1"},
			want: ProviderInfo{Auth: AuthOAuth, ProjectID: "my-project", Location: "us-central1"}},
		{name: "Gemini back to a key keeps the project", provider: "gemini", auth: ProviderAuth{Method: AuthAPIKey},
			want: ProviderInfo{ProjectID: "my-project", Location: "us-central1"}},
		{name: "Claude on Vertex AI", provider: "anthropic", auth: ProviderAuth{Method: AuthADC, ProjectID: "claude-p", Location: "us-east5"},
			want: ProviderInfo{Auth: AuthADC, ProjectID: "claude-p", Location: "us-east5"}},
		{name: "Claude with ant's active profile", provider: "anthropic", auth: ProviderAuth{Method: AuthOAuth}, want: ProviderInfo{Auth: AuthOAuth, ProjectID: "claude-p", Location: "us-east5"}},
		{name: "Claude with a named profile", provider: "anthropic", auth: ProviderAuth{Method: AuthOAuth, Profile: "work"}, want: ProviderInfo{Auth: AuthOAuth, Profile: "work", ProjectID: "claude-p", Location: "us-east5"}},
		{name: "no such method for Gemini", provider: "gemini", auth: ProviderAuth{Method: "password"}, err: "gemini signs in with api_key or adc or oauth"},
		{name: "no such method for Claude", provider: "anthropic", auth: ProviderAuth{Method: "password"}, err: "anthropic signs in with api_key or oauth or adc"},
		{name: "OpenAI uses a dedicated plan method", provider: "openai", auth: ProviderAuth{Method: AuthOAuth}, err: "api_key or chatgpt"},
		{name: "a path isn't a profile", provider: "anthropic", auth: ProviderAuth{Method: AuthOAuth, Profile: "../x"}, err: "isn't a profile name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := SetAuth("", ws, tc.provider, tc.auth)
			if tc.err != "" {
				assert.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			p := source(t, ws, tc.provider)
			assert.Equal(t, tc.want, ProviderInfo{Auth: p.Auth, ProjectID: p.ProjectID, Location: p.Location, Profile: p.Profile})
		})
	}

	// The loaded settings say so too.
	cfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.True(t, cfg.LLM.Anthropic.UsesOAuth())
	assert.Equal(t, "work", cfg.LLM.Anthropic.Profile)
	assert.False(t, cfg.LLM.Gemini.UsesADC())

	// SetValue checks auth the same way.
	_, err = SetValue("", ws, "llm.gemini.auth", "adc")
	assert.NoError(t, err)
	_, err = SetValue("", ws, "llm.gemini.auth", "oauth")
	assert.NoError(t, err)
	_, err = SetValue("", ws, "llm.gemini.auth", "password")
	assert.Error(t, err)
}

// Bedrock and Azure sign in with OAuth too (AWS IAM Identity Center,
// Entra ID), from the settings file and the CLI, as well as with keys.
func TestSetAuthClouds(t *testing.T) {
	keysEnv(t)
	ws := t.TempDir()
	_, err := SetAuth("", ws, "bedrock", ProviderAuth{Method: AuthOAuth, Profile: "dev"})
	require.NoError(t, err)
	_, err = SetAuth("", ws, "azure", ProviderAuth{Method: AuthOAuth})
	require.NoError(t, err)
	cfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Equal(t, AuthOAuth, cfg.LLM.Bedrock.Auth)
	assert.Equal(t, "dev", cfg.LLM.Bedrock.Profile)
	assert.Equal(t, AuthOAuth, cfg.LLM.Azure.Auth)

	_, err = SetAuth("", ws, "azure", ProviderAuth{Method: AuthEntra})
	assert.NoError(t, err, "entra, as before")
	_, err = SetAuth("", ws, "bedrock", ProviderAuth{Method: AuthAPIKey})
	require.NoError(t, err)
	cfg, _ = LoadWorkspace("", ws)
	assert.Empty(t, cfg.LLM.Bedrock.Auth, "back to access keys")
	assert.Equal(t, "dev", cfg.LLM.Bedrock.Profile, "the profile kept")

	_, err = SetAuth("", ws, "bedrock", ProviderAuth{Method: AuthADC})
	assert.ErrorContains(t, err, "bedrock signs in with api_key or oauth")
	_, err = SetAuth("", ws, "ollama", ProviderAuth{Method: AuthOAuth})
	assert.ErrorContains(t, err, "unknown provider")
	assert.Equal(t, []string{AuthADC, AuthOAuth}, AuthMethods("gemini"))
	assert.Equal(t, []string{"chatgpt"}, AuthMethods("openai"))

	// SetValue and SetProvider take them too (CFG-45a; N26 api-client-config#10).
	for _, tc := range []struct {
		name string
		set  func() error
		want func(*Config) string
	}{
		{"SetValue bedrock", func() error { _, err := SetValue("", ws, "llm.bedrock.auth", AuthOAuth); return err }, func(c *Config) string { return c.LLM.Bedrock.Auth }},
		{"SetValue azure", func() error { _, err := SetValue("", ws, "llm.azure.auth", AuthEntra); return err }, func(c *Config) string { return c.LLM.Azure.Auth }},
		{"SetProvider azure", func() error {
			_, err := SetProvider("", ws, ProviderChoice{Provider: "azure", Auth: &ProviderAuth{Method: AuthOAuth}})
			return err
		}, func(c *Config) string { return c.LLM.Azure.Auth }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, tc.set())
			cfg, err := LoadWorkspace("", ws)
			require.NoError(t, err)
			assert.NotEmpty(t, tc.want(cfg))
		})
	}
	_, err = SetProvider("", ws, ProviderChoice{Provider: "ollama", Auth: &ProviderAuth{Method: AuthOAuth}})
	assert.ErrorContains(t, err, "choose a provider")
}

// The provider form's sign-in is part of its one change.
func TestSetProviderWithAuth(t *testing.T) {
	_, store := keysEnv(t)
	_, err := SetProvider("", "", ProviderChoice{Provider: "gemini", Model: "gemini-3.8-flash", Auth: &ProviderAuth{Method: AuthADC, ProjectID: "p"}})
	require.NoError(t, err)
	cfg, _ := Load("")
	assert.True(t, cfg.LLM.Gemini.UsesADC())
	assert.Equal(t, "p", cfg.LLM.Gemini.ProjectID)

	_, err = SetProvider("", "", ProviderChoice{Provider: "gemini", Model: "m2", Key: "AIza", Auth: &ProviderAuth{Method: AuthADC}})
	assert.ErrorContains(t, err, "an API key is for signing in with api_key")
	info, _ := Describe("", "")
	assert.Equal(t, "gemini-3.8-flash", info.Models["gemini"], "a refused change was written")
	_, err = store.Get("global/llm.gemini.api_key")
	assert.ErrorIs(t, err, secrets.ErrNotFound, "a refused change stored its key")
}

func TestChatGPTAuthSwitch(t *testing.T) {
	_, store := keysEnv(t)
	_, err := SetAPIKey("", "", "openai", "sk-old")
	require.NoError(t, err)
	choice := ProviderChoice{Provider: "openai", Model: "plan-model", Auth: &ProviderAuth{Method: "chatgpt"}}
	_, err = SetProvider("", "", choice)
	require.NoError(t, err)
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, "chatgpt", cfg.LLM.OpenAI.Auth)
	assert.Equal(t, "openai", cfg.LLM.Provider)
	assert.Equal(t, "plan-model", cfg.ModelName())

	choice.Key = "sk-rejected"
	_, err = SetProvider("", "", choice)
	assert.ErrorContains(t, err, "an API key is for signing in with api_key")
	key, err := store.Get("global/llm.openai.api_key")
	require.NoError(t, err)
	assert.Equal(t, "sk-old", key)

	_, err = SetProvider("", "", ProviderChoice{Provider: "openai", KeepDefault: true, Auth: &ProviderAuth{Method: AuthAPIKey}})
	require.NoError(t, err)
	cfg, err = Load("")
	require.NoError(t, err)
	assert.Empty(t, cfg.LLM.OpenAI.Auth)
	assert.Equal(t, "sk-old", cfg.LLM.OpenAI.APIKey)
}

func TestWriteSettingsFile(t *testing.T) {
	keysEnv(t)
	path, warnings, err := WriteSettingsFile("", "", "# mine\n[llm]\nprovider = \"openai\"\n[llm.openai]\napi_key = \"sk-plain\"\n[llm.typo]\nx = 1\n")
	require.NoError(t, err)
	joined := strings.Join(warnings, "\n")
	assert.Contains(t, joined, "unknown setting llm.typo", "warnings: %q", warnings)
	assert.Contains(t, joined, "openai API key is in the file as plain text", "warnings: %q", warnings)
	_, text, _ := ReadSettingsFile("", "")
	assert.True(t, strings.HasPrefix(text, "# mine\n"), "read back %q", text)
	info, _ := os.Stat(path)
	assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm(), "mode %v", info.Mode().Perm())
	_, _, err = WriteSettingsFile("", "", "[llm\nbroken")
	assert.Error(t, err, "saved invalid TOML")
	_, _, err = WriteSettingsFile("", "", "[llm]\nprovider = 3\n")
	assert.Error(t, err, "saved a setting of the wrong type")
	_, text, _ = ReadSettingsFile("", "")
	assert.True(t, strings.HasPrefix(text, "# mine\n"), "a refused write changed the file")
}

func TestSecureAPIKey(t *testing.T) {
	_, store := keysEnv(t)
	dir := ConfigDir("")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.toml"), []byte("[llm.openai]\napi_key = \"sk-plain\"\n"), 0o600))
	_, err := SecureAPIKey("", "", "openai")
	require.NoError(t, err)
	data, _ := os.ReadFile(filepath.Join(dir, ".env.toml"))
	assert.NotContains(t, string(data), "sk-plain", "the key is still in the file:\n%s", data)
	v, _ := store.Get("global/llm.openai.api_key")
	assert.Equal(t, "sk-plain", v, "stored %q", v)
	_, err = SecureAPIKey("", "", "openai")
	assert.Error(t, err, "moved a reference")
}

// Keys: unknown providers and empty keys are refused, and the store's
// failures are reported.
func TestAPIKeyErrors(t *testing.T) {
	keysEnv(t)
	for name, f := range map[string]func() (string, error){
		"set":    func() (string, error) { return SetAPIKey("", "", "ollama", "k") },
		"secure": func() (string, error) { return SecureAPIKey("", "", "ollama") },
		"remove": func() (string, error) { return RemoveAPIKey("", "", "ollama") },
		"auth":   func() (string, error) { return SetAuth("", "", "ollama", ProviderAuth{}) },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f()
			assert.ErrorContains(t, err, `"ollama"`)
		})
	}
	_, err := SetAPIKey("", "", "openai", "  ")
	assert.ErrorContains(t, err, "empty")

	writeSettings(t, "[llm.openai]\napi_key = \"xor:zz\"\n")
	_, err = SecureAPIKey("", "", "openai")
	assert.ErrorContains(t, err, "obfuscated")

	writeSettings(t, "[llm.openai]\napi_key = \"keychain:global/llm.openai.api_key\"\n")
	secrets.SetDefault(brokenStore{})
	_, err = SetAPIKey("", "", "openai", "k")
	assert.ErrorContains(t, err, "locked")
	_, err = RemoveAPIKey("", "", "openai")
	assert.ErrorContains(t, err, "locked")
	_, err = SetProvider("", "", ProviderChoice{Provider: "openai", Key: "k"})
	assert.ErrorContains(t, err, "locked")
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Empty(t, cfg.LLM.OpenAI.APIKey, "a secret that can't be read leaves the key empty")

	_, err = SetProvider("", "", ProviderChoice{Provider: "gemini", Auth: &ProviderAuth{Method: "telepathy"}})
	assert.ErrorContains(t, err, "telepathy")
}

// A settings file that can't be written leaves the stored key as it was,
// so the file never refers to a secret that's gone or changed.
func TestAPIKeyFileUnwritable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everything")
	}
	const name = "global/llm.openai.api_key"
	tests := []struct {
		name   string
		before string // the stored key, "" for none
		change func() (string, error)
	}{
		{"remove", "sk-old", func() (string, error) { return RemoveAPIKey("", "", "openai") }},
		{"set over a key", "sk-old", func() (string, error) { return SetAPIKey("", "", "openai", "sk-new") }},
		{"set a new key", "", func() (string, error) { return SetAPIKey("", "", "openai", "sk-new") }},
		{"provider", "sk-old", func() (string, error) {
			return SetProvider("", "", ProviderChoice{Provider: "openai", Key: "sk-new"})
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home, store := keysEnv(t)
			if tc.before != "" {
				_, err := SetAPIKey("", "", "openai", tc.before)
				require.NoError(t, err)
			}
			dir := filepath.Join(home, ".blitz")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			require.NoError(t, os.Chmod(dir, 0o500))
			t.Cleanup(func() { os.Chmod(dir, 0o700) })

			_, err := tc.change()
			assert.Error(t, err)
			got, err := store.Get(name)
			if tc.before == "" {
				assert.ErrorIs(t, err, secrets.ErrNotFound)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.before, got)
		})
	}
}

// VOX-81: adding a global key for Realtime doesn't switch chat authentication.
func TestOpenAIVoiceWithChatGPT(t *testing.T) {
	keysEnv(t)
	_, err := SetAuth("", "", "openai", ProviderAuth{Method: "chatgpt"})
	require.NoError(t, err)
	_, err = SetAPIKey("", "", "openai", "sk-test")
	require.NoError(t, err)
	c, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, "chatgpt", c.LLM.OpenAI.Auth)
	assert.Equal(t, "sk-test", c.LLM.OpenAI.APIKey)
}

func TestRealtimeKeyScope(t *testing.T) {
	keysEnv(t)
	t.Setenv("OPENAI_API_KEY", "")
	ws := t.TempDir()
	_, err := SetAPIKey("", ws, "openai", "workspace")
	require.NoError(t, err)
	assert.Empty(t, RealtimeKey(""))
	t.Setenv("OPENAI_API_KEY", "environment")
	assert.Equal(t, "environment", RealtimeKey(""))
	_, err = SetAPIKey("", "", "openai", "global")
	require.NoError(t, err)
	assert.Equal(t, "global", RealtimeKey(""))
	_, _, err = WriteSettingsFile("", ws, "[voice]\nenabled = true\nengine = \"openai\"\n")
	require.NoError(t, err)
	c, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.False(t, c.Voice.Enabled)
	assert.Equal(t, "auto", c.Voice.EngineMode())
}
