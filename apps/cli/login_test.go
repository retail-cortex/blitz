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

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Implements: CLI-08, ACP-02

func stubLoginCloud(t *testing.T, fn func(cmd *cobra.Command, g *globalFlags, provider, profile string) error) {
	t.Helper()
	old := loginCloudSignIn
	loginCloudSignIn = fn
	t.Cleanup(func() { loginCloudSignIn = old })
}

func stubLoginEnterprise(t *testing.T, fn func(cmd *cobra.Command, url string, browser bool) error) {
	t.Helper()
	old := loginEnterprise
	loginEnterprise = fn
	t.Cleanup(func() { loginEnterprise = old })
}

// TestLoginCommandRegistrationAndHelpGroup verifies `blitz login` is registered
// at top level in the "models" help group with expected flags (Implements: CLI-08, ACP-02).
func TestLoginCommandRegistrationAndHelpGroup(t *testing.T) {
	root := newRootCommand()
	cmd, _, err := root.Find([]string{"login"})
	require.NoError(t, err)
	require.NotNil(t, cmd)
	assert.Equal(t, "login", cmd.Name())
	assert.Equal(t, "models", cmd.GroupID)

	for _, flagName := range []string{"method", "provider", "model", "enterprise", "browser", "profile", "project", "location", "no-check", "workspace"} {
		assert.NotNil(t, cmd.Flags().Lookup(flagName), "missing --%s flag", flagName)
	}

	rootHelp := helpOf(t)
	modelsSection := rootHelp[strings.Index(rootHelp, "Models and extensions:"):]
	modelsSection = modelsSection[:strings.Index(modelsSection, "\n\n")]
	assert.Contains(t, modelsSection, "login")

	_, err = runBlitzIn(t, "", "login", "unexpected-arg")
	require.Error(t, err)
}

// TestLoginAPIKeyInteractiveAndFlags exercises interactive menu option 1 and
// flag-driven API key setup, including key validation and rejection (Implements: CLI-08, ACP-02).
func TestLoginAPIKeyInteractiveAndFlags(t *testing.T) {
	keys := fakeProviders(t, true)
	cfg := t.TempDir()

	// Interactive menu: 1 -> anthropic -> secret key.
	asTerminal(t)
	out, err := runBlitzIn(t, "1\nanthropic\nsk-ant-valid\n", "-c", cfg, "login")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Choose [1-4]:")
	assert.Contains(t, out, "✓ Configured anthropic")
	assert.Equal(t, []string{"anthropic:sk-ant-valid"}, *keys)

	loaded, err := config.Load(cfg)
	require.NoError(t, err)
	assert.Equal(t, "anthropic", loaded.LLM.Provider)
	assert.Equal(t, "sk-ant-valid", loaded.LLM.Anthropic.APIKey)

	// Non-interactive flags with --no-check and --model.
	cfg2 := t.TempDir()
	out, err = runBlitzIn(t, "sk-openai-123\n", "-c", cfg2, "login", "--provider", "openai", "--model", "gpt-5.4", "--no-check")
	require.NoError(t, err, out)
	assert.Contains(t, out, "✓ Configured openai")
	assert.Len(t, *keys, 1, "--no-check must skip checkKey")

	loaded2, err := config.Load(cfg2)
	require.NoError(t, err)
	assert.Equal(t, "openai", loaded2.LLM.Provider)
	assert.Equal(t, "gpt-5.4", loaded2.LLM.OpenAI.Model)
	assert.Equal(t, "sk-openai-123", loaded2.LLM.OpenAI.APIKey)

	// Default provider (gemini) when blank line entered on provider prompt.
	cfg3 := t.TempDir()
	out, err = runBlitzIn(t, "1\n\nAIza-default\n", "-c", cfg3, "login", "--no-check")
	require.NoError(t, err, out)
	assert.Contains(t, out, "✓ Configured gemini")
}

// TestLoginAPIKeyErrors verifies rejected keys, empty keys, and invalid
// API-key providers do not modify settings (Implements: CLI-08, ACP-02).
func TestLoginAPIKeyErrors(t *testing.T) {
	fakeProviders(t, false)
	cfg := t.TempDir()

	_, err := runBlitzIn(t, "bad-key\n", "-c", cfg, "login", "--provider", "gemini")
	require.Error(t, err)
	assert.Equal(t, exitFailure, exitCodeFor(err))
	assert.Contains(t, err.Error(), "didn't take the key")
	_, statErr := os.Stat(filepath.Join(cfg, ".env.toml"))
	assert.ErrorIs(t, statErr, os.ErrNotExist)

	_, err = runBlitzIn(t, "\n", "-c", cfg, "login", "--provider", "gemini", "--no-check")
	require.Error(t, err)
	assert.Equal(t, exitUsage, exitCodeFor(err))

	_, err = runBlitzIn(t, "", "-c", cfg, "login", "--method", "api-key", "--provider", "ollama")
	require.Error(t, err)
	assert.Equal(t, exitUsage, exitCodeFor(err))
}

