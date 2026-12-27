// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/retail-cortex/blitz/pkg/secrets"
)

const (
	defaultStateTTL      = 5 * time.Minute
	defaultRefreshBuffer = 60 * time.Second
	defaultHTTPTimeout   = 30 * time.Second
)

type cachedToken struct {
	accessToken string
	tokenType   string
	expiresAt   time.Time
	scopes      []string
	account     string
	updatedAt   time.Time
}

// ManagerOption configures a Manager instance.
type ManagerOption func(*Manager)

// WithStore sets the secrets.Store used to persist compact OAuth records.
func WithStore(store secrets.Store) ManagerOption {
	return func(m *Manager) { m.store = store }
}

// WithHTTPClient sets the *http.Client used for token exchange, refresh,
// userinfo, and revocation requests.
func WithHTTPClient(client *http.Client) ManagerOption {
	return func(m *Manager) { m.httpClient = client }
}

// WithClock overrides the time source for deterministic expiry and state TTL tests.
func WithClock(clock func() time.Time) ManagerOption {
	return func(m *Manager) { m.clock = clock }
}

// WithConfigLoader provides the current global config.OAuthConfig snapshot.
func WithConfigLoader(loader func() config.OAuthConfig) ManagerOption {
	return func(m *Manager) { m.configLoader = loader }
}

// WithAllowLoopbackHTTP permits http://127.0.0.1 provider endpoints in tests
// (Implements: OAUTH-03).
func WithAllowLoopbackHTTP(allow bool) ManagerOption {
	return func(m *Manager) { m.allowLoopbackHTTP = allow }
}

// Manager coordinates OAuth 2.0 PKCE S256 handshakes, compact keychain storage,
// volatile memory access-token caching, and per-provider coalesced refreshes
// (Implements: OAUTH-05, OAUTH-06, OAUTH-07, OAUTH-08, OAUTH-12).
type Manager struct {
	store             secrets.Store
	httpClient        *http.Client
	clock             func() time.Time
	configLoader      func() config.OAuthConfig
	allowLoopbackHTTP bool
	stateTTL          time.Duration
	refreshBuffer     time.Duration

	mu           sync.Mutex
	cached       map[string]cachedToken
	needsReauth  map[string]bool
	providerSems map[string]chan struct{}
}

