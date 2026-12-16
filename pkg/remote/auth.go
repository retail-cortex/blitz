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
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/atomicfile"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"google.golang.org/protobuf/proto"
)

const (
	// tokenPrefix identifies Blitz remote-control bearer tokens.
	tokenPrefix = "blz_rem_"
	// maxApproveInspectBytes bounds body inspection for Approve requests.
	maxApproveInspectBytes = 1 << 20
)

// Principal describes an authenticated remote-control caller (Implements: REM-01).
type Principal struct {
	TokenID             string
	Subject             string
	Scopes              []Scope
	AllowDecisionAlways bool
}

// Allows reports whether p holds sufficient scope for need.
// Both ScopeApprove and ScopeRun imply ScopeObserve; ScopeApprove and ScopeRun
// remain distinct so least-privilege tokens cannot cross capabilities (Implements: REM-01).
func (p Principal) Allows(need Scope) bool {
	if !ValidScope(need) {
		return false
	}
	for _, s := range p.Scopes {
		if s == need {
			return true
		}
		if need == ScopeObserve && (s == ScopeApprove || s == ScopeRun) {
			return true
		}
	}
	return false
}

// RoleNames returns the principal's scopes as strings for service.Caller.Roles.
func (p Principal) RoleNames() []string {
	out := make([]string, len(p.Scopes))
	for i, s := range p.Scopes {
		out[i] = string(s)
	}
	return out
}

// TokenRecord stores metadata and the SHA-256 hash of an issued remote token.
// Raw token material is never retained after Issue returns (Implements: REM-01).
type TokenRecord struct {
	ID                  string    `json:"id"`
	Subject             string    `json:"subject"`
	Scopes              []Scope   `json:"scopes"`
	AllowDecisionAlways bool      `json:"allow_decision_always,omitempty"`
	HashHex             string    `json:"hash_hex"`
	CreatedAt           time.Time `json:"created_at"`
	ExpiresAt           time.Time `json:"expires_at,omitempty"`
	Revoked             bool      `json:"revoked,omitempty"`
}

// IssueOptions configures a newly issued remote-control token (Implements: REM-01).
type IssueOptions struct {
	Subject             string
	Scopes              []Scope
	TTL                 time.Duration
	AllowDecisionAlways bool
}

// TokenStore issues, verifies, revokes, and optionally persists scoped
// remote-control tokens (Implements: REM-01).
type TokenStore struct {
	mu      sync.RWMutex
	path    string
	records map[string]TokenRecord // keyed by ID
	now     func() time.Time
}

// NewTokenStore creates an in-memory TokenStore.
func NewTokenStore() *TokenStore {
	return &TokenStore{
		records: map[string]TokenRecord{},
		now:     time.Now,
	}
}

// OpenTokenStore loads an existing token store file (or creates an empty store
// backed by path). Token files are written with 0600 permissions.
func OpenTokenStore(path string) (*TokenStore, error) {
	ts := NewTokenStore()
	ts.path = path
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ts, nil
		}
		return nil, fmt.Errorf("read remote token store: %w", err)
	}
	var list []TokenRecord
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("decode remote token store: %w", err)
	}
	for _, r := range list {
		ts.records[r.ID] = r
	}
	return ts, nil
}

// Issue creates a new cryptographically random bearer token and records its
// SHA-256 hash. The returned raw token is shown once (Implements: REM-01).
func (s *TokenStore) Issue(opts IssueOptions) (string, TokenRecord, error) {
	scopes, err := normalizeScopes(opts.Scopes)
	if err != nil {
		return "", TokenRecord{}, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", TokenRecord{}, fmt.Errorf("generate token entropy: %w", err)
	}
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return "", TokenRecord{}, fmt.Errorf("generate token id: %w", err)
	}
	raw := tokenPrefix + base64.RawURLEncoding.EncodeToString(secret)
	rec, err := s.AddRaw("tok_"+hex.EncodeToString(idBytes), opts.Subject, raw, scopes, opts.AllowDecisionAlways, s.expiry(opts.TTL))
	if err != nil {
		return "", TokenRecord{}, err
	}
	return raw, rec, nil
}