// TestLoginCloudInteractiveAndFlags verifies cloud sign-in delegation and
// config.SetAuth persistence across google, anthropic, aws, and azure
// (Implements: CLI-08, ACP-02).
func TestLoginCloudInteractiveAndFlags(t *testing.T) {
	secrets.SetDefault(&secrets.Memory{})

	cases := []struct {
		name           string
		input          string
		args           []string
		wantSignIn     string
		wantConfigProv string
		wantProfile    string
		checkConfig    func(*testing.T, *config.Config)
	}{
		{
			name:           "interactive google oauth",
			input:          "2\ngoogle\n",
			args:           []string{"login", "--project", "my-proj", "--location", "us-central1"},
			wantSignIn:     "google",
			wantConfigProv: "gemini",
			checkConfig: func(t *testing.T, c *config.Config) {
				assert.Equal(t, "gemini", c.LLM.Provider)
				assert.Equal(t, config.AuthOAuth, c.LLM.Gemini.Auth)
				assert.Equal(t, "my-proj", c.LLM.Gemini.ProjectID)
				assert.Equal(t, "us-central1", c.LLM.Gemini.Location)
			},
		},
		{
			name:           "flag anthropic cloud oauth with profile",
			args:           []string{"login", "--method", "cloud", "--provider", "anthropic", "--profile", "work"},
			wantSignIn:     "anthropic",
			wantConfigProv: "anthropic",
			wantProfile:    "work",
			checkConfig: func(t *testing.T, c *config.Config) {
				assert.Equal(t, "anthropic", c.LLM.Provider)
				assert.Equal(t, config.AuthOAuth, c.LLM.Anthropic.Auth)
				assert.Equal(t, "work", c.LLM.Anthropic.Profile)
			},
		},
		{
			name:           "flag aws bedrock oauth",
			args:           []string{"login", "--provider", "aws", "--profile", "dev"},
			wantSignIn:     "aws",
			wantConfigProv: "bedrock",
			wantProfile:    "dev",
			checkConfig: func(t *testing.T, c *config.Config) {
				assert.Equal(t, "bedrock", c.LLM.Provider)
				assert.Equal(t, config.AuthOAuth, c.LLM.Bedrock.Auth)
				assert.Equal(t, "dev", c.LLM.Bedrock.Profile)
			},
		},
		{
			name:           "flag azure entra oauth",
			args:           []string{"login", "--provider", "azure"},
			wantSignIn:     "azure",
			wantConfigProv: "azure",
			checkConfig: func(t *testing.T, c *config.Config) {
				assert.Equal(t, "azure", c.LLM.Provider)
				assert.Equal(t, config.AuthOAuth, c.LLM.Azure.Auth)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := t.TempDir()
			var gotProvider, gotProfile string
			stubLoginCloud(t, func(cmd *cobra.Command, _ *globalFlags, provider, profile string) error {
				gotProvider, gotProfile = provider, profile
				fmt.Fprintf(cmd.OutOrStdout(), "✓ %s: signed in\n", provider)
				return nil
			})

			args := append([]string{"-c", cfg}, tc.args...)
			out, err := runBlitzIn(t, tc.input, args...)
			require.NoError(t, err, out)
			assert.Equal(t, tc.wantSignIn, gotProvider)
			assert.Equal(t, tc.wantProfile, gotProfile)
			assert.Contains(t, out, fmt.Sprintf("✓ Configured %s with OAuth", tc.wantConfigProv))

			loaded, err := config.Load(cfg)
			require.NoError(t, err)
			tc.checkConfig(t, loaded)
		})
	}

	t.Run("cloud sign-in failure returns appropriate exit code", func(t *testing.T) {
		cfg := t.TempDir()
		stubLoginCloud(t, func(*cobra.Command, *globalFlags, string, string) error {
			return withCode(signInExit(client.ErrNoTool), client.ErrNoTool)
		})
		_, err := runBlitzIn(t, "", "-c", cfg, "login", "--provider", "google")
		require.Error(t, err)
		assert.Equal(t, exitUsage, exitCodeFor(err))
	})

	t.Run("unknown cloud provider returns exitUsage", func(t *testing.T) {
		cfg := t.TempDir()
		_, err := runBlitzIn(t, "", "-c", cfg, "login", "--method", "cloud", "--provider", "openai")
		require.Error(t, err)
		assert.Equal(t, exitUsage, exitCodeFor(err))
	})
}

