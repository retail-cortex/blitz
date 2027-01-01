// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// ImagesConfig controls pictures sent to the model: @file.png mentions,
// /attach, /paste, --image and the view_image tool; and the image model
// the generate_image tool draws with.
type ImagesConfig struct {
	// Enabled lets images be sent to the model.
	Enabled      bool   `toml:"enabled"`
	Dir          string `toml:"dir"`           // where prepared images are kept (owner-only)
	MaxDimension int    `toml:"max_dimension"` // longest edge sent to the model, in pixels
	MaxInputMB   int    `toml:"max_input_mb"`  // largest file accepted
	RetainDays   int    `toml:"retain_days"`   // unused images are deleted after this (0 = keep)
	// Model is generate_image's image model as "provider/model", a Gemini
	// image model ("gemini/gemini-3.1-flash-image"). Empty turns
	// generate_image off.
	Model string `toml:"model"`
	// Folder is where Pictures saves pictures in the workspace ("" for
	// pictures/; spec_058_pictures PIC-51).
	Folder string `toml:"folder"`
}

// PDFConfig shapes the PDFs the export_pdf tool writes.
type PDFConfig struct {
	// PageSize is a4, letter, or auto (the default): Letter where the
	// locale's country uses it (LC_PAPER, LANG), A4 elsewhere.
	PageSize string `toml:"page_size"`
}

// SearchConfig is workspace search: an index of the workspace's files,
// the text of its PDFs and notebooks, its chats and its notes, kept in
// ~/.blitz/workspaces and brought up to date as they change.
type SearchConfig struct {
	// Enabled keeps the index (on by default). Off, search finds nothing.
	Enabled bool `toml:"enabled"`
	// Sources are what a search looks in when it names none: files,
	// documents (PDFs and notebooks), chats and notes. The default is
	// files and documents.
	Sources []string `toml:"sources"`
	// EmbeddingModel turns on semantic search: "provider/model", a Gemini
	// ("gemini/text-embedding-004"), OpenAI ("openai/text-embedding-3-small")
	// or Ollama ("ollama/nomic-embed-text") embedding model. Every indexed
	// chunk is sent to that provider, once, and each query; empty (the
	// default) keeps search local. A project's settings can't set it.
	EmbeddingModel string `toml:"embedding_model"`
	// Enrich has a model write a summary and tags for each file and
	// document, in the background after indexing, so search finds files by
	// what they're about. Off by default: each file it describes is sent
	// to that model, once per change. A project's settings can't set it.
	Enrich bool `toml:"enrich"`
	// EnrichModel is the model that describes files ("provider/model");
	// empty uses suggestions.model, else the auto mode's model, else the
	// default model.
	EnrichModel string `toml:"enrich_model"`
	// EnrichDailyLimit is how many files may be described a day, per
	// workspace (default 200).
	EnrichDailyLimit int `toml:"enrich_daily_limit"`
	// IncludeIgnored indexes the text files git ignores too (data files,
	// local notes), still skipping dependency, build and cache folders
	// (node_modules, vendor, build, dist, target, virtual environments).
	// They're hidden: shown only when hidden files are.
	IncludeIgnored bool `toml:"include_ignored"`
	// Graph builds a local workspace knowledge graph alongside search
	// (on by default when search.enabled = true), with zero LLM calls
	// unless search.enrich = true.
	Graph bool `toml:"graph"`
	// GraphMaxNodes caps the number of nodes in the workspace knowledge
	// graph (default 50000).
	GraphMaxNodes int `toml:"graph_max_nodes"`
	// MaxIndexConcurrency caps how many workspaces or plugins may run heavy
	// background indexing concurrently (1 to 8; 0 uses the default, 1;
	// Implements: PIDX-04).
	MaxIndexConcurrency int `toml:"max_index_concurrency"`
	// IndexCPUBudgetPct sets the target CPU duty cycle percentage for
	// background indexing (1 to 100; 0 uses the default, 40;
	// Implements: PIDX-04).
	IndexCPUBudgetPct int `toml:"index_cpu_budget_pct"`
}

