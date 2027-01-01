// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// voiceService implements VoiceService (spec_063_voice VOX-30, VOX-31):
// one conversation a workspace, its audio and events on Converse's stream,
// the person's audio and what the window shows waiting by SendVoice.
type voiceService struct{ s *Server }

// voices are the open conversations, by ID and by workspace.
type voices struct {
	mu   sync.Mutex
	byID map[string]*voiceConv
}

type voiceConv struct {
	id  string
	dir string
	v   *engine.Voice
	// ended is set by endVoices on one still starting (no v yet).
	ended       bool
	cancelStart context.CancelFunc
}

// ErrUnknownVoice is a conversation that has ended or never was.
var errUnknownVoice = errors.New("no such voice conversation: it has ended")

// voiceError is err with its reason (VOX-31).
func voiceError(err error) error {
	switch {
	case errors.Is(err, runtime.ErrRealtimeKey), errors.Is(err, runtime.ErrRealtimeEndpoint), errors.Is(err, runtime.ErrRealtimeModel), errors.Is(err, runtime.ErrRealtimeQuota), errors.Is(err, runtime.ErrRealtimeStopped):
		return apiError(connect.CodeFailedPrecondition, "VOICE_OPENAI", runtime.RealtimeProblem(err))
	case errors.Is(err, engine.ErrVoiceOff):
		return apiError(connect.CodeFailedPrecondition, "VOICE_OFF", err)
	case errors.Is(err, runtime.ErrVoiceNotSetUp):
		return apiError(connect.CodeFailedPrecondition, "VOICE_NOT_SET_UP", err)
	case errors.Is(err, runtime.ErrVoiceModel):
		return apiError(connect.CodeInvalidArgument, "VOICE_MODEL", err)
	case errors.Is(err, errUnknownVoice):
		return apiError(connect.CodeNotFound, "UNKNOWN_VOICE", err)
	}
	return toAPI(err)
}