// NewManager constructs a Manager with safe defaults and optional injected seams.
func NewManager(opts ...ManagerOption) *Manager {
	m := &Manager{
		httpClient:    &http.Client{Timeout: defaultHTTPTimeout},
		clock:         time.Now,
		configLoader:  func() config.OAuthConfig { return config.OAuthConfig{} },
		stateTTL:      defaultStateTTL,
		refreshBuffer: defaultRefreshBuffer,
		cached:        make(map[string]cachedToken),
		needsReauth:   make(map[string]bool),
		providerSems:  make(map[string]chan struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.httpClient == nil {
		m.httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	if m.clock == nil {
		m.clock = time.Now
	}
	if m.configLoader == nil {
		m.configLoader = func() config.OAuthConfig { return config.OAuthConfig{} }
	}
	return m
}

func (m *Manager) now() time.Time { return m.clock() }

func (m *Manager) resolveOpts() []ResolveOption {
	if m.allowLoopbackHTTP {
		return []ResolveOption{AllowLoopbackHTTP()}
	}
	return nil
}

func (m *Manager) resolveProvider(providerID string) (ProviderSpec, error) {
	return ResolveProvider(m.configLoader(), providerID, m.resolveOpts()...)
}

func (m *Manager) acquireProvider(ctx context.Context, providerID string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	sem, ok := m.providerSems[providerID]
	if !ok {
		sem = make(chan struct{}, 1)
		m.providerSems[providerID] = sem
	}
	m.mu.Unlock()

	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Connect runs an interactive OAuth 2.0 PKCE S256 loopback authorization flow
// for providerID, persisting compact credentials in secrets.Store and caching
// the short-lived access token in memory (Implements: OAUTH-05, OAUTH-06,
// OAUTH-07, OAUTH-12).
func (m *Manager) Connect(
	ctx context.Context,
	providerID string,
	extraScopes []string,
	show func(authURL string),
	pasted <-chan string,
) (Status, error) {
	// Bound abandoned interactive flows by the handshake state TTL (OAUTH-05, OAUTH-06).
	ctx, cancel := context.WithTimeout(ctx, m.stateTTL)
	defer cancel()

	spec, err := m.resolveProvider(providerID)
	if err != nil {
		return Status{}, err
	}
	if spec.ClientID == "" {
		return Status{}, fmt.Errorf("%w: provider %q requires a client_id", ErrInvalidConfig, providerID)
	}

	requestedScopes := mergeScopes(spec.Scopes, extraScopes)
	sess, err := m.startCallbackSession(spec)
	if err != nil {
		return Status{}, err
	}
	defer sess.stop()

	authURL, err := buildAuthURL(spec, sess.redirectURI, sess.state, sess.verifier, requestedScopes)
	if err != nil {
		return Status{}, err
	}
	if show != nil {
		show(authURL)
	}

	q, err := waitForOAuthCallback(ctx, sess.hs, m.now, sess.cbCh, pasted)
	sess.stop()
	if err != nil {
		return Status{}, err
	}
	code, err := extractAuthCode(providerID, q)
	if err != nil {
		return Status{}, err
	}
	tokResp, err := m.exchangeCode(ctx, spec, code, sess.redirectURI, sess.verifier)
	if err != nil {
		return Status{}, err
	}
	return m.persistConnectResult(ctx, spec, requestedScopes, tokResp)
}

func extractAuthCode(providerID string, q url.Values) (string, error) {
	if authErr := q.Get("error"); authErr != "" {
		return "", fmt.Errorf("provider %q refused authorization: %s %s", providerID, authErr, strings.TrimSpace(q.Get("error_description")))
	}
	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		return "", fmt.Errorf("provider %q callback missing authorization code", providerID)
	}
	return code, nil
}

func (m *Manager) persistConnectResult(ctx context.Context, spec ProviderSpec, requestedScopes []string, tokResp tokenResponse) (Status, error) {
	redact.Remember(tokResp.AccessToken, tokResp.RefreshToken)
	account := cmp.Or(fetchAccountLabel(ctx, m.httpClient, spec, tokResp.AccessToken), tokResp.AccountHint)
	grantedScopes := tokResp.Scopes
	if len(grantedScopes) == 0 {
		grantedScopes = requestedScopes
	}
	now := m.now().UTC()
	expiresAt := computeExpiresAt(now, tokResp.ExpiresIn)

	rec := storedRecord{
		RefreshToken: tokResp.RefreshToken,
		Account:      account,
		Scopes:       slices.Clone(grantedScopes),
		UpdatedAt:    now,
	}
	// Only persist non-expiring access tokens (e.g. classic GitHub OAuth Apps)
	// when no refresh token or expiry is issued (Implements: OAUTH-07).
	if tokResp.RefreshToken == "" && expiresAt.IsZero() {
		rec.StaticAccessToken = tokResp.AccessToken
	}

	release, err := m.acquireProvider(ctx, spec.ID)
	if err != nil {
		return Status{}, err
	}
	defer release()

	// Avoid persisting empty token records when an expiring access token is
	// issued without a refresh token (Implements: OAUTH-07).
	if rec.RefreshToken != "" || rec.StaticAccessToken != "" {
		if err := saveRecord(m.store, spec.ID, rec); err != nil {
			return Status{}, err
		}
	} else {
		_ = deleteRecord(m.store, spec.ID)
	}

	m.mu.Lock()
	m.cached[spec.ID] = cachedToken{
		accessToken: tokResp.AccessToken,
		tokenType:   tokResp.TokenType,
		expiresAt:   expiresAt,
		scopes:      slices.Clone(grantedScopes),
		account:     account,
		updatedAt:   now,
	}
	delete(m.needsReauth, spec.ID)
	m.mu.Unlock()

	return m.Status(spec.ID)
}

func (m *Manager) exchangeCode(ctx context.Context, spec ProviderSpec, code, redirectURI, verifier string) (tokenResponse, error) {
	form := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {redirectURI},
		"client_id":    {spec.ClientID},
	}
	if spec.ClientSecret != "" {
		form.Set("client_secret", spec.ClientSecret)
	}
	if spec.PKCE {
		form.Set("code_verifier", verifier)
	}
	return postTokenForm(ctx, m.httpClient, spec, form)
}

// GetAccessToken returns a valid access token for providerID that satisfies
// requiredScopes, refreshing proactively within 60s of expiration and
// coalescing concurrent refresh attempts per provider (Implements: OAUTH-07,
// OAUTH-08, OAUTH-12).
func (m *Manager) GetAccessToken(ctx context.Context, providerID string, requiredScopes []string) (Token, error) {
	spec, err := m.resolveProvider(providerID)
	if err != nil {
		return Token{}, err
	}
	reqScopes := normalizeScopes(requiredScopes)

	if tok, ok, scopeErr := m.tryCachedToken(providerID, reqScopes); scopeErr != nil {
		return Token{}, scopeErr
	} else if ok {
		return tok, nil
	}

	release, err := m.acquireProvider(ctx, providerID)
	if err != nil {
		return Token{}, err
	}
	defer release()

	// Double-check cache after acquiring per-provider semaphore so coalesced
	// callers reuse the freshly refreshed token without another HTTP request
	// (Implements: OAUTH-08).
	if tok, ok, scopeErr := m.tryCachedToken(providerID, reqScopes); scopeErr != nil {
		return Token{}, scopeErr
	} else if ok {
		return tok, nil
	}

	return m.loadOrRefreshTokenLocked(ctx, spec, reqScopes)
}

func (m *Manager) tryCachedToken(providerID string, reqScopes []string) (Token, bool, error) {
	m.mu.Lock()
	cached, ok := m.cached[providerID]
	m.mu.Unlock()
	if !ok || cached.accessToken == "" {
		return Token{}, false, nil
	}
	if !cached.expiresAt.IsZero() && !m.now().Add(m.refreshBuffer).Before(cached.expiresAt) {
		return Token{}, false, nil
	}
	if missing := missingScopes(cached.scopes, reqScopes); len(missing) > 0 {
		return Token{}, false, &InsufficientScopesError{Provider: providerID, Missing: missing}
	}
	redact.Remember(cached.accessToken)
	return Token{
		Provider:    providerID,
		AccessToken: cached.accessToken,
		TokenType:   cmp.Or(cached.tokenType, "Bearer"),
		ExpiresAt:   cached.expiresAt,
		Scopes:      slices.Clone(cached.scopes),
	}, true, nil
}

func (m *Manager) loadOrRefreshTokenLocked(ctx context.Context, spec ProviderSpec, reqScopes []string) (Token, error) {
	rec, found, err := loadRecord(m.store, spec.ID)
	if err != nil {
		return Token{}, err
	}
	if !found {
		if m.isNeedsReauth(spec.ID) {
			return Token{}, fmt.Errorf("%w: %s", ErrReauthRequired, spec.ID)
		}
		return Token{}, fmt.Errorf("%w: %s", ErrNotConnected, spec.ID)
	}
	if rec.RefreshToken != "" {
		redact.Remember(rec.RefreshToken)
	}
	if missing := missingScopes(rec.Scopes, reqScopes); len(missing) > 0 {
		return Token{}, &InsufficientScopesError{Provider: spec.ID, Missing: missing}
	}
	if rec.RefreshToken == "" {
		return m.useStaticOrPurgeLocked(spec.ID, rec)
	}
	return m.refreshWithGrantLocked(ctx, spec, rec, reqScopes)
}

func (m *Manager) useStaticOrPurgeLocked(providerID string, rec storedRecord) (Token, error) {
	if rec.StaticAccessToken == "" {
		m.purgeRevoked(providerID)
		return Token{}, fmt.Errorf("%w: %s token expired with no refresh token", ErrReauthRequired, providerID)
	}
	redact.Remember(rec.StaticAccessToken)
	m.mu.Lock()
	m.cached[providerID] = cachedToken{
		accessToken: rec.StaticAccessToken,
		tokenType:   "Bearer",
		scopes:      slices.Clone(rec.Scopes),
	}
	delete(m.needsReauth, providerID)
	m.mu.Unlock()
	return Token{
		Provider:    providerID,
		AccessToken: rec.StaticAccessToken,
		TokenType:   "Bearer",
		Scopes:      slices.Clone(rec.Scopes),
	}, nil
}

func (m *Manager) refreshWithGrantLocked(ctx context.Context, spec ProviderSpec, rec storedRecord, reqScopes []string) (Token, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rec.RefreshToken},
		"client_id":     {spec.ClientID},
	}
	if spec.ClientSecret != "" {
		form.Set("client_secret", spec.ClientSecret)
	}
	tokResp, err := postTokenForm(ctx, m.httpClient, spec, form)
	if err != nil {
		var oerr *oauthError
		if errors.As(err, &oerr) && oerr.isRevoked() {
			m.purgeRevoked(spec.ID)
			return Token{}, fmt.Errorf("%w: %s (%s)", ErrReauthRequired, spec.ID, oerr.Error())
		}
		return Token{}, fmt.Errorf("refreshing oauth token for %q: %w", spec.ID, err)
	}

	redact.Remember(tokResp.AccessToken, tokResp.RefreshToken)
	now := m.now().UTC()
	expiresAt := computeExpiresAt(now, tokResp.ExpiresIn)

	effectiveScopes := rec.Scopes
	if len(tokResp.Scopes) > 0 {
		effectiveScopes = tokResp.Scopes
	}

	// Rotate persisted refresh token if the provider issued a replacement
	// (Implements: OAUTH-08).
	if (tokResp.RefreshToken != "" && tokResp.RefreshToken != rec.RefreshToken) || !slices.Equal(effectiveScopes, rec.Scopes) {
		if tokResp.RefreshToken != "" {
			rec.RefreshToken = tokResp.RefreshToken
		}
		rec.Scopes = slices.Clone(effectiveScopes)
		rec.UpdatedAt = now
		if err := saveRecord(m.store, spec.ID, rec); err != nil {
			return Token{}, err
		}
	}

	m.mu.Lock()
	m.cached[spec.ID] = cachedToken{
		accessToken: tokResp.AccessToken,
		tokenType:   tokResp.TokenType,
		expiresAt:   expiresAt,
		scopes:      slices.Clone(effectiveScopes),
	}
	delete(m.needsReauth, spec.ID)
	m.mu.Unlock()

	if missing := missingScopes(effectiveScopes, reqScopes); len(missing) > 0 {
		return Token{}, &InsufficientScopesError{Provider: spec.ID, Missing: missing}
	}
	return Token{
		Provider:    spec.ID,
		AccessToken: tokResp.AccessToken,
		TokenType:   tokResp.TokenType,
		ExpiresAt:   expiresAt,
		Scopes:      slices.Clone(effectiveScopes),
	}, nil
}

