// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const (
	testProcRunShell       = "/blitz.v1.WorkspaceService/RunShell"
	testBodyDecisionAlways = `{"requestId":"r1","decision":"DECISION_ALWAYS"}`
	testBodyDecisionOnce   = `{"requestId":"r1","decision":"DECISION_ONCE"}`
)

type guardFixture struct {
	handler       http.Handler
	observeTok    string
	approveTok    string
	runTok        string
	alwaysTok     string
	revokedTok    string
	expiredTok    string
	lastPrincipal Principal
	lastBody      []byte
}

func newGuardFixture(t *testing.T) *guardFixture {
	t.Helper()
	store := NewTokenStore()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }

	fx := &guardFixture{}
	fx.observeTok = mustIssueToken(t, store, IssueOptions{Subject: "observer", Scopes: []Scope{ScopeObserve}})
	fx.approveTok = mustIssueToken(t, store, IssueOptions{Subject: "approver", Scopes: []Scope{ScopeApprove}})
	fx.runTok = mustIssueToken(t, store, IssueOptions{Subject: "runner", Scopes: []Scope{ScopeRun}})
	fx.alwaysTok = mustIssueToken(t, store, IssueOptions{Subject: "admin-approver", Scopes: []Scope{ScopeApprove}, AllowDecisionAlways: true})
	var revRec TokenRecord
	var err error
	fx.revokedTok, revRec, err = store.Issue(IssueOptions{Subject: "revoked", Scopes: []Scope{ScopeObserve}})
	require.NoError(t, err)
	require.True(t, store.Revoke(revRec.ID))
	fx.expiredTok = mustIssueToken(t, store, IssueOptions{Subject: "expiring", Scopes: []Scope{ScopeObserve}, TTL: time.Minute})
	now = now.Add(2 * time.Minute)

	fx.handler = GuardMiddleware(store, GuardOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		require.True(t, ok)
		fx.lastPrincipal = p
		buf := &bytes.Buffer{}
		_, _ = buf.ReadFrom(r.Body)
		fx.lastBody = buf.Bytes()
		w.WriteHeader(http.StatusOK)
	}))
	return fx
}

func mustIssueToken(t *testing.T, store *TokenStore, opts IssueOptions) string {
	t.Helper()
	tok, _, err := store.Issue(opts)
	require.NoError(t, err)
	return tok
}

func (fx *guardFixture) doPost(authHeader, path, body string) *httptest.ResponseRecorder {
	fx.lastPrincipal = Principal{}
	fx.lastBody = nil
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	rec := httptest.NewRecorder()
	fx.handler.ServeHTTP(rec, req)
	return rec
}

// TestScopedTokenGuardAuthErrors verifies REM-01: 401 on missing, invalid,
// non-bearer, revoked, or expired credentials.
func TestScopedTokenGuardAuthErrors(t *testing.T) {
	fx := newGuardFixture(t)
	cases := []struct {
		name       string
		authHeader string
	}{
		{"missing authorization header returns 401", ""},
		{"invalid bearer token returns 401", "Bearer blz_rem_bogus"},
		{"non-bearer scheme returns 401", "Basic dXNlcjpwYXNz"},
		{"revoked token returns 401", "Bearer " + fx.revokedTok},
		{"expired token returns 401", "Bearer " + fx.expiredTok},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := fx.doPost(tc.authHeader, procListWorkspaces, "")
			assert.Equal(t, http.StatusUnauthorized, rec.Code, "body=%s", rec.Body.String())
			assert.Contains(t, rec.Body.String(), "unauthenticated")
		})
	}
}

// TestScopedTokenGuardScopes verifies REM-01: least-privilege scope enforcement
// across observe, approve, run, and fail-closed rejection of unlisted procedures.
func TestScopedTokenGuardScopes(t *testing.T) {
	fx := newGuardFixture(t)

	allowed := []struct {
		name  string
		token string
		path  string
		body  string
	}{
		{"observe token allowed on ListWorkspaces", fx.observeTok, procListWorkspaces, ""},
		{"approve token allowed on observe endpoint", fx.approveTok, procGetServiceInfo, ""},
		{"approve token allowed on Approve ONCE", fx.approveTok, procSessionApprove, testBodyDecisionOnce},
		{"run token allowed on RunTurn", fx.runTok, procSessionRunTurn, ""},
	}
	for _, tc := range allowed {
		t.Run(tc.name, func(t *testing.T) {
			rec := fx.doPost("Bearer "+tc.token, tc.path, tc.body)
			assert.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
			assert.NotEmpty(t, fx.lastPrincipal.TokenID)
			assert.Equal(t, tc.body, string(fx.lastBody), "request body must be preserved for handler")
		})
	}

	denied := []struct {
		name  string
		token string
		path  string
		body  string
	}{
		{"observe token forbidden on Approve (403)", fx.observeTok, procSessionApprove, testBodyDecisionOnce},
		{"observe token forbidden on RunTurn (403)", fx.observeTok, procSessionRunTurn, ""},
		{"approve token forbidden on RunTurn (403)", fx.approveTok, procSessionRunTurn, ""},
		{"run token forbidden on Approve (403)", fx.runTok, procSessionApprove, testBodyDecisionOnce},
		{"unlisted dangerous procedure fails closed (403)", fx.runTok, testProcRunShell, ""},
	}
	for _, tc := range denied {
		t.Run(tc.name, func(t *testing.T) {
			rec := fx.doPost("Bearer "+tc.token, tc.path, tc.body)
			assert.Equal(t, http.StatusForbidden, rec.Code, "body=%s", rec.Body.String())
			assert.Contains(t, rec.Body.String(), "forbidden")
		})
	}
}

