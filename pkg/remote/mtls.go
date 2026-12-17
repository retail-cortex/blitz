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
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// MTLSConfig configures direct mutual-TLS remote access without any third-party
// mesh VPN (no Tailscale; Implements: REM-02).
type MTLSConfig struct {
	// ServerCert is a pre-loaded server certificate (takes precedence over file paths).
	ServerCert *tls.Certificate
	// ServerCertFile and ServerKeyFile load the server TLS keypair from disk.
	ServerCertFile string
	ServerKeyFile  string
	// ClientCAs trusts client certificates directly (takes precedence over ClientCAFile).
	ClientCAs *x509.CertPool
	// ClientCAFile loads PEM-encoded client CA certificates from disk.
	ClientCAFile string
	// RevokedSerials lists hex-encoded client certificate serial numbers that
	// must be rejected immediately with ErrCertRevoked (Implements: REM-03).
	RevokedSerials []string
	// AllowedSubjects optionally restricts verified client certificates to
	// matching CommonName, DNS SAN, or Email SAN entries.
	AllowedSubjects []string
}

// BuildServerTLSConfig constructs a hardened TLS 1.3 mutual-TLS configuration
// requiring verified client certificates, rejecting revoked serials, and
// enforcing optional subject allowlists (Implements: REM-02, REM-03).
func BuildServerTLSConfig(cfg MTLSConfig) (*tls.Config, error) {
	var cert tls.Certificate
	switch {
	case cfg.ServerCert != nil:
		cert = *cfg.ServerCert
	case cfg.ServerCertFile != "" && cfg.ServerKeyFile != "":
		loaded, err := tls.LoadX509KeyPair(cfg.ServerCertFile, cfg.ServerKeyFile)
		if err != nil {
			return nil, fmt.Errorf("load mTLS server certificate: %w", err)
		}
		cert = loaded
	default:
		return nil, errors.New("mTLS server certificate is required")
	}

	pool := cfg.ClientCAs
	if pool == nil {
		if cfg.ClientCAFile == "" {
			return nil, errors.New("mTLS client CA pool is required")
		}
		pemBytes, err := os.ReadFile(cfg.ClientCAFile)
		if err != nil {
			return nil, fmt.Errorf("read mTLS client CA file: %w", err)
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("mTLS client CA file contains no valid PEM certificates")
		}
	}

	revoked := map[string]bool{}
	for _, s := range cfg.RevokedSerials {
		norm := normalizeSerial(s)
		if norm != "" {
			revoked[norm] = true
		}
	}
	allowed := map[string]bool{}
	for _, subj := range cfg.AllowedSubjects {
		if s := strings.TrimSpace(subj); s != "" {
			allowed[s] = true
		}
	}

	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
		NextProtos:   []string{"h2", "http/1.1"},
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return fmt.Errorf("%w: client certificate required", ErrUnauthenticated)
			}
			leaf := cs.PeerCertificates[0]
			if revoked[normalizeSerial(leaf.SerialNumber.Text(16))] {
				return fmt.Errorf("%w: serial %s", ErrCertRevoked, leaf.SerialNumber.Text(16))
			}
			if len(allowed) > 0 && !certMatchesSubject(leaf, allowed) {
				return fmt.Errorf("%w: client certificate subject %q not allowlisted", ErrForbidden, leaf.Subject.CommonName)
			}
			return nil
		},
	}, nil
}

// BuildClientTLSConfig builds a TLS 1.3 client configuration for direct mTLS
// or org-relay connections (Implements: REM-02).
func BuildClientTLSConfig(cert tls.Certificate, rootCAs *x509.CertPool, serverName string) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		RootCAs:      rootCAs,
		ServerName:   serverName,
		// Negotiate http/1.1 for mTLS clients so TLS 1.3 post-handshake client-cert
		// rejection alerts are never obscured by HTTP/2 preface races (REM-03).
		NextProtos: []string{"http/1.1"},
	}
}

// NewHTTPClient builds an HTTP client with strict dial and read timeouts
// (Implements: REM-02, REM-03).
func NewHTTPClient(backoff BackoffConfig, tlsCfg *tls.Config) *http.Client {
	b := backoff.Normalized()
	tr := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: b.DialTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       tlsCfg,
		TLSHandshakeTimeout:   b.DialTimeout,
		ResponseHeaderTimeout: b.ReadTimeout,
		ForceAttemptHTTP2:     tlsCfg == nil || len(tlsCfg.Certificates) == 0,
	}
	return &http.Client{Transport: tr}
}

