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
	"bytes"
	"context"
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

// TestScopedTokenGuard verifies REM-01: scoped remote-control tokens
// (observe vs approve/run), 401 on unauthenticated/revoked/expired requests,
// 403 on insufficient scopes or unexposed procedures, and default rejection of
// DECISION_ALWAYS from remote clients.
func TestScopedTokenGuard(t *testing.T) {
	store := NewTokenStore()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }

	observeTok, _, err := store.Issue(IssueOptions{Subject: "observer", Scopes: []Scope{ScopeObserve}})
	require.NoError(t, err)
	approveTok, _, err := store.Issue(IssueOptions{Subject: "approver", Scopes: []Scope{ScopeApprove}})
	require.NoError(t, err)
	runTok, _, err := store.Issue(IssueOptions{Subject: "runner", Scopes: []Scope{ScopeRun}})
	require.NoError(t, err)
	alwaysTok, _, err := store.Issue(IssueOptions{Subject: "admin-approver", Scopes: []Scope{ScopeApprove}, AllowDecisionAlways: true})
	require.NoError(t, err)
	revokedTok, revokedRec, err := store.Issue(IssueOptions{Subject: "revoked", Scopes: []Scope{ScopeObserve}})
	require.NoError(t, err)
	require.True(t, store.Revoke(revokedRec.ID))
	expiredTok, _, err := store.Issue(IssueOptions{Subject: "expiring", Scopes: []Scope{ScopeObserve}, TTL: time.Minute})
	require.NoError(t, err)
	now = now.Add(2 * time.Minute)

	var lastPrincipal Principal
	var lastBody []byte
	h := GuardMiddleware(store, GuardOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		require.True(t, ok)
		lastPrincipal = p
		buf := &bytes.Buffer{}
		_, _ = buf.ReadFrom(r.Body)
		lastBody = buf.Bytes()
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name        string
		authHeader  string
		path        string
		contentType string
		body        string
		wantStatus  int
		wantCode    string
	}{
		{
			name:       "missing authorization header returns 401",
			path:       "/blitz.v1.WorkspaceService/ListWorkspaces",
			wantStatus: http.StatusUnauthorized,
			wantCode:   "unauthenticated",
		},
		{
			name:       "invalid bearer token returns 401",
			authHeader: "Bearer blz_rem_bogus",
			path:       "/blitz.v1.WorkspaceService/ListWorkspaces",
			wantStatus: http.StatusUnauthorized,
			wantCode:   "unauthenticated",
		},
		{
			name:       "non-bearer scheme returns 401",
			authHeader: "Basic dXNlcjpwYXNz",
			path:       "/blitz.v1.WorkspaceService/ListWorkspaces",
			wantStatus: http.StatusUnauthorized,
			wantCode:   "unauthenticated",
		},
		{
			name:       "revoked token returns 401",
			authHeader: "Bearer " + revokedTok,
			path:       "/blitz.v1.WorkspaceService/ListWorkspaces",
			wantStatus: http.StatusUnauthorized,
			wantCode:   "unauthenticated",
		},
		{
			name:       "expired token returns 401",
			authHeader: "Bearer " + expiredTok,
			path:       "/blitz.v1.WorkspaceService/ListWorkspaces",
			wantStatus: http.StatusUnauthorized,
			wantCode:   "unauthenticated",
		},
		{
			name:       "observe token allowed on ListWorkspaces",
			authHeader: "Bearer " + observeTok,
			path:       "/blitz.v1.WorkspaceService/ListWorkspaces",
			wantStatus: http.StatusOK,
		},
		{
			name:       "observe token forbidden on Approve (403)",
			authHeader: "Bearer " + observeTok,
			path:       "/blitz.v1.SessionService/Approve",
			body:       `{"decision":"DECISION_ONCE"}`,
			wantStatus: http.StatusForbidden,
			wantCode:   "forbidden",
		},
		{
			name:       "observe token forbidden on RunTurn (403)",
			authHeader: "Bearer " + observeTok,
			path:       "/blitz.v1.SessionService/RunTurn",
			wantStatus: http.StatusForbidden,
			wantCode:   "forbidden",
		},
		{
			name:       "approve token allowed on observe endpoint",
			authHeader: "Bearer " + approveTok,
			path:       "/blitz.v1.WorkspaceService/GetServiceInfo",
			wantStatus: http.StatusOK,
		},
		{
			name:       "approve token allowed on Approve ONCE",
			authHeader: "Bearer " + approveTok,
			path:       "/blitz.v1.SessionService/Approve",
			body:       `{"requestId":"r1","decision":"DECISION_ONCE"}`,
			wantStatus: http.StatusOK,
		},
		{
			name:       "approve token forbidden on RunTurn (403)",
			authHeader: "Bearer " + approveTok,
			path:       "/blitz.v1.SessionService/RunTurn",
			wantStatus: http.StatusForbidden,
			wantCode:   "forbidden",
		},
		{
			name:       "run token allowed on RunTurn",
			authHeader: "Bearer " + runTok,
			path:       "/blitz.v1.SessionService/RunTurn",
			wantStatus: http.StatusOK,
		},
		{
			name:       "run token forbidden on Approve (403)",
			authHeader: "Bearer " + runTok,
			path:       "/blitz.v1.SessionService/Approve",
			body:       `{"decision":"DECISION_ONCE"}`,
			wantStatus: http.StatusForbidden,
			wantCode:   "forbidden",
		},
		{
			name:       "unlisted dangerous procedure fails closed (403)",
			authHeader: "Bearer " + runTok,
			path:       "/blitz.v1.WorkspaceService/RunShell",
			wantStatus: http.StatusForbidden,
			wantCode:   "forbidden",
		},
		{
			name:       "DECISION_ALWAYS string rejected by default (403)",
			authHeader: "Bearer " + approveTok,
			path:       "/blitz.v1.SessionService/Approve",
			body:       `{"requestId":"r1","decision":"DECISION_ALWAYS"}`,
			wantStatus: http.StatusForbidden,
			wantCode:   "decision_always_forbidden",
		},
		{
			name:       "DECISION_ALWAYS numeric enum rejected by default (403)",
			authHeader: "Bearer " + approveTok,
			path:       "/blitz.v1.SessionService/Approve",
			body:       `{"requestId":"r1","decision":4}`,
			wantStatus: http.StatusForbidden,
			wantCode:   "decision_always_forbidden",
		},
		{
			name:       "DECISION_ALWAYS permitted only when token explicitly allows it",
			authHeader: "Bearer " + alwaysTok,
			path:       "/blitz.v1.SessionService/Approve",
			body:       `{"requestId":"r1","decision":"DECISION_ALWAYS"}`,
			wantStatus: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lastPrincipal = Principal{}
			lastBody = nil
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			assert.Equal(t, tc.wantStatus, rec.Code, "body=%s", rec.Body.String())
			if tc.wantCode != "" {
				assert.Contains(t, rec.Body.String(), tc.wantCode)
			}
			if tc.wantStatus == http.StatusOK {
				assert.NotEmpty(t, lastPrincipal.TokenID)
				assert.Equal(t, tc.body, string(lastBody), "request body must be preserved for handler")
			}
		})
	}
}

