// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"encoding/base64"
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// RealtimeItem is a final response output item, never a streaming argument delta.
type RealtimeItem struct {
	Type, Name, Arguments, Status string
	CallID                        string `json:"call_id"`
}

type realtimeError struct{ Code, Type string }

// RealtimeEvent is the subset of the GA protocol used by Blitz (VOX-82).
type RealtimeEvent struct {
	Type, Delta, Transcript string
	ItemID                  string `json:"item_id"`
	ResponseID              string `json:"response_id"`
	ContentIndex            int    `json:"content_index"`
	Session                 struct {
		Type, Model string
		Audio       struct{ Output struct{ Voice string } }
	}
	Error    realtimeError
	Response struct {
		ID, Status string
		Output     []RealtimeItem
		Details    struct{ Error realtimeError } `json:"status_details"`
	}
	PCM []byte `json:"-"`
}

func (e realtimeError) problem() error {
	switch e.Code {
	case "invalid_api_key", "invalid_authentication":
		return ErrRealtimeKey
	case "model_not_found", "permission_denied", "invalid_model", "invalid_voice":
		return ErrRealtimeModel
	case "insufficient_quota", "rate_limit_exceeded", "billing_hard_limit_reached":
		return ErrRealtimeQuota
	}
	if e.Type == "insufficient_quota" || e.Type == "rate_limit_error" {
		return ErrRealtimeQuota
	}
	return ErrRealtimeStopped
}

// RealtimeCommand is one ordered action on the socket. Audio is 16 kHz;
// PlayedMS is playback, not the length of the audio sent (VOX-84).
type RealtimeCommand struct {
	Kind, ID, Text         string
	Audio                  []byte
	PlayedMS, ContentIndex int
	CardEpoch              uint64 // local hold-start metadata; never sent to the provider
}

type realtimeSocket struct {
	conn     *websocket.Conn
	stop     func() bool
	mu       sync.Mutex
	shift    *pitchShifter
	buffered int
}

func (s *realtimeSocket) Close() { s.stop(); _ = s.conn.Close() }

func (s *realtimeSocket) Read() (RealtimeEvent, error) {
	var e RealtimeEvent
	kind, data, err := s.conn.ReadMessage()
	if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &e) != nil || e.Type == "" {
		return RealtimeEvent{}, ErrRealtimeStopped
	}
	switch e.Type {
	case "error":
		// A completed response can cross our targeted cancel in flight.
		if e.Error.Code != "response_cancel_not_active" {
			return RealtimeEvent{}, e.Error.problem()
		}
	case "response.done":
		if e.Response.Status == "failed" {
			return RealtimeEvent{}, e.Response.Details.Error.problem()
		}
	case "response.output_audio.delta":
		e.PCM, err = base64.StdEncoding.DecodeString(e.Delta)
		if err != nil || len(e.PCM) == 0 || len(e.PCM)%2 != 0 || len(e.PCM) > 240000 || e.ItemID == "" || e.ResponseID == "" || e.ContentIndex < 0 {
			return RealtimeEvent{}, ErrRealtimeStopped
		}
	}
	return e, nil
}

func (s *realtimeSocket) write(m map[string]any) error {
	data, err := json.Marshal(m)
	if err != nil || len(data) > 1<<20 {
		return ErrRealtimeStopped
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
	if s.conn.WriteMessage(websocket.TextMessage, data) != nil {
		return ErrRealtimeStopped
	}
	return nil
}

func (s *realtimeSocket) appendPCM(pcm []byte) error {
	if len(pcm) == 0 {
		return nil
	}
	s.buffered += len(pcm)
	return s.write(map[string]any{"type": "input_audio_buffer.append", "audio": pcm})
}

func (s *realtimeSocket) Send(c RealtimeCommand) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch c.Kind {
	case "audio":
		if len(c.Audio) > 32000 || len(c.Audio)%2 != 0 {
			return ErrRealtimeStopped
		}
		return s.appendPCM(s.shift.write(c.Audio))
	case "commit":
		tail := s.shift.flush()
		// The API requires at least 100 ms. Pad short holds with silence.
		if missing := 4800 - s.buffered - len(tail); missing > 0 {
			tail = append(tail, make([]byte, missing)...)
		}
		if err := s.appendPCM(tail); err != nil {
			return err
		}
		s.buffered = 0
		return s.write(map[string]any{"type": "input_audio_buffer.commit"})
	case "tell":
		return s.write(map[string]any{"type": "conversation.item.create", "item": map[string]any{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": c.Text}}}})
	case "result":
		return s.write(map[string]any{"type": "conversation.item.create", "item": map[string]string{"type": "function_call_output", "call_id": c.ID, "output": c.Text}})
	case "respond":
		return s.write(map[string]any{"type": "response.create"})
	case "cancel":
		return s.write(map[string]any{"type": "response.cancel", "response_id": c.ID})
	case "truncate":
		return s.write(map[string]any{"type": "conversation.item.truncate", "item_id": c.ID, "content_index": c.ContentIndex, "audio_end_ms": c.PlayedMS})
	}
	return ErrRealtimeStopped
}
