// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/retail-cortex/blitz/pkg/secrets"
)

// oauthClientSecretName returns the OS keychain entry name for an OAuth
// provider's client secret (Implements: OAUTH-12).
func oauthClientSecretName(id string) string {
	return "oauth-client-secret-" + id
}

// SaveOAuthProvider writes [oauth.providers.<id>] in configDir/.env.toml
// atomically, preserving comments and unrelated settings (Implements: OAUTH-03,
// OAUTH-12). When cfg.ClientSecret is non-empty and not already a keychain:
// reference, the secret is stored via secrets.Default(configDir) and written as
// "keychain:oauth-client-secret-<id>". An empty cfg.ClientSecret preserves any
// existing client_secret reference already in .env.toml. It returns the path
// written.
func SaveOAuthProvider(configDir, id string, cfg OAuthProviderConfig) (string, error) {
	dir := ConfigDir(configDir)
	return saveOAuthProvider(dir, id, cfg, secrets.Default(dir))
}

func saveOAuthProvider(dir, id string, cfg OAuthProviderConfig, store secrets.Store) (string, error) {
	if err := validateOAuthProviderEdit(id, cfg); err != nil {
		return "", err
	}
	if dir == "" {
		return "", errors.New("no configuration directory")
	}
	cfg = trimOAuthProviderConfig(cfg)
	secretRef, undo, err := prepareOAuthClientSecret(id, cfg.ClientSecret, store)
	if err != nil {
		return "", err
	}
	table := "oauth.providers." + id
	path, err := editConfigFile(dir,
		func(doc string) string { return editOAuthProviderDoc(doc, id, table, cfg, secretRef) },
		func(check map[string]any) error { return verifyOAuthProviderDoc(check, id, table, cfg, secretRef) },
	)
	if err != nil {
		undo()
		return "", err
	}
	return path, nil
}

// RemoveOAuthProvider removes [oauth.providers.<id>] (and any sub-tables) from
// configDir/.env.toml atomically, and deletes any stored client secret from the
// OS keychain (ignoring secrets.ErrNotFound; Implements: OAUTH-03, OAUTH-12).
// It returns the path written.
func RemoveOAuthProvider(configDir, id string) (string, error) {
	dir := ConfigDir(configDir)
	return removeOAuthProvider(dir, id, secrets.Default(dir))
}

func removeOAuthProvider(dir, id string, store secrets.Store) (string, error) {
	if err := validateOAuthProviderID(id); err != nil {
		return "", err
	}
	if dir == "" {
		return "", errors.New("no configuration directory")
	}
	table := "oauth.providers." + id
	path, err := editConfigFile(dir,
		func(doc string) string {
			doc = removeTOMLTableTree(doc, table)
			doc = removeTOMLKey(doc, "oauth.providers", id)
			doc = removeEmptyTable(doc, "oauth.providers")
			doc = removeEmptyTable(doc, "oauth")
			return doc
		},
		func(check map[string]any) error {
			if lookup(check, "oauth", "providers", id) != nil {
				return fmt.Errorf("could not remove [%s]", table)
			}
			return nil
		},
	)
	if err != nil {
		return "", err
	}
	// Delete from the file first: a secret left behind is harmless, a
	// reference to one that's gone isn't.
	if err := deleteOAuthClientSecrets(id, store); err != nil {
		return path, err
	}
	return path, nil
}

func validateOAuthProviderID(id string) error {
	if !ValidOAuthProviderID(id) {
		return fmt.Errorf("invalid OAuth provider ID %q: must match ^[a-z0-9][a-z0-9_-]{0,31}$", id)
	}
	return nil
}

func validateOAuthProviderEdit(id string, cfg OAuthProviderConfig) error {
	if err := validateOAuthProviderID(id); err != nil {
		return err
	}
	if cfg.RedirectPort != 0 && (cfg.RedirectPort < 1024 || cfg.RedirectPort > 65535) {
		return fmt.Errorf("invalid OAuth redirect_port %d: must be 0 or between 1024 and 65535", cfg.RedirectPort)
	}
	return nil
}

