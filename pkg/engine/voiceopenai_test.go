// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type realtimeFake struct {
	opts   runtime.RealtimeOptions
	events chan runtime.RealtimeEvent
	sent   chan runtime.RealtimeCommand
	closed chan struct{}
	once   sync.Once
}

func (f *realtimeFake) Close() { f.once.Do(func() { close(f.closed) }) }
func (f *realtimeFake) Read() (runtime.RealtimeEvent, error) {
	select {
	case e := <-f.events:
		return e, nil
	case <-f.closed:
		return runtime.RealtimeEvent{}, runtime.ErrRealtimeStopped
	}
}
func (f *realtimeFake) Send(c runtime.RealtimeCommand) error {
	select {
	case f.sent <- c:
		return nil
	case <-f.closed:
		return runtime.ErrRealtimeStopped
	}
}
func (f *realtimeFake) next(t *testing.T, kind string) runtime.RealtimeCommand {
	t.Helper()
	select {
	case c := <-f.sent:
		require.Equal(t, kind, c.Kind)
		return c
	case <-time.After(wait):
		t.Fatalf("no %s", kind)
		return runtime.RealtimeCommand{}
	}
}
func (f *realtimeFake) response(kind, id string, calls ...runtime.RealtimeItem) {
	e := runtime.RealtimeEvent{Type: "response." + kind}
	e.Response.ID = id
	e.Response.Status = "completed"
	e.Response.Output = calls
	f.events <- e
}
func openRealtime(t *testing.T, opts VoiceOptions, listen string) (*Voice, *realtimeFake, *voiceEvents) {
	t.Helper()
	w, _ := openTestWith(t, nil)
	for k, val := range map[string]string{"voice.enabled": "true", "voice.engine": "openai", "voice.listen": listen, "voice.voice": "Kore"} {
		_, err := config.SetValue(w.cfg.Dir, "", k, val)
		require.NoError(t, err)
	}
	f := &realtimeFake{events: make(chan runtime.RealtimeEvent, 32), sent: make(chan runtime.RealtimeCommand, 32), closed: make(chan struct{})}
	w.newOpenAIVoice = func(_ context.Context, _ *config.Config, o runtime.RealtimeOptions) (runtime.RealtimeSession, error) {
		f.opts = o
		return f, nil
	}
	ev := newVoiceEvents()
	opts.OnEvent = ev.on
	v, err := w.StartVoice(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(v.Close)
	return v, f, ev
}

// PER-30: Try uses the draft, not the workspace prompt or tool set.
func TestRealtimePersonalityPreview(t *testing.T) {
	text := "Be brisk."
	v, f, ev := openRealtime(t, VoiceOptions{PreviewPersonalityText: &text}, "tap")
	assert.Contains(t, f.opts.Instructions, "Be brisk.")
	assert.NotContains(t, f.opts.Instructions, "Where you are")
	assert.Empty(t, f.opts.Tools)
	assert.Error(t, v.Audio([]byte{0, 0}))
	assert.Equal(t, TryQuestion, f.next(t, "tell").Text)
	f.next(t, "respond")
	f.response("created", "preview")
	f.response("done", "preview")
	assert.Equal(t, "summary", ev.next(t, "end").Text)
}

// VOX-83, ENG-01/06, SEC-04: only complete calls from the restricted set.
func TestVoiceOpenAITools(t *testing.T) {
	v, f, ev := openRealtime(t, VoiceOptions{SessionID: "task"}, "tap")
	assert.Equal(t, "marin", v.VoiceName())
	assert.Equal(t, "openai", v.Engine())
	require.Len(t, f.opts.Tools, 7)
	f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.committed"}
	f.next(t, "respond")
	f.response("created", "r")
	call := runtime.RealtimeItem{Type: "function_call", Name: "run_task", Arguments: `{"request":"Check tests"}`, CallID: "id", Status: "completed"}
	f.response("done", "r", call, call)
	assert.Equal(t, "Check tests", ev.next(t, "run_task").Text)
	result := f.next(t, "result")
	assert.Equal(t, "id", result.ID)
	assert.JSONEq(t, `{"ok":true}`, result.Text)
	f.next(t, "respond")
	v.turnEnded(&turnFacts{Answer: "42 tests"})
	assert.Contains(t, f.next(t, "tell").Text, "42 tests")
	f.response("created", "follow")
	f.response("done", "follow", call)
	f.next(t, "respond")
	ev.mu.Lock()
	defer ev.mu.Unlock()
	var tasks int
	for _, e := range ev.evs {
		if e.Kind == "run_task" {
			tasks++
		}
	}
	assert.Equal(t, 1, tasks)
}

func TestVoiceOpenAIApprovalClosed(t *testing.T) {
	v, f, ev := openRealtime(t, VoiceOptions{}, "tap")
	v.Waiting(VoiceWaiting{ApprovalID: "old"})
	f.next(t, "tell")
	f.next(t, "respond")
	v.Waiting(VoiceWaiting{ApprovalID: "new"})
	f.next(t, "tell")
	f.next(t, "tell")
	f.events <- runtime.RealtimeEvent{Type: "conversation.item.input_audio_transcription.delta", Delta: "yes"}
	for _, id := range []string{"later", "old", "old"} {
		f.events <- runtime.RealtimeEvent{Type: "conversation.item.input_audio_transcription.completed", ItemID: id, Transcript: "yes"}
	}
	f.response("created", "r")
	f.response("done", "r", runtime.RealtimeItem{Type: "function_call", Name: "answer", Status: "completed", CallID: "a", Arguments: `{"choice":"yes"}`})
	assert.Contains(t, f.next(t, "result").Text, "click")
	f.next(t, "respond")
	ev.mu.Lock()
	defer ev.mu.Unlock()
	var heard int
	for _, e := range ev.evs {
		assert.NotEqual(t, "approve", e.Kind)
		if e.Kind == "heard" {
			heard++
		}
	}
	assert.Equal(t, 2, heard)
}

// VOX-83: only a final transcript of the matching hold may answer its card.
func TestVoiceOpenAIApprovalHold(t *testing.T) {
	for _, tc := range []struct {
		name, item, transcript, choice, final, decision string
		generation                                      uint32
		replace                                         bool
	}{
		{"allow", "input", "Yes.", "yes", "completed", "once", 1, false},
		{"deny", "input", "No.", "no", "completed", "deny", 1, false},
		{"partial", "input", "yes", "yes", "delta", "", 1, false},
		{"wrong item", "stale", "yes", "yes", "completed", "", 1, false},
		{"old hold", "input", "yes", "yes", "completed", "", 0, false},
		{"superseded", "input", "yes", "yes", "completed", "", 1, true},
		{"condition", "input", "Yes, if it is safe", "yes", "completed", "", 1, false},
		{"model disagreement", "input", "No.", "yes", "completed", "", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, f, ev := openRealtime(t, VoiceOptions{}, "hold")
			v.Waiting(VoiceWaiting{ApprovalID: "card", CardGeneration: 1})
			f.next(t, "tell")
			f.next(t, "respond")
			f.response("created", "ask")
			f.response("done", "ask")
			ev.next(t, "state")
			require.NoError(t, v.ActivityForCard(true, tc.generation))
			require.NoError(t, v.Audio(make([]byte, 3200)))
			require.NoError(t, v.Activity(false))
			f.next(t, "audio")
			f.next(t, "commit")
			f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.committed", ItemID: "input"}
			f.events <- runtime.RealtimeEvent{Type: "conversation.item.input_audio_transcription." + tc.final, ItemID: tc.item, Transcript: tc.transcript, Delta: tc.transcript}
			f.next(t, "respond")
			f.response("created", "answer")
			if tc.replace {
				v.Waiting(VoiceWaiting{ApprovalID: "card", CardGeneration: 2})
			}
			call := runtime.RealtimeItem{Type: "function_call", Name: "answer", Status: "completed", CallID: "a", Arguments: fmt.Sprintf(`{"choice":%q}`, tc.choice)}
			f.response("done", "answer", call)
			result := f.next(t, "result")
			if tc.decision == "" {
				assert.Contains(t, result.Text, "click")
				ev.mu.Lock()
				defer ev.mu.Unlock()
				for _, e := range ev.evs {
					assert.NotEqual(t, "approve", e.Kind)
				}
				return
			}
			assert.Contains(t, result.Text, `"ok":true`)
			assert.Equal(t, VoiceEvent{Kind: "approve", ID: "card", Decision: tc.decision, CardGeneration: 1}, ev.next(t, "approve"))
		})
	}
}

