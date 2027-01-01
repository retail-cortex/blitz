// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"
)

// VOX-80, VOX-82: no Google model, runner, credentials or personality tuning.
func (v *Voice) startOpenAI(ctx context.Context, global *config.Config) (*Voice, error) {
	v.engine = config.VoiceEngineOpenAI
	if v.opts.PreviewPersonalityText == nil {
		v.openAIStyle = framedPersonality(v.w.Personality())
	}
	v.model = &runtime.VoiceModel{ID: cmp.Or(v.cfg.OpenAIModel, config.DefaultRealtimeModel)}
	opts := runtime.RealtimeOptions{Instructions: v.instructions(global), Voice: v.voiceName()}
	l := &openAILink{v: v, commands: make(chan runtime.RealtimeCommand, 32), feedback: make(chan playback, 64), seen: make(map[string]bool), heard: make(map[string]bool), committed: make(map[string]bool), tools: make(map[string]voiceFunction)}
	if !v.opts.SummaryOnly {
		tools, err := v.tools()
		if err != nil {
			return nil, err
		}
		for _, t := range tools {
			fn, ok := t.(voiceFunction)
			if !ok {
				return nil, runtime.ErrRealtimeStopped
			}
			l.tools[t.Name()] = fn
			description := t.Description()
			if t.Name() == "answer" && v.cfg.ListenMode() != config.VoiceListenHold {
				description = "Answer a pending question. Never approve or deny permissions in tap mode."
			}
			opts.Tools = append(opts.Tools, runtime.RealtimeTool{Type: "function", Name: t.Name(), Description: description, Parameters: fn.Declaration().ParametersJsonSchema})
		}
	}
	factory := v.w.newOpenAIVoice
	if factory == nil {
		factory = runtime.NewOpenAIVoice
	}
	run, cancel := context.WithCancel(ctx)
	session, err := factory(run, global, opts)
	if err != nil {
		cancel()
		return nil, runtime.RealtimeProblem(err)
	}
	if run.Err() != nil {
		cancel()
		session.Close()
		return nil, runtime.ErrRealtimeStopped
	}
	l.session = session
	l.done = run.Done()
	v.link = l
	v.cancel = cancel
	return v.begin(run, func() { go l.loop(run) })
}

// Only the existing seven, schema-checked ADK functions. None use an agent
// session, access the filesystem or request tool-level confirmation (VOX-83).
type voiceFunction interface {
	Declaration() *genai.FunctionDeclaration
	Run(agent.Context, any) (map[string]any, error)
}
type voiceFunctionContext struct{ agent.Context }

func (voiceFunctionContext) ToolConfirmation() *toolconfirmation.ToolConfirmation { return nil }

type playback struct {
	id       string
	ms       int
	complete bool
}
type audioItem struct {
	id           string
	index, bytes int
	sealed       bool
}

type approvalUtterance struct {
	epoch    uint64
	id, text string
}

// Captured synchronously, before a start can wait in the input queue.
func (v *Voice) approvalEpoch(generation uint32) uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed || v.waiting.ApprovalID == "" || generation == 0 || v.waiting.CardGeneration != generation {
		return 0
	}
	return v.cardEpoch
}

// A single event loop owns response ordering. In particular a speech start
// may precede response.created for a request we've already sent.
type openAILink struct {
	v                           *Voice
	session                     runtime.RealtimeSession
	tools                       map[string]voiceFunction
	commands                    chan runtime.RealtimeCommand
	feedback                    chan playback
	done                        <-chan struct{}
	seen, heard, committed      map[string]bool
	active                      string
	requested, cancelled        bool
	speaking, pending, hasAudio bool
	commits                     int
	items                       []audioItem
	holdEpoch, commitEpoch      uint64
	utterance                   approvalUtterance
	transcriptTimer             *time.Timer
	responseInput               string
}

func (l *openAILink) enqueue(c runtime.RealtimeCommand) error {
	select {
	case <-l.done:
		return runtime.ErrRealtimeStopped
	default:
	}
	select {
	case l.commands <- c:
		return nil
	default:
		l.session.Close()
		return runtime.ErrRealtimeStopped
	}
}
func (l *openAILink) audio(pcm []byte) error {
	if l.v.opts.SummaryOnly || len(pcm) > 32000 || len(pcm)%2 != 0 {
		return runtime.ErrRealtimeStopped
	}
	return l.enqueue(runtime.RealtimeCommand{Kind: "audio", Audio: append([]byte(nil), pcm...)})
}
func (l *openAILink) activity(start bool) error {
	return l.activityForCard(start, 0)
}