func normalizeSerial(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimPrefix(s, "0x")
	s = strings.ReplaceAll(s, ":", "")
	return strings.TrimLeft(s, "0")
}

func certMatchesSubject(leaf *x509.Certificate, allowed map[string]bool) bool {
	if allowed[leaf.Subject.CommonName] {
		return true
	}
	for _, dns := range leaf.DNSNames {
		if allowed[dns] {
			return true
		}
	}
	for _, email := range leaf.EmailAddresses {
		if allowed[email] {
			return true
		}
	}
	return false
}

// RelayConfig configures an outbound-only org-relay WebSocket stream for
// mobile/web remote control without opening any inbound port or using Tailscale
// (Implements: REM-02, REM-03).
type RelayConfig struct {
	// URL is the relay WebSocket endpoint (wss://...; ws:// permitted in tests).
	URL string
	// Token is the bearer credential presented to the relay.
	Token string
	// TLSConfig optionally enables mutual TLS to the org relay.
	TLSConfig *tls.Config
	// Tokens optionally validates per-message caller tokens arriving over the relay.
	Tokens *TokenStore
	// AllowDecisionAlways allows DECISION_ALWAYS over the relay when true (default false; REM-01).
	AllowDecisionAlways bool
	// Backoff configures connectivity- and sleep-aware reconnect behavior (REM-03).
	Backoff BackoffConfig
	// Tracker receives live connection status transitions.
	Tracker *StatusTracker
	// Backend handles approved remote commands against blitzd.
	Backend BridgeBackend
	// Dialer optionally overrides the WebSocket dialer (for tests).
	Dialer *websocket.Dialer
}