// Defaults and bounds for background indexing resource governance
// (Implements: PIDX-04).
const (
	DefaultMaxIndexConcurrency = 1
	MaxAllowedIndexConcurrency = 8
	DefaultIndexCPUBudgetPct   = 40
	MinIndexCPUBudgetPct       = 1
	MaxIndexCPUBudgetPct       = 100
)

// EffectiveMaxIndexConcurrency returns MaxIndexConcurrency clamped to
// [1, MaxAllowedIndexConcurrency], defaulting to DefaultMaxIndexConcurrency
// when unset or non-positive (Implements: PIDX-04).
func (s SearchConfig) EffectiveMaxIndexConcurrency() int {
	if s.MaxIndexConcurrency <= 0 {
		return DefaultMaxIndexConcurrency
	}
	if s.MaxIndexConcurrency > MaxAllowedIndexConcurrency {
		return MaxAllowedIndexConcurrency
	}
	return s.MaxIndexConcurrency
}

// EffectiveIndexCPUBudgetPct returns IndexCPUBudgetPct clamped to
// [MinIndexCPUBudgetPct, MaxIndexCPUBudgetPct], defaulting to
// DefaultIndexCPUBudgetPct when unset or non-positive (Implements: PIDX-04).
func (s SearchConfig) EffectiveIndexCPUBudgetPct() int {
	if s.IndexCPUBudgetPct <= 0 {
		return DefaultIndexCPUBudgetPct
	}
	if s.IndexCPUBudgetPct > MaxIndexCPUBudgetPct {
		return MaxIndexCPUBudgetPct
	}
	return s.IndexCPUBudgetPct
}

// AudioConfig is spoken audio: the generate_audio tool reads text aloud
// with a speech model and writes a sound file.
type AudioConfig struct {
	// Model is the speech model as "provider/model": a Gemini text-to-speech
	// model ("gemini/gemini-2.5-flash-preview-tts") or an OpenAI one
	// ("openai/gpt-4o-mini-tts"). Empty turns generate_audio off.
	Model string `toml:"model"`
	// Voice is the voice for a single speaker, by the provider's name for
	// it ("Kore" for Gemini, "coral" for OpenAI); empty is the provider's
	// default.
	Voice string `toml:"voice"`
	// Speakers are two named voices for a conversation, such as a
	// two-host overview, whose lines start "Name: " (Gemini only).
	Speakers []SpeakerConfig `toml:"speakers"`
	// MaxChars caps the text spoken in one call (DefaultAudioMaxChars,
	// about ten minutes; Gemini's audio is uncompressed, about 3 MB a
	// minute).
	MaxChars int `toml:"max_chars"`
}

// DefaultAudioMaxChars is [audio] max_chars when it isn't set.
const DefaultAudioMaxChars = 9_000

// SpeakerConfig is one voice in a conversation.
type SpeakerConfig struct {
	Name  string `toml:"name" json:"name"`   // as the text's lines name them
	Voice string `toml:"voice" json:"voice"` // the provider's voice name
}

