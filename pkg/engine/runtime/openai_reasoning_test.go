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
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/openai/openai-go/v3/option"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/openaimodel"
	"google.golang.org/genai"
)

const okOpenAIResponsesBody = `{"id":"resp_ok","object":"response","created_at":0,"status":"completed","model":"local-gemma","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"done","annotations":[]}]}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`

func newLocalOpenAIConfig(baseURL, modelName string) *config.Config {
	cfg := config.DefaultConfig()
	cfg.LLM.Provider = "openai"
	cfg.LLM.OpenAI.Model = modelName
	cfg.LLM.OpenAI.APIKey = "local-test"
	cfg.LLM.OpenAI.BaseURL = baseURL
	return cfg
}

func runLLMRequest(t *testing.T, ctx context.Context, m model.LLM, req *model.LLMRequest) ([]*model.LLMResponse, error) {
	t.Helper()
	var resps []*model.LLMResponse
	for resp, err := range m.GenerateContent(ctx, req, false) {
		if err != nil {
			return resps, err
		}
		resps = append(resps, resp)
	}
	return resps, nil
}

func extractInputItems(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw, ok := body["input"].([]any)
	require.True(t, ok, "expected input array in request body: %v", body)
	items := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		m, ok := it.(map[string]any)
		require.True(t, ok, "expected input item object, got %T", it)
		items = append(items, m)
	}
	return items
}

func reasoningTextsByNextCall(items []map[string]any) map[string]string {
	got := map[string]string{}
	for i := 0; i+1 < len(items); i++ {
		if items[i]["type"] != "reasoning" || items[i+1]["type"] != "function_call" {
			continue
		}
		callID, _ := items[i+1]["call_id"].(string)
		content, _ := items[i]["content"].([]any)
		if len(content) > 0 {
			if c0, ok := content[0].(map[string]any); ok {
				got[callID], _ = c0["text"].(string)
			}
		}
	}
	return got
}

func countItemsOfType(items []map[string]any, typ string) int {
	n := 0
	for _, it := range items {
		if it["type"] == typ {
			n++
		}
	}
	return n
}

func hasReasoningItem(doc map[string]any) bool {
	raw, _ := doc["input"].([]any)
	for _, it := range raw {
		if m, ok := it.(map[string]any); ok && m["type"] == "reasoning" {
			return true
		}
	}
	return false
}

