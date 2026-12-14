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
	"fmt"
	"strings"
)

// The api provider (spec_015_models §3.4): a gateway that passes each
// model's requests on in the API it speaks (OpenAI's Responses or Chat
// Completions, Anthropic's Messages, Gemini's own or Vertex AI's), signed
// with its own headers, which may carry a short-lived token printed by a
// script.

// TokenPlaceholder, in an [llm.api] header's value or in its base URL's
// path or query, stands for the token script's output.
const TokenPlaceholder = "{{TOKEN_SCRIPT}}"

// The languages a token script can be written in.
const (
	ScriptShell      = "shell"
	ScriptPython     = "python"
	ScriptTypeScript = "typescript"
)

// TokenScriptLanguages are the languages a token script can be written in.
var TokenScriptLanguages = []string{ScriptShell, ScriptPython, ScriptTypeScript}

// The APIs a model behind the gateway can speak (spec_015_models
// MDL-112), as [llm.api.apis] names them.
const (
	// GatewayResponses is OpenAI's Responses API.
	GatewayResponses = "responses"
	// GatewayChatCompletions is OpenAI's Chat Completions API, which
	// OpenAI-compatible servers speak.
	GatewayChatCompletions = "chat_completions"
	// GatewayMessages is Anthropic's Messages API, streamed: Claude's, and
	// Anthropic-compatible servers'.
	GatewayMessages = "messages"
	// GatewayGemini is the Gemini API's generateContent.
	GatewayGemini = "gemini"
	// GatewayVertex is Vertex AI's generateContent for Google's models.
	GatewayVertex = "vertex"
)

// GatewayAPIs are the APIs a model behind the gateway can speak.
var GatewayAPIs = []string{GatewayResponses, GatewayChatCompletions, GatewayMessages, GatewayGemini, GatewayVertex}

// DefaultGatewayPaths are where each API's model requests go under
// base_url when [llm.api.paths] doesn't say (MDL-113). Claude's go where
// the others' do, as gateways that route by the request's model take them;
// {model} is the model's name and {method} Google's (generateContent, or
// streamGenerateContent); a path may use them, or not.
var DefaultGatewayPaths = map[string]string{
	GatewayResponses:       "/responses",
	GatewayChatCompletions: "/chat/completions",
	GatewayMessages:        "/responses",
	GatewayGemini:          "/models/{model}:{method}",
	GatewayVertex:          "/publishers/google/models/{model}:{method}",
}

// DefaultModelsPath is where the gateway lists its models (MDL-114).
const DefaultModelsPath = "/models"

// APIConfig holds settings for the api provider: a gateway whose models
// each speak one of GatewayAPIs, signed with the headers given here.
type APIConfig struct {
	// BaseURL is the gateway's address; a model's requests go to the path
	// for its API under it (Paths). {{TOKEN_SCRIPT}} may appear in its
	// path or query, never its host.
	BaseURL string `toml:"base_url"`
	// Model is the model to use.
	Model string `toml:"model"`
	// Models are the models the menus list for it (spec_061_models
	// MOD-42); none: every model the gateway lists.
	Models []string `toml:"models"`
	// ModelsPath is where, under BaseURL, the gateway lists its models
	// (GET; default DefaultModelsPath), or the http or https URL of
	// another server that lists them (MDL-115); "none": nothing does, and
	// the menus list Model and Models.
	ModelsPath string `toml:"models_path"`
	// ModelsHeaders sign the model list's request in place of Headers
	// (MDL-115), {{TOKEN_SCRIPT}} as in them. A list on another server
	// than BaseURL's is sent these alone, never Headers.
	ModelsHeaders map[string]string `toml:"models_headers"`
	// ModelsValuesPath is an optional JSON path to the array of model entries
	// in the model discovery response (e.g. "data", "result.models", or "$"
	// for a root array; MDL-116, ENG-07).
	ModelsValuesPath string `toml:"models_values_path"`
	// ModelsIDPath is an optional JSON path within each model entry to the
	// model's actual ID / name (e.g. "id", "name", or "model.id"; MDL-116,
	// ENG-07).
	ModelsIDPath string `toml:"models_id_path"`
	// ModelsDisplayNamePath is an optional JSON path within each model entry
	// to the model's human-readable display name (e.g. "display_name" or
	// "label"; MDL-116, ENG-07).
	ModelsDisplayNamePath string `toml:"models_display_name_path"`
	// APIs is the API each model speaks, by name; "*" is every other
	// model's. A model in neither is guessed from its name (APIOf).
	APIs map[string]string `toml:"apis"`
	// Paths are where each API's requests go under BaseURL, by API, in
	// place of DefaultGatewayPaths.
	Paths map[string]string `toml:"paths"`
	// Headers are set on every request, by name (at least one);
	// {{TOKEN_SCRIPT}} in a value is replaced by the token script's output.
	Headers map[string]string `toml:"headers"`
	// TokenScript prints the token {{TOKEN_SCRIPT}} stands for, on one
	// line. It runs on the service's machine when a session first needs a
	// token and again when the gateway rejects it.
	TokenScript string `toml:"token_script"`
	// TokenScriptLanguage is the script's language: shell (/bin/sh, the
	// default), python (python3) or typescript (node 22.6 or later).
	TokenScriptLanguage string `toml:"token_script_language"`
}

