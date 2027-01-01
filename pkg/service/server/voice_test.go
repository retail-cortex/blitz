// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/runtime/wirefake"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/gemini"
	"google.golang.org/genai"
)

const voiceWait = 5 * time.Second

// serveVoice starts a server whose workspaces' voices talk to a fake Live
// API, and returns its voice and config clients.
func serveVoice(t *testing.T) (pb.VoiceServiceClient, pb.ConfigServiceClient, *wirefake.Live) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/nonexistent")
	t.Chdir(t.TempDir())
	live := wirefake.NewLive(t, "test-key")
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{
			Model: runtime.NewMockLLM("gemini-3.8-flash"),
			NewVoiceModel: func(ctx context.Context, _ *config.Config) (*runtime.VoiceModel, error) {
				m, err := gemini.NewModel(ctx, "gemini-live-test", &genai.ClientConfig{APIKey: "test-key", Backend: genai.BackendGeminiAPI, HTTPOptions: genai.HTTPOptions{BaseURL: live.URL, APIVersion: "v1beta"}})
				return &runtime.VoiceModel{LLM: m, ID: "gemini-live-test", Backend: genai.BackendGeminiAPI}, err
			},
		})
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	return pb.NewVoiceServiceClient(http.DefaultClient, srv.URL), pb.NewConfigServiceClient(http.DefaultClient, srv.URL), live
}

func nextVoiceEvent(t *testing.T, stream *connect.ServerStreamForClient[pb.ConverseResponse]) *pb.ConverseResponse {
	t.Helper()
	got := make(chan *pb.ConverseResponse, 1)
	go func() {
		if stream.Receive() {
			got <- stream.Msg()
		} else {
			got <- nil
		}
	}()
	select {
	case m := <-got:
		require.NotNil(t, m, "the stream ended: %v", stream.Err())
		return m
	case <-time.After(voiceWait):
		t.Fatal("nothing on the stream")
		return nil
	}
}

func assertVoiceSendAndReceive(t *testing.T, ctx context.Context, voice pb.VoiceServiceClient, live *wirefake.Live, dir, voiceID string, stream *connect.ServerStreamForClient[pb.ConverseResponse]) {
	t.Helper()
	_, err := voice.SendVoice(ctx, connect.NewRequest(&pb.SendVoiceRequest{Workspace: dir, Id: voiceID, Audio: make([]byte, 640)}))
	require.NoError(t, err)
	live.Next("realtimeInput", voiceWait)
	speaking := true
	_, err = voice.SendVoice(ctx, connect.NewRequest(&pb.SendVoiceRequest{Workspace: dir, Id: voiceID, Speaking: &speaking}))
	require.NoError(t, err)
	_, err = voice.SendVoice(ctx, connect.NewRequest(&pb.SendVoiceRequest{Workspace: dir, Id: voiceID, Waiting: &pb.VoiceWaiting{ApprovalId: "ap1", Approval: "run make"}}))
	require.NoError(t, err)
	assert.Contains(t, fmt.Sprint(live.Next("clientContent", voiceWait)), "(the window shows it): run make.")

	live.Call("c1", "run_task", map[string]any{"request": "Run the tests."}, voiceWait)
	for m := nextVoiceEvent(t, stream); ; m = nextVoiceEvent(t, stream) {
		if m.RunTask != "" {
			assert.Equal(t, "Run the tests.", m.RunTask)
			break
		}
	}
	live.Say("On it.", []byte{1, 2})
	var said, audio bool
	for !said || !audio {
		m := nextVoiceEvent(t, stream)
		said = said || m.Said != nil && m.Said.Text == "On it."
		audio = audio || len(m.Audio) > 0
	}

	for name, call := range map[string]func() error{
		"unknown": func() error {
			return unary(voice.SendVoice, &pb.SendVoiceRequest{Workspace: dir, Id: "nope", Audio: []byte{1}})
		},
		"another workspace": func() error {
			return unary(voice.SendVoice, &pb.SendVoiceRequest{Workspace: t.TempDir(), Id: voiceID, Audio: []byte{1}})
		},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, "UNKNOWN_VOICE", reasonOf(call())) })
	}
}

