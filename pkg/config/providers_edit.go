// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/rrmcguinness/modenv/pkg/modenv"
)

// SecretScope is the scope of a workspace's own secrets
// (secrets.URN): its settings folder's name, <name>-<hash8>; "global"
// for none.
func SecretScope(prefixDir, workspace string) string {
	if workspace == "" {
		return "global"
	}
	return filepath.Base(WorkspaceSettingsDir(prefixDir, workspace))
}

// Vault is the user's secrets (spec_039_secrets): their values in the
// OS store, their names beside the settings.
func Vault(prefixDir string) secrets.Vault {
	dir := ConfigDir(prefixDir)
	return secrets.Vault{Store: secrets.Default(dir), Index: filepath.Join(dir, "secret-names.toml")}
}

// secretName is the stored secret's name for a provider's key in a scope.
func secretName(prefixDir, workspace, provider string) string {
	if workspace == "" {
		return "global/llm." + provider + ".api_key"
	}
	return "workspace/" + filepath.Base(WorkspaceSettingsDir(prefixDir, workspace)) + "/llm." + provider + ".api_key"
}

// SetAPIKey stores key in the OS store and makes the scope's settings file
// refer to it. It returns the file written.
func SetAPIKey(prefixDir, workspace, provider, key string) (string, error) {
	if !knownProvider(provider) {
		return "", fmt.Errorf("%q takes no API key (one of %s)", provider, strings.Join(KeyedProviders, ", "))
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", errors.New("the key is empty")
	}
	dir := scopeDir(prefixDir, workspace)
	if err := guardTestWrite(dir); err != nil {
		return "", err
	}
	name := secretName(prefixDir, workspace, provider)
	undo, err := storeSecret(prefixDir, name, key)
	if err != nil {
		return "", err
	}
	ref := secrets.Ref(name)
	path, err := editConfigFile(dir,
		func(doc string) string { return setTOMLKey(doc, "llm."+provider, "api_key", strconv.Quote(ref)) },
		func(check map[string]any) error {
			if lookup(check, "llm", provider, "api_key") != ref {
				return fmt.Errorf("could not set [llm.%s] api_key", provider)
			}
			return nil
		})
	if err != nil {
		undo()
	}
	return path, err
}

// storeSecret stores value under name, and returns how to put back what
// was there (or nothing) if the settings file can't then be written.
func storeSecret(prefixDir, name, value string) (undo func(), err error) {
	store := secrets.Default(ConfigDir(prefixDir))
	old, getErr := store.Get(name)
	if err := store.Set(name, value); err != nil {
		return nil, err
	}
	return func() {
		if getErr == nil {
			store.Set(name, old)
		} else if errors.Is(getErr, secrets.ErrNotFound) {
			store.Delete(name)
		}
	}, nil
}

// SecureAPIKey moves a provider's key written in the scope's file (plain
// or modenv's xor:) into the OS store, leaving a reference. It returns the
// file written.
func SecureAPIKey(prefixDir, workspace, provider string) (string, error) {
	if !knownProvider(provider) {
		return "", fmt.Errorf("%q takes no API key", provider)
	}
	raw, err := readTOML(filepath.Join(scopeDir(prefixDir, workspace), ".env.toml"))
	if err != nil {
		return "", err
	}
	v := str(lookup(raw, "llm", provider, "api_key"))
	switch keySource(v) {
	case KeyPlain:
	case KeyObfuscated:
		if v, err = modenv.DecryptSecret(v); err != nil {
			return "", fmt.Errorf("reading the obfuscated [llm.%s] api_key: %w", provider, err)
		}
	default:
		return "", fmt.Errorf("the settings file has no [llm.%s] api_key to move", provider)
	}
	return SetAPIKey(prefixDir, workspace, provider, v)
}

// RemoveAPIKey removes the scope's key for provider: from the file, and from
// the OS store when the file referred to it. A workspace then uses the
// global key again.
func RemoveAPIKey(prefixDir, workspace, provider string) (string, error) {
	if !knownProvider(provider) {
		return "", fmt.Errorf("%q takes no API key", provider)
	}
	dir := scopeDir(prefixDir, workspace)
	raw, err := readTOML(filepath.Join(dir, ".env.toml"))
	if err != nil {
		return "", err
	}
	path, err := editConfigFile(dir,
		func(doc string) string { return removeTOMLKey(doc, "llm."+provider, "api_key") },
		func(check map[string]any) error {
			if lookup(check, "llm", provider, "api_key") != nil {
				return fmt.Errorf("could not remove [llm.%s] api_key", provider)
			}
			return nil
		})
	if err != nil {
		return "", err
	}
	// The file first: a secret left behind is harmless, a reference to
	// one that's gone isn't.
	if name, ok := secrets.ParseRef(str(lookup(raw, "llm", provider, "api_key"))); ok {
		if err := secrets.Default(ConfigDir(prefixDir)).Delete(name); err != nil {
			return path, err
		}
	}
	return path, nil
}

