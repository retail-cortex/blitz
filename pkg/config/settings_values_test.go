// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetValue(t *testing.T) {
	keysEnv(t)
	ws := t.TempDir()
	_, err := SetValue("", "", "llm.provider", "anthropic")
	require.NoError(t, err)
	_, err = SetValue("", ws, "blitz.default_model", "claude-sonnet-5")
	require.NoError(t, err)
	cfg, _ := LoadWorkspace("", ws)
	assert.Equal(t, "anthropic", cfg.LLM.Provider, "provider %q model %q", cfg.LLM.Provider, cfg.Blitz.DefaultModel)
	assert.Equal(t, "claude-sonnet-5", cfg.Blitz.DefaultModel, "provider %q model %q", cfg.LLM.Provider, cfg.Blitz.DefaultModel)
	_, err = SetValue("", ws, "blitz.default_model", "")
	require.NoError(t, err)
	cfg, _ = LoadWorkspace("", ws)
	assert.Equal(t, "", cfg.Blitz.DefaultModel, "removed default model: %q", cfg.Blitz.DefaultModel)
	for _, tc := range [][2]string{
		{"llm.antigravity.model", "gemini-pro"},
		{"llm.antigravity.path", "/custom/path/agy"},
		{"llm.antigravity.transport", "socket"},
		{"llm.antigravity.socket_path", "/tmp/antigravity.sock"},
	} {
		_, err = SetValue("", ws, tc[0], tc[1])
		require.NoError(t, err, tc[0])
	}
	cfg, err = LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Equal(t, "gemini-pro", cfg.LLM.Antigravity.Model)
	assert.Equal(t, "/custom/path/agy", cfg.LLM.Antigravity.Path)
	assert.Equal(t, "socket", cfg.LLM.Antigravity.Transport)
	assert.Equal(t, "/tmp/antigravity.sock", cfg.LLM.Antigravity.SocketPath)
	_, err = SetValue("", ws, "llm.antigravity.transport", "bogus")
	assert.ErrorContains(t, err, "stdio or socket")
	for _, bad := range [][2]string{{"blitz.auto_approve", "true"}, {"llm.provider", "nope"}} {
		_, err := SetValue("", "", bad[0], bad[1])
		assert.Error(t, err, "SetValue(%s=%s) accepted", bad[0], bad[1])
	}
	_, err = SetAPIKey("", "", "ollama", "x")
	assert.Error(t, err, "a key for a provider that takes none")
}

// The dashboard's and the reflector's schedules are a workspace's own
// settings; their cost limits are saved as amounts, not text, so the file
// still loads.
func TestSetScheduleValues(t *testing.T) {
	keysEnv(t)
	ws := t.TempDir()
	for key, value := range map[string]string{
		"health.schedule": "every day at 03:00", "health.max_cost_usd": "2",
		"harness.reflect_schedule": "every monday at 09:00", "harness.max_cost_usd": "0.25", "harness.reflect_threshold": "3",
	} {
		_, err := SetValue("", ws, key, value)
		require.NoError(t, err, key)
	}
	cfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Equal(t, HealthConfig{Schedule: "every day at 03:00", MaxCostUSD: 2}, cfg.Health)
	assert.Equal(t, HarnessConfig{ReflectSchedule: "every monday at 09:00", MaxCostUSD: 0.25, ReflectThreshold: 3}, cfg.Harness)
	_, err = SetValue("", ws, "harness.max_cost_usd", "lots")
	assert.Error(t, err)
	_, err = SetValue("", ws, "harness.reflect_threshold", "-1")
	assert.Error(t, err, "0 or more")

	// A schedule that can't be read is refused when it's saved, not left
	// to never run (N26 engine-top-2#17).
	for _, tc := range []struct {
		key, value string
		check      func(*testing.T, error)
	}{
		{"health.schedule", "whenever", func(t *testing.T, err error) { assert.ErrorContains(t, err, "health.schedule") }},
		{"harness.reflect_schedule", "every blue moon", func(t *testing.T, err error) { assert.ErrorContains(t, err, "harness.reflect_schedule") }},
		{"harness.reflect_schedule", "off", func(t *testing.T, err error) { assert.NoError(t, err) }},
		{"health.schedule", "30 9 * * 1-5", func(t *testing.T, err error) { assert.NoError(t, err) }},
		{"health.schedule", "", func(t *testing.T, err error) { assert.NoError(t, err) }},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			_, err := SetValue("", ws, tc.key, tc.value)
			tc.check(t, err)
		})
	}
}

