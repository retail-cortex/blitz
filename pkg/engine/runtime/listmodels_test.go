// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cloud.google.com/go/auth"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// Only models that hold a conversation are chat models; a name Blitz
// doesn't know is kept (spec_061_models MOD-02).
func TestChatModel(t *testing.T) {
	for id, want := range map[string]bool{
		"gemini-4-carbon":                   true,
		"gemini-3.8-flash":                  true,
		"claude-opus-5-5":                   true,
		"gpt-5":                             true,
		"qwen2.5-coder:7b":                  true,
		"something-new-2027":                true,
		"text-embedding-004":                false,
		"gemini-embedding-001":              false,
		"imagen-4.0-generate-001":           false,
		"gemini-nano-banana-3":              false,
		"gemini-nano-banana-2.1":            false,
		"gemini-3.1-flash-image":            false,
		"gemini-2.0-flash-image-generation": false,
		"veo-3.0-generate":                  false,
		"lyria-2":                           false,
		"gemini-2.5-flash-preview-tts":      false,
		"gemini-2.5-flash-native-audio":     false,
		"gpt-image-1":                       false,
		"dall-e-3":                          false,
		"whisper-1":                         false,
		"gpt-4o-transcribe":                 false,
		"omni-moderation-latest":            false,
		"gpt-4o-realtime-preview":           false,
		"aqa":                               false,
		"learnlm-2.0-flash":                 false,
	} {
		t.Run(id, func(t *testing.T) { assert.Equal(t, want, ChatModel(id)) })
	}
}

// Each provider's chat models come newest family first, then by name.
func TestChatModelsOrder(t *testing.T) {
	in := []ProviderModels{
		{Provider: "gemini", Models: []ListedModel{{ID: "gemini-2.5-pro"}, {ID: "gemini-3.8-flash"}, {ID: "text-embedding-004"}, {ID: "gemini-4-carbon"}, {ID: "gemini-3.8-pro"}, {ID: "gemini-3"}}},
		{Provider: "anthropic", Models: []ListedModel{{ID: "claude-haiku-4-5"}, {ID: "claude-opus-5-5"}, {ID: "claude-3-5-sonnet-20241022"}}},
		{Provider: "openai", Err: assert.AnError},
	}
	got := ChatModels(in)
	ids := func(pm ProviderModels) []string {
		var out []string
		for _, m := range pm.Models {
			out = append(out, m.ID)
		}
		return out
	}
	assert.Equal(t, []string{"gemini-4-carbon", "gemini-3.8-flash", "gemini-3.8-pro", "gemini-3", "gemini-2.5-pro"}, ids(got[0]))
	assert.Equal(t, []string{"claude-opus-5-5", "claude-haiku-4-5", "claude-3-5-sonnet-20241022"}, ids(got[1]))
	assert.Equal(t, assert.AnError, got[2].Err, "a provider's error stays")
	assert.Len(t, in[0].Models, 6, "the input isn't changed")
}

// The providers not set up are offered, unless an organization keeps the
// person's own out (MOD-06).
func TestNotSetUp(t *testing.T) {
	cfg := config.DefaultConfig()
	listed := []ProviderModels{{Provider: "gemini"}, {Provider: "ollama"}}
	assert.Equal(t, []string{"anthropic", "openai"}, NotSetUp(cfg, listed))
	cfg.Enterprise.URL = "https://blitz.example.com"
	assert.Empty(t, NotSetUp(cfg, listed))
	cfg.Org.Policy.Models.OwnProviders = true
	assert.Equal(t, []string{"ollama"}, NotSetUp(cfg, nil), "only the local provider beside the organization (EN-35a)")
}

