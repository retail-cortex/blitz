// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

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
	cert, err := loadServerCertificate(cfg)
	if err != nil {
		return nil, err
	}
	pool, err := loadClientCAPool(cfg)
	if err != nil {
		return nil, err
	}
	revoked := buildNormalizedSet(cfg.RevokedSerials, normalizeSerial)
	allowed := buildNormalizedSet(cfg.AllowedSubjects, strings.TrimSpace)

	return &tls.Config{
		MinVersion:       tls.VersionTLS13,
		Certificates:     []tls.Certificate{cert},
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        pool,
		NextProtos:       []string{"h2", "http/1.1"},
		VerifyConnection: buildPeerVerifier(revoked, allowed),
	}, nil
}

func loadServerCertificate(cfg MTLSConfig) (tls.Certificate, error) {
	if cfg.ServerCert != nil {
		return *cfg.ServerCert, nil
	}
	if cfg.ServerCertFile == "" || cfg.ServerKeyFile == "" {
		return tls.Certificate{}, errors.New("mTLS server certificate is required")
	}
	loaded, err := tls.LoadX509KeyPair(cfg.ServerCertFile, cfg.ServerKeyFile)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load mTLS server certificate: %w", err)
	}
	return loaded, nil
}

func loadClientCAPool(cfg MTLSConfig) (*x509.CertPool, error) {
	if cfg.ClientCAs != nil {
		return cfg.ClientCAs, nil
	}
	if cfg.ClientCAFile == "" {
		return nil, errors.New("mTLS client CA pool is required")
	}
	pemBytes, err := os.ReadFile(cfg.ClientCAFile)
	if err != nil {
		return nil, fmt.Errorf("read mTLS client CA file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, errors.New("mTLS client CA file contains no valid PEM certificates")
	}
	return pool, nil
}

func buildNormalizedSet(items []string, norm func(string) string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, item := range items {
		if v := norm(item); v != "" {
			out[v] = true
		}
	}
	return out
}

func buildPeerVerifier(revoked, allowed map[string]bool) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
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
	}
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
	conn, err := r.dialRelay(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	markConnected()
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(r.backoff.ReadTimeout))
	})

	var writeMu sync.Mutex
	sendJSON := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(r.backoff.DialTimeout))
		return conn.WriteJSON(v)
	}

	stopWriter := r.startRelayWriter(ctx, conn, sendJSON)
	defer stopWriter()

	return r.readRelayLoop(ctx, conn, sendJSON)
}

func (r *RelayClient) dialRelay(ctx context.Context) (*websocket.Conn, error) {
	headers := http.Header{}
	if r.cfg.Token != "" {
		headers.Set("Authorization", "Bearer "+r.cfg.Token)
	}
	dialCtx, cancel := context.WithTimeout(ctx, r.backoff.DialTimeout)
	defer cancel()

	conn, resp, err := r.dialer.DialContext(dialCtx, r.cfg.URL, headers)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Body: "relay handshake rejected"}
		}
		return nil, err
	}
	return conn, nil
}

func (r *RelayClient) startRelayWriter(ctx context.Context, conn *websocket.Conn, sendJSON func(any) error) func() {
	writeDone := make(chan struct{})
	stopWrite := make(chan struct{})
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
	return func() {
		close(stopWrite)
		<-writeDone
	}
}

func (r *RelayClient) readRelayLoop(ctx context.Context, conn *websocket.Conn, sendJSON func(any) error) error {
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
		if err := sendJSON(r.handleCommand(ctx, cmd)); err != nil {
			return err
		}
	}
}

func (r *RelayClient) handleCommand(ctx context.Context, cmd RelayCommand) RelayResponse {
	action := strings.ToLower(strings.TrimSpace(cmd.Action))
	allowAlways, errResp := r.authorizeCommand(cmd, relayActionPath(action))
	if errResp != nil {
		return *errResp
	}
	if r.cfg.Backend == nil {
		return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusServiceUnavailable, Code: "no_backend", Error: "bridge backend not configured"}
	}
	return r.dispatchCommand(ctx, action, cmd, allowAlways)
}

