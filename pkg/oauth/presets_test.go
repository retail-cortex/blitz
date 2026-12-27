// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func boolPtr(v bool) *bool { return &v }

// TestBuiltinPresets verifies the four built-in OAuth presets and their
// verified HTTPS endpoints and flags (Implements: OAUTH-01).
func TestBuiltinPresets(t *testing.T) {
	t.Parallel()
	presets := BuiltinPresets()
	require.Len(t, presets, 4)

	byID := make(map[string]ProviderSpec, len(presets))
	for _, p := range presets {
		byID[p.ID] = p
		require.NoError(t, ValidateProvider(p), "built-in preset %q must validate", p.ID)
		assert.True(t, p.BuiltIn)
		assert.True(t, p.PKCE)
	}

	assert.Equal(t, "https://accounts.google.com/o/oauth2/v2/auth", byID["google"].AuthURL)
	assert.Equal(t, "https://oauth2.googleapis.com/token", byID["google"].TokenURL)
	assert.Contains(t, byID["google"].Scopes, "https://www.googleapis.com/auth/gmail.readonly")
	assert.Equal(t, "offline", byID["google"].ExtraAuthParams["access_type"])

	assert.Equal(t, "https://github.com/login/oauth/authorize", byID["github"].AuthURL)
	assert.Equal(t, "https://github.com/login/oauth/access_token", byID["github"].TokenURL)
	assert.True(t, byID["github"].AcceptJSON)
	assert.True(t, byID["github"].NonExpiring)

	assert.Equal(t, "https://login.microsoftonline.com/common/oauth2/v2.0/authorize", byID["microsoft"].AuthURL)
	assert.Equal(t, "https://login.microsoftonline.com/common/oauth2/v2.0/token", byID["microsoft"].TokenURL)

	assert.Equal(t, "https://slack.com/oauth/v2/authorize", byID["slack"].AuthURL)
	assert.Equal(t, "https://slack.com/api/oauth.v2.access", byID["slack"].TokenURL)
	assert.True(t, byID["slack"].SlackV2)
}

// TestBuildTimeDefaultCredentialsAndUserOverrides verifies x_defs/-ldflags
// default credentials are populated on presets and overridden by global user
// configuration (Implements: OAUTH-02).
func TestBuildTimeDefaultCredentialsAndUserOverrides(t *testing.T) {
	origGoogleID, origGoogleSec := defaultGoogleClientID, defaultGoogleClientSecret
	origGitHubID, origGitHubSec := defaultGitHubClientID, defaultGitHubClientSecret
	origMSID, origMSSec := defaultMicrosoftClientID, defaultMicrosoftClientSecret
	origSlackID, origSlackSec := defaultSlackClientID, defaultSlackClientSecret
	t.Cleanup(func() {
		defaultGoogleClientID, defaultGoogleClientSecret = origGoogleID, origGoogleSec
		defaultGitHubClientID, defaultGitHubClientSecret = origGitHubID, origGitHubSec
		defaultMicrosoftClientID, defaultMicrosoftClientSecret = origMSID, origMSSec
		defaultSlackClientID, defaultSlackClientSecret = origSlackID, origSlackSec
	})

	defaultGoogleClientID, defaultGoogleClientSecret = "built-google-id", "built-google-sec"
	defaultGitHubClientID, defaultGitHubClientSecret = "built-gh-id", "built-gh-sec"
	defaultMicrosoftClientID, defaultMicrosoftClientSecret = "built-ms-id", "built-ms-sec"
	defaultSlackClientID, defaultSlackClientSecret = "built-slack-id", "built-slack-sec"

	cfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"google": {
				ClientID: "user-google-id",
				Scopes:   []string{"https://www.googleapis.com/auth/calendar.readonly"},
				ExtraAuthParams: map[string]string{
					"hd": "example.com",
				},
			},
			"github": {
				ClientSecret: "user-gh-sec",
				RedirectPort: 8484,
			},
		},
	}

	resolved := ResolveProviders(cfg)
	require.Len(t, resolved, 4)

	byID := make(map[string]ProviderSpec, len(resolved))
	for _, s := range resolved {
		byID[s.ID] = s
	}

	assert.Equal(t, "user-google-id", byID["google"].ClientID)
	assert.Equal(t, "built-google-sec", byID["google"].ClientSecret)
	assert.Equal(t, []string{"https://www.googleapis.com/auth/calendar.readonly"}, byID["google"].Scopes)
	assert.Equal(t, "offline", byID["google"].ExtraAuthParams["access_type"])
	assert.Equal(t, "example.com", byID["google"].ExtraAuthParams["hd"])

	assert.Equal(t, "built-gh-id", byID["github"].ClientID)
	assert.Equal(t, "user-gh-sec", byID["github"].ClientSecret)
	assert.Equal(t, 8484, byID["github"].RedirectPort)

	assert.Equal(t, "built-ms-id", byID["microsoft"].ClientID)
	assert.Equal(t, "built-slack-id", byID["slack"].ClientID)
}

