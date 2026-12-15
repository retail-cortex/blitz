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

package config

import (
	"cmp"
	"os"
	"strings"

	anthropicconfig "github.com/anthropics/anthropic-sdk-go/config"
)

// LLMConfig holds provider configurations for LLM backends.
type LLMConfig struct {
	// Provider is the model provider: gemini, openai, anthropic, ollama,
	// bedrock, azure, vertex-anthropic, api, enterprise, antigravity or claude-acp.
	Provider string `toml:"provider"`
	// MaxRetries is how often a failed model request is retried (rate
	// limits, overload, 5xx, connection errors), with exponential backoff
	// that honours Retry-After. 0 disables retries.
	MaxRetries int `toml:"max_retries"`
	// StallTimeoutSeconds fails a model request that sends nothing (no
	// headers, or no streamed data) for this long, so a hung connection
	// can't block a turn forever. It must exceed the longest non-streamed
	// generation.
	// 0 or less: DefaultStallTimeoutSeconds.
	StallTimeoutSeconds int `toml:"stall_timeout_seconds"`
	// FallbackModels are tried in order when the model in use fails before
	// answering (after its retries): "provider/model" (e.g.
	// "anthropic/claude-sonnet-5") or just "model" for the same provider.
	// Credentials come from each provider's own section. For names that
	// contain a slash (OpenRouter), write the provider first:
	// "openai/anthropic/claude-sonnet-5".
	FallbackModels []string `toml:"fallback_models"`
	// Providers are the active providers, whose models are listed and
	// chosen (spec_061_models MOD-40); none: every provider set up.
	Providers []string `toml:"providers"`

	Gemini      GeminiConfig      `toml:"gemini"`
	OpenAI      OpenAIConfig      `toml:"openai"`
	Ollama      OllamaConfig      `toml:"ollama"`
	Anthropic   AnthropicConfig   `toml:"anthropic"`
	Bedrock     BedrockConfig     `toml:"bedrock"`
	Azure       AzureConfig       `toml:"azure"`
	API         APIConfig         `toml:"api"`
	Antigravity AntigravityConfig `toml:"antigravity"`
	ClaudeACP   ClaudeACPConfig   `toml:"claude_acp"`
}

// AntigravityConfig holds settings for Google Antigravity via Agent Client Protocol (ACP).
type AntigravityConfig struct {
	// Path is the path to the Antigravity or agy binary (default: "agy").
	Path string `toml:"path"`
	// Transport is the ACP transport: "stdio" (default) or "socket".
	Transport string `toml:"transport"`
	// SocketPath is the Unix domain socket path when Transport is "socket".
	SocketPath string `toml:"socket_path"`
	// Model is the default Antigravity model (e.g. "default", "gemini-pro").
	Model string `toml:"model"`
	// Args are arguments passed to Path in stdio mode (default: ["acp"]).
	Args []string `toml:"args"`
}

// ClaudeACPConfig holds settings for Claude via Agent Client Protocol (ACP).
type ClaudeACPConfig struct {
	// Path is the path to the Claude or claude binary (default: "claude").
	Path string `toml:"path"`
	// Transport is the ACP transport: "stdio" (default) or "socket".
	Transport string `toml:"transport"`
	// SocketPath is the Unix domain socket path when Transport is "socket".
	SocketPath string `toml:"socket_path"`
	// Model is the default Claude ACP model (e.g. "default", "claude-sonnet-4-6").
	Model string `toml:"model"`
	// Args are arguments passed to Path in stdio mode (default: ["--acp"]).
	Args []string `toml:"args"`
}

// BedrockConfig holds settings for Claude on Amazon Bedrock. Credentials
// come from AWS's standard chain: the environment, the shared config and
// credentials files (Profile), SSO, and the instance or task role; or a
// Bedrock API key in AWS_BEARER_TOKEN_BEDROCK.
type BedrockConfig struct {
	// Region is the AWS region (default: AWS_REGION, then the profile's).
	Region string `toml:"region"`
	// Profile is the AWS profile to use (default: AWS_PROFILE, "default").
	Profile string `toml:"profile"`
	// Model is the Bedrock model or inference profile ID, e.g.
	// us.anthropic.claude-sonnet-4-5-20250929-v1:0.
	Model string `toml:"model"`
	// Auth says how the credentials come: "" (access keys, or whatever
	// the chain finds) or "oauth", an AWS IAM Identity Center (SSO)
	// sign-in, `aws sso login` (blitz auth login aws), for Profile. Both
	// go through the same chain; "oauth" says how you sign in.
	Auth string `toml:"auth"`
}