// A workspace's search settings are set with their types (true, 200, a
// list), refused when they aren't one, and removed with "".
func TestSetSearchValues(t *testing.T) {
	keysEnv(t)
	ws := t.TempDir()
	for key, value := range map[string]string{
		"search.enabled":            "false",
		"search.sources":            "files, chats",
		"search.embedding_model":    "ollama/nomic-embed-text",
		"search.enrich":             "true",
		"search.enrich_model":       "gemini/gemini-3.8-flash",
		"search.enrich_daily_limit": "50",
		"search.graph":              "false",
		"search.graph_max_nodes":    "12000",
	} {
		_, err := SetValue("", ws, key, value)
		require.NoError(t, err, key)
	}
	cfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Equal(t, SearchConfig{
		Enabled:          false,
		Sources:          []string{"files", "chats"},
		EmbeddingModel:   "ollama/nomic-embed-text",
		Enrich:           true,
		EnrichModel:      "gemini/gemini-3.8-flash",
		EnrichDailyLimit: 50,
		Graph:            false,
		GraphMaxNodes:    12000,
	}, cfg.Search)

	for _, bad := range [][2]string{
		{"search.enabled", "maybe"},
		{"search.enrich_daily_limit", "-1"},
		{"search.enrich_daily_limit", "lots"},
		{"search.sources", "files, email"},
		{"search.sources", " , "},
		{"search.graph", "maybe"},
		{"search.graph_max_nodes", "-1"},
		{"search.graph_max_nodes", "lots"},
	} {
		_, err := SetValue("", ws, bad[0], bad[1])
		assert.Error(t, err, "%s = %q", bad[0], bad[1])
	}
	_, err = SetValue("", ws, "search.enabled", "")
	require.NoError(t, err)
	_, err = SetValue("", ws, "search.graph", "")
	require.NoError(t, err)
	_, err = SetValue("", ws, "search.graph_max_nodes", "")
	require.NoError(t, err)
	cfg, err = LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.True(t, cfg.Search.Enabled, "back to the default")
	assert.True(t, cfg.Search.Graph, "back to the default")
	assert.Equal(t, 50000, cfg.Search.GraphMaxNodes, "back to the default")
}

