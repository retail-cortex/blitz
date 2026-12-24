// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/remote"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/retail-cortex/blitz/pkg/socket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// RemoteNetworkOptions configures a direct mTLS remote-control Network listener
// using scoped remote tokens and no Tailscale (Implements: REM-01, REM-02).
type RemoteNetworkOptions struct {
	// Listener is the TCP listener to serve over direct mTLS.
	Listener net.Listener
	// MTLS configures TLS 1.3 mutual certificate verification and revocation.
	MTLS remote.MTLSConfig
	// Tokens validates scoped remote-control bearer tokens (observe/approve/run).
	Tokens *remote.TokenStore
	// AllowDecisionAlways permits remote DECISION_ALWAYS approvals when true (default false; REM-01).
	AllowDecisionAlways bool
}

// NewRemoteNetwork builds a *Network enforcing direct mTLS (REM-02) and
// scoped remote-control token auth/authz + DECISION_ALWAYS rejection (REM-01).
func NewRemoteNetwork(opts RemoteNetworkOptions) (*Network, error) {
	if opts.Listener == nil {
		return nil, errors.New("remote network: listener is required")
	}
	if opts.Tokens == nil {
		return nil, errors.New("remote network: token store is required")
	}
	tlsCfg, err := remote.BuildServerTLSConfig(opts.MTLS)
	if err != nil {
		return nil, fmt.Errorf("remote network: %w", err)
	}
	authAdapter := &remoteTokenAuth{store: opts.Tokens}
	return &Network{
		Listener:            opts.Listener,
		TLS:                 tlsCfg,
		Auth:                authAdapter,
		Authz:               authAdapter,
		AllowDecisionAlways: opts.AllowDecisionAlways,
	}, nil
}

// remoteTokenAuth bridges remote.TokenStore to service.Authenticator and service.Authorizer.
type remoteTokenAuth struct {
	store *remote.TokenStore
}

func (a *remoteTokenAuth) Authenticate(r *http.Request) (Caller, error) {
	p, err := a.store.AuthenticateRequest(r)
	if err != nil {
		return Caller{}, err
	}
	return Caller{ID: p.Subject, Roles: p.RoleNames()}, nil
}

func (a *remoteTokenAuth) Authorize(_ context.Context, c Caller, procedure string) error {
	scopes := make([]remote.Scope, 0, len(c.Roles))
	for _, r := range c.Roles {
		if sc, err := remote.ParseScope(r); err == nil {
			scopes = append(scopes, sc)
		}
	}
	p := remote.Principal{Subject: c.ID, Scopes: scopes}
	return a.store.Authorize(p, procedure)
}

// BridgeStatusProto converts a remote.BridgeStatus into the protobuf
// GetServiceInfo representation (Implements: REM-03).
func BridgeStatusProto(st remote.BridgeStatus) *pb.RemoteBridgeStatus {
	if st.State == "" && len(st.Transports) == 0 {
		return nil
	}
	out := &pb.RemoteBridgeStatus{
		State:  string(st.State),
		Detail: st.Detail,
	}
	for _, tr := range st.Transports {
		item := &pb.RemoteTransportStatus{
			Transport:      tr.Transport,
			State:          string(tr.State),
			Attempt:        int32(tr.Attempt),
			LastError:      tr.LastError,
			PermanentError: tr.PermanentError,
		}
		if !tr.NextRetryAt.IsZero() {
			item.NextRetryAt = timestamppb.New(tr.NextRetryAt)
		}
		out.Transports = append(out.Transports, item)
	}
	return out
}

// socketBridgeBackend implements remote.BridgeBackend by talking to the local
// blitzd socket while enforcing remote policy rules (Implements: REM-01, REM-02).
type socketBridgeBackend struct {
	sock                string
	allowDecisionAlways bool
}

func (b *socketBridgeBackend) ListWorkspaces(ctx context.Context) ([]string, error) {
	c := pb.NewWorkspaceServiceClient(socket.Client(b.sock), socket.BaseURL)
	res, err := c.ListWorkspaces(ctx, connect.NewRequest(&pb.ListWorkspacesRequest{}))
	if err != nil {
		return nil, err
	}
	return res.Msg.Workspaces, nil
}