// VOX-84: the cap limits outstanding audio, not the lifetime response count.
func TestVoiceOpenAIRetirePlayedItems(t *testing.T) {
	v, f, ev := openRealtime(t, VoiceOptions{}, "tap")
	f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.committed"}
	f.next(t, "respond")
	f.response("created", "r")
	for i := range 40 {
		id := fmt.Sprintf("out-%d", i)
		f.events <- runtime.RealtimeEvent{Type: "response.output_audio.delta", ItemID: id, ResponseID: "r", PCM: make([]byte, 4802)}
		assert.Equal(t, id, ev.next(t, "audio").PlaybackID)
		f.events <- runtime.RealtimeEvent{Type: "response.output_audio.done", ItemID: id, ResponseID: "r"}
		assert.Equal(t, id, ev.next(t, "playback_sealed").PlaybackID)
		require.NoError(t, v.PlaybackComplete(id, 100))
	}
	f.events <- runtime.RealtimeEvent{Type: "response.output_audio.delta", ItemID: "queued", ResponseID: "r", PCM: make([]byte, 4800)}
	assert.Equal(t, "queued", ev.next(t, "audio").PlaybackID)
	require.NoError(t, v.PlaybackComplete("queued", 100)) // cannot retire an unsealed item
	f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.speech_started"}
	f.next(t, "cancel")
	assert.Equal(t, "queued", ev.next(t, "interrupted").PlaybackID)
	v.Played("queued", 30)
	got := f.next(t, "truncate")
	assert.Equal(t, "queued", got.ID)
	assert.Equal(t, 30, got.PlayedMS)
}