// The global worker limits are set with their types (a count, dollars, a
// length of time, permission kinds), refused when they aren't one, and
// removed with "" (WK-63).
func TestSetWorkerPolicyValues(t *testing.T) {
	keysEnv(t)
	for key, value := range map[string]string{
		"workers.policy.allow":                "shell, web, shell",
		"workers.policy.max_concurrent":       "3",
		"workers.policy.default_max_turns":    "40",
		"workers.policy.max_turns":            "120",
		"workers.policy.default_max_cost_usd": "2",
		"workers.policy.max_cost_usd":         "12.5",
		"workers.policy.default_timeout":      "20m",
		"workers.policy.max_timeout":          "90m",
	} {
		_, err := SetValue("", "", key, value)
		require.NoError(t, err, key)
	}
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, WorkerPolicy{Allow: []string{"shell", "web"}, DefaultMaxTurns: 40, DefaultMaxCostUSD: 2, DefaultTimeout: "20m", MaxTurns: 120, MaxCostUSD: 12.5, MaxTimeout: "90m", MaxConcurrent: 3}, cfg.Workers.Policy)

	tests := []struct{ key, value string }{
		{"workers.policy.max_concurrent", "-2"},
		{"workers.policy.max_cost_usd", "-1"},
		{"workers.policy.max_cost_usd", "NaN"},
		{"workers.policy.max_cost_usd", "lots"},
		{"workers.policy.max_timeout", "0s"},
		{"workers.policy.max_timeout", "a while"},
		{"workers.policy.allow", "shell, email"},
	}
	for _, tt := range tests {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			_, err := SetValue("", "", tt.key, tt.value)
			assert.Error(t, err)
		})
	}

	_, err = SetValue("", "", "workers.policy.allow", "none")
	require.NoError(t, err)
	cfg, err = Load("")
	require.NoError(t, err)
	assert.Empty(t, cfg.Workers.Policy.Allow, "none: workers may only read")
	_, err = SetValue("", "", "workers.policy.allow", "")
	require.NoError(t, err)
	cfg, err = Load("")
	require.NoError(t, err)
	assert.Equal(t, WorkerPermissionKinds, cfg.Workers.Policy.Allow, "back to the default")
}

// The active providers and each provider's menu models are lists, saved
// once each; a provider Blitz doesn't know is refused (spec_061_models
// MOD-40, MOD-42).
func TestSetProviderLists(t *testing.T) {
	keysEnv(t)
	ws := t.TempDir()
	cases := []struct {
		key, value string
		err        string
	}{
		{key: "llm.providers", value: "gemini, openai, gemini,"},
		{key: "llm.gemini.models", value: "gemini-3.8-flash,gemini-4-carbon"},
		{key: "llm.providers", value: "gemini,acme", err: `"acme" isn't a provider`},
	}
	for _, c := range cases {
		t.Run(c.key+"="+c.value, func(t *testing.T) {
			_, err := SetValue("", ws, c.key, c.value)
			if c.err != "" {
				assert.ErrorContains(t, err, c.err)
				return
			}
			require.NoError(t, err)
		})
	}
	info, err := Describe("", ws)
	require.NoError(t, err)
	assert.Equal(t, []string{"gemini", "openai"}, info.Active)
	assert.Equal(t, map[string][]string{"gemini": {"gemini-3.8-flash", "gemini-4-carbon"}}, info.MenuModels)

	_, err = SetValue("", ws, "llm.providers", "enterprise, openai")
	require.NoError(t, err)
	info, err = Describe("", ws)
	require.NoError(t, err)
	assert.Equal(t, []string{"enterprise", "openai"}, info.Active)
}

