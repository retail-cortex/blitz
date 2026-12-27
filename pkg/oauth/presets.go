// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/retail-cortex/blitz/pkg/config"
)

// ErrUnknownProvider indicates no built-in or configured OAuth provider matches
// the requested provider ID.
var ErrUnknownProvider = errors.New("unknown oauth provider")

// ErrInvalidConfig indicates an OAuth provider configuration failed validation
// (invalid ID, non-HTTPS endpoint, invalid redirect port, or missing client_id).
var ErrInvalidConfig = errors.New("invalid oauth provider configuration")

// ProviderSpec is the resolved, validated specification for an OAuth 2.0
// provider after merging built-in presets, build-time default credentials,
// and global user configuration (Implements: OAUTH-01, OAUTH-02).
type ProviderSpec struct {
	ID              string
	DisplayName     string
	Preset          string
	BuiltIn         bool
	AuthURL         string
	TokenURL        string
	RevokeURL       string
	UserInfoURL     string
	ClientID        string
	ClientSecret    string
	Scopes          []string
	PKCE            bool
	RedirectPort    int
	ExtraAuthParams map[string]string
	AcceptJSON      bool
	NonExpiring     bool
	SlackV2         bool
}

// ResolveOption configures provider resolution and validation behavior.
type ResolveOption func(*resolveOptions)

type resolveOptions struct {
	allowLoopbackHTTP bool
}

// AllowLoopbackHTTP permits http://127.0.0.1 endpoints during resolution and
// validation. Intended exclusively for hermetic unit tests (Implements: OAUTH-03).
func AllowLoopbackHTTP() ResolveOption {
	return func(o *resolveOptions) {
		o.allowLoopbackHTTP = true
	}
}

func applyResolveOptions(opts []ResolveOption) resolveOptions {
	var o resolveOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	return o
}

// builtinPresetOrder defines deterministic display ordering for built-in presets.
var builtinPresetOrder = []string{"google", "github", "microsoft", "slack"}

// BuiltinPresets returns fresh copies of the built-in OAuth 2.0 provider
// presets populated with any build-time default client credentials
// (Implements: OAUTH-01, OAUTH-02).
func BuiltinPresets() []ProviderSpec {
	out := make([]ProviderSpec, 0, len(builtinPresetOrder))
	for _, id := range builtinPresetOrder {
		if spec, ok := builtinPreset(id); ok {
			out = append(out, spec)
		}
	}
	return out
}

func builtinPreset(id string) (ProviderSpec, bool) {
	cid, csec := defaultCredentials(id)
	switch id {
	case "google":
		return ProviderSpec{
			ID:           "google",
			DisplayName:  "Google",
			Preset:       "google",
			BuiltIn:      true,
			AuthURL:      "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:     "https://oauth2.googleapis.com/token",
			RevokeURL:    "https://oauth2.googleapis.com/revoke",
			UserInfoURL:  "https://www.googleapis.com/oauth2/v2/userinfo",
			ClientID:     cid,
			ClientSecret: csec,
			Scopes: []string{
				"https://www.googleapis.com/auth/gmail.readonly",
				"https://www.googleapis.com/auth/userinfo.email",
			},
			PKCE: true,
			ExtraAuthParams: map[string]string{
				"access_type": "offline",
				"prompt":      "consent",
			},
		}, true
	case "github":
		return ProviderSpec{
			ID:           "github",
			DisplayName:  "GitHub",
			Preset:       "github",
			BuiltIn:      true,
			AuthURL:      "https://github.com/login/oauth/authorize",
			TokenURL:     "https://github.com/login/oauth/access_token",
			UserInfoURL:  "https://api.github.com/user",
			ClientID:     cid,
			ClientSecret: csec,
			Scopes:       []string{"read:user", "repo"},
			PKCE:         true,
			AcceptJSON:   true,
			NonExpiring:  true,
		}, true
	case "microsoft":
		return ProviderSpec{
			ID:           "microsoft",
			DisplayName:  "Microsoft",
			Preset:       "microsoft",
			BuiltIn:      true,
			AuthURL:      "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
			TokenURL:     "https://login.microsoftonline.com/common/oauth2/v2.0/token",
			UserInfoURL:  "https://graph.microsoft.com/v1.0/me",
			ClientID:     cid,
			ClientSecret: csec,
			Scopes:       []string{"offline_access", "User.Read", "Mail.Read"},
			PKCE:         true,
		}, true
	case "slack":
		return ProviderSpec{
			ID:           "slack",
			DisplayName:  "Slack",
			Preset:       "slack",
			BuiltIn:      true,
			AuthURL:      "https://slack.com/oauth/v2/authorize",
			TokenURL:     "https://slack.com/api/oauth.v2.access",
			RevokeURL:    "https://slack.com/api/auth.revoke",
			UserInfoURL:  "https://slack.com/api/auth.test",
			ClientID:     cid,
			ClientSecret: csec,
			Scopes:       []string{"users:read", "channels:read", "chat:write"},
			PKCE:         true,
			SlackV2:      true,
		}, true
	default:
		return ProviderSpec{}, false
	}
}