func (h voiceService) DescribeVoice(ctx context.Context, r req[pb.DescribeVoiceRequest]) (*connect.Response[pb.DescribeVoiceResponse], error) {
	dir, err := scope(r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	global, cfg, err := h.voiceConfig(dir)
	if err != nil {
		return nil, invalid(err)
	}
	v := global.Voice
	// VOX-80/81: static catalog and global credentials, no paid probes.
	if v.EngineMode() == config.VoiceEngineOpenAI {
		out := &pb.DescribeVoiceResponse{
			Enabled: v.Enabled, Engine: v.EngineMode(), EngineInUse: v.EngineMode(), Backend: "openai",
			Listen: v.ListenMode(), Summaries: v.SummaryMode(), IdleMinutes: int32(v.Idle().Minutes()), BufferMs: int32(v.Buffer()),
			Model: cmp.Or(v.OpenAIModel, config.DefaultRealtimeModel), Voice: cmp.Or(v.OpenAIVoice, config.DefaultRealtimeVoice),
			Voices: config.RealtimeVoices, Models: config.RealtimeModels,
		}
		out.ModelInUse = out.Model
		if err := runtime.CheckOpenAIVoice(global); err != nil {
			out.NotSetUp = err.Error()
			out.OrgOff = errors.Is(err, runtime.ErrOwnProviderOff)
		}
		return ok(out)
	}
	out := describeVoiceBase(v)
	h.fillPersonalityVoice(dir, out)
	// The cloud engine's own needs (VOX-74), its sign-in tried only when
	// Settings asks for the models: that asks Google.
	if project, err := runtime.CloudVoiceProject(ctx, cfg, v.Enabled && r.Msg.ListModels && v.EngineMode() != config.VoiceEngineLive); err != nil {
		out.CloudNotSetUp = err.Error()
	} else {
		out.CloudProject = project
	}
	tuning := config.VoiceTuning{Locale: out.PersonalityLocale, Speed: out.PersonalitySpeed, Pitch: out.PersonalityPitch}
	out.EngineInUse = v.EngineFor(tuning, out.CloudNotSetUp == "")
	out.TextModelInUse = cmp.Or(v.TextModel, cfg.Suggestions.Model, cfg.Permissions.Auto.Model, cfg.ModelName())
	if v.EngineMode() == config.VoiceEngineCloud {
		// It needs no live model: what's missing is the cloud's.
		out.NotSetUp = out.CloudNotSetUp
		out.ModelInUse = out.TextModelInUse
		return ok(out)
	}
	populateLiveVoice(ctx, cfg, v, v.Enabled && r.Msg.ListModels, out)
	return ok(out)
}

func (h voiceService) voiceConfig(dir string) (global, effective *config.Config, err error) {
	global, err = config.Load(h.s.configDir)
	if err != nil {
		return nil, nil, err
	}
	effective = global
	if dir != "" && global.Voice.EngineMode() != config.VoiceEngineOpenAI {
		if wcfg, err := config.LoadWorkspace(h.s.configDir, dir); err == nil {
			effective = wcfg // the workspace's providers; [voice] stays the person's
			effective.Voice = global.Voice
		}
	}
	return global, effective, nil
}

func describeVoiceBase(v config.VoiceConfig) *pb.DescribeVoiceResponse {
	return &pb.DescribeVoiceResponse{
		Enabled: v.Enabled, Model: v.Model, Voice: v.Voice, Listen: v.ListenMode(), Summaries: v.SummaryMode(),
		IdleMinutes: int32(v.Idle().Minutes()), Voices: config.GeminiVoices,
		Noise: v.NoiseMode(), PauseMs: int32(v.Pause()), StartMs: int32(v.Start()), BufferMs: int32(v.Buffer()),
		Engine: v.EngineMode(), TextModel: v.TextModel, Language: v.Language, HearModel: v.HearModel, HearLocation: v.HearLocation,
		Locales: config.VoiceLocales,
	}
}

func (h voiceService) fillPersonalityVoice(dir string, out *pb.DescribeVoiceResponse) {
	if dir == "" {
		return
	}
	h.s.mu.Lock()
	w := h.s.workspaces[dir]
	h.s.mu.Unlock()
	if w != nil {
		p := w.Personality()
		out.PersonalityVoice, out.PersonalityLocale, out.PersonalitySpeed, out.PersonalityPitch = p.Voice, p.Locale, p.Speed, p.Pitch
	}
}

func populateLiveVoice(ctx context.Context, cfg *config.Config, v config.VoiceConfig, listModels bool, out *pb.DescribeVoiceResponse) {
	var liveNotSetUp string
	backend, err := runtime.VoiceBackend(ctx, cfg)
	if err != nil {
		liveNotSetUp = err.Error()
	} else {
		out.Backend = backend
		out.ModelInUse = v.Model
		if listModels {
			liveNotSetUp = populateLiveVoiceModels(ctx, cfg, out)
		}
	}
	// In auto mode, fall back to Cloud Voice when live isn't available
	// (e.g. under enterprise) and Google Cloud STT/TTS is set up.
	if v.EngineMode() == config.VoiceEngineAuto && liveNotSetUp != "" && out.CloudNotSetUp == "" {
		out.EngineInUse = config.VoiceEngineCloud
		if out.ModelInUse == "" {
			out.ModelInUse = out.TextModelInUse
		}
	}
	// Keep liveNotSetUp when listing models for Settings › Voice so it can
	// explain why live models are unavailable instead of showing an empty menu;
	// for readiness checks (ListModels == false), clear NotSetUp when Cloud
	// Voice is ready and selected.
	if out.EngineInUse == config.VoiceEngineCloud && !listModels {
		out.NotSetUp = ""
	} else {
		out.NotSetUp = liveNotSetUp
	}
}

func populateLiveVoiceModels(ctx context.Context, cfg *config.Config, out *pb.DescribeVoiceResponse) string {
	models, def, err := runtime.VoiceModels(ctx, cfg)
	if err != nil { // none answers: why, in Settings › Voice (VOX-06a)
		return err.Error()
	}
	out.Models = models
	if out.ModelInUse == "" {
		out.ModelInUse = "gemini/" + def
	}
	return ""
}

func (h voiceService) Converse(ctx context.Context, r req[pb.ConverseRequest], stream *connect.ServerStream[pb.ConverseResponse]) error {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return err
	}
	conv, err := h.s.voice.acquire(w.Dir())
	if err != nil {
		return err
	}
	defer h.s.voice.release(conv.id)

	events, push, closePush := newVoiceEventQueue()
	defer closePush()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	h.s.voice.mu.Lock()
	conv.cancelStart = cancel
	ended := conv.ended
	h.s.voice.mu.Unlock()
	if ended {
		return nil
	}
	tuned, err := sampleVoiceTuning(r.Msg, w.VoiceSettings().EngineMode())
	if err != nil {
		return invalid(err)
	}
	v, err := w.StartVoice(ctx, engine.VoiceOptions{SessionID: r.Msg.SessionId, SummaryOnly: r.Msg.SummaryOnly, SampleVoice: r.Msg.SampleVoice, SampleTuning: tuned, PreviewPersonalityText: r.Msg.PreviewPersonalityText, OnEvent: func(e engine.VoiceEvent) {
		if m := voiceEventProto(e); m != nil {
			push(m)
		}
	}})
	if err != nil {
		return voiceError(err)
	}
	defer v.Close()
	if h.s.voice.attach(conv, v) {
		return nil
	}
	// A reload can finish during the provider handshake, before attach.
	v.EndIfPersonalityChanged()
	if err := stream.Send(&pb.ConverseResponse{Started: &pb.VoiceStarted{Id: conv.id, Model: v.ModelID(), Voice: v.VoiceName(), Listen: v.ListenMode(), Engine: v.Engine()}}); err != nil {
		return nil
	}
	return streamVoiceEvents(ctx, stream, events)
}

