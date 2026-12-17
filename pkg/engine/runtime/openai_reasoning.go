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
	"strings"
	"sync"

	"github.com/openai/openai-go/v3/option"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// ADK's OpenAI Responses adapter drops thought parts on replay because the
// hosted OpenAI API only accepts reasoning items referencing a stored response
// ID. Local OpenAI-compatible servers (llama.cpp / llama-swap) accept inline
// reasoning items on /responses and render them back into the active turn's
// thinking channel (e.g. Gemma 4's <|channel>thought), preserving interleaved
// thinking and KV prefix caching across tool loops (spec_056 CA-20).

type localReasoningKey struct{}

// localReasoningState carries the active turn's own thoughts (keyed by the
// first tool call ID they precede) across the ADK OpenAI adapter into
// openAIReasoningMiddleware.
type localReasoningState struct {
	baseURL  string
	thoughts map[string]string
}

// reasoningUnsupported records local base URLs that refused inline reasoning
// items (400/422) and succeeded when retried without them, avoiding repeated
// retries against servers such as older Ollama builds.
var reasoningUnsupported sync.Map

func reasoningRefused(baseURL string) bool {
	_, refused := reasoningUnsupported.Load(baseURL)
	return refused
}

// withLocalReasoning captures the active turn's thought parts (after the last
// non-tool user message) so openAIReasoningMiddleware can replay them ahead of
// their function_call items to a local OpenAI-compatible server. Foreign-origin
// thoughts were already stripped upstream by adaptRequestWithPrune (CA-20).
func withLocalReasoning(ctx context.Context, baseURL string, req *model.LLMRequest) context.Context {
	if req == nil || !localBaseURL(baseURL) || reasoningRefused(baseURL) {
		return ctx
	}
	thoughts := collectActiveTurnThoughts(req.Contents)
	if len(thoughts) == 0 {
		return ctx
	}
	return context.WithValue(ctx, localReasoningKey{}, localReasoningState{
		baseURL:  baseURL,
		thoughts: thoughts,
	})
}

// collectActiveTurnThoughts returns a map from FunctionCall.ID to the joined
// thought text that preceded that call within the active user turn.
func collectActiveTurnThoughts(contents []*genai.Content) map[string]string {
	lastUserIdx := -1
	for i := len(contents) - 1; i >= 0; i-- {
		c := contents[i]
		if c == nil || (c.Role != "" && c.Role != string(genai.RoleUser)) {
			continue
		}
		if hasNonToolResponsePart(c) {
			lastUserIdx = i
			break
		}
	}
	var thoughts map[string]string
	for i := lastUserIdx + 1; i < len(contents); i++ {
		c := contents[i]
		if c == nil || c.Role != string(genai.RoleModel) {
			continue
		}
		var pending []string
		for _, p := range c.Parts {
			switch {
			case p == nil:
			case p.Thought:
				if t := strings.TrimSpace(p.Text); t != "" {
					pending = append(pending, t)
				}
			case p.FunctionCall != nil && p.FunctionCall.ID != "" && len(pending) > 0:
				if thoughts == nil {
					thoughts = map[string]string{}
				}
				thoughts[p.FunctionCall.ID] = strings.Join(pending, "\n")
				pending = nil
			}
		}
	}
	return thoughts
}

func hasNonToolResponsePart(c *genai.Content) bool {
	for _, p := range c.Parts {
		if p != nil && p.FunctionResponse == nil {
			return true
		}
	}
	return false
}

// openAIReasoningMiddleware injects active-turn reasoning items before their
// corresponding function_call items on local /responses POST requests. If the
// server rejects the rewritten request with 400/422 and succeeds on a retry
// with the original body, the base URL is remembered so later turns skip
// injection.
func openAIReasoningMiddleware(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	state, ok := req.Context().Value(localReasoningKey{}).(localReasoningState)
	if !ok || len(state.thoughts) == 0 || req.Body == nil || req.Body == http.NoBody ||
		req.Method != http.MethodPost || !strings.HasSuffix(strings.TrimSuffix(req.URL.Path, "/"), "/responses") ||
		reasoningRefused(state.baseURL) {
		return next(req)
	}
	origBody, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	rewritten, changed := injectReasoningItems(origBody, state.thoughts)
	if !changed {
		setBody(req, origBody)
		return next(req)
	}
	setBody(req, rewritten)
	resp, err := next(req)
	if err != nil || resp == nil || (resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity) {
		return resp, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	setBody(req, origBody)
	retryResp, retryErr := next(req)
	if retryErr == nil && retryResp != nil && retryResp.StatusCode < http.StatusBadRequest {
		reasoningUnsupported.Store(state.baseURL, true)
	}
	return retryResp, retryErr
}

type reasoningItem struct {
	Type    string             `json:"type"`
	Summary []struct{}         `json:"summary"`
	Content []reasoningContent `json:"content"`
}

type reasoningContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// injectReasoningItems inserts an inline Responses API reasoning item before
// each matching function_call item in body's "input" array, leaving all other
// JSON fields untouched.
func injectReasoningItems(body []byte, thoughts map[string]string) ([]byte, bool) {
	var doc map[string]json.RawMessage
	var items []json.RawMessage
	if json.Unmarshal(body, &doc) != nil || json.Unmarshal(doc["input"], &items) != nil {
		return body, false
	}
	out := make([]json.RawMessage, 0, len(items)+len(thoughts))
	used := make(map[string]bool, len(thoughts))
	for _, raw := range items {
		var hdr struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
		}
		if json.Unmarshal(raw, &hdr) == nil && hdr.Type == "function_call" && hdr.CallID != "" && !used[hdr.CallID] {
			if text, found := thoughts[hdr.CallID]; found {
				item, _ := json.Marshal(reasoningItem{
					Type:    "reasoning",
					Summary: []struct{}{},
					Content: []reasoningContent{{Type: "reasoning_text", Text: text}},
				})
				out = append(out, item)
				used[hdr.CallID] = true
			}
		}
		out = append(out, raw)
	}
	if len(used) == 0 {
		return body, false
	}
	doc["input"], _ = json.Marshal(out)
	encoded, _ := json.Marshal(doc)
	return encoded, true
}
