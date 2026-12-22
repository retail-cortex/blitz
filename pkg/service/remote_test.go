// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/remote"
	"github.com/retail-cortex/blitz/pkg/socket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeMTLSFixture(t *testing.T) (srvCert, clientCert, revokedCert tls.Certificate, caPool *x509.CertPool) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Service Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	caPool = x509.NewCertPool()
	caPool.AddCert(caCert)

	issue := func(serial int64, cn string, server bool) tls.Certificate {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: cn},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
		}
		if server {
			tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
			tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		} else {
			tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		require.NoError(t, err)
		leaf, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
	}

	return issue(10, "blitzd", true), issue(20, "mobile-client", false), issue(0xbadc0de, "revoked-client", false), caPool
}

// TestRunRemoteMTLSNetwork verifies REM-01, REM-02, REM-03 end-to-end through
// blitzd's direct mTLS network listener: scoped tokens, 401/403 enforcement,
// DECISION_ALWAYS rejection by default, revoked client cert rejection, and
// remote status reporting via GetServiceInfo.
func TestRunRemoteMTLSNetwork(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MODENV_PREFIX", "")
	for _, k := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "LLM_PROVIDER"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())

	sockDir, err := os.MkdirTemp("/tmp", "brem")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "s.sock")

	srvCert, clientCert, revokedCert, caPool := makeMTLSFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	tokens := remote.NewTokenStore()
	obsTok, _, err := tokens.Issue(remote.IssueOptions{Subject: "observer", Scopes: []remote.Scope{remote.ScopeObserve}})
	require.NoError(t, err)
	appTok, _, err := tokens.Issue(remote.IssueOptions{Subject: "approver", Scopes: []remote.Scope{remote.ScopeApprove}})
	require.NoError(t, err)

	netCfg, err := NewRemoteNetwork(RemoteNetworkOptions{
		Listener: ln,
		MTLS: remote.MTLSConfig{
			ServerCert:     &srvCert,
			ClientCAs:      caPool,
			RevokedSerials: []string{"0xbadc0de"},
		},
		Tokens: tokens,
	})
	require.NoError(t, err)

	tracker := remote.NewStatusTracker()
	tracker.Update(remote.StreamStatus{Transport: "mtls", State: remote.StateConnected})
	tracker.Update(remote.StreamStatus{Transport: "slack", State: remote.StateOffline, LastError: "network offline"})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{
			Socket:        sock,
			Network:       netCfg,
			RemoteTracker: tracker,
		})
	}()
	for deadline := time.Now().Add(10 * time.Second); !socket.Running(sock); time.Sleep(20 * time.Millisecond) {
		require.False(t, time.Now().After(deadline), "service did not start")
	}

	base := "https://" + ln.Addr().String()
	goodTLS := remote.BuildClientTLSConfig(clientCert, caPool, "")
	goodClient := remote.NewHTTPClient(remote.BackoffConfig{DialTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second}, goodTLS)
	defer goodClient.CloseIdleConnections()

	wsClient := func(tok string) pb.WorkspaceServiceClient {
		return pb.NewWorkspaceServiceClient(&http.Client{Transport: bearer{tok, goodClient.Transport}}, base)
	}
	sessClient := func(tok string) pb.SessionServiceClient {
		return pb.NewSessionServiceClient(&http.Client{Transport: bearer{tok, goodClient.Transport}}, base)
	}

	t.Run("observe token reads GetServiceInfo with remote offline status (REM-01, REM-03)", func(t *testing.T) {
		res, err := wsClient(obsTok).GetServiceInfo(context.Background(), connect.NewRequest(&pb.GetServiceInfoRequest{}))
		require.NoError(t, err)
		require.NotNil(t, res.Msg.RemoteStatus)
		assert.Equal(t, "offline", res.Msg.RemoteStatus.State)
	})

	t.Run("unauthenticated request returns 401/Unauthenticated (REM-01)", func(t *testing.T) {
		_, err := wsClient("invalid").GetServiceInfo(context.Background(), connect.NewRequest(&pb.GetServiceInfoRequest{}))
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	})

	t.Run("observe token forbidden on Approve (REM-01)", func(t *testing.T) {
		_, err := sessClient(obsTok).Approve(context.Background(), connect.NewRequest(&pb.ApproveRequest{
			RequestId: "r1",
			Decision:  pb.Decision_DECISION_ONCE,
		}))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	})

	t.Run("scratch service fails closed for remote scoped tokens (REM-01)", func(t *testing.T) {
		runTok, _, err := tokens.Issue(remote.IssueOptions{Subject: "runner", Scopes: []remote.Scope{remote.ScopeRun}})
		require.NoError(t, err)
		sc := pb.NewScratchServiceClient(&http.Client{Transport: bearer{runTok, goodClient.Transport}}, base)
		_, err = sc.ListScratches(context.Background(), connect.NewRequest(&pb.ListScratchesRequest{
			Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL,
		}))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	})

	t.Run("approve token rejected on DECISION_ALWAYS by default (REM-01)", func(t *testing.T) {
		_, err := sessClient(appTok).Approve(context.Background(), connect.NewRequest(&pb.ApproveRequest{
			RequestId: "r1",
			Decision:  pb.Decision_DECISION_ALWAYS,
		}))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	})

	t.Run("approve token reaches broker on DECISION_ONCE (REM-01)", func(t *testing.T) {
		_, err := sessClient(appTok).Approve(context.Background(), connect.NewRequest(&pb.ApproveRequest{
			RequestId: "r1",
			Decision:  pb.Decision_DECISION_ONCE,
		}))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	})

	t.Run("revoked client cert rejected over mTLS (REM-02, REM-03)", func(t *testing.T) {
		revokedTLS := remote.BuildClientTLSConfig(revokedCert, caPool, "")
		revokedClient := remote.NewHTTPClient(remote.BackoffConfig{DialTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second}, revokedTLS)
		defer revokedClient.CloseIdleConnections()
		c := pb.NewWorkspaceServiceClient(&http.Client{Transport: bearer{obsTok, revokedClient.Transport}}, base)
		_, err := c.GetServiceInfo(context.Background(), connect.NewRequest(&pb.GetServiceInfoRequest{}))
		require.Error(t, err)
		assert.True(t, remote.IsPermanentError(err), "revoked cert must classify as permanent: %v", err)
	})

	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(15 * time.Second):
		t.Fatal("service did not stop")
	}
}