func (m *Manager) purgeRevoked(providerID string) {
	_ = deleteRecord(m.store, providerID)
	m.mu.Lock()
	delete(m.cached, providerID)
	m.needsReauth[providerID] = true
	m.mu.Unlock()
}

func (m *Manager) isNeedsReauth(providerID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.needsReauth[providerID]
}

// ValidateProviderConfig validates id and cfg against this manager's resolution
// options (enforcing HTTPS endpoints unless loopback HTTP is explicitly enabled
// in tests; Implements: OAUTH-03, OAUTH-13).
func (m *Manager) ValidateProviderConfig(id string, cfg config.OAuthProviderConfig) error {
	_, err := ResolveProvider(config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{id: cfg},
	}, id, m.resolveOpts()...)
	return err
}

// Status returns the current configuration and connection status for providerID.
func (m *Manager) Status(providerID string) (Status, error) {
	spec, err := m.resolveProvider(providerID)
	if err != nil {
		return Status{}, err
	}
	return m.statusForSpec(spec), nil
}

// ListStatuses returns the current statuses for all valid built-in presets and
// configured custom providers in deterministic order.
func (m *Manager) ListStatuses() []Status {
	specs := ResolveProviders(m.configLoader(), m.resolveOpts()...)
	out := make([]Status, 0, len(specs))
	for _, spec := range specs {
		out = append(out, m.statusForSpec(spec))
	}
	return out
}