func (b *socketBridgeBackend) Approve(ctx context.Context, workspace, requestID string, decision pb.Decision) error {
	if err := remote.ValidateApprovalDecision(decision, b.allowDecisionAlways); err != nil {
		return err
	}
	c := pb.NewSessionServiceClient(socket.Client(b.sock), socket.BaseURL)
	_, err := c.Approve(ctx, connect.NewRequest(&pb.ApproveRequest{
		Workspace: workspace,
		RequestId: requestID,
		Decision:  decision,
	}))
	return err
}

func (b *socketBridgeBackend) Answer(ctx context.Context, workspace, requestID, text string) error {
	c := pb.NewSessionServiceClient(socket.Client(b.sock), socket.BaseURL)
	_, err := c.Answer(ctx, connect.NewRequest(&pb.AnswerRequest{
		Workspace: workspace,
		RequestId: requestID,
		Answer:    text,
	}))
	return err
}

func (b *socketBridgeBackend) StartTurn(ctx context.Context, workspace, sessionID, prompt string) (string, error) {
	c := pb.NewSessionServiceClient(socket.Client(b.sock), socket.BaseURL)
	turnID := "rem-" + fmt.Sprintf("%d", os.Getpid())
	stream, err := c.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{
		Workspace: workspace,
		SessionId: sessionID,
		TurnId:    turnID,
		Turn:      &pb.Turn{Text: prompt},
	}))
	if err != nil {
		return "", err
	}
	_ = stream.Close()
	return turnID, nil
}

func (b *socketBridgeBackend) StopTurn(ctx context.Context, workspace, turnID string) error {
	c := pb.NewSessionServiceClient(socket.Client(b.sock), socket.BaseURL)
	_, err := c.StopTurn(ctx, connect.NewRequest(&pb.StopTurnRequest{
		Workspace: workspace,
		TurnId:    turnID,
	}))
	return err
}