// AzureConfig holds settings for models on Azure: OpenAI models through
// Azure OpenAI's v1 API, and Claude through Microsoft Foundry (a model
// whose name starts with "claude"). Model is the deployment name.
type AzureConfig struct {
	// Resource is the Azure resource name: <resource>.openai.azure.com
	// and <resource>.services.ai.azure.com.
	Resource string `toml:"resource"`
	// BaseURL replaces the address made from Resource for OpenAI models
	// (it ends in /openai/v1/), and AnthropicBaseURL for Claude (it ends in
	// /anthropic/).
	BaseURL          string `toml:"base_url"`
	AnthropicBaseURL string `toml:"anthropic_base_url"`
	// APIKey is the resource's key (default: AZURE_OPENAI_API_KEY, or
	// ANTHROPIC_FOUNDRY_API_KEY for Claude). Auth "entra" (or "oauth", the
	// same) uses Entra ID instead: Azure's credential chain (environment,
	// workload and managed identity, the Azure CLI's login, az login).
	APIKey string `toml:"api_key"`
	Auth   string `toml:"auth"`
	// Model is the deployment to use.
	Model string `toml:"model"`
}

// AuthEntra is Azure's Entra ID sign-in.
const AuthEntra = "entra"

// How a provider authenticates: an API key (the default, also for ""),
// Google Cloud's Application Default Credentials (Gemini through Vertex
// AI), or an account sign-in (OAuth): a Google account (Gemini, on Vertex
// AI), an Anthropic Console profile from `ant auth login`, an AWS IAM
// Identity Center sign-in (Bedrock) or Entra ID (Azure). Signing in adds
// to API keys; a key keeps working.
const (
	AuthAPIKey = "api_key"
	AuthADC    = "adc"
	AuthOAuth  = "oauth"
)

// GeminiConfig holds settings for Google Gemini / Vertex AI.
type GeminiConfig struct {
	// APIKey is the Gemini API key (default: GEMINI_API_KEY). Keep it in the
	// keychain: set it in the form or with blitz config set-key.
	APIKey string `toml:"api_key"`
	// APIKeyCommand, when APIKey is empty, is a command whose output is the
	// key (a password manager, a gateway's rotating token), run when needed
	// and kept for APIKeyTTL (a Go duration; default 5m).
	APIKeyCommand string `toml:"api_key_command"`
	APIKeyTTL     string `toml:"api_key_ttl"`
	// Model is the Gemini model to use.
	Model string `toml:"model"`
	// Models are the models the menus list for it (spec_061_models
	// MOD-42); none: its latest.
	Models []string `toml:"models"`
	// Auth is "api_key" ("" too: the Gemini API), "adc": Vertex AI with
	// Application Default Credentials (a service account, a Google Cloud
	// machine's, or gcloud's sign-in), or "oauth": Vertex AI with your
	// Google account, signed in with gcloud (blitz auth login google); both
	// in ProjectID and Location.
	Auth string `toml:"auth"`
	// ProjectID and Location are Vertex AI's; empty, they come from
	// GOOGLE_CLOUD_PROJECT and GOOGLE_CLOUD_LOCATION (Location: "global").
	ProjectID string `toml:"project_id"`
	Location  string `toml:"location"`
}

// UsesADC reports whether Gemini authenticates with Application Default
// Credentials, through Vertex AI.
func (g GeminiConfig) UsesADC() bool { return g.Auth == AuthADC || g.Auth == AuthOAuth }

// OpenAIConfig holds settings for OpenAI, OpenRouter, or Ollama.
type OpenAIConfig struct {
	// APIKey is the OpenAI or OpenRouter API key (default: OPENAI_API_KEY;
	// Ollama needs none). Keep it in the keychain: set it in the form or with
	// blitz config set-key.
	APIKey string `toml:"api_key"`
	// APIKeyCommand, when APIKey is empty, is a command whose output is the
	// key (a password manager, a gateway's rotating token), run when needed
	// and kept for APIKeyTTL (a Go duration; default 5m).
	APIKeyCommand string `toml:"api_key_command"`
	APIKeyTTL     string `toml:"api_key_ttl"`
	// BaseURL is the API's address: OpenAI's, OpenRouter's or a local
	// Ollama's.
	BaseURL string `toml:"base_url"`
	// Model is the model to use.
	Model string `toml:"model"`
	// Models are the models the menus list for it (spec_061_models
	// MOD-42); none: its latest.
	Models []string `toml:"models"`
}

