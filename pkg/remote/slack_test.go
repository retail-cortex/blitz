// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package remote

import (
	"context"
	"encoding/json"
	"errors"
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

type mockSlackServer struct {
	srv     *httptest.Server
	mu      sync.Mutex
	posted  []string
	acked   []string
	allSent chan struct{}
}

func startMockSlackServer(t *testing.T, frames []map[string]any) *mockSlackServer {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	m := &mockSlackServer{allSent: make(chan struct{})}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps.connections.open":
			m.handleOpen(w, r)
		case "/chat.postMessage":
			m.handlePost(w, r)
		case "/socket":
			m.handleSocket(w, r, upgrader, frames)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockSlackServer) handleOpen(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer xapp-valid" {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
		return
	}
	wsURL := "ws" + strings.TrimPrefix(m.srv.URL, "http") + "/socket"
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": wsURL})
}

func (m *mockSlackServer) handlePost(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	m.mu.Lock()
	if txt, ok := body["text"].(string); ok {
		m.posted = append(m.posted, txt)
	}
	m.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (m *mockSlackServer) handleSocket(w http.ResponseWriter, r *http.Request, upgrader websocket.Upgrader, frames []map[string]any) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	_ = conn.WriteControl(websocket.PongMessage, []byte("pong"), time.Now().Add(time.Second))
	for _, f := range frames {
		if err := conn.WriteJSON(f); err != nil {
			return
		}
		if id, ok := f["envelope_id"].(string); ok && id != "" {
			var ack map[string]string
			if err := conn.ReadJSON(&ack); err != nil {
				return
			}
			m.mu.Lock()
			m.acked = append(m.acked, ack["envelope_id"])
			m.mu.Unlock()
		}
	}
	close(m.allSent)
	<-r.Context().Done()
}

func slackInteractiveFrame(envID, userID, actionID, value string) map[string]any {
	return map[string]any{
		"envelope_id": envID,
		"type":        "interactive",
		"payload": map[string]any{
			"user":    map[string]string{"id": userID},
			"channel": map[string]string{"id": "C1"},
			"actions": []map[string]string{{"action_id": actionID, "value": value}},
		},
	}
}

func slackEventFrame(envID, userID, text string) map[string]any {
	return map[string]any{
		"envelope_id": envID,
		"type":        "events_api",
		"payload": map[string]any{
			"event": map[string]string{"type": "app_mention", "user": userID, "channel": "C1", "text": text},
		},
	}
}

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
// allowlist, default rejection of DECISION_ALWAYS, and clean shutdown.
func TestSlackSocketModeOutboundBridge(t *testing.T) {
	frames := []map[string]any{
		{"type": "hello"},
		slackInteractiveFrame("env-unlisted", "U_INTRUDER", "approve_once", "/repo/blitz|req-intruder"),
		slackInteractiveFrame("env-always", "U_ALICE", "approve_always", "/repo/blitz|req-1"),
		slackInteractiveFrame("env-once", "U_ALICE", "approve_once", "/repo/blitz|req-1"),
		slackEventFrame("env-status", "U_ALICE", "<@B1> status"),
	}
	mock := startMockSlackServer(t, frames)
	backend := &fakeBackend{workspaces: []string{"/repo/blitz"}}
	tracker := NewStatusTracker()

	var onStateCount atomic.Int32
	bridge, err := NewSlackBridge(SlackConfig{
		AppToken:       "xapp-valid",
		BotToken:       "xoxb-valid",
		AllowedUserIDs: []string{"U_ALICE"},
		APIBaseURL:     mock.srv.URL,
		Tracker:        tracker,
		Backend:        backend,
		Backoff:        testFastBackoff(func(StreamStatus) { onStateCount.Add(1) }),
	})
	require.NoError(t, err)

	mgr := NewBridgeManager(tracker, bridge, nil)
	ctx, cancel := context.WithCancel(context.Background())
	mgr.Start(ctx)

	select {
	case <-mock.allSent:
	case <-time.After(5 * time.Second):
		cancel()
		mgr.Stop()
		t.Fatal("timed out waiting for Slack frames")
	}

	require.Eventually(t, func() bool {
		mock.mu.Lock()
		defer mock.mu.Unlock()
		return len(mock.posted) >= 3
	}, 2*time.Second, 10*time.Millisecond)

	cancel()
	mgr.Stop()

	backend.mu.Lock()
	require.Len(t, backend.approvals, 1, "only allowlisted ONCE approval should reach backend")
	assert.Equal(t, "req-1", backend.approvals[0].reqID)
	assert.Equal(t, pb.Decision_DECISION_ONCE, backend.approvals[0].decision)
	backend.mu.Unlock()

	mock.mu.Lock()
	assert.Equal(t, []string{"env-unlisted", "env-always", "env-once", "env-status"}, mock.acked)
	joined := strings.Join(mock.posted, "\n")
	mock.mu.Unlock()
	assert.Contains(t, joined, "DECISION_ALWAYS")
	assert.Contains(t, joined, "Approval req-1 recorded (once)")
	assert.Contains(t, joined, "/repo/blitz")
	assert.Greater(t, onStateCount.Load(), int32(0))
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
		Backoff:        testFastBackoff(nil),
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
		var raw json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&raw)
		gotBody = string(raw)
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

	noBot, err := NewSlackBridge(SlackConfig{AppToken: "xapp-test"})
	require.NoError(t, err)
	assert.NoError(t, noBot.PostApprovalRequest(context.Background(), "", BridgeEvent{}))
}

