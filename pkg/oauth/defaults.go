// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package oauth implements OAuth 2.0 PKCE S256 loopback authentication,
// compact OS keychain credential persistence, thread-safe access token
// refresh, and a scoped loopback token broker for Blitz plugins
// (.agents/specs/022-oauth-providers.md).
package oauth

// Build-time compiled default OAuth client credentials injected via Bazel
// x_defs or Go -ldflags (Implements: OAUTH-02). Users may override any of
// these in global ~/.blitz/.env.toml or Settings UI.
var (
	defaultGoogleClientID        = ""
	defaultGoogleClientSecret    = ""
	defaultGitHubClientID        = ""
	defaultGitHubClientSecret    = ""
	defaultMicrosoftClientID     = ""
	defaultMicrosoftClientSecret = ""
	defaultSlackClientID         = ""
	defaultSlackClientSecret     = ""
)

func defaultCredentials(presetID string) (clientID, clientSecret string) {
	switch presetID {
	case "google":
		return defaultGoogleClientID, defaultGoogleClientSecret
	case "github":
		return defaultGitHubClientID, defaultGitHubClientSecret
	case "microsoft":
		return defaultMicrosoftClientID, defaultMicrosoftClientSecret
	case "slack":
		return defaultSlackClientID, defaultSlackClientSecret
	default:
		return "", ""
	}
}