// The voice through the service (spec_063_voice VOX-30, VOX-31, VOX-02):
// described off and not set up; refused while off; once on, one
// conversation a workspace, its audio up by SendVoice and its events down
// the stream; an unknown conversation is refused; turning voice off ends
// it at once.
func TestVoiceService(t *testing.T) {
	voice, cfg, live := serveVoice(t)
	ctx := context.Background()
	dir := t.TempDir()

	desc, err := voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.False(t, desc.Msg.Enabled)
	assert.Contains(t, desc.Msg.NotSetUp, "voice needs Google's Gemini")
	assert.Equal(t, "tap", desc.Msg.Listen)
	assert.Equal(t, "voice", desc.Msg.Summaries)
	assert.Equal(t, int32(5), desc.Msg.IdleMinutes)
	assert.Contains(t, desc.Msg.Voices, "Kore")

	err = streamErr(voice.Converse(ctx, connect.NewRequest(&pb.ConverseRequest{Workspace: dir, SessionId: "s"})))
	assert.Equal(t, "VOICE_OFF", reasonOf(err))

	_, err = cfg.SetConfigValue(ctx, connect.NewRequest(&pb.SetConfigValueRequest{Key: "voice.enabled", Value: "true"}))
	require.NoError(t, err)
	t.Setenv("GEMINI_API_KEY", "a-key")
	desc, err = voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.True(t, desc.Msg.Enabled)
	assert.Empty(t, desc.Msg.NotSetUp)
	assert.Equal(t, "gemini", desc.Msg.Backend)

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := voice.Converse(streamCtx, connect.NewRequest(&pb.ConverseRequest{Workspace: dir, SessionId: "s"}))
	require.NoError(t, err)
	started := nextVoiceEvent(t, stream).Started
	require.NotNil(t, started)
	assert.Equal(t, "gemini-live-test", started.Model)
	assert.Equal(t, "Kore", started.Voice)
	assert.Equal(t, "tap", started.Listen)
	live.Opened(voiceWait)

	err = streamErr(voice.Converse(ctx, connect.NewRequest(&pb.ConverseRequest{Workspace: dir, SessionId: "s"})))
	assert.Equal(t, "VOICE_BUSY", reasonOf(err), "one a workspace")

	assertVoiceSendAndReceive(t, ctx, voice, live, dir, started.Id, stream)

	_, err = cfg.SetConfigValue(ctx, connect.NewRequest(&pb.SetConfigValueRequest{Key: "voice.enabled", Value: "false"}))
	require.NoError(t, err)
	for m := nextVoiceEvent(t, stream); ; m = nextVoiceEvent(t, stream) {
		if m.Ended != "" {
			assert.Equal(t, "off", m.Ended, "off at once")
			break
		}
	}
}

// Each engine event has its place on the stream; an unknown one has none.
func TestVoiceEventProto(t *testing.T) {
	for kind, want := range map[string]*pb.ConverseResponse{
		"audio":           {Audio: []byte{1}},
		"playback_sealed": {PlaybackSealed: true},
		"heard":           {Heard: &pb.VoiceText{Text: "t", Final: true}},
		"said":            {Said: &pb.VoiceText{Text: "t", Final: true}},
		"state":           {State: "s"},
		"interrupted":     {Interrupted: true},
		"run_task":        {RunTask: "t"},
		"steer":           {Steer: "t"},
		"stop":            {Stop: true},
		"answer":          {Answer: "t"},
		"approve":         {Approve: &pb.VoiceApproval{Id: "i", Decision: "d", CardGeneration: 1}},
		"error":           {Error: "t"},
		"end":             {Ended: "t"},
	} {
		t.Run(kind, func(t *testing.T) {
			got := voiceEventProto(engine.VoiceEvent{Kind: kind, Text: "t", Final: true, State: "s", Audio: []byte{1}, ID: "i", Decision: "d", CardGeneration: 1})
			assert.Equal(t, want.String(), got.String())
		})
	}
	assert.Nil(t, voiceEventProto(engine.VoiceEvent{Kind: "nope"}))
}