// End-to-end round-trip: a local OpenAI Responses server emits a reasoning item
// and function_call on turn 1; NewModel stamps origin on the thought part, and
// turn 2 replays the inline reasoning item immediately ahead of function_call
// while preserving other request fields (spec_056 CA-20).
func TestOpenAIReasoning_RoundTripReplay(t *testing.T) {
	ctx := context.Background()
	var (
		mu       sync.Mutex
		captured []map[string]any
	)
	turn1Resp := `{"id":"resp_1","object":"response","created_at":0,"status":"completed","model":"local-gemma","output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Inspect main.go before editing."}]},{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read_file","arguments":"{\"path\":\"main.go\"}","status":"completed"}],"usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var doc map[string]any
		require.NoError(t, json.Unmarshal(b, &doc))
		mu.Lock()
		callNum := len(captured)
		captured = append(captured, doc)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if callNum == 0 {
			_, _ = w.Write([]byte(turn1Resp))
			return
		}
		_, _ = w.Write([]byte(okOpenAIResponsesBody))
	}))
	t.Cleanup(srv.Close)

	baseURL := srv.URL + "/v1"
	t.Cleanup(func() { reasoningUnsupported.Delete(baseURL) })

	m, err := NewModel(ctx, newLocalOpenAIConfig(baseURL, "local-gemma"), "")
	require.NoError(t, err)

	temp := float32(0.7)
	reqCfg := &genai.GenerateContentConfig{
		Temperature: &temp,
		Tools: []*genai.Tool{{
			FunctionDeclarations: []*genai.FunctionDeclaration{{Name: "read_file", Description: "Read a file"}},
		}},
	}

	userMsg := genai.NewContentFromText("check main.go", genai.RoleUser)
	resps1, err := runLLMRequest(t, ctx, m, &model.LLMRequest{
		Model:    "local-gemma",
		Config:   reqCfg,
		Contents: []*genai.Content{userMsg},
	})
	require.NoError(t, err)
	require.Len(t, resps1, 1)
	require.NotNil(t, resps1[0].Content)

	toolResp := &genai.Content{
		Role: genai.RoleUser,
		Parts: []*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{
				ID:       "call_1",
				Name:     "read_file",
				Response: map[string]any{"output": "package main"},
			},
		}},
	}

	resps2, err := runLLMRequest(t, ctx, m, &model.LLMRequest{
		Model:    "local-gemma",
		Config:   reqCfg,
		Contents: []*genai.Content{userMsg, resps1[0].Content, toolResp},
	})
	require.NoError(t, err)
	require.Len(t, resps2, 1)

	mu.Lock()
	require.Len(t, captured, 2)
	req2 := captured[1]
	mu.Unlock()

	items := extractInputItems(t, req2)
	assert.Equal(t, 1, countItemsOfType(items, "reasoning"))
	assert.Equal(t, map[string]string{"call_1": "Inspect main.go before editing."}, reasoningTextsByNextCall(items))

	// Verify exact llama.cpp /responses reasoning item schema and preserved fields.
	var reasoningItem map[string]any
	for _, it := range items {
		if it["type"] == "reasoning" {
			reasoningItem = it
			break
		}
	}
	require.NotNil(t, reasoningItem)
	summary, ok := reasoningItem["summary"].([]any)
	require.True(t, ok, "summary must be a JSON array")
	assert.Empty(t, summary)
	content, ok := reasoningItem["content"].([]any)
	require.True(t, ok)
	require.Len(t, content, 1)
	assert.Equal(t, map[string]any{"type": "reasoning_text", "text": "Inspect main.go before editing."}, content[0])

	assert.Equal(t, 1, countItemsOfType(items, "function_call_output"))
	assert.InDelta(t, 0.7, req2["temperature"], 0.01)
	assert.NotEmpty(t, req2["tools"])
}

func TestOpenAIReasoning_Scenarios(t *testing.T) {
	localOrigin := Origin{API: "openai", Provider: "openai", Model: "local-gemma"}
	foreignOpenAI := Origin{API: "openai", Provider: "openai", Model: "other-model"}
	ownThought := func(text string) *genai.Part {
		return &genai.Part{Text: text, Thought: true, ThoughtSignature: tagState(localOrigin, nil)}
	}
	foreignThought := func(o Origin, text string) *genai.Part {
		return &genai.Part{Text: text, Thought: true, ThoughtSignature: tagState(o, nil)}
	}
	callPart := func(id, name string) *genai.Part {
		return &genai.Part{FunctionCall: &genai.FunctionCall{ID: id, Name: name, Args: map[string]any{}}}
	}
	respContent := func(id, name, out string) *genai.Content {
		return &genai.Content{
			Role: genai.RoleUser,
			Parts: []*genai.Part{{
				FunctionResponse: &genai.FunctionResponse{ID: id, Name: name, Response: map[string]any{"output": out}},
			}},
		}
	}

	tests := []struct {
		name           string
		contents       []*genai.Content
		wantReasoning  map[string]string
		wantTotalCount int
		wantAssistant  bool
	}{
		{
			name: "multi-step tool loop replays each active step thought",
			contents: []*genai.Content{
				genai.NewContentFromText("fix the build", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{ownThought("step 1: read build file"), callPart("call_1", "read_file")}},
				respContent("call_1", "read_file", "ok"),
				{Role: genai.RoleModel, Parts: []*genai.Part{ownThought("step 2: inspect error"), callPart("call_2", "grep")}},
				respContent("call_2", "grep", "match"),
			},
			wantReasoning: map[string]string{
				"call_1": "step 1: read build file",
				"call_2": "step 2: inspect error",
			},
			wantTotalCount: 2,
		},
		{
			name: "parallel tool calls get single joined reasoning item before first call",
			contents: []*genai.Content{
				genai.NewContentFromText("check both files", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{
					ownThought("part A"),
					ownThought("part B"),
					callPart("call_a", "read_file"),
					callPart("call_b", "read_file"),
				}},
				{Role: genai.RoleUser, Parts: []*genai.Part{
					{FunctionResponse: &genai.FunctionResponse{ID: "call_a", Name: "read_file", Response: map[string]any{"output": "a"}}},
					{FunctionResponse: &genai.FunctionResponse{ID: "call_b", Name: "read_file", Response: map[string]any{"output": "b"}}},
				}},
			},
			wantReasoning:  map[string]string{"call_a": "part A\npart B"},
			wantTotalCount: 1,
		},
		{
			name: "thought with assistant text and function call preserves message and injects reasoning",
			contents: []*genai.Content{
				genai.NewContentFromText("inspect repo", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{
					ownThought("Check status first."),
					{Text: "Checking repository status."},
					callPart("call_status", "run_shell"),
				}},
				respContent("call_status", "run_shell", "clean"),
			},
			wantReasoning:  map[string]string{"call_status": "Check status first."},
			wantTotalCount: 1,
			wantAssistant:  true,
		},
		{
			name: "completed earlier user turn thoughts are not replayed",
			contents: []*genai.Content{
				genai.NewContentFromText("first question", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{ownThought("old turn thought"), callPart("call_old", "read_file")}},
				respContent("call_old", "read_file", "old"),
				genai.NewContentFromText("first answer", genai.RoleModel),
				genai.NewContentFromText("second question", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{ownThought("active turn thought"), callPart("call_new", "read_file")}},
				respContent("call_new", "read_file", "new"),
			},
			wantReasoning:  map[string]string{"call_new": "active turn thought"},
			wantTotalCount: 1,
		},
		{
			name: "whitespace-only thoughts are skipped",
			contents: []*genai.Content{
				genai.NewContentFromText("ping", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{ownThought("   \n\t  "), callPart("call_ws", "read_file")}},
				respContent("call_ws", "read_file", "ok"),
			},
			wantReasoning:  map[string]string{},
			wantTotalCount: 0,
		},
		{
			name: "foreign gemini thought is dropped by origin isolation (CA-20)",
			contents: []*genai.Content{
				genai.NewContentFromText("continue", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{foreignThought(fromGemini, "gemini secret"), callPart("call_g", "read_file")}},
				respContent("call_g", "read_file", "ok"),
			},
			wantReasoning:  map[string]string{},
			wantTotalCount: 0,
		},
		{
			name: "foreign openai model thought is dropped by origin isolation (CA-20)",
			contents: []*genai.Content{
				genai.NewContentFromText("continue", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{foreignThought(foreignOpenAI, "other openai secret"), callPart("call_o", "read_file")}},
				respContent("call_o", "read_file", "ok"),
			},
			wantReasoning:  map[string]string{},
			wantTotalCount: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			var captured map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(b, &captured))
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(okOpenAIResponsesBody))
			}))
			t.Cleanup(srv.Close)

			baseURL := srv.URL + "/v1"
			t.Cleanup(func() { reasoningUnsupported.Delete(baseURL) })

			m, err := NewModel(ctx, newLocalOpenAIConfig(baseURL, "local-gemma"), "")
			require.NoError(t, err)

			_, err = runLLMRequest(t, ctx, m, &model.LLMRequest{
				Model:    "local-gemma",
				Contents: tc.contents,
			})
			require.NoError(t, err)

			items := extractInputItems(t, captured)
			assert.Equal(t, tc.wantTotalCount, countItemsOfType(items, "reasoning"))
			assert.Equal(t, tc.wantReasoning, reasoningTextsByNextCall(items))
			if tc.wantAssistant {
				hasMsg := false
				for _, it := range items {
					if it["type"] == "message" && it["role"] == "assistant" {
						hasMsg = true
						break
					}
				}
				assert.True(t, hasMsg, "expected assistant message item to be preserved")
			}
		})
	}
}

func TestOpenAIReasoning_SkippedForRemoteAndChatCompletions(t *testing.T) {
	ctx := context.Background()
	okChatBody := `{"id":"chatcmpl_1","object":"chat.completion","created":0,"model":"local-gemma","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`

	req := &model.LLMRequest{
		Model: "local-gemma",
		Contents: []*genai.Content{
			genai.NewContentFromText("inspect", genai.RoleUser),
			{Role: genai.RoleModel, Parts: []*genai.Part{
				{Text: "internal thought", Thought: true},
				{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "read_file", Args: map[string]any{}}},
			}},
			{Role: genai.RoleUser, Parts: []*genai.Part{{
				FunctionResponse: &genai.FunctionResponse{ID: "call_1", Name: "read_file", Response: map[string]any{"output": "ok"}},
			}}},
		},
	}

	tests := []struct {
		name      string
		baseURL   string
		api       openaimodel.API
		replyBody string
		wantPath  string
	}{
		{
			name:      "remote OpenAI Responses URL never injects reasoning items",
			baseURL:   "https://api.openai.com/v1",
			api:       openaimodel.APIResponses,
			replyBody: okOpenAIResponsesBody,
			wantPath:  "/v1/responses",
		},
		{
			name:      "local Chat Completions API passes through untouched",
			baseURL:   "http://127.0.0.1:11434/v1",
			api:       openaimodel.APIChatCompletions,
			replyBody: okChatBody,
			wantPath:  "/v1/chat/completions",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				gotPath string
				gotBody map[string]any
			)
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				gotPath = r.URL.Path
				b, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(b, &gotBody))
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(tc.replyBody)),
				}, nil
			})}

			m, err := newOpenAIModelFor(ctx, "local-gemma", "sk-test", tc.baseURL, tc.api,
				option.WithHTTPClient(client), option.WithMaxRetries(0))
			require.NoError(t, err)

			_, err = runLLMRequest(t, ctx, m, req)
			require.NoError(t, err)
			assert.Equal(t, tc.wantPath, gotPath)
			assert.False(t, hasReasoningItem(gotBody))
		})
	}
}

