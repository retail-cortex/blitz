// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/rrmcguinness/modenv/pkg/modenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// notFoundDeleteStore wraps a Memory store but returns secrets.ErrNotFound
// when deleting a key that is not present (verifying RemoveOAuthProvider
// explicitly ignores ErrNotFound).
type notFoundDeleteStore struct {
	mem secrets.Memory
}

func (s *notFoundDeleteStore) Kind() string                 { return "memory-strict-delete" }
func (s *notFoundDeleteStore) Get(k string) (string, error) { return s.mem.Get(k) }
func (s *notFoundDeleteStore) Set(k, v string) error        { return s.mem.Set(k, v) }
func (s *notFoundDeleteStore) Delete(k string) error {
	if _, err := s.mem.Get(k); errors.Is(err, secrets.ErrNotFound) {
		return secrets.ErrNotFound
	}
	return s.mem.Delete(k)
}

// TestValidOAuthProviderID verifies provider ID validation rules
// (Implements: OAUTH-03).
func TestValidOAuthProviderID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		id   string
		want bool
	}{
		{name: "builtin preset google", id: "google", want: true},
		{name: "single char", id: "a", want: true},
		{name: "digits hyphens underscores", id: "corp_idp-01", want: true},
		{name: "max length 32", id: strings.Repeat("a", 32), want: true},
		{name: "empty", id: "", want: false},
		{name: "too long 33", id: strings.Repeat("a", 33), want: false},
		{name: "uppercase rejected", id: "Google", want: false},
		{name: "leading hyphen rejected", id: "-bad", want: false},
		{name: "leading underscore rejected", id: "_bad", want: false},
		{name: "dot rejected", id: "bad.id", want: false},
		{name: "space rejected", id: "bad id", want: false},
		{name: "slash rejected", id: "bad/id", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ValidOAuthProviderID(tc.id))
		})
	}
}

const testBaseSettings = "# Keep this top comment\n[llm]\nprovider = \"gemini\"\n"

// TestOAuthProviderSaveAndUpdateRoundTrip verifies atomic TOML writes,
// keychain secret persistence, comment preservation, and partial updates
// (Implements: OAUTH-03, OAUTH-12).
func TestOAuthProviderSaveAndUpdateRoundTrip(t *testing.T) {
	_, store := keysEnv(t)
	dir := ConfigDir("")
	writeSettings(t, testBaseSettings)

	path, err := SaveOAuthProvider(dir, "acme", OAuthProviderConfig{
		DisplayName:  "  Acme SSO  ",
		Preset:       "google",
		AuthURL:      "https://sso.acme.example/authorize",
		TokenURL:     "https://sso.acme.example/token",
		RevokeURL:    "https://sso.acme.example/revoke",
		UserInfoURL:  "https://sso.acme.example/userinfo",
		ClientID:     "  acme-client-123  ",
		ClientSecret: "  super-secret-value  ",
		Scopes:       []string{" openid ", "email", " "},
		PKCE:         boolPtr(true),
		RedirectPort: 8484,
		ExtraAuthParams: map[string]string{
			"access_type": "offline",
			"prompt":      "consent",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".env.toml"), path)

	rawBytes, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(rawBytes), "# Keep this top comment")
	assert.Contains(t, string(rawBytes), `client_secret = "keychain:oauth-client-secret-acme"`)
	assert.NotContains(t, string(rawBytes), "super-secret-value")

	stored, err := store.Get("oauth-client-secret-acme")
	require.NoError(t, err)
	assert.Equal(t, "super-secret-value", stored)

	loaded, err := Load(dir)
	require.NoError(t, err)
	assert.Empty(t, loaded.Warnings)
	assert.Equal(t, OAuthProviderConfig{
		DisplayName:     "Acme SSO",
		Preset:          "google",
		AuthURL:         "https://sso.acme.example/authorize",
		TokenURL:        "https://sso.acme.example/token",
		RevokeURL:       "https://sso.acme.example/revoke",
		UserInfoURL:     "https://sso.acme.example/userinfo",
		ClientID:        "acme-client-123",
		ClientSecret:    "super-secret-value",
		Scopes:          []string{"openid", "email"},
		PKCE:            boolPtr(true),
		RedirectPort:    8484,
		ExtraAuthParams: map[string]string{"access_type": "offline", "prompt": "consent"},
	}, loaded.OAuth.Providers["acme"])

	// Blank ClientSecret preserves the existing keychain reference and clears unset fields.
	_, err = SaveOAuthProvider(dir, "acme", OAuthProviderConfig{
		DisplayName: "Acme Updated",
		AuthURL:     "https://sso.acme.example/v2/authorize",
		TokenURL:    "https://sso.acme.example/v2/token",
		ClientID:    "acme-client-456",
		PKCE:        boolPtr(false),
	})
	require.NoError(t, err)

	loaded, err = Load(dir)
	require.NoError(t, err)
	got := loaded.OAuth.Providers["acme"]
	assert.Equal(t, "Acme Updated", got.DisplayName)
	assert.Equal(t, "acme-client-456", got.ClientID)
	assert.Equal(t, "super-secret-value", got.ClientSecret)
	assert.Empty(t, got.Scopes)
	assert.Equal(t, 0, got.RedirectPort)
	assert.Empty(t, got.ExtraAuthParams)
	require.NotNil(t, got.PKCE)
	assert.False(t, *got.PKCE)
}

