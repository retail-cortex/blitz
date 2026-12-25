// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const defaultSlackAPIBase = "https://slack.com/api"

// SlackConfig configures the outbound-only Slack Socket Mode bridge
// (no inbound listening port, no Tailscale; Implements: REM-01, REM-02, REM-03).
type SlackConfig struct {
	// AppToken is the Slack app-level token (xapp-...) with connections:write
	// scope, read from OS keychain or env (never written plaintext to config).
	AppToken string
	// BotToken is the Slack bot token (xoxb-...) used for posting status and
	// approval messages.
	BotToken string
	// AllowedUserIDs is the strict allowlist of Slack user_ids permitted to
	// observe or control blitzd. An empty list denies ALL users fail-closed (REM-02).
	AllowedUserIDs []string
	// AllowDecisionAlways permits DECISION_ALWAYS via Slack when explicitly
	// enabled; defaults to false (REM-01).
	AllowDecisionAlways bool
	// APIBaseURL overrides https://slack.com/api (primarily for tests).
	APIBaseURL string
	// Backoff configures connectivity- and sleep-aware reconnect behavior (REM-03).
	Backoff BackoffConfig
	// Tracker receives live connection state transitions (REM-03).
	Tracker *StatusTracker
	// Backend executes authorized commands against blitzd.
	Backend BridgeBackend
	// HTTPClient optionally overrides the outbound HTTP client.
	HTTPClient *http.Client
	// Dialer optionally overrides the outbound WebSocket dialer.
	Dialer *websocket.Dialer
}

// SlackBridge runs an outbound-only Slack Socket Mode WebSocket connection
// enforcing a strict Slack user_id allowlist and REM-01/REM-03 rules
// (Implements: REM-01, REM-02, REM-03).
type SlackBridge struct {
	cfg     SlackConfig
	allowed map[string]bool
	apiBase string
	http    *http.Client
	dialer  *websocket.Dialer
	backoff BackoffConfig
}

// NewSlackBridge validates cfg and returns an outbound-only SlackBridge.
func NewSlackBridge(cfg SlackConfig) (*SlackBridge, error) {
	if strings.TrimSpace(cfg.AppToken) == "" {
		return nil, errors.New("slack app token (xapp-...) is required for Socket Mode")
	}
	allowed := map[string]bool{}
	for _, id := range cfg.AllowedUserIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			allowed[trimmed] = true
		}
	}
	apiBase := strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = defaultSlackAPIBase
	}
	b := cfg.Backoff.Normalized()
	origOnState := b.OnState
	b.OnState = func(st StreamStatus) {
		if cfg.Tracker != nil {
			cfg.Tracker.Update(st)
		}
		if origOnState != nil {
			origOnState(st)
		}
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = NewHTTPClient(b, nil)
	}
	dialer := cfg.Dialer
	if dialer == nil {
		dialer = &websocket.Dialer{
			HandshakeTimeout: b.DialTimeout,
		}
	}
	return &SlackBridge{
		cfg:     cfg,
		allowed: allowed,
		apiBase: apiBase,
		http:    httpClient,
		dialer:  dialer,
		backoff: b,
	}, nil
}

// IsAllowedUser reports whether userID is in the strict Slack user_id allowlist.
// Returns false whenever userID is empty or the allowlist is empty (fail-closed; Implements: REM-02).
func (b *SlackBridge) IsAllowedUser(userID string) bool {
	if len(b.allowed) == 0 {
		return false
	}
	return b.allowed[strings.TrimSpace(userID)]
}

// Run maintains the outbound-only Slack Socket Mode connection using
// connectivity- and sleep-aware exponential backoff with full jitter
// (Implements: REM-02, REM-03).
func (b *SlackBridge) Run(ctx context.Context) error {
	return RunWithBackoff(ctx, "slack", b.backoff, b.connectOnce)
}

type slackOpenResponse struct {
	OK    bool   `json:"ok"`
	URL   string `json:"url"`
	Error string `json:"error"`
}