func TestOpenAIReasoning_FallbackAndCachingOnRejection(t *testing.T) {
	localOrigin := Origin{API: "openai", Provider: "openai", Model: "local-gemma"}
	makeReq := func() *model.LLMRequest {
		return &model.LLMRequest{
			Model: "local-gemma",
			Contents: []*genai.Content{
				genai.NewContentFromText("inspect", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{
					{Text: "check file", Thought: true, ThoughtSignature: tagState(localOrigin, nil)},
					{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "read_file", Args: map[string]any{}}},
				}},
				{Role: genai.RoleUser, Parts: []*genai.Part{{
					FunctionResponse: &genai.FunctionResponse{ID: "call_1", Name: "read_file", Response: map[string]any{"output": "ok"}},
				}}},
			},
		}
	}

	for _, status := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ctx := context.Background()
			var (
				mu     sync.Mutex
				bodies []map[string]any
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				var doc map[string]any
				require.NoError(t, json.Unmarshal(b, &doc))
				mu.Lock()
				bodies = append(bodies, doc)
				mu.Unlock()

				w.Header().Set("Content-Type", "application/json")
				if hasReasoningItem(doc) {
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"error":{"message":"unsupported item type: reasoning"}}`))
					return
				}
				_, _ = w.Write([]byte(okOpenAIResponsesBody))
			}))
			t.Cleanup(srv.Close)

			baseURL := srv.URL + "/v1"
			t.Cleanup(func() { reasoningUnsupported.Delete(baseURL) })

			m, err := NewModel(ctx, newLocalOpenAIConfig(baseURL, "local-gemma"), "")
			require.NoError(t, err)

			// First call: sends reasoning (rejected), retries without reasoning (200), caches refusal.
			_, err = runLLMRequest(t, ctx, m, makeReq())
			require.NoError(t, err)

			mu.Lock()
			require.Len(t, bodies, 2)
			assert.True(t, hasReasoningItem(bodies[0]))
			assert.False(t, hasReasoningItem(bodies[1]))
			mu.Unlock()

			// Second call: cached refusal skips reasoning injection completely (1 request only).
			_, err = runLLMRequest(t, ctx, m, makeReq())
			require.NoError(t, err)

			mu.Lock()
			require.Len(t, bodies, 3)
			assert.False(t, hasReasoningItem(bodies[2]))
			mu.Unlock()
		})
	}
}

func TestOpenAIReasoning_UnrelatedBadRequestDoesNotPoisonCache(t *testing.T) {
	ctx := context.Background()
	localOrigin := Origin{API: "openai", Provider: "openai", Model: "local-gemma"}
	makeReq := func() *model.LLMRequest {
		return &model.LLMRequest{
			Model: "local-gemma",
			Contents: []*genai.Content{
				genai.NewContentFromText("inspect", genai.RoleUser),
				{Role: genai.RoleModel, Parts: []*genai.Part{
					{Text: "check file", Thought: true, ThoughtSignature: tagState(localOrigin, nil)},
					{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: "read_file", Args: map[string]any{}}},
				}},
				{Role: genai.RoleUser, Parts: []*genai.Part{{
					FunctionResponse: &genai.FunctionResponse{ID: "call_1", Name: "read_file", Response: map[string]any{"output": "ok"}},
				}}},
			},
		}
	}

	var (
		mu       sync.Mutex
		failAll  = true
		received []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var doc map[string]any
		require.NoError(t, json.Unmarshal(b, &doc))
		mu.Lock()
		received = append(received, doc)
		shouldFail := failAll
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if shouldFail {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"context length exceeded"}}`))
			return
		}
		_, _ = w.Write([]byte(okOpenAIResponsesBody))
	}))
	t.Cleanup(srv.Close)

	baseURL := srv.URL + "/v1"
	t.Cleanup(func() { reasoningUnsupported.Delete(baseURL) })

	m, err := NewModel(ctx, newLocalOpenAIConfig(baseURL, "local-gemma"), "")
	require.NoError(t, err)

	// Call 1: both initial and fallback requests fail with 400 -> error propagates, URL NOT cached.
	_, err = runLLMRequest(t, ctx, m, makeReq())
	require.Error(t, err)

	mu.Lock()
	require.Len(t, received, 2)
	assert.True(t, hasReasoningItem(received[0]))
	assert.False(t, hasReasoningItem(received[1]))
	failAll = false
	mu.Unlock()

	// Call 2: after transient error clears, server still receives reasoning in 1 request.
	_, err = runLLMRequest(t, ctx, m, makeReq())
	require.NoError(t, err)

	mu.Lock()
	require.Len(t, received, 3)
	assert.True(t, hasReasoningItem(received[2]))
	mu.Unlock()
}
