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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/redact"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// The api provider's models (spec_015_models MDL-114, MDL-115, MDL-116;
// .agents/specs/004 ENG-07): what the gateway lists at models_path, asked as
// its model requests are signed, or what another server lists at a URL, asked
// with models_headers. Non-standard responses are parsed via user-configured
// JSON paths (models_values_path, models_id_path, models_display_name_path)
// or, when no JSON paths are set and a working LLM is configured, transformed
// by that LLM into model IDs and display names.

// maxModelList is how much of the gateway's list is read.
const maxModelList = 4 << 20

// maxTransformInput bounds how much of a raw non-standard model list response
// is sent to an LLM for transformation (MDL-116, ENG-07).
const maxTransformInput = 32 * 1024

// errModelList is a list the gateway answered with an error.
var errModelList = errors.New("the gateway's model list")

// discoveryTransformModel builds an available LLM to transform a non-standard
// model discovery response into the expected format; a package variable so
// tests can substitute a MockLLM (MDL-116, ENG-07).
var discoveryTransformModel = defaultDiscoveryTransformModel

// listAPIModels is the models the gateway lists, else (models_path =
// "none", or when it can't be read, with the error) the configured ones.
func listAPIModels(ctx context.Context, cfg *config.Config, pol retryPolicy) ([]ListedModel, error) {
	c := cfg.LLM.API
	if _, ok := c.ModelsList(); !ok {
		return configuredAPIModels(c), nil
	}
	models, err := fetchAPIModels(ctx, cfg, pol)
	if err != nil {
		return configuredAPIModels(c), err
	}
	return models, nil
}

// configuredAPIModels are [llm.api] model and models, then the models
// [llm.api.apis] names (the desktop form's rows), sorted.
func configuredAPIModels(c config.APIConfig) []ListedModel {
	ids := nonEmpty(c.Model)
	named := make([]string, 0, len(c.APIs))
	for m := range c.APIs {
		if m != "*" {
			named = append(named, m)
		}
	}
	slices.Sort(named)
	for _, m := range slices.Concat(c.Models, named) {
		if !slices.Contains(ids, m) {
			ids = append(ids, m)
		}
	}
	out := make([]ListedModel, len(ids))
	for i, id := range ids {
		out[i] = ListedModel{ID: id}
	}
	return out
}

// fetchAPIModels GETs the list (config's ModelsList), signed with its
// headers and the token (MDL-101, MDL-104, MDL-115), and reads it.
func fetchAPIModels(ctx context.Context, cfg *config.Config, pol retryPolicy) ([]ListedModel, error) {
	c := cfg.LLM.API
	if err := c.Check(); err != nil {
		return nil, err
	}
	list, _ := c.ModelsList()
	p := &apiProvider{cfg: list, format: formatResponses}
	if list.UsesToken() {
		p.tokens = gatewayTokens(list, p.fetchToken) // the gateway's, by its script
	}
	where, err := p.baseURL()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, where, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := p.middleware(req, pol.httpClient().Do)
	if err != nil {
		return nil, apiError(err, nil, false)
	}
	defer discardResponse(res)
	body, err := io.ReadAll(io.LimitReader(res.Body, maxModelList))
	if err != nil {
		return nil, apiError(err, nil, false)
	}
	if res.StatusCode/100 != 2 {
		return nil, apiError(errModelList, &errorReply{res.StatusCode, string(body[:min(len(body), maxErrorBody)])}, false)
	}
	return discoverAPIModels(ctx, cfg, body)
}

// discoverAPIModels parses a 2xx model discovery response body using:
//  1. explicit JSON paths when configured (MDL-116, ENG-07),
//  2. standard OpenAI/Anthropic/Gemini/Ollama/array shapes (MDL-114),
//  3. an available configured LLM to transform non-standard responses (MDL-116, ENG-07).
func discoverAPIModels(ctx context.Context, cfg *config.Config, body []byte) ([]ListedModel, error) {
	c := cfg.LLM.API
	if c.HasModelsMapping() {
		return parseModelListWithPaths(body, c.ModelsValuesPath, c.ModelsIDPath, c.ModelsDisplayNamePath)
	}
	models, recognized, err := parseStandardModelList(body)
	if err == nil && len(models) > 0 {
		return models, nil
	}
	if recognized {
		return nil, err
	}
	if llm, _ := discoveryTransformModel(ctx, cfg); llm != nil {
		transformed, terr := transformModelListWithLLM(ctx, llm, body)
		if terr == nil && len(transformed) > 0 {
			return transformed, nil
		}
		if terr != nil {
			return nil, fmt.Errorf("%w (LLM transform fallback failed: %v; configure models_values_path and models_id_path, or set models_path = \"none\")", err, terr)
		}
	}
	return nil, err
}

