// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/session"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/runner"
	adksession "google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/genai"
)

// Voice (spec_063_voice): a spoken conversation with the voice agent,
// over OpenAI Realtime, a Gemini Live model or, with [voice] engine = "cloud", Google
// Cloud's Speech-to-Text, a text model and Text-to-Speech
// (voicecloud.go, VOX-70). The agent's only tools hand work to the window: the window
// runs it as a typed message, so approvals, the sandbox and Changes apply
// as they do to typing (VOX-11). What it says about finished work comes
// from the turn's facts, collected here as the turn runs (VOX-17).

// ErrVoiceOff is voice used while [voice] enabled is false (VOX-02).
var ErrVoiceOff = errors.New("voice is off: turn it on in Settings › Personality › Voice")

// VoiceEvent is what a voice conversation tells the window (VOX-30).
type VoiceEvent struct {
	// Kind is "audio" (Audio: the voice's 24 kHz PCM), "heard" and "said"
	// (Text, a transcript's next piece; Final ends a line), "state"
	// (State: listening, speaking), "interrupted", the window's work:
	// "run_task", "steer" (Text), "stop", "answer" (Text, a question's
	// answer), "approve" (ID, Decision once or deny); "error" (Text) and
	// "end" (Text: why: closed, idle, goodbye, off, error).
	Kind           string
	Text           string
	Final          bool
	State          string
	Audio          []byte
	PlaybackID     string
	ID             string
	Decision       string
	CardGeneration uint32
}

// VoiceWaiting is what the window says is waiting on the person (VOX-13):
// an approval showing, a question asked.
type VoiceWaiting struct {
	// ApprovalID and Approval are the approval card showing ("" for none):
	// its ID and what it wants, in plain words.
	ApprovalID, Approval string
	CardGeneration       uint32 // desktop display generation (VOX-83)
	// Question and Options are a question the agent asked.
	Question string
	Options  []string
}

// VoiceOptions are a conversation's: the session it's about and where its
// events go (called from one goroutine at a time).
type VoiceOptions struct {
	SessionID string
	OnEvent   func(VoiceEvent)
	// SummaryOnly speaks the session's last turn's summary and ends
	// (summaries = "always" without a conversation open, VOX-17).
	SummaryOnly bool
	// SampleVoice says a short sample in that voice and ends (Settings ›
	// Voice's Play, VOX-41).
	SampleVoice string
	// SampleTuning is how the sample's voice is tuned, with the cloud
	// engine (the personality editor's Play, PER-41); nil: as the
	// workspace's personality tunes it.
	SampleTuning *config.VoiceTuning
	// PreviewPersonalityText speaks a single Try answer (PER-30); nil is not a preview.
	PreviewPersonalityText *string
}

// voiceLink is what carries a conversation to its model and back: a
// Gemini Live session, or the cloud engine's pipeline. What comes back
// reaches the Voice through heardPiece, saidPiece, turnDone and fail.
type voiceLink interface {
	// audio is the person's 16 kHz PCM.
	audio(pcm []byte) error
	// activity is the person starting or stopping speaking (hold to talk).
	activity(start bool) error
	// tell is a message for the voice to act on and answer aloud.
	tell(text string) error
	close()
}

// liveLink is a Gemini Live session.
type liveLink struct{ s agent.LiveSession }

func (l liveLink) audio(pcm []byte) error {
	return l.s.Send(agent.LiveRequest{RealtimeInput: &genai.Blob{MIMEType: "audio/pcm;rate=16000", Data: pcm}})
}

func (l liveLink) activity(start bool) error {
	if start {
		return l.s.Send(agent.LiveRequest{RealtimeInput: &genai.ActivityStart{}})
	}
	return l.s.Send(agent.LiveRequest{RealtimeInput: &genai.ActivityEnd{}})
}

func (l liveLink) tell(text string) error {
	return l.s.Send(agent.LiveRequest{Content: genai.NewContentFromText(text, genai.RoleUser)})
}

func (l liveLink) close() { _ = l.s.Close() }

// Voice is a live conversation (one at a time per window, VOX-15).
type Voice struct {
	w           *Workspace
	opts        VoiceOptions
	cfg         config.VoiceConfig
	model       *runtime.VoiceModel
	link        voiceLink
	engine      string // resolved engine; never Automatic
	openAIStyle string // framed personality used at session setup
	cancel      context.CancelFunc
	done        chan struct{}
	idleFor     time.Duration // under mu

	mu        sync.Mutex
	waiting   VoiceWaiting
	cardEpoch uint64          // changes even if a previously displayed card returns
	heard     strings.Builder // what the person said since the voice last answered
	said      strings.Builder // what the voice is saying
	lastHeard string          // the person's last whole line since the approval showing appeared
	decided   string          // the approval the voice answered, so its going isn't news
	handed    bool            // a run_task this conversation handed over, not yet ended
	active    time.Time       // the last thing said or done
	ending    string          // why, once the voice said goodbye
	closed    bool
	unwatch   func()
}

const spokenPermission = "Call answer with their words only after they clearly say yes or no. A spoken yes allows it once; for anything broader, they click."