func TestSlackOpenSocketURLErrors(t *testing.T) {
	_, err := NewSlackBridge(SlackConfig{})
	assert.Error(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	}))
	defer srv.Close()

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

	// Invalid API base URL triggers http.NewRequestWithContext error.
	badURL, err := NewSlackBridge(SlackConfig{AppToken: "xapp-ok", APIBaseURL: "http://\x7fbad"})
	require.NoError(t, err)
	_, err = badURL.openSocketURL(context.Background())
	assert.Error(t, err)

	// Closed server triggers http.Do error.
	closedSrv := httptest.NewServer(http.NotFoundHandler())
	closedSrv.Close()
	unreachable, err := NewSlackBridge(SlackConfig{AppToken: "xapp-ok", APIBaseURL: closedSrv.URL})
	require.NoError(t, err)
	_, err = unreachable.openSocketURL(context.Background())
	assert.Error(t, err)
}

func TestSlackSocketHandshakeAndDisconnect(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps.connections.open":
			mode := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer xapp-")
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/" + mode
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": wsURL})
		case "/ws/403":
			w.WriteHeader(http.StatusForbidden)
		case "/ws/503":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/ws/disconnect":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.WriteJSON(map[string]any{"type": "disconnect", "reason": "refresh_requested"})
		case "/ws/drop":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			conn.Close()
		}
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name          string
		token         string
		wantPermanent bool
		wantSubstr    string
	}{
		{"403 handshake is permanent", "xapp-403", true, "http 403"},
		{"503 handshake is transient", "xapp-503", false, ""},
		{"disconnect frame returns reason", "xapp-disconnect", false, "refresh_requested"},
		{"abrupt close returns read error", "xapp-drop", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := NewSlackBridge(SlackConfig{
				AppToken:   tc.token,
				APIBaseURL: srv.URL,
				Backoff:    testFastBackoff(nil),
			})
			require.NoError(t, err)
			err = b.connectOnce(context.Background(), func() {})
			require.Error(t, err)
			assert.Equal(t, tc.wantPermanent, IsPermanentError(err))
			assert.Contains(t, err.Error(), tc.wantSubstr)
		})
	}
}

