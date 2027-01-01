// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/jobspec"
)

// settableValues are the settings the forms change (SetValue); the rest is
// edited as the file itself.
var settableValues = map[string]bool{
	"llm.provider":                true,
	"blitz.default_model":         true,
	"llm.gemini.model":            true,
	"llm.gemini.auth":             true,
	"llm.gemini.project_id":       true,
	"llm.gemini.location":         true,
	"llm.anthropic.model":         true,
	"llm.anthropic.auth":          true,
	"llm.bedrock.auth":            true,
	"llm.azure.auth":              true,
	"llm.anthropic.profile":       true,
	"llm.anthropic.project_id":    true,
	"llm.anthropic.location":      true,
	"llm.anthropic.base_url":      true,
	"llm.openai.model":            true,
	"llm.openai.base_url":         true,
	"llm.antigravity.model":       true,
	"llm.antigravity.path":        true,
	"llm.antigravity.transport":   true,
	"llm.antigravity.socket_path": true,
	"llm.claude_acp.model":        true,
	"llm.claude_acp.path":         true,
	"llm.claude_acp.transport":    true,
	"llm.claude_acp.socket_path":  true,
	"audio.model":                 true,
	"audio.voice":                 true,
	"images.model":                true,
	"images.folder":               true,
	// What /config --save keeps.
	"blitz.default_agent":   true,
	"blitz.agency_level":    true,
	"blitz.permission_mode": true,
	// The workspace dashboard's judge (spec_044_health).
	"health.model":   true,
	"ui.style":       true,
	"ui.personality": true,
	// Settings › Personality's About you (spec_064_personality PER-05).
	"profile.name":     true,
	"profile.gender":   true,
	"profile.pronouns": true,
	"ui.locale":        true,
	"ui.notify":        true,
	"ui.task_alerts":   true,
	"ui.theme":         true,
	"ui.editor":        true,
	"ui.banner":        true,
	// Workspace search, from its panel in the desktop app.
	"search.embedding_model": true,
	"search.enrich_model":    true,
	// Isolated ~/.blitz toolchain paths (Implements: ENV-02).
	"toolchain.tools_dir": true,
	"toolchain.bin_dir":   true,
	// Model tiering overrides (Implements: TIER-01).
	"tiers.lightweight": true,
	"tiers.mid":         true,
	"tiers.frontier":    true,
	// Interactive terminal shell override (Implements: TRM-50a).
	"tools.terminal_shell": true,
}

// typedValues are settings the form sets that aren't strings: by key,
// "bool", "int" (0 or more) or "sources" (a comma-separated list of
// search sources).
var typedValues = map[string]string{
	"search.enabled":            "bool",
	"search.enrich":             "bool",
	"search.enrich_daily_limit": "int",
	"search.include_ignored":    "bool",
	"search.sources":            "sources",
	"search.graph":              "bool",
	"search.graph_max_nodes":    "int",
	// The active providers, and each one's models in the menus
	// (spec_061_models MOD-40, MOD-42).
	"llm.providers":        "providers",
	"llm.gemini.models":    "models",
	"llm.anthropic.models": "models",
	"llm.openai.models":    "models",
	"llm.ollama.models":    "models",
	"llm.api.models":       "models",
	// Settings › Jobs' limits (spec_023_workers WK-63).
	"workers.policy.allow":                "kinds",
	"workers.policy.max_concurrent":       "int",
	"workers.policy.default_max_turns":    "int",
	"workers.policy.max_turns":            "int",
	"workers.policy.default_max_cost_usd": "usd",
	"workers.policy.max_cost_usd":         "usd",
	"workers.policy.default_timeout":      "duration",
	"workers.policy.max_timeout":          "duration",
	// The dashboard's and the reflector's schedules (spec_044_health,
	// spec_048_harness_learning HE-06), and their cost limits.
	"health.schedule":          "schedule",
	"harness.reflect_schedule": "schedule",
	"health.max_cost_usd":      "usd",
	"harness.max_cost_usd":     "usd",
	// When /reflect is suggested (spec_048_harness_learning HE-62).
	"harness.reflect_threshold": "int",
	// Settings › Resources › Browser (spec_050_agent_browser AB-02, spec_008_web WEB-09).
	"browser.show":         "show",
	"browser.open":         "open",
	"web.browser_fallback": "bool",
	// Settings › Personality › Voice (spec_063_voice VOX-04): the person's only.
	"voice.enabled":      "bool",
	"voice.model":        "voicemodel",
	"voice.voice":        "voice",
	"voice.listen":       "listen",
	"voice.summaries":    "summaries",
	"voice.idle_minutes": "idle",
	"voice.noise":        "noise",
	"voice.pause_ms":     "pausems",
	"voice.start_ms":     "startms",
	"voice.buffer_ms":    "bufferms",
	// The cloud engine (VOX-70).
	"voice.engine":        "voiceengine",
	"voice.openai_model":  "realtimemodel",
	"voice.openai_voice":  "realtimevoice",
	"voice.text_model":    "modelref",
	"voice.language":      "voicelocale",
	"voice.hear_model":    "hearname",
	"voice.hear_location": "hearname",
	// Isolated ~/.blitz sandbox toolchain preference (Implements: ENV-02).
	"toolchain.prefer_sandbox": "bool",
	// Model tiering settings (Implements: TIER-01, TIER-12).
	"tiers.enabled":                 "bool",
	"tiers.escalate_after_failures": "int",
	"tiers.escalate_budget_pct":     "pct",
	"tiers.edge_compress":           "bool",
	"tiers.edge_compress_bytes":     "int",
	"tiers.verify_diff":             "bool",
	"tiers.dynamic_effort":          "bool",
}