// Settings › Personality › Voice's settings are checked, read back and the person's
// alone (spec_063_voice VOX-04); ui.personality takes a personality's name
// (spec_064_personality PER-20).
func TestSetVoiceAndPersonality(t *testing.T) {
	keysEnv(t)
	const liveModel = "gemini/gemini-live-2.5-flash-native-audio"
	for key, value := range map[string]string{
		"voice.enabled": "true", "voice.model": liveModel, "voice.voice": "Puck",
		"voice.listen": "hold", "voice.summaries": "always", "voice.idle_minutes": "12", "ui.personality": "mentor",
	} {
		_, err := SetValue("", "", key, value)
		require.NoError(t, err, key)
	}
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, VoiceConfig{Enabled: true, Model: liveModel, Voice: "Puck", Listen: "hold", Summaries: "always", IdleMinutes: 12}, cfg.Voice)
	assert.Equal(t, "mentor", cfg.UI.Personality)
	assert.Equal(t, 12*time.Minute, cfg.Voice.Idle())

	for name, tc := range map[string]struct{ workspace, key, value, want string }{
		"a workspace's voice": {"ws", "voice.enabled", "true", "the person's own setting"},
		"not gemini":          {"", "voice.model", "openai/gpt-realtime", "a Gemini Live model"},
		"gemini alone":        {"", "voice.model", "gemini/", "a Gemini Live model"},
		"not a voice":         {"", "voice.voice", "Bob", "one of Gemini's voices"},
		"listen":              {"", "voice.listen", "always", "tap or hold"},
		"summaries":           {"", "voice.summaries", "sometimes", "voice, always, off"},
		"idle 0":              {"", "voice.idle_minutes", "0", "from 1 to 60"},
		"idle 61":             {"", "voice.idle_minutes", "61", "from 1 to 60"},
		"enabled":             {"", "voice.enabled", "yes", "true or false"},
		"personality":         {"", "ui.personality", "My Mentor", "a personality's name"},
	} {
		t.Run(name, func(t *testing.T) {
			ws := ""
			if tc.workspace != "" {
				ws = t.TempDir()
			}
			_, err := SetValue("", ws, tc.key, tc.value)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

// The voice's settings unset or out of range are their defaults.
func TestVoiceDefaults(t *testing.T) {
	for name, tc := range map[string]struct {
		in                VoiceConfig
		listen, summaries string
		idle              time.Duration
	}{
		"unset":   {VoiceConfig{}, VoiceListenTap, VoiceSummaryVoice, 5 * time.Minute},
		"set":     {VoiceConfig{Listen: "hold", Summaries: "off", IdleMinutes: 60}, VoiceListenHold, VoiceSummaryOff, time.Hour},
		"unknown": {VoiceConfig{Listen: "shout", Summaries: "loud", IdleMinutes: 99}, VoiceListenTap, VoiceSummaryVoice, 5 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.listen, tc.in.ListenMode())
			assert.Equal(t, tc.summaries, tc.in.SummaryMode())
			assert.Equal(t, tc.idle, tc.in.Idle())
		})
	}
	assert.True(t, ValidPersonalityName("calm-2"))
	assert.False(t, ValidPersonalityName("-calm"))
	assert.Contains(t, GeminiVoices, DefaultVoice)
}

// About you is the person's, one short line each (PER-05).
func TestSetProfile(t *testing.T) {
	keysEnv(t)
	for k, v := range map[string]string{"profile.name": "Ryan", "profile.gender": "male", "profile.pronouns": "he/him"} {
		_, err := SetValue("", "", k, v)
		require.NoError(t, err)
	}
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, ProfileConfig{Name: "Ryan", Gender: "male", Pronouns: "he/him"}, cfg.Profile)
	_, err = SetValue("", t.TempDir(), "profile.name", "x")
	assert.ErrorContains(t, err, "the person's own setting")
	_, err = SetValue("", "", "profile.name", strings.Repeat("x", 61))
	assert.ErrorContains(t, err, "one line of at most 60")
	_, err = SetValue("", "", "profile.gender", "a\nb")
	assert.ErrorContains(t, err, "one line")
}

// The voice's hearing and playback settings (spec_063_voice VOX-08): set
// within their ranges; outside them, refused, and read as the defaults.
func TestVoiceHearingSettings(t *testing.T) {
	dir := t.TempDir()
	for key, value := range map[string]string{"voice.noise": "noisy", "voice.pause_ms": "1500", "voice.start_ms": "200", "voice.buffer_ms": "300"} {
		_, err := SetValue(dir, "", key, value)
		require.NoError(t, err, key)
	}
	cfg, err := Load(dir)
	require.NoError(t, err)
	v := cfg.Voice
	assert.Equal(t, VoiceNoiseNoisy, v.NoiseMode())
	assert.Equal(t, 1500, v.Pause())
	assert.Equal(t, 200, v.Start())
	assert.Equal(t, 300, v.Buffer())
	for key, value := range map[string]string{"voice.noise": "loud", "voice.pause_ms": "50", "voice.start_ms": "9000", "voice.buffer_ms": "x"} {
		_, err := SetValue(dir, "", key, value)
		assert.Error(t, err, key)
	}
	_, err = SetValue(dir, t.TempDir(), "voice.noise", "noisy")
	assert.Error(t, err, "the person's own: no workspace changes it")
	none := VoiceConfig{PauseMs: 1, StartMs: 99999, BufferMs: -5}
	assert.Equal(t, VoiceNoiseNormal, none.NoiseMode())
	assert.Zero(t, none.Pause())
	assert.Zero(t, none.Start())
	assert.Equal(t, MinVoiceBufferMs, none.Buffer(), "the default")
}