// VoiceConfig is talking to Blitz in the desktop app (spec_063_voice
// VOX-04): a live conversation with a Gemini Live model. It's the
// person's alone: a workspace's settings can't change it.
type VoiceConfig struct {
	// Enabled turns voice on; off (the default), nothing of it shows or
	// runs (VOX-02).
	Enabled bool `toml:"enabled"`
	// Model is the Gemini Live model as "gemini/<model>"; empty is the
	// newest the provider lists (VOX-06).
	Model string `toml:"model"`
	// Voice is one of Gemini's prebuilt voices (GeminiVoices); empty is
	// the personality's, else DefaultVoice.
	Voice string `toml:"voice"`
	// Listen is "tap" (Gemini hears when you start and stop) or "hold"
	// (only while the button is held).
	Listen string `toml:"listen"`
	// Summaries is when finished work is said aloud: "voice" (in a voice
	// conversation), "always" or "off".
	Summaries string `toml:"summaries"`
	// IdleMinutes ends a quiet conversation (1 to 60; 0 is the default).
	IdleMinutes int `toml:"idle_minutes"`
	// Noise is the room: "normal" (the default) or "noisy", where Gemini
	// wants clearer speech before it takes a sound for you starting to talk,
	// so background chatter doesn't interrupt it (VOX-08).
	Noise string `toml:"noise"`
	// PauseMs is how long a silence ends your turn, 200 to 5000 ms (0:
	// Gemini's own), so a pause to think doesn't get an answer too soon.
	PauseMs int `toml:"pause_ms"`
	// StartMs is how much speech it takes to count as you starting to
	// talk, 20 to 2000 ms (0: Gemini's own).
	StartMs int `toml:"start_ms"`
	// BufferMs is how much of a reply the app holds before it plays,
	// smoothing choppy audio on an uneven connection, 20 to 2000 ms (0:
	// the default, 20).
	BufferMs int `toml:"buffer_ms"`
	// Engine is how the voice hears and speaks (VOX-70): "live", a Gemini
	// Live model in its own voice; "cloud", Google Cloud's
	// Speech-to-Text, a text model and Text-to-Speech's Chirp 3: HD
	// voices, which speak in a personality's locale, at its speed and
	// pitch; or "auto" (the default), cloud when the personality tunes
	// its voice and Google Cloud is set up, else live (VOX-70a).
	Engine string `toml:"engine"`
	// OpenAI Realtime is explicit only (VOX-80); never inherit Gemini names.
	OpenAIModel string `toml:"openai_model"`
	OpenAIVoice string `toml:"openai_voice"`
	// TextModel is the cloud engine's model, which reads what was heard
	// and writes what's said, as "provider/model"; empty is the
	// workspace's small model ([suggestions] model).
	TextModel string `toml:"text_model"`
	// Language is the language the person speaks, for the cloud engine's
	// Speech-to-Text (a VoiceLocales tag); empty is the personality's
	// locale, else DefaultVoiceLanguage.
	Language string `toml:"language"`
	// HearModel and HearLocation are Speech-to-Text's model and where it
	// runs; empty: DefaultVoiceHearModel, in DefaultVoiceHearLocation.
	HearModel    string `toml:"hear_model"`
	HearLocation string `toml:"hear_location"`
}

// The voice's defaults and choices.
const (
	DefaultVoice         = "Kore"
	DefaultVoiceIdle     = 5
	MaxVoiceIdle         = 60
	VoiceListenTap       = "tap"
	VoiceListenHold      = "hold"
	VoiceSummaryVoice    = "voice"
	VoiceSummaryAlways   = "always"
	VoiceSummaryOff      = "off"
	VoiceNoiseNormal     = "normal"
	VoiceNoiseNoisy      = "noisy"
	VoiceEngineAuto      = "auto"
	VoiceEngineLive      = "live"
	VoiceEngineCloud     = "cloud"
	VoiceEngineOpenAI    = "openai"
	DefaultRealtimeModel = "gpt-realtime"
	DefaultRealtimeVoice = "marin"
	// The cloud engine's defaults (VOX-70).
	DefaultVoiceLanguage     = "en-US"
	DefaultVoiceHearModel    = "long"
	DefaultVoiceHearLocation = "global"
	// A personality's speed (1: the voice's own) and pitch (semitones,
	// 0: the voice's own), and how far Text-to-Speech's speaking rate
	// goes, which both are made with (VOX-72).
	MinVoiceSpeed, MaxVoiceSpeed     = 0.5, 2.0
	MinVoicePitch, MaxVoicePitch     = -6.0, 6.0
	MinSpeakingRate, MaxSpeakingRate = 0.25, 2.0
	// The ranges of pause_ms, start_ms and buffer_ms (VOX-08).
	MinVoicePauseMs, MaxVoicePauseMs   = 200, 5000
	MinVoiceStartMs, MaxVoiceStartMs   = 20, 2000
	MinVoiceBufferMs, MaxVoiceBufferMs = 20, 2000
)