// TestResolveProviderValidation exercises custom providers, preset inheritance,
// HTTPS enforcement, loopback HTTP test seam, provider IDs, and redirect ports
// (Implements: OAUTH-01, OAUTH-02, OAUTH-03).
func TestResolveProviderValidation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		id        string
		cfg       config.OAuthConfig
		opts      []ResolveOption
		wantErrIs error
		check     func(t *testing.T, got ProviderSpec)
	}{
		{
			name: "custom HTTPS provider",
			id:   "acme",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"acme": {
						DisplayName:  "Acme Corp",
						AuthURL:      "https://auth.acme.example/authorize",
						TokenURL:     "https://auth.acme.example/token",
						RevokeURL:    "https://auth.acme.example/revoke",
						UserInfoURL:  "https://auth.acme.example/userinfo",
						ClientID:     "acme-client",
						Scopes:       []string{"read", "write", "read"},
						RedirectPort: 9999,
					},
				},
			},
			check: func(t *testing.T, got ProviderSpec) {
				t.Helper()
				assert.False(t, got.BuiltIn)
				assert.Equal(t, "Acme Corp", got.DisplayName)
				assert.Equal(t, []string{"read", "write"}, got.Scopes)
				assert.True(t, got.PKCE)
				assert.Equal(t, 9999, got.RedirectPort)
			},
		},
		{
			name: "custom provider inheriting built-in preset",
			id:   "github_ent",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"github_ent": {
						Preset:   "github",
						AuthURL:  "https://ghe.acme.example/login/oauth/authorize",
						TokenURL: "https://ghe.acme.example/login/oauth/access_token",
						ClientID: "ghe-client",
						PKCE:     boolPtr(false),
					},
				},
			},
			check: func(t *testing.T, got ProviderSpec) {
				t.Helper()
				assert.False(t, got.BuiltIn)
				assert.True(t, got.AcceptJSON)
				assert.True(t, got.NonExpiring)
				assert.False(t, got.PKCE)
				assert.Equal(t, "github_ent", got.DisplayName)
			},
		},
		{
			name: "loopback HTTP allowed with test option",
			id:   "local_idp",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"local_idp": {
						AuthURL:  "http://127.0.0.1:8080/auth",
						TokenURL: "http://127.0.0.1:8080/token",
						ClientID: "cid",
					},
				},
			},
			opts: []ResolveOption{AllowLoopbackHTTP()},
			check: func(t *testing.T, got ProviderSpec) {
				t.Helper()
				assert.Equal(t, "http://127.0.0.1:8080/auth", got.AuthURL)
			},
		},
		{
			name: "loopback HTTP rejected without test option",
			id:   "local_idp",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"local_idp": {
						AuthURL:  "http://127.0.0.1:8080/auth",
						TokenURL: "http://127.0.0.1:8080/token",
						ClientID: "cid",
					},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "non-127.0.0.1 HTTP rejected even with loopback option",
			id:   "evil",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"evil": {
						AuthURL:  "http://localhost:8080/auth",
						TokenURL: "https://ok.example/token",
						ClientID: "cid",
					},
				},
			},
			opts:      []ResolveOption{AllowLoopbackHTTP()},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "missing token URL rejected",
			id:   "incomplete",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"incomplete": {AuthURL: "https://ok.example/auth"},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "invalid revoke URL rejected",
			id:   "bad_revoke",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"bad_revoke": {
						AuthURL:   "https://ok.example/auth",
						TokenURL:  "https://ok.example/token",
						RevokeURL: "http://insecure.example/revoke",
					},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "invalid user info URL rejected",
			id:   "bad_userinfo",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"bad_userinfo": {
						AuthURL:     "https://ok.example/auth",
						TokenURL:    "https://ok.example/token",
						UserInfoURL: "://not-a-url",
					},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "privileged redirect port rejected",
			id:   "google",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"google": {RedirectPort: 80},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "redirect port above 65535 rejected",
			id:   "google",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"google": {RedirectPort: 70000},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name:      "invalid provider ID rejected",
			id:        "Bad.ID",
			cfg:       config.OAuthConfig{},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name:      "unknown provider rejected",
			id:        "nonexistent",
			cfg:       config.OAuthConfig{},
			wantErrIs: ErrUnknownProvider,
		},
		{
			name: "unknown preset referenced by custom provider",
			id:   "corp",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"corp": {Preset: "does_not_exist"},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "builtin google rejects pkce disabled",
			id:   "google",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"google": {PKCE: boolPtr(false)},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "builtin github rejects pkce disabled",
			id:   "github",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"github": {PKCE: boolPtr(false)},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "builtin microsoft rejects pkce disabled",
			id:   "microsoft",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"microsoft": {PKCE: boolPtr(false)},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
		{
			name: "builtin slack rejects pkce disabled",
			id:   "slack",
			cfg: config.OAuthConfig{
				Providers: map[string]config.OAuthProviderConfig{
					"slack": {PKCE: boolPtr(false)},
				},
			},
			wantErrIs: ErrInvalidConfig,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ResolveProvider(tc.cfg, tc.id, tc.opts...)
			if tc.wantErrIs != nil {
				require.ErrorIs(t, err, tc.wantErrIs)
				return
			}
			require.NoError(t, err)
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

// TestResolveProvidersOrderingAndFiltering verifies ResolveProviders returns
// built-ins first, followed by sorted valid custom providers, omitting invalid
// entries (Implements: OAUTH-01, OAUTH-03).
func TestResolveProvidersOrderingAndFiltering(t *testing.T) {
	t.Parallel()
	cfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"zeta": {
				AuthURL:  "https://zeta.example/auth",
				TokenURL: "https://zeta.example/token",
			},
			"alpha": {
				AuthURL:  "https://alpha.example/auth",
				TokenURL: "https://alpha.example/token",
			},
			"invalid_http": {
				AuthURL:  "http://insecure.example/auth",
				TokenURL: "http://insecure.example/token",
			},
		},
	}
	specs := ResolveProviders(cfg)
	ids := make([]string, 0, len(specs))
	for _, s := range specs {
		ids = append(ids, s.ID)
	}
	assert.Equal(t, []string{"google", "github", "microsoft", "slack", "alpha", "zeta"}, ids)
	require.ErrorIs(t, ValidateProvider(ProviderSpec{ID: "Bad.ID"}), ErrInvalidConfig)
	// Direct ValidateProvider call with a built-in ID and PKCE=false is rejected (OAUTH-05).
	require.ErrorIs(t, ValidateProvider(ProviderSpec{
		ID:       "google",
		AuthURL:  "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL: "https://oauth2.googleapis.com/token",
		PKCE:     false,
	}), ErrInvalidConfig)
}