// Settings › Personality › Voice's description lists the live models and the model in
// use (VOX-41); a sample needs one of Gemini's voices; each error has its
// reason (VOX-31).
func TestVoiceDescribeAndReasons(t *testing.T) {
	voice, cfg, live := serveVoice(t)
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"models":[{"name":"models/gemini-live-a","supportedGenerationMethods":["bidiGenerateContent"]},{"name":"models/gemini-x","supportedGenerationMethods":["generateContent"]}]}`)
	}))
	defer srv.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)
	t.Setenv("GEMINI_API_KEY", "a-key")
	t.Cleanup(runtime.UseLiveProbe(func(string) error { return nil })) // every listed live model answers
	_, err := cfg.SetConfigValue(ctx, connect.NewRequest(&pb.SetConfigValueRequest{Key: "voice.enabled", Value: "true"}))
	require.NoError(t, err)

	d, err := voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{ListModels: true}))
	require.NoError(t, err)
	assert.Equal(t, "normal", d.Msg.Noise, "the defaults (VOX-08)")
	assert.EqualValues(t, 20, d.Msg.BufferMs)
	// Config change forgets the live model cache so a subsequent DescribeVoice
	// probes again.
	probed := 0
	t.Cleanup(runtime.UseLiveProbe(func(string) error { probed++; return nil }))
	_, err = voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{ListModels: true}))
	require.NoError(t, err)
	assert.Equal(t, 1, probed)
	_, err = voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{ListModels: true}))
	require.NoError(t, err)
	assert.Equal(t, 1, probed, "cached before config change")
	for key, value := range map[string]string{"voice.noise": "noisy", "voice.pause_ms": "1500", "voice.buffer_ms": "250"} {
		_, err := cfg.SetConfigValue(ctx, connect.NewRequest(&pb.SetConfigValueRequest{Key: key, Value: value}))
		require.NoError(t, err, key)
	}
	_, err = voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{ListModels: true}))
	require.NoError(t, err)
	assert.Equal(t, 2, probed, "config change invalidated live cache")
	tuned, err := voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{}))
	require.NoError(t, err)
	assert.Equal(t, "noisy", tuned.Msg.Noise)
	assert.EqualValues(t, 1500, tuned.Msg.PauseMs)
	assert.EqualValues(t, 250, tuned.Msg.BufferMs)
	assert.Equal(t, []string{"gemini-live-a"}, d.Msg.Models)
	assert.Equal(t, "gemini/gemini-live-a", d.Msg.ModelInUse)
	_, err = voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{Workspace: "relative"}))
	assert.Equal(t, "INVALID_WORKSPACE", reasonOf(err))

	err = streamErr(voice.Converse(ctx, connect.NewRequest(&pb.ConverseRequest{Workspace: t.TempDir(), SampleVoice: "Bob"})))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	sample, err := voice.Converse(ctx, connect.NewRequest(&pb.ConverseRequest{Workspace: t.TempDir(), SampleVoice: "Puck"}))
	require.NoError(t, err)
	require.True(t, sample.Receive())
	assert.Equal(t, "Puck", sample.Msg().Started.Voice)
	live.Opened(voiceWait)
	live.Say("Hi.", []byte{1, 2})
	for sample.Receive() {
		if sample.Msg().Ended != "" {
			assert.Equal(t, "summary", sample.Msg().Ended)
		}
	}

	for want, err := range map[string]error{
		"VOICE_OFF":        engine.ErrVoiceOff,
		"VOICE_NOT_SET_UP": runtime.ErrVoiceNotSetUp,
		"VOICE_MODEL":      runtime.ErrVoiceModel,
		"UNKNOWN_VOICE":    errUnknownVoice,
	} {
		assert.Equal(t, want, reasonOf(voiceError(fmt.Errorf("wrapped: %w", err))))
	}
}

func serveCloudVoice(t *testing.T) (pb.VoiceServiceClient, pb.ConfigServiceClient, *[]config.VoiceTuning) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/nonexistent")
	t.Chdir(t.TempDir())
	var spoke []config.VoiceTuning
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		if _, err := engine.GetPersonality(config.OrgLayer{}, "nagatha"); err == nil {
			cfg.UI.Personality = "nagatha" // the person's default, once it's saved
		}
		return engine.Open(ctx, cfg, engine.Options{
			Model: runtime.NewMockLLM("gemini-3.8-flash"),
			NewModel: func(context.Context, *config.Config, string) (model.LLM, error) {
				return runtime.NewMockLLM("voice-text", genai.NewContentFromText("Hi.", genai.RoleModel)), nil
			},
			NewCloudVoice: func(context.Context, *config.Config) (*runtime.CloudVoice, error) {
				return runtime.NewCloudVoiceWith(func(_ context.Context, _ string, tn config.VoiceTuning) (runtime.SpeechStream, error) {
					spoke = append(spoke, tn)
					return &oneSpeech{audio: make(chan []byte, 4)}, nil
				}, nil), nil
			},
		})
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	return pb.NewVoiceServiceClient(http.DefaultClient, srv.URL), pb.NewConfigServiceClient(http.DefaultClient, srv.URL), &spoke
}

// The cloud engine through the service (spec_063_voice VOX-70, VOX-74,
// spec_064_personality PER-41): described with its settings, the locales
// its voices speak and what it's missing (Google Cloud's sign-in, not
// Gemini's); a personality's tuning saved, listed and described; a
// sample said in the tuning the editor has, refused when the voices
// can't speak it; and a conversation started says which engine it's on.
func TestVoiceCloudEngine(t *testing.T) {
	voice, cfg, spoke := serveCloudVoice(t)
	ctx := context.Background()
	dir := t.TempDir()

	d, err := voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{}))
	require.NoError(t, err)
	assert.Equal(t, "auto", d.Msg.Engine, "unless set")
	assert.Equal(t, "live", d.Msg.EngineInUse, "nothing tuned, and no Google Cloud")
	assert.NotEmpty(t, d.Msg.TextModelInUse, "falls back to cfg.ModelName() when text/suggestions/auto models are unset")
	assert.Contains(t, d.Msg.Locales, "en-GB")
	assert.Contains(t, d.Msg.CloudNotSetUp, "Google Cloud credentials", "said even on the live engine, for Settings")

	for key, value := range map[string]string{"voice.enabled": "true", "voice.engine": "cloud", "voice.language": "fr-CA", "voice.hear_model": "chirp_3", "voice.text_model": "gemini/gemini-3.8-flash"} {
		_, err := cfg.SetConfigValue(ctx, connect.NewRequest(&pb.SetConfigValueRequest{Key: key, Value: value}))
		require.NoError(t, err, key)
	}
	_, err = cfg.SavePersonality(ctx, connect.NewRequest(&pb.SavePersonalityRequest{Personality: &pb.Personality{Name: "nagatha", Text: "Poised.", Voice: "Aoede", Locale: "en-GB", Speed: 0.9, Pitch: -2}}))
	require.NoError(t, err)
	got, err := cfg.GetPersonality(ctx, connect.NewRequest(&pb.GetPersonalityRequest{Name: "nagatha"}))
	require.NoError(t, err)
	assert.Equal(t, "en-GB", got.Msg.Personality.Locale)
	assert.InDelta(t, 0.9, got.Msg.Personality.Speed, 1e-9)
	assert.InDelta(t, -2, got.Msg.Personality.Pitch, 1e-9)
	_, err = cfg.SavePersonality(ctx, connect.NewRequest(&pb.SavePersonalityRequest{Personality: &pb.Personality{Name: "fast", Text: "t", Speed: 5}}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	d, err = voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{Workspace: dir, ListModels: true}))
	require.NoError(t, err)
	assert.Equal(t, "cloud", d.Msg.Engine)
	assert.Equal(t, "cloud", d.Msg.EngineInUse)
	assert.Equal(t, "fr-CA", d.Msg.Language)
	assert.Equal(t, "chirp_3", d.Msg.HearModel)
	assert.Equal(t, "gemini/gemini-3.8-flash", d.Msg.ModelInUse, "its text model")
	assert.Equal(t, "gemini/gemini-3.8-flash", d.Msg.TextModelInUse)
	assert.Equal(t, d.Msg.CloudNotSetUp, d.Msg.NotSetUp, "what's missing is the cloud's, not a live model")
	assert.NotEmpty(t, d.Msg.NotSetUp)

	err = streamErr(voice.Converse(ctx, connect.NewRequest(&pb.ConverseRequest{Workspace: dir, SampleVoice: "Puck", SampleTuned: true, SampleSpeed: 9})))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "a tuning the voices can't speak")
	for _, tc := range []struct {
		name string
		req  *pb.ConverseRequest
		want config.VoiceTuning
	}{
		{"as the editor has it", &pb.ConverseRequest{Workspace: dir, SampleVoice: "Puck", SampleTuned: true, SampleLocale: "de-DE", SampleSpeed: 1.2, SamplePitch: 3}, config.VoiceTuning{Locale: "de-DE", Speed: 1.2, Pitch: 3}},
		{"as the workspace's personality tunes it", &pb.ConverseRequest{Workspace: dir, SampleVoice: "Puck"}, config.VoiceTuning{Locale: "en-GB", Speed: 0.9, Pitch: -2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			*spoke = nil
			sample, err := voice.Converse(ctx, connect.NewRequest(tc.req))
			require.NoError(t, err)
			require.True(t, sample.Receive(), "%v", sample.Err())
			assert.Equal(t, "cloud", sample.Msg().Started.Engine)
			assert.Equal(t, "voice-text", sample.Msg().Started.Model)
			ended := ""
			for sample.Receive() {
				ended += sample.Msg().Ended
			}
			assert.Equal(t, "summary", ended)
			require.Len(t, *spoke, 1)
			assert.Equal(t, tc.want, (*spoke)[0])
		})
	}
}

// In auto mode with Cloud Voice ready and Gemini Live unavailable,
// DescribeVoice reports EngineInUse == "cloud" and clears NotSetUp for
// readiness checks (ListModels == false), while preserving the live failure
// reason in NotSetUp when listing models for Settings (ListModels == true).
func TestVoiceDescribeAutoCloudPreservesLiveStatus(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("MODENV_PREFIX", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "proj-auto")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Chdir(t.TempDir())

	// Supply a service-account ADC file pointing at a local token endpoint so
	// both ListModels == false (no token request) and ListModels == true (token
	// request) succeed offline without hitting Google.
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"tok","token_type":"Bearer","expires_in":3600}`)
	}))
	t.Cleanup(tokenSrv.Close)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	adcPath := t.TempDir() + "/adc.json"
	adcBytes, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"project_id":   "proj-auto",
		"client_email": "test@proj-auto.iam.gserviceaccount.com",
		"private_key":  string(keyPEM),
		"token_uri":    tokenSrv.URL,
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(adcPath, adcBytes, 0o600))
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcPath)

	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{Model: runtime.NewMockLLM("gemini-3.8-flash")})
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	voice, cfgClient := pb.NewVoiceServiceClient(http.DefaultClient, srv.URL), pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()

	// Connect enterprise URL in settings so Gemini Live is off while Cloud Voice
	// (Google Cloud STT/TTS) stays ready.
	_, err = cfgClient.SetConfigValue(ctx, connect.NewRequest(&pb.SetConfigValueRequest{Key: "voice.enabled", Value: "true"}))
	require.NoError(t, err)
	_, err = cfgClient.SaveConfigFile(ctx, connect.NewRequest(&pb.SaveConfigFileRequest{
		Text: "[voice]\nenabled = true\n[enterprise]\nurl = \"https://blitz.example.com\"\n",
	}))
	require.NoError(t, err)

	ready, err := voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{ListModels: false}))
	require.NoError(t, err)
	assert.Equal(t, "auto", ready.Msg.Engine)
	assert.Equal(t, "cloud", ready.Msg.EngineInUse)
	assert.Empty(t, ready.Msg.CloudNotSetUp)
	assert.Equal(t, "proj-auto", ready.Msg.CloudProject)
	assert.Empty(t, ready.Msg.NotSetUp, "readiness check clears NotSetUp when Cloud Voice is ready")

	listed, err := voice.DescribeVoice(ctx, connect.NewRequest(&pb.DescribeVoiceRequest{ListModels: true}))
	require.NoError(t, err)
	assert.Equal(t, "cloud", listed.Msg.EngineInUse)
	assert.Empty(t, listed.Msg.CloudNotSetUp)
	assert.Contains(t, listed.Msg.NotSetUp, "your organization is your provider", "Settings preserves why live models aren't available")
}

