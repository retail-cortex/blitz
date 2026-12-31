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
	"github.com/retail-cortex/blitz/pkg/secrets"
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

func writeCertPEMFiles(t *testing.T, dir, name string, cert tls.Certificate) (string, string) {
	t.Helper()
	cf := filepath.Join(dir, name+".crt")
	kf := filepath.Join(dir, name+".key")
	require.NoError(t, os.WriteFile(cf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0o600))
	kder, err := x509.MarshalECPrivateKey(cert.PrivateKey.(*ecdsa.PrivateKey))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(kf, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600))
	return cf, kf
}

type mtlsTestEnv struct {
	base        string
	tokens      *remote.TokenStore
	obsTok      string
	appTok      string
	goodClient  *http.Client
	revokedCert tls.Certificate
	caPool      *x509.CertPool
}

func startRemoteMTLSService(t *testing.T) *mtlsTestEnv {
	t.Helper()
	sock := isolateService(t)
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
		done <- Run(ctx, Options{Socket: sock, Network: netCfg, RemoteTracker: tracker})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(15 * time.Second):
			t.Fatal("service did not stop")
		}
	})
	require.Eventually(t, func() bool { return socket.Running(sock) }, 10*time.Second, 20*time.Millisecond, "service did not start")

	goodTLS := remote.BuildClientTLSConfig(clientCert, caPool, "")
	goodClient := remote.NewHTTPClient(remote.BackoffConfig{DialTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second}, goodTLS)
	t.Cleanup(goodClient.CloseIdleConnections)

	return &mtlsTestEnv{
		base:        "https://" + ln.Addr().String(),
		tokens:      tokens,
		obsTok:      obsTok,
		appTok:      appTok,
		goodClient:  goodClient,
		revokedCert: revokedCert,
		caPool:      caPool,
	}
}

// TestRunRemoteMTLSNetwork verifies REM-01, REM-02, REM-03 end-to-end through
// blitzd's direct mTLS network listener: scoped tokens, 401/403 enforcement,
// DECISION_ALWAYS rejection by default, revoked client cert rejection, and
// remote status reporting via GetServiceInfo.
func TestRunRemoteMTLSNetwork(t *testing.T) {
	env := startRemoteMTLSService(t)
	wsClient := func(tok string) pb.WorkspaceServiceClient {
		return pb.NewWorkspaceServiceClient(&http.Client{Transport: bearer{tok, env.goodClient.Transport}}, env.base)
	}
	sessClient := func(tok string) pb.SessionServiceClient {
		return pb.NewSessionServiceClient(&http.Client{Transport: bearer{tok, env.goodClient.Transport}}, env.base)
	}

	t.Run("observe token reads GetServiceInfo with remote offline status (REM-01, REM-03)", func(t *testing.T) {
		res, err := wsClient(env.obsTok).GetServiceInfo(context.Background(), connect.NewRequest(&pb.GetServiceInfoRequest{}))
		require.NoError(t, err)
		require.NotNil(t, res.Msg.RemoteStatus)
		assert.Equal(t, "offline", res.Msg.RemoteStatus.State)
	})
	t.Run("unauthenticated request returns 401/Unauthenticated (REM-01)", func(t *testing.T) {
		_, err := wsClient("invalid").GetServiceInfo(context.Background(), connect.NewRequest(&pb.GetServiceInfoRequest{}))
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	})
	t.Run("observe token forbidden on Approve (REM-01)", func(t *testing.T) {
		_, err := sessClient(env.obsTok).Approve(context.Background(), connect.NewRequest(&pb.ApproveRequest{RequestId: "r1", Decision: pb.Decision_DECISION_ONCE}))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	})
	t.Run("scratch service fails closed for remote scoped tokens (REM-01)", func(t *testing.T) {
		runTok, _, err := env.tokens.Issue(remote.IssueOptions{Subject: "runner", Scopes: []remote.Scope{remote.ScopeRun}})
		require.NoError(t, err)
		sc := pb.NewScratchServiceClient(&http.Client{Transport: bearer{runTok, env.goodClient.Transport}}, env.base)
		_, err = sc.ListScratches(context.Background(), connect.NewRequest(&pb.ListScratchesRequest{Scope: pb.ScratchScope_SCRATCH_SCOPE_GLOBAL}))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	})
	t.Run("approve token rejected on DECISION_ALWAYS by default (REM-01)", func(t *testing.T) {
		_, err := sessClient(env.appTok).Approve(context.Background(), connect.NewRequest(&pb.ApproveRequest{RequestId: "r1", Decision: pb.Decision_DECISION_ALWAYS}))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	})
	t.Run("approve token reaches broker on DECISION_ONCE (REM-01)", func(t *testing.T) {
		_, err := sessClient(env.appTok).Approve(context.Background(), connect.NewRequest(&pb.ApproveRequest{RequestId: "r1", Decision: pb.Decision_DECISION_ONCE}))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	})
	t.Run("revoked client cert rejected over mTLS (REM-02, REM-03)", func(t *testing.T) {
		revokedTLS := remote.BuildClientTLSConfig(env.revokedCert, env.caPool, "")
		revokedClient := remote.NewHTTPClient(remote.BackoffConfig{DialTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second}, revokedTLS)
		defer revokedClient.CloseIdleConnections()
		c := pb.NewWorkspaceServiceClient(&http.Client{Transport: bearer{env.obsTok, revokedClient.Transport}}, env.base)
		_, err := c.GetServiceInfo(context.Background(), connect.NewRequest(&pb.GetServiceInfoRequest{}))
		require.Error(t, err)
		assert.True(t, remote.IsPermanentError(err), "revoked cert must classify as permanent: %v", err)
	})
}