// ActivityForCard accepts the display generation at hold start. Legacy
// clients and other engines can use Activity without supplying this proof.
func (v *Voice) ActivityForCard(start bool, generation uint32) error {
	if l, ok := v.link.(*openAILink); ok {
		v.touch()
		return l.activityForCard(start, generation)
	}
	return v.Activity(start)
}

func (l *openAILink) activityForCard(start bool, generation uint32) error {
	if l.v.opts.SummaryOnly || l.v.cfg.ListenMode() != config.VoiceListenHold {
		return runtime.ErrRealtimeStopped
	}
	if start {
		return l.enqueue(runtime.RealtimeCommand{Kind: "start", CardEpoch: l.v.approvalEpoch(generation)})
	}
	return l.enqueue(runtime.RealtimeCommand{Kind: "commit"})
}
func (l *openAILink) tell(text string) error {
	return l.enqueue(runtime.RealtimeCommand{Kind: "tell", Text: text})
}
func (l *openAILink) close() { l.session.Close() }

// Played acknowledges playback, not receipt. Feedback bypasses the input
// queue so barge-in doesn't block behind a microphone send (VOX-84).
func (v *Voice) Played(id string, ms uint32) {
	v.playbackFeedback(id, ms, false)
}

// PlaybackComplete acknowledges a sealed item that reached the output device.
func (v *Voice) PlaybackComplete(id string, ms uint32) error {
	return v.playbackFeedback(id, ms, true)
}

func (v *Voice) playbackFeedback(id string, ms uint32, complete bool) error {
	if l, ok := v.link.(*openAILink); ok && validRealtimeID(id) {
		select {
		case l.feedback <- playback{id, int(ms), complete}:
			return nil
		default:
		}
	}
	return runtime.ErrRealtimeStopped
}