// voicePrompt is the voice agent's instructions (VOX-10).
const voicePrompt = `You are Blitz, talking with the person who works in this workspace. Speak as yourself, always in the first person: "I'm looking into the details", "I found three failing tests", "I need your OK to run this". Never mention an agent, a subagent, a tool or handing anything off: the work is yours.

- Keep every reply short: one or two sentences, unless they ask for more. You are heard, not read: no lists, no Markdown, no code read aloud; say file names plainly.
- You only know what's in the workspace by working on it. Anything that needs reading files, explaining the project, running commands, searching or changing something, you start by calling run_task, its request a clear, complete written request (what to do, where, and how to know it's done). Call run_task first, before you say anything about it; once it returns ok, say in a few words that you're on it ("I'm looking into that now"). Never say you're on something unless run_task returned ok in this turn. While the work runs, more for it goes through steer (its request); "stop" or "cancel" is stop.
- Don't make up what you haven't found: for where the work stands, call status; for what was said earlier in the conversation, recent.
- When you need the person's permission to do something (yours, or part of your work running in the background), ask "I need permission to …, may I?", saying what it does in a few plain words ("read the recipes table", "run the tests", "change the cart page"), never reading out the command, SQL or code: the window shows it. ` + spokenPermission + `
- When you have a question for the person, ask it with its options, then call answer with their choice.
- Messages that start with [Blitz] are notes to you, not from the person: act on them and tell the person in your own words, in the first person. Never read a note out, nor a tool's name or an ID. When your work ends, the note has what you found: give the gist of it (answer their question from it), and never say you found nothing unless it says so.
- When the person says they're done ("stop listening", "goodbye", "that's all"), say a short goodbye and call end_conversation.`

// StartVoice opens a voice conversation about a session (VOX-07, VOX-10):
// ErrVoiceOff with voice off, runtime.ErrVoiceNotSetUp without Gemini,
// runtime.ErrVoiceModel for a model that isn't live.
func (w *Workspace) StartVoice(ctx context.Context, opts VoiceOptions) (*Voice, error) {
	cfg := w.voiceSettings()
	if !cfg.Voice.Enabled {
		return nil, ErrVoiceOff
	}
	v := &Voice{w: w, opts: opts, cfg: cfg.Voice, engine: config.VoiceEngineLive, done: make(chan struct{}), idleFor: cfg.Voice.Idle(), active: time.Now()}
	if v.opts.OnEvent == nil {
		v.opts.OnEvent = func(VoiceEvent) {}
	}
	if opts.SampleVoice != "" {
		opts.SummaryOnly = true // one thing said, then the end
		v.opts.SummaryOnly = true
	}
	var cloud *runtime.CloudVoice
	var m *runtime.VoiceModel
	var err error
	triedCloud := false
	// The engine (VOX-70a): the one set; left to auto, the cloud's when
	// the voice is tuned and Google Cloud is set up, which is found by
	// trying it, and a live model otherwise (falling back to the cloud
	// engine with the configured/enterprise text model when no live model
	// is available).
	mode := cfg.Voice.EngineMode()
	if text := opts.PreviewPersonalityText; text != nil {
		if mode != config.VoiceEngineOpenAI || opts.SampleVoice != "" || opts.SessionID != "" || opts.SampleTuning != nil {
			return nil, &api.InvalidSettingError{Err: errors.New("personality preview requires an output-only OpenAI Realtime session")}
		}
		if strings.TrimSpace(*text) != "" {
			if err := CheckPersonality(api.Personality{Name: "try", Text: *text}); err != nil {
				return nil, &api.InvalidSettingError{Err: err}
			}
		}
		v.opts.SummaryOnly = true
	}
	if mode == config.VoiceEngineOpenAI {
		return v.startOpenAI(ctx, cfg)
	}
	if mode == config.VoiceEngineCloud || (mode == config.VoiceEngineAuto && !v.tuning().Plain()) {
		triedCloud = true
		m, cloud, err = w.cloudVoice(ctx, cfg)
		switch {
		case err == nil:
			v.engine = config.VoiceEngineCloud
		case mode == config.VoiceEngineAuto && errors.Is(err, runtime.ErrVoiceNotSetUp):
			slog.InfoContext(ctx, "voice: the personality's tuning needs the Google Cloud engine, which isn't set up; speaking with a live model", "logger", "voice", "why", err)
		default:
			return nil, err
		}
	}
	if cloud == nil {
		newModel := w.newVoiceModel
		if newModel == nil {
			newModel = runtime.NewVoiceModel
		}
		if m, err = newModel(ctx, cfg); err != nil {
			if mode == config.VoiceEngineAuto && !triedCloud && (errors.Is(err, runtime.ErrVoiceNotSetUp) || errors.Is(err, runtime.ErrNoLiveModel)) {
				if cm, cc, cerr := w.cloudVoice(ctx, cfg); cerr == nil {
					m, cloud = cm, cc
					v.engine = config.VoiceEngineCloud
					err = nil
				} else {
					slog.InfoContext(ctx, "voice: live model unavailable and Google Cloud engine isn't set up", "logger", "voice", "live_err", err, "cloud_err", cerr)
				}
			}
			if err != nil {
				return nil, err
			}
		}
	}
	v.model = m
	started := false
	defer func() {
		if !started && cloud != nil {
			cloud.Close()
		}
	}()
	tools, err := v.tools()
	if err != nil {
		return nil, err
	}
	instruction := v.instructions(cfg)
	a, err := llmagent.New(llmagent.Config{
		Name:                "voice",
		Description:         "Blitz's voice",
		Model:               m.LLM,
		InstructionProvider: func(agent.ReadonlyContext) (string, error) { return instruction, nil },
		Tools:               tools,
		// Each call is logged at debug, with what it returned (VOX-33).
		AfterToolCallbacks: []llmagent.AfterToolCallback{func(_ agent.Context, t tool.Tool, args, result map[string]any, err error) (map[string]any, error) {
			slog.Debug("voice tool", "logger", "voice", "tool", t.Name(), "args", args, "result", result, "error", err)
			return nil, nil
		}},
	})
	if err != nil {
		return nil, err
	}
	r, err := runner.New(runner.Config{AppName: "blitz-voice", Agent: a, SessionService: adksession.InMemoryService(), AutoCreateSession: true})
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	v.cancel = cancel
	var events func(func(*adksession.Event, error) bool)
	if cloud != nil {
		link, err := newCloudLink(runCtx, v, cloud, r)
		if err != nil {
			cancel()
			return nil, err
		}
		v.link = link
	} else {
		live, evs, err := r.RunLive(runCtx, "person", "voice-"+opts.SessionID, runtime.VoiceLiveConfig(v.voiceName(), cfg.Voice))
		if err != nil {
			cancel()
			return nil, err
		}
		v.link, events = liveLink{live}, evs
	}
	started = true
	return v.begin(runCtx, func() {
		if events != nil {
			go v.loop(runCtx, events)
		}
	})
}

