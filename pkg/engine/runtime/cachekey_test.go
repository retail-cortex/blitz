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

package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openai/openai-go/v3/option"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/openaimodel"
	adksession "google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

type stubADKSession struct {
	adksession.Session
	id string
}

func (s stubADKSession) ID() string { return s.id }

type stubADKSessionCtx struct {
	context.Context
	sess adksession.Session
}

func (c stubADKSessionCtx) Session() adksession.Session { return c.sess }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCacheKeyForSession(t *testing.T) {
	k1 := cacheKeyForSession("session-alpha")
	k2 := cacheKeyForSession("session-alpha")
	k3 := cacheKeyForSession("session-beta")
	assert.Equal(t, k1, k2, "deterministic for same session")
	assert.NotEqual(t, k1, k3, "distinct for different sessions")
	assert.True(t, strings.HasPrefix(k1, "blitz-"))
	assert.LessOrEqual(t, len(k1), 64)
}

func TestOpenAICacheKeyMiddleware(t *testing.T) {
	run := func(ctx context.Context, method, rawURL, body string) map[string]any {
		t.Helper()
		var gotBody []byte
		req := httptest.NewRequest(method, rawURL, strings.NewReader(body)).WithContext(ctx)
		resp, err := openAICacheKeyMiddleware(req, func(r *http.Request) (*http.Response, error) {
			gotBody, _ = io.ReadAll(r.Body)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		var doc map[string]any
		_ = json.Unmarshal(gotBody, &doc)
		return doc
	}

	adkCtx := stubADKSessionCtx{Context: context.Background(), sess: stubADKSession{id: "sess-123"}}
	stateCtx := context.WithValue(context.Background(), runStateKey{}, &runState{sessionID: "state-456"})

	t.Run("injects on /responses with adkSessionID", func(t *testing.T) {
		doc := run(adkCtx, http.MethodPost, "https://api.openai.com/v1/responses", `{"model":"gpt-5","input":"hi"}`)
		assert.Equal(t, cacheKeyForSession("sess-123"), doc["prompt_cache_key"])
	})

	t.Run("injects on /chat/completions with runState fallback", func(t *testing.T) {
		doc := run(stateCtx, http.MethodPost, "https://api.openai.com/v1/chat/completions", `{"model":"gpt-5","messages":[]}`)
		assert.Equal(t, cacheKeyForSession("state-456"), doc["prompt_cache_key"])
	})

	t.Run("preserves existing prompt_cache_key", func(t *testing.T) {
		doc := run(adkCtx, http.MethodPost, "https://api.openai.com/v1/responses", `{"model":"gpt-5","prompt_cache_key":"custom-key"}`)
		assert.Equal(t, "custom-key", doc["prompt_cache_key"])
	})

	t.Run("omits when no session ID", func(t *testing.T) {
		doc := run(context.Background(), http.MethodPost, "https://api.openai.com/v1/responses", `{"model":"gpt-5"}`)
		assert.NotContains(t, doc, "prompt_cache_key")
	})

	t.Run("skips non-POST and non-completion paths", func(t *testing.T) {
		doc := run(adkCtx, http.MethodGet, "https://api.openai.com/v1/responses", `{"model":"gpt-5"}`)
		assert.NotContains(t, doc, "prompt_cache_key")
		doc = run(adkCtx, http.MethodPost, "https://api.openai.com/v1/embeddings", `{"model":"text-embedding-3-small"}`)
		assert.NotContains(t, doc, "prompt_cache_key")
	})

	t.Run("skips when withSkipCacheKey is set", func(t *testing.T) {
		doc := run(withSkipCacheKey(adkCtx), http.MethodPost, "https://gpu.example.com/v1/responses", `{"model":"qwen3"}`)
		assert.NotContains(t, doc, "prompt_cache_key")
	})

	// Implements: TIER-09
	t.Run("isolates prompt_cache_key per session and tier", func(t *testing.T) {
		tierADK := func(tier string) context.Context {
			return stubADKSessionCtx{Context: withActiveTier(context.Background(), tier), sess: stubADKSession{id: "sess-123"}}
		}
		baseDoc := run(adkCtx, http.MethodPost, "https://api.openai.com/v1/responses", `{"model":"gpt-5","input":"hi"}`)
		lightDoc := run(tierADK("lightweight"), http.MethodPost, "https://api.openai.com/v1/responses", `{"model":"gpt-5-mini","input":"hi"}`)
		midDoc := run(tierADK("mid"), http.MethodPost, "https://api.openai.com/v1/responses", `{"model":"gpt-5","input":"hi"}`)
		frontierDoc := run(tierADK("frontier"), http.MethodPost, "https://api.openai.com/v1/responses", `{"model":"gpt-5.4-pro","input":"hi"}`)
		lightDocAgain := run(tierADK("lightweight"), http.MethodPost, "https://api.openai.com/v1/responses", `{"model":"gpt-5-mini","input":"hi"}`)
		stateTierDoc := run(withActiveTier(stateCtx, "frontier"), http.MethodPost, "https://api.openai.com/v1/chat/completions", `{"model":"gpt-5.4-pro","messages":[]}`)

		assert.Equal(t, cacheKeyForSession("sess-123"), baseDoc["prompt_cache_key"])
		assert.Equal(t, cacheKeyForSession("sess-123:lightweight"), lightDoc["prompt_cache_key"])
		assert.Equal(t, cacheKeyForSession("sess-123:mid"), midDoc["prompt_cache_key"])
		assert.Equal(t, cacheKeyForSession("sess-123:frontier"), frontierDoc["prompt_cache_key"])
		assert.Equal(t, cacheKeyForSession("state-456:frontier"), stateTierDoc["prompt_cache_key"])
		assert.Equal(t, lightDoc["prompt_cache_key"], lightDocAgain["prompt_cache_key"], "deterministic per session+tier")
		assert.NotEqual(t, baseDoc["prompt_cache_key"], lightDoc["prompt_cache_key"])
		assert.NotEqual(t, lightDoc["prompt_cache_key"], midDoc["prompt_cache_key"])
		assert.NotEqual(t, midDoc["prompt_cache_key"], frontierDoc["prompt_cache_key"])
		assert.NotEqual(t, lightDoc["prompt_cache_key"], frontierDoc["prompt_cache_key"])
	})

	t.Run("non-JSON body passes through intact", func(t *testing.T) {
		var got string
		req := httptest.NewRequest(http.MethodPost, "https://api.openai.com/v1/responses", strings.NewReader("not-json")).WithContext(adkCtx)
		_, err := openAICacheKeyMiddleware(req, func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			got = string(b)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(nil))}, nil
		})
		require.NoError(t, err)
		assert.Equal(t, "not-json", got)
	})
}

