// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSlackAllowlistFailClosed verifies REM-02: empty allowlist denies all users
// and only explicitly allowlisted Slack user_ids are permitted.
func TestSlackAllowlistFailClosed(t *testing.T) {
	emptyBridge, err := NewSlackBridge(SlackConfig{AppToken: "xapp-test"})
	require.NoError(t, err)
	assert.False(t, emptyBridge.IsAllowedUser("U12345"), "empty allowlist must fail closed")
	assert.False(t, emptyBridge.IsAllowedUser(""))

	bridge, err := NewSlackBridge(SlackConfig{
		AppToken:       "xapp-test",
		AllowedUserIDs: []string{"U_ALICE"},
	})
	require.NoError(t, err)
	assert.True(t, bridge.IsAllowedUser("U_ALICE"))
	assert.False(t, bridge.IsAllowedUser("U_EVE"))
	assert.False(t, bridge.IsAllowedUser(""))
}

// TestSlackSocketModeOutboundBridge verifies REM-01, REM-02, REM-03:
// outbound-only Socket Mode (apps.connections.open + WS), strict user_id
// allowlist, default rejection of DECISION_ALWAYS, and clean disconnect recovery.
func TestSlackSocketModeOutboundBridge(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	backend := &fakeBackend{workspaces: []string{"/repo/blitz"}}
	tracker := NewStatusTracker()

	var postedMu sync.Mutex
	var posted []string
	var acked []string
	allSent := make(chan struct{})

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps.connections.open":
			if r.Header.Get("Authorization") != "Bearer xapp-valid" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
				return
			}
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/socket"
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": wsURL})
		case "/chat.postMessage":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			postedMu.Lock()
			if txt, ok := body["text"].(string); ok {
				posted = append(posted, txt)
			}
			postedMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/socket":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()

			frames := []map[string]any{
				{"type": "hello"},
				// Unlisted user must be ignored completely (REM-02).
				{
					"envelope_id": "env-unlisted",
					"type":        "interactive",
					"payload": map[string]any{
						"user":    map[string]string{"id": "U_INTRUDER"},
						"channel": map[string]string{"id": "C1"},
						"actions": []map[string]string{{"action_id": "approve_once", "value": "/repo/blitz|req-intruder"}},
					},
				},
				// Allowlisted user attempting DECISION_ALWAYS must be rejected (REM-01).
				{
					"envelope_id": "env-always",
					"type":        "interactive",
					"payload": map[string]any{
						"user":    map[string]string{"id": "U_ALICE"},
						"channel": map[string]string{"id": "C1"},
						"actions": []map[string]string{{"action_id": "approve_always", "value": "/repo/blitz|req-1"}},
					},
				},
				// Allowlisted user approving ONCE must succeed (REM-01, REM-02).
				{
					"envelope_id": "env-once",
					"type":        "interactive",
					"payload": map[string]any{
						"user":    map[string]string{"id": "U_ALICE"},
						"channel": map[string]string{"id": "C1"},
						"actions": []map[string]string{{"action_id": "approve_once", "value": "/repo/blitz|req-1"}},
					},
				},
				// Allowlisted user status event command.
				{
					"envelope_id": "env-status",
					"type":        "events_api",
					"payload": map[string]any{
						"event": map[string]string{"type": "app_mention", "user": "U_ALICE", "channel": "C1", "text": "<@B1> status"},
					},
				},
			}
			for _, f := range frames {
				if err := conn.WriteJSON(f); err != nil {
					return
				}
				if id, ok := f["envelope_id"].(string); ok && id != "" {
					var ack map[string]string
					if err := conn.ReadJSON(&ack); err != nil {
						return
					}
					postedMu.Lock()
					acked = append(acked, ack["envelope_id"])
					postedMu.Unlock()
				}
			}
			close(allSent)
			<-r.Context().Done()
		}
	}))
	defer srv.Close()

	bridge, err := NewSlackBridge(SlackConfig{
		AppToken:       "xapp-valid",
		BotToken:       "xoxb-valid",
		AllowedUserIDs: []string{"U_ALICE"},
		APIBaseURL:     srv.URL,
		Tracker:        tracker,
		Backend:        backend,
		Backoff: BackoffConfig{
			Base:        10 * time.Millisecond,
			Max:         50 * time.Millisecond,
			DialTimeout: 2 * time.Second,
			ReadTimeout: 2 * time.Second,
			Online:      func(context.Context) bool { return true },
		},
	})
	require.NoError(t, err)

	mgr := NewBridgeManager(tracker, bridge, nil)
	ctx, cancel := context.WithCancel(context.Background())
	mgr.Start(ctx)

	select {
	case <-allSent:
	case <-time.After(5 * time.Second):
		cancel()
		mgr.Stop()
		t.Fatal("timed out waiting for Slack frames")
	}

	// Wait briefly for the final event's postMessage to complete before stopping.
	require.Eventually(t, func() bool {
		postedMu.Lock()
		defer postedMu.Unlock()
		return len(posted) >= 3
	}, 2*time.Second, 10*time.Millisecond)

	cancel()
	mgr.Stop()

	backend.mu.Lock()
	require.Len(t, backend.approvals, 1, "only allowlisted ONCE approval should reach backend")
	assert.Equal(t, "req-1", backend.approvals[0].reqID)
	assert.Equal(t, pb.Decision_DECISION_ONCE, backend.approvals[0].decision)
	backend.mu.Unlock()

	postedMu.Lock()
	assert.Equal(t, []string{"env-unlisted", "env-always", "env-once", "env-status"}, acked)
	joined := strings.Join(posted, "\n")
	assert.Contains(t, joined, "DECISION_ALWAYS")
	assert.Contains(t, joined, "Approval req-1 recorded (once)")
	assert.Contains(t, joined, "/repo/blitz")
	postedMu.Unlock()
}