// The cloud voice engine's settings (spec_063_voice VOX-70): set to what
// they take, refused otherwise, the person's alone.
func TestVoiceCloudSettings(t *testing.T) {
	dir := t.TempDir()
	assert.Equal(t, VoiceEngineAuto, VoiceConfig{}.EngineMode(), "auto unless set")
	assert.Equal(t, VoiceEngineAuto, VoiceConfig{Engine: "other"}.EngineMode())
	// Left to auto, the cloud speaks a tuned voice when it's set up, and
	// a live model everything else (VOX-70a); set, the engine is as set.
	tuned, plain := VoiceTuning{Locale: "en-GB", Speed: 0.9}, VoiceTuning{Speed: 1}
	for _, tc := range []struct {
		engine string
		tuning VoiceTuning
		ready  bool
		want   string
	}{
		{"", tuned, true, VoiceEngineCloud},
		{"auto", tuned, false, VoiceEngineLive},
		{"", plain, true, VoiceEngineLive},
		{"live", tuned, true, VoiceEngineLive},
		{"cloud", plain, false, VoiceEngineCloud},
	} {
		assert.Equal(t, tc.want, VoiceConfig{Engine: tc.engine}.EngineFor(tc.tuning, tc.ready), "%+v", tc)
	}
	for key, value := range map[string]string{
		"voice.engine": "cloud", "voice.text_model": "gemini/gemini-3.8-flash", "voice.language": "fr-CA",
		"voice.hear_model": "chirp_3", "voice.hear_location": "us-central1",
	} {
		_, err := SetValue(dir, "", key, value)
		require.NoError(t, err, key)
	}
	cfg, err := Load(dir)
	require.NoError(t, err)
	v := cfg.Voice
	assert.Equal(t, VoiceEngineCloud, v.EngineMode())
	assert.Equal(t, "gemini/gemini-3.8-flash", v.TextModel)
	assert.Equal(t, "chirp_3", v.HearModel)
	assert.Equal(t, "us-central1", v.HearLocation)
	assert.Equal(t, "fr-CA", v.HearIn("en-GB"), "[voice] language first")
	assert.Equal(t, "en-GB", VoiceConfig{}.HearIn("en-GB"), "else the personality's locale")
	assert.Equal(t, DefaultVoiceLanguage, VoiceConfig{Language: "xx-XX"}.HearIn("nope"))
	for key, value := range map[string]string{
		"voice.engine": "gemini", "voice.text_model": "flash", "voice.language": "en-ZZ",
		"voice.hear_model": "Chirp 3", "voice.hear_location": "US Central",
	} {
		_, err := SetValue(dir, "", key, value)
		assert.Error(t, err, key)
	}
	_, err = SetValue(dir, t.TempDir(), "voice.engine", "cloud")
	assert.Error(t, err, "the person's own: no workspace changes it")
}