func TestOpenAIModelCacheKeyIntegration(t *testing.T) {
	okResponses := `{"id":"resp_1","object":"response","status":"completed","model":"gpt-5","output":[{"type":"message","id":"m1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"ok","annotations":[]}]}]}`
	okChat := `{"id":"chat_1","object":"chat.completion","model":"gpt-5","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`

	ctx := context.WithValue(context.Background(), runStateKey{}, &runState{sessionID: "session-xyz"})
	req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("hello", genai.RoleUser)}}

	for _, tc := range []struct {
		name      string
		api       openaimodel.API
		baseURL   string
		provider  string
		replyJSON string
		wantKey   string
	}{
		{
			name:      "remote responses gets prompt_cache_key",
			api:       openaimodel.APIResponses,
			baseURL:   "https://api.openai.com/v1",
			replyJSON: okResponses,
			wantKey:   cacheKeyForSession("session-xyz"),
		},
		{
			name:      "remote chat completions gets prompt_cache_key",
			api:       openaimodel.APIChatCompletions,
			baseURL:   "https://api.openai.com/v1",
			replyJSON: okChat,
			wantKey:   cacheKeyForSession("session-xyz"),
		},
		{
			name:      "local loopback omits prompt_cache_key",
			api:       openaimodel.APIResponses,
			baseURL:   "http://127.0.0.1:11434/v1",
			replyJSON: okResponses,
			wantKey:   "",
		},
		{
			name:      "remote ollama omits prompt_cache_key",
			api:       openaimodel.APIResponses,
			baseURL:   "https://ollama.internal.example/v1",
			provider:  "ollama",
			replyJSON: okResponses,
			wantKey:   "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var captured map[string]any
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, &captured)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(tc.replyJSON)),
				}, nil
			})}
			m, err := newOpenAIModelFor(ctx, "gpt-5", "sk-test", tc.baseURL, tc.api, option.WithHTTPClient(client), option.WithMaxRetries(0))
			require.NoError(t, err)
			if tc.provider != "" {
				if tp, ok := m.(*toolCallParsingModel); ok {
					tp.provider = tc.provider
				}
			}
			for _, err := range m.GenerateContent(ctx, req, false) {
				require.NoError(t, err)
			}
			if tc.wantKey == "" {
				assert.NotContains(t, captured, "prompt_cache_key")
			} else {
				assert.Equal(t, tc.wantKey, captured["prompt_cache_key"])
			}
		})
	}

	t.Run("apiProvider drops prompt_cache_key when gateway refuses it", func(t *testing.T) {
		var bodies []map[string]any
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			var doc map[string]any
			_ = json.Unmarshal(b, &doc)
			bodies = append(bodies, doc)
			if _, has := doc["prompt_cache_key"]; has {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Unsupported parameter: 'prompt_cache_key' is not supported."}}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(okResponses)),
			}, nil
		})}
		p, err := newAPIProvider(config.APIConfig{
			BaseURL: "https://gw.example.com/v1",
			Model:   "gpt-5",
			Headers: map[string]string{"Authorization": "Bearer test"},
		}, formatResponses)
		require.NoError(t, err)
		p.model = "gpt-5"
		baseURL, err := p.baseURL()
		require.NoError(t, err)
		inner, err := newOpenAIModelFor(ctx, "gpt-5", apiPlaceholderKey, baseURL, openaimodel.APIResponses,
			option.WithHTTPClient(client), option.WithMaxRetries(0), option.WithMiddleware(p.middleware))
		require.NoError(t, err)
		m := &apiModel{inner: inner, p: p}
		for _, err := range m.GenerateContent(ctx, req, false) {
			require.NoError(t, err)
		}
		require.Len(t, bodies, 2)
		assert.Equal(t, cacheKeyForSession("session-xyz"), bodies[0]["prompt_cache_key"])
		assert.NotContains(t, bodies[1], "prompt_cache_key")
	})
}