// TestNewRemoteNetworkAndBridgeStatus covers NewRemoteNetwork validation and BridgeStatusProto (REM-01..REM-03).
func TestNewRemoteNetworkAndBridgeStatus(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	cases := []struct {
		name    string
		opts    RemoteNetworkOptions
		wantErr string
	}{
		{"missing listener", RemoteNetworkOptions{}, "listener is required"},
		{"missing tokens", RemoteNetworkOptions{Listener: ln}, "token store is required"},
		{"invalid mtls", RemoteNetworkOptions{Listener: ln, Tokens: remote.NewTokenStore()}, "remote network"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewRemoteNetwork(tc.opts)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}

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
}

// TestBuildRelayTLS covers default, custom mTLS, and invalid relay TLS configurations (REM-02).
func TestBuildRelayTLS(t *testing.T) {
	srvCert, clientCert, _, _ := makeMTLSFixture(t)
	dir := t.TempDir()
	srvCertFile, _ := writeCertPEMFiles(t, dir, "srv", srvCert)
	cliCertFile, cliKeyFile := writeCertPEMFiles(t, dir, "cli", clientCert)
	badPEM := filepath.Join(dir, "bad.pem")
	require.NoError(t, os.WriteFile(badPEM, []byte("invalid"), 0o600))

	cases := []struct {
		name  string
		cfg   config.RelayRemoteConfig
		check func(t *testing.T, got *tls.Config, err error)
	}{
		{
			name: "default TLS 1.3",
			cfg:  config.RelayRemoteConfig{},
			check: func(t *testing.T, got *tls.Config, err error) {
				require.NoError(t, err)
				assert.Equal(t, uint16(tls.VersionTLS13), got.MinVersion)
			},
		},
		{
			name: "valid client cert and CA",
			cfg:  config.RelayRemoteConfig{ClientCertFile: cliCertFile, ClientKeyFile: cliKeyFile, CAFile: srvCertFile},
			check: func(t *testing.T, got *tls.Config, err error) {
				require.NoError(t, err)
				assert.Len(t, got.Certificates, 1)
				assert.NotNil(t, got.RootCAs)
			},
		},
		{
			name: "missing client cert",
			cfg:  config.RelayRemoteConfig{ClientCertFile: filepath.Join(dir, "no"), ClientKeyFile: cliKeyFile},
			check: func(t *testing.T, _ *tls.Config, err error) {
				require.ErrorContains(t, err, "load relay client certificate")
			},
		},
		{
			name: "missing CA file",
			cfg:  config.RelayRemoteConfig{CAFile: filepath.Join(dir, "no")},
			check: func(t *testing.T, _ *tls.Config, err error) {
				require.ErrorContains(t, err, "read relay CA file")
			},
		},
		{
			name: "invalid CA PEM",
			cfg:  config.RelayRemoteConfig{CAFile: badPEM},
			check: func(t *testing.T, _ *tls.Config, err error) {
				require.ErrorContains(t, err, "no valid PEM certificates")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildRelayTLS(tc.cfg)
			tc.check(t, got, err)
		})
	}
}

// TestConfigureRemote covers disabled, mTLS, Slack, Relay, and error branches (REM-01..REM-03).
func TestConfigureRemote(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	srvCert, _, _, _ := makeMTLSFixture(t)
	dir := t.TempDir()
	srvCertFile, srvKeyFile := writeCertPEMFiles(t, dir, "srv", srvCert)

	t.Run("disabled and private return nil", func(t *testing.T) {
		cfg := config.DefaultConfig()
		mgr, err := configureRemote(context.Background(), cfg, &Options{}, remote.NewStatusTracker())
		require.NoError(t, err)
		assert.Nil(t, mgr)
		cfg.Remote.Enabled = true
		mgr, err = configureRemote(context.Background(), cfg, &Options{Private: true}, remote.NewStatusTracker())
		require.NoError(t, err)
		assert.Nil(t, mgr)
	})

	t.Run("token store default path and open error", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Remote.Enabled = true
		mgr, err := configureRemote(context.Background(), cfg, &Options{}, remote.NewStatusTracker())
		require.NoError(t, err)
		assert.Nil(t, mgr)

		badStore := filepath.Join(dir, "bad-tokens.json")
		require.NoError(t, os.WriteFile(badStore, []byte("{not-json"), 0o600))
		cfg.Remote.TokenStorePath = badStore
		_, err = configureRemote(context.Background(), cfg, &Options{}, remote.NewStatusTracker())
		require.ErrorContains(t, err, "open remote token store")
	})

	t.Run("mTLS default addr and errors", func(t *testing.T) {
		oldAddr := defaultMTLSListenAddr
		defaultMTLSListenAddr = "127.0.0.1:0"
		t.Cleanup(func() { defaultMTLSListenAddr = oldAddr })

		cfg := config.DefaultConfig()
		cfg.Remote.Enabled = true
		cfg.Remote.MTLS = config.MTLSRemoteConfig{Enabled: true, CertFile: srvCertFile, KeyFile: srvKeyFile, ClientCAFile: srvCertFile}
		opts := &Options{RemoteTokens: remote.NewTokenStore()}
		_, err := configureRemote(context.Background(), cfg, opts, remote.NewStatusTracker())
		require.NoError(t, err)
		require.NotNil(t, opts.Network)
		_ = opts.Network.Listener.Close()

		cfg.Remote.MTLS.ListenAddr = "127.0.0.1:-1"
		_, err = configureRemote(context.Background(), cfg, &Options{RemoteTokens: remote.NewTokenStore()}, remote.NewStatusTracker())
		require.ErrorContains(t, err, "listen remote mTLS")

		cfg.Remote.MTLS.ListenAddr = "127.0.0.1:0"
		cfg.Remote.MTLS.CertFile = filepath.Join(dir, "missing.crt")
		_, err = configureRemote(context.Background(), cfg, &Options{RemoteTokens: remote.NewTokenStore()}, remote.NewStatusTracker())
		require.ErrorContains(t, err, "remote network")
	})
}