// Ollama is listed when its base_url is set, or when it answers on this
// machine, unless the organization keeps the person's own out (MOD-03).
func TestListModelsFindsOllama(t *testing.T) {
	was := ollamaAnswers
	t.Cleanup(func() { ollamaAnswers = was })
	// A fake Ollama: its OpenAI-compatible list, at an address set the way
	// older settings set it ([llm.openai] base_url, used for Ollama).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3:14b","object":"model"}]}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(http.DefaultClient.CloseIdleConnections)
	providers := func(cfg *config.Config) []string {
		var out []string
		for _, pm := range ListModels(context.Background(), cfg) {
			out = append(out, pm.Provider)
		}
		return out
	}
	ollamaAnswers = func(context.Context) bool { return false }
	cfg := config.DefaultConfig()
	cfg.LLM.Gemini.APIKey = ""
	assert.NotContains(t, providers(cfg), "ollama")

	cfg.LLM.Ollama.BaseURL = "http://127.0.0.1:1/v1"
	assert.Contains(t, ConfiguredProviders(cfg), "ollama", "a base_url sets it up")

	cfg.LLM.Ollama.BaseURL = ""
	cfg.LLM.OpenAI.BaseURL = srv.URL + "/v1"
	ollamaAnswers = func(context.Context) bool { return true }
	got := ListModels(context.Background(), cfg)
	i := slices.IndexFunc(got, func(pm ProviderModels) bool { return pm.Provider == "ollama" })
	if assert.GreaterOrEqual(t, i, 0, "it answers on this machine") {
		assert.NoError(t, got[i].Err)
		assert.Equal(t, "qwen3:14b", got[i].Models[0].ID)
	}
	assert.Equal(t, 1, countOf(providers(cfg), "ollama"))

	cfg.Enterprise.URL = "https://blitz.example.com"
	assert.Contains(t, providers(cfg), "ollama", "the local provider stays beside the organization's (EN-35a)")

	// Allowed by the policy, its models by pattern (EN-35).
	cfg.Org.Policy.Models.Own = map[string]config.OwnProvider{"ollama": {Allowed: true, Models: []string{"qwen3:*"}}}
	got = ListModels(context.Background(), cfg, "ollama")
	require.Len(t, got, 1)
	assert.Equal(t, "qwen3:14b", got[0].Models[0].ID)
	cfg.Org.Policy.Models.Own["ollama"] = config.OwnProvider{Allowed: true, Models: []string{"llama3*"}}
	got = ListModels(context.Background(), cfg, "ollama")
	require.Len(t, got, 1)
	assert.Empty(t, got[0].Models, "none it allows")
}

func countOf(list []string, v string) int {
	return len(slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s != v }))
}