// AddRaw registers a pre-supplied secret token by storing only its SHA-256 hash.
func (s *TokenStore) AddRaw(id, subject, rawToken string, scopes []Scope, allowAlways bool, expiresAt time.Time) (TokenRecord, error) {
	if strings.TrimSpace(id) == "" {
		return TokenRecord{}, errors.New("token id is required")
	}
	if strings.TrimSpace(rawToken) == "" {
		return TokenRecord{}, errors.New("token value is required")
	}
	norm, err := normalizeScopes(scopes)
	if err != nil {
		return TokenRecord{}, err
	}
	sum := sha256.Sum256([]byte(rawToken))
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock()
	rec := TokenRecord{
		ID:                  strings.TrimSpace(id),
		Subject:             strings.TrimSpace(subject),
		Scopes:              norm,
		AllowDecisionAlways: allowAlways,
		HashHex:             hex.EncodeToString(sum[:]),
		CreatedAt:           now,
		ExpiresAt:           expiresAt,
	}
	s.records[rec.ID] = rec
	if err := s.saveLocked(); err != nil {
		delete(s.records, rec.ID)
		return TokenRecord{}, err
	}
	return rec, nil
}

// Revoke marks a token revoked so future requests receive 401 (Implements: REM-01).
func (s *TokenStore) Revoke(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok {
		return false
	}
	rec.Revoked = true
	s.records[id] = rec
	_ = s.saveLocked()
	return true
}

// List returns a copy of all token metadata sorted by ID.
func (s *TokenStore) List() []TokenRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]TokenRecord, 0, len(s.records))
	for _, r := range s.records {
		r.Scopes = slices.Clone(r.Scopes)
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b TokenRecord) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// AuthenticateToken validates a bearer token secret using constant-time hash
// comparison and rejects revoked or expired tokens with ErrUnauthenticated (Implements: REM-01).
func (s *TokenStore) AuthenticateToken(raw string) (Principal, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Principal{}, fmt.Errorf("%w: missing bearer token", ErrUnauthenticated)
	}
	sum := sha256.Sum256([]byte(raw))
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.clock()
	var matched *TokenRecord
	for _, rec := range s.records {
		stored, err := hex.DecodeString(rec.HashHex)
		if err != nil || len(stored) != sha256.Size {
			continue
		}
		if subtle.ConstantTimeCompare(sum[:], stored) == 1 {
			r := rec
			matched = &r
		}
	}
	if matched == nil {
		return Principal{}, fmt.Errorf("%w: invalid remote token", ErrUnauthenticated)
	}
	if matched.Revoked {
		return Principal{}, fmt.Errorf("%w: remote token revoked", ErrUnauthenticated)
	}
	if !matched.ExpiresAt.IsZero() && !now.Before(matched.ExpiresAt) {
		return Principal{}, fmt.Errorf("%w: remote token expired", ErrUnauthenticated)
	}
	subj := matched.Subject
	if subj == "" {
		subj = matched.ID
	}
	return Principal{
		TokenID:             matched.ID,
		Subject:             subj,
		Scopes:              slices.Clone(matched.Scopes),
		AllowDecisionAlways: matched.AllowDecisionAlways,
	}, nil
}

// AuthenticateRequest extracts and validates the Authorization Bearer token
// from an HTTP request, returning ErrUnauthenticated on failure (Implements: REM-01).
func (s *TokenStore) AuthenticateRequest(r *http.Request) (Principal, error) {
	if r == nil {
		return Principal{}, fmt.Errorf("%w: nil request", ErrUnauthenticated)
	}
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) < len("Bearer ") || !strings.EqualFold(authz[:len("Bearer ")], "Bearer ") {
		return Principal{}, fmt.Errorf("%w: bearer token required", ErrUnauthenticated)
	}
	return s.AuthenticateToken(authz[len("Bearer "):])
}

// Authorize verifies that p holds the required scope for procedure (Implements: REM-01).
func (s *TokenStore) Authorize(p Principal, procedure string) error {
	need, ok := RequiredScope(procedure)
	if !ok {
		return fmt.Errorf("%w: procedure %q is not exposed to remote clients", ErrForbidden, procedure)
	}
	if !p.Allows(need) {
		return fmt.Errorf("%w: scope %q required for %s", ErrForbidden, need, procedure)
	}
	return nil
}