// oneSpeech is a stream of speech that says each thing as two bytes.
type oneSpeech struct{ audio chan []byte }

func (o *oneSpeech) Say(string) error { o.audio <- []byte{1, 2}; return nil }
func (o *oneSpeech) Finish() error    { close(o.audio); return nil }
func (o *oneSpeech) Close()           {}
func (o *oneSpeech) Recv() ([]byte, error) {
	a, ok := <-o.audio
	if !ok {
		return nil, io.EOF
	}
	return a, nil
}

// VOX-80/81, SRV-01/03: no Google setup or paid checks; only a global key.
func TestVoiceOpenAIService(t *testing.T) {
	voice, cfg, _ := serveVoice(t)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENAI_BASE_URL", "")
	ctx := t.Context()
	dir := t.TempDir()
	_, authErr := config.SetAuth("", "", "openai", config.ProviderAuth{Method: "chatgpt"})
	require.NoError(t, authErr)
	for k, v := range map[string]string{"voice.enabled": "true", "voice.engine": "openai"} {
		_, err := cfg.SetConfigValue(ctx, connect.NewRequest(&pb.SetConfigValueRequest{Key: k, Value: v}))
		require.NoError(t, err)
	}
	req := connect.NewRequest(&pb.DescribeVoiceRequest{Workspace: dir, ListModels: true})
	d, err := voice.DescribeVoice(ctx, req)
	require.NoError(t, err)
	assert.Contains(t, d.Msg.NotSetUp, "API key")
	assert.Empty(t, d.Msg.CloudNotSetUp)
	assert.Equal(t, "openai", d.Msg.EngineInUse)
	assert.Equal(t, "marin", d.Msg.Voice)
	assert.Equal(t, "gpt-realtime", d.Msg.ModelInUse)
	err = streamErr(voice.Converse(ctx, connect.NewRequest(&pb.ConverseRequest{Workspace: dir, SampleVoice: "cedar"})))
	assert.Equal(t, "VOICE_OPENAI", reasonOf(err))
	t.Setenv("OPENAI_API_KEY", "test-key")
	d, err = voice.DescribeVoice(ctx, req)
	require.NoError(t, err)
	assert.Empty(t, d.Msg.NotSetUp)
	for _, sample := range []*pb.ConverseRequest{{SampleVoice: "Kore"}, {SampleVoice: "marin", SampleTuned: true}} {
		_, err := sampleVoiceTuning(sample, "openai")
		assert.ErrorIs(t, err, runtime.ErrRealtimeModel)
	}
	for _, kind := range []string{"audio", "interrupted"} {
		assert.Equal(t, "item", voiceEventProto(engine.VoiceEvent{Kind: kind, PlaybackID: "item"}).PlaybackId)
	}
}