// TestSlackInvalidAuthStopsImmediately verifies REM-03: permanent Slack auth
// errors stop immediately without entering a retry loop.
func TestSlackInvalidAuthStopsImmediately(t *testing.T) {
	var openCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		openCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
	}))
	defer srv.Close()

	tracker := NewStatusTracker()
	bridge, err := NewSlackBridge(SlackConfig{
		AppToken:       "xapp-revoked",
		AllowedUserIDs: []string{"U_ALICE"},
		APIBaseURL:     srv.URL,
		Tracker:        tracker,
		Backoff: BackoffConfig{
			Base:        10 * time.Millisecond,
			Max:         50 * time.Millisecond,
			DialTimeout: 2 * time.Second,
			ReadTimeout: 2 * time.Second,
			Online:      func(context.Context) bool { return true },
		},
	})
	require.NoError(t, err)

	err = bridge.Run(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAuthRejected)
	assert.Equal(t, int32(1), openCalls.Load(), "must stop immediately without retries on invalid_auth")
	assert.Equal(t, StateStopped, tracker.Snapshot().State)
}

// TestSlackPostApprovalRequestOmitsAlwaysByDefault verifies REM-01 & REM-02.
func TestSlackPostApprovalRequestOmitsAlwaysByDefault(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf strings.Builder
		var raw json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&raw)
		buf.Write(raw)
		gotBody = buf.String()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()

	bridge, err := NewSlackBridge(SlackConfig{
		AppToken:       "xapp-test",
		BotToken:       "xoxb-test",
		AllowedUserIDs: []string{"U_ALICE"},
		APIBaseURL:     srv.URL,
	})
	require.NoError(t, err)
	require.NoError(t, bridge.PostApprovalRequest(context.Background(), "C123", BridgeEvent{
		Workspace: "/repo/app",
		RequestID: "req-42",
		Tool:      "shell",
		Detail:    "go test ./...",
	}))
	assert.Contains(t, gotBody, "approve_once")
	assert.Contains(t, gotBody, "approve_session")
	assert.Contains(t, gotBody, "deny")
	assert.NotContains(t, gotBody, "approve_always", "DECISION_ALWAYS button must not be shown by default")

	// When explicitly opted in, approve_always button is included.
	optInBridge, err := NewSlackBridge(SlackConfig{
		AppToken:            "xapp-test",
		BotToken:            "xoxb-test",
		AllowedUserIDs:      []string{"U_ALICE"},
		AllowDecisionAlways: true,
		APIBaseURL:          srv.URL,
	})
	require.NoError(t, err)
	require.NoError(t, optInBridge.PostApprovalRequest(context.Background(), "C123", BridgeEvent{RequestID: "r2", Tool: "shell"}))
	assert.Contains(t, gotBody, "approve_always")

	// Empty bot token / channel is a no-op.
	noBot, err := NewSlackBridge(SlackConfig{AppToken: "xapp-test"})
	require.NoError(t, err)
	assert.NoError(t, noBot.PostApprovalRequest(context.Background(), "", BridgeEvent{}))
}