// TestConfigureRemoteAndHelpers covers NewRemoteNetwork validation, BridgeStatusProto,
// buildRelayTLS, configureRemote (mTLS/Slack/Relay), and socketBridgeBackend (REM-01..REM-03).
func TestConfigureRemoteAndHelpers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// NewRemoteNetwork validation.
	_, err := NewRemoteNetwork(RemoteNetworkOptions{})
	assert.Error(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	_, err = NewRemoteNetwork(RemoteNetworkOptions{Listener: ln})
	assert.Error(t, err)
	_, err = NewRemoteNetwork(RemoteNetworkOptions{Listener: ln, Tokens: remote.NewTokenStore()})
	assert.Error(t, err)

	// BridgeStatusProto empty and populated with NextRetryAt.
	assert.Nil(t, BridgeStatusProto(remote.BridgeStatus{}))
	retryAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	protoSt := BridgeStatusProto(remote.BridgeStatus{
		State:  remote.StateReconnecting,
		Detail: "dial timeout",
		Transports: []remote.StreamStatus{
			{Transport: "slack", State: remote.StateReconnecting, Attempt: 2, LastError: "dial timeout", NextRetryAt: retryAt},
		},
	})
	require.NotNil(t, protoSt)
	assert.Equal(t, "reconnecting", protoSt.State)
	require.Len(t, protoSt.Transports, 1)
	assert.Equal(t, retryAt, protoSt.Transports[0].NextRetryAt.AsTime())

	// PEM fixtures for mTLS and relay TLS.
	srvCert, clientCert, _, _ := makeMTLSFixture(t)
	dir := t.TempDir()
	writeCert := func(name string, cert tls.Certificate) (string, string) {
		cf := filepath.Join(dir, name+".crt")
		kf := filepath.Join(dir, name+".key")
		require.NoError(t, os.WriteFile(cf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0o600))
		kder, err := x509.MarshalECPrivateKey(cert.PrivateKey.(*ecdsa.PrivateKey))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(kf, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600))
		return cf, kf
	}
	srvCertFile, srvKeyFile := writeCert("srv", srvCert)
	cliCertFile, cliKeyFile := writeCert("cli", clientCert)
	badPEM := filepath.Join(dir, "bad.pem")
	require.NoError(t, os.WriteFile(badPEM, []byte("invalid"), 0o600))

	// buildRelayTLS default, valid mTLS files, and error paths.
	tlsDef, err := buildRelayTLS(config.RelayRemoteConfig{})
	require.NoError(t, err)
	assert.Equal(t, uint16(tls.VersionTLS13), tlsDef.MinVersion)

	tlsCustom, err := buildRelayTLS(config.RelayRemoteConfig{
		ClientCertFile: cliCertFile,
		ClientKeyFile:  cliKeyFile,
		CAFile:         srvCertFile,
	})
	require.NoError(t, err)
	assert.Len(t, tlsCustom.Certificates, 1)
	assert.NotNil(t, tlsCustom.RootCAs)

	_, err = buildRelayTLS(config.RelayRemoteConfig{ClientCertFile: filepath.Join(dir, "no"), ClientKeyFile: cliKeyFile})
	assert.Error(t, err)
	_, err = buildRelayTLS(config.RelayRemoteConfig{CAFile: filepath.Join(dir, "no")})
	assert.Error(t, err)
	_, err = buildRelayTLS(config.RelayRemoteConfig{CAFile: badPEM})
	assert.Error(t, err)

	// configureRemote disabled / private returns nil.
	cfg := config.DefaultConfig()
	tracker := remote.NewStatusTracker()
	mgr, err := configureRemote(context.Background(), cfg, &Options{}, tracker)
	require.NoError(t, err)
	assert.Nil(t, mgr)

	// configureRemote with Slack missing token records permanent stopped status.
	t.Setenv("BLITZ_SLACK_APP_TOKEN", "")
	cfg.Remote.Enabled = true
	cfg.Remote.TokenStorePath = filepath.Join(dir, "tokens.json")
	cfg.Remote.Slack.Enabled = true
	mgr, err = configureRemote(context.Background(), cfg, &Options{Socket: filepath.Join(dir, "s.sock")}, tracker)
	require.NoError(t, err)
	assert.Nil(t, mgr)
	assert.Equal(t, remote.StateStopped, tracker.Snapshot().State)

	// configureRemote with mTLS + Slack + Relay all enabled.
	t.Setenv("BLITZ_SLACK_APP_TOKEN", "xapp-test")
	t.Setenv("BLITZ_REMOTE_RELAY_TOKEN", "relay-tok")
	cfg.Remote.MTLS = config.MTLSRemoteConfig{
		Enabled:      true,
		ListenAddr:   "127.0.0.1:0",
		CertFile:     srvCertFile,
		KeyFile:      srvKeyFile,
		ClientCAFile: srvCertFile,
	}
	cfg.Remote.Slack.AllowedUserIDs = []string{"U_ALICE"}
	cfg.Remote.Relay = config.RelayRemoteConfig{
		Enabled: true,
		URL:     "wss://relay.example.com/bridge",
	}
	tracker2 := remote.NewStatusTracker()
	opts := &Options{Socket: filepath.Join(dir, "s2.sock")}
	mgr2, err := configureRemote(context.Background(), cfg, opts, tracker2)
	require.NoError(t, err)
	require.NotNil(t, mgr2)
	require.NotNil(t, opts.Network)
	_ = opts.Network.Listener.Close()

	// socketBridgeBackend enforces DECISION_ALWAYS rejection locally before dialing.
	sb := &socketBridgeBackend{sock: filepath.Join(dir, "missing.sock"), allowDecisionAlways: false}
	err = sb.Approve(context.Background(), "/w", "req-1", pb.Decision_DECISION_ALWAYS)
	assert.ErrorIs(t, err, remote.ErrDecisionAlwaysForbidden)
}
