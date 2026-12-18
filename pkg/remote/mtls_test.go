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

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = tlsCfg
	srv.StartTLS()
	defer srv.Close()

	doReq := func(cert *tls.Certificate) (*http.Response, error) {
		var cTLS *tls.Config
		if cert != nil {
			cTLS = BuildClientTLSConfig(*cert, pki.caPool, "")
		} else {
			cTLS = &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pki.caPool}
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
	started []string
	stopped []string
}

func (f *fakeBackend) ListWorkspaces(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.workspaces...), nil
}

func (f *fakeBackend) Approve(_ context.Context, ws, reqID string, d pb.Decision) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approvals = append(f.approvals, struct {
		ws, reqID string
		decision  pb.Decision
	}{ws, reqID, d})
	return nil
}

func (f *fakeBackend) Answer(context.Context, string, string, string) error { return nil }

func (f *fakeBackend) StartTurn(_ context.Context, ws, _, prompt string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, ws+":"+prompt)
	return "turn-123", nil
}

func (f *fakeBackend) StopTurn(_ context.Context, ws, turnID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, ws+":"+turnID)
	return nil
}

// TestRelayClientOutboundStream verifies REM-01, REM-02, REM-03:
// outbound-only org-relay WebSocket streaming enforces scoped tokens and
// DECISION_ALWAYS rejection, and stops immediately on 401 handshake rejection.
func TestRelayClientOutboundStream(t *testing.T) {
	store := NewTokenStore()
	obsTok, _, err := store.Issue(IssueOptions{Subject: "obs", Scopes: []Scope{ScopeObserve}})
	require.NoError(t, err)
	appTok, _, err := store.Issue(IssueOptions{Subject: "app", Scopes: []Scope{ScopeApprove}})
	require.NoError(t, err)

	backend := &fakeBackend{workspaces: []string{"/repo/app"}}
	tracker := NewStatusTracker()

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	doneCh := make(chan []RelayResponse, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer relay-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		cmds := []RelayCommand{
			{ID: "1", Action: "status", Token: obsTok},
			{ID: "2", Action: "approve", Token: obsTok, RequestID: "req1", Decision: "once"},
			{ID: "3", Action: "approve", Token: appTok, RequestID: "req1", Decision: "always"},
			{ID: "4", Action: "approve", Token: appTok, Workspace: "/repo/app", RequestID: "req1", Decision: "once"},
			{ID: "5", Action: "status", Token: "bad-token"},
		}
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
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	t.Run("authorized relay commands enforce REM-01 scopes and DECISION_ALWAYS", func(t *testing.T) {
		rc, err := NewRelayClient(RelayConfig{
			URL:     wsURL,
			Token:   "relay-secret",
			Tokens:  store,
			Tracker: tracker,
			Backend: backend,
			Backoff: BackoffConfig{
				Base:        10 * time.Millisecond,
				Max:         50 * time.Millisecond,
				DialTimeout: 2 * time.Second,
				ReadTimeout: 2 * time.Second,
				Online:      func(context.Context) bool { return true },
			},
		})
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() { errCh <- rc.Run(ctx) }()

		select {
		case replies := <-doneCh:
			cancel()
			<-errCh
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
			t.Fatal("timed out waiting for relay responses")
		}
	})

	t.Run("401 handshake stops immediately without retry loop", func(t *testing.T) {
		tTracker := NewStatusTracker()
		rc, err := NewRelayClient(RelayConfig{
			URL:     wsURL,
			Token:   "wrong-secret",
			Tracker: tTracker,
			Backoff: BackoffConfig{
				Base:        10 * time.Millisecond,
				Max:         50 * time.Millisecond,
				DialTimeout: 2 * time.Second,
				ReadTimeout: 2 * time.Second,
				Online:      func(context.Context) bool { return true },
			},
		})
		require.NoError(t, err)
		err = rc.Run(context.Background())
		require.Error(t, err)
		assert.True(t, IsPermanentError(err))
		snap := tTracker.Snapshot()
		assert.Equal(t, StateStopped, snap.State)
		require.Len(t, snap.Transports, 1)
		assert.True(t, snap.Transports[0].PermanentError)
	})
}

func TestMTLSFilesAndRelayCommandsAndBridgeManager(t *testing.T) {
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

	// Valid PEM file loading.
	tlsCfg, err := BuildServerTLSConfig(MTLSConfig{
		ServerCertFile: certFile,
		ServerKeyFile:  keyFile,
		ClientCAFile:   caFile,
	})
	require.NoError(t, err)
	assert.Equal(t, uint16(tls.VersionTLS13), tlsCfg.MinVersion)

	// Error cases for BuildServerTLSConfig.
	_, err = BuildServerTLSConfig(MTLSConfig{})
	assert.Error(t, err)
	_, err = BuildServerTLSConfig(MTLSConfig{ServerCertFile: filepath.Join(dir, "missing"), ServerKeyFile: keyFile, ClientCAFile: caFile})
	assert.Error(t, err)
	_, err = BuildServerTLSConfig(MTLSConfig{ServerCert: &srvCert})
	assert.Error(t, err)
	_, err = BuildServerTLSConfig(MTLSConfig{ServerCert: &srvCert, ClientCAFile: filepath.Join(dir, "missing")})
	assert.Error(t, err)
	_, err = BuildServerTLSConfig(MTLSConfig{ServerCert: &srvCert, ClientCAFile: badPEM})
	assert.Error(t, err)

	// SAN matching helper (DNS & Email).
	leaf := &x509.Certificate{
		Subject:        pkix.Name{CommonName: "cn"},
		DNSNames:       []string{"phone.example.com"},
		EmailAddresses: []string{"alice@example.com"},
	}
	assert.True(t, certMatchesSubject(leaf, map[string]bool{"phone.example.com": true}))
	assert.True(t, certMatchesSubject(leaf, map[string]bool{"alice@example.com": true}))
	assert.False(t, certMatchesSubject(leaf, map[string]bool{"other": true}))

	// RelayClient validation & command handlers (answer, run, stop, unknown, invalid decision, no backend).
	_, err = NewRelayClient(RelayConfig{})
	assert.Error(t, err)

	rcNoBackend, err := NewRelayClient(RelayConfig{URL: "ws://127.0.0.1:1"})
	require.NoError(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, rcNoBackend.handleCommand(context.Background(), RelayCommand{ID: "1", Action: "status"}).Status)
	rcNoBackend.Emit(BridgeEvent{Kind: "status", Text: "ok"})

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

	// BridgeManager lifecycle (nil tracker, idempotent Start, Stop).
	mgr := NewBridgeManager(nil, nil, nil)
	assert.NotNil(t, mgr.Tracker())
	assert.Equal(t, BridgeStatus{}, mgr.Status())
	mgr.Start(context.Background())
	mgr.Start(context.Background()) // idempotent
	mgr.Stop()

	_ = errors.New("") // keep import clean
}
