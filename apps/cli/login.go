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
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/spf13/cobra"
)

// Implements: CLI-08, ACP-02

type loginOptions struct {
	method        string
	provider      string
	model         string
	enterpriseURL string
	profile       string
	project       string
	location      string
	browser       bool
	noCheck       bool
	workspace     bool
}

// loginCloudSignIn delegates cloud account sign-in to runAuthSignIn
// (a variable for unit tests).
var loginCloudSignIn = runAuthSignIn

// loginEnterprise connects to an Enterprise server and signs in
// (a variable for unit tests).
var loginEnterprise = func(cmd *cobra.Command, url string, browser bool) error {
	if err := runEnterpriseConnect(cmd, url); err != nil {
		return err
	}
	return runEnterpriseSignIn(cmd, browser)
}

// newLoginCommand is `blitz login`: interactive (or flag-driven) first-time
// setup for API keys, cloud account sign-in, Enterprise, or local Ollama.
// It is also the terminal authentication command advertised to ACP clients
// via AuthMethodTerminalInline{Args: ["login"]} (Implements: CLI-08, ACP-02).
func newLoginCommand(g *globalFlags) *cobra.Command {
	var opts loginOptions
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in or configure an AI provider for Blitz",
		Long: "Interactive setup for Blitz authentication and model providers:\n" +
			"  1. API key provider (gemini, anthropic, openai)\n" +
			"  2. Cloud account sign-in (google, anthropic, aws, azure)\n" +
			"  3. Enterprise server\n" +
			"  4. Local Ollama\n\n" +
			"Pass --provider, --method, or --enterprise to select a flow without prompts.",
		Example: "  blitz login\n" +
			"  blitz login --provider gemini\n" +
			"  blitz login --provider google --project my-gcp-project\n" +
			"  blitz login --enterprise https://blitz.acme.com\n" +
			"  blitz login --provider ollama --model llama3.2",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLogin(cmd, g, opts)
		},
	}
	cmd.Flags().StringVar(&opts.method, "method", "", "Setup method: api-key, cloud, enterprise, or ollama")
	cmd.Flags().StringVar(&opts.provider, "provider", "", "Provider to configure (gemini, anthropic, openai, google, aws, azure, ollama)")
	cmd.Flags().StringVar(&opts.model, "model", "", "Optional default model for the configured provider")
	cmd.Flags().StringVar(&opts.enterpriseURL, "enterprise", "", "Enterprise server URL (e.g. https://blitz.acme.com)")
	cmd.Flags().BoolVar(&opts.browser, "browser", false, "With enterprise login, open a local browser instead of using a device code")
	cmd.Flags().StringVar(&opts.profile, "profile", "", "Cloud sign-in profile (anthropic, aws)")
	cmd.Flags().StringVar(&opts.project, "project", "", "Google Cloud project ID (for google/gemini OAuth)")
	cmd.Flags().StringVar(&opts.location, "location", "", "Vertex AI location (for google/gemini OAuth)")
	cmd.Flags().BoolVar(&opts.noCheck, "no-check", false, "Save an API key without validating it against the provider first")
	cmd.Flags().BoolVarP(&opts.workspace, "workspace", "w", false, "Save to this workspace's own settings instead of global settings")
	return cmd
}

func runLogin(cmd *cobra.Command, g *globalFlags, opts loginOptions) error {
	dir, err := settingsScope(g, opts.workspace)
	if err != nil {
		return err
	}

	interactive := opts.method == "" && opts.provider == "" && opts.enterpriseURL == ""
	method, err := resolveLoginMethod(cmd, opts)
	if err != nil {
		return err
	}

	switch method {
	case "api-key":
		return runLoginAPIKey(cmd, g, dir, opts)
	case "cloud":
		return runLoginCloud(cmd, g, dir, opts)
	case "enterprise":
		return runLoginEnterprise(cmd, opts)
	case "ollama":
		return runLoginOllama(cmd, g, dir, opts, interactive)
	default:
		return withCode(exitUsage, fmt.Errorf("unknown login method %q (choose api-key, cloud, enterprise, or ollama)", method))
	}
}

func resolveLoginMethod(cmd *cobra.Command, opts loginOptions) (string, error) {
	if strings.TrimSpace(opts.enterpriseURL) != "" {
		return "enterprise", nil
	}
	if m := strings.TrimSpace(opts.method); m != "" {
		return normalizeLoginMethod(m)
	}
	if p := strings.ToLower(strings.TrimSpace(opts.provider)); p != "" {
		switch p {
		case "ollama":
			return "ollama", nil
		case "google", "aws", "bedrock", "azure":
			return "cloud", nil
		case "gemini", "anthropic", "openai":
			return "api-key", nil
		default:
			return "", withCode(exitUsage, fmt.Errorf("unsupported provider %q for login (gemini, anthropic, openai, google, aws, azure, ollama)", opts.provider))
		}
	}

	out := cmd.OutOrStdout()
	fmt.Fprintln(out, i18n.T("login.menu_title"))
	fmt.Fprintln(out, i18n.T("login.option_api_key"))
	fmt.Fprintln(out, i18n.T("login.option_cloud"))
	fmt.Fprintln(out, i18n.T("login.option_enterprise"))
	fmt.Fprintln(out, i18n.T("login.option_ollama"))
	if stdinIsTerminal(cmd) {
		fmt.Fprint(out, i18n.T("login.prompt_choice"))
	}
	line, err := readLine(cmd.InOrStdin())
	choice := strings.TrimSpace(line)
	if choice == "" {
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return "", withCode(exitUsage, errors.New("no login option selected; choose 1-4 or pass --provider / --enterprise"))
	}
	return normalizeLoginMethod(choice)
}