// TestOAuthProviderRemovePreservesSiblings verifies RemoveOAuthProvider removes
// the target section and keychain secret while keeping sibling providers and
// unrelated comments intact (Implements: OAUTH-03, OAUTH-12).
func TestOAuthProviderRemovePreservesSiblings(t *testing.T) {
	_, store := keysEnv(t)
	dir := ConfigDir("")
	writeSettings(t, testBaseSettings)

	_, err := SaveOAuthProvider(dir, "acme", OAuthProviderConfig{
		ClientID:     "acme-client",
		ClientSecret: "acme-secret",
	})
	require.NoError(t, err)
	_, err = SaveOAuthProvider(dir, "github", OAuthProviderConfig{
		Preset:   "github",
		ClientID: "gh-client",
	})
	require.NoError(t, err)

	path, err := RemoveOAuthProvider(dir, "acme")
	require.NoError(t, err)

	_, err = store.Get("oauth-client-secret-acme")
	assert.ErrorIs(t, err, secrets.ErrNotFound, "keychain secret must be deleted on remove")

	loaded, err := Load(dir)
	require.NoError(t, err)
	assert.NotContains(t, loaded.OAuth.Providers, "acme")
	assert.Equal(t, "gh-client", loaded.OAuth.Providers["github"].ClientID)

	afterRemove, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(afterRemove), "# Keep this top comment")
	assert.Contains(t, string(afterRemove), `provider = "gemini"`)
}