func TestVoiceOpenAIInvalidTool(t *testing.T) {
	v, _, _ := openRealtime(t, VoiceOptions{}, "tap")
	for _, tc := range [][2]string{{"shell", "{}"}, {"run_task", `{"request":""}`}, {"stop", `{"request":"x"}`}, {"answer", "{"}, {"recent", `{"n":11}`}, {"run_task", `{"x":1}`}} {
		var result VoiceResult
		require.NoError(t, json.Unmarshal([]byte(v.link.(*openAILink).invoke(runtime.RealtimeItem{Name: tc[0], Arguments: tc[1]}, approvalUtterance{})), &result))
		assert.False(t, result.OK)
		assert.NotEmpty(t, result.Error)
	}
}

// VOX-84: cancel and drop stale chunks, truncate at playback not delivery.
func TestVoiceOpenAIInterrupt(t *testing.T) {
	v, f, ev := openRealtime(t, VoiceOptions{}, "hold")
	require.NoError(t, v.Activity(true))
	require.NoError(t, v.Audio(make([]byte, 3200)))
	require.NoError(t, v.Activity(false))
	f.next(t, "audio")
	f.next(t, "commit")
	f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.committed"}
	f.next(t, "respond")
	f.response("created", "first")
	chunk := runtime.RealtimeEvent{Type: "response.output_audio.delta", ItemID: "out", ResponseID: "first", PCM: make([]byte, 4800)}
	f.events <- chunk
	assert.Equal(t, "out", ev.next(t, "audio").PlaybackID)
	require.NoError(t, v.Activity(true))
	assert.Equal(t, "first", f.next(t, "cancel").ID)
	ev.next(t, "interrupted")
	v.Played("other", 90)
	v.Played("out", 42)
	assert.Equal(t, 42, f.next(t, "truncate").PlayedMS)
	f.events <- chunk
	f.response("done", "first")
	require.NoError(t, v.Audio(make([]byte, 3200)))
	require.NoError(t, v.Activity(false))
	f.next(t, "audio")
	f.next(t, "commit")
	f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.committed", ItemID: "second-hold"}
	f.next(t, "respond")
	f.response("created", "second")
	chunk.ResponseID = "second"
	chunk.ItemID = "second"
	f.events <- chunk
	assert.Equal(t, "second", ev.next(t, "audio").PlaybackID)
	f.response("done", "second")
	f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.speech_started"}
	ev.next(t, "interrupted")
	assert.Zero(t, f.next(t, "truncate").PlayedMS)
	f.Close()
	assert.Equal(t, "error", ev.next(t, "end").Text)
}

func TestVoiceOpenAIOutputOnly(t *testing.T) {
	for _, opts := range []VoiceOptions{{SampleVoice: "cedar"}, {SummaryOnly: true}} {
		v, f, ev := openRealtime(t, opts, "tap")
		assert.Empty(t, f.opts.Tools)
		assert.Error(t, v.Audio([]byte{1, 2}))
		assert.Error(t, v.Activity(true))
		f.next(t, "tell")
		f.next(t, "respond")
		f.response("created", "r")
		f.events <- runtime.RealtimeEvent{Type: "response.output_audio_transcript.delta", ResponseID: "r", Delta: "hello"}
		f.response("done", "r")
		assert.Equal(t, "hello", ev.said(t))
		assert.Equal(t, "summary", ev.next(t, "end").Text)
	}
}

// VOX-84: speech can precede response.created, and a successful response
// can cross the cancel. Neither late calls nor audio may reach the window.
func TestVoiceOpenAICancelBeforeCreated(t *testing.T) {
	v, f, ev := openRealtime(t, VoiceOptions{}, "tap")
	f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.committed"}
	f.next(t, "respond")
	f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.speech_started"}
	f.response("created", "stale")
	assert.Equal(t, "stale", f.next(t, "cancel").ID)
	f.response("done", "stale", runtime.RealtimeItem{Type: "function_call", Name: "run_task", CallID: "stale", Arguments: `{"request":"stale"}`, Status: "completed"})
	f.events <- runtime.RealtimeEvent{Type: "input_audio_buffer.committed"}
	f.next(t, "respond")
	v.End("off")
	assert.Equal(t, "off", ev.next(t, "end").Text)
	<-v.Done()
	assert.Error(t, v.Audio([]byte{0, 0}))
	ev.mu.Lock()
	defer ev.mu.Unlock()
	for _, e := range ev.evs {
		assert.NotEqual(t, "run_task", e.Kind)
	}
}

func TestVoiceOpenAIIdle(t *testing.T) {
	v, _, ev := openRealtime(t, VoiceOptions{}, "tap")
	v.mu.Lock()
	v.idleFor = time.Millisecond
	v.active = time.Now().Add(-time.Minute)
	v.mu.Unlock()
	go v.idleWatch(t.Context())
	assert.Equal(t, "idle", ev.next(t, "end").Text)
}