// personalityChanged checks the live conversation after a workspace reload.
func (vs *voices) personalityChanged(dir string) {
	vs.mu.Lock()
	var v *engine.Voice
	for _, c := range vs.byID {
		if c.dir == dir {
			v = c.v
			break
		}
	}
	vs.mu.Unlock()
	if v != nil {
		v.EndIfPersonalityChanged()
	}
}

func (vs *voices) acquire(dir string) (*voiceConv, error) {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	if vs.byID == nil {
		vs.byID = map[string]*voiceConv{}
	}
	for _, c := range vs.byID {
		if c.dir == dir {
			return nil, apiError(connect.CodeFailedPrecondition, "VOICE_BUSY", errors.New("a voice conversation is already open in this workspace"))
		}
	}
	conv := &voiceConv{id: newID(), dir: dir}
	vs.byID[conv.id] = conv // held while it starts, so a second waits its turn
	return conv, nil
}

func (vs *voices) release(id string) {
	vs.mu.Lock()
	delete(vs.byID, id)
	vs.mu.Unlock()
}

// attach sets conv.v under the conversations' lock (which SendVoice and
// endVoices read it under) and reports whether voice was turned off while it
// started (security review service#3).
func (vs *voices) attach(conv *voiceConv, v *engine.Voice) bool {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	conv.v = v
	return conv.ended
}

// newVoiceEventQueue returns a bounded queue so events go out in order from
// the handler's goroutine alone.
func newVoiceEventQueue() (<-chan *pb.ConverseResponse, func(*pb.ConverseResponse), func()) {
	events := make(chan *pb.ConverseResponse, 512)
	var mu sync.Mutex
	closed := false
	push := func(m *pb.ConverseResponse) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		select {
		case events <- m:
		default:
			// Never silently lose a tool handoff, interruption or terminal
			// event. End a stalled stream instead of replaying queued work.
			closed = true
			for len(events) > 0 {
				select {
				case <-events:
				default:
				}
			}
			events <- &pb.ConverseResponse{Ended: "error"}
		}
	}
	closePush := func() {
		mu.Lock()
		closed = true
		mu.Unlock()
	}
	return events, push, closePush
}

func sampleVoiceTuning(msg *pb.ConverseRequest, engineName string) (*config.VoiceTuning, error) {
	if msg.SampleVoice == "" {
		return nil, nil
	}
	if engineName == config.VoiceEngineOpenAI {
		if !slices.Contains(config.RealtimeVoices, msg.SampleVoice) || msg.SampleTuned {
			return nil, runtime.ErrRealtimeModel
		}
		return nil, nil
	}
	if !slices.Contains(config.GeminiVoices, msg.SampleVoice) {
		return nil, fmt.Errorf("%q isn't one of Gemini's voices", msg.SampleVoice)
	}
	if !msg.SampleTuned {
		return nil, nil
	}
	tuned := &config.VoiceTuning{Locale: msg.SampleLocale, Speed: msg.SampleSpeed, Pitch: msg.SamplePitch}
	if err := tuned.Check(); err != nil {
		return nil, err
	}
	return tuned, nil
}

