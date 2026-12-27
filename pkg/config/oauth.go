// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import "regexp"

// oauthProviderIDRE constrains OAuth provider IDs to lowercase ASCII letters,
// digits, underscores, and hyphens (1–32 chars, starting with alphanumeric) so
// IDs are safe as TOML table keys and OS keychain entry names (Implements: OAUTH-03).
var oauthProviderIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ValidOAuthProviderID reports whether id is a valid OAuth provider identifier
// (1–32 chars matching ^[a-z0-9][a-z0-9_-]{0,31}$).
func ValidOAuthProviderID(id string) bool {
	return oauthProviderIDRE.MatchString(id)
}

// OAuthConfig holds global OAuth 2.0 provider definitions under [oauth]
// (.agents/specs/022-oauth-providers.md; Implements: OAUTH-03, OAUTH-04).
// Only the user's global settings (~/.blitz/.env.toml) may set it; workspace
// and project settings cannot define or override OAuth providers.
type OAuthConfig struct {
	// Providers maps provider IDs (built-in preset overrides such as "google",
	// "github", "microsoft", "slack", or custom provider IDs) to their OAuth
	// 2.0 configuration under [oauth.providers.<id>] (Implements: OAUTH-03).
	Providers map[string]OAuthProviderConfig `toml:"providers,omitempty"`
}

// OAuthProviderConfig configures a single OAuth 2.0 provider or preset
// override under [oauth.providers.<id>] (Implements: OAUTH-03, OAUTH-12).
type OAuthProviderConfig struct {
	// DisplayName is the human-readable provider label shown in Settings and CLI output.
	DisplayName string `toml:"display_name,omitempty"`
	// Preset optionally names a built-in provider preset ("google", "github",
	// "microsoft", or "slack") whose endpoints and defaults this entry extends.
	Preset string `toml:"preset,omitempty"`
	// AuthURL is the provider's OAuth 2.0 authorization endpoint (HTTPS).
	AuthURL string `toml:"auth_url,omitempty"`
	// TokenURL is the provider's OAuth 2.0 token exchange and refresh endpoint (HTTPS).
	TokenURL string `toml:"token_url,omitempty"`
	// RevokeURL is an optional OAuth 2.0 token revocation endpoint (HTTPS).
	RevokeURL string `toml:"revoke_url,omitempty"`
	// UserInfoURL is an optional endpoint queried after sign-in to label the connected account.
	UserInfoURL string `toml:"user_info_url,omitempty"`
	// ClientID is the OAuth 2.0 application client identifier.
	ClientID string `toml:"client_id,omitempty"`
	// ClientSecret is an optional OAuth 2.0 client secret; stored as a
	// "keychain:oauth-client-secret-<id>" reference in .env.toml and resolved
	// from the OS keychain on load (Implements: OAUTH-12).
	ClientSecret string `toml:"client_secret,omitempty"`
	// Scopes are the default OAuth 2.0 scopes requested when connecting this provider.
	Scopes []string `toml:"scopes,omitempty"`
	// PKCE overrides whether PKCE S256 is used for authorization requests;
	// nil defaults to enabled.
	PKCE *bool `toml:"pkce,omitempty"`
	// RedirectPort optionally pins the 127.0.0.1 loopback callback port
	// (0 uses an ephemeral OS-assigned port).
	RedirectPort int `toml:"redirect_port,omitempty"`
	// ExtraAuthParams are additional query parameters appended to the
	// authorization request URL (for example, access_type or prompt).
	ExtraAuthParams map[string]string `toml:"extra_auth_params,omitempty"`
}