// TestSubagentStablePromptCacheKey verifies TIER-09: repeated invocations of
// the same sub-agent on the same parent session and model derive the same
// stable prompt_cache_key from <parentSessionID>:<agentName>:<modelID> instead
// of the unique subagent-<agent>-<seq> ID, while distinct agents, sessions, or
// promoted models isolate into separate keys.
func TestSubagentStablePromptCacheKey(t *testing.T) {
	runMW := func(ctx context.Context, body string) map[string]any {
		t.Helper()
		var gotBody []byte
		req := httptest.NewRequest(http.MethodPost, "https://api.openai.com/v1/responses", strings.NewReader(body)).WithContext(ctx)
		resp, err := openAICacheKeyMiddleware(req, func(r *http.Request) (*http.Response, error) {
			gotBody, _ = io.ReadAll(r.Body)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		var doc map[string]any
		_ = json.Unmarshal(gotBody, &doc)
		return doc
	}

	t.Run("middleware derives stable key from parentSession:agent:model across unique subagent IDs", func(t *testing.T) {
		ctx1 := stubADKSessionCtx{
			Context: withSubagentCacheIdentity(withActiveTier(context.Background(), "mid"), "parent-sess-1", "coder"),
			sess:    stubADKSession{id: "subagent-coder-1"},
		}
		ctx2 := stubADKSessionCtx{
			Context: withSubagentCacheIdentity(withActiveTier(context.Background(), "mid"), "parent-sess-1", "coder"),
			sess:    stubADKSession{id: "subagent-coder-2"},
		}
		ctxOtherAgent := stubADKSessionCtx{
			Context: withSubagentCacheIdentity(withActiveTier(context.Background(), "mid"), "parent-sess-1", "qa"),
			sess:    stubADKSession{id: "subagent-qa-3"},
		}
		ctxOtherParent := stubADKSessionCtx{
			Context: withSubagentCacheIdentity(withActiveTier(context.Background(), "mid"), "parent-sess-2", "coder"),
			sess:    stubADKSession{id: "subagent-coder-4"},
		}

		doc1 := runMW(ctx1, `{"model":"gpt-5","input":"first"}`)
		doc2 := runMW(ctx2, `{"model":"gpt-5","input":"second"}`)
		docPromoted := runMW(ctx1, `{"model":"gpt-5.4-pro","input":"promoted"}`)
		docOtherAgent := runMW(ctxOtherAgent, `{"model":"gpt-5","input":"qa"}`)
		docOtherParent := runMW(ctxOtherParent, `{"model":"gpt-5","input":"other"}`)

		wantCoderMid := cacheKeyForSession("parent-sess-1:coder:gpt-5")
		assert.Equal(t, wantCoderMid, doc1["prompt_cache_key"])
		assert.Equal(t, wantCoderMid, doc2["prompt_cache_key"], "repeated sub-agent invocations must reuse cache key")
		assert.Equal(t, cacheKeyForSession("parent-sess-1:coder:gpt-5.4-pro"), docPromoted["prompt_cache_key"])
		assert.NotEqual(t, doc1["prompt_cache_key"], docPromoted["prompt_cache_key"], "model promotion must isolate cache key")
		assert.NotEqual(t, doc1["prompt_cache_key"], docOtherAgent["prompt_cache_key"], "distinct sub-agents must isolate cache key")
		assert.NotEqual(t, doc1["prompt_cache_key"], docOtherParent["prompt_cache_key"], "distinct parent sessions must isolate cache key")
	})

	t.Run("InvokeSubagent reuses stable prompt_cache_key across repeated invocations", func(t *testing.T) {
		okResponses := `{"id":"resp_1","object":"response","status":"completed","model":"gpt-5","output":[{"type":"message","id":"m1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"subagent done","annotations":[]}]}]}`
		var capturedKeys []any
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			var doc map[string]any
			_ = json.Unmarshal(b, &doc)
			capturedKeys = append(capturedKeys, doc["prompt_cache_key"])
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(okResponses)),
			}, nil
		})}
		oaiLLM, err := newOpenAIModelFor(context.Background(), "gpt-5", "sk-test", "https://api.openai.com/v1", openaimodel.APIResponses,
			option.WithHTTPClient(client), option.WithMaxRetries(0))
		require.NoError(t, err)

		f := newEngineWith(t, fixtureOpts{opts: []Option{WithAgentModel("coder", oaiLLM)}})
		parentCtx := context.WithValue(context.Background(), runStateKey{}, &runState{sessionID: "parent-conv-99"})

		out1, err := f.eng.InvokeSubagent(parentCtx, "coder", "task one")
		require.NoError(t, err)
		assert.Equal(t, "subagent done", out1)

		out2, err := f.eng.InvokeSubagent(parentCtx, "coder", "task two")
		require.NoError(t, err)
		assert.Equal(t, "subagent done", out2)

		require.Len(t, capturedKeys, 2)
		want := cacheKeyForSession("parent-conv-99:coder:gpt-5")
		assert.Equal(t, want, capturedKeys[0])
		assert.Equal(t, want, capturedKeys[1], "second sub-agent invocation must send identical prompt_cache_key")
	})
}