func streamVoiceEvents(ctx context.Context, stream *connect.ServerStream[pb.ConverseResponse], events <-chan *pb.ConverseResponse) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case m := <-events:
			if err := stream.Send(m); err != nil {
				return nil
			}
			if m.Ended != "" {
				return nil
			}
		}
	}
}

// voiceEventProto is e as the stream sends it.
func voiceEventProto(e engine.VoiceEvent) *pb.ConverseResponse {
	switch e.Kind {
	case "audio":
		return &pb.ConverseResponse{Audio: e.Audio, PlaybackId: e.PlaybackID}
	case "playback_sealed":
		return &pb.ConverseResponse{PlaybackId: e.PlaybackID, PlaybackSealed: true}
	case "heard":
		return &pb.ConverseResponse{Heard: &pb.VoiceText{Text: e.Text, Final: e.Final}}
	case "said":
		return &pb.ConverseResponse{Said: &pb.VoiceText{Text: e.Text, Final: e.Final}}
	case "state":
		return &pb.ConverseResponse{State: e.State}
	case "interrupted":
		return &pb.ConverseResponse{Interrupted: true, PlaybackId: e.PlaybackID}
	}
	return voiceActionEventProto(e)
}

func voiceActionEventProto(e engine.VoiceEvent) *pb.ConverseResponse {
	switch e.Kind {
	case "run_task":
		return &pb.ConverseResponse{RunTask: e.Text}
	case "steer":
		return &pb.ConverseResponse{Steer: e.Text}
	case "stop":
		return &pb.ConverseResponse{Stop: true}
	case "answer":
		return &pb.ConverseResponse{Answer: e.Text}
	case "approve":
		return &pb.ConverseResponse{Approve: &pb.VoiceApproval{Id: e.ID, Decision: e.Decision, CardGeneration: e.CardGeneration}}
	case "error":
		return &pb.ConverseResponse{Error: e.Text}
	case "end":
		return &pb.ConverseResponse{Ended: e.Text}
	}
	return nil
}

func (h voiceService) SendVoice(_ context.Context, r req[pb.SendVoiceRequest]) (*connect.Response[pb.SendVoiceResponse], error) {
	dir, err := scope(r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	vs := &h.s.voice
	vs.mu.Lock()
	conv := vs.byID[r.Msg.Id]
	var v *engine.Voice
	if conv != nil {
		v = conv.v
	}
	vs.mu.Unlock()
	if conv == nil || v == nil || conv.dir != dir {
		return nil, voiceError(errUnknownVoice)
	}
	switch {
	case r.Msg.End:
		v.Close()
	case r.Msg.PlaybackId != "":
		if r.Msg.PlaybackComplete {
			err = v.PlaybackComplete(r.Msg.PlaybackId, r.Msg.PlayedMs)
		} else {
			v.Played(r.Msg.PlaybackId, r.Msg.PlayedMs)
		}
	case r.Msg.Speaking != nil:
		err = v.ActivityForCard(*r.Msg.Speaking, r.Msg.CardGeneration)
	case r.Msg.Waiting != nil:
		wt := r.Msg.Waiting
		v.Waiting(engine.VoiceWaiting{ApprovalID: wt.ApprovalId, Approval: wt.Approval, CardGeneration: wt.CardGeneration, Question: wt.Question, Options: wt.Options})
	case len(r.Msg.Audio) > 0:
		err = v.Audio(r.Msg.Audio)
	}
	if err != nil {
		return nil, voiceError(err)
	}
	return ok(&pb.SendVoiceResponse{})
}

// endVoices ends every conversation when voice is turned off (VOX-02).
func (s *Server) endVoices() {
	s.voice.mu.Lock()
	var open []*engine.Voice
	for _, c := range s.voice.byID {
		if c.v != nil {
			open = append(open, c.v)
		} else {
			c.ended = true // still starting: it ends as it starts
			if c.cancelStart != nil {
				c.cancelStart()
			}
		}
	}
	s.voice.mu.Unlock()
	for _, v := range open {
		v.End("off")
	}
}
