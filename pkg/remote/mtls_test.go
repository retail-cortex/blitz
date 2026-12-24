// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package remote

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testPKI struct {
	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
	caPool *x509.CertPool
}

func newTestPKI(t *testing.T) *testPKI {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Blitz Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &testPKI{caCert: cert, caKey: key, caPool: pool}
}

func (p *testPKI) issue(t *testing.T, serial int64, cn string, server bool) tls.Certificate {
	t.Helper()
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
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.caCert, &key.PublicKey, p.caKey)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// TestMTLSServerVerification verifies REM-02 & REM-03: direct mTLS without
// Tailscale accepts valid client certs and rejects missing, untrusted,
// revoked-serial, and non-allowlisted client certificates.
func TestMTLSServerVerification(t *testing.T) {
	pki := newTestPKI(t)
	otherPKI := newTestPKI(t)

	srvCert := pki.issue(t, 10, "blitzd", true)
	goodClient := pki.issue(t, 20, "alice-phone", false)
	revokedClient := pki.issue(t, 0xdeadbeef, "lost-phone", false)
	unlistedClient := pki.issue(t, 22, "bob-phone", false)
	untrustedClient := otherPKI.issue(t, 23, "alice-phone", false)

	tlsCfg, err := BuildServerTLSConfig(MTLSConfig{
		ServerCert:      &srvCert,
		ClientCAs:       pki.caPool,
		RevokedSerials:  []string{"0xdeadbeef"},
		AllowedSubjects: []string{"alice-phone"},
	})
	require.NoError(t, err)

	// Direct VerifyConnection check with no peer certificates fails closed.
	assert.ErrorIs(t, tlsCfg.VerifyConnection(tls.ConnectionState{}), ErrUnauthenticated)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = tlsCfg
	srv.StartTLS()
	defer srv.Close()

	doReq := func(cert *tls.Certificate) (*http.Response, error) {
		cTLS := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pki.caPool}
		if cert != nil {
			cTLS = BuildClientTLSConfig(*cert, pki.caPool, "")
		}
		client := NewHTTPClient(BackoffConfig{DialTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second}, cTLS)
		defer client.CloseIdleConnections()
		return client.Get(srv.URL)
	}

	t.Run("valid allowlisted client cert succeeds", func(t *testing.T) {
		resp, err := doReq(&goodClient)
		require.NoError(t, err)
		resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	})
	t.Run("missing client cert fails", func(t *testing.T) {
		_, err := doReq(nil)
		require.Error(t, err)
	})
	t.Run("untrusted CA fails", func(t *testing.T) {
		_, err := doReq(&untrustedClient)
		require.Error(t, err)
		assert.True(t, IsPermanentError(err), "untrusted CA alert must be permanent: %v", err)
	})
	t.Run("revoked serial rejected", func(t *testing.T) {
		_, err := doReq(&revokedClient)
		require.Error(t, err)
		assert.True(t, IsPermanentError(err), "revoked cert alert must be permanent: %v", err)
	})
	t.Run("subject not in allowlist rejected", func(t *testing.T) {
		_, err := doReq(&unlistedClient)
		require.Error(t, err)
	})
}

type fakeBackend struct {
	mu         sync.Mutex
	workspaces []string
	approvals  []struct {
		ws, reqID string
		decision  pb.Decision
	}
	started    []string
	stopped    []string
	listErr    error
	approveErr error
	answerErr  error
	startErr   error
	stopErr    error
}

func (f *fakeBackend) ListWorkspaces(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]string(nil), f.workspaces...), nil
}

func (f *fakeBackend) Approve(_ context.Context, ws, reqID string, d pb.Decision) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.approveErr != nil {
		return f.approveErr
	}
	f.approvals = append(f.approvals, struct {
		ws, reqID string
		decision  pb.Decision
	}{ws, reqID, d})
	return nil
}

func (f *fakeBackend) Answer(context.Context, string, string, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.answerErr
}