// VoiceListens and VoiceSummaries are [voice] listen's and summaries'
// values.
var (
	VoiceListens   = []string{VoiceListenTap, VoiceListenHold}
	VoiceSummaries = []string{VoiceSummaryVoice, VoiceSummaryAlways, VoiceSummaryOff}
	VoiceNoises    = []string{VoiceNoiseNormal, VoiceNoiseNoisy}
	VoiceEngines   = []string{VoiceEngineAuto, VoiceEngineLive, VoiceEngineCloud, VoiceEngineOpenAI}
	RealtimeModels = []string{DefaultRealtimeModel, "gpt-realtime-mini"}
	RealtimeVoices = []string{DefaultRealtimeVoice, "cedar", "alloy", "ash", "ballad", "coral", "echo", "sage", "shimmer", "verse"}
)

// VoiceLocales are the locales Text-to-Speech's Chirp 3: HD voices speak
// (BCP-47, as its voice names take them), which a personality may name
// (VOX-71).
var VoiceLocales = []string{
	"ar-XA", "bg-BG", "bn-IN", "cmn-CN", "cs-CZ", "da-DK", "de-DE", "el-GR", "en-AU", "en-GB", "en-IN", "en-US",
	"es-ES", "es-US", "et-EE", "fi-FI", "fr-CA", "fr-FR", "gu-IN", "he-IL", "hi-IN", "hr-HR", "hu-HU", "id-ID",
	"it-IT", "ja-JP", "kn-IN", "ko-KR", "lt-LT", "lv-LV", "ml-IN", "mr-IN", "nb-NO", "nl-BE", "nl-NL", "pa-IN",
	"pl-PL", "pt-BR", "ro-RO", "ru-RU", "sk-SK", "sl-SI", "sr-RS", "sv-SE", "sw-KE", "ta-IN", "te-IN", "th-TH",
	"tr-TR", "uk-UA", "ur-IN", "vi-VN", "yue-HK",
}

// VoiceTuning is how a personality's voice is tuned: its locale ("": the
// engine's own), its speed (1: the voice's own) and its pitch in
// semitones (0: the voice's own).
type VoiceTuning struct {
	Locale string
	Speed  float64
	Pitch  float64
}

// PitchFactor is the pitch as a ratio of frequencies: 2^(semitones/12).
func (t VoiceTuning) PitchFactor() float64 { return math.Pow(2, t.Pitch/12) }

// SpeedOrOwn is the speed, 1 when it's unset.
func (t VoiceTuning) SpeedOrOwn() float64 {
	if t.Speed <= 0 {
		return 1
	}
	return t.Speed
}

// SpeakingRate is the rate Text-to-Speech is asked for (VOX-72): Chirp
// 3: HD takes a speaking rate and no pitch, so the pitch is made by
// playing the audio faster or slower (PitchFactor), and the speech is
// asked for that much slower or faster, to come out at the speed.
func (t VoiceTuning) SpeakingRate() float64 { return t.SpeedOrOwn() / t.PitchFactor() }

// Check is why the tuning can't be spoken, or nil: a locale Chirp 3: HD
// has, a speed and pitch within their ranges, and the two together
// within what Text-to-Speech's speaking rate can do.
func (t VoiceTuning) Check() error {
	switch {
	case t.Locale != "" && !slices.Contains(VoiceLocales, t.Locale):
		return fmt.Errorf("%q isn't a locale the voices speak (en-GB, fr-CA, …)", t.Locale)
	case t.Speed != 0 && (t.Speed < MinVoiceSpeed || t.Speed > MaxVoiceSpeed || math.IsNaN(t.Speed)):
		return fmt.Errorf("a voice's speed is from %g to %g (1 is its own), not %g", MinVoiceSpeed, MaxVoiceSpeed, t.Speed)
	case t.Pitch < MinVoicePitch || t.Pitch > MaxVoicePitch || math.IsNaN(t.Pitch):
		return fmt.Errorf("a voice's pitch is from %g to %g semitones (0 is its own), not %g", MinVoicePitch, MaxVoicePitch, t.Pitch)
	}
	if r := t.SpeakingRate(); r < MinSpeakingRate-1e-9 || r > MaxSpeakingRate+1e-9 {
		return fmt.Errorf("speed %g with pitch %g is beyond the voice: lower one of them", t.SpeedOrOwn(), t.Pitch)
	}
	return nil
}