// listedModel is one model in a list: OpenAI's and Anthropic's id,
// Gemini's name (models/…), or another server's model.
type listedModel struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Model            string   `json:"model"`
	DisplayName      string   `json:"display_name"`
	DisplayNameCamel string   `json:"displayName"`
	Methods          []string `json:"supportedGenerationMethods"`
}

// UnmarshalJSON reads a model given as its name alone, too.
func (m *listedModel) UnmarshalJSON(b []byte) error {
	if json.Unmarshal(b, &m.ID) == nil {
		return nil
	}
	type plain listedModel
	return json.Unmarshal(b, (*plain)(m))
}

func normalizeStandardModelID(raw string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "publishers/google/"), "models/"))
}

// parseStandardModelList reads a list of models in the shapes servers give it:
// {"data": [...]} (OpenAI's, Anthropic's and their compatible servers'),
// {"models": [...]} (Gemini's, Ollama's), or the list itself. A Gemini
// model that can't generateContent is left out. recognized is true when the
// response matched a standard container shape (even if empty).
func parseStandardModelList(body []byte) (models []ListedModel, recognized bool, err error) {
	var rawObj map[string]json.RawMessage
	var rawArr []json.RawMessage
	var list []listedModel
	hasStandardContainer := false

	switch {
	case json.Unmarshal(body, &rawObj) == nil && rawObj != nil:
		for _, key := range []string{"data", "models"} {
			val, ok := rawObj[key]
			if !ok {
				continue
			}
			var entries []listedModel
			if json.Unmarshal(val, &entries) == nil && entries != nil {
				hasStandardContainer = true
				list = append(list, entries...)
			}
		}
		if !hasStandardContainer {
			return nil, false, errors.New("[llm.api] the gateway's model list isn't in a recognized format: configure models_values_path and models_id_path, or set models_path = \"none\"")
		}
	case json.Unmarshal(body, &rawArr) == nil && rawArr != nil:
		hasStandardContainer = true
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, false, errors.New("[llm.api] the gateway's model list isn't in a recognized format: configure models_values_path and models_id_path, or set models_path = \"none\"")
		}
	default:
		return nil, false, errors.New("[llm.api] the gateway's model list isn't JSON: set models_path, or none")
	}

	if len(list) == 0 {
		return nil, true, errors.New("[llm.api] the gateway lists no models: set models_path, or none")
	}

	seen := map[string]bool{}
	sawStandardEntry := false
	for _, m := range list {
		if len(m.Methods) > 0 {
			sawStandardEntry = true
			if !slices.Contains(m.Methods, "generateContent") {
				continue
			}
		}
		rawID := cmp.Or(m.ID, m.Model, m.Name)
		if rawID != "" {
			sawStandardEntry = true
		}
		id := normalizeStandardModelID(rawID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		display := strings.TrimSpace(cmp.Or(m.DisplayName, m.DisplayNameCamel))
		if display == id {
			display = ""
		}
		models = append(models, ListedModel{ID: id, DisplayName: display})
	}
	if len(models) == 0 {
		if sawStandardEntry {
			return nil, true, errors.New("[llm.api] the gateway lists no models: set models_path, or none")
		}
		return nil, false, errors.New("[llm.api] the gateway's model list isn't in a recognized format: configure models_values_path and models_id_path, or set models_path = \"none\"")
	}
	return models, true, nil
}