func (v *Voice) instructions(cfg *config.Config) string {
	prompt := voicePrompt
	style := ""
	if v.engine == config.VoiceEngineOpenAI {
		if text := v.opts.PreviewPersonalityText; text != nil {
			return tryPersonalityPrompt + framedPersonality(api.Personality{Name: "try", Text: *text})
		}
		style = v.openAIStyle
		permission := "Permissions require a click in the window. Use answer only for questions."
		if v.cfg.ListenMode() == config.VoiceListenHold {
			permission = spokenPermission + " Ask them to begin a new hold after the card appears, or click. If answer says to click, leave the card for a click."
		}
		prompt = strings.Replace(prompt, spokenPermission, permission, 1)
	} else {
		style = framedPersonality(v.w.Personality())
	}
	return prompt + v.written() + v.context() + style + aboutPerson(cfg.Profile)
}

// EndIfPersonalityChanged retires an OpenAI conversation with stale instructions (PER-30).
func (v *Voice) EndIfPersonalityChanged() {
	if v.engine == config.VoiceEngineOpenAI && !v.opts.SummaryOnly && v.openAIStyle != framedPersonality(v.w.Personality()) {
		v.End("personality_changed")
	}
}

func (v *Voice) begin(runCtx context.Context, listen func()) (*Voice, error) {
	opts := v.opts
	if !opts.SummaryOnly {
		v.unwatch = v.w.watchTurns(opts.SessionID, v.turnEnded)
	}
	slog.InfoContext(runCtx, "voice conversation started", "logger", "voice", "session", opts.SessionID, "engine", v.engine, "model", v.model.ID, "summary_only", opts.SummaryOnly)
	listen()
	if !opts.SummaryOnly {
		go v.idleWatch(runCtx)
	} else if err := v.tell(v.firstWords()); err != nil {
		v.end("error")
		return nil, err
	}
	return v, nil
}

// voiceSettings are the person's settings, which voice reads (VOX-04: a
// workspace's can't change them), with the workspace's providers.
func (w *Workspace) voiceSettings() *config.Config {
	cfg := *w.settings()
	if global, err := config.Load(w.cfg.Dir); err == nil {
		if global.Voice.EngineMode() == config.VoiceEngineOpenAI {
			return global
		}
		cfg.Voice, cfg.Profile = global.Voice, global.Profile
	} else {
		cfg.Voice = config.VoiceConfig{}
	}
	return &cfg
}

// voiceName is the voice spoken in: a sample's, else the personality's,
// else [voice] voice's, else the default (spec_064_personality PER-40).
func (v *Voice) voiceName() string {
	if v.engine == config.VoiceEngineOpenAI {
		return cmp.Or(v.opts.SampleVoice, v.cfg.OpenAIVoice, config.DefaultRealtimeVoice)
	}
	return cmp.Or(v.opts.SampleVoice, v.w.Personality().Voice, v.cfg.Voice, config.DefaultVoice)
}

// sampleLine is what Play says (VOX-41).
const sampleLine = "[Blitz] Say exactly this, warmly: Hi, I'm Blitz. Tell me what you'd like done, and I'll get to work on it."

// firstWords is what a one-thing conversation says: a sample, or the last
// turn's summary.
func (v *Voice) firstWords() string {
	if v.opts.PreviewPersonalityText != nil {
		return TryQuestion
	}
	if v.opts.SampleVoice != "" {
		return sampleLine
	}
	return v.summaryRequest(v.w.lastTurnFacts(v.opts.SessionID))
}

// context is what the voice knows of where it is (VOX-10).
func (v *Voice) context() string {
	st := v.w.Settings()
	language := "Reply in the language the person speaks."
	if v.engine == config.VoiceEngineCloud {
		// A Text-to-Speech voice speaks one locale's language (VOX-71).
		language = fmt.Sprintf("Always reply in the language of the locale %s, whatever language you're spoken to in: your voice speaks only that.", v.speaksIn())
	}
	return fmt.Sprintf("\n\n## Where you are\nThe workspace is %q. Its agent is %q, on %s. %s", filepath.Base(v.w.Dir()), st.Agent, st.Model.Name, language)
}

// Audio sends the person's 16 kHz PCM.
func (v *Voice) Audio(pcm []byte) error { return v.link.audio(pcm) }

// Activity says the person started (true) or stopped speaking, with
// listen = "hold" (VOX-07).
func (v *Voice) Activity(start bool) error {
	v.touch()
	return v.link.activity(start)
}

// Waiting is what the window shows waiting on the person; a new approval
// or question is said (VOX-13, VOX-17).
func (v *Voice) Waiting(now VoiceWaiting) {
	if v.opts.SummaryOnly {
		return
	}
	v.closeHeard()
	v.mu.Lock()
	before := v.waiting
	v.waiting = now
	changed := now.ApprovalID != before.ApprovalID || now.Approval != before.Approval || now.CardGeneration != before.CardGeneration
	settled := before.ApprovalID != "" && now.ApprovalID != before.ApprovalID && v.decided != before.ApprovalID
	if changed {
		v.cardEpoch++
		// A yes said before this card showed isn't a yes to it.
		v.lastHeard = ""
	}
	v.mu.Unlock()
	if settled {
		v.tellQuietly(fmt.Sprintf("[Blitz] The person answered the permission to %s in the window: don't ask about it.", before.Approval))
	}
	switch {
	case now.ApprovalID != "" && now.ApprovalID != before.ApprovalID:
		if v.engine == config.VoiceEngineOpenAI && v.cfg.ListenMode() != config.VoiceListenHold {
			v.tellQuietly("[Blitz] Ask the person to review the permission card and click to approve or deny in the window.")
			return
		}
		v.tellQuietly(fmt.Sprintf("[Blitz] You need the person's permission before you go on. The action, for you only (the window shows it): %s. Ask them what it does in a few plain words, never the command, SQL, code or a long path itself: \"I need permission to read the recipes table, may I?\", \"I need permission to run the tests, may I?\"", now.Approval))
	case now.Question != "" && now.Question != before.Question:
		v.tellQuietly(fmt.Sprintf("[Blitz] You have a question for the person: %s%s. Ask it.", now.Question, optionsText(now.Options)))
	}
}