// TestScopedTokenGuardDecisionAlways verifies REM-01 default rejection of
// DECISION_ALWAYS in JSON payloads unless explicitly allowed by token policy.
func TestScopedTokenGuardDecisionAlways(t *testing.T) {
	fx := newGuardFixture(t)

	rejected := []struct {
		name string
		body string
	}{
		{"DECISION_ALWAYS string rejected by default (403)", testBodyDecisionAlways},
		{"DECISION_ALWAYS numeric enum rejected by default (403)", `{"requestId":"r1","decision":4}`},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			rec := fx.doPost("Bearer "+fx.approveTok, procSessionApprove, tc.body)
			assert.Equal(t, http.StatusForbidden, rec.Code, "body=%s", rec.Body.String())
			assert.Contains(t, rec.Body.String(), "decision_always_forbidden")
		})
	}

	t.Run("DECISION_ALWAYS permitted only when token explicitly allows it", func(t *testing.T) {
		rec := fx.doPost("Bearer "+fx.alwaysTok, procSessionApprove, testBodyDecisionAlways)
		assert.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		assert.Equal(t, testBodyDecisionAlways, string(fx.lastBody))
	})
}

// TestGuardRejectsProtobufDecisionAlways verifies REM-01 for binary protobuf Approve calls.
func TestGuardRejectsProtobufDecisionAlways(t *testing.T) {
	store := NewTokenStore()
	tok := mustIssueToken(t, store, IssueOptions{Subject: "mobile", Scopes: []Scope{ScopeApprove}})

	reached := false
	h := GuardMiddleware(store, GuardOptions{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))

	alwaysWire, err := proto.Marshal(&pb.ApproveRequest{RequestId: "r1", Decision: pb.Decision_DECISION_ALWAYS})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, procSessionApprove, bytes.NewReader(alwaysWire))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/proto")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.False(t, reached)

	onceWire, err := proto.Marshal(&pb.ApproveRequest{RequestId: "r1", Decision: pb.Decision_DECISION_ONCE})
	require.NoError(t, err)
	req2 := httptest.NewRequest(http.MethodPost, procSessionApprove, bytes.NewReader(onceWire))
	req2.Header.Set("Authorization", "Bearer "+tok)
	req2.Header.Set("Content-Type", "application/proto")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
	assert.True(t, reached)
}

// TestTokenStorePersistence verifies file-backed token storage never saves raw secrets (REM-01).
func TestTokenStorePersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote-tokens.json")
	store, err := OpenTokenStore(path)
	require.NoError(t, err)

	raw, rec, err := store.Issue(IssueOptions{Subject: "phone", Scopes: []Scope{ScopeObserve, ScopeApprove}})
	require.NoError(t, err)
	assert.Equal(t, []Scope{ScopeApprove, ScopeObserve}, rec.Scopes)

	reloaded, err := OpenTokenStore(path)
	require.NoError(t, err)
	p, err := reloaded.AuthenticateToken(raw)
	require.NoError(t, err)
	assert.Equal(t, "phone", p.Subject)
	assert.Equal(t, []string{"approve", "observe"}, p.RoleNames())
	assert.True(t, p.Allows(ScopeObserve))
	assert.True(t, p.Allows(ScopeApprove))
	assert.False(t, p.Allows(ScopeRun))

	assert.Len(t, reloaded.List(), 1)
	assert.True(t, reloaded.Revoke(rec.ID))

	_, err = reloaded.AuthenticateToken(raw)
	assert.ErrorIs(t, err, ErrUnauthenticated)
}