func trimOAuthProviderConfig(cfg OAuthProviderConfig) OAuthProviderConfig {
	cfg.DisplayName = strings.TrimSpace(cfg.DisplayName)
	cfg.Preset = strings.TrimSpace(cfg.Preset)
	cfg.AuthURL = strings.TrimSpace(cfg.AuthURL)
	cfg.TokenURL = strings.TrimSpace(cfg.TokenURL)
	cfg.RevokeURL = strings.TrimSpace(cfg.RevokeURL)
	cfg.UserInfoURL = strings.TrimSpace(cfg.UserInfoURL)
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	if len(cfg.Scopes) > 0 {
		scopes := make([]string, 0, len(cfg.Scopes))
		for _, s := range cfg.Scopes {
			if s = strings.TrimSpace(s); s != "" {
				scopes = append(scopes, s)
			}
		}
		cfg.Scopes = scopes
	}
	if len(cfg.ExtraAuthParams) > 0 {
		cfg.ExtraAuthParams = trimmedTable(cfg.ExtraAuthParams)
	}
	return cfg
}

func prepareOAuthClientSecret(id, secret string, store secrets.Store) (ref string, undo func(), err error) {
	noop := func() {}
	if secret == "" {
		return "", noop, nil
	}
	if _, isRef := secrets.ParseRef(secret); isRef {
		return secret, noop, nil
	}
	name := oauthClientSecretName(id)
	undo, err = storeSecretIn(store, name, secret)
	if err != nil {
		return "", noop, err
	}
	return secrets.Ref(name), undo, nil
}

// storeSecretIn stores value under name in store and returns an undo function
// that restores the previous value (or deletes it if it did not exist) when
// the subsequent config file write fails.
func storeSecretIn(store secrets.Store, name, value string) (func(), error) {
	old, getErr := store.Get(name)
	if err := store.Set(name, value); err != nil {
		return nil, err
	}
	return func() {
		if getErr == nil {
			_ = store.Set(name, old)
		} else if errors.Is(getErr, secrets.ErrNotFound) {
			_ = store.Delete(name)
		}
	}, nil
}

func deleteOAuthClientSecrets(id string, store secrets.Store) error {
	// Delete only the provider's canonical keychain entry so removing a
	// provider can never delete an unrelated keychain:<other> secret.
	canonical := oauthClientSecretName(id)
	return deleteSecretIgnoringNotFound(store, canonical)
}

func deleteSecretIgnoringNotFound(store secrets.Store, name string) error {
	if err := store.Delete(name); err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return err
	}
	return nil
}

func oauthStringFields(cfg OAuthProviderConfig) []struct{ key, val string } {
	return []struct{ key, val string }{
		{"display_name", cfg.DisplayName},
		{"preset", cfg.Preset},
		{"auth_url", cfg.AuthURL},
		{"token_url", cfg.TokenURL},
		{"revoke_url", cfg.RevokeURL},
		{"user_info_url", cfg.UserInfoURL},
		{"client_id", cfg.ClientID},
	}
}

func editOAuthProviderDoc(doc, id, table string, cfg OAuthProviderConfig, secretRef string) string {
	// Clear any hand-edited sub-table or inline entry under [oauth.providers]
	// so the updated [oauth.providers.<id>] section stays valid TOML.
	doc = removeTOMLTableTree(doc, table+".extra_auth_params")
	doc = removeTOMLKey(doc, "oauth.providers", id)
	doc = removeEmptyTable(doc, "oauth.providers")

	for _, f := range oauthStringFields(cfg) {
		if f.val == "" {
			doc = removeTOMLKey(doc, table, f.key)
		} else {
			doc = setTOMLKey(doc, table, f.key, strconv.Quote(f.val))
		}
	}
	if secretRef != "" {
		doc = setTOMLKey(doc, table, "client_secret", strconv.Quote(secretRef))
	}
	if len(cfg.Scopes) > 0 {
		doc = setTOMLKey(doc, table, "scopes", tomlList(cfg.Scopes))
	} else {
		doc = removeTOMLKey(doc, table, "scopes")
	}
	if cfg.PKCE != nil {
		doc = setTOMLKey(doc, table, "pkce", strconv.FormatBool(*cfg.PKCE))
	} else {
		doc = removeTOMLKey(doc, table, "pkce")
	}
	if cfg.RedirectPort > 0 {
		doc = setTOMLKey(doc, table, "redirect_port", strconv.Itoa(cfg.RedirectPort))
	} else {
		doc = removeTOMLKey(doc, table, "redirect_port")
	}
	if len(cfg.ExtraAuthParams) > 0 {
		doc = setTOMLKey(doc, table, "extra_auth_params", tomlInline(cfg.ExtraAuthParams))
	} else {
		doc = removeTOMLKey(doc, table, "extra_auth_params")
	}
	return removeEmptyTable(doc, table)
}