func optionsText(opts []string) string {
	if len(opts) == 0 {
		return ""
	}
	return " (options: " + strings.Join(opts, "; ") + ")"
}

// Close ends the conversation (VOX-14).
func (v *Voice) Close() { v.end("closed") }

// End ends it for a reason ("off": voice was turned off, VOX-02).
func (v *Voice) End(why string) { v.end(why) }

// ModelID is the model it talks with: the live model, or the cloud
// engine's text model.
func (v *Voice) ModelID() string { return v.model.ID }

// ListenMode is the microphone mode negotiated at startup, not a later edit.
func (v *Voice) ListenMode() string { return v.cfg.ListenMode() }

// Engine is how it hears and speaks, after resolving Automatic.
func (v *Voice) Engine() string { return v.engine }

// VoiceName is the voice it speaks in.
func (v *Voice) VoiceName() string { return v.voiceName() }

// VoiceSettings are the person's [voice] settings (VOX-04).
func (w *Workspace) VoiceSettings() config.VoiceConfig { return w.voiceSettings().Voice }

// Done is closed when the conversation has ended.
func (v *Voice) Done() <-chan struct{} { return v.done }

func (v *Voice) end(why string) {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.closed = true
	unwatch := v.unwatch
	v.mu.Unlock()
	if unwatch != nil {
		unwatch()
	}
	v.flush()
	v.link.close()
	v.cancel()
	v.opts.OnEvent(VoiceEvent{Kind: "end", Text: why})
	slog.Info("voice conversation ended", "logger", "voice", "session", v.opts.SessionID, "why", why)
	close(v.done)
}

func (v *Voice) touch() {
	v.mu.Lock()
	v.active = time.Now()
	v.mu.Unlock()
}

// idleWatch ends a quiet conversation with nothing running (VOX-14).
func (v *Voice) idleWatch(ctx context.Context) {
	v.mu.Lock()
	idle := v.idleFor
	v.mu.Unlock()
	tick := time.NewTicker(max(min(idle/4, 15*time.Second), 10*time.Millisecond))
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			v.mu.Lock()
			quiet := time.Since(v.active) >= v.idleFor // under v.mu
			v.mu.Unlock()
			if quiet && !v.w.turnRunning(v.opts.SessionID) {
				v.end("idle")
				return
			}
		}
	}
}

// loop turns the live events into the window's (VOX-30).
func (v *Voice) loop(ctx context.Context, events func(func(*adksession.Event, error) bool)) {
	for ev, err := range events {
		if err != nil {
			if ctx.Err() == nil {
				v.fail(err)
			}
			return
		}
		if ev == nil {
			continue
		}
		v.event(ev)
	}
	v.end(cmp.Or(v.goodbye(), "closed"))
}

// fail ends the conversation over err, saying why (VOX-24).
func (v *Voice) fail(err error) {
	slog.Warn("voice conversation failed", "logger", "voice", "engine", v.engine, "error", err)
	v.opts.OnEvent(VoiceEvent{Kind: "error", Text: v.errorText(err)})
	v.end("error")
}

func (v *Voice) goodbye() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.ending
}

func (v *Voice) event(ev *adksession.Event) {
	r := ev.LLMResponse
	if !r.Partial && (r.InputTranscription != nil || r.OutputTranscription != nil) {
		// ADK repeats a turn's whole transcript, finished, after its
		// pieces: the pieces are kept already.
		return
	}
	if t := r.InputTranscription; t != nil && t.Text != "" {
		v.heardPiece(t.Text, t.Finished)
	}
	if t := r.OutputTranscription; t != nil && t.Text != "" {
		v.saidPiece(t.Text)
	}
	if r.Content != nil {
		for _, p := range r.Content.Parts {
			if p != nil && p.InlineData != nil && strings.HasPrefix(p.InlineData.MIMEType, "audio/") {
				v.opts.OnEvent(VoiceEvent{Kind: "audio", Audio: p.InlineData.Data})
			}
		}
	}
	if r.Interrupted {
		v.opts.OnEvent(VoiceEvent{Kind: "interrupted"})
	}
	if r.UsageMetadata != nil {
		slog.Debug("voice usage", "logger", "voice", "model", v.model.ID, "input_tokens", r.UsageMetadata.PromptTokenCount, "output_tokens", r.UsageMetadata.CandidatesTokenCount)
	}
	if r.TurnComplete || r.Interrupted {
		v.turnDone()
	}
}

// heardPiece is the next of what the person says.
func (v *Voice) heardPiece(text string, finished bool) {
	v.touch()
	v.mu.Lock()
	v.heard.WriteString(text)
	v.mu.Unlock()
	v.opts.OnEvent(VoiceEvent{Kind: "heard", Text: text, Final: finished})
}

// saidPiece is the next of what the voice says: its first ends the
// person's line.
func (v *Voice) saidPiece(text string) {
	v.touch()
	v.mu.Lock()
	first := v.said.Len() == 0
	v.said.WriteString(text)
	v.mu.Unlock()
	if first {
		v.closeHeard()
		v.opts.OnEvent(VoiceEvent{Kind: "state", State: "speaking"})
	}
	v.opts.OnEvent(VoiceEvent{Kind: "said", Text: text})
}

