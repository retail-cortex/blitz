// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrNotConnected indicates no OAuth credentials are stored for the provider.
	ErrNotConnected = errors.New("oauth provider not connected")
	// ErrReauthRequired indicates stored credentials were revoked or expired
	// without a valid refresh grant; stale credentials have been purged
	// (Implements: OAUTH-08).
	ErrReauthRequired = errors.New("oauth provider requires re-authentication")
	// ErrInsufficientScopes indicates the connected account lacks one or more
	// scopes requested by a caller or plugin.
	ErrInsufficientScopes = errors.New("oauth provider missing required scopes")
	// ErrStateMismatch indicates a callback state parameter was missing,
	// mismatched, already consumed, or exceeded its 5-minute TTL
	// (Implements: OAUTH-05).
	ErrStateMismatch = errors.New("oauth state mismatch or expired")
)

// InsufficientScopesError reports the exact scopes missing for a provider while
// matching errors.Is(err, ErrInsufficientScopes).
type InsufficientScopesError struct {
	Provider string
	Missing  []string
}

// Error formats the missing scopes for the provider.
func (e *InsufficientScopesError) Error() string {
	return fmt.Sprintf("%s for %q: missing [%s]", ErrInsufficientScopes, e.Provider, strings.Join(e.Missing, ", "))
}

// Unwrap returns ErrInsufficientScopes so errors.Is matches cleanly.
func (e *InsufficientScopesError) Unwrap() error {
	return ErrInsufficientScopes
}

// Token is a short-lived OAuth 2.0 access token held in volatile memory and
// vended to plugins or callers (Implements: OAUTH-07).
type Token struct {
	Provider    string    `json:"provider"`
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresAt   time.Time `json:"expires_at,omitempty"`
	Scopes      []string  `json:"scopes,omitempty"`
}

// Status describes the current configuration and connection state of an OAuth
// provider.
type Status struct {
	Provider        string
	DisplayName     string
	Preset          string
	BuiltIn         bool
	Configured      bool
	Connected       bool
	NeedsReauth     bool
	Account         string
	Scopes          []string
	UpdatedAt       time.Time
	StoreKind       string
	AuthURL         string
	TokenURL        string
	RevokeURL       string
	UserInfoURL     string
	RedirectPort    int
	PKCE            bool
	HasClientSecret bool
	DefaultScopes   []string
	ExtraAuthParams map[string]string
}