func (m *Manager) statusForSpec(spec ProviderSpec) Status {
	st := Status{
		Provider:        spec.ID,
		DisplayName:     spec.DisplayName,
		Preset:          spec.Preset,
		BuiltIn:         spec.BuiltIn,
		Configured:      spec.ClientID != "",
		AuthURL:         spec.AuthURL,
		TokenURL:        spec.TokenURL,
		RevokeURL:       spec.RevokeURL,
		UserInfoURL:     spec.UserInfoURL,
		RedirectPort:    spec.RedirectPort,
		PKCE:            spec.PKCE,
		HasClientSecret: spec.ClientSecret != "",
		DefaultScopes:   slices.Clone(spec.Scopes),
		ExtraAuthParams: maps.Clone(spec.ExtraAuthParams),
	}
	if m.store != nil {
		st.StoreKind = m.store.Kind()
	}

	rec, found, err := loadRecord(m.store, spec.ID)
	if err == nil && found {
		if rec.RefreshToken == "" && rec.StaticAccessToken == "" {
			st.Connected = false
			st.NeedsReauth = true
			st.Account = rec.Account
			st.Scopes = slices.Clone(rec.Scopes)
			st.UpdatedAt = rec.UpdatedAt
			return st
		}
		st.Connected = true
		st.Account = rec.Account
		st.Scopes = slices.Clone(rec.Scopes)
		st.UpdatedAt = rec.UpdatedAt
		return st
	}

	m.mu.Lock()
	cached, hasCached := m.cached[spec.ID]
	reauth := m.needsReauth[spec.ID]
	m.mu.Unlock()

	if hasCached && cached.accessToken != "" && (cached.expiresAt.IsZero() || m.now().Before(cached.expiresAt)) {
		st.Connected = true
		st.Account = cached.account
		st.Scopes = slices.Clone(cached.scopes)
		st.UpdatedAt = cached.updatedAt
		return st
	}
	st.NeedsReauth = reauth
	return st
}