// turnDone is the voice having said its piece, or been spoken over: what
// was said is kept, and a goodbye or the one thing it was opened to say
// ends the conversation.
func (v *Voice) turnDone() {
	v.flush()
	v.opts.OnEvent(VoiceEvent{Kind: "state", State: "listening"})
	if why := v.goodbye(); why != "" || v.opts.SummaryOnly {
		go v.end(cmp.Or(why, "summary"))
	}
}

// closeHeard ends the person's line: kept for the record and for VOX-13's
// check of a spoken yes.
func (v *Voice) closeHeard() {
	v.mu.Lock()
	line := strings.TrimSpace(v.heard.String())
	v.heard.Reset()
	if line != "" {
		v.lastHeard = line
	}
	v.mu.Unlock()
	if line != "" {
		v.opts.OnEvent(VoiceEvent{Kind: "heard", Final: true})
		v.record("user", line)
	}
}

// flush keeps what was said on both sides (VOX-16).
func (v *Voice) flush() {
	v.closeHeard()
	v.mu.Lock()
	said := strings.TrimSpace(v.said.String())
	v.said.Reset()
	v.mu.Unlock()
	if said != "" {
		v.opts.OnEvent(VoiceEvent{Kind: "said", Final: true})
		v.record("model", said)
	}
}

func (v *Voice) record(role, text string) {
	if v.opts.SessionID == "" {
		return
	}
	v.w.appendIn(v.w.storage, v.opts.SessionID, nil, session.Message{Role: role, Content: text, Kind: session.KindSpoken})
}

// tell sends Blitz's own message to the voice ([Blitz] …), which it says.
func (v *Voice) tell(text string) error {
	v.touch()
	return v.link.tell(text)
}

func (v *Voice) tellQuietly(text string) {
	if err := v.tell(text); err != nil {
		slog.Warn("voice: not told", "logger", "voice", "error", err)
	}
}

// errorText is err as the window says it (VOX-24), with no secret in it.
func (v *Voice) errorText(err error) string {
	if v.engine == config.VoiceEngineOpenAI {
		return runtime.RealtimeProblem(err).Error()
	}
	s := err.Error()
	if v.engine == config.VoiceEngineCloud {
		if why := runtime.CloudVoiceProblem(err, v.model.Project); why != "" {
			return why
		}
	}
	switch {
	case strings.Contains(s, "API key not valid"), strings.Contains(s, "401"), strings.Contains(s, "403"):
		return "Google refused the voice's sign-in: check Gemini in Settings › Providers."
	case strings.Contains(s, "429"), strings.Contains(s, "RESOURCE_EXHAUSTED"), strings.Contains(s, "quota"):
		return "Gemini's quota for voice is spent for now: try again later."
	}
	return "The voice conversation stopped: " + v.w.secretRedactor().String(s)
}

// ---- The voice agent's tools (VOX-11).

// VoiceTaskInput is run_task's and steer's.
type VoiceTaskInput struct {
	Request string `json:"request" jsonschema:"The request for the agent, written out clearly: what to do, where, and how to know it's done"`
}

// VoiceAnswerInput is answer's.
type VoiceAnswerInput struct {
	Choice string `json:"choice" jsonschema:"For a question: the option chosen, or the person's answer. For a permission: yes or no"`
}

// VoiceRecentInput is recent's.
type VoiceRecentInput struct {
	N int `json:"n,omitempty" jsonschema:"How many of the conversation's last messages (1 to 10; default 5)"`
}

// VoiceNone is the tools that take nothing.
type VoiceNone struct{}

// VoiceResult is what the tools return.
type VoiceResult struct {
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	Status string `json:"status,omitempty"`
}

func (v *Voice) tools() ([]tool.Tool, error) {
	var out []tool.Tool
	add := func(t tool.Tool, err error) error {
		out = append(out, t)
		return err
	}

	errs := []error{
		add(functiontool.New(functiontool.Config{Name: "run_task", Description: "Hand a request to the workspace's agent, as if the person typed it. Only when no task runs (then use steer)."},
			func(_ agent.Context, in VoiceTaskInput) (VoiceResult, error) {
				v.touch()
				if strings.TrimSpace(in.Request) == "" {
					return VoiceResult{Error: "write the request out"}, nil
				}
				if v.w.turnRunning(v.opts.SessionID) {
					return VoiceResult{Error: "a task is running: use steer to add to it, or stop it first"}, nil
				}
				v.mu.Lock()
				v.handed = true
				v.mu.Unlock()
				v.opts.OnEvent(VoiceEvent{Kind: "run_task", Text: strings.TrimSpace(in.Request)})
				return VoiceResult{OK: true}, nil
			})),
		add(functiontool.New(functiontool.Config{Name: "steer", Description: "Add to the task that's running: a correction, a detail, a next step."},
			func(_ agent.Context, in VoiceTaskInput) (VoiceResult, error) {
				v.touch()
				if !v.w.turnRunning(v.opts.SessionID) {
					return VoiceResult{Error: "no task is running: use run_task"}, nil
				}
				v.opts.OnEvent(VoiceEvent{Kind: "steer", Text: strings.TrimSpace(in.Request)})
				return VoiceResult{OK: true}, nil
			})),
		add(functiontool.New(functiontool.Config{Name: "stop", Description: "Stop the task that's running."},
			func(agent.Context, VoiceNone) (VoiceResult, error) {
				v.touch()
				if !v.w.turnRunning(v.opts.SessionID) {
					return VoiceResult{Error: "no task is running"}, nil
				}
				v.opts.OnEvent(VoiceEvent{Kind: "stop"})
				return VoiceResult{OK: true}, nil
			})),
		add(functiontool.New(functiontool.Config{Name: "status", Description: "Where things stand: what's running, what's waiting on the person (a permission, a question), and how the last task ended."},
			func(agent.Context, VoiceNone) (VoiceResult, error) {
				v.touch()
				return VoiceResult{OK: true, Status: v.status()}, nil
			})),
		add(functiontool.New(functiontool.Config{Name: "answer", Description: "Answer the question waiting, or the permission waiting once the person clearly said yes or no."},
			func(_ agent.Context, in VoiceAnswerInput) (VoiceResult, error) {
				v.touch()
				return v.answer(in), nil
			})),
		add(functiontool.New(functiontool.Config{Name: "recent", Description: "The conversation's last messages, as text."},
			func(_ agent.Context, in VoiceRecentInput) (VoiceResult, error) {
				v.touch()
				return VoiceResult{OK: true, Status: v.recent(in.N)}, nil
			})),
		add(functiontool.New(functiontool.Config{Name: "end_conversation", Description: "End the voice conversation, after saying goodbye."},
			func(agent.Context, VoiceNone) (VoiceResult, error) {
				v.mu.Lock()
				v.ending = "goodbye"
				v.mu.Unlock()
				return VoiceResult{OK: true}, nil
			})),
	}
	return out, errors.Join(errs...)
}