func (l *openAILink) loop(ctx context.Context) {
	defer l.stopTranscriptTimer()
	events := make(chan runtime.RealtimeEvent, 16)
	failure := make(chan error, 1)
	go func() {
		defer close(events)
		for {
			ev, err := l.session.Read()
			if err != nil {
				failure <- err
				return
			}
			select {
			case events <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		var err error
		var transcriptionDeadline <-chan time.Time
		if l.transcriptTimer != nil {
			transcriptionDeadline = l.transcriptTimer.C
		}
		select {
		case <-ctx.Done():
			l.v.end("closed")
			return
		case c := <-l.commands:
			err = l.input(c)
		case p := <-l.feedback:
			l.retire(p)
		case <-transcriptionDeadline:
			l.dropUtterance()
		case e, ok := <-events:
			if !ok {
				if ctx.Err() != nil {
					l.v.end("closed")
					return
				}
				err = <-failure
			} else if ctx.Err() == nil {
				err = l.event(e)
			}
		}
		if err == nil {
			err = l.respond()
		}
		if err != nil {
			if ctx.Err() != nil {
				l.v.end("closed")
			} else {
				l.v.fail(runtime.RealtimeProblem(err))
			}
			return
		}
	}
}

func (l *openAILink) input(c runtime.RealtimeCommand) error {
	switch c.Kind {
	case "start":
		l.dropUtterance()
		l.holdEpoch = c.CardEpoch
		if l.speaking || l.commits != 0 {
			l.holdEpoch, l.commitEpoch = 0, 0
		}
		return l.interrupt()
	case "audio":
		if !l.speaking && l.v.cfg.ListenMode() == config.VoiceListenHold {
			return nil
		}
		l.hasAudio = true
	case "commit":
		if !l.speaking {
			return nil
		}
		l.speaking = false
		if !l.hasAudio {
			return nil
		}
		l.hasAudio = false
		l.commitEpoch, l.holdEpoch = l.holdEpoch, 0
		l.commits++
	case "tell":
		l.pending = true
	}
	return l.session.Send(c)
}

func (l *openAILink) respond() error {
	if !l.pending || l.requested || l.speaking || l.commits > 0 || l.transcriptTimer != nil {
		return nil
	}
	l.requested = true
	l.pending = false
	l.responseInput = l.utterance.id
	return l.session.Send(runtime.RealtimeCommand{Kind: "respond"})
}

func (l *openAILink) event(e runtime.RealtimeEvent) error {
	switch e.Type {
	case "input_audio_buffer.speech_started":
		if !l.v.opts.SummaryOnly {
			// Unexpected VAD in manual-commit mode is not approval evidence.
			l.holdEpoch, l.commitEpoch = 0, 0
			l.dropUtterance()
			return l.interrupt()
		}
	case "input_audio_buffer.committed":
		if !l.v.opts.SummaryOnly {
			if l.committed[e.ItemID] {
				return nil
			}
			fresh := validRealtimeID(e.ItemID)
			if fresh {
				if len(l.committed) >= 4096 {
					return runtime.ErrRealtimeStopped
				}
				l.committed[e.ItemID] = true
			}
			// A quick second hold can begin before the first commit is acknowledged.
			if l.commits > 0 {
				if l.commits == 1 && !l.speaking && l.commitEpoch != 0 && fresh && !l.heard[e.ItemID] {
					l.utterance = approvalUtterance{epoch: l.commitEpoch, id: e.ItemID}
					// Transcription is asynchronous to Realtime's audio model.
					// Give this item a bounded chance to finish before asking for an answer.
					l.transcriptTimer = time.NewTimer(time.Second)
				}
				l.commitEpoch = 0
				l.commits--
			} else if l.v.cfg.ListenMode() != config.VoiceListenHold {
				l.speaking = false
			}
			l.pending = true
			l.v.touch()
		}
	case "conversation.item.input_audio_transcription.failed":
		if l.utterance.id == e.ItemID {
			l.dropUtterance()
		}
	case "conversation.item.input_audio_transcription.completed":
		if l.utterance.id == e.ItemID && l.heard[e.ItemID] && (e.ContentIndex != 0 || e.Transcript != l.utterance.text) {
			l.dropUtterance()
		}
		if !l.v.opts.SummaryOnly && validRealtimeID(e.ItemID) && !l.heard[e.ItemID] {
			if len(l.heard) >= 4096 {
				return runtime.ErrRealtimeStopped
			}
			l.heard[e.ItemID] = true
			if l.utterance.id == e.ItemID && e.ContentIndex == 0 {
				l.utterance.text = e.Transcript
				l.stopTranscriptTimer()
			}
			if strings.TrimSpace(e.Transcript) == "" {
				return nil
			}
			l.v.touch()
			l.v.opts.OnEvent(VoiceEvent{Kind: "heard", Text: e.Transcript, Final: true})
			l.v.record("user", e.Transcript)
		}
	case "response.created":
		if !l.requested || l.active != "" || e.Response.ID == "" {
			return runtime.ErrRealtimeStopped
		}
		l.active = e.Response.ID
		if l.cancelled {
			return l.cancel()
		}
	case "response.done":
		if l.active != "" && l.active == e.Response.ID {
			return l.finish(e)
		}
	case "response.output_audio.done", "response.output_audio.delta", "response.output_audio_transcript.delta":
		if l.cancelled || l.active == "" || l.active != e.ResponseID {
			return nil
		}
		if e.Type == "response.output_audio.done" {
			l.seal(e)
			return nil
		}
		if e.Type == "response.output_audio_transcript.delta" {
			l.v.mu.Lock()
			tooLong := l.v.said.Len()+len(e.Delta) > 1<<20
			l.v.mu.Unlock()
			if tooLong {
				return runtime.ErrRealtimeStopped
			}
			l.v.saidPiece(e.Delta)
			return nil
		}
		return l.output(e)
	}
	return nil
}

func validRealtimeID(id string) bool { return id != "" && len(id) <= 256 }

func (l *openAILink) stopTranscriptTimer() {
	if l.transcriptTimer != nil {
		l.transcriptTimer.Stop()
		l.transcriptTimer = nil
	}
}

func (l *openAILink) dropUtterance() {
	l.stopTranscriptTimer()
	l.utterance = approvalUtterance{}
}

func (l *openAILink) output(e runtime.RealtimeEvent) error {
	n := len(l.items)
	if n == 0 || l.items[n-1].id != e.ItemID {
		if n >= 32 || !validRealtimeID(e.ItemID) {
			return runtime.ErrRealtimeStopped
		}
		l.items = append(l.items, audioItem{id: e.ItemID, index: e.ContentIndex})
	}
	item := &l.items[len(l.items)-1]
	if item.sealed || item.index != e.ContentIndex {
		return runtime.ErrRealtimeStopped
	}
	item.bytes += len(e.PCM)
	l.v.opts.OnEvent(VoiceEvent{Kind: "audio", PlaybackID: e.ItemID, Audio: e.PCM})
	return nil
}

func (l *openAILink) seal(e runtime.RealtimeEvent) {
	for i := range l.items {
		item := &l.items[i]
		if item.id == e.ItemID && item.index == e.ContentIndex && !item.sealed {
			item.sealed = true
			l.v.opts.OnEvent(VoiceEvent{Kind: "playback_sealed", PlaybackID: item.id})
			break
		}
	}
}

func (l *openAILink) retire(p playback) {
	if !p.complete {
		return
	}
	for i, item := range l.items {
		if item.id == p.id && item.sealed && p.ms == item.bytes/48 {
			l.items = slices.Delete(l.items, i, i+1)
			return
		}
	}
}

func (l *openAILink) cancel() error {
	return l.session.Send(runtime.RealtimeCommand{Kind: "cancel", ID: l.active})
}

// VOX-84: even after response.done there may be seconds of queued audio.
// Wait once, for all unacknowledged items, before requesting the next reply.
func (l *openAILink) interrupt() error {
	l.speaking = true
	l.v.touch()
	if l.requested && !l.cancelled {
		l.cancelled = true
		if l.active != "" {
			if err := l.cancel(); err != nil {
				return err
			}
		}
	}
	if len(l.items) == 0 {
		return nil
	}
	last := l.items[len(l.items)-1].id
	l.v.opts.OnEvent(VoiceEvent{Kind: "interrupted", PlaybackID: last})
	l.v.flush()
	timer := time.NewTimer(350 * time.Millisecond)
	defer timer.Stop()
	played := make(map[string]int)
wait:
	for {
		select {
		case <-l.done:
			return nil
		case <-timer.C:
			break wait
		case p := <-l.feedback:
			if p.complete {
				l.retire(p)
				if len(l.items) == 0 {
					return nil
				}
				continue
			}
			if len(played) < 64 {
				played[p.id] = p.ms
			}
			if p.id == last {
				break wait
			}
		}
	}
	for _, item := range l.items {
		ms := max(0, min(played[item.id], item.bytes/48))
		if ms*48 >= item.bytes {
			continue
		}
		if err := l.session.Send(runtime.RealtimeCommand{Kind: "truncate", ID: item.id, PlayedMS: ms, ContentIndex: item.index}); err != nil {
			return err
		}
	}
	l.items = nil
	return nil
}

// VOX-83: dispatch from completed responses only. Never act on argument
// deltas or output_item.done: cancellation can still win at that point.
func (l *openAILink) finish(e runtime.RealtimeEvent) error {
	var heard approvalUtterance
	if l.utterance.id == l.responseInput {
		heard, l.utterance = l.utterance, approvalUtterance{}
	}
	l.responseInput = ""
	l.active = ""
	l.requested = false
	if l.cancelled || e.Response.Status == "cancelled" {
		l.cancelled = false
		l.v.flush()
		return nil
	}
	if e.Response.Status != "completed" {
		return runtime.ErrRealtimeStopped
	}
	for _, call := range e.Response.Output {
		select {
		case <-l.done:
			return runtime.ErrRealtimeStopped
		default:
		}
		if call.Type != "function_call" || call.Status != "completed" || call.CallID == "" || l.seen[call.CallID] {
			continue
		}
		if l.v.opts.SummaryOnly || len(l.seen) >= 4096 || len(call.CallID) > 256 {
			return runtime.ErrRealtimeStopped
		}
		l.seen[call.CallID] = true
		result := l.invoke(call, heard)
		if err := l.session.Send(runtime.RealtimeCommand{Kind: "result", ID: call.CallID, Text: result}); err != nil {
			return err
		}
		l.pending = true
	}
	l.v.turnDone()
	if l.v.goodbye() != "" || l.v.opts.SummaryOnly {
		l.pending = false
	}
	return nil
}

func (l *openAILink) invoke(call runtime.RealtimeItem, heard approvalUtterance) string {
	const invalid = `{"ok":false,"error":"Invalid voice tool or arguments"}`
	fn := l.tools[call.Name]
	var args map[string]any
	if fn == nil || len(call.Arguments) > 16384 || json.Unmarshal([]byte(call.Arguments), &args) != nil || args == nil {
		return invalid
	}
	for k, value := range args {
		switch k {
		case "request", "choice":
			s, ok := value.(string)
			if !ok || strings.TrimSpace(s) == "" {
				return invalid
			}
		case "n":
			n, ok := value.(float64)
			if !ok || n < 1 || n > 10 || n != float64(int(n)) {
				return invalid
			}
		default:
			return invalid
		}
	}
	var result any
	var err error
	if call.Name == "answer" {
		choice, ok := args["choice"].(string)
		if !ok || len(args) != 1 {
			return invalid
		}
		result = l.v.answerRealtime(VoiceAnswerInput{Choice: choice}, heard)
	} else {
		result, err = fn.Run(voiceFunctionContext{}, args)
	}
	if err != nil {
		return invalid
	}
	data, err := json.Marshal(result)
	if err != nil {
		return invalid
	}
	return string(data)
}