// TestConfigureRemoteBridges covers Slack and Relay bridge configuration and error branches (REM-02, REM-03).
func TestConfigureRemoteBridges(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	srvCert, _, _, _ := makeMTLSFixture(t)
	dir := t.TempDir()
	srvCertFile, srvKeyFile := writeCertPEMFiles(t, dir, "srv", srvCert)

	t.Run("slack missing token records permanent stopped status", func(t *testing.T) {
		t.Setenv("BLITZ_SLACK_APP_TOKEN", "")
		cfg := config.DefaultConfig()
		cfg.Remote.Enabled = true
		cfg.Remote.TokenStorePath = filepath.Join(dir, "tokens.json")
		cfg.Remote.Slack.Enabled = true
		tracker := remote.NewStatusTracker()
		mgr, err := configureRemote(context.Background(), cfg, &Options{Socket: filepath.Join(dir, "s.sock")}, tracker)
		require.NoError(t, err)
		assert.Nil(t, mgr)
		assert.Equal(t, remote.StateStopped, tracker.Snapshot().State)
	})

	t.Run("relay TLS error and missing URL error", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Remote.Enabled = true
		cfg.Remote.Relay = config.RelayRemoteConfig{Enabled: true, CAFile: filepath.Join(dir, "missing.pem")}
		_, err := configureRemote(context.Background(), cfg, &Options{RemoteTokens: remote.NewTokenStore()}, remote.NewStatusTracker())
		require.ErrorContains(t, err, "read relay CA file")

		cfg.Remote.Relay = config.RelayRemoteConfig{Enabled: true}
		_, err = configureRemote(context.Background(), cfg, &Options{RemoteTokens: remote.NewTokenStore()}, remote.NewStatusTracker())
		require.ErrorContains(t, err, "configure org relay bridge")
	})

	t.Run("mTLS + Slack + Relay all enabled", func(t *testing.T) {
		t.Setenv("BLITZ_SLACK_APP_TOKEN", "xapp-test")
		t.Setenv("BLITZ_REMOTE_RELAY_TOKEN", "relay-tok")
		cfg := config.DefaultConfig()
		cfg.Remote.Enabled = true
		cfg.Remote.TokenStorePath = filepath.Join(dir, "tokens2.json")
		cfg.Remote.MTLS = config.MTLSRemoteConfig{
			Enabled:      true,
			ListenAddr:   "127.0.0.1:0",
			CertFile:     srvCertFile,
			KeyFile:      srvKeyFile,
			ClientCAFile: srvCertFile,
		}
		cfg.Remote.Slack = config.SlackRemoteConfig{Enabled: true, AllowedUserIDs: []string{"U_ALICE"}}
		cfg.Remote.Relay = config.RelayRemoteConfig{Enabled: true, URL: "wss://relay.example.com/bridge"}
		opts := &Options{Socket: filepath.Join(dir, "s2.sock")}
		mgr, err := configureRemote(context.Background(), cfg, opts, remote.NewStatusTracker())
		require.NoError(t, err)
		require.NotNil(t, mgr)
		require.NotNil(t, opts.Network)
		_ = opts.Network.Listener.Close()
	})
}