var (
	spokenYes = regexp.MustCompile(`(?i)\b(yes|yeah|yep|yup|sure|ok|okay|alright|all right|fine|allow( it)?|go ahead|go for it|do it|please do|you may|you can|of course|certainly|absolutely|definitely|sounds good|proceed|granted|approve[d]?|sí|si|claro|puedes|oui|d'accord|vas-y|bien sûr|adelante)\b`)
	spokenNo  = regexp.MustCompile(`(?i)\b(no|nope|don'?t|do not|can'?t|cannot|won'?t|shouldn'?t|deny|denied|refuse|stop|cancel|not|never|negative|non|pas|nunca)\b`)
)

// answer is VOX-13: the approval showing, if one is, only once and only
// after the person's own words since it showed say so; else the question
// by its answer. The voice never handles an approval's ID: the one
// showing is the one answered.
func (v *Voice) answer(in VoiceAnswerInput) VoiceResult {
	if v.engine == config.VoiceEngineOpenAI {
		return v.answerRealtime(in, approvalUtterance{})
	}
	v.closeHeard()
	v.mu.Lock()
	w, heard := v.waiting, v.lastHeard
	v.mu.Unlock()
	if w.ApprovalID == "" {
		if w.Question == "" {
			return VoiceResult{Error: "nothing is waiting on the person"}
		}
		v.opts.OnEvent(VoiceEvent{Kind: "answer", Text: strings.TrimSpace(in.Choice)})
		return VoiceResult{OK: true}
	}
	yes, no := spokenYes.MatchString(heard), spokenNo.MatchString(heard)
	choiceYes, choiceNo := spokenYes.MatchString(in.Choice), spokenNo.MatchString(in.Choice)
	decide := func(d, status string) VoiceResult {
		v.mu.Lock()
		v.decided = w.ApprovalID
		v.mu.Unlock()
		v.opts.OnEvent(VoiceEvent{Kind: "approve", ID: w.ApprovalID, Decision: d})
		return VoiceResult{OK: true, Status: status}
	}
	switch {
	case no && !yes && choiceNo:
		return decide("deny", "denied")
	case yes && !no && choiceYes && !choiceNo:
		return decide("once", "allowed once")
	}
	return VoiceResult{Error: "the person didn't clearly say yes or no since you asked: ask again, or leave it for them to click"}
}

// VOX-83: only the Realtime dispatcher can supply correlated evidence. Match
// whole phrases, not a yes/no embedded in a question, condition or quotation.
func spokenDecision(text string) string {
	text = strings.ToLower(strings.TrimSpace(text))
	text = strings.TrimSpace(strings.TrimRight(text, ".!"))
	switch text {
	case "yes", "yeah", "yep", "sure", "ok", "okay", "go ahead", "you may", "yes please", "allow it", "sí", "oui", "d’accord", "d'accord":
		return "once"
	case "no", "nope", "do not", "don't", "no thanks", "deny", "non":
		return "deny"
	}
	return ""
}

func (v *Voice) answerRealtime(in VoiceAnswerInput, heard approvalUtterance) VoiceResult {
	decision := spokenDecision(in.Choice)
	v.mu.Lock()
	w := v.waiting
	if v.closed {
		v.mu.Unlock()
		return VoiceResult{Error: "the voice conversation has ended"}
	}
	if w.ApprovalID == "" && heard.epoch == 0 {
		v.mu.Unlock()
		if w.Question == "" {
			return VoiceResult{Error: "nothing is waiting on the person"}
		}
		v.opts.OnEvent(VoiceEvent{Kind: "answer", Text: strings.TrimSpace(in.Choice)})
		return VoiceResult{OK: true}
	}
	if heard.epoch == 0 || heard.epoch != v.cardEpoch || w.CardGeneration == 0 || w.ApprovalID == "" ||
		v.decided == w.ApprovalID || decision == "" || decision != spokenDecision(heard.text) {
		v.mu.Unlock()
		return VoiceResult{Error: "Ask the person to click the permission card in the window."}
	}
	v.decided = w.ApprovalID
	v.mu.Unlock()
	v.opts.OnEvent(VoiceEvent{Kind: "approve", ID: w.ApprovalID, Decision: decision, CardGeneration: w.CardGeneration})
	if decision == "once" {
		return VoiceResult{OK: true, Status: "allowed once"}
	}
	return VoiceResult{OK: true, Status: "denied"}
}