func TestRealtimeOffDuringStartup(t *testing.T) {
	s := &Server{}
	c, err := s.voice.acquire("w")
	require.NoError(t, err)
	defer s.voice.release(c.id)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.cancelStart = cancel
	_, err = s.voice.acquire("w")
	assert.Equal(t, "VOICE_BUSY", reasonOf(err))
	s.endVoices()
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
	assert.True(t, s.voice.attach(c, nil))
}

// VOX-82/84: real Connect stream and unary feedback, with the socket replaced.
type realtimeStream struct {
	ctx context.Context
	in  chan runtime.RealtimeEvent
	out chan runtime.RealtimeCommand
}

func (s *realtimeStream) Close() {}
func (s *realtimeStream) Send(c runtime.RealtimeCommand) error {
	select {
	case s.out <- c:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}
func (s *realtimeStream) Read() (runtime.RealtimeEvent, error) {
	select {
	case e := <-s.in:
		return e, nil
	case <-s.ctx.Done():
		return runtime.RealtimeEvent{}, s.ctx.Err()
	}
}
func (s *realtimeStream) next(t *testing.T, kind string) runtime.RealtimeCommand {
	t.Helper()
	select {
	case c := <-s.out:
		require.Equal(t, kind, c.Kind)
		return c
	case <-time.After(voiceWait):
		t.Fatal("missing " + kind)
		return runtime.RealtimeCommand{}
	}
}

func TestRealtimeConnect(t *testing.T) {
	prefix, dir := t.TempDir(), t.TempDir()
	t.Setenv("MODENV_PREFIX", prefix)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	for k, val := range map[string]string{"voice.enabled": "true", "voice.engine": "openai", "voice.openai_voice": "cedar"} {
		_, err := config.SetValue(prefix, "", k, val)
		require.NoError(t, err)
	}
	fake := &realtimeStream{in: make(chan runtime.RealtimeEvent, 4), out: make(chan runtime.RealtimeCommand, 4)}
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Dir = prefix
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{Model: runtime.NewMockLLM("test"), NewOpenAIVoice: func(ctx context.Context, _ *config.Config, _ runtime.RealtimeOptions) (runtime.RealtimeSession, error) {
			fake.ctx = ctx
			return fake, nil
		}})
	})
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	defer s.Close()
	client := pb.NewVoiceServiceClient(http.DefaultClient, srv.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := client.Converse(ctx, connect.NewRequest(&pb.ConverseRequest{Workspace: dir, SessionId: "test"}))
	require.NoError(t, err)
	defer stream.Close()
	start := nextVoiceEvent(t, stream).Started
	require.NotNil(t, start)
	assert.Equal(t, "openai", start.Engine)
	assert.Equal(t, "cedar", start.Voice)
	send := func(msg *pb.SendVoiceRequest) {
		t.Helper()
		msg.Workspace = dir
		msg.Id = start.Id
		_, err := client.SendVoice(ctx, connect.NewRequest(msg))
		require.NoError(t, err)
	}
	send(&pb.SendVoiceRequest{Audio: make([]byte, 3200)})
	fake.next(t, "audio")
	fake.in <- runtime.RealtimeEvent{Type: "input_audio_buffer.committed"}
	fake.next(t, "respond")
	created := runtime.RealtimeEvent{Type: "response.created"}
	created.Response.ID = "r"
	fake.in <- created
	fake.in <- runtime.RealtimeEvent{Type: "response.output_audio.delta", ResponseID: "r", ItemID: "item", PCM: make([]byte, 4800)}
	assert.Equal(t, "item", nextVoiceEvent(t, stream).PlaybackId)
	fake.in <- runtime.RealtimeEvent{Type: "input_audio_buffer.speech_started"}
	fake.next(t, "cancel")
	interrupted := nextVoiceEvent(t, stream)
	assert.True(t, interrupted.Interrupted)
	send(&pb.SendVoiceRequest{PlaybackId: interrupted.PlaybackId, PlayedMs: 31})
	assert.Equal(t, 31, fake.next(t, "truncate").PlayedMS)
	// PER-30: changing the effective personality closes the old stream.
	settings := pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
	_, err = settings.SetConfigValue(ctx, connect.NewRequest(&pb.SetConfigValueRequest{Key: "ui.personality", Value: "direct"}))
	require.NoError(t, err)
	assert.Equal(t, "personality_changed", nextVoiceEvent(t, stream).Ended)
}