// A personality's voice tuning (VOX-72): a locale the voices speak, a speed
// and a pitch within their ranges, and the two together within
// Text-to-Speech's speaking rate.
func TestVoiceTuning(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tuning VoiceTuning
		rate   float64
		bad    string
	}{
		{"its own", VoiceTuning{}, 1, ""},
		{"slower, in a locale", VoiceTuning{Locale: "en-GB", Speed: 0.9}, 0.9, ""},
		{"an octave's half lower: asked for faster", VoiceTuning{Speed: 1, Pitch: -6}, math.Sqrt2, ""},
		{"higher and faster", VoiceTuning{Speed: 1.5, Pitch: 6}, 1.5 / math.Sqrt2, ""},
		{"a locale the voices don't speak", VoiceTuning{Locale: "en-ZZ"}, 1, "isn't a locale"},
		{"too slow", VoiceTuning{Speed: 0.2}, 0.2, "speed is from 0.5 to 2"},
		{"too fast", VoiceTuning{Speed: 2.5}, 2.5, "speed is from 0.5 to 2"},
		{"too high", VoiceTuning{Pitch: 7}, 0, "pitch is from -6 to 6"},
		{"not a number", VoiceTuning{Pitch: math.NaN()}, 0, "pitch is from"},
		{"each in range, together beyond the voice", VoiceTuning{Speed: 2, Pitch: -6}, 2 * math.Sqrt2, "beyond the voice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.tuning.Check()
			if tc.bad != "" {
				assert.ErrorContains(t, err, tc.bad)
				return
			}
			assert.NoError(t, err)
			assert.InDelta(t, tc.rate, tc.tuning.SpeakingRate(), 1e-9)
		})
	}
	assert.True(t, VoiceTuning{Speed: 1}.Plain())
	assert.False(t, VoiceTuning{Locale: "en-GB"}.Plain())
	assert.False(t, VoiceTuning{Pitch: 1}.Plain())
	assert.Contains(t, VoiceLocales, "en-GB")
	assert.True(t, slices.IsSorted(VoiceLocales))
}

// TestToolsTerminalShellSetting verifies tools.terminal_shell is settable via
// SetValue and round-trips through TOML loading while tools.command_shell
// remains non-settable through form SetValue (Implements: TRM-50a).
func TestToolsTerminalShellSetting(t *testing.T) {
	keysEnv(t)
	assert.True(t, Settable("tools.terminal_shell"))
	assert.False(t, Settable("tools.command_shell"))

	prefix := t.TempDir()
	ws := t.TempDir()
	_, err := SetValue(prefix, ws, "tools.terminal_shell", "wsl:Ubuntu-24.04")
	require.NoError(t, err)

	cfg, err := LoadWorkspace(prefix, ws)
	require.NoError(t, err)
	assert.Equal(t, "wsl:Ubuntu-24.04", cfg.Tools.TerminalShell)

	_, err = SetValue(prefix, ws, "tools.terminal_shell", "")
	require.NoError(t, err)
	cfg, err = LoadWorkspace(prefix, ws)
	require.NoError(t, err)
	assert.Empty(t, cfg.Tools.TerminalShell)

	_, err = SetValue(prefix, ws, "tools.command_shell", "wsl")
	assert.Error(t, err, "tools.command_shell must not be settable via SetValue")
}

// VOX-80, VOX-70a, CFG-45c/d: opt-in only; no workspace or Gemini crossover.
func TestOpenAIVoiceSelection(t *testing.T) {
	keysEnv(t)
	for k, v := range map[string]string{"voice.engine": "openai", "voice.openai_model": "gpt-realtime-mini", "voice.openai_voice": "cedar", "voice.voice": "Kore"} {
		_, err := SetValue("", "", k, v)
		require.NoError(t, err)
		_, err = SetValue("", t.TempDir(), k, v)
		require.Error(t, err)
		_, err = SetValue("", "", k, "invalid")
		require.Error(t, err)
	}
	c, err := Load("")
	require.NoError(t, err)
	assert.False(t, c.Voice.Enabled)
	tuned := VoiceTuning{Locale: "fr-CA"}
	assert.Equal(t, "openai", c.Voice.EngineFor(tuned, true))
	assert.Equal(t, "Kore", c.Voice.Voice)
	c.Voice.Engine = "auto"
	assert.Equal(t, "cloud", c.Voice.EngineFor(tuned, true))
	assert.Equal(t, "live", c.Voice.EngineFor(tuned, false))
}
