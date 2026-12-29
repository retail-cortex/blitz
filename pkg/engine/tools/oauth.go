// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/redact"
)

// OAuthTokenResolver resolves fresh short-lived OAuth 2.0 access tokens for
// declared plugin providers (satisfied by *oauth.Manager; Implements: OAUTH-11).
type OAuthTokenResolver interface {
	GetAccessToken(ctx context.Context, providerID string, requiredScopes []string) (oauth.Token, error)
}

// OAuthBroker issues and revokes scoped loopback token leases for sandboxed
// plugins (satisfied by *oauth.TokenBroker; Implements: OAUTH-11, OAUTH-12).
type OAuthBroker interface {
	IssueLease(pluginName string, providers map[string][]string) (oauth.Lease, error)
	RevokeLease(id string)
}

// oauthTokenEnvEntry is the per-provider JSON object serialized into
// BLITZ_OAUTH_TOKENS (matching pkg/oauth TokenBroker's payload shape;
// Implements: OAUTH-11, OAUTH-12).
type oauthTokenEnvEntry struct {
	Provider    string     `json:"provider"`
	AccessToken string     `json:"access_token"`
	TokenType   string     `json:"token_type"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Scopes      []string   `json:"scopes,omitempty"`
}

var oauthHeaderPlaceholderRE = regexp.MustCompile(`\{oauth:([^}]*)\}`)

// resolveOAuthTokensJSON resolves fresh access tokens for providers, registers
// every minted access token with pkg/redact.Remember (OAUTH-12), and encodes
// the map as a JSON object for BLITZ_OAUTH_TOKENS (OAUTH-11).
//
// Required providers fail with the underlying typed oauth error
// (oauth.ErrNotConnected, oauth.ErrReauthRequired, oauth.ErrInsufficientScopes).
// Optional providers that are unconnected or unavailable are omitted without
// failing execution.
// Implements: OAUTH-11, OAUTH-12
func resolveOAuthTokensJSON(
	ctx context.Context,
	resolver OAuthTokenResolver,
	owner string,
	providers []string,
	scopes map[string][]string,
	required map[string]bool,
) (string, map[string][]string, error) {
	if len(providers) == 0 {
		return "", nil, nil
	}
	entries := make(map[string]oauthTokenEnvEntry, len(providers))
	leaseProviders := make(map[string][]string, len(providers))
	for _, id := range providers {
		reqScopes := slices.Clone(scopes[id])
		leaseProviders[id] = reqScopes
		entry, ok, err := resolveSingleOAuthToken(ctx, resolver, owner, id, reqScopes, required[id])
		if err != nil {
			return "", nil, err
		}
		if ok {
			entries[id] = entry
		}
	}
	if len(entries) == 0 {
		return "", leaseProviders, nil
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return "", nil, fmt.Errorf("%s: encoding %s: %w", owner, plugins.OAuthTokensEnvVar, err)
	}
	return string(raw), leaseProviders, nil
}

func resolveSingleOAuthToken(
	ctx context.Context,
	resolver OAuthTokenResolver,
	owner, id string,
	reqScopes []string,
	isRequired bool,
) (oauthTokenEnvEntry, bool, error) {
	if resolver == nil {
		if isRequired {
			return oauthTokenEnvEntry{}, false, fmt.Errorf("%s requires OAuth provider %q: %w", owner, id, oauth.ErrNotConnected)
		}
		return oauthTokenEnvEntry{}, false, nil
	}
	tok, err := resolver.GetAccessToken(ctx, id, reqScopes)
	if err != nil {
		if isRequired {
			return oauthTokenEnvEntry{}, false, fmt.Errorf("%s OAuth provider %q: %w", owner, id, err)
		}
		if !errors.Is(err, oauth.ErrNotConnected) && !errors.Is(err, oauth.ErrReauthRequired) && !errors.Is(err, oauth.ErrInsufficientScopes) {
			slog.WarnContext(ctx, "optional plugin OAuth token resolution failed", "owner", owner, "provider", id, "error", err)
		}
		return oauthTokenEnvEntry{}, false, nil
	}
	redact.Remember(tok.AccessToken)
	entry := oauthTokenEnvEntry{
		Provider:    cmp.Or(tok.Provider, id),
		AccessToken: tok.AccessToken,
		TokenType:   cmp.Or(tok.TokenType, "Bearer"),
		Scopes:      slices.Clone(tok.Scopes),
	}
	if !tok.ExpiresAt.IsZero() {
		exp := tok.ExpiresAt.UTC()
		entry.ExpiresAt = &exp
	}
	return entry, true, nil
}

// requiredMapForProviders returns configured when non-nil; otherwise marks
// every provider in providers as required by default.
func requiredMapForProviders(providers []string, configured map[string]bool) map[string]bool {
	if configured != nil {
		return configured
	}
	out := make(map[string]bool, len(providers))
	for _, id := range providers {
		out[id] = true
	}
	return out
}

func cloneScopesMap(src map[string][]string) map[string][]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string][]string, len(src))
	for k, v := range src {
		dst[k] = slices.Clone(v)
	}
	return dst
}

// hasOAuthHeaderPlaceholders reports whether any header value contains an
// {oauth:<provider>} placeholder.
func hasOAuthHeaderPlaceholders(headers map[string]string) bool {
	for _, v := range headers {
		if oauthHeaderPlaceholderRE.MatchString(v) {
			return true
		}
	}
	return false
}

// expandOAuthHeaderValue replaces every {oauth:<provider>} placeholder in value
// with a fresh access token resolved via resolver, enforcing that <provider> is
// in allowed and registering each token with pkg/redact.Remember.
// Implements: OAUTH-11, OAUTH-12
func expandOAuthHeaderValue(
	ctx context.Context,
	resolver OAuthTokenResolver,
	owner string,
	allowed []string,
	scopes map[string][]string,
	cache map[string]string,
	value string,
) (string, error) {
	if !oauthHeaderPlaceholderRE.MatchString(value) {
		return value, nil
	}
	var resolveErr error
	expanded := oauthHeaderPlaceholderRE.ReplaceAllStringFunc(value, func(match string) string {
		if resolveErr != nil {
			return match
		}
		sub := oauthHeaderPlaceholderRE.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		id := sub[1]
		if !slices.Contains(allowed, id) {
			resolveErr = fmt.Errorf("%s: header references undeclared OAuth provider %q", owner, id)
			return match
		}
		if tok, ok := cache[id]; ok {
			return tok
		}
		if resolver == nil {
			resolveErr = fmt.Errorf("%s requires OAuth provider %q: %w", owner, id, oauth.ErrNotConnected)
			return match
		}
		tok, err := resolver.GetAccessToken(ctx, id, scopes[id])
		if err != nil {
			resolveErr = fmt.Errorf("%s OAuth provider %q: %w", owner, id, err)
			return match
		}
		redact.Remember(tok.AccessToken)
		cache[id] = tok.AccessToken
		return tok.AccessToken
	})
	if resolveErr != nil {
		return "", resolveErr
	}
	return expanded, nil
}

// parseOrigin extracts the normalized scheme and host from rawURL for strict
// credential origin matching (Implements: OAUTH-12, SEC-02).
func parseOrigin(rawURL string) (scheme, host string) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", ""
	}
	return strings.ToLower(u.Scheme), u.Host
}

// sameOrigin reports whether u matches targetScheme and targetHost
// (case-insensitively). Empty targets fail closed (Implements: OAUTH-12, SEC-02).
func sameOrigin(u *url.URL, targetScheme, targetHost string) bool {
	if u == nil || targetScheme == "" || targetHost == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, targetScheme) && strings.EqualFold(u.Host, targetHost)
}

// strictOriginRedirect blocks HTTPS-to-HTTP downgrades and cross-origin
// redirects so OAuth bearer tokens and static secret headers cannot leak to
// third-party hosts (Implements: OAUTH-12, SEC-02).
func strictOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) == 0 || via[0] == nil || via[0].URL == nil || req == nil || req.URL == nil {
		return nil
	}
	orig := via[0].URL
	prev := via[len(via)-1].URL
	if strings.EqualFold(prev.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
		return fmt.Errorf("refusing HTTPS to HTTP redirect downgrade from %s to %s", prev.Host, req.URL.Host)
	}
	if !strings.EqualFold(orig.Scheme, req.URL.Scheme) || !strings.EqualFold(orig.Host, req.URL.Host) {
		return fmt.Errorf("refusing cross-origin redirect from %s://%s to %s://%s", orig.Scheme, orig.Host, req.URL.Scheme, req.URL.Host)
	}
	return nil
}

// oauthHeaderTransport resolves {oauth:<provider>} header placeholders on every
// outbound HTTP request using a live OAuthTokenResolver, strictly confined to
// the configured target origin and live plugin trust (Implements: OAUTH-11, OAUTH-12, PLG-52, SEC-01, SEC-02).
type oauthHeaderTransport struct {
	headers       map[string]string
	allowed       []string
	scopes        map[string][]string
	server        string
	plugin        string
	targetScheme  string
	targetHost    string
	resolver      func() OAuthTokenResolver
	pluginTrusted func(string) bool
	base          http.RoundTripper
}

func (t *oauthHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if !sameOrigin(req.URL, t.targetScheme, t.targetHost) || t.plugin == "" {
		return t.base.RoundTrip(req)
	}
	if t.pluginTrusted != nil && !t.pluginTrusted(t.plugin) {
		return nil, fmt.Errorf("mcp server %q: plugin %q is not trusted", t.server, t.plugin)
	}
	var res OAuthTokenResolver
	if t.resolver != nil {
		res = t.resolver()
	}
	cache := make(map[string]string)
	owner := fmt.Sprintf("mcp server %q", t.server)
	for _, k := range slices.Sorted(maps.Keys(t.headers)) {
		expanded, err := expandOAuthHeaderValue(req.Context(), res, owner, t.allowed, t.scopes, cache, t.headers[k])
		if err != nil {
			return nil, err
		}
		req.Header.Set(k, expanded)
	}
	return t.base.RoundTrip(req)
}

// pluginCLIOAuthSpec collects the OAuth providers, required scopes, and
// required flags for a plugin micro-CLI command (Implements: OAUTH-09, OAUTH-11).
func pluginCLIOAuthSpec(plug *plugins.Plugin, cmd plugins.CLICommand) (providers []string, scopes map[string][]string, required map[string]bool) {
	if len(cmd.OAuth) == 0 {
		return nil, nil, nil
	}
	declared := plug.OAuthByProvider()
	providers = slices.Clone(cmd.OAuth)
	scopes = make(map[string][]string, len(providers))
	required = make(map[string]bool, len(providers))
	for _, id := range providers {
		if req, ok := declared[id]; ok {
			scopes[id] = slices.Clone(req.Scopes)
			required[id] = req.Required
		} else {
			required[id] = true
		}
	}
	return providers, scopes, required
}
