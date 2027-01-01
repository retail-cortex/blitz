// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/retail-cortex/blitz/pkg/config"
)

// Safe, fixed diagnostics only. A provider error can echo a key or audio.
var (
	ErrRealtimeKey      = errors.New("OpenAI Realtime needs a separate OpenAI API key in Settings › Personality › Voice, not ChatGPT sign-in")
	ErrRealtimeEndpoint = errors.New("OpenAI Realtime requires the standard OpenAI API address; check your global OpenAI base URL")
	ErrRealtimeModel    = errors.New("check the OpenAI Realtime model, voice and API key access")
	ErrRealtimeQuota    = errors.New("OpenAI Realtime quota or rate limit reached; check API billing or try again later")
	ErrRealtimeStopped  = errors.New("OpenAI Realtime stopped; restart the conversation")
)

// RealtimeProblem strips even wrapped provider errors before logging or display.
func RealtimeProblem(err error) error {
	for _, safe := range []error{ErrRealtimeKey, ErrRealtimeEndpoint, ErrRealtimeModel, ErrRealtimeQuota, ErrOwnProviderOff, ErrModelNotAllowed} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	return ErrRealtimeStopped
}

// CheckOpenAIVoice checks global settings locally (VOX-81, SEC-06). Never
// route through openAIKey, provider discovery or ChatGPT plan authentication.
func CheckOpenAIVoice(global *config.Config) error {
	_, err := realtimeKey(global)
	return err
}

func realtimeKey(global *config.Config) (string, error) {
	if err := ownProviderOff(global, "openai"); err != nil {
		return "", err
	}
	model := cmp.Or(global.Voice.OpenAIModel, config.DefaultRealtimeModel)
	voice := cmp.Or(global.Voice.OpenAIVoice, config.DefaultRealtimeVoice)
	if !slices.Contains(config.RealtimeModels, model) || !slices.Contains(config.RealtimeVoices, voice) {
		return "", ErrRealtimeModel
	}
	if global.Enterprise.URL != "" {
		_, patterns := global.Org.Policy.OwnProvider("openai")
		if !config.ModelAllowed(model, patterns) || !config.ModelAllowed(transcriber, patterns) {
			return "", ErrModelNotAllowed
		}
	}
	if base := global.LLM.OpenAI.BaseURL; base != "" && strings.TrimSuffix(base, "/") != defaultOpenAIBaseURL {
		return "", ErrRealtimeEndpoint
	}
	key := config.RealtimeKey(global.Dir)
	if key == "" || strings.ContainsAny(key, " \r\n\t") {
		return "", ErrRealtimeKey
	}
	return key, nil
}

const transcriber = "gpt-4o-mini-transcribe"

// RealtimeOptions configures a single conversation. No tools means output only.
type RealtimeOptions struct {
	Instructions, Voice string
	Tools               []RealtimeTool
}

// RealtimeTool is a restricted voice function and its JSON schema.
type RealtimeTool struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

// RealtimeSession is the daemon's one-reader, serialized-write socket.
type RealtimeSession interface {
	Read() (RealtimeEvent, error)
	Send(RealtimeCommand) error
	Close()
}

// NewOpenAIVoice connects only after explicit selection. The lifetime of
// ctx includes the conversation; setup itself has a shorter deadline.
func NewOpenAIVoice(ctx context.Context, global *config.Config, opts RealtimeOptions) (RealtimeSession, error) {
	return dialRealtime(ctx, global, opts, websocket.DefaultDialer.DialContext)
}

type realtimeDial func(context.Context, string, http.Header) (*websocket.Conn, *http.Response, error)

func dialRealtime(ctx context.Context, global *config.Config, opts RealtimeOptions, dial realtimeDial) (RealtimeSession, error) {
	if !global.Voice.Enabled || global.Voice.EngineMode() != config.VoiceEngineOpenAI || ctx.Err() != nil {
		return nil, ErrRealtimeStopped
	}
	key, err := realtimeKey(global)
	if err != nil {
		return nil, err
	}
	opts.Voice = cmp.Or(opts.Voice, global.Voice.OpenAIVoice, config.DefaultRealtimeVoice)
	if !slices.Contains(config.RealtimeVoices, opts.Voice) {
		return nil, ErrRealtimeModel
	}
	setup, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	model := cmp.Or(global.Voice.OpenAIModel, config.DefaultRealtimeModel)
	conn, resp, err := dial(setup, "wss://api.openai.com/v1/realtime?model="+url.QueryEscape(model), http.Header{"Authorization": {"Bearer " + key}})
	if err != nil {
		if resp != nil {
			if resp.Body != nil {
				defer resp.Body.Close()
			}
			switch resp.StatusCode {
			case 401:
				return nil, ErrRealtimeKey
			case 400, 403, 404:
				return nil, ErrRealtimeModel
			case 429:
				return nil, ErrRealtimeQuota
			}
		}
		return nil, ErrRealtimeStopped
	}
	s := &realtimeSocket{conn: conn, shift: newPitchShifter(16000.0 / 24000)}
	s.stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	conn.SetReadLimit(1 << 20)
	deadline, _ := setup.Deadline()
	_ = conn.SetReadDeadline(deadline)
	if err = s.configure(global.Voice, opts, model); err != nil {
		s.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})
	return s, nil
}

func (s *realtimeSocket) configure(v config.VoiceConfig, opts RealtimeOptions, model string) error {
	e, err := s.Read()
	if err != nil {
		return err
	}
	if e.Type != "session.created" {
		return ErrRealtimeStopped
	}
	format := map[string]any{"type": "audio/pcm", "rate": 24000}
	input := map[string]any{"format": format, "turn_detection": nil}
	if len(opts.Tools) > 0 {
		input["transcription"] = map[string]string{"model": transcriber}
		if v.ListenMode() == config.VoiceListenTap {
			// We explicitly schedule responses after commit, so a tool result,
			// interruption or summary can't race an automatic response.create.
			input["turn_detection"] = map[string]any{"type": "server_vad", "create_response": false, "interrupt_response": false}
		}
	} else {
		opts.Tools = []RealtimeTool{}
	}
	session := map[string]any{
		"type": "realtime", "output_modalities": []string{"audio"},
		"instructions": opts.Instructions, "tools": opts.Tools,
		"audio": map[string]any{"input": input, "output": map[string]any{"format": format, "voice": opts.Voice}},
	}
	if err = s.write(map[string]any{"type": "session.update", "session": session}); err != nil {
		return err
	}
	e, err = s.Read()
	if err != nil {
		return err
	}
	if e.Type != "session.updated" || e.Session.Type != "realtime" || e.Session.Audio.Output.Voice != opts.Voice || (e.Session.Model != model && !strings.HasPrefix(e.Session.Model, model+"-20")) {
		return ErrRealtimeModel
	}
	return nil
}