// TestLoginEnterpriseInteractiveAndFlags verifies Enterprise connect+login
// delegation via both interactive menu option 3 and --enterprise flag
// (Implements: CLI-08, ACP-02).
func TestLoginEnterpriseInteractiveAndFlags(t *testing.T) {
	cfg := t.TempDir()
	var gotURL string
	var gotBrowser bool
	stubLoginEnterprise(t, func(cmd *cobra.Command, url string, browser bool) error {
		gotURL, gotBrowser = url, browser
		fmt.Fprintf(cmd.OutOrStdout(), "✓ Connected %s\n", url)
		return nil
	})

	asTerminal(t)
	out, err := runBlitzIn(t, "3\nhttps://blitz.acme.com\n", "-c", cfg, "login")
	require.NoError(t, err, out)
	assert.Equal(t, "https://blitz.acme.com", gotURL)
	assert.False(t, gotBrowser)
	assert.Contains(t, out, "Enterprise server URL")

	out, err = runBlitzIn(t, "", "-c", cfg, "login", "--enterprise", "https://org.example.com", "--browser")
	require.NoError(t, err, out)
	assert.Equal(t, "https://org.example.com", gotURL)
	assert.True(t, gotBrowser)

	_, err = runBlitzIn(t, "\n", "-c", cfg, "login", "--method", "enterprise")
	require.Error(t, err)
	assert.Equal(t, exitUsage, exitCodeFor(err))
}

// TestLoginOllamaWorkspaceAndErrors verifies local Ollama setup (interactive
// and flag-driven), workspace scoping (-w), and invalid selection errors
// (Implements: CLI-08, ACP-02).
func TestLoginOllamaWorkspaceAndErrors(t *testing.T) {
	secrets.SetDefault(&secrets.Memory{})

	// Interactive menu option 4 with model.
	cfg := t.TempDir()
	asTerminal(t)
	out, err := runBlitzIn(t, "4\nllama3.2\n", "-c", cfg, "login")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Ollama model")
	assert.Contains(t, out, "✓ Configured ollama")

	loaded, err := config.Load(cfg)
	require.NoError(t, err)
	assert.Equal(t, "ollama", loaded.LLM.Provider)
	assert.Equal(t, "llama3.2", loaded.LLM.Ollama.Model)

	// Non-interactive workspace-scoped Ollama with default model.
	cfg2, ws := t.TempDir(), t.TempDir()
	out, err = runBlitzIn(t, "", "-c", cfg2, "-d", ws, "login", "--provider", "ollama", "-w")
	require.NoError(t, err, out)
	assert.Contains(t, out, "✓ Configured ollama")

	wsCfg, err := config.LoadWorkspace(cfg2, ws)
	require.NoError(t, err)
	assert.Equal(t, "ollama", wsCfg.LLM.Provider)

	// Error paths: empty stdin, invalid menu choice, invalid --method, unsupported --provider, invalid workspace.
	errCases := []struct {
		name  string
		input string
		args  []string
		code  int
	}{
		{name: "empty stdin", input: "", args: []string{"login"}, code: exitUsage},
		{name: "invalid menu choice", input: "9\n", args: []string{"login"}, code: exitUsage},
		{name: "invalid method flag", args: []string{"login", "--method", "magic"}, code: exitUsage},
		{name: "unsupported provider flag", args: []string{"login", "--provider", "bogus"}, code: exitUsage},
		{name: "invalid workspace dir with -w", args: []string{"-d", "/definitely/not/here", "login", "--provider", "ollama", "-w"}, code: exitUsage},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runBlitzIn(t, tc.input, append([]string{"-c", t.TempDir()}, tc.args...)...)
			require.Error(t, err)
			assert.Equal(t, tc.code, exitCodeFor(err))
		})
	}

	// Ensure checkKey transport error propagates cleanly.
	oldCheck := checkKey
	t.Cleanup(func() { checkKey = oldCheck })
	checkKey = func(context.Context, string, string) (client.KeyCheck, error) {
		return client.KeyCheck{}, errors.New("daemon offline")
	}
	_, err = runBlitzIn(t, "AIza-key\n", "-c", t.TempDir(), "login", "--provider", "gemini")
	require.ErrorContains(t, err, "daemon offline")
}