func (r *RelayClient) authorizeCommand(cmd RelayCommand, path string) (bool, *RelayResponse) {
	allowAlways := r.cfg.AllowDecisionAlways
	if r.cfg.Tokens == nil {
		return allowAlways, nil
	}
	p, err := r.cfg.Tokens.AuthenticateToken(cmd.Token)
	if err != nil {
		return false, &RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusUnauthorized, Code: "unauthenticated", Error: err.Error()}
	}
	if err := r.cfg.Tokens.Authorize(p, path); err != nil {
		return false, &RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusForbidden, Code: "forbidden", Error: err.Error()}
	}
	return allowAlways || p.AllowDecisionAlways, nil
}

func (r *RelayClient) dispatchCommand(ctx context.Context, action string, cmd RelayCommand, allowAlways bool) RelayResponse {
	switch action {
	case "status":
		return r.handleStatusCommand(ctx, cmd)
	case "approve":
		return r.handleApproveCommand(ctx, cmd, allowAlways)
	case "answer":
		return commandResult(cmd.ID, "answer_failed", r.cfg.Backend.Answer(ctx, cmd.Workspace, cmd.RequestID, cmd.Text))
	case "run":
		return r.handleRunCommand(ctx, cmd)
	case "stop":
		return commandResult(cmd.ID, "stop_failed", r.cfg.Backend.StopTurn(ctx, cmd.Workspace, cmd.TurnID))
	default:
		return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusForbidden, Code: "forbidden", Error: fmt.Sprintf("unknown relay action %q", cmd.Action)}
	}
}

func (r *RelayClient) handleStatusCommand(ctx context.Context, cmd RelayCommand) RelayResponse {
	ws, err := r.cfg.Backend.ListWorkspaces(ctx)
	if err != nil {
		return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusInternalServerError, Code: "internal", Error: err.Error()}
	}
	return RelayResponse{ID: cmd.ID, OK: true, Status: http.StatusOK, Workspaces: ws}
}

func (r *RelayClient) handleApproveCommand(ctx context.Context, cmd RelayCommand, allowAlways bool) RelayResponse {
	// REM-01: enforce remote approval rules (reject DECISION_ALWAYS by default).
	d, err := ParseApprovalDecision(cmd.Decision, allowAlways)
	if err != nil {
		status, code := http.StatusBadRequest, "invalid_decision"
		if errors.Is(err, ErrForbidden) {
			status, code = http.StatusForbidden, "decision_always_forbidden"
		}
		return RelayResponse{ID: cmd.ID, OK: false, Status: status, Code: code, Error: err.Error()}
	}
	return commandResult(cmd.ID, "approve_failed", r.cfg.Backend.Approve(ctx, cmd.Workspace, cmd.RequestID, d))
}

func (r *RelayClient) handleRunCommand(ctx context.Context, cmd RelayCommand) RelayResponse {
	turnID, err := r.cfg.Backend.StartTurn(ctx, cmd.Workspace, cmd.SessionID, cmd.Text)
	if err != nil {
		return RelayResponse{ID: cmd.ID, OK: false, Status: http.StatusInternalServerError, Code: "run_failed", Error: err.Error()}
	}
	return RelayResponse{ID: cmd.ID, OK: true, Status: http.StatusOK, TurnID: turnID}
}

func commandResult(id, errCode string, err error) RelayResponse {
	if err != nil {
		return RelayResponse{ID: id, OK: false, Status: http.StatusInternalServerError, Code: errCode, Error: err.Error()}
	}
	return RelayResponse{ID: id, OK: true, Status: http.StatusOK}
}

func relayActionPath(action string) string {
	switch action {
	case "status":
		return pathRemoteStatus
	case "approve":
		return pathRemoteApprove
	case "answer":
		return pathRemoteAnswer
	case "run":
		return pathRemoteRun
	case "stop":
		return pathRemoteStop
	default:
		return "/remote/v1/unknown"
	}
}