// status is what the status tool says (VOX-11), with nothing secret in it
// (VOX-12).
func (v *Voice) status() string {
	var b strings.Builder
	f := v.w.lastTurnFacts(v.opts.SessionID)
	if v.w.turnRunning(v.opts.SessionID) {
		cur := v.w.currentTurnFacts(v.opts.SessionID)
		fmt.Fprintf(&b, "A task is running (for %s)", cur.took().Round(time.Second))
		if len(cur.Tools) > 0 {
			fmt.Fprintf(&b, "; its last tools: %s", strings.Join(lastN(cur.Tools, 5), ", "))
		}
		if len(cur.Tasks) > 0 {
			fmt.Fprintf(&b, "; its task list: %s", strings.Join(cur.Tasks, "; "))
		}
		b.WriteString(". ")
	} else {
		b.WriteString("No task is running. ")
	}
	v.mu.Lock()
	w := v.waiting
	v.mu.Unlock()
	if w.ApprovalID != "" {
		fmt.Fprintf(&b, "A permission is waiting: to %s. ", w.Approval)
	}
	if w.Question != "" {
		fmt.Fprintf(&b, "A question is waiting: %s%s. ", w.Question, optionsText(w.Options))
	}
	if f != nil {
		b.WriteString("The last task: " + f.describe())
		if a := strings.TrimSpace(f.Answer); a != "" {
			b.WriteString("\nWhat you found:\n" + cut(a, maxAnswer))
		}
	}
	return v.w.secretRedactor().String(strings.TrimSpace(b.String()))
}

// recent is the conversation's last n messages (VOX-11), redacted (VOX-12).
func (v *Voice) recent(n int) string {
	n = max(1, min(cmp.Or(n, 5), 10))
	rec, err := v.w.storage.Load(v.opts.SessionID)
	if err != nil || rec == nil {
		return "No messages yet."
	}
	msgs := rec.Messages
	if len(msgs) > n {
		msgs = msgs[len(msgs)-n:]
	}
	var b strings.Builder
	for _, m := range msgs {
		who := "The agent"
		if m.Role == "user" {
			who = "The person"
		}
		if m.Kind == session.KindSpoken {
			who += " (spoken)"
		}
		text := m.Content
		if len(text) > 1200 {
			text = text[:1200] + "…"
		}
		fmt.Fprintf(&b, "%s: %s\n", who, text)
	}
	return v.w.secretRedactor().String(b.String())
}

// turnEnded is the session's turn ending: said when summaries allow it
// (VOX-17).
func (v *Voice) turnEnded(f *turnFacts) {
	v.mu.Lock()
	handed := v.handed
	v.handed = false
	v.mu.Unlock()
	// What the person asked for out loud is answered out loud, whatever
	// the summaries setting.
	if v.cfg.SummaryMode() == config.VoiceSummaryOff && !handed {
		if f.Outcome == "failed" {
			v.tellQuietly("[Blitz] Your work failed: " + v.w.secretRedactor().String(f.Error) + ". Say so briefly, in the first person.")
		}
		return
	}
	v.tellQuietly(v.summaryRequest(f))
}

// summaryRequest asks the voice to say f in a sentence or two.
func (v *Voice) summaryRequest(f *turnFacts) string {
	if f == nil {
		return "[Blitz] You haven't worked on anything in this conversation yet. Say so in one sentence."
	}
	msg := "[Blitz] Your work ended. " + v.w.secretRedactor().String(f.describe())
	if a := strings.TrimSpace(f.Answer); a != "" {
		msg += "\n\nWhat you found:\n" + v.w.secretRedactor().String(cut(a, maxAnswer)) +
			"\n\nTell the person, in the first person, the gist of what you found in two or three sentences (if they asked a question, answer it from this), then anything that changed or is waiting on them."
	} else {
		msg += " Tell the person in one or two sentences, in the first person: how it went, what you changed, how the checks went, and what's waiting on them."
	}
	return msg
}

// maxAnswer is how much of the agent's answer the voice is given.
const maxAnswer = 6000

// cut is s at most n bytes, cut at a line or word, marked when cut.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	if i := strings.LastIndexAny(s, "\n "); i > n/2 {
		s = s[:i]
	}
	return s + " …(the rest is in the window)"
}

// ---- The turns' facts (VOX-17), collected as each turn runs.

// turnFacts are what a turn did, from its events, not from what it says.
type turnFacts struct {
	Prompt   string
	Started  time.Time
	Ended    time.Time
	Outcome  string // finished, stopped, failed, limit
	Error    string
	Answer   string // the agent's final text
	Files    []string
	Commands []commandFact
	Tools    []string
	Tasks    []string
	CostUSD  float64
}

type commandFact struct {
	Command string
	Exit    int
}

func (f *turnFacts) took() time.Duration {
	if f.Ended.IsZero() {
		return time.Since(f.Started)
	}
	return f.Ended.Sub(f.Started)
}

// checks are the commands that look like builds, tests or linters.
var checks = regexp.MustCompile(`\b(test|tests|build|lint|vet|check|pytest|jest|vitest|bazel|make|cargo|go|npm|pnpm|yarn|tsc|mvn|gradle)\b`)

