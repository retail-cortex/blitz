// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package wirefake

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Realtime is one local GA socket, with no production endpoint override.
type Realtime struct {
	t        testing.TB
	srv      *httptest.Server
	peer     chan *websocket.Conn
	messages chan map[string]any
	stopped  chan struct{}
}

// NewRealtime checks the handshake and PCM setup, then accepts it or
// sends rejection (raw JSON). The test drives subsequent server events.
func NewRealtime(t testing.TB, rejection string) *Realtime {
	t.Helper()
	f := &Realtime{t: t, peer: make(chan *websocket.Conn, 1), messages: make(chan map[string]any, 32), stopped: make(chan struct{})}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(f.stopped)
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		if c.WriteJSON(map[string]string{"type": "session.created"}) != nil {
			return
		}
		var setup struct {
			Type    string
			Session struct {
				Type, Instructions string
				Audio              struct {
					Input, Output struct {
						Format struct {
							Type string
							Rate int
						}
						Voice string
					}
				}
			}
		}
		_, data, err := c.ReadMessage()
		if err != nil {
			return
		}
		if json.Unmarshal(data, &setup) != nil || setup.Type != "session.update" || setup.Session.Type != "realtime" || setup.Session.Audio.Input.Format.Rate != 24000 || setup.Session.Audio.Output.Format != setup.Session.Audio.Input.Format || setup.Session.Audio.Input.Format.Type != "audio/pcm" || setup.Session.Audio.Output.Voice == "" || setup.Session.Instructions == "" {
			t.Error("invalid Realtime setup")
			return
		}
		var msg map[string]any
		_ = json.Unmarshal(data, &msg)
		session := msg["session"].(map[string]any)
		session["model"] = "gpt-realtime"
		f.messages <- msg
		if rejection != "" {
			_ = c.WriteMessage(websocket.TextMessage, []byte(rejection))
			return
		}
		if c.WriteJSON(map[string]any{"type": "session.updated", "session": session}) != nil {
			return
		}
		// Hand off the sole writer only after setup has finished.
		f.peer <- c
		for {
			var m map[string]any
			if c.ReadJSON(&m) != nil {
				return
			}
			select {
			case f.messages <- m:
			case <-t.Context().Done():
				return
			}
		}
	}))
	t.Cleanup(func() { f.Drop(); f.srv.Close() })
	return f
}

// Dial verifies the exact destination and authentication before redirecting locally.
func (f *Realtime) Dial(ctx context.Context, dest string, h http.Header) (*websocket.Conn, *http.Response, error) {
	if dest != "wss://api.openai.com/v1/realtime?model=gpt-realtime" || h.Get("Authorization") != "Bearer test-key" || len(h) != 1 {
		return nil, nil, errors.New("wrong endpoint or authorization")
	}
	return websocket.DefaultDialer.DialContext(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http"), h)
}

// Drop closes the connection without a response.
func (f *Realtime) Drop() {
	select {
	case c := <-f.peer:
		_ = c.Close()
	default:
	}
}

// Send injects one frame.
func (f *Realtime) Send(raw string) {
	f.t.Helper()
	select {
	case c := <-f.peer:
		err := c.WriteMessage(websocket.TextMessage, []byte(raw))
		f.peer <- c
		if err != nil {
			f.t.Fatal(err)
		}
	case <-time.After(time.Second):
		f.t.Fatal("no socket")
	}
}

// Next asserts the next client event's type.
func (f *Realtime) Next(kind string) map[string]any {
	f.t.Helper()
	select {
	case m := <-f.messages:
		if m["type"] != kind {
			f.t.Fatalf("expected %s, got %v", kind, m["type"])
		}
		return m
	case <-time.After(3 * time.Second):
		f.t.Fatalf("missing %s", kind)
		return nil
	}
}

// Stopped closes on disconnect.
func (f *Realtime) Stopped() <-chan struct{} { return f.stopped }