// DefaultOpenAIModel is the openai provider's model when none is set.
const DefaultOpenAIModel = "gpt-4o"

// OllamaConfig holds the ollama provider's own settings, so choosing a
// model for it doesn't change OpenAI's (and back). It talks to Ollama's
// OpenAI-compatible API. Settings left empty fall back to [llm.openai]'s,
// where older settings files keep them: its model when one is set there
// (OpenAI's default never applies), its base_url when it isn't OpenAI's.
type OllamaConfig struct {
	// BaseURL is Ollama's address (default http://localhost:11434/v1).
	BaseURL string `toml:"base_url"`
	// Model is the model to use; empty: the first one Ollama has.
	Model string `toml:"model"`
	// Models are the models the menus list for Ollama (MOD-42); none:
	// every model it has.
	Models []string `toml:"models"`
	// AllTools offers a local model every tool its agent has. Without
	// it, it gets the core ones (files, the shell, search, the web, the
	// connections' and Blitz's own): a small model given ninety tools
	// writes its calls as text, or none (spec_061_models MOD-50).
	AllTools bool `toml:"all_tools"`
}

// AnthropicConfig holds settings for Anthropic Claude.
type AnthropicConfig struct {
	// APIKey is optional: without it the SDK also accepts ANTHROPIC_AUTH_TOKEN
	// and `ant auth login` profiles.
	APIKey string `toml:"api_key"`
	// APIKeyCommand, when APIKey is empty, is a command whose output is the
	// key (a password manager, a gateway's rotating token), run when needed
	// and kept for APIKeyTTL (a Go duration; default 5m).
	APIKeyCommand string `toml:"api_key_command"`
	APIKeyTTL     string `toml:"api_key_ttl"`
	// Auth is "api_key" ("" too); "oauth": the `ant auth login` profile
	// named by Profile (empty: ant's active profile); or "adc": Claude on
	// Vertex AI with Application Default Credentials, in ProjectID and
	// Location. With either, any API key in the settings or the environment
	// is ignored.
	Auth    string `toml:"auth"`
	Profile string `toml:"profile"`
	// ProjectID and Location are Vertex AI's (auth = "adc"); empty, they
	// come from GOOGLE_CLOUD_PROJECT and GOOGLE_CLOUD_LOCATION ("global").
	ProjectID string `toml:"project_id"`
	Location  string `toml:"location"`
	// Model is the Claude model to use.
	Model string `toml:"model"`
	// Models are the models the menus list for it (spec_061_models
	// MOD-42); none: its latest.
	Models  []string `toml:"models"`
	BaseURL string   `toml:"base_url"` // for gateways/proxies; empty uses the API default
	// Fallbacks controls refusal fallback: server-side on models that
	// support it (claude-opus-5, claude-fable-5*), where "default" routes
	// by refusal category; client-side on Vertex AI, where "default" is
	// claude-opus-4-8. A model ID pins one fallback model; "off" disables it.
	Fallbacks string `toml:"fallbacks"`
	// CacheTTL controls prompt-cache breakpoints on Anthropic requests:
	// "" or "5m" (default ephemeral 5-minute TTL), "1h" (1-hour extended TTL
	// on static tools and static system blocks with 5m on conversation history
	// for a monotonic TTL layout), or "off" (disables explicit cache_control
	// breakpoints).
	CacheTTL string `toml:"cache_ttl"`
}

// UsesOAuth reports whether Claude authenticates with an `ant auth login`
// OAuth profile rather than an API key.
func (a AnthropicConfig) UsesOAuth() bool { return a.Auth == AuthOAuth }

// UsesADC reports whether Claude runs on Vertex AI with Application
// Default Credentials.
func (a AnthropicConfig) UsesADC() bool { return a.Auth == AuthADC }

// OAuthProfile is the `ant auth login` profile Claude signs in with, and
// the directory ant keeps it in: Profile, else the one ant would use
// (ANTHROPIC_PROFILE, its active profile, "default").
func (a AnthropicConfig) OAuthProfile() (dir, name string) {
	dir = anthropicconfig.DefaultDir()
	if a.Profile != "" {
		return dir, a.Profile
	}
	active, _ := os.ReadFile(anthropicconfig.ActiveConfigPath(dir))
	return dir, cmp.Or(os.Getenv("ANTHROPIC_PROFILE"), strings.TrimSpace(string(active)), "default")
}