// describe is f as plain facts for the voice.
func (f *turnFacts) describe() string {
	var b strings.Builder
	switch f.Outcome {
	case "stopped":
		b.WriteString("It was stopped. ")
	case "failed":
		fmt.Fprintf(&b, "It failed: %s. ", f.Error)
	case "limit":
		fmt.Fprintf(&b, "It stopped at a limit: %s. ", f.Error)
	default:
		b.WriteString("It finished. ")
	}
	switch n := len(f.Files); {
	case n == 0:
		b.WriteString("No files changed. ")
	case n <= 3:
		fmt.Fprintf(&b, "Files changed: %s. ", strings.Join(f.Files, ", "))
	default:
		fmt.Fprintf(&b, "%d files changed, among them %s. ", n, strings.Join(f.Files[:3], ", "))
	}
	// The check commands by name, so the voice can't take one command
	// for one test.
	passed, failed := []string{}, []string{}
	for _, c := range f.Commands {
		if !checks.MatchString(c.Command) {
			continue
		}
		if c.Exit == 0 {
			passed = append(passed, fmt.Sprintf("%q", short(c.Command, 60)))
		} else {
			failed = append(failed, fmt.Sprintf("%q (exit %d)", short(c.Command, 60), c.Exit))
		}
	}
	if len(passed) > 0 {
		fmt.Fprintf(&b, "Check commands that succeeded: %s. ", strings.Join(lastN(passed, 3), ", "))
	}
	if len(failed) > 0 {
		fmt.Fprintf(&b, "Check commands that failed: %s. ", strings.Join(lastN(failed, 3), ", "))
	}
	if f.CostUSD >= 1 {
		fmt.Fprintf(&b, "It cost $%.2f. ", f.CostUSD)
	}
	return strings.TrimSpace(b.String())
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func lastN[T any](s []T, n int) []T {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// fileTools are the tools that change files, by the argument naming one.
var fileTools = map[string]string{"create_file": "path", "replace_in_file": "path", "delete_file": "path", "apply_patch": "path"}

// observe adds e to f.
func (f *turnFacts) observe(e api.Event) {
	if e.Tasks != nil {
		f.Tasks = f.Tasks[:0]
		for _, t := range e.Tasks {
			if t.Status != "done" {
				f.Tasks = append(f.Tasks, t.Content)
			}
		}
	}
	if c := e.ToolCall; c != nil && !c.Partial {
		f.Tools = append(f.Tools, c.Name)
		if arg, ok := fileTools[c.Name]; ok {
			if p, _ := c.Args[arg].(string); p != "" && !slices.Contains(f.Files, p) {
				f.Files = append(f.Files, p)
			}
		}
		if c.Name == "run_shell_command" {
			cmd, _ := c.Args["command"].(string)
			f.Commands = append(f.Commands, commandFact{Command: cmd, Exit: -2})
		}
	}
	if r := e.ToolResult; r != nil && r.Name == "run_shell_command" {
		for i := len(f.Commands) - 1; i >= 0; i-- {
			if f.Commands[i].Exit == -2 {
				f.Commands[i].Exit = exitOf(r.Result)
				break
			}
		}
	}
}

func exitOf(res map[string]any) int {
	switch n := res["exit_code"].(type) {
	case int:
		return n
	case float64:
		return int(n)
	case int64:
		return int(n)
	}
	if res["error"] != nil {
		return -1
	}
	return 0
}

// outcomeOf is how a turn that returned err ended.
func outcomeOf(err error) (string, string) {
	switch {
	case err == nil:
		return "finished", ""
	case errors.Is(err, context.Canceled):
		return "stopped", ""
	case api.IsLimit(err):
		return "limit", err.Error()
	}
	return "failed", err.Error()
}

// turnWatch keeps each session's running turn's facts, its last turn's,
// and the voices watching it.
type turnWatch struct {
	mu       sync.Mutex
	running  map[string]*turnFacts
	last     map[string]*turnFacts
	watchers map[string][]*turnWatcher
}

type turnWatcher struct{ ended func(*turnFacts) }

// watchTurns calls ended with the facts of each of the session's turns as
// it ends, until the returned func is called.
func (w *Workspace) watchTurns(sessionID string, ended func(*turnFacts)) func() {
	tw := &w.turns
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.watchers == nil {
		tw.watchers = map[string][]*turnWatcher{}
	}
	h := &turnWatcher{ended: ended}
	tw.watchers[sessionID] = append(tw.watchers[sessionID], h)
	return func() {
		tw.mu.Lock()
		defer tw.mu.Unlock()
		tw.watchers[sessionID] = slices.DeleteFunc(tw.watchers[sessionID], func(x *turnWatcher) bool { return x == h })
	}
}

// factsStart begins a turn's facts; the returned on adds each event to
// them before passing it on.
func (w *Workspace) factsStart(sessionID, prompt string, on func(api.Event)) func(api.Event) {
	f := &turnFacts{Prompt: prompt, Started: time.Now()}
	tw := &w.turns
	tw.mu.Lock()
	if tw.running == nil {
		tw.running, tw.last = map[string]*turnFacts{}, map[string]*turnFacts{}
	}
	tw.running[sessionID] = f
	tw.mu.Unlock()
	return func(e api.Event) {
		tw.mu.Lock()
		f.observe(e)
		tw.mu.Unlock()
		if on != nil {
			on(e)
		}
	}
}

// factsEnd ends the session's turn's facts and tells its watchers.
func (w *Workspace) factsEnd(sessionID string, res api.TurnResult, err error) {
	tw := &w.turns
	tw.mu.Lock()
	f := tw.running[sessionID]
	delete(tw.running, sessionID)
	if f == nil {
		tw.mu.Unlock()
		return
	}
	f.Ended = time.Now()
	f.Outcome, f.Error = outcomeOf(err)
	f.CostUSD = res.After.CostUSD - res.Before.CostUSD
	f.Answer = res.Output
	tw.last[sessionID] = f
	watchers := slices.Clone(tw.watchers[sessionID])
	tw.mu.Unlock()
	for _, h := range watchers {
		h.ended(f)
	}
}

func (w *Workspace) turnRunning(sessionID string) bool {
	tw := &w.turns
	tw.mu.Lock()
	defer tw.mu.Unlock()
	return tw.running[sessionID] != nil
}

func (w *Workspace) currentTurnFacts(sessionID string) turnFacts {
	tw := &w.turns
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if f := tw.running[sessionID]; f != nil {
		c := *f
		c.Tools, c.Tasks = slices.Clone(f.Tools), slices.Clone(f.Tasks)
		return c
	}
	return turnFacts{}
}

func (w *Workspace) lastTurnFacts(sessionID string) *turnFacts {
	tw := &w.turns
	tw.mu.Lock()
	defer tw.mu.Unlock()
	return tw.last[sessionID]
}