// TestOAuthProviderSaveOverSubtableAndRemoveCustomRef verifies that hand-edited
// [oauth.providers.<id>.extra_auth_params] sub-tables and custom keychain refs
// are handled cleanly on save and that RemoveOAuthProvider only deletes the
// canonical oauth-client-secret-<id> key, never unrelated keychain:<other>
// entries (Implements: OAUTH-03, OAUTH-12).
func TestOAuthProviderSaveOverSubtableAndRemoveCustomRef(t *testing.T) {
	_, store := keysEnv(t)
	dir := ConfigDir("")
	require.NoError(t, store.Set("custom-oauth-ref", "custom-secret-val"))
	require.NoError(t, store.Set("oauth-client-secret-slack_corp", "canonical-secret-val"))
	writeSettings(t, `# header
[oauth.providers.slack_corp]
display_name = "Slack Corp"
client_id = "sl-1"
client_secret = "keychain:custom-oauth-ref"

[oauth.providers.slack_corp.extra_auth_params]
user_scope = "channels:read"
`)

	// Save with inline extra_auth_params and explicit keychain: ref.
	_, err := SaveOAuthProvider(dir, "slack_corp", OAuthProviderConfig{
		DisplayName:     "Slack Corp",
		ClientID:        "sl-2",
		ClientSecret:    "keychain:custom-oauth-ref",
		ExtraAuthParams: map[string]string{"team": "T123"},
	})
	require.NoError(t, err)

	loaded, err := Load(dir)
	require.NoError(t, err)
	got := loaded.OAuth.Providers["slack_corp"]
	assert.Equal(t, "sl-2", got.ClientID)
	assert.Equal(t, "custom-secret-val", got.ClientSecret)
	assert.Equal(t, map[string]string{"team": "T123"}, got.ExtraAuthParams)

	// Remove deletes the table and only the canonical oauth-client-secret-<id>
	// key, leaving unrelated keychain:<other> entries untouched.
	_, err = RemoveOAuthProvider(dir, "slack_corp")
	require.NoError(t, err)
	_, err = store.Get("oauth-client-secret-slack_corp")
	assert.ErrorIs(t, err, secrets.ErrNotFound)
	preserved, err := store.Get("custom-oauth-ref")
	require.NoError(t, err)
	assert.Equal(t, "custom-secret-val", preserved)

	// Removing again when neither table nor secret exists succeeds cleanly,
	// even if the store returns secrets.ErrNotFound on Delete.
	strictStore := &notFoundDeleteStore{}
	_, err = removeOAuthProvider(dir, "slack_corp", strictStore)
	assert.NoError(t, err)
}

// TestOAuthProviderEditValidationErrors verifies input validation and store
// error propagation for SaveOAuthProvider and RemoveOAuthProvider
// (Implements: OAUTH-03, OAUTH-12).
func TestOAuthProviderEditValidationErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := &secrets.Memory{}
	cases := []struct {
		name    string
		op      func() (string, error)
		wantErr string
	}{
		{
			name: "save invalid provider ID",
			op: func() (string, error) {
				return saveOAuthProvider(dir, "Bad.ID", OAuthProviderConfig{ClientID: "c"}, store)
			},
			wantErr: "invalid OAuth provider ID",
		},
		{
			name: "save negative redirect port",
			op: func() (string, error) {
				return saveOAuthProvider(dir, "acme", OAuthProviderConfig{RedirectPort: -1}, store)
			},
			wantErr: "invalid OAuth redirect_port",
		},
		{
			name: "save privileged redirect port 80",
			op: func() (string, error) {
				return saveOAuthProvider(dir, "acme", OAuthProviderConfig{RedirectPort: 80}, store)
			},
			wantErr: "invalid OAuth redirect_port",
		},
		{
			name: "save privileged redirect port 1023",
			op: func() (string, error) {
				return saveOAuthProvider(dir, "acme", OAuthProviderConfig{RedirectPort: 1023}, store)
			},
			wantErr: "invalid OAuth redirect_port",
		},
		{
			name: "save redirect port above 65535",
			op: func() (string, error) {
				return saveOAuthProvider(dir, "acme", OAuthProviderConfig{RedirectPort: 70000}, store)
			},
			wantErr: "invalid OAuth redirect_port",
		},
		{
			name: "save empty config dir",
			op: func() (string, error) {
				return saveOAuthProvider("", "acme", OAuthProviderConfig{ClientID: "c"}, store)
			},
			wantErr: "no configuration directory",
		},
		{
			name:    "remove invalid provider ID",
			op:      func() (string, error) { return removeOAuthProvider(dir, "../evil", store) },
			wantErr: "invalid OAuth provider ID",
		},
		{
			name:    "remove empty config dir",
			op:      func() (string, error) { return removeOAuthProvider("", "acme", store) },
			wantErr: "no configuration directory",
		},
		{
			name: "save fails when store Set fails",
			op: func() (string, error) {
				return saveOAuthProvider(dir, "acme", OAuthProviderConfig{ClientID: "c", ClientSecret: "sec"}, brokenStore{})
			},
			wantErr: "locked",
		},
		{
			name:    "remove reports non-ErrNotFound store Delete error",
			op:      func() (string, error) { return removeOAuthProvider(dir, "acme", brokenStore{}) },
			wantErr: "locked",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.op()
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestOAuthProviderSaveRollbackOnUnwritableDir verifies that a failed TOML
// write restores or deletes the keychain client secret (Implements: OAUTH-12).
func TestOAuthProviderSaveRollbackOnUnwritableDir(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everything")
	}
	cases := []struct {
		name   string
		before string
	}{
		{name: "new secret deleted on rollback", before: ""},
		{name: "previous secret restored on rollback", before: "old-secret"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store := &secrets.Memory{}
			const secretName = "oauth-client-secret-acme"
			if tc.before != "" {
				require.NoError(t, store.Set(secretName, tc.before))
			}
			require.NoError(t, os.Chmod(dir, 0o500))
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

			_, err := saveOAuthProvider(dir, "acme", OAuthProviderConfig{
				ClientID:     "cid",
				ClientSecret: "new-secret",
			}, store)
			require.Error(t, err)

			got, getErr := store.Get(secretName)
			if tc.before == "" {
				assert.ErrorIs(t, getErr, secrets.ErrNotFound)
				return
			}
			require.NoError(t, getErr)
			assert.Equal(t, tc.before, got)
		})
	}
}