// ProviderAuth is how a provider signs in: Method "api_key" ("" too), "adc"
// (Gemini, or Claude, on Vertex AI with Application Default Credentials,
// in ProjectID and Location) or "oauth", an account sign-in: Gemini with a
// Google account (on Vertex AI, in ProjectID and Location), Claude with
// the `ant auth login` profile named by Profile (else ant's active one),
// Bedrock with an AWS IAM Identity Center sign-in for Profile, Azure with
// Entra ID ("entra" too). Empty fields are removed, so the environment's
// or the global settings' apply.
type ProviderAuth struct {
	Method    string
	ProjectID string
	Location  string
	Profile   string
}

// authMethods are the sign-in methods each provider takes besides an API
// key (access keys, for Bedrock): Google Cloud's Application Default
// Credentials (Gemini, and Claude on Vertex AI) and an account sign-in,
// OAuth or the ChatGPT plan.
var authMethods = map[string][]string{
	"openai":    {"chatgpt"},
	"gemini":    {AuthADC, AuthOAuth},
	"anthropic": {AuthOAuth, AuthADC},
	"bedrock":   {AuthOAuth},
	"azure":     {AuthOAuth, AuthEntra},
}

// AuthMethods are the sign-in methods provider takes besides an API key,
// for the forms and the CLI's help.
func AuthMethods(provider string) []string { return slices.Clone(authMethods[provider]) }