func (b *SlackBridge) openSocketURL(ctx context.Context) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, b.backoff.DialTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, b.apiBase+"/apps.connections.open", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+b.cfg.AppToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := b.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= http.StatusBadRequest {
		return "", &HTTPStatusError{StatusCode: resp.StatusCode, Body: string(body)}
	}
	var out slackOpenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode apps.connections.open response: %w", err)
	}
	if !out.OK {
		if isSlackPermanentAuthError(out.Error) {
			return "", fmt.Errorf("%w: slack %s", ErrAuthRejected, out.Error)
		}
		return "", fmt.Errorf("slack apps.connections.open failed: %s", out.Error)
	}
	if strings.TrimSpace(out.URL) == "" {
		return "", errors.New("slack apps.connections.open returned empty websocket URL")
	}
	return out.URL, nil
}

func isSlackPermanentAuthError(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "invalid_auth", "not_authed", "token_revoked", "account_inactive", "missing_scope", "token_expired":
		return true
	default:
		return false
	}
}

// slackEnvelope is the top-level Socket Mode WebSocket frame.
type slackEnvelope struct {
	EnvelopeID string          `json:"envelope_id"`
	Type       string          `json:"type"` // "hello", "disconnect", "events_api", "interactive"
	Reason     string          `json:"reason,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
}

type slackInteractivePayload struct {
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	Channel struct {
		ID string `json:"id"`
	} `json:"channel"`
	Actions []struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
	} `json:"actions"`
}

type slackEventsPayload struct {
	Event struct {
		Type    string `json:"type"`
		User    string `json:"user"`
		Channel string `json:"channel"`
		Text    string `json:"text"`
	} `json:"event"`
}

func (b *SlackBridge) connectOnce(ctx context.Context, markConnected func()) error {
	wsURL, err := b.openSocketURL(ctx)
	if err != nil {
		return err
	}
	conn, err := b.dialSocket(ctx, wsURL)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Ensure context cancellation unblocks any in-progress ReadJSON.
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()

	markConnected()
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(b.backoff.ReadTimeout))
	})

	return b.readSocketLoop(ctx, conn)
}

func (b *SlackBridge) dialSocket(ctx context.Context, wsURL string) (*websocket.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, b.backoff.DialTimeout)
	defer cancel()
	conn, resp, err := b.dialer.DialContext(dialCtx, wsURL, nil)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Body: "slack socket handshake rejected"}
		}
		return nil, err
	}
	return conn, nil
}

func (b *SlackBridge) readSocketLoop(ctx context.Context, conn *websocket.Conn) error {
	for {
		if err := conn.SetReadDeadline(time.Now().Add(b.backoff.ReadTimeout)); err != nil {
			return err
		}
		var env slackEnvelope
		if err := conn.ReadJSON(&env); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if err := b.ackEnvelope(conn, env.EnvelopeID); err != nil {
			return err
		}
		if err := b.dispatchEnvelope(ctx, env); err != nil {
			return err
		}
	}
}

func (b *SlackBridge) ackEnvelope(conn *websocket.Conn, envelopeID string) error {
	if envelopeID == "" {
		return nil
	}
	_ = conn.SetWriteDeadline(time.Now().Add(b.backoff.DialTimeout))
	return conn.WriteJSON(map[string]string{"envelope_id": envelopeID})
}

func (b *SlackBridge) dispatchEnvelope(ctx context.Context, env slackEnvelope) error {
	switch env.Type {
	case "hello":
		return nil
	case "disconnect":
		return fmt.Errorf("slack requested disconnect: %s", env.Reason)
	case "interactive":
		b.handleInteractive(ctx, env.Payload)
	case "events_api":
		b.handleEvent(ctx, env.Payload)
	}
	return nil
}

func (b *SlackBridge) handleInteractive(ctx context.Context, raw json.RawMessage) {
	var p slackInteractivePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	// REM-02: enforce strict Slack user_id allowlist fail-closed.
	if !b.IsAllowedUser(p.User.ID) {
		slog.Warn("slack remote action rejected: user not in allowlist", "user_id", p.User.ID)
		return
	}
	if b.cfg.Backend == nil {
		return
	}
	for _, act := range p.Actions {
		decisionName, workspace, reqID, ok := parseSlackApprovalAction(act.ActionID, act.Value)
		if !ok {
			continue
		}
		// REM-01: reject DECISION_ALWAYS by default.
		d, err := ParseApprovalDecision(decisionName, b.cfg.AllowDecisionAlways)
		if err != nil {
			b.postReply(ctx, p.Channel.ID, fmt.Sprintf("Rejected approval %s: %v", reqID, err))
			continue
		}
		if err := b.cfg.Backend.Approve(ctx, workspace, reqID, d); err != nil {
			b.postReply(ctx, p.Channel.ID, fmt.Sprintf("Approval %s failed: %v", reqID, err))
			continue
		}
		b.postReply(ctx, p.Channel.ID, fmt.Sprintf("Approval %s recorded (%s).", reqID, decisionName))
	}
}

func (b *SlackBridge) handleEvent(ctx context.Context, raw json.RawMessage) {
	var p slackEventsPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	// REM-02: enforce strict Slack user_id allowlist fail-closed.
	if !b.IsAllowedUser(p.Event.User) {
		slog.Warn("slack remote event rejected: user not in allowlist", "user_id", p.Event.User)
		return
	}
	if b.cfg.Backend == nil {
		return
	}
	fields := strings.Fields(stripSlackMention(p.Event.Text))
	if len(fields) == 0 {
		return
	}
	switch strings.ToLower(fields[0]) {
	case "status":
		b.handleStatusCommand(ctx, p.Event.Channel)
	case "approve":
		b.handleApproveCommand(ctx, p.Event.Channel, fields)
	case "run":
		b.handleRunCommand(ctx, p.Event.Channel, fields)
	case "stop":
		b.handleStopCommand(ctx, p.Event.Channel, fields)
	}
}

func (b *SlackBridge) handleStatusCommand(ctx context.Context, channel string) {
	ws, err := b.cfg.Backend.ListWorkspaces(ctx)
	if err != nil {
		b.postReply(ctx, channel, fmt.Sprintf("Status error: %v", err))
		return
	}
	if len(ws) == 0 {
		b.postReply(ctx, channel, "Blitz online. No open workspaces.")
		return
	}
	b.postReply(ctx, channel, "Blitz online. Workspaces: "+strings.Join(ws, ", "))
}

func (b *SlackBridge) handleApproveCommand(ctx context.Context, channel string, fields []string) {
	if len(fields) < 3 {
		b.postReply(ctx, channel, "Usage: approve <request_id> <once|session|deny> [workspace]")
		return
	}
	reqID, decisionName := fields[1], fields[2]
	workspace := ""
	if len(fields) >= 4 {
		workspace = fields[3]
	}
	// REM-01: reject DECISION_ALWAYS by default.
	d, err := ParseApprovalDecision(decisionName, b.cfg.AllowDecisionAlways)
	if err != nil {
		b.postReply(ctx, channel, fmt.Sprintf("Rejected approval %s: %v", reqID, err))
		return
	}
	if err := b.cfg.Backend.Approve(ctx, workspace, reqID, d); err != nil {
		b.postReply(ctx, channel, fmt.Sprintf("Approval %s failed: %v", reqID, err))
		return
	}
	b.postReply(ctx, channel, fmt.Sprintf("Approved %s (%s).", reqID, decisionName))
}

func (b *SlackBridge) handleRunCommand(ctx context.Context, channel string, fields []string) {
	if len(fields) < 3 {
		b.postReply(ctx, channel, "Usage: run <workspace> <prompt>")
		return
	}
	turnID, err := b.cfg.Backend.StartTurn(ctx, fields[1], "", strings.Join(fields[2:], " "))
	if err != nil {
		b.postReply(ctx, channel, fmt.Sprintf("Run failed: %v", err))
		return
	}
	b.postReply(ctx, channel, fmt.Sprintf("Started turn %s.", turnID))
}

func (b *SlackBridge) handleStopCommand(ctx context.Context, channel string, fields []string) {
	if len(fields) < 3 {
		b.postReply(ctx, channel, "Usage: stop <workspace> <turn_id>")
		return
	}
	if err := b.cfg.Backend.StopTurn(ctx, fields[1], fields[2]); err != nil {
		b.postReply(ctx, channel, fmt.Sprintf("Stop failed: %v", err))
		return
	}
	b.postReply(ctx, channel, fmt.Sprintf("Stopped turn %s.", fields[2]))
}

// PostApprovalRequest posts an interactive Slack approval card for ev.
// Never renders an "Always" button unless AllowDecisionAlways is explicitly enabled (Implements: REM-01, REM-02).
func (b *SlackBridge) PostApprovalRequest(ctx context.Context, channel string, ev BridgeEvent) error {
	if strings.TrimSpace(b.cfg.BotToken) == "" || strings.TrimSpace(channel) == "" {
		return nil
	}
	val := ev.Workspace + "|" + ev.RequestID
	buttons := []map[string]any{
		{"type": "button", "action_id": "approve_once", "value": val, "style": "primary", "text": map[string]string{"type": "plain_text", "text": "Approve Once"}},
		{"type": "button", "action_id": "approve_session", "value": val, "text": map[string]string{"type": "plain_text", "text": "Approve Session"}},
		{"type": "button", "action_id": "deny", "value": val, "style": "danger", "text": map[string]string{"type": "plain_text", "text": "Deny"}},
	}
	if b.cfg.AllowDecisionAlways {
		buttons = append(buttons, map[string]any{
			"type": "button", "action_id": "approve_always", "value": val,
			"text": map[string]string{"type": "plain_text", "text": "Always"},
		})
	}
	payload := map[string]any{
		"channel": channel,
		"text":    fmt.Sprintf("Approval requested for %s: %s", ev.Tool, ev.Detail),
		"blocks": []map[string]any{
			{"type": "section", "text": map[string]string{"type": "mrkdwn", "text": fmt.Sprintf("*Blitz approval request* (`%s`)\n*Tool:* `%s`\n%s", ev.RequestID, ev.Tool, ev.Detail)}},
			{"type": "actions", "elements": buttons},
		},
	}
	return b.postMessage(ctx, payload)
}

func (b *SlackBridge) postReply(ctx context.Context, channel, text string) {
	if strings.TrimSpace(b.cfg.BotToken) == "" || strings.TrimSpace(channel) == "" {
		return
	}
	_ = b.postMessage(ctx, map[string]any{"channel": channel, "text": text})
}

func (b *SlackBridge) postMessage(ctx context.Context, payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, b.backoff.DialTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, b.apiBase+"/chat.postMessage", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.cfg.BotToken)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := b.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return &HTTPStatusError{StatusCode: resp.StatusCode}
	}
	return nil
}

func parseSlackApprovalAction(actionID, value string) (decision, workspace, reqID string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(actionID)) {
	case "approve_once":
		decision = "once"
	case "approve_session":
		decision = "session"
	case "approve_always":
		decision = "always"
	case "deny":
		decision = "deny"
	default:
		return "", "", "", false
	}
	workspace, reqID, found := strings.Cut(value, "|")
	if !found {
		reqID = strings.TrimSpace(value)
		workspace = ""
	}
	if strings.TrimSpace(reqID) == "" {
		return "", "", "", false
	}
	return decision, strings.TrimSpace(workspace), strings.TrimSpace(reqID), true
}

func stripSlackMention(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "<@") {
		if idx := strings.IndexByte(text, '>'); idx != -1 {
			return strings.TrimSpace(text[idx+1:])
		}
	}
	return text
}