// TestResolveRemoteSecret verifies keychain-first resolution and env fallback (REM-02).
func TestResolveRemoteSecret(t *testing.T) {
	prev := secrets.Default(t.TempDir())
	mem := &secrets.Memory{}
	secrets.SetDefault(mem)
	t.Cleanup(func() { secrets.SetDefault(prev) })

	t.Setenv("BLITZ_TEST_REMOTE_SECRET", "from-env")
	assert.Equal(t, "from-env", resolveRemoteSecret("", "remote.test", "BLITZ_TEST_REMOTE_SECRET"))

	require.NoError(t, mem.Set("remote.test", "  from-keychain  "))
	assert.Equal(t, "from-keychain", resolveRemoteSecret("", "remote.test", "BLITZ_TEST_REMOTE_SECRET"))
}

// TestSocketBridgeBackend exercises all socketBridgeBackend RPC methods against a live and missing socket (REM-01, REM-02).
func TestSocketBridgeBackend(t *testing.T) {
	sock := isolateService(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Socket: sock}) }()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool { return socket.Running(sock) }, 10*time.Second, 20*time.Millisecond, "service didn't start")

	sb := &socketBridgeBackend{sock: sock, allowDecisionAlways: false}
	ws := t.TempDir()

	// DECISION_ALWAYS rejected locally before dialing.
	err := sb.Approve(context.Background(), ws, "req-1", pb.Decision_DECISION_ALWAYS)
	assert.ErrorIs(t, err, remote.ErrDecisionAlwaysForbidden)

	// ListWorkspaces, Approve, Answer, StopTurn, and StartTurn against live socket.
	wss, err := sb.ListWorkspaces(context.Background())
	require.NoError(t, err)
	assert.Empty(t, wss)

	err = sb.Approve(context.Background(), ws, "missing-req", pb.Decision_DECISION_ONCE)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	err = sb.Answer(context.Background(), ws, "missing-req", "yes")
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	err = sb.StopTurn(context.Background(), ws, "missing-turn")
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	sessClient := pb.NewSessionServiceClient(socket.Client(sock), socket.BaseURL)
	sess, err := sessClient.NewSession(context.Background(), connect.NewRequest(&pb.NewSessionRequest{Workspace: ws}))
	require.NoError(t, err)
	turnID, err := sb.StartTurn(context.Background(), ws, sess.Msg.Session.Id, "hello")
	require.NoError(t, err)
	assert.Contains(t, turnID, "rem-")

	// Error paths on a missing socket or cancelled context.
	missing := &socketBridgeBackend{sock: filepath.Join(t.TempDir(), "missing.sock")}
	_, err = missing.ListWorkspaces(context.Background())
	assert.Error(t, err)
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	_, err = missing.StartTurn(canceledCtx, ws, sess.Msg.Session.Id, "hello")
	assert.Error(t, err)
}