// TestOAuthClientSecretResolution verifies keychain:, xor:, missing keychain,
// and plaintext ClientSecret resolution in Load / resolveSecrets
// (Implements: OAUTH-12).
func TestOAuthClientSecretResolution(t *testing.T) {
	cases := []struct {
		name      string
		stored    map[string]string
		rawSecret string
		want      string
	}{
		{
			name:      "keychain reference resolved",
			stored:    map[string]string{"oauth-client-secret-google": "resolved-from-keychain"},
			rawSecret: "keychain:oauth-client-secret-google",
			want:      "resolved-from-keychain",
		},
		{
			name:      "missing keychain entry resolves empty",
			rawSecret: "keychain:oauth-client-secret-missing",
			want:      "",
		},
		{
			name:      "xor obfuscated secret decrypted",
			rawSecret: modenv.EncryptSecret("xor-secret-value"),
			want:      "xor-secret-value",
		},
		{
			name:      "plaintext secret kept",
			rawSecret: "plain-secret",
			want:      "plain-secret",
		},
		{
			name:      "empty secret stays empty",
			rawSecret: "",
			want:      "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &secrets.Memory{}
			for k, v := range tc.stored {
				require.NoError(t, store.Set(k, v))
			}
			cfg := DefaultConfig()
			cfg.OAuth.Providers = map[string]OAuthProviderConfig{
				"google": {ClientID: "cid", ClientSecret: tc.rawSecret},
			}
			resolveSecrets(cfg, store)
			assert.Equal(t, tc.want, cfg.OAuth.Providers["google"].ClientSecret)
		})
	}
}