// WorkerPermissionKinds are the permission kinds a worker may be given
// (workers.policy.allow). The desktop page lists them too (workerForm.ts
// ruleKinds), keeping a kind it doesn't list.
var WorkerPermissionKinds = []string{"shell", "write", "delete", "web", "mcp"}

// SearchSourceNames are the sources workspace search knows.
var SearchSourceNames = []string{"files", "documents", "chats", "notes"}

// hearNames are Speech-to-Text's models' and locations' names.
var hearNames = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

type typedValueParser func(key, value string) (string, any, error)

var typedValueParsers = map[string]typedValueParser{
	"bool":          parseBoolValue,
	"int":           parseNonNegIntValue,
	"usd":           parseUSDValue,
	"duration":      parseDurationValue,
	"schedule":      parseScheduleValue,
	"show":          choiceValueParser(BrowserShows, ", "),
	"open":          choiceValueParser(BrowserOpens, ", "),
	"voicemodel":    parseVoiceModelValue,
	"modelref":      parseModelRefValue,
	"voiceengine":   choiceValueParser(VoiceEngines, " or "),
	"realtimemodel": choiceValueParser(RealtimeModels, " or "),
	"realtimevoice": choiceValueParser(RealtimeVoices, ", "),
	"voicelocale":   parseVoiceLocaleValue,
	"hearname":      parseHearNameValue,
	"voice":         parseGeminiVoiceValue,
	"listen":        choiceValueParser(VoiceListens, " or "),
	"summaries":     choiceValueParser(VoiceSummaries, ", "),
	"noise":         choiceValueParser(VoiceNoises, " or "),
	"pausems":       intRangeValueParser(MinVoicePauseMs, MaxVoicePauseMs, "milliseconds"),
	"startms":       intRangeValueParser(MinVoiceStartMs, MaxVoiceStartMs, "milliseconds"),
	"bufferms":      intRangeValueParser(MinVoiceBufferMs, MaxVoiceBufferMs, "milliseconds"),
	"idle":          intRangeValueParser(1, MaxVoiceIdle, "minutes"),
	"pct":           intRangeValueParser(0, 100, "percent"),
	"kinds":         parseKindsValue,
	"providers":     providerOrModelListParser(true),
	"models":        providerOrModelListParser(false),
	"sources":       parseSourcesValue,
}

// typedValue is value as TOML for a key of kind, and as the file then
// reads back, or why it isn't one.
func typedValue(kind, key, value string) (string, any, error) {
	if parse := typedValueParsers[kind]; parse != nil {
		return parse(key, value)
	}
	return "", nil, fmt.Errorf("%s: unknown kind %q", key, kind)
}

func parseBoolValue(key, value string) (string, any, error) {
	b, err := strconv.ParseBool(value)
	if err != nil {
		return "", nil, fmt.Errorf("%s is true or false, not %q", key, value)
	}
	return strconv.FormatBool(b), b, nil
}

func parseNonNegIntValue(key, value string) (string, any, error) {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return "", nil, fmt.Errorf("%s is a whole number, 0 or more, not %q", key, value)
	}
	return strconv.Itoa(n), int64(n), nil
}