// NoModelsList is ModelsPath for a gateway that doesn't list its models.
const NoModelsList = "none"

// Language is the token script's language: shell when unset.
func (a APIConfig) Language() string { return cmp.Or(a.TokenScriptLanguage, ScriptShell) }

// UsesToken reports whether a header, the base URL or the model list's
// URL or headers use TokenPlaceholder.
func (a APIConfig) UsesToken() bool {
	if strings.Contains(a.BaseURL, TokenPlaceholder) || strings.Contains(a.ModelsPath, TokenPlaceholder) {
		return true
	}
	for _, v := range a.Headers {
		if strings.Contains(v, TokenPlaceholder) {
			return true
		}
	}
	for _, v := range a.ModelsHeaders {
		if strings.Contains(v, TokenPlaceholder) {
			return true
		}
	}
	return false
}

// APIHeaderInfo is one of the api provider's headers, as Describe
// reports it.
type APIHeaderInfo struct {
	Name string
	// Value is given only when it uses TokenPlaceholder (as UsesToken
	// checks, anywhere in it: "Bearer {{TOKEN_SCRIPT}}"), the token then
	// being the script's; a header can hold a credential, so other values
	// never leave the settings file.
	Value    string
	HasValue bool
}

// APIProviderInfo is the api provider's settings as one scope sets them,
// header values withheld (CFG-44).
type APIProviderInfo struct {
	BaseURL               string
	TokenScript           string
	TokenScriptLanguage   string
	Headers               []APIHeaderInfo // sorted by name
	ModelsPath            string
	ModelsHeaders         []APIHeaderInfo   // sorted by name (MDL-115)
	ModelsValuesPath      string            // JSON path to model list entries (MDL-116)
	ModelsIDPath          string            // JSON path to model ID (MDL-116)
	ModelsDisplayNamePath string            // JSON path to model display name (MDL-116)
	APIs                  map[string]string // model → API (MDL-112)
	Paths                 map[string]string // API → path (MDL-113)
}

// describeAPI is the api provider's settings in a scope's file.
func describeAPI(raw map[string]any) APIProviderInfo {
	info := APIProviderInfo{
		BaseURL:               str(lookup(raw, "llm", "api", "base_url")),
		TokenScript:           str(lookup(raw, "llm", "api", "token_script")),
		TokenScriptLanguage:   str(lookup(raw, "llm", "api", "token_script_language")),
		ModelsPath:            str(lookup(raw, "llm", "api", "models_path")),
		ModelsValuesPath:      str(lookup(raw, "llm", "api", "models_values_path")),
		ModelsIDPath:          str(lookup(raw, "llm", "api", "models_id_path")),
		ModelsDisplayNamePath: str(lookup(raw, "llm", "api", "models_display_name_path")),
		APIs:                  fileTable(raw, "apis"),
		Paths:                 fileTable(raw, "paths"),
	}
	info.Headers = headerInfos(fileHeaders(raw))
	info.ModelsHeaders = headerInfos(fileTable(raw, "models_headers"))
	return info
}

// headerInfos are headers as Describe reports them, by name, values
// withheld but the token's.
func headerInfos(headers map[string]string) []APIHeaderInfo {
	var out []APIHeaderInfo
	for _, name := range sortedKeys(headers) {
		h := APIHeaderInfo{Name: name, HasValue: headers[name] != ""}
		if strings.Contains(headers[name], TokenPlaceholder) {
			h.Value = headers[name]
		}
		out = append(out, h)
	}
	return out
}

// fileHeaders are the [llm.api.headers] a scope's file sets.
func fileHeaders(raw map[string]any) map[string]string { return fileTable(raw, "headers") }

// fileTable is the [llm.api.<name>] table a scope's file sets, nil when
// it sets none.
func fileTable(raw map[string]any, name string) map[string]string {
	table, _ := lookup(raw, "llm", "api", name).(map[string]any)
	if len(table) == 0 {
		return nil
	}
	out := make(map[string]string, len(table))
	for k, v := range table {
		out[k] = str(v)
	}
	return out
}

// APIHeader is a header the provider form saves; Value "" keeps the value
// the scope's file has for it.
type APIHeader struct {
	Name  string
	Value string
}