// TestGuardRejectsProtobufDecisionAlways verifies REM-01 for binary protobuf Approve calls.
func TestGuardRejectsProtobufDecisionAlways(t *testing.T) {
	store := NewTokenStore()
	tok, _, err := store.Issue(IssueOptions{Subject: "mobile", Scopes: []Scope{ScopeApprove}})
	require.NoError(t, err)

	reached := false
	h := GuardMiddleware(store, GuardOptions{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))

	alwaysWire, err := proto.Marshal(&pb.ApproveRequest{RequestId: "r1", Decision: pb.Decision_DECISION_ALWAYS})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/blitz.v1.SessionService/Approve", bytes.NewReader(alwaysWire))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/proto")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.False(t, reached)

	onceWire, err := proto.Marshal(&pb.ApproveRequest{RequestId: "r1", Decision: pb.Decision_DECISION_ONCE})
	require.NoError(t, err)
	req2 := httptest.NewRequest(http.MethodPost, "/blitz.v1.SessionService/Approve", bytes.NewReader(onceWire))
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

func TestAuthEdgeCases(t *testing.T) {
	_, ok := PrincipalFromContext(context.Background())
	assert.False(t, ok)
	assert.False(t, (Principal{Scopes: []Scope{ScopeRun}}).Allows(Scope("unknown")))

	store := NewTokenStore()
	assert.False(t, store.Revoke("missing"))
	_, err := store.AuthenticateRequest(nil)
	assert.ErrorIs(t, err, ErrUnauthenticated)
	_, err = store.AuthenticateToken("")
	assert.ErrorIs(t, err, ErrUnauthenticated)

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

	// GuardMiddleware with nil store fails closed (401).
	nilGuard := GuardMiddleware(nil, GuardOptions{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	nilGuard.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/remote/v1/status", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// GuardMiddleware with WrapContext, empty body, invalid JSON, and oversized body on Approve.
	tok, _, err := store.Issue(IssueOptions{Subject: "approver", Scopes: []Scope{ScopeApprove}})
	require.NoError(t, err)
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
		body       []byte
		wantStatus int
	}{
		{"empty body", nil, http.StatusOK},
		{"non-json body", []byte("not-json"), http.StatusOK},
		{"json without decision", []byte(`{"requestId":"r1"}`), http.StatusOK},
		{"oversized body", bytes.Repeat([]byte("a"), maxApproveInspectBytes+10), http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/remote/v1/approve", bytes.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+tok)
			r := httptest.NewRecorder()
			h.ServeHTTP(r, req)
			assert.Equal(t, tc.wantStatus, r.Code)
		})
	}
	assert.True(t, wrappedCalled)

	// OpenTokenStore error on corrupt JSON.
	badPath := filepath.Join(t.TempDir(), "corrupt.json")
	require.NoError(t, os.WriteFile(badPath, []byte("{bad"), 0o600))
	_, err = OpenTokenStore(badPath)
	assert.Error(t, err)
}