// parseModelListWithPaths extracts models from a JSON discovery response using
// user-configured JSON paths for the entries array, model ID, and optional
// display name (MDL-116, ENG-07).
func parseModelListWithPaths(body []byte, valuesPath, idPath, displayNamePath string) ([]ListedModel, error) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, errors.New("[llm.api] the gateway's model list isn't JSON: set models_path, or none")
	}
	vp, err := config.ParseJSONPath(valuesPath)
	if err != nil {
		return nil, fmt.Errorf("[llm.api] models_values_path: %w", err)
	}
	ip, err := config.ParseJSONPath(idPath)
	if err != nil {
		return nil, fmt.Errorf("[llm.api] models_id_path: %w", err)
	}
	dp, err := config.ParseJSONPath(displayNamePath)
	if err != nil {
		return nil, fmt.Errorf("[llm.api] models_display_name_path: %w", err)
	}

	var entries []any
	if strings.TrimSpace(valuesPath) != "" {
		for _, v := range vp.Eval(root) {
			if arr, ok := v.([]any); ok {
				entries = append(entries, arr...)
			} else if v != nil {
				entries = append(entries, v)
			}
		}
	} else {
		switch typed := root.(type) {
		case []any:
			entries = typed
		case map[string]any:
			for _, key := range []string{"data", "models"} {
				if arr, ok := typed[key].([]any); ok {
					entries = append(entries, arr...)
				}
			}
		}
	}

	hasIDPath := strings.TrimSpace(idPath) != ""
	hasDisplayPath := strings.TrimSpace(displayNamePath) != ""
	seen := map[string]bool{}
	var out []ListedModel
	for _, entry := range entries {
		var id string
		if hasIDPath {
			id = firstJSONString(ip.Eval(entry))
		} else {
			id = standardEntryID(entry)
		}
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true

		var display string
		if hasDisplayPath {
			display = firstJSONString(dp.Eval(entry))
		} else if m, ok := entry.(map[string]any); ok {
			display = cmp.Or(jsonValueString(m["display_name"]), jsonValueString(m["displayName"]))
		}
		display = strings.TrimSpace(display)
		if display == id {
			display = ""
		}
		out = append(out, ListedModel{ID: id, DisplayName: display})
	}
	if len(out) == 0 {
		return nil, errors.New("[llm.api] the gateway's model list matched no models at the configured JSON paths: check models_values_path and models_id_path, or set models_path = \"none\"")
	}
	return out, nil
}

func firstJSONString(vals []any) string {
	for _, v := range vals {
		if s := jsonValueString(v); s != "" {
			return s
		}
	}
	return ""
}