// APIProviderSettings are the api provider's settings the form saves
// with SetProvider (CFG-45b).
type APIProviderSettings struct {
	BaseURL             string
	Headers             []APIHeader
	TokenScript         string
	TokenScriptLanguage string
	// ModelsPath, APIs and Paths replace the file's: an API or path left
	// out is removed (MDL-114–114).
	ModelsPath string
	APIs       map[string]string
	Paths      map[string]string
	// ModelsHeaders sign the model list in place of Headers (MDL-115),
	// saved as Headers are.
	ModelsHeaders []APIHeader
	// ModelsValuesPath, ModelsIDPath and ModelsDisplayNamePath map custom
	// JSON discovery responses to model entries (MDL-116, ENG-07).
	ModelsValuesPath      string
	ModelsIDPath          string
	ModelsDisplayNamePath string
}

// edits checks the settings s makes of a scope's file (raw) as the model
// would, and returns the edits that write them.
func (s APIProviderSettings) edits(raw map[string]any) ([]settingEdit, error) {
	const table = "llm.api"
	result := APIConfig{
		BaseURL:               strings.TrimSpace(s.BaseURL),
		TokenScript:           strings.TrimSpace(s.TokenScript),
		TokenScriptLanguage:   strings.TrimSpace(s.TokenScriptLanguage),
		Headers:               map[string]string{},
		ModelsPath:            strings.TrimSpace(s.ModelsPath),
		ModelsValuesPath:      strings.TrimSpace(s.ModelsValuesPath),
		ModelsIDPath:          strings.TrimSpace(s.ModelsIDPath),
		ModelsDisplayNamePath: strings.TrimSpace(s.ModelsDisplayNamePath),
		APIs:                  trimmedTable(s.APIs),
		Paths:                 trimmedTable(s.Paths),
	}
	edits := []settingEdit{
		{table, "base_url", result.BaseURL},
		{table, "token_script", result.TokenScript},
		{table, "token_script_language", result.TokenScriptLanguage},
		{table, "models_path", result.ModelsPath},
		{table, "models_values_path", result.ModelsValuesPath},
		{table, "models_id_path", result.ModelsIDPath},
		{table, "models_display_name_path", result.ModelsDisplayNamePath},
	}
	edits = append(edits, tableEdits("llm.api.apis", fileTable(raw, "apis"), result.APIs)...)
	edits = append(edits, tableEdits("llm.api.paths", fileTable(raw, "paths"), result.Paths)...)
	var err error
	var more []settingEdit
	if result.Headers, more, err = headerEdits("headers", fileHeaders(raw), s.Headers); err != nil {
		return nil, err
	}
	edits = append(edits, more...)
	if result.ModelsHeaders, more, err = headerEdits("models_headers", fileTable(raw, "models_headers"), s.ModelsHeaders); err != nil {
		return nil, err
	}
	edits = append(edits, more...)
	if err := result.Check(); err != nil {
		return nil, err
	}
	return edits, nil
}

// headerEdits are the [llm.api.<table>] headers given (a value "" keeps
// stored's) and the edits that write them, removing what stored has
// beyond them.
func headerEdits(table string, stored map[string]string, given []APIHeader) (map[string]string, []settingEdit, error) {
	full := "llm.api." + table
	what := map[string]string{"headers": "header", "models_headers": "models_headers"}[table]
	result := map[string]string{}
	var edits []settingEdit
	for _, h := range given {
		name := strings.TrimSpace(h.Name)
		if _, dup := result[name]; dup {
			return nil, nil, fmt.Errorf("[llm.api] %s %q is given twice", what, name)
		}
		switch {
		case h.Value != "":
			result[name] = h.Value
			edits = append(edits, settingEdit{full, name, h.Value})
		case stored[name] != "":
			result[name] = stored[name] // kept as it is: no edit
		default:
			return nil, nil, fmt.Errorf("[llm.api] %s %q needs a value", what, name)
		}
	}
	for _, name := range sortedKeys(stored) {
		if _, kept := result[name]; !kept {
			edits = append(edits, settingEdit{full, name, ""})
		}
	}
	return result, edits, nil
}

// trimmedTable is t with its keys and values trimmed, and those left
// empty dropped.
func trimmedTable(t map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range t {
		if k, v = strings.TrimSpace(k), strings.TrimSpace(v); k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

// tableEdits write want as table, removing what stored has beyond it.
func tableEdits(table string, stored, want map[string]string) []settingEdit {
	var edits []settingEdit
	for _, k := range sortedKeys(want) {
		if stored[k] != want[k] {
			edits = append(edits, settingEdit{table, k, want[k]})
		}
	}
	for _, k := range sortedKeys(stored) {
		if _, kept := want[k]; !kept {
			edits = append(edits, settingEdit{table, k, ""})
		}
	}
	return edits
}