func (s *TokenStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *TokenStore) expiry(ttl time.Duration) time.Time {
	if ttl <= 0 {
		return time.Time{}
	}
	return s.clock().Add(ttl)
}

func (s *TokenStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	list := make([]TokenRecord, 0, len(s.records))
	for _, r := range s.records {
		list = append(list, r)
	}
	slices.SortFunc(list, func(a, b TokenRecord) int { return strings.Compare(a.ID, b.ID) })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("encode remote token store: %w", err)
	}
	return atomicfile.Write(s.path, data, 0o600)
}

func normalizeScopes(in []Scope) ([]Scope, error) {
	if len(in) == 0 {
		return nil, fmt.Errorf("%w: at least one scope is required", ErrInvalidScope)
	}
	seen := map[Scope]bool{}
	out := make([]Scope, 0, len(in))
	for _, raw := range in {
		s, err := ParseScope(string(raw))
		if err != nil {
			return nil, err
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out, nil
}

type principalContextKey struct{}

// WithPrincipal attaches an authenticated remote Principal to ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext retrieves the remote Principal from ctx, if present.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}

// GuardOptions configures GuardMiddleware (Implements: REM-01).
type GuardOptions struct {
	// AllowDecisionAlways permits DECISION_ALWAYS globally when true; defaults
	// to false (fail-closed per REM-01).
	AllowDecisionAlways bool
	// WrapContext optionally transforms the request context after authentication
	// (e.g., attaching server-side caller & remote policy markers).
	WrapContext func(ctx context.Context, p Principal) context.Context
}

// GuardMiddleware enforces REM-01 on HTTP/Connect handlers:
//   - Rejects unauthenticated requests with 401.
//   - Rejects insufficient scopes or unexposed procedures with 403.
//   - Rejects DECISION_ALWAYS on Approve requests by default with 403.
func GuardMiddleware(store *TokenStore, opts GuardOptions) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if store == nil {
				writeJSONError(w, http.StatusUnauthorized, "unauthenticated", "remote token store not configured")
				return
			}
			p, err := store.AuthenticateRequest(r)
			if err != nil {
				writeJSONError(w, http.StatusUnauthorized, "unauthenticated", err.Error())
				return
			}
			if err := store.Authorize(p, r.URL.Path); err != nil {
				writeJSONError(w, http.StatusForbidden, "forbidden", err.Error())
				return
			}
			allowAlways := opts.AllowDecisionAlways || p.AllowDecisionAlways
			if isApprovePath(r.URL.Path) && !allowAlways {
				if err := rejectDecisionAlwaysInBody(r); err != nil {
					writeJSONError(w, http.StatusForbidden, "decision_always_forbidden", err.Error())
					return
				}
			}
			ctx := WithPrincipal(r.Context(), p)
			if opts.WrapContext != nil {
				ctx = opts.WrapContext(ctx, p)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func isApprovePath(path string) bool {
	return path == "/blitz.v1.SessionService/Approve" || path == "/remote/v1/approve"
}

// rejectDecisionAlwaysInBody inspects JSON or binary protobuf Approve payloads
// and restores r.Body so downstream Connect/HTTP handlers read it untouched
// (Implements: REM-01).
func rejectDecisionAlwaysInBody(r *http.Request) error {
	if r.Body == nil {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxApproveInspectBytes+1))
	_ = r.Body.Close()
	if err != nil {
		return fmt.Errorf("read approval body: %w", err)
	}
	if len(body) > maxApproveInspectBytes {
		return fmt.Errorf("%w: approval request body too large", ErrForbidden)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "proto") {
		var req pb.ApproveRequest
		if err := proto.Unmarshal(body, &req); err == nil {
			if req.Decision == pb.Decision_DECISION_ALWAYS {
				return ErrDecisionAlwaysForbidden
			}
		}
		return nil
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	raw, ok := payload["decision"]
	if !ok {
		return nil
	}
	switch v := raw.(type) {
	case string:
		if strings.EqualFold(v, "DECISION_ALWAYS") || strings.EqualFold(v, "always") {
			return ErrDecisionAlwaysForbidden
		}
	case float64:
		if pb.Decision(int32(v)) == pb.Decision_DECISION_ALWAYS {
			return ErrDecisionAlwaysForbidden
		}
	}
	return nil
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":    code,
		"message": msg,
	})
}