func (f *fakeBackend) StartTurn(_ context.Context, ws, _, prompt string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return "", f.startErr
	}
	f.started = append(f.started, ws+":"+prompt)
	return "turn-123", nil
}

func (f *fakeBackend) StopTurn(_ context.Context, ws, turnID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopErr != nil {
		return f.stopErr
	}
	f.stopped = append(f.stopped, ws+":"+turnID)
	return nil
}

func startTestRelayServer(t *testing.T, secret string, cmds []RelayCommand) (string, <-chan []RelayResponse) {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	doneCh := make(chan []RelayResponse, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		var replies []RelayResponse
		for _, c := range cmds {
			if err := conn.WriteJSON(c); err != nil {
				return
			}
			var rep RelayResponse
			if err := conn.ReadJSON(&rep); err != nil {
				return
			}
			replies = append(replies, rep)
		}
		doneCh <- replies
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), doneCh
}

func testFastBackoff(onState func(StreamStatus)) BackoffConfig {
	return BackoffConfig{
		Base:        10 * time.Millisecond,
		Max:         50 * time.Millisecond,
		DialTimeout: 2 * time.Second,
		ReadTimeout: 2 * time.Second,
		Online:      func(context.Context) bool { return true },
		OnState:     onState,
	}
}

// TestRelayClientOutboundStream verifies REM-01, REM-02, REM-03:
// outbound-only org-relay WebSocket streaming enforces scoped tokens and
// DECISION_ALWAYS rejection.
func TestRelayClientOutboundStream(t *testing.T) {
	store := NewTokenStore()
	obsTok := mustIssueToken(t, store, IssueOptions{Subject: "obs", Scopes: []Scope{ScopeObserve}})
	appTok := mustIssueToken(t, store, IssueOptions{Subject: "app", Scopes: []Scope{ScopeApprove}})

	cmds := []RelayCommand{
		{ID: "1", Action: "status", Token: obsTok},
		{ID: "2", Action: "approve", Token: obsTok, RequestID: "req1", Decision: "once"},
		{ID: "3", Action: "approve", Token: appTok, RequestID: "req1", Decision: "always"},
		{ID: "4", Action: "approve", Token: appTok, Workspace: "/repo/app", RequestID: "req1", Decision: "once"},
		{ID: "5", Action: "status", Token: "bad-token"},
	}
	wsURL, doneCh := startTestRelayServer(t, "relay-secret", cmds)

	var stateMu sync.Mutex
	var stateEvents []StreamStatus
	tracker := NewStatusTracker()
	rc, err := NewRelayClient(RelayConfig{
		URL:     wsURL,
		Token:   "relay-secret",
		Tokens:  store,
		Tracker: tracker,
		Backend: &fakeBackend{workspaces: []string{"/repo/app"}},
		Backoff: testFastBackoff(func(st StreamStatus) {
			stateMu.Lock()
			stateEvents = append(stateEvents, st)
			stateMu.Unlock()
		}),
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	mgr := NewBridgeManager(tracker, nil, rc)
	mgr.Start(ctx)

	select {
	case replies := <-doneCh:
		cancel()
		mgr.Stop()
		require.Len(t, replies, 5)
		assert.True(t, replies[0].OK)
		assert.Equal(t, []string{"/repo/app"}, replies[0].Workspaces)
		assert.Equal(t, http.StatusForbidden, replies[1].Status, "observe token cannot approve")
		assert.Equal(t, http.StatusForbidden, replies[2].Status, "DECISION_ALWAYS forbidden by default")
		assert.Equal(t, "decision_always_forbidden", replies[2].Code)
		assert.True(t, replies[3].OK, "approve token can approve ONCE")
		assert.Equal(t, http.StatusUnauthorized, replies[4].Status, "bad token returns 401")
	case <-time.After(5 * time.Second):
		cancel()
		mgr.Stop()
		t.Fatal("timed out waiting for relay responses")
	}

	stateMu.Lock()
	assert.NotEmpty(t, stateEvents)
	stateMu.Unlock()
}

// TestRelayClientHandshake401StopsImmediately verifies REM-03: 401 handshake
// stops immediately without entering a retry loop.
func TestRelayClientHandshake401StopsImmediately(t *testing.T) {
	wsURL, _ := startTestRelayServer(t, "relay-secret", nil)
	tracker := NewStatusTracker()
	rc, err := NewRelayClient(RelayConfig{
		URL:     wsURL,
		Token:   "wrong-secret",
		Tracker: tracker,
		Backoff: testFastBackoff(nil),
	})
	require.NoError(t, err)

	err = rc.Run(context.Background())
	require.Error(t, err)
	assert.True(t, IsPermanentError(err))
	snap := tracker.Snapshot()
	assert.Equal(t, StateStopped, snap.State)
	require.Len(t, snap.Transports, 1)
	assert.True(t, snap.Transports[0].PermanentError)
}

func TestRelayClientEmitPongAndTransientErrors(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	gotEvent := make(chan BridgeEvent, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// Exercise client PongHandler, read emitted BridgeEvent, then close abruptly.
		_ = conn.WriteControl(websocket.PongMessage, []byte("ok"), time.Now().Add(time.Second))
		var ev BridgeEvent
		if err := conn.ReadJSON(&ev); err == nil {
			gotEvent <- ev
		}
	}))
	defer srv.Close()

	baseWS := "ws" + strings.TrimPrefix(srv.URL, "http")

	// Non-401/403 handshake failure returns transient dial error.
	rcFail, err := NewRelayClient(RelayConfig{URL: baseWS + "/fail", Backoff: testFastBackoff(nil)})
	require.NoError(t, err)
	err = rcFail.connectOnce(context.Background(), func() {})
	require.Error(t, err)
	assert.False(t, IsPermanentError(err))

	// Emit forwards queued event, handles unsolicited pong, and returns read error on abrupt close.
	rc, err := NewRelayClient(RelayConfig{URL: baseWS + "/ok", Backoff: testFastBackoff(nil)})
	require.NoError(t, err)
	rc.Emit(BridgeEvent{Kind: "turn_text", Text: "hello"})

	err = rc.connectOnce(context.Background(), func() {})
	require.Error(t, err)
	select {
	case ev := <-gotEvent:
		assert.Equal(t, "turn_text", ev.Kind)
		assert.Equal(t, "hello", ev.Text)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for emitted event")
	}

	// Filling the outbound buffer drops excess events without blocking.
	for range 80 {
		rc.Emit(BridgeEvent{Kind: "status", Text: "drop-test"})
	}
}