// ResolveProviders merges built-in presets with user overrides and custom
// providers from cfg, validating each provider ID, endpoint URL, and redirect
// port (Implements: OAUTH-01, OAUTH-02, OAUTH-03). Invalid provider entries
// are omitted from the returned slice; use ResolveProvider to inspect the
// exact validation error for a specific provider ID.
func ResolveProviders(cfg config.OAuthConfig, opts ...ResolveOption) []ProviderSpec {
	o := applyResolveOptions(opts)
	seen := make(map[string]bool, len(builtinPresetOrder)+len(cfg.Providers))
	out := make([]ProviderSpec, 0, len(builtinPresetOrder)+len(cfg.Providers))

	for _, id := range builtinPresetOrder {
		seen[id] = true
		spec, err := resolveOne(cfg, id, o)
		if err == nil {
			out = append(out, spec)
		}
	}

	customIDs := make([]string, 0, len(cfg.Providers))
	for id := range cfg.Providers {
		if !seen[id] {
			customIDs = append(customIDs, id)
		}
	}
	sort.Strings(customIDs)
	for _, id := range customIDs {
		spec, err := resolveOne(cfg, id, o)
		if err == nil {
			out = append(out, spec)
		}
	}
	return out
}

// ResolveProvider resolves and validates a single provider by ID from built-in
// presets and cfg, returning ErrUnknownProvider or ErrInvalidConfig on failure
// (Implements: OAUTH-01, OAUTH-02, OAUTH-03).
func ResolveProvider(cfg config.OAuthConfig, id string, opts ...ResolveOption) (ProviderSpec, error) {
	return resolveOne(cfg, id, applyResolveOptions(opts))
}

func resolveOne(cfg config.OAuthConfig, id string, o resolveOptions) (ProviderSpec, error) {
	if !config.ValidOAuthProviderID(id) {
		return ProviderSpec{}, fmt.Errorf("%w: invalid provider ID %q", ErrInvalidConfig, id)
	}
	override, hasOverride := cfg.Providers[id]
	base, isBuiltIn := builtinPreset(id)
	if !isBuiltIn && !hasOverride {
		return ProviderSpec{}, fmt.Errorf("%w: %q", ErrUnknownProvider, id)
	}

	spec, err := buildMergedSpec(id, base, isBuiltIn, override, hasOverride)
	if err != nil {
		return ProviderSpec{}, err
	}
	if err := validateProviderSpec(spec, o.allowLoopbackHTTP); err != nil {
		return ProviderSpec{}, err
	}
	return spec, nil
}

func buildMergedSpec(id string, base ProviderSpec, isBuiltIn bool, override config.OAuthProviderConfig, hasOverride bool) (ProviderSpec, error) {
	spec := base
	if !isBuiltIn {
		spec = ProviderSpec{ID: id, DisplayName: id, PKCE: true}
		if presetName := strings.TrimSpace(override.Preset); presetName != "" {
			presetSpec, ok := builtinPreset(presetName)
			if !ok {
				return ProviderSpec{}, fmt.Errorf("%w: provider %q references unknown preset %q", ErrInvalidConfig, id, presetName)
			}
			spec = presetSpec
			spec.ID = id
			spec.BuiltIn = false
			spec.DisplayName = id
		}
	}
	if !hasOverride {
		return spec, nil
	}
	return applyOverride(spec, override), nil
}