func (a ProviderAuth) check(provider string) error {
	if a.Method == "" || a.Method == AuthAPIKey {
		return nil
	}
	if slices.Contains(authMethods[provider], a.Method) {
		if strings.ContainsAny(a.Profile, `/\`) {
			return fmt.Errorf("%q isn't a profile name", a.Profile)
		}
		return nil
	}
	if m := authMethods[provider]; len(m) > 0 {
		return fmt.Errorf("%s signs in with api_key or %s, not %q", provider, strings.Join(m, " or "), a.Method)
	}
	return fmt.Errorf("%s signs in with an API key only, not %q", provider, a.Method)
}

// edits are the settings a ProviderAuth writes for provider ("" removes).
func (a ProviderAuth) edits(provider string) []settingEdit {
	table := "llm." + provider
	method := a.Method
	if method == AuthAPIKey {
		method = ""
	}
	e := []settingEdit{{table, "auth", method}}
	switch {
	case a.Method == AuthADC, a.Method == AuthOAuth && provider == "gemini":
		e = append(e, settingEdit{table, "project_id", a.ProjectID}, settingEdit{table, "location", a.Location})
	case a.Method == AuthOAuth && (provider == "anthropic" || provider == "bedrock"):
		e = append(e, settingEdit{table, "profile", a.Profile})
	}
	return e
}

// settingEdit sets [table] key = value in a settings file ("" removes it).
type settingEdit struct{ table, key, value string }

// editSettings applies edits to a scope's file in one write, checking each.
func editSettings(prefixDir, workspace string, edits []settingEdit) (string, error) {
	return editConfigFile(scopeDir(prefixDir, workspace),
		func(doc string) string {
			for _, e := range edits {
				if e.value == "" {
					doc = removeTOMLKey(doc, e.table, tomlKey(e.key))
				} else {
					doc = setTOMLKey(doc, e.table, tomlKey(e.key), strconv.Quote(e.value))
				}
			}
			return doc
		},
		func(check map[string]any) error {
			for _, e := range edits {
				got := lookup(check, append(strings.Split(e.table, "."), e.key)...)
				if (e.value == "" && got != nil) || (e.value != "" && got != e.value) {
					return fmt.Errorf("could not set [%s] %s", e.table, e.key)
				}
			}
			return nil
		})
}

// SetAuth sets how provider signs in, in a scope. It returns the file
// written.
func SetAuth(prefixDir, workspace, provider string, a ProviderAuth) (string, error) {
	if _, signsIn := authMethods[provider]; !knownProvider(provider) && !signsIn {
		return "", fmt.Errorf("unknown provider %q (%s, bedrock, azure)", provider, strings.Join(KeyedProviders, ", "))
	}
	a.trim()
	if err := a.check(provider); err != nil {
		return "", err
	}
	return editSettings(prefixDir, workspace, a.edits(provider))
}

func (a *ProviderAuth) trim() {
	a.Method, a.ProjectID, a.Location, a.Profile = strings.TrimSpace(a.Method), strings.TrimSpace(a.ProjectID), strings.TrimSpace(a.Location), strings.TrimSpace(a.Profile)
}

// ProviderChoice is what the provider form saves as one change: a scope's
// llm.provider ("" removes it, so a workspace follows the global setting
// again) and Provider's own model (ModelSection's model: each provider
// keeps its own, so switching back finds it; "" removes it, for the
// provider's default; with no provider, or naming another provider's
// model, it's blitz.default_model), how Provider signs in (Auth; nil
// leaves it as it is), unless Key is "", a new API key for Provider and,
// for the api provider, its settings (API; nil leaves them as they are).
type ProviderChoice struct {
	Provider string
	Model    string
	Key      string
	Auth     *ProviderAuth
	API      *APIProviderSettings
	// KeepDefault saves the provider's sign-in alone: the provider and
	// model in use stay as they are (spec_061_models MOD-40).
	KeepDefault bool
}

// SetProvider saves a ProviderChoice in a scope as one change: everything
// is checked before anything is written, the key goes to the OS store, and
// the file is written once. It returns the file written.
func SetProvider(prefixDir, workspace string, c ProviderChoice) (string, error) {
	c.Model, c.Key = strings.TrimSpace(c.Model), strings.TrimSpace(c.Key)
	if err := validateProviderChoice(c); err != nil {
		return "", err
	}
	edits, err := providerChoiceEdits(c)
	if err != nil {
		return "", err
	}
	authEdits, err := providerAuthEdits(c)
	if err != nil {
		return "", err
	}
	edits = append(edits, authEdits...)
	apiEdits, err := providerAPIEdits(prefixDir, workspace, c)
	if err != nil {
		return "", err
	}
	edits = append(edits, apiEdits...)
	if err := guardTestWrite(scopeDir(prefixDir, workspace)); err != nil {
		return "", err
	}
	undo := func() {}
	if c.Key != "" {
		name := secretName(prefixDir, workspace, c.Provider)
		if undo, err = storeSecret(prefixDir, name, c.Key); err != nil {
			return "", err
		}
		edits = append(edits, settingEdit{"llm." + c.Provider, "api_key", secrets.Ref(name)})
	}
	path, err := editSettings(prefixDir, workspace, edits)
	if err != nil {
		undo()
	}
	return path, err
}

func validateProviderChoice(c ProviderChoice) error {
	if c.Provider != "" && !ValidProvider(c.Provider) {
		return fmt.Errorf("unknown provider %q (%s)", c.Provider, ProviderList())
	}
	keyMismatch := c.Key != "" && !knownProvider(c.Provider)
	authMismatch := c.Auth != nil && !knownProvider(c.Provider) && len(authMethods[c.Provider]) == 0
	if keyMismatch || authMismatch {
		return fmt.Errorf("choose a provider that takes an API key (%s) for the key or sign-in", strings.Join(KeyedProviders, ", "))
	}
	return nil
}

func providerChoiceEdits(c ProviderChoice) ([]settingEdit, error) {
	p, name, prefixed := splitModelRef(c.Model)
	switch {
	case c.KeepDefault: // the sign-in alone (MOD-40)
		if c.Provider == "" {
			return nil, errors.New("a provider is needed to save its sign-in")
		}
		return nil, nil
	case c.Provider == "enterprise":
		model := ""
		if prefixed && p != "enterprise" {
			model = c.Model
		} else if name != "" {
			model = "enterprise/" + name
		}
		return []settingEdit{{"llm", "provider", c.Provider}, {"blitz", "default_model", model}}, nil
	case c.Provider == "" || (prefixed && p != c.Provider):
		return []settingEdit{{"llm", "provider", c.Provider}, {"blitz", "default_model", c.Model}}, nil
	default:
		// The provider's own model, and no scope-wide one over it.
		return []settingEdit{{"llm", "provider", c.Provider}, {ModelSection(c.Provider), "model", name}, {"blitz", "default_model", ""}}, nil
	}
}

func providerAuthEdits(c ProviderChoice) ([]settingEdit, error) {
	if c.Auth == nil {
		return nil, nil
	}
	c.Auth.trim()
	if err := c.Auth.check(c.Provider); err != nil {
		return nil, err
	}
	if c.Key != "" && c.Auth.Method != "" && c.Auth.Method != AuthAPIKey {
		return nil, fmt.Errorf("an API key is for signing in with api_key, not %s", c.Auth.Method)
	}
	return c.Auth.edits(c.Provider), nil
}

func providerAPIEdits(prefixDir, workspace string, c ProviderChoice) ([]settingEdit, error) {
	if c.API == nil {
		return nil, nil
	}
	if c.Provider != "api" {
		return nil, errors.New("the api provider's settings need provider api")
	}
	raw, err := readTOML(filepath.Join(scopeDir(prefixDir, workspace), ".env.toml"))
	if err != nil {
		return nil, err
	}
	return c.API.edits(raw)
}

// ReadSettingsFile returns a scope's settings file and its text ("" when it
// doesn't exist yet).
func ReadSettingsFile(prefixDir, workspace string) (string, string, error) {
	dir := scopeDir(prefixDir, workspace)
	if dir == "" {
		return "", "", errors.New("no settings directory")
	}
	path := filepath.Join(dir, ".env.toml")
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	return path, string(b), nil
}

// WriteSettingsFile replaces a scope's settings file with text, after
// checking that it's valid TOML that fits Blitz's settings. It returns the
// file written and warnings: keys Blitz doesn't know (likely typos), and
// API keys written in plain text.
func WriteSettingsFile(prefixDir, workspace, text string) (string, []string, error) {
	var warnings []string
	for _, p := range CheckSettings(text) {
		if p.Error {
			return "", nil, fmt.Errorf("not saved: %s", p)
		}
		warnings = append(warnings, p.String())
	}
	path, err := editConfigFile(scopeDir(prefixDir, workspace), func(string) string { return text }, func(map[string]any) error { return nil })
	return path, warnings, err
}