func TestSlackEventCommandsAndErrorPaths(t *testing.T) {
	_, err := NewSlackBridge(SlackConfig{})
	assert.Error(t, err)

	var replies []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chat.postMessage":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			replies = append(replies, body["text"].(string))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/apps.connections.open":
			switch r.Header.Get("Authorization") {
			case "Bearer xapp-401":
				w.WriteHeader(http.StatusUnauthorized)
			case "Bearer xapp-500":
				w.WriteHeader(http.StatusInternalServerError)
			case "Bearer xapp-badjson":
				_, _ = w.Write([]byte("{bad"))
			case "Bearer xapp-emptyurl":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": ""})
			case "Bearer xapp-transient":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "ratelimited"})
			}
		}
	}))
	defer srv.Close()

	// Test openSocketURL error classification.
	for _, tc := range []struct {
		token         string
		wantPermanent bool
	}{
		{"xapp-401", true},
		{"xapp-500", false},
		{"xapp-badjson", false},
		{"xapp-emptyurl", false},
		{"xapp-transient", false},
	} {
		b, err := NewSlackBridge(SlackConfig{AppToken: tc.token, APIBaseURL: srv.URL})
		require.NoError(t, err)
		_, err = b.openSocketURL(context.Background())
		require.Error(t, err)
		assert.Equal(t, tc.wantPermanent, IsPermanentError(err), "token=%s err=%v", tc.token, err)
	}

	// Test events_api command dispatch for approve, run, stop, usage, and unlisted user.
	backend := &fakeBackend{}
	b, err := NewSlackBridge(SlackConfig{
		AppToken:       "xapp-ok",
		BotToken:       "xoxb-ok",
		AllowedUserIDs: []string{"U_ALICE"},
		APIBaseURL:     srv.URL,
		Backend:        backend,
	})
	require.NoError(t, err)

	sendEvt := func(user, text string) {
		raw, _ := json.Marshal(map[string]any{
			"event": map[string]string{"type": "app_mention", "user": user, "channel": "C1", "text": text},
		})
		b.handleEvent(context.Background(), raw)
	}
	sendEvt("U_EVE", "status") // rejected
	sendEvt("U_ALICE", "status")
	sendEvt("U_ALICE", "approve") // usage
	sendEvt("U_ALICE", "approve r1 always /w")
	sendEvt("U_ALICE", "approve r1 session /w")
	sendEvt("U_ALICE", "run") // usage
	sendEvt("U_ALICE", "run /w fix tests")
	sendEvt("U_ALICE", "stop") // usage
	sendEvt("U_ALICE", "stop /w turn-123")

	mu.Lock()
	joined := strings.Join(replies, "\n")
	mu.Unlock()
	assert.Contains(t, joined, "No open workspaces")
	assert.Contains(t, joined, "Usage: approve")
	assert.Contains(t, joined, "Rejected approval r1")
	assert.Contains(t, joined, "Approved r1 (session)")
	assert.Contains(t, joined, "Started turn turn-123")
	assert.Contains(t, joined, "Stopped turn turn-123")

	// parseSlackApprovalAction & stripSlackMention edge cases.
	dec, ws, id, ok := parseSlackApprovalAction("approve_session", "req-only")
	assert.True(t, ok)
	assert.Equal(t, "session", dec)
	assert.Equal(t, "", ws)
	assert.Equal(t, "req-only", id)

	dec, _, _, ok = parseSlackApprovalAction("deny", "/w|req-2")
	assert.True(t, ok)
	assert.Equal(t, "deny", dec)

	_, _, _, ok = parseSlackApprovalAction("unknown", "x")
	assert.False(t, ok)
	_, _, _, ok = parseSlackApprovalAction("deny", "/w|")
	assert.False(t, ok)
	assert.Equal(t, "plain command", stripSlackMention("plain command"))
}