// resolveRemoteSecret reads a remote credential from the OS keychain first,
// falling back to an environment variable (never plaintext config; REM-02).
func resolveRemoteSecret(configDir, keychainKey, envVar string) string {
	if store := secrets.Default(config.ConfigDir(configDir)); store != nil {
		if v, err := store.Get(keychainKey); err == nil && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return strings.TrimSpace(os.Getenv(envVar))
}

// defaultMTLSListenAddr is used when remote.mtls.listen_addr is empty; tests override it.
var defaultMTLSListenAddr = "127.0.0.1:8443"

func configureRemote(_ context.Context, cfg *config.Config, o *Options, tracker *remote.StatusTracker) (*remote.BridgeManager, error) {
	if !cfg.Remote.Enabled || o.Private {
		return nil, nil
	}
	tokens, err := openRemoteTokenStore(cfg, o)
	if err != nil {
		return nil, err
	}
	if err := configureRemoteMTLS(cfg, o, tokens, tracker); err != nil {
		return nil, err
	}
	backend := &socketBridgeBackend{
		sock:                o.Socket,
		allowDecisionAlways: cfg.Remote.AllowDecisionAlways,
	}
	slackBridge, err := configureRemoteSlack(cfg, o, backend, tracker)
	if err != nil {
		return nil, err
	}
	relayClient, err := configureRemoteRelay(cfg, o, tokens, backend, tracker)
	if err != nil {
		return nil, err
	}
	if slackBridge == nil && relayClient == nil {
		return nil, nil
	}
	return remote.NewBridgeManager(tracker, slackBridge, relayClient), nil
}

func openRemoteTokenStore(cfg *config.Config, o *Options) (*remote.TokenStore, error) {
	if o.RemoteTokens != nil {
		return o.RemoteTokens, nil
	}
	tokenPath := cfg.Remote.TokenStorePath
	if tokenPath == "" {
		tokenPath = config.ExpandHome("~/.blitz/remote-tokens.json")
	}
	tokens, err := remote.OpenTokenStore(tokenPath)
	if err != nil {
		return nil, fmt.Errorf("open remote token store: %w", err)
	}
	return tokens, nil
}

func configureRemoteMTLS(cfg *config.Config, o *Options, tokens *remote.TokenStore, tracker *remote.StatusTracker) error {
	if !cfg.Remote.MTLS.Enabled || o.Network != nil {
		return nil
	}
	addr := cfg.Remote.MTLS.ListenAddr
	if addr == "" {
		addr = defaultMTLSListenAddr
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen remote mTLS on %s: %w", addr, err)
	}
	netCfg, err := NewRemoteNetwork(RemoteNetworkOptions{
		Listener: ln,
		MTLS: remote.MTLSConfig{
			ServerCertFile:  config.ExpandHome(cfg.Remote.MTLS.CertFile),
			ServerKeyFile:   config.ExpandHome(cfg.Remote.MTLS.KeyFile),
			ClientCAFile:    config.ExpandHome(cfg.Remote.MTLS.ClientCAFile),
			RevokedSerials:  cfg.Remote.MTLS.RevokedSerials,
			AllowedSubjects: cfg.Remote.MTLS.AllowedSubjects,
		},
		Tokens:              tokens,
		AllowDecisionAlways: cfg.Remote.AllowDecisionAlways,
	})
	if err != nil {
		_ = ln.Close()
		return err
	}
	o.Network = netCfg
	tracker.Update(remote.StreamStatus{Transport: "mtls", State: remote.StateConnected})
	return nil
}

func configureRemoteSlack(cfg *config.Config, o *Options, backend remote.BridgeBackend, tracker *remote.StatusTracker) (*remote.SlackBridge, error) {
	if !cfg.Remote.Slack.Enabled {
		return nil, nil
	}
	appTok := resolveRemoteSecret(o.Config, "slack.app_token", "BLITZ_SLACK_APP_TOKEN")
	botTok := resolveRemoteSecret(o.Config, "slack.bot_token", "BLITZ_SLACK_BOT_TOKEN")
	if appTok == "" {
		slog.Warn("remote slack bridge enabled but BLITZ_SLACK_APP_TOKEN not configured")
		tracker.Update(remote.StreamStatus{
			Transport:      "slack",
			State:          remote.StateStopped,
			LastError:      "missing slack app token",
			PermanentError: true,
		})
		return nil, nil
	}
	bridge, err := remote.NewSlackBridge(remote.SlackConfig{
		AppToken:            appTok,
		BotToken:            botTok,
		AllowedUserIDs:      cfg.Remote.Slack.AllowedUserIDs,
		AllowDecisionAlways: cfg.Remote.AllowDecisionAlways,
		APIBaseURL:          cfg.Remote.Slack.APIBaseURL,
		Tracker:             tracker,
		Backend:             backend,
	})
	if err != nil {
		return nil, fmt.Errorf("configure slack bridge: %w", err)
	}
	return bridge, nil
}

func configureRemoteRelay(cfg *config.Config, o *Options, tokens *remote.TokenStore, backend remote.BridgeBackend, tracker *remote.StatusTracker) (*remote.RelayClient, error) {
	if !cfg.Remote.Relay.Enabled {
		return nil, nil
	}
	relayTok := resolveRemoteSecret(o.Config, "remote.relay_token", "BLITZ_REMOTE_RELAY_TOKEN")
	tlsCfg, err := buildRelayTLS(cfg.Remote.Relay)
	if err != nil {
		return nil, err
	}
	client, err := remote.NewRelayClient(remote.RelayConfig{
		URL:                 cfg.Remote.Relay.URL,
		Token:               relayTok,
		TLSConfig:           tlsCfg,
		Tokens:              tokens,
		AllowDecisionAlways: cfg.Remote.AllowDecisionAlways,
		Tracker:             tracker,
		Backend:             backend,
	})
	if err != nil {
		return nil, fmt.Errorf("configure org relay bridge: %w", err)
	}
	return client, nil
}

func buildRelayTLS(cfg config.RelayRemoteConfig) (*tls.Config, error) {
	if cfg.ClientCertFile == "" && cfg.CAFile == "" {
		return &tls.Config{MinVersion: tls.VersionTLS13}, nil
	}
	var cert tls.Certificate
	var hasCert bool
	if cfg.ClientCertFile != "" && cfg.ClientKeyFile != "" {
		loaded, err := tls.LoadX509KeyPair(config.ExpandHome(cfg.ClientCertFile), config.ExpandHome(cfg.ClientKeyFile))
		if err != nil {
			return nil, fmt.Errorf("load relay client certificate: %w", err)
		}
		cert = loaded
		hasCert = true
	}
	var pool *x509.CertPool
	if cfg.CAFile != "" {
		pemBytes, err := os.ReadFile(config.ExpandHome(cfg.CAFile))
		if err != nil {
			return nil, fmt.Errorf("read relay CA file: %w", err)
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("relay CA file contains no valid PEM certificates")
		}
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool}
	if hasCert {
		tlsCfg.Certificates = []tls.Certificate{cert}
	}
	return tlsCfg, nil
}