func normalizeLoginMethod(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "api", "api-key", "api_key", "key":
		return "api-key", nil
	case "2", "cloud", "oauth":
		return "cloud", nil
	case "3", "enterprise", "org":
		return "enterprise", nil
	case "4", "ollama", "local":
		return "ollama", nil
	default:
		return "", withCode(exitUsage, fmt.Errorf("unknown login option %q (choose 1-4 or api-key, cloud, enterprise, ollama)", raw))
	}
}

func runLoginAPIKey(cmd *cobra.Command, g *globalFlags, dir string, opts loginOptions) error {
	provider := strings.ToLower(strings.TrimSpace(opts.provider))
	if provider == "" {
		var err error
		provider, err = promptDefault(cmd, i18n.T("login.prompt_api_provider"), "gemini")
		if err != nil {
			return err
		}
		provider = strings.ToLower(provider)
	}
	if !slices.Contains(config.KeyedProviders, provider) {
		return withCode(exitUsage, fmt.Errorf("provider %q does not take an API key (one of %s)", provider, strings.Join(config.KeyedProviders, ", ")))
	}

	key, err := readSecret(cmd, i18n.T("config.key_prompt", "provider", provider))
	if err != nil {
		return err
	}

	if !opts.noCheck {
		c, err := checkKey(cmd.Context(), provider, key)
		if err != nil {
			return err
		}
		if !c.Works {
			return withCode(exitFailure, fmt.Errorf("%s didn't take the key (%s): nothing was saved", provider, c.Error))
		}
		fmt.Fprintln(cmd.OutOrStdout(), i18n.N("providers.key_works", len(c.Models)))
	}

	path, err := config.SetProvider(g.config, dir, config.ProviderChoice{
		Provider: provider,
		Model:    opts.model,
		Key:      key,
	})
	if err != nil {
		return withCode(exitUsage, err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), "✓ "+i18n.T("login.configured", "provider", provider, "path", path))
	return nil
}

func runLoginCloud(cmd *cobra.Command, g *globalFlags, dir string, opts loginOptions) error {
	raw := strings.TrimSpace(opts.provider)
	if raw == "" {
		var err error
		raw, err = promptDefault(cmd, i18n.T("login.prompt_cloud_provider"), "google")
		if err != nil {
			return err
		}
	}
	signInProvider, configProvider, err := mapCloudProvider(raw)
	if err != nil {
		return withCode(exitUsage, err)
	}

	out := cmd.OutOrStdout()
	if err := loginCloudSignIn(cmd, g, signInProvider, opts.profile); err != nil {
		return err
	}

	auth := config.ProviderAuth{
		Method:    config.AuthOAuth,
		ProjectID: opts.project,
		Location:  opts.location,
		Profile:   opts.profile,
	}
	if _, err := config.SetAuth(g.config, dir, configProvider, auth); err != nil {
		return withCode(exitUsage, err)
	}
	path, err := config.SetProvider(g.config, dir, config.ProviderChoice{
		Provider: configProvider,
		Model:    opts.model,
	})
	if err != nil {
		return withCode(exitUsage, err)
	}
	fmt.Fprintln(out, "✓ "+i18n.T("login.configured_oauth", "provider", configProvider, "path", path))
	return nil
}

func mapCloudProvider(raw string) (signInProvider, configProvider string, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "google", "gemini":
		return "google", "gemini", nil
	case "anthropic":
		return "anthropic", "anthropic", nil
	case "aws", "bedrock":
		return "aws", "bedrock", nil
	case "azure":
		return "azure", "azure", nil
	default:
		return "", "", fmt.Errorf("unknown cloud provider %q (choose google, anthropic, aws, or azure)", raw)
	}
}

func runLoginEnterprise(cmd *cobra.Command, opts loginOptions) error {
	url := strings.TrimSpace(opts.enterpriseURL)
	if url == "" {
		if stdinIsTerminal(cmd) {
			fmt.Fprint(cmd.OutOrStdout(), i18n.T("login.prompt_enterprise_url"))
		}
		line, err := readLine(cmd.InOrStdin())
		url = strings.TrimSpace(line)
		if url == "" {
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			return withCode(exitUsage, errors.New("enterprise server URL is required"))
		}
	}
	return loginEnterprise(cmd, url, opts.browser)
}

func runLoginOllama(cmd *cobra.Command, g *globalFlags, dir string, opts loginOptions, interactive bool) error {
	model := strings.TrimSpace(opts.model)
	if interactive && model == "" {
		if stdinIsTerminal(cmd) {
			fmt.Fprint(cmd.OutOrStdout(), i18n.T("login.prompt_ollama_model"))
		}
		line, err := readLine(cmd.InOrStdin())
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		model = strings.TrimSpace(line)
	}
	path, err := config.SetProvider(g.config, dir, config.ProviderChoice{
		Provider: "ollama",
		Model:    model,
	})
	if err != nil {
		return withCode(exitUsage, err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), "✓ "+i18n.T("login.configured", "provider", "ollama", "path", path))
	return nil
}

func promptDefault(cmd *cobra.Command, prompt, fallback string) (string, error) {
	if stdinIsTerminal(cmd) {
		fmt.Fprint(cmd.OutOrStdout(), prompt)
	}
	line, err := readLine(cmd.InOrStdin())
	if trimmed := strings.TrimSpace(line); trimmed != "" {
		return trimmed, nil
	}
	if err != nil {
		if errors.Is(err, io.EOF) {
			return fallback, nil
		}
		return "", err
	}
	return fallback, nil
}