func applyOverride(spec ProviderSpec, ov config.OAuthProviderConfig) ProviderSpec {
	spec.DisplayName = cmp.Or(strings.TrimSpace(ov.DisplayName), spec.DisplayName)
	spec.AuthURL = cmp.Or(strings.TrimSpace(ov.AuthURL), spec.AuthURL)
	spec.TokenURL = cmp.Or(strings.TrimSpace(ov.TokenURL), spec.TokenURL)
	spec.RevokeURL = cmp.Or(strings.TrimSpace(ov.RevokeURL), spec.RevokeURL)
	spec.UserInfoURL = cmp.Or(strings.TrimSpace(ov.UserInfoURL), spec.UserInfoURL)
	spec.ClientID = cmp.Or(strings.TrimSpace(ov.ClientID), spec.ClientID)
	spec.ClientSecret = cmp.Or(strings.TrimSpace(ov.ClientSecret), spec.ClientSecret)
	if len(ov.Scopes) > 0 {
		spec.Scopes = normalizeScopes(ov.Scopes)
	}
	if ov.PKCE != nil {
		spec.PKCE = *ov.PKCE
	}
	if ov.RedirectPort != 0 {
		spec.RedirectPort = ov.RedirectPort
	}
	if len(ov.ExtraAuthParams) > 0 {
		merged := make(map[string]string, len(spec.ExtraAuthParams)+len(ov.ExtraAuthParams))
		maps.Copy(merged, spec.ExtraAuthParams)
		for k, v := range ov.ExtraAuthParams {
			if tk := strings.TrimSpace(k); tk != "" {
				merged[tk] = strings.TrimSpace(v)
			}
		}
		spec.ExtraAuthParams = merged
	}
	return spec
}

// ValidateProvider verifies that spec has a valid provider ID, valid HTTPS
// endpoints (or http://127.0.0.1 when AllowLoopbackHTTP is set), and a valid
// redirect port (0 or 1024..65535), and enforces PKCE on built-in presets
// (Implements: OAUTH-01, OAUTH-03, OAUTH-05).
func ValidateProvider(spec ProviderSpec, opts ...ResolveOption) error {
	return validateProviderSpec(spec, applyResolveOptions(opts).allowLoopbackHTTP)
}

func validateProviderSpec(spec ProviderSpec, allowLoopbackHTTP bool) error {
	if !config.ValidOAuthProviderID(spec.ID) {
		return fmt.Errorf("%w: invalid provider ID %q", ErrInvalidConfig, spec.ID)
	}
	if err := validateEndpointURL("auth_url", spec.AuthURL, true, allowLoopbackHTTP); err != nil {
		return err
	}
	if err := validateEndpointURL("token_url", spec.TokenURL, true, allowLoopbackHTTP); err != nil {
		return err
	}
	if err := validateEndpointURL("revoke_url", spec.RevokeURL, false, allowLoopbackHTTP); err != nil {
		return err
	}
	if err := validateEndpointURL("user_info_url", spec.UserInfoURL, false, allowLoopbackHTTP); err != nil {
		return err
	}
	if spec.RedirectPort != 0 && (spec.RedirectPort < 1024 || spec.RedirectPort > 65535) {
		return fmt.Errorf("%w: redirect_port %d must be 0 or between 1024 and 65535", ErrInvalidConfig, spec.RedirectPort)
	}
	_, isBuiltInID := builtinPreset(spec.ID)
	if (spec.BuiltIn || isBuiltInID) && !spec.PKCE {
		return fmt.Errorf("%w: built-in provider %q requires PKCE (pkce cannot be disabled)", ErrInvalidConfig, spec.ID)
	}
	return nil
}

func validateEndpointURL(field, raw string, required, allowLoopbackHTTP bool) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if required {
			return fmt.Errorf("%w: %s is required", ErrInvalidConfig, field)
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: %s %q is not a valid URL", ErrInvalidConfig, field, raw)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "https" {
		return nil
	}
	if allowLoopbackHTTP && scheme == "http" && u.Hostname() == "127.0.0.1" {
		return nil
	}
	return fmt.Errorf("%w: %s %q must use https", ErrInvalidConfig, field, raw)
}

func normalizeScopes(scopes []string) []string {
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		for _, tok := range splitScopeString(s) {
			if !slices.Contains(out, tok) {
				out = append(out, tok)
			}
		}
	}
	return out
}

func mergeScopes(base, extra []string) []string {
	combined := make([]string, 0, len(base)+len(extra))
	combined = append(combined, base...)
	combined = append(combined, extra...)
	return normalizeScopes(combined)
}

func splitScopeString(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r'
	})
}