type failingStore struct {
	getErr error
	setErr error
	delErr error
}

func (f failingStore) Kind() string               { return "failing" }
func (f failingStore) Get(string) (string, error) { return "", f.getErr }
func (f failingStore) Set(string, string) error   { return f.setErr }
func (f failingStore) Delete(string) error        { return f.delErr }

// TestStoreCompactRecordLifecycle verifies keychain key format, compact size
// limit, round-trip persistence, and error handling (Implements: OAUTH-07).
func TestStoreCompactRecordLifecycle(t *testing.T) {
	t.Parallel()
	mem := &secrets.Memory{}
	now := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)

	assert.Equal(t, "urn:blitz:global:oauth:google", KeychainKey("google"))

	rec := storedRecord{
		RefreshToken: "refresh-token-123456",
		Account:      "alice@example.com",
		Scopes:       []string{"scope.a", "scope.b"},
		UpdatedAt:    now,
	}
	require.NoError(t, saveRecord(mem, "google", rec))

	raw, err := mem.Get("urn:blitz:global:oauth:google")
	require.NoError(t, err)
	assert.Less(t, len(raw), maxStoredRecordBytes)

	loaded, found, err := loadRecord(mem, "google")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, rec, loaded)

	require.NoError(t, deleteRecord(mem, "google"))
	_, found, err = loadRecord(mem, "google")
	require.NoError(t, err)
	assert.False(t, found)

	// Oversized payload is rejected before writing to OS keychain.
	big := storedRecord{RefreshToken: strings.Repeat("x", maxStoredRecordBytes+10), UpdatedAt: now}
	require.ErrorContains(t, saveRecord(mem, "google", big), "exceeding compact limit")

	// Corrupt JSON fails cleanly.
	require.NoError(t, mem.Set(KeychainKey("corrupt"), "{not-json"))
	_, _, err = loadRecord(mem, "corrupt")
	require.ErrorContains(t, err, "decoding oauth record")

	// Nil store and failing store edge cases.
	_, found, err = loadRecord(nil, "google")
	require.NoError(t, err)
	assert.False(t, found)
	require.Error(t, saveRecord(nil, "google", rec))
	require.NoError(t, deleteRecord(nil, "google"))

	boom := errors.New("keychain locked")
	_, _, err = loadRecord(failingStore{getErr: boom}, "google")
	require.ErrorIs(t, err, boom)
	require.ErrorIs(t, saveRecord(failingStore{setErr: boom}, "google", rec), boom)
	require.ErrorIs(t, deleteRecord(failingStore{delErr: boom}, "google"), boom)
	require.NoError(t, deleteRecord(failingStore{delErr: secrets.ErrNotFound}, "google"))
}