func verifyOAuthProviderDoc(check map[string]any, id, table string, cfg OAuthProviderConfig, secretRef string) error {
	got, _ := lookup(check, "oauth", "providers", id).(map[string]any)
	for _, f := range oauthStringFields(cfg) {
		v := got[f.key]
		if (f.val == "" && v != nil) || (f.val != "" && v != f.val) {
			return fmt.Errorf("could not set [%s] %s", table, f.key)
		}
	}
	if secretRef != "" && got["client_secret"] != secretRef {
		return fmt.Errorf("could not set [%s] client_secret", table)
	}
	if !slices.Equal(strs(got["scopes"]), cfg.Scopes) {
		return fmt.Errorf("could not set [%s] scopes", table)
	}
	if err := verifyOAuthOptionalFields(got, table, cfg); err != nil {
		return err
	}
	return nil
}

func verifyOAuthOptionalFields(got map[string]any, table string, cfg OAuthProviderConfig) error {
	if cfg.PKCE == nil {
		if got["pkce"] != nil {
			return fmt.Errorf("could not remove [%s] pkce", table)
		}
	} else if b, ok := got["pkce"].(bool); !ok || b != *cfg.PKCE {
		return fmt.Errorf("could not set [%s] pkce", table)
	}
	if cfg.RedirectPort == 0 {
		if got["redirect_port"] != nil {
			return fmt.Errorf("could not remove [%s] redirect_port", table)
		}
	} else if n, ok := got["redirect_port"].(int64); !ok || int(n) != cfg.RedirectPort {
		return fmt.Errorf("could not set [%s] redirect_port", table)
	}
	gotParams, _ := got["extra_auth_params"].(map[string]any)
	if len(gotParams) != len(cfg.ExtraAuthParams) {
		return fmt.Errorf("could not set [%s] extra_auth_params", table)
	}
	for k, want := range cfg.ExtraAuthParams {
		if gotParams[k] != want {
			return fmt.Errorf("could not set [%s] extra_auth_params.%s", table, k)
		}
	}
	return nil
}

// removeTOMLTableTree deletes [table] and any descendant sub-tables
// ([table.*]) along with their key-value bodies, keeping all other tables and
// comments outside those sections intact.
func removeTOMLTableTree(doc, table string) string {
	prefix := splitKey(table)
	lines := strings.Split(doc, "\n")
	out := make([]string, 0, len(lines))
	skip, removedAny, justRemoved := false, false, false
	for _, line := range lines {
		if isHeader, isTarget := matchTOMLTableTreeHeader(line, prefix); isHeader {
			skip = isTarget
			if isTarget {
				removedAny, justRemoved = true, true
				continue
			}
		}
		if skip || isRedundantBlankAfterRemoval(justRemoved, line, out) {
			continue
		}
		if strings.TrimSpace(line) != "" {
			justRemoved = false
		}
		out = append(out, line)
	}
	if !removedAny {
		return doc
	}
	return joinTrimmedTOMLLines(out)
}

func matchTOMLTableTreeHeader(line string, prefix toml.Key) (isHeader, isTarget bool) {
	m := tableRE.FindStringSubmatch(line)
	if m == nil {
		return false, false
	}
	parts := splitKey(m[1])
	isTarget = !strings.HasPrefix(strings.TrimSpace(line), "[[") &&
		len(parts) >= len(prefix) && slices.Equal(parts[:len(prefix)], prefix)
	return true, isTarget
}

func isRedundantBlankAfterRemoval(justRemoved bool, line string, out []string) bool {
	if !justRemoved || strings.TrimSpace(line) != "" {
		return false
	}
	return len(out) == 0 || strings.TrimSpace(out[len(out)-1]) == ""
}

func joinTrimmedTOMLLines(out []string) string {
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}