func TestParseAndValidateDecisions(t *testing.T) {
	cases := []struct {
		raw         string
		allowAlways bool
		want        pb.Decision
		wantErr     error
	}{
		{"deny", false, pb.Decision_DECISION_DENY, nil},
		{"once", false, pb.Decision_DECISION_ONCE, nil},
		{"session", false, pb.Decision_DECISION_SESSION, nil},
		{"always", false, pb.Decision_DECISION_UNSPECIFIED, ErrDecisionAlwaysForbidden},
		{"DECISION_ALWAYS", false, pb.Decision_DECISION_UNSPECIFIED, ErrDecisionAlwaysForbidden},
		{"always", true, pb.Decision_DECISION_ALWAYS, nil},
		{"bogus", false, pb.Decision_DECISION_UNSPECIFIED, ErrInvalidDecision},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseApprovalDecision(tc.raw, tc.allowAlways)
			assert.Equal(t, tc.want, got)
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}
	assert.ErrorIs(t, ValidateApprovalDecision(pb.Decision_DECISION_UNSPECIFIED, true), ErrInvalidDecision)
	_, err := ParseScope("superadmin")
	assert.ErrorIs(t, err, ErrInvalidScope)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestAuthTokenStoreEdgeCases(t *testing.T) {
	_, ok := PrincipalFromContext(context.Background())
	assert.False(t, ok)
	var nilCtx context.Context
	_, ok = PrincipalFromContext(nilCtx)
	assert.False(t, ok)
	assert.False(t, (Principal{Scopes: []Scope{ScopeRun}}).Allows(Scope("unknown")))

	store := NewTokenStore()
	store.now = nil
	assert.False(t, store.clock().IsZero())

	assert.False(t, store.Revoke("missing"))
	_, err := store.AuthenticateRequest(nil)
	assert.ErrorIs(t, err, ErrUnauthenticated)
	_, err = store.AuthenticateToken("")
	assert.ErrorIs(t, err, ErrUnauthenticated)

	// Corrupt stored hash is skipped and empty subject falls back to token ID.
	store.records["corrupt"] = TokenRecord{ID: "corrupt", HashHex: "not-hex"}
	rec, err := store.AddRaw("id-no-subj", "", "secret-val", []Scope{ScopeObserve}, false, time.Time{})
	require.NoError(t, err)
	p, err := store.AuthenticateToken("secret-val")
	require.NoError(t, err)
	assert.Equal(t, rec.ID, p.Subject)

	_, err = store.AddRaw("", "subj", "tok", []Scope{ScopeObserve}, false, time.Time{})
	assert.Error(t, err)
	_, err = store.AddRaw("id1", "subj", "", []Scope{ScopeObserve}, false, time.Time{})
	assert.Error(t, err)
	_, err = store.AddRaw("id1", "subj", "tok", nil, false, time.Time{})
	assert.ErrorIs(t, err, ErrInvalidScope)
	_, err = store.AddRaw("id1", "subj", "tok", []Scope{"bad"}, false, time.Time{})
	assert.ErrorIs(t, err, ErrInvalidScope)
	_, _, err = store.Issue(IssueOptions{Subject: "x", Scopes: nil})
	assert.ErrorIs(t, err, ErrInvalidScope)
}

func TestAuthPersistenceAndBodyEdgeCases(t *testing.T) {
	// OpenTokenStore error on corrupt JSON and directory path.
	dir := t.TempDir()
	badPath := filepath.Join(dir, "corrupt.json")
	require.NoError(t, os.WriteFile(badPath, []byte("{bad"), 0o600))
	_, err := OpenTokenStore(badPath)
	assert.Error(t, err)
	_, err = OpenTokenStore(dir)
	assert.Error(t, err)

	// Save failure rolls back in-memory record on Issue/AddRaw.
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))
	unwritableStore := NewTokenStore()
	unwritableStore.path = filepath.Join(blocker, "tokens.json")
	_, _, err = unwritableStore.Issue(IssueOptions{Subject: "u", Scopes: []Scope{ScopeObserve}})
	assert.Error(t, err)
	assert.Empty(t, unwritableStore.List())

	// GuardMiddleware with nil store fails closed (401).
	nilGuard := GuardMiddleware(nil, GuardOptions{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	nilGuard.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, pathRemoteStatus, nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// GuardMiddleware with WrapContext and Approve body edge cases.
	store := NewTokenStore()
	tok := mustIssueToken(t, store, IssueOptions{Subject: "approver", Scopes: []Scope{ScopeApprove}})
	wrappedCalled := false
	h := GuardMiddleware(store, GuardOptions{
		WrapContext: func(ctx context.Context, _ Principal) context.Context {
			wrappedCalled = true
			return ctx
		},
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for _, tc := range []struct {
		name       string
		body       io.ReadCloser
		wantStatus int
	}{
		{"nil body", nil, http.StatusOK},
		{"empty body", io.NopCloser(bytes.NewReader(nil)), http.StatusOK},
		{"non-json body", io.NopCloser(bytes.NewReader([]byte("not-json"))), http.StatusOK},
		{"json without decision", io.NopCloser(bytes.NewReader([]byte(`{"requestId":"r1"}`))), http.StatusOK},
		{"json non-scalar decision", io.NopCloser(bytes.NewReader([]byte(`{"decision":true}`))), http.StatusOK},
		{"oversized body", io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), maxApproveInspectBytes+10))), http.StatusForbidden},
		{"unreadable body", io.NopCloser(failingReader{}), http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, pathRemoteApprove, nil)
			req.Body = tc.body
			req.Header.Set("Authorization", "Bearer "+tok)
			r := httptest.NewRecorder()
			h.ServeHTTP(r, req)
			assert.Equal(t, tc.wantStatus, r.Code)
		})
	}
	assert.True(t, wrappedCalled)
}