func TestSlackEventCommandsAndBackendErrors(t *testing.T) {
	mock := startMockSlackServer(t, nil)
	backend := &fakeBackend{}
	b, err := NewSlackBridge(SlackConfig{
		AppToken:       "xapp-ok",
		BotToken:       "xoxb-ok",
		AllowedUserIDs: []string{"U_ALICE"},
		APIBaseURL:     mock.srv.URL,
		Backend:        backend,
	})
	require.NoError(t, err)

	sendEvt := func(user, text string) {
		raw, _ := json.Marshal(map[string]any{
			"event": map[string]string{"type": "app_mention", "user": user, "channel": "C1", "text": text},
		})
		b.handleEvent(context.Background(), raw)
	}
	b.handleEvent(context.Background(), []byte("{bad-json"))
	sendEvt("U_EVE", "status")
	sendEvt("U_ALICE", "   ")
	sendEvt("U_ALICE", "status")
	sendEvt("U_ALICE", "approve")
	sendEvt("U_ALICE", "approve r1 always /w")
	sendEvt("U_ALICE", "approve r1 session /w")
	sendEvt("U_ALICE", "run")
	sendEvt("U_ALICE", "run /w fix tests")
	sendEvt("U_ALICE", "stop")
	sendEvt("U_ALICE", "stop /w turn-123")

	// Backend failure replies for all four commands.
	boom := errors.New("backend failure")
	backend.listErr, backend.approveErr, backend.startErr, backend.stopErr = boom, boom, boom, boom
	sendEvt("U_ALICE", "status")
	sendEvt("U_ALICE", "approve r2 once /w")
	sendEvt("U_ALICE", "run /w hello")
	sendEvt("U_ALICE", "stop /w t2")

	mock.mu.Lock()
	joined := strings.Join(mock.posted, "\n")
	mock.mu.Unlock()
	for _, want := range []string{
		"No open workspaces",
		"Usage: approve",
		"Rejected approval r1",
		"Approved r1 (session)",
		"Usage: run",
		"Started turn turn-123",
		"Usage: stop",
		"Stopped turn turn-123",
		"Status error:",
		"Approval r2 failed:",
		"Run failed:",
		"Stop failed:",
	} {
		assert.Contains(t, joined, want)
	}
}

func TestSlackInteractiveAndHelpersEdgeCases(t *testing.T) {
	mock := startMockSlackServer(t, nil)
	noBackend, err := NewSlackBridge(SlackConfig{
		AppToken:       "xapp-ok",
		AllowedUserIDs: []string{"U_ALICE"},
		APIBaseURL:     mock.srv.URL,
	})
	require.NoError(t, err)
	noBackend.handleInteractive(context.Background(), []byte("{bad"))
	noBackend.handleInteractive(context.Background(), []byte(`{"user":{"id":"U_ALICE"}}`))
	noBackend.handleEvent(context.Background(), []byte(`{"event":{"user":"U_ALICE","text":"status"}}`))
	noBackend.postReply(context.Background(), "C1", "ignored without bot token")

	errBridge, err := NewSlackBridge(SlackConfig{
		AppToken:       "xapp-ok",
		BotToken:       "xoxb-ok",
		AllowedUserIDs: []string{"U_ALICE"},
		APIBaseURL:     mock.srv.URL,
		Backend:        &fakeBackend{approveErr: errors.New("approve boom")},
	})
	require.NoError(t, err)
	errBridge.handleInteractive(context.Background(), []byte(`{
		"user":{"id":"U_ALICE"},
		"channel":{"id":"C1"},
		"actions":[
			{"action_id":"unknown","value":"/w|r0"},
			{"action_id":"approve_once","value":"/w|r9"}
		]
	}`))
	mock.mu.Lock()
	joined := strings.Join(mock.posted, "\n")
	mock.mu.Unlock()
	assert.Contains(t, joined, "Approval r9 failed")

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

func TestSlackPostMessageErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	b, err := NewSlackBridge(SlackConfig{AppToken: "xapp-ok", BotToken: "xoxb-ok", APIBaseURL: srv.URL})
	require.NoError(t, err)
	assert.Error(t, b.postMessage(context.Background(), map[string]any{"bad": make(chan int)}))
	var httpErr *HTTPStatusError
	err = b.postMessage(context.Background(), map[string]any{"channel": "C1", "text": "hi"})
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusInternalServerError, httpErr.StatusCode)

	badBase, err := NewSlackBridge(SlackConfig{AppToken: "xapp-ok", BotToken: "xoxb-ok", APIBaseURL: "http://\x7fbad"})
	require.NoError(t, err)
	assert.Error(t, badBase.postMessage(context.Background(), map[string]any{"channel": "C1", "text": "hi"}))

	closedSrv := httptest.NewServer(http.NotFoundHandler())
	closedSrv.Close()
	unreachable, err := NewSlackBridge(SlackConfig{AppToken: "xapp-ok", BotToken: "xoxb-ok", APIBaseURL: closedSrv.URL})
	require.NoError(t, err)
	assert.Error(t, unreachable.postMessage(context.Background(), map[string]any{"channel": "C1", "text": "hi"}))
}