// Plain reports whether the tuning changes nothing.
func (t VoiceTuning) Plain() bool {
	return t.Locale == "" && (t.Speed == 0 || t.Speed == 1) && t.Pitch == 0
}

// EngineMode is engine as set, auto when it's unset or unknown.
func (v VoiceConfig) EngineMode() string {
	if slices.Contains(VoiceEngines, v.Engine) {
		return v.Engine
	}
	return VoiceEngineAuto
}

// EngineFor is the engine a voice tuned by t is spoken with (VOX-70a):
// the one set; left to auto, cloud when the tuning changes something a
// live model can't speak and Google Cloud is set up (cloudReady), else
// live.
func (v VoiceConfig) EngineFor(t VoiceTuning, cloudReady bool) string {
	switch mode := v.EngineMode(); {
	case mode != VoiceEngineAuto:
		return mode
	case !t.Plain() && cloudReady:
		return VoiceEngineCloud
	}
	return VoiceEngineLive
}

// HearIn is the language the person speaks, for the cloud engine: [voice]
// language, else the personality's locale, else DefaultVoiceLanguage.
func (v VoiceConfig) HearIn(personality string) string {
	for _, l := range []string{v.Language, personality} {
		if slices.Contains(VoiceLocales, l) {
			return l
		}
	}
	return DefaultVoiceLanguage
}

// GeminiVoices are Gemini's prebuilt voices, by the names its speech
// configuration takes.
var GeminiVoices = []string{
	"Achernar", "Achird", "Algenib", "Algieba", "Alnilam", "Aoede", "Autonoe", "Callirrhoe", "Charon", "Despina",
	"Enceladus", "Erinome", "Fenrir", "Gacrux", "Iapetus", "Kore", "Laomedeia", "Leda", "Orus", "Puck",
	"Pulcherrima", "Rasalgethi", "Sadachbia", "Sadaltager", "Schedar", "Sulafat", "Umbriel", "Vindemiatrix", "Zephyr", "Zubenelgenubi",
}

// ListenMode is listen, or tap when it's unset or unknown.
func (v VoiceConfig) ListenMode() string {
	if v.Listen == VoiceListenHold {
		return v.Listen
	}
	return VoiceListenTap
}

// SummaryMode is summaries, or voice when it's unset or unknown.
func (v VoiceConfig) SummaryMode() string {
	if slices.Contains(VoiceSummaries, v.Summaries) {
		return v.Summaries
	}
	return VoiceSummaryVoice
}

// Idle is how long a quiet conversation lasts.
func (v VoiceConfig) Idle() time.Duration {
	if v.IdleMinutes < 1 || v.IdleMinutes > MaxVoiceIdle {
		return DefaultVoiceIdle * time.Minute
	}
	return time.Duration(v.IdleMinutes) * time.Minute
}

// NoiseMode is noise as it's used: noisy, or normal for anything else.
func (v VoiceConfig) NoiseMode() string {
	if v.Noise == VoiceNoiseNoisy {
		return VoiceNoiseNoisy
	}
	return VoiceNoiseNormal
}

// inRange is n when it's within lo and hi, else 0 (the default).
func inRange(n, lo, hi int) int {
	if n < lo || n > hi {
		return 0
	}
	return n
}

// Pause is pause_ms within its range, 0 for Gemini's own.
func (v VoiceConfig) Pause() int { return inRange(v.PauseMs, MinVoicePauseMs, MaxVoicePauseMs) }

// Start is start_ms within its range, 0 for Gemini's own.
func (v VoiceConfig) Start() int { return inRange(v.StartMs, MinVoiceStartMs, MaxVoiceStartMs) }

// Buffer is buffer_ms within its range, else the default, 20.
func (v VoiceConfig) Buffer() int {
	if b := inRange(v.BufferMs, MinVoiceBufferMs, MaxVoiceBufferMs); b > 0 {
		return b
	}
	return MinVoiceBufferMs
}