// A major provider's latest models: each family's newest, stable over a
// preview or snapshot, of the families within one major version of the
// newest (spec_061_models MOD-43).
func TestLatestModels(t *testing.T) {
	ids := func(ms []ListedModel) []string {
		var out []string
		for _, m := range ms {
			out = append(out, m.ID)
		}
		return out
	}
	listed := func(ids ...string) []ListedModel {
		var out []ListedModel
		for _, id := range ids {
			out = append(out, ListedModel{ID: id})
		}
		return out
	}
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{name: "gemini", in: []string{"gemini-4-carbon", "gemini-4-argon", "gemini-3.8-pro", "gemini-3.8-flash", "gemini-3.5-flash", "gemini-3.5-flash-lite", "gemini-2.5-pro", "gemini-2.5-flash-preview-05-20", "gemini-2.0-flash"},
			want: []string{"gemini-4-carbon", "gemini-4-argon", "gemini-3.8-pro", "gemini-3.8-flash", "gemini-3.5-flash-lite"}},
		{name: "a preview and its stable model", in: []string{"gemini-4-carbon-preview-09-2026", "gemini-4-carbon", "gemini-4-argon-exp"}, want: []string{"gemini-4-carbon", "gemini-4-argon-exp"}},
		{name: "claude", in: []string{"claude-opus-5-5", "claude-opus-5", "claude-sonnet-5-5", "claude-sonnet-5", "claude-haiku-4-5", "claude-haiku-4-5-20251001", "claude-3-5-sonnet-20241022", "claude-opus-4-8"},
			want: []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-4-5"}},
		{name: "openai", in: []string{"gpt-6.1-sol", "gpt-6.1-sol-mini", "gpt-6-sol", "gpt-5", "gpt-5-mini", "gpt-4o", "gpt-4o-2024-08-06", "o3", "chatgpt-4o-latest"},
			want: []string{"gpt-6.1-sol", "gpt-6.1-sol-mini", "gpt-5", "gpt-5-mini"}},
		{name: "names without versions", in: []string{"auto", "gemini-4-carbon"}, want: []string{"auto", "gemini-4-carbon"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { assert.Equal(t, c.want, ids(LatestModels(listed(c.in...)))) })
	}
}

// The menus list each provider's chosen models, else the latest for the
// major ones and all for the rest, and the model in use (MOD-44).
func TestMenuModels(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.LLM.Provider = "gemini"
	cfg.LLM.OpenAI.Models = []string{"gpt-5-mini", "gpt-retired"}
	pms := []ProviderModels{
		{Provider: "gemini", Models: []ListedModel{{ID: "gemini-4-carbon"}, {ID: "gemini-3.8-flash"}, {ID: "gemini-2.0-flash"}}},
		{Provider: "openai", Models: []ListedModel{{ID: "gpt-6.1-sol"}, {ID: "gpt-5-mini", Price: &config.ModelPrice{InputPerMTok: 1}}}},
		{Provider: "ollama", Models: []ListedModel{{ID: "qwen3:1.7b"}, {ID: "llama2:7b"}}},
	}
	got := MenuModels(cfg, pms, "gemini-2.0-flash")
	ids := func(pm ProviderModels) (out []string) {
		for _, m := range pm.Models {
			out = append(out, m.ID)
		}
		return out
	}
	assert.Equal(t, []string{"gemini-4-carbon", "gemini-3.8-flash", "gemini-2.0-flash"}, ids(got[0]), "the latest, and the one in use")
	assert.Equal(t, []string{"gpt-5-mini", "gpt-retired"}, ids(got[1]), "the chosen ones, in their order")
	assert.NotNil(t, got[1].Models[0].Price, "a chosen model keeps what the provider says of it")
	assert.Equal(t, []string{"qwen3:1.7b", "llama2:7b"}, ids(got[2]), "Ollama's, all")
}

// Only the active providers are listed; with no list, every one set up
// (MOD-40).
func TestActiveProviders(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.LLM.Gemini.APIKey, cfg.LLM.OpenAI.APIKey, cfg.LLM.Anthropic.APIKey = "g", "o", "a"
	assert.Equal(t, []string{"gemini", "anthropic", "openai"}, ConfiguredProviders(cfg))
	cfg.LLM.Providers = []string{"openai", "ollama"}
	assert.Equal(t, []string{"openai"}, ConfiguredProviders(cfg), "active and set up")
}

// setUpProviders detects gemini via ADC file or loaded environment API keys, and
// listProvider("gemini") queries Vertex AI's base publisher models.
func TestGeminiADCAndVertexListModels(t *testing.T) {
	t.Run("detects gemini via loaded env keys and ADC file", func(t *testing.T) {
		noGoogle(t)
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("MODENV_PREFIX", "")
		cfg := config.DefaultConfig()
		cfg.LLM.Gemini.APIKey = ""
		assert.NotContains(t, ConfiguredProviders(cfg), "gemini")

		ws := t.TempDir()
		t.Setenv("GEMINI_API_KEY", "env-key")
		loaded, err := config.LoadWorkspace("", ws)
		require.NoError(t, err)
		assert.Contains(t, ConfiguredProviders(loaded), "gemini")
		t.Setenv("GEMINI_API_KEY", "")

		t.Setenv("GOOGLE_API_KEY", "google-env-key")
		loaded, err = config.LoadWorkspace("", ws)
		require.NoError(t, err)
		assert.Contains(t, ConfiguredProviders(loaded), "gemini")
		t.Setenv("GOOGLE_API_KEY", "")

		adc := filepath.Join(t.TempDir(), "adc.json")
		require.NoError(t, os.WriteFile(adc, []byte(`{}`), 0o600))
		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adc)
		assert.Contains(t, ConfiguredProviders(cfg), "gemini")
	})

	t.Run("Vertex AI lists publishers/google/models (QueryBase)", func(t *testing.T) {
		noGoogle(t)
		var gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"publisherModels":[{"name":"publishers/google/models/gemini-2.5-flash"},{"name":"publishers/google/models/gemini-2.5-pro"}]}`))
		}))
		t.Cleanup(srv.Close)
		t.Setenv("GOOGLE_VERTEX_BASE_URL", srv.URL)
		oldCreds := googleCredentials
		googleCredentials = func() (*auth.Credentials, error) {
			return auth.NewCredentials(&auth.CredentialsOptions{TokenProvider: tokens{}}), nil
		}
		t.Cleanup(func() { googleCredentials = oldCreds })

		cfg := config.DefaultConfig()
		cfg.LLM.Gemini = config.GeminiConfig{Auth: config.AuthADC, ProjectID: "proj-1", Location: "us-central1"}
		ids, err := listProvider(context.Background(), cfg, "gemini")
		require.NoError(t, err)
		assert.Contains(t, gotPath, "publishers/google/models")
		assert.ElementsMatch(t, []string{"gemini-2.5-flash", "gemini-2.5-pro"}, ids)
	})
}

// Antigravity is listed when configured or answering on this machine.
func TestListModelsAntigravity(t *testing.T) {
	was := antigravityAnswers
	t.Cleanup(func() { antigravityAnswers = was })
	antigravityAnswers = func(cfg *config.Config) bool { return true }

	cfg := config.DefaultConfig()
	cfg.LLM.Gemini.APIKey = ""
	assert.Contains(t, ConfiguredProviders(cfg), "antigravity", "antigravity is configured when it answers")

	got, err := listAntigravityModels(context.Background(), config.AntigravityConfig{Transport: "socket", Model: "custom-agy"})
	assert.NoError(t, err)
	assert.Equal(t, []string{"custom-agy"}, got)

	got, err = listAntigravityModels(context.Background(), config.AntigravityConfig{Transport: "socket"})
	assert.NoError(t, err)
	assert.Contains(t, got, "gemini-4-hydrogen-high")

	// Binary not found on PATH with custom model fallback
	got, err = listAntigravityModels(context.Background(), config.AntigravityConfig{Path: "non_existent_agy_binary_9999", Model: "custom-fallback"})
	assert.NoError(t, err)
	assert.Equal(t, []string{"custom-fallback"}, got)

	// Binary not found on PATH without model -> error
	_, err = listAntigravityModels(context.Background(), config.AntigravityConfig{Path: "non_existent_agy_binary_9999"})
	assert.ErrorContains(t, err, "not found on PATH")

	// Binary found (e.g. "true"), but models output empty -> fallback to defaultAntigravityModels
	got, err = listAntigravityModels(context.Background(), config.AntigravityConfig{Path: "true", Model: "claude-sonnet-4-6"})
	assert.NoError(t, err)
	assert.Equal(t, defaultAntigravityModels, got)

	got, err = listAntigravityModels(context.Background(), config.AntigravityConfig{Path: "true", Model: "custom-model"})
	assert.NoError(t, err)
	assert.Equal(t, "custom-model", got[0])

	// An "antigravity" GUI IDE launcher on PATH must never be executed or
	// used as a fallback for "agy".
	binDir := t.TempDir()
	marker := filepath.Join(binDir, "launched")
	launcher := filepath.Join(binDir, "antigravity")
	require.NoError(t, os.WriteFile(launcher, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755))
	t.Setenv("PATH", binDir)
	_, err = listAntigravityModels(context.Background(), config.AntigravityConfig{})
	assert.ErrorContains(t, err, `antigravity binary "agy" not found on PATH`)
	_, statErr := os.Stat(marker)
	assert.True(t, os.IsNotExist(statErr), "GUI launcher must not be executed as fallback")

	got, err = listAntigravityModels(context.Background(), config.AntigravityConfig{Path: launcher})
	assert.NoError(t, err)
	assert.Equal(t, defaultAntigravityModels, got)
	_, statErr = os.Stat(marker)
	assert.True(t, os.IsNotExist(statErr), "GUI launcher must not be executed with 'models'")
}

func TestListClaudeACPModels(t *testing.T) {
	ctx := context.Background()

	// Default models
	got, err := listClaudeACPModels(ctx, config.ClaudeACPConfig{})
	assert.NoError(t, err)
	assert.Equal(t, defaultClaudeACPModels, got)

	// Model in default list
	got, err = listClaudeACPModels(ctx, config.ClaudeACPConfig{Model: "claude-sonnet-4-6"})
	assert.NoError(t, err)
	assert.Equal(t, defaultClaudeACPModels, got)

	// Custom model
	got, err = listClaudeACPModels(ctx, config.ClaudeACPConfig{Model: "claude-custom-future"})
	assert.NoError(t, err)
	assert.Equal(t, "claude-custom-future", got[0])
	assert.Len(t, got, len(defaultClaudeACPModels)+1)

	// setUpProviders detects claude-acp via provider, path, or socket_path.
	for name, edit := range map[string]func(*config.Config){
		"provider":    func(c *config.Config) { c.LLM.Provider = "claude-acp" },
		"path":        func(c *config.Config) { c.LLM.ClaudeACP.Path = "/usr/local/bin/claude" },
		"socket_path": func(c *config.Config) { c.LLM.ClaudeACP.SocketPath = "/tmp/claude.sock" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.LLM.Gemini.APIKey = ""
			edit(cfg)
			assert.Contains(t, ConfiguredProviders(cfg), "claude-acp")
		})
	}
}

// Custom API model discovery supports explicit JSON path mapping for the
// entries array, model ID, and optional display name (MDL-116, ENG-07).
func TestAPIModelListJSONPaths(t *testing.T) {
	was := discoveryTransformModel
	t.Cleanup(func() { discoveryTransformModel = was })
	llmCalled := false
	discoveryTransformModel = func(context.Context, *config.Config) (model.LLM, error) {
		llmCalled = true
		return nil, nil
	}

	cases := []struct {
		name        string
		body        string
		valuesPath  string
		idPath      string
		displayPath string
		want        []ListedModel
		wantErr     string
	}{
		{
			name:        "nested values, id, and display name",
			body:        `{"result":{"available":[{"model_code":"corp-gpt-5","meta":{"title":"Corporate GPT-5"}},{"model_code":"corp-claude","meta":{"title":"Corporate Claude"}},{"model_code":"corp-gpt-5","meta":{"title":"Dup"}}]}}`,
			valuesPath:  "result.available",
			idPath:      "model_code",
			displayPath: "meta.title",
			want: []ListedModel{
				{ID: "corp-claude", DisplayName: "Corporate Claude"},
				{ID: "corp-gpt-5", DisplayName: "Corporate GPT-5"},
			},
		},
		{
			name:       "root array of plain strings",
			body:       `["m-beta","m-alpha"]`,
			valuesPath: "$",
			idPath:     ".",
			want:       []ListedModel{{ID: "m-alpha"}, {ID: "m-beta"}},
		},
		{
			name:        "wildcard flattening across vendor groups",
			body:        `{"catalog":[{"vendor":"a","models":[{"slug":"m2","label":"Model Two"}]},{"vendor":"b","models":[{"slug":"m1","label":"m1"}]}]}`,
			valuesPath:  "catalog[*].models",
			idPath:      "slug",
			displayPath: "label",
			want: []ListedModel{
				{ID: "m1", DisplayName: ""},
				{ID: "m2", DisplayName: "Model Two"},
			},
		},
		{
			name:        "map wildcard sorted by key",
			body:        `{"models":{"b":{"id":"model-b","label":"Beta"},"a":{"id":"model-a","label":"Alpha"}}}`,
			valuesPath:  "models[*]",
			idPath:      "id",
			displayPath: "label",
			want: []ListedModel{
				{ID: "model-a", DisplayName: "Alpha"},
				{ID: "model-b", DisplayName: "Beta"},
			},
		},
		{
			name:        "id and display path on standard data container",
			body:        `{"data":[{"code":"custom-1","title":"Custom One"}]}`,
			idPath:      "code",
			displayPath: "title",
			want:        []ListedModel{{ID: "custom-1", DisplayName: "Custom One"}},
		},
		{
			name:       "values path only with standard entry fields",
			body:       `{"items":[{"id":"std-1","display_name":"Standard One"},{"name":"models/std-2"}]}`,
			valuesPath: "items",
			want: []ListedModel{
				{ID: "std-1", DisplayName: "Standard One"},
				{ID: "std-2"},
			},
		},
		{
			name:       "no matches at configured paths",
			body:       `{"other":[]}`,
			valuesPath: "result.models",
			idPath:     "id",
			wantErr:    "matched no models at the configured JSON paths",
		},
		{
			name:       "non-JSON body with configured paths",
			body:       `<html>not json</html>`,
			valuesPath: "data",
			wantErr:    "isn't JSON",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			llmCalled = false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			cfg := config.DefaultConfig()
			cfg.LLM.Gemini.APIKey = ""
			cfg.LLM.API = config.APIConfig{
				BaseURL:               srv.URL,
				Model:                 "fallback-model",
				Headers:               map[string]string{"X-Api-Key": "k"},
				ModelsValuesPath:      tc.valuesPath,
				ModelsIDPath:          tc.idPath,
				ModelsDisplayNamePath: tc.displayPath,
			}
			listed := ListModels(context.Background(), cfg, "api")
			require.Len(t, listed, 1)
			pm := listed[0]
			assert.False(t, llmCalled, "explicit JSON paths must not invoke LLM transform")
			if tc.wantErr != "" {
				require.Error(t, pm.Err)
				assert.Contains(t, pm.Err.Error(), tc.wantErr)
				require.Len(t, pm.Models, 1)
				assert.Equal(t, "fallback-model", pm.Models[0].ID)
				return
			}
			require.NoError(t, pm.Err)
			got := make([]ListedModel, len(pm.Models))
			for i, m := range pm.Models {
				got[i] = ListedModel{ID: m.ID, DisplayName: m.DisplayName}
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// Non-standard Custom API discovery responses fall back to an available
// configured LLM (safely truncated and redacted) to extract model IDs and
// display names (MDL-116, ENG-07).
func TestAPIModelListLLMTransformFallback(t *testing.T) {
	t.Run("unrecognized JSON transformed by LLM with display names", func(t *testing.T) {
		was := discoveryTransformModel
		t.Cleanup(func() { discoveryTransformModel = was })

		mock := NewMockLLM("helper-model",
			genai.NewContentFromText("```json\n{\"models\":[{\"id\":\"gw-claude\",\"display_name\":\"Gateway Claude\"},{\"id\":\"gw-gpt\",\"display_name\":\"gw-gpt\"}]}\n```", genai.RoleModel),
		)
		discoveryTransformModel = func(context.Context, *config.Config) (model.LLM, error) {
			return mock, nil
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"catalog":{"entries":[{"code":"gw-claude","label":"Gateway Claude"},{"code":"gw-gpt"}]}}`))
		}))
		t.Cleanup(srv.Close)

		cfg := config.DefaultConfig()
		cfg.LLM.Gemini.APIKey = ""
		cfg.LLM.API = config.APIConfig{
			BaseURL: srv.URL,
			Headers: map[string]string{"X-Api-Key": "k"},
		}
		listed := ListModels(context.Background(), cfg, "api")
		require.Len(t, listed, 1)
		require.NoError(t, listed[0].Err)
		require.Len(t, listed[0].Models, 2)
		assert.Equal(t, "gw-claude", listed[0].Models[0].ID)
		assert.Equal(t, "Gateway Claude", listed[0].Models[0].DisplayName)
		assert.Equal(t, "gw-gpt", listed[0].Models[1].ID)
		assert.Empty(t, listed[0].Models[1].DisplayName, "redundant display name matching ID is cleared")
		assert.Len(t, mock.Requests, 1)
	})

	t.Run("non-JSON response transformed with truncation and secret redaction", func(t *testing.T) {
		was := discoveryTransformModel
		t.Cleanup(func() { discoveryTransformModel = was })

		secretToken := "super-secret-discovery-token-998877"
		redact.Remember(secretToken)

		mock := NewMockLLM("helper-model",
			genai.NewContentFromText(`Here you go: {"models":[{"id":"yaml-model","display_name":"YAML Model"}]}`, genai.RoleModel),
		)
		discoveryTransformModel = func(context.Context, *config.Config) (model.LLM, error) {
			return mock, nil
		}

		hugeBody := "token: " + secretToken + "\nmodels:\n  - id: yaml-model\n" + strings.Repeat("# padding line\n", 4000)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(hugeBody))
		}))
		t.Cleanup(srv.Close)

		cfg := config.DefaultConfig()
		cfg.LLM.Gemini.APIKey = ""
		cfg.LLM.API = config.APIConfig{
			BaseURL: srv.URL,
			Headers: map[string]string{"X-Api-Key": "k"},
		}
		listed := ListModels(context.Background(), cfg, "api")
		require.Len(t, listed, 1)
		require.NoError(t, listed[0].Err)
		require.Len(t, listed[0].Models, 1)
		assert.Equal(t, "yaml-model", listed[0].Models[0].ID)
		assert.Equal(t, "YAML Model", listed[0].Models[0].DisplayName)

		reqs := mock.Requests
		require.Len(t, reqs, 1)
		sent := reqs[0].Contents[0].Parts[0].Text
		assert.NotContains(t, sent, secretToken, "remembered secrets must be redacted before sending to LLM")
		assert.Contains(t, sent, "... (truncated)", "oversized responses must be truncated")
		assert.LessOrEqual(t, len(sent), maxTransformInput+512)
	})

	t.Run("standard container with non-standard item keys triggers LLM fallback", func(t *testing.T) {
		was := discoveryTransformModel
		t.Cleanup(func() { discoveryTransformModel = was })

		mock := NewMockLLM("helper-model",
			genai.NewContentFromText(`[{"id":"slug-1","label":"Slug One"}]`, genai.RoleModel),
		)
		discoveryTransformModel = func(context.Context, *config.Config) (model.LLM, error) {
			return mock, nil
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"data":[{"slug":"slug-1","title":"Slug One"}]}`))
		}))
		t.Cleanup(srv.Close)

		cfg := config.DefaultConfig()
		cfg.LLM.Gemini.APIKey = ""
		cfg.LLM.API = config.APIConfig{
			BaseURL: srv.URL,
			Headers: map[string]string{"X-Api-Key": "k"},
		}
		listed := ListModels(context.Background(), cfg, "api")
		require.Len(t, listed, 1)
		require.NoError(t, listed[0].Err)
		require.Len(t, listed[0].Models, 1)
		assert.Equal(t, "slug-1", listed[0].Models[0].ID)
		assert.Equal(t, "Slug One", listed[0].Models[0].DisplayName)
	})

	t.Run("standard empty list does not invoke LLM", func(t *testing.T) {
		was := discoveryTransformModel
		t.Cleanup(func() { discoveryTransformModel = was })

		called := false
		discoveryTransformModel = func(context.Context, *config.Config) (model.LLM, error) {
			called = true
			return nil, nil
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"data":[]}`))
		}))
		t.Cleanup(srv.Close)

		cfg := config.DefaultConfig()
		cfg.LLM.Gemini.APIKey = ""
		cfg.LLM.API = config.APIConfig{
			BaseURL: srv.URL,
			Headers: map[string]string{"X-Api-Key": "k"},
		}
		listed := ListModels(context.Background(), cfg, "api")
		require.Len(t, listed, 1)
		require.Error(t, listed[0].Err)
		assert.False(t, called)
	})

	t.Run("no LLM configured suggests JSON paths on unrecognized JSON", func(t *testing.T) {
		was := discoveryTransformModel
		t.Cleanup(func() { discoveryTransformModel = was })
		discoveryTransformModel = func(context.Context, *config.Config) (model.LLM, error) {
			return nil, nil
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"catalog":[{"code":"m1"}]}`))
		}))
		t.Cleanup(srv.Close)

		cfg := config.DefaultConfig()
		cfg.LLM.Gemini.APIKey = ""
		cfg.LLM.API = config.APIConfig{
			BaseURL: srv.URL,
			Model:   "configured-fallback",
			Headers: map[string]string{"X-Api-Key": "k"},
		}
		listed := ListModels(context.Background(), cfg, "api")
		require.Len(t, listed, 1)
		require.Error(t, listed[0].Err)
		assert.Contains(t, listed[0].Err.Error(), "models_values_path")
		require.Len(t, listed[0].Models, 1)
		assert.Equal(t, "configured-fallback", listed[0].Models[0].ID)
	})

	t.Run("LLM error is surfaced with JSON path hint", func(t *testing.T) {
		was := discoveryTransformModel
		t.Cleanup(func() { discoveryTransformModel = was })

		discoveryTransformModel = func(context.Context, *config.Config) (model.LLM, error) {
			return NewUnavailableModel("helper-model", "upstream unavailable"), nil
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"catalog":[{"code":"m1"}]}`))
		}))
		t.Cleanup(srv.Close)

		cfg := config.DefaultConfig()
		cfg.LLM.Gemini.APIKey = ""
		cfg.LLM.API = config.APIConfig{
			BaseURL: srv.URL,
			Headers: map[string]string{"X-Api-Key": "k"},
		}
		listed := ListModels(context.Background(), cfg, "api")
		require.Len(t, listed, 1)
		require.Error(t, listed[0].Err)
		assert.Contains(t, listed[0].Err.Error(), "upstream unavailable")
		assert.Contains(t, listed[0].Err.Error(), "models_values_path")
	})
}

// discoveryModelCandidates selects an available configured provider model in
// priority order without triggering recursive Ollama listing (MDL-116, ENG-07).
func TestDiscoveryModelCandidates(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.LLM.Gemini.APIKey = ""
	cfg.LLM.OpenAI.APIKey = ""
	cfg.LLM.Anthropic.APIKey = ""
	assert.Empty(t, discoveryModelCandidates(cfg))

	cfg.LLM.Provider = "openai"
	cfg.LLM.OpenAI.APIKey = "sk-test"
	cfg.LLM.OpenAI.Model = "gpt-5-mini"
	cfg.LLM.Anthropic.APIKey = "ant-test"
	assert.Equal(t, []string{"openai/gpt-5-mini", "anthropic/claude-opus-5"}, discoveryModelCandidates(cfg))

	// Ollama without explicit model is skipped; with explicit model it's included.
	cfg2 := config.DefaultConfig()
	cfg2.LLM.Gemini.APIKey = ""
	cfg2.LLM.Provider = "ollama"
	cfg2.LLM.Ollama.BaseURL = "http://localhost:11434/v1"
	assert.Empty(t, discoveryModelCandidates(cfg2))
	cfg2.LLM.Ollama.Model = "qwen3:8b"
	assert.Equal(t, []string{"ollama/qwen3:8b"}, discoveryModelCandidates(cfg2))
}

func TestListModelsDeprecations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-5.4"},{"id":"gemini-4-argon"}]}`))
	}))
	t.Cleanup(srv.Close)

	cfg := config.DefaultConfig()
	cfg.LLM.Gemini.APIKey = ""
	cfg.LLM.OpenAI.APIKey = "sk-test"
	cfg.LLM.OpenAI.BaseURL = srv.URL + "/v1"

	listed := ListModels(context.Background(), cfg, "openai")
	require.Len(t, listed, 1)
	require.NoError(t, listed[0].Err)
	byID := map[string]ListedModel{}
	for _, m := range listed[0].Models {
		byID[m.ID] = m
	}
	assert.Equal(t, "2027-01-14", byID["gpt-4o"].DeprecationDate)
	assert.Equal(t, "gpt-6-luna", byID["gpt-4o"].ReplacementModel)
	assert.Equal(t, "2026-12-15", byID["gemini-4-argon"].DeprecationDate)
	assert.Equal(t, "gemini-4-carbon", byID["gemini-4-argon"].ReplacementModel)
	assert.Empty(t, byID["gpt-5.4"].DeprecationDate)

	// Custom API listing also populates deprecation metadata.
	cfgAPI := config.DefaultConfig()
	cfgAPI.LLM.Gemini.APIKey = ""
	cfgAPI.LLM.API = config.APIConfig{
		BaseURL: srv.URL,
		Headers: map[string]string{"X-Api-Key": "k"},
	}
	apiListed := ListModels(context.Background(), cfgAPI, "api")
	require.Len(t, apiListed, 1)
	require.NoError(t, apiListed[0].Err)
	apiByID := map[string]ListedModel{}
	for _, m := range apiListed[0].Models {
		apiByID[m.ID] = m
	}
	assert.Equal(t, "2027-01-14", apiByID["gpt-4o"].DeprecationDate)
	assert.Equal(t, "gpt-6-luna", apiByID["gpt-4o"].ReplacementModel)
	assert.Empty(t, apiByID["gpt-5.4"].DeprecationDate)

	// MenuModels preserves deprecation on chosen models not returned by the provider.
	cfgMenu := config.DefaultConfig()
	cfgMenu.LLM.OpenAI.Models = []string{"gpt-5"}
	menu := MenuModels(cfgMenu, []ProviderModels{{Provider: "openai"}}, "")
	require.Len(t, menu, 1)
	require.Len(t, menu[0].Models, 1)
	assert.Equal(t, "2026-12-11", menu[0].Models[0].DeprecationDate)
	assert.Equal(t, "gpt-6.2-sol", menu[0].Models[0].ReplacementModel)
}