func TestMTLSFilesAndSubjectMatching(t *testing.T) {
	pki := newTestPKI(t)
	srvCert := pki.issue(t, 100, "blitzd", true)
	dir := t.TempDir()

	certFile := filepath.Join(dir, "srv.crt")
	keyFile := filepath.Join(dir, "srv.key")
	caFile := filepath.Join(dir, "ca.crt")
	badPEM := filepath.Join(dir, "bad.pem")

	require.NoError(t, os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvCert.Certificate[0]}), 0o600))
	keyDER, err := x509.MarshalECPrivateKey(srvCert.PrivateKey.(*ecdsa.PrivateKey))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600))
	require.NoError(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pki.caCert.Raw}), 0o600))
	require.NoError(t, os.WriteFile(badPEM, []byte("not pem"), 0o600))

	tlsCfg, err := BuildServerTLSConfig(MTLSConfig{
		ServerCertFile: certFile,
		ServerKeyFile:  keyFile,
		ClientCAFile:   caFile,
	})
	require.NoError(t, err)
	assert.Equal(t, uint16(tls.VersionTLS13), tlsCfg.MinVersion)

	for _, tc := range []struct {
		name string
		cfg  MTLSConfig
	}{
		{"empty config", MTLSConfig{}},
		{"missing server cert file", MTLSConfig{ServerCertFile: filepath.Join(dir, "missing"), ServerKeyFile: keyFile, ClientCAFile: caFile}},
		{"missing client CA", MTLSConfig{ServerCert: &srvCert}},
		{"missing client CA file", MTLSConfig{ServerCert: &srvCert, ClientCAFile: filepath.Join(dir, "missing")}},
		{"invalid client CA PEM", MTLSConfig{ServerCert: &srvCert, ClientCAFile: badPEM}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildServerTLSConfig(tc.cfg)
			assert.Error(t, err)
		})
	}

	leaf := &x509.Certificate{
		Subject:        pkix.Name{CommonName: "cn"},
		DNSNames:       []string{"phone.example.com"},
		EmailAddresses: []string{"alice@example.com"},
	}
	assert.True(t, certMatchesSubject(leaf, map[string]bool{"phone.example.com": true}))
	assert.True(t, certMatchesSubject(leaf, map[string]bool{"alice@example.com": true}))
	assert.False(t, certMatchesSubject(leaf, map[string]bool{"other": true}))
}