// RelayCommand is a JSON command frame received over an org-relay stream.
type RelayCommand struct {
	ID        string `json:"id"`
	Action    string `json:"action"` // "status", "approve", "answer", "run", "stop"
	Token     string `json:"token,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Decision  string `json:"decision,omitempty"`
	Text      string `json:"text,omitempty"`
}

// RelayResponse is a JSON response frame sent back over the org-relay stream.
type RelayResponse struct {
	ID         string   `json:"id"`
	OK         bool     `json:"ok"`
	Status     int      `json:"status,omitempty"`
	Code       string   `json:"code,omitempty"`
	Error      string   `json:"error,omitempty"`
	TurnID     string   `json:"turn_id,omitempty"`
	Workspaces []string `json:"workspaces,omitempty"`
}

// RelayClient maintains an outbound-only org-relay stream with strict timeouts
// and connectivity/sleep-aware backoff (Implements: REM-02, REM-03).
type RelayClient struct {
	cfg     RelayConfig
	outMu   sync.Mutex
	outCh   chan any
	dialer  *websocket.Dialer
	backoff BackoffConfig
}

// NewRelayClient validates cfg and returns an outbound-only RelayClient.
func NewRelayClient(cfg RelayConfig) (*RelayClient, error) {
	if strings.TrimSpace(cfg.URL) == "" {
		return nil, errors.New("relay URL is required")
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
	d := cfg.Dialer
	if d == nil {
		d = &websocket.Dialer{
			HandshakeTimeout: b.DialTimeout,
			TLSClientConfig:  cfg.TLSConfig,
		}
	}
	return &RelayClient{
		cfg:     cfg,
		outCh:   make(chan any, 64),
		dialer:  d,
		backoff: b,
	}, nil
}

// Emit queues a live BridgeEvent to be forwarded on the active relay stream.
func (r *RelayClient) Emit(ev BridgeEvent) {
	select {
	case r.outCh <- ev:
	default:
	}
}

// Run maintains the outbound org-relay stream until ctx is cancelled or a
// permanent auth/cert error (401/403/revoked cert) occurs (Implements: REM-02, REM-03).
func (r *RelayClient) Run(ctx context.Context) error {
	return RunWithBackoff(ctx, "relay", r.backoff, r.connectOnce)
}

func (r *RelayClient) connectOnce(ctx context.Context, markConnected func()) error {
	headers := http.Header{}
	if r.cfg.Token != "" {
		headers.Set("Authorization", "Bearer "+r.cfg.Token)
	}
	dialCtx, cancel := context.WithTimeout(ctx, r.backoff.DialTimeout)
	defer cancel()

	conn, resp, err := r.dialer.DialContext(dialCtx, r.cfg.URL, headers)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return &HTTPStatusError{StatusCode: resp.StatusCode, Body: "relay handshake rejected"}
		}
		return err
	}
	defer conn.Close()

	markConnected()
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(r.backoff.ReadTimeout))
	})

	writeDone := make(chan struct{})
	stopWrite := make(chan struct{})
	var writeMu sync.Mutex
	sendJSON := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(r.backoff.DialTimeout))
		return conn.WriteJSON(v)
	}

	go func() {
		defer close(writeDone)
		for {
			select {
			case <-ctx.Done():
				_ = conn.Close()
				return
			case <-stopWrite:
				return
			case msg := <-r.outCh:
				if err := sendJSON(msg); err != nil {
					return
				}
			}
		}
	}()
	defer func() {
		close(stopWrite)
		<-writeDone
	}()

	for {
		if err := conn.SetReadDeadline(time.Now().Add(r.backoff.ReadTimeout)); err != nil {
			return err
		}
		var cmd RelayCommand
		if err := conn.ReadJSON(&cmd); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		reply := r.handleCommand(ctx, cmd)
		if err := sendJSON(reply); err != nil {
			return err
		}
	}
}

func (r *RelayClient) handleCommand(ctx context.Context, cmd RelayCommand) RelayResponse {
	action := strings.ToLower(strings.TrimSpace(cmd.Action))
	path := relayActionPath(action)
	allowAlways := r.cfg.AllowDecisionAlways
	if r.cfg.Tokens != nil {
		p, err := r.cfg.Tokens.AuthenticateToken(cmd.Token)
		if err != nil {
			return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusUnauthorized, Code: "unauthenticated", Error: err.Error()}
		}
		if err := r.cfg.Tokens.Authorize(p, path); err != nil {
			return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusForbidden, Code: "forbidden", Error: err.Error()}
		}
		allowAlways = allowAlways || p.AllowDecisionAlways
	}
	if r.cfg.Backend == nil {
		return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusServiceUnavailable, Code: "no_backend", Error: "bridge backend not configured"}
	}

	switch action {
	case "status":
		ws, err := r.cfg.Backend.ListWorkspaces(ctx)
		if err != nil {
			return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusInternalServerError, Code: "internal", Error: err.Error()}
		}
		return RelayResponse{ID: cmd.ID, OK: true, Status: http.StatusOK, Workspaces: ws}
	case "approve":
		// REM-01: enforce remote approval rules (reject DECISION_ALWAYS by default).
		d, err := ParseApprovalDecision(cmd.Decision, allowAlways)
		if err != nil {
			status := http.StatusBadRequest
			code := "invalid_decision"
			if errors.Is(err, ErrForbidden) {
				status = http.StatusForbidden
				code = "decision_always_forbidden"
			}
			return RelayResponse{ID: cmd.ID, OK: false, Status: status, Code: code, Error: err.Error()}
		}
		if err := r.cfg.Backend.Approve(ctx, cmd.Workspace, cmd.RequestID, d); err != nil {
			return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusInternalServerError, Code: "approve_failed", Error: err.Error()}
		}
		return RelayResponse{ID: cmd.ID, OK: true, Status: http.StatusOK}
	case "answer":
		if err := r.cfg.Backend.Answer(ctx, cmd.Workspace, cmd.RequestID, cmd.Text); err != nil {
			return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusInternalServerError, Code: "answer_failed", Error: err.Error()}
		}
		return RelayResponse{ID: cmd.ID, OK: true, Status: http.StatusOK}
	case "run":
		turnID, err := r.cfg.Backend.StartTurn(ctx, cmd.Workspace, cmd.SessionID, cmd.Text)
		if err != nil {
			return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusInternalServerError, Code: "run_failed", Error: err.Error()}
		}
		return RelayResponse{ID: cmd.ID, OK: true, Status: http.StatusOK, TurnID: turnID}
	case "stop":
		if err := r.cfg.Backend.StopTurn(ctx, cmd.Workspace, cmd.TurnID); err != nil {
			return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusInternalServerError, Code: "stop_failed", Error: err.Error()}
		}
		return RelayResponse{ID: cmd.ID, OK: true, Status: http.StatusOK}
	default:
		return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusForbidden, Code: "forbidden", Error: fmt.Sprintf("unknown relay action %q", cmd.Action)}
	}
}

func relayActionPath(action string) string {
	switch action {
	case "status":
		return "/remote/v1/status"
	case "approve":
		return "/remote/v1/approve"
	case "answer":
		return "/remote/v1/answer"
	case "run":
		return "/remote/v1/run"
	case "stop":
		return "/remote/v1/stop"
	default:
		return "/remote/v1/unknown"
	}
}