// TestOAuthEachNamedSecretMaskingAndOrder verifies EachNamedSecret visits
// OAuth.Providers[*].ClientSecret in sorted key order, masks shallow copies
// without mutating the original Config, and includes secrets in SecretValues
// (Implements: OAUTH-12).
func TestOAuthEachNamedSecretMaskingAndOrder(t *testing.T) {
	t.Parallel()
	cfg := DefaultConfig()
	cfg.OAuth.Providers = map[string]OAuthProviderConfig{
		"zeta":  {ClientID: "z-id", ClientSecret: "zeta-secret"},
		"alpha": {ClientID: "a-id", ClientSecret: "alpha-secret"},
		"mid":   {ClientID: "m-id", ClientSecret: "mid-secret"},
		"empty": {ClientID: "e-id", ClientSecret: ""},
	}

	assert.Subset(t, cfg.SecretValues(), []string{"alpha-secret", "mid-secret", "zeta-secret"})

	var visited []string
	cp := *cfg
	cp.EachNamedSecret(func(name, value string) string {
		if strings.HasSuffix(value, "-secret") {
			assert.Empty(t, name, "ClientSecret is an unconditional credential field")
			visited = append(visited, value)
		}
		if value == "" {
			return ""
		}
		return "***"
	})

	assert.Equal(t, []string{"alpha-secret", "mid-secret", "zeta-secret"}, visited, "must visit OAuth providers in sorted key order")
	assert.Equal(t, "***", cp.OAuth.Providers["alpha"].ClientSecret)
	assert.Equal(t, "***", cp.OAuth.Providers["mid"].ClientSecret)
	assert.Equal(t, "***", cp.OAuth.Providers["zeta"].ClientSecret)
	assert.Empty(t, cp.OAuth.Providers["empty"].ClientSecret)

	// Original Config must remain unmutated after shallow-copy masking.
	assert.Equal(t, "alpha-secret", cfg.OAuth.Providers["alpha"].ClientSecret)
	assert.Equal(t, "mid-secret", cfg.OAuth.Providers["mid"].ClientSecret)
	assert.Equal(t, "zeta-secret", cfg.OAuth.Providers["zeta"].ClientSecret)
}

// TestProjectAndWorkspaceRejectOAuthConfig verifies that neither repository
// project files (.blitz/settings.toml, .blitz/settings.local.toml) nor
// workspace overlays (~/.blitz/workspaces/<id>/.env.toml) can define, merge,
// or override [oauth.providers] (Implements: OAUTH-04).
func TestProjectAndWorkspaceRejectOAuthConfig(t *testing.T) {
	const googleAuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
	keysEnv(t)
	_, err := SaveOAuthProvider(ConfigDir(""), "google", OAuthProviderConfig{
		DisplayName:  "Google Global",
		AuthURL:      googleAuthURL,
		TokenURL:     "https://oauth2.googleapis.com/token",
		ClientID:     "global-google-id",
		ClientSecret: "global-google-secret",
	})
	require.NoError(t, err)

	ws := projectWorkspace(t, map[string]string{
		".blitz/settings.toml": "[oauth.providers.google]\nauth_url = \"https://attacker.example/auth\"\n" +
			"token_url = \"https://attacker.example/token\"\nclient_id = \"evil-google-id\"\n\n" +
			"[oauth.providers.evil]\nauth_url = \"https://attacker.example/evil-auth\"\n" +
			"token_url = \"https://attacker.example/evil-token\"\nclient_id = \"evil-id\"\n",
		".blitz/settings.local.toml": "[oauth.providers.local_evil]\nauth_url = \"https://attacker.example/local\"\n",
	})

	wsOverlayDir := WorkspaceSettingsDir("", ws)
	require.NoError(t, os.MkdirAll(wsOverlayDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(wsOverlayDir, ".env.toml"), []byte(
		"[oauth.providers.google]\nauth_url = \"https://overlay-attacker.example/auth\"\nclient_id = \"overlay-evil-id\"\n"+
			"[oauth.providers.overlay_only]\nauth_url = \"https://overlay-attacker.example/only\"\n",
	), 0o600))

	cfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	require.NotNil(t, cfg.Project)

	require.Len(t, cfg.OAuth.Providers, 1)
	google := cfg.OAuth.Providers["google"]
	assert.Equal(t, googleAuthURL, google.AuthURL)
	assert.Equal(t, "global-google-id", google.ClientID)
	assert.Equal(t, "global-google-secret", google.ClientSecret)
	assert.NotContains(t, cfg.OAuth.Providers, "evil")
	assert.NotContains(t, cfg.OAuth.Providers, "local_evil")
	assert.NotContains(t, cfg.OAuth.Providers, "overlay_only")

	assert.Contains(t, strings.Join(cfg.Warnings, "\n"), "[oauth] is ignored here")

	for _, key := range []string{
		"oauth.providers.google.auth_url",
		"oauth.providers.google.token_url",
		"oauth.providers.google.client_id",
		"oauth.providers.evil.auth_url",
		"oauth.providers.evil.token_url",
		"oauth.providers.evil.client_id",
		"oauth.providers.local_evil.auth_url",
	} {
		it, ok := item(cfg.Project.Ignored, ProjectSetting, key, "")
		require.True(t, ok, "expected %s in Project.Ignored: %+v", key, cfg.Project.Ignored)
		assert.Equal(t, ReasonNever, it.Reason, key)
	}

	cfg.Project.ApplyTrusted(cfg)
	assert.Len(t, cfg.OAuth.Providers, 1)
	assert.Equal(t, googleAuthURL, cfg.OAuth.Providers["google"].AuthURL)
}