func TestRelayCommandsAndBridgeManagerLifecycle(t *testing.T) {
	_, err := NewRelayClient(RelayConfig{})
	assert.Error(t, err)

	rcNoBackend, err := NewRelayClient(RelayConfig{URL: "ws://127.0.0.1:1"})
	require.NoError(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, rcNoBackend.handleCommand(context.Background(), RelayCommand{ID: "1", Action: "status"}).Status)

	backend := &fakeBackend{workspaces: []string{"/w"}}
	rc, err := NewRelayClient(RelayConfig{URL: "ws://127.0.0.1:1", Backend: backend})
	require.NoError(t, err)
	assert.True(t, rc.handleCommand(context.Background(), RelayCommand{ID: "a", Action: "answer", RequestID: "r1", Text: "yes"}).OK)
	runRep := rc.handleCommand(context.Background(), RelayCommand{ID: "r", Action: "run", Workspace: "/w", Text: "hello"})
	assert.True(t, runRep.OK)
	assert.Equal(t, "turn-123", runRep.TurnID)
	assert.True(t, rc.handleCommand(context.Background(), RelayCommand{ID: "s", Action: "stop", Workspace: "/w", TurnID: "turn-123"}).OK)
	assert.Equal(t, http.StatusBadRequest, rc.handleCommand(context.Background(), RelayCommand{ID: "d", Action: "approve", Decision: "bogus"}).Status)
	assert.Equal(t, http.StatusForbidden, rc.handleCommand(context.Background(), RelayCommand{ID: "u", Action: "delete_all"}).Status)

	// Backend error paths across all relay actions.
	boom := errors.New("backend down")
	errRC, err := NewRelayClient(RelayConfig{
		URL: "ws://127.0.0.1:1",
		Backend: &fakeBackend{
			listErr:    boom,
			approveErr: boom,
			answerErr:  boom,
			startErr:   boom,
			stopErr:    boom,
		},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		cmd      RelayCommand
		wantCode string
	}{
		{RelayCommand{ID: "1", Action: "status"}, "internal"},
		{RelayCommand{ID: "2", Action: "approve", RequestID: "r1", Decision: "once"}, "approve_failed"},
		{RelayCommand{ID: "3", Action: "answer", RequestID: "r1", Text: "ok"}, "answer_failed"},
		{RelayCommand{ID: "4", Action: "run", Workspace: "/w", Text: "go"}, "run_failed"},
		{RelayCommand{ID: "5", Action: "stop", Workspace: "/w", TurnID: "t1"}, "stop_failed"},
	} {
		rep := errRC.handleCommand(context.Background(), tc.cmd)
		assert.False(t, rep.OK)
		assert.Equal(t, http.StatusInternalServerError, rep.Status)
		assert.Equal(t, tc.wantCode, rep.Code)
	}

	// BridgeManager nil tracker, idempotent Start, Stop.
	mgr := NewBridgeManager(nil, nil, nil)
	assert.NotNil(t, mgr.Tracker())
	assert.Equal(t, BridgeStatus{}, mgr.Status())
	mgr.Start(context.Background())
	mgr.Start(context.Background())
	mgr.Stop()
}