// Disconnect performs best-effort remote token revocation (when RevokeURL is
// configured), wipes volatile memory caches, and deletes the keychain record.
func (m *Manager) Disconnect(ctx context.Context, providerID string) error {
	spec, err := m.resolveProvider(providerID)
	if err != nil {
		return err
	}
	release, err := m.acquireProvider(ctx, providerID)
	if err != nil {
		return err
	}
	defer release()

	var tokenToRevoke string
	if rec, found, recErr := loadRecord(m.store, providerID); recErr == nil && found {
		if rec.RefreshToken != "" {
			redact.Remember(rec.RefreshToken)
		}
		tokenToRevoke = cmp.Or(rec.RefreshToken, rec.StaticAccessToken)
	}
	m.mu.Lock()
	if tokenToRevoke == "" {
		tokenToRevoke = m.cached[providerID].accessToken
	}
	delete(m.cached, providerID)
	delete(m.needsReauth, providerID)
	m.mu.Unlock()

	if spec.RevokeURL != "" && tokenToRevoke != "" {
		revokeRemoteToken(ctx, m.httpClient, spec, tokenToRevoke)
	}
	return deleteRecord(m.store, providerID)
}

func missingScopes(granted, required []string) []string {
	var missing []string
	for _, s := range required {
		if !slices.Contains(granted, s) {
			missing = append(missing, s)
		}
	}
	return missing
}