func parseUSDValue(key, value string) (string, any, error) {
	f, err := strconv.ParseFloat(value, 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", nil, fmt.Errorf("%s is an amount in US dollars, 0 or more, not %q", key, value)
	}
	literal := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(literal, ".") {
		literal += ".0" // a float, as the file reads it back
	}
	return literal, f, nil
}

func parseDurationValue(key, value string) (string, any, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return "", nil, fmt.Errorf("%s is a length of time like 30m or 2h, not %q", key, value)
	}
	return strconv.Quote(value), value, nil
}

func parseScheduleValue(key, value string) (string, any, error) {
	// In words or cron, as a job's; "off" turns it off.
	if !strings.EqualFold(strings.TrimSpace(value), "off") {
		if _, err := jobspec.ParseSchedule(value, ""); err != nil {
			return "", nil, fmt.Errorf("%s: %w", key, err)
		}
	}
	return strconv.Quote(value), value, nil
}

func choiceValueParser(allowed []string, sep string) typedValueParser {
	return func(key, value string) (string, any, error) {
		if !slices.Contains(allowed, value) {
			return "", nil, fmt.Errorf("%s is %s, not %q", key, strings.Join(allowed, sep), value)
		}
		return strconv.Quote(value), value, nil
	}
}

func parseVoiceModelValue(key, value string) (string, any, error) {
	if !strings.HasPrefix(value, "gemini/") || len(value) == len("gemini/") {
		return "", nil, fmt.Errorf("%s is a Gemini Live model, as gemini/<model>, not %q", key, value)
	}
	return strconv.Quote(value), value, nil
}

func parseModelRefValue(key, value string) (string, any, error) {
	if p, m, ok := strings.Cut(value, "/"); !ok || p == "" || m == "" || strings.ContainsAny(value, " \t\n") {
		return "", nil, fmt.Errorf("%s is a model, as provider/model, not %q", key, value)
	}
	return strconv.Quote(value), value, nil
}

func parseVoiceLocaleValue(key, value string) (string, any, error) {
	if !slices.Contains(VoiceLocales, value) {
		return "", nil, fmt.Errorf("%s is a locale Google's voices speak, like en-GB or fr-CA, not %q", key, value)
	}
	return strconv.Quote(value), value, nil
}

func parseHearNameValue(key, value string) (string, any, error) {
	if !hearNames.MatchString(value) {
		return "", nil, fmt.Errorf("%s is a Speech-to-Text model or location's name (long, chirp_3, global, us-central1), not %q", key, value)
	}
	return strconv.Quote(value), value, nil
}

func parseGeminiVoiceValue(key, value string) (string, any, error) {
	if !slices.Contains(GeminiVoices, value) {
		return "", nil, fmt.Errorf("%s is one of Gemini's voices (%s), not %q", key, strings.Join(GeminiVoices, ", "), value)
	}
	return strconv.Quote(value), value, nil
}

func intRangeValueParser(lo, hi int, unit string) typedValueParser {
	return func(key, value string) (string, any, error) {
		n, err := strconv.Atoi(value)
		if err != nil || n < lo || n > hi {
			return "", nil, fmt.Errorf("%s is a number of %s from %d to %d, not %q", key, unit, lo, hi, value)
		}
		return strconv.Itoa(n), int64(n), nil
	}
}

func parseKindsValue(_, value string) (string, any, error) {
	// "none": workers may only read.
	quoted, back := []string{}, []any{}
	for _, s := range strings.Split(value, ",") {
		s = strings.TrimSpace(s)
		if s == "" || s == "none" {
			continue
		}
		if !slices.Contains(WorkerPermissionKinds, s) {
			return "", nil, fmt.Errorf("%q isn't a permission kind (%s)", s, strings.Join(WorkerPermissionKinds, ", "))
		}
		if !slices.Contains(back, any(s)) {
			quoted, back = append(quoted, strconv.Quote(s)), append(back, s)
		}
	}
	return "[" + strings.Join(quoted, ", ") + "]", back, nil
}

func providerOrModelListParser(validateProvider bool) typedValueParser {
	return func(_, value string) (string, any, error) {
		var quoted []string
		var back []any
		for _, v := range strings.Split(value, ",") {
			v = strings.TrimSpace(v)
			if v == "" || slices.Contains(back, any(v)) {
				continue
			}
			if validateProvider && !slices.Contains(Providers, v) {
				return "", nil, fmt.Errorf("%q isn't a provider (%s)", v, ProviderList())
			}
			quoted, back = append(quoted, strconv.Quote(v)), append(back, v)
		}
		return "[" + strings.Join(quoted, ", ") + "]", back, nil
	}
}