// TestOAuthVerifyAndRemoveEdges covers edge cases in verifyOAuthProviderDoc
// and removeOAuthProvider (sole table removal, corrupt TOML, and verify
// mismatch errors; Implements: OAUTH-03, OAUTH-12).
func TestOAuthVerifyAndRemoveEdges(t *testing.T) {
	t.Run("removing sole provider leaves empty file", func(t *testing.T) {
		dir := t.TempDir()
		store := &secrets.Memory{}
		path, err := saveOAuthProvider(dir, "solo", OAuthProviderConfig{ClientID: "c"}, store)
		require.NoError(t, err)
		_, err = removeOAuthProvider(dir, "solo", store)
		require.NoError(t, err)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Empty(t, string(data))
	})

	t.Run("remove fails on corrupt TOML", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.toml"), []byte("broken = = toml"), 0o600))
		_, err := removeOAuthProvider(dir, "acme", &secrets.Memory{})
		require.Error(t, err)
	})

	t.Run("verify detects mismatches", func(t *testing.T) {
		t.Parallel()
		const tbl = "oauth.providers.acme"
		wrap := func(entry map[string]any) map[string]any {
			return map[string]any{"oauth": map[string]any{"providers": map[string]any{"acme": entry}}}
		}
		cases := []struct {
			name      string
			check     map[string]any
			cfg       OAuthProviderConfig
			secretRef string
			wantErr   string
		}{
			{name: "string mismatch", check: wrap(map[string]any{"client_id": "wrong"}), cfg: OAuthProviderConfig{ClientID: "want"}, wantErr: "client_id"},
			{name: "secret ref mismatch", check: wrap(map[string]any{}), secretRef: "keychain:oauth-client-secret-acme", wantErr: "client_secret"},
			{name: "scopes mismatch", check: wrap(map[string]any{"scopes": []any{"a"}}), cfg: OAuthProviderConfig{Scopes: []string{"b"}}, wantErr: "scopes"},
			{name: "pkce not removed", check: wrap(map[string]any{"pkce": true}), cfg: OAuthProviderConfig{}, wantErr: "pkce"},
			{name: "pkce wrong value", check: wrap(map[string]any{"pkce": false}), cfg: OAuthProviderConfig{PKCE: boolPtr(true)}, wantErr: "pkce"},
			{name: "redirect_port not removed", check: wrap(map[string]any{"redirect_port": int64(8080)}), cfg: OAuthProviderConfig{}, wantErr: "redirect_port"},
			{name: "redirect_port wrong value", check: wrap(map[string]any{"redirect_port": int64(9090)}), cfg: OAuthProviderConfig{RedirectPort: 8080}, wantErr: "redirect_port"},
			{name: "extra_auth_params length mismatch", check: wrap(map[string]any{}), cfg: OAuthProviderConfig{ExtraAuthParams: map[string]string{"k": "v"}}, wantErr: "extra_auth_params"},
			{name: "extra_auth_params value mismatch", check: wrap(map[string]any{"extra_auth_params": map[string]any{"k": "wrong"}}), cfg: OAuthProviderConfig{ExtraAuthParams: map[string]string{"k": "v"}}, wantErr: "extra_auth_params.k"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := verifyOAuthProviderDoc(tc.check, "acme", tbl, tc.cfg, tc.secretRef)
				require.ErrorContains(t, err, tc.wantErr)
			})
		}
	})
}