func jsonValueString(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func standardEntryID(entry any) string {
	if s, ok := entry.(string); ok {
		return normalizeStandardModelID(s)
	}
	m, ok := entry.(map[string]any)
	if !ok {
		return ""
	}
	if rawMethods, exists := m["supportedGenerationMethods"].([]any); exists && len(rawMethods) > 0 {
		okGen := false
		for _, rm := range rawMethods {
			if s, ok := rm.(string); ok && s == "generateContent" {
				okGen = true
				break
			}
		}
		if !okGen {
			return ""
		}
	}
	raw := cmp.Or(jsonValueString(m["id"]), jsonValueString(m["model"]), jsonValueString(m["name"]))
	return normalizeStandardModelID(raw)
}

const modelTransformSystemPrompt = `You extract AI/LLM model entries from an API response.
Return ONLY valid JSON with no markdown code fences and no commentary, in this exact shape:
{"models":[{"id":"<model_id>","display_name":"<optional_display_name>"}]}
Rules:
- "id" must be the exact model identifier used in API requests.
- Include "display_name" only when a separate human-readable display name is present in the response; otherwise omit it or leave it empty.
- Preserve every distinct model present in the response.
- If no models can be identified, return {"models":[]}.`

// truncateForTransform redacts remembered secrets and bounds rawBody to
// maxTransformInput bytes on a valid UTF-8 boundary (MDL-116, ENG-07).
func truncateForTransform(rawBody []byte, limit int) string {
	safe := redact.Mask(string(rawBody))
	if limit <= 0 || len(safe) <= limit {
		return safe
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(safe[cut]) {
		cut--
	}
	return safe[:cut] + "\n... (truncated)"
}

// transformModelListWithLLM sends a safely bounded, redacted copy of a
// non-standard discovery response to llm and parses the extracted model list
// (MDL-116, ENG-07).
func transformModelListWithLLM(ctx context.Context, llm model.LLM, rawBody []byte) ([]ListedModel, error) {
	payload := truncateForTransform(rawBody, maxTransformInput)
	req := &model.LLMRequest{
		Model: llm.Name(),
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText(modelTransformSystemPrompt, genai.RoleUser),
			Temperature:       genai.Ptr[float32](0),
		},
		Contents: []*genai.Content{
			genai.NewContentFromText("Extract the models from this API response:\n\n"+payload, genai.RoleUser),
		},
	}
	var text strings.Builder
	for resp, err := range llm.GenerateContent(ctx, req, false) {
		if err != nil {
			return nil, err
		}
		if resp == nil || resp.Content == nil || resp.Partial {
			continue
		}
		for _, part := range resp.Content.Parts {
			if part != nil && !part.Thought && part.Text != "" {
				text.WriteString(part.Text)
			}
		}
	}
	return parseLLMTransformedModels(text.String())
}

// parseLLMTransformedModels extracts model IDs and optional display names from
// an LLM's JSON response (tolerating optional markdown fences or brief framing).
func parseLLMTransformedModels(raw string) ([]ListedModel, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty LLM response")
	}
	// Strip optional fenced code block.
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	// Extract the outermost JSON object or array if surrounded by prose.
	if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
		objIdx, arrIdx := strings.IndexByte(s, '{'), strings.IndexByte(s, '[')
		switch {
		case objIdx >= 0 && (arrIdx < 0 || objIdx < arrIdx):
			if end := strings.LastIndexByte(s, '}'); end > objIdx {
				s = s[objIdx : end+1]
			}
		case arrIdx >= 0:
			if end := strings.LastIndexByte(s, ']'); end > arrIdx {
				s = s[arrIdx : end+1]
			}
		}
	}

	type llmEntry struct {
		ID               string `json:"id"`
		Model            string `json:"model"`
		Name             string `json:"name"`
		DisplayName      string `json:"display_name"`
		DisplayNameCamel string `json:"displayName"`
		Label            string `json:"label"`
	}
	parseEntries := func(entries []llmEntry) []ListedModel {
		seen := map[string]bool{}
		var out []ListedModel
		for _, e := range entries {
			id := strings.TrimSpace(cmp.Or(e.ID, e.Model, e.Name))
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			display := strings.TrimSpace(cmp.Or(e.DisplayName, e.DisplayNameCamel, e.Label))
			if display == id {
				display = ""
			}
			out = append(out, ListedModel{ID: id, DisplayName: display})
		}
		return out
	}

	var doc struct {
		Models []llmEntry `json:"models"`
		Data   []llmEntry `json:"data"`
	}
	if err := json.Unmarshal([]byte(s), &doc); err == nil {
		if out := parseEntries(append(doc.Models, doc.Data...)); len(out) > 0 {
			return out, nil
		}
	}
	var arr []llmEntry
	if err := json.Unmarshal([]byte(s), &arr); err == nil {
		if out := parseEntries(arr); len(out) > 0 {
			return out, nil
		}
	}
	var names []string
	if err := json.Unmarshal([]byte(s), &names); err == nil {
		seen := map[string]bool{}
		var out []ListedModel
		for _, n := range names {
			n = strings.TrimSpace(n)
			if n != "" && !seen[n] {
				seen[n] = true
				out = append(out, ListedModel{ID: n})
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	return nil, errors.New("LLM response contained no recognizable models")
}

// defaultDiscoveryTransformModel selects an available configured LLM from cfg
// to transform non-standard custom API model discovery responses (MDL-116,
// ENG-07). It prefers the active default provider if ready, then other
// configured providers, avoiding ambient host credentials during unit tests
// and avoiding recursive ListModels calls.
func defaultDiscoveryTransformModel(ctx context.Context, cfg *config.Config) (model.LLM, error) {
	if cfg == nil {
		return nil, nil
	}
	for _, ref := range discoveryModelCandidates(cfg) {
		m, err := NewModelRef(ctx, cfg, ref)
		if err == nil && m != nil {
			return m, nil
		}
	}
	return nil, nil
}

// discoveryModelCandidates returns buildable model references in preference
// order for transforming non-standard model discovery responses.
func discoveryModelCandidates(cfg *config.Config) []string {
	var out []string
	seen := map[string]bool{}
	add := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref != "" && !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}

	dp := defaultProvider(cfg)
	if dp != "" && providerReadyForTransform(cfg, dp) {
		if ref := modelRefForProvider(cfg, dp, true); ref != "" {
			add(ref)
		}
	}

	for _, p := range []string{"enterprise", "gemini", "anthropic", "openai", "bedrock", "azure", "ollama", "api"} {
		if !providerReadyForTransform(cfg, p) {
			continue
		}
		if p == "api" && dp != "api" {
			continue
		}
		if ref := modelRefForProvider(cfg, p, false); ref != "" {
			add(ref)
		}
	}
	return out
}

func providerReadyForTransform(cfg *config.Config, provider string) bool {
	inTest := testing.Testing()
	switch provider {
	case "enterprise":
		return cfg.Enterprise.URL != ""
	case "gemini":
		g := cfg.LLM.Gemini
		if g.APIKey != "" || g.APIKeyCommand != "" || g.UsesADC() {
			return true
		}
		if !inTest && (config.ADCFile() != "" || os.Getenv("GEMINI_API_KEY") != "" || os.Getenv("GOOGLE_API_KEY") != "") {
			return true
		}
		return false
	case "anthropic", "vertex-anthropic":
		a := cfg.LLM.Anthropic
		return a.APIKey != "" || a.APIKeyCommand != "" || a.UsesOAuth() || a.UsesADC()
	case "openai":
		return cfg.LLM.OpenAI.APIKey != "" || cfg.LLM.OpenAI.APIKeyCommand != ""
	case "bedrock":
		return cfg.LLM.Bedrock.Model != ""
	case "azure":
		return cfg.LLM.Azure.Model != "" && (cfg.LLM.Azure.Resource != "" || cfg.LLM.Azure.BaseURL != "" || cfg.LLM.Azure.AnthropicBaseURL != "")
	case "ollama":
		// Require an explicit model so ollamaAuto never calls ListModels recursively.
		return cmp.Or(cfg.LLM.Ollama.Model, cfg.LLM.OpenAI.Model) != "" && (strings.EqualFold(cfg.LLM.Provider, "ollama") || cfg.LLM.Ollama.BaseURL != "")
	case "api":
		return cfg.LLM.API.Model != "" && cfg.LLM.API.Check() == nil
	default:
		return false
	}
}

func modelRefForProvider(cfg *config.Config, provider string, useDefault bool) string {
	if useDefault {
		if m := strings.TrimSpace(cfg.ModelName()); m != "" {
			p, name := ParseModelRef(m, provider)
			if name != "" {
				return p + "/" + name
			}
		}
	}
	switch provider {
	case "enterprise":
		return "enterprise/default"
	case "gemini":
		return "gemini/" + cmp.Or(cfg.LLM.Gemini.Model, "gemini-4-argon")
	case "anthropic":
		return "anthropic/" + cmp.Or(cfg.LLM.Anthropic.Model, "claude-opus-5")
	case "vertex-anthropic":
		return "vertex-anthropic/" + cmp.Or(cfg.LLM.Anthropic.Model, "claude-opus-5")
	case "openai":
		return "openai/" + cmp.Or(cfg.LLM.OpenAI.Model, config.DefaultOpenAIModel)
	case "bedrock":
		if cfg.LLM.Bedrock.Model != "" {
			return "bedrock/" + cfg.LLM.Bedrock.Model
		}
	case "azure":
		if cfg.LLM.Azure.Model != "" {
			return "azure/" + cfg.LLM.Azure.Model
		}
	case "ollama":
		if m := cmp.Or(cfg.LLM.Ollama.Model, cfg.LLM.OpenAI.Model); m != "" {
			return "ollama/" + m
		}
	case "api":
		if cfg.LLM.API.Model != "" {
			return "api/" + cfg.LLM.API.Model
		}
	}
	return ""
}