func parseSourcesValue(key, value string) (string, any, error) {
	var quoted []string
	var back []any
	for _, s := range strings.Split(value, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !slices.Contains(SearchSourceNames, s) {
			return "", nil, fmt.Errorf("%q isn't a search source (%s)", s, strings.Join(SearchSourceNames, ", "))
		}
		quoted, back = append(quoted, strconv.Quote(s)), append(back, s)
	}
	if len(quoted) == 0 {
		return "", nil, fmt.Errorf("%s needs at least one source", key)
	}
	return "[" + strings.Join(quoted, ", ") + "]", back, nil
}

// Settable reports whether SetValue sets key.
func Settable(key string) bool { return settableValues[key] || typedValues[key] != "" }

// SetValue sets one of the form's settings in a scope (value "" removes it,
// so a workspace follows the global setting again). It returns the file
// written.
func SetValue(prefixDir, workspace, key, value string) (string, error) {
	kind := typedValues[key]
	if !settableValues[key] && kind == "" {
		return "", unknownSettableKeyError(key)
	}
	if err := validateSetValueScope(workspace, key, value); err != nil {
		return "", err
	}
	if err := validateSetValueString(key, value); err != nil {
		return "", err
	}
	literal, want, err := formatSetValue(kind, key, value)
	if err != nil {
		return "", err
	}
	i := strings.LastIndex(key, ".")
	table, name := key[:i], key[i+1:]
	path := strings.Split(key, ".")
	return editConfigFile(scopeDir(prefixDir, workspace),
		func(doc string) string {
			if value == "" {
				return removeTOMLKey(doc, table, name)
			}
			return setTOMLKey(doc, table, name, literal)
		},
		func(check map[string]any) error {
			got := lookup(check, path...)
			if (value == "" && got != nil) || (value != "" && !reflect.DeepEqual(got, want)) {
				return fmt.Errorf("could not set %s", key)
			}
			return nil
		})
}

func unknownSettableKeyError(key string) error {
	keys := make([]string, 0, len(settableValues)+len(typedValues))
	for k := range settableValues {
		keys = append(keys, k)
	}
	for k := range typedValues {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return fmt.Errorf("%q isn't one of the settings set this way (%s); edit the file for the rest", key, strings.Join(keys, ", "))
}

func validateSetValueScope(workspace, key, value string) error {
	if strings.HasPrefix(key, "profile.") {
		if workspace != "" {
			return fmt.Errorf("%s is the person's own setting: a workspace can't change it", key)
		}
		if len(value) > MaxProfileField || strings.ContainsAny(value, "\n\r") {
			return fmt.Errorf("%s is one line of at most %d characters", key, MaxProfileField)
		}
	}
	if strings.HasPrefix(key, "voice.") && workspace != "" {
		return fmt.Errorf("%s is the person's own setting: a workspace can't change it (spec_063_voice VOX-04)", key)
	}
	return nil
}

func validateSetValueString(key, value string) error {
	if provider, ok := strings.CutSuffix(strings.TrimPrefix(key, "llm."), ".auth"); ok {
		return (ProviderAuth{Method: value}).check(provider)
	}
	if value == "" {
		return nil
	}
	switch key {
	case "ui.personality":
		if !ValidPersonalityName(value) {
			return fmt.Errorf("%s is a personality's name (lower-case letters, digits and -, at most %d), not %q", key, MaxPersonalityName, value)
		}
	case "llm.provider":
		if !ValidProvider(value) {
			return fmt.Errorf("unknown provider %q (%s)", value, ProviderList())
		}
	case "llm.antigravity.transport", "llm.claude_acp.transport":
		if value != "stdio" && value != "socket" {
			return fmt.Errorf("%s is stdio or socket, not %q", key, value)
		}
	case "tiers.lightweight", "tiers.mid", "tiers.frontier":
		if strings.ContainsAny(value, " \t\n\r") {
			return fmt.Errorf("%s must not contain whitespace, not %q", key, value)
		}
	}
	return nil
}

func formatSetValue(kind, key, value string) (string, any, error) {
	if kind != "" && value != "" {
		return typedValue(kind, key, value)
	}
	return strconv.Quote(value), any(value), nil
}
