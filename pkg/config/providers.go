// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/rrmcguinness/modenv/pkg/modenv"
)

// Settings come in two scopes: the global file (~/.blitz/.env.toml) and,
// for each workspace, an overlay kept in the user's own directory
// (~/.blitz/workspaces/<name>-<hash>/.env.toml), never in the workspace:
// a repository can't change or redirect the user's keys. API keys are
// stored in the OS keychain and the files hold "keychain:<name>" references
// (package secrets); config resolves them when it loads.

// KeyedProviders are the providers that take an API key.
var KeyedProviders = []string{"gemini", "anthropic", "openai"}

// CloudProviders are the providers whose credentials come from their
// cloud's chain: Claude on Bedrock and on Vertex AI, and models on Azure.
var CloudProviders = []string{"bedrock", "azure", "vertex-anthropic"}

// Providers are the values llm.provider takes, the one list of them.
var Providers = []string{"gemini", "anthropic", "openai", "ollama", "bedrock", "azure", "vertex-anthropic", "api", "enterprise", "antigravity", "claude-acp"}

// ValidProvider reports whether p is a provider Blitz can use.
func ValidProvider(p string) bool { return slices.Contains(Providers, p) }

// ProviderList names the providers, for errors: "gemini, …, or api".
func ProviderList() string {
	n := len(Providers)
	return strings.Join(Providers[:n-1], ", ") + " or " + Providers[n-1]
}

// keyEnv are the environment variables each provider's key can come from.
var keyEnv = map[string][]string{
	"gemini":    {"GEMINI_API_KEY", "GOOGLE_API_KEY"},
	"anthropic": {"ANTHROPIC_API_KEY"},
	"openai":    {"OPENAI_API_KEY"},
}

// WorkspaceSettingsDir is where the workspace's own settings live, inside
// the global settings directory (prefixDir as for Load): readable
// ("shop-1a2b3c4d") and unique per directory.
func WorkspaceSettingsDir(prefixDir, workspace string) string {
	root := ConfigDir(prefixDir)
	if root == "" || workspace == "" {
		return ""
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	sum := sha256.Sum256([]byte(abs))
	name := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(filepath.Base(abs), "-")
	return filepath.Join(root, "workspaces", name+"-"+hex.EncodeToString(sum[:4]))
}

// WorkspaceScratchDir returns the workspace-scoped scratches directory
// (~/.blitz/workspaces/<id>/scratches/) for workspace, or "" if invalid.
func WorkspaceScratchDir(prefixDir, workspace string) string {
	dir := WorkspaceSettingsDir(prefixDir, workspace)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "scratches")
}

// GlobalScratchDir returns the global scratches directory
// (~/.blitz/scratches/ by default, or override if non-empty).
func GlobalScratchDir(prefixDir, override string) string {
	if override != "" {
		return filepath.Clean(override)
	}
	root := ConfigDir(prefixDir)
	if root == "" {
		return ""
	}
	return filepath.Join(root, "scratches")
}

// LoadWorkspace is Load with the workspace's own settings over the global
// ones. It doesn't set Tools.WorkspaceDir: the caller does.
func LoadWorkspace(prefixDir, workspace string) (*Config, error) {
	return load(prefixDir, workspace)
}

// overlay decodes the workspace's settings file over cfg, if there is one.
func overlay(cfg *Config, prefixDir, workspace string) error {
	dir := WorkspaceSettingsDir(prefixDir, workspace)
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, ".env.toml")
	// A list the workspace sets would replace the global one: its
	// permission rules and external sandbox paths add to the global ones
	// instead (with read_only_paths winning over allowed_paths on overlap).
	// Its MCP servers add to the global ones in the same way. Which
	// organization Blitz connects to isn't a workspace's to say.
	global, globalMCP, globalSandbox, enterprise, globalScratchDir := cfg.Permissions, cfg.MCP, cfg.Sandbox, cfg.Enterprise, cfg.Scratches.GlobalDir
	globalPluginSettings := cfg.Plugins.Settings
	globalToolchain := cfg.Toolchain
	globalOAuth := cfg.OAuth
	globalVoice := cfg.Voice
	cfg.Permissions, cfg.MCP = PermissionsConfig{}, MCPConfig{}
	cfg.Sandbox.AllowedPaths, cfg.Sandbox.ReadOnlyPaths = nil, nil
	cfg.Plugins.Settings = nil
	cfg.Toolchain = ToolchainConfig{}
	cfg.OAuth = OAuthConfig{}
	defer func() {
		cfg.Enterprise = enterprise
		cfg.Scratches.GlobalDir = globalScratchDir
		cfg.OAuth = globalOAuth
		cfg.Voice = globalVoice // VOX-04: even hand-written overlays cannot enable voice.
	}()
	md, err := decodeSettings(path, cfg)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		cfg.Permissions, cfg.MCP = global, globalMCP
		cfg.Sandbox.AllowedPaths, cfg.Sandbox.ReadOnlyPaths = globalSandbox.AllowedPaths, globalSandbox.ReadOnlyPaths
		cfg.Plugins.Settings = globalPluginSettings
		cfg.Toolchain = globalToolchain
		return fmt.Errorf("the workspace's settings: %w", err)
	default:
		cfg.Warnings = append(cfg.Warnings, unknownSettings(path, md)...)
		if md.IsDefined("enterprise") {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("%s: [enterprise] is ignored here: only the global settings connect to an organization", path))
		}
		if md.IsDefined("oauth") {
			// Workspace overlays must never define or override OAuth providers (Implements: OAUTH-04).
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("%s: [oauth] is ignored here: OAuth providers may only be configured in global settings", path))
		}
	}
	cfg.Plugins.Settings = mergePluginSettings(globalPluginSettings, cfg.Plugins.Settings)
	cfg.Permissions = global.Merge(cfg.Permissions)
	cfg.MCP.Servers = mergeMCP(globalMCP.Servers, cfg.MCP.Servers, cfg.MCP.Off)
	cfg.Sandbox.AllowedPaths, cfg.Sandbox.ReadOnlyPaths = MergeSandboxPaths(
		workspace,
		globalSandbox.AllowedPaths, globalSandbox.ReadOnlyPaths,
		cfg.Sandbox.AllowedPaths, cfg.Sandbox.ReadOnlyPaths,
	)
	cfg.Toolchain = globalToolchain.Merge(cfg.Toolchain)
	return nil
}

// mergeMCP is the servers a workspace runs: the global ones (those it
// turned off disabled, OffHere), then its own; one of its own with a
// global one's name stands in for it there.
func mergeMCP(global, own []MCPServerConfig, off []string) []MCPServerConfig {
	out := make([]MCPServerConfig, 0, len(global)+len(own))
	for _, g := range global {
		if slices.ContainsFunc(own, func(s MCPServerConfig) bool { return s.Name == g.Name }) {
			continue
		}
		if slices.Contains(off, g.Name) {
			g.Disabled, g.OffHere = true, true
		}
		out = append(out, g)
	}
	for _, s := range own {
		s.Scope = MCPScopeWorkspace
		out = append(out, s)
	}
	return out
}

// resolveSecrets replaces keychain references (and modenv's xor: values)
// in every credential the settings hold (the providers' API keys, Azure's
// included, the web search key, and OAuth provider client secrets) with
// the secrets themselves. A secret that can't be read leaves the key
// empty, so the environment or the model's own error takes over
// (Implements: OAUTH-12).
func resolveSecrets(cfg *Config, store secrets.Store) {
	for _, p := range cfg.credentials() {
		*p = resolveSecretValue(*p, store)
	}
	for id, p := range cfg.OAuth.Providers {
		if p.ClientSecret == "" {
			continue
		}
		p.ClientSecret = resolveSecretValue(p.ClientSecret, store)
		cfg.OAuth.Providers[id] = p
	}
}

func resolveSecretValue(v string, store secrets.Store) string {
	if name, ok := secrets.ParseRef(v); ok {
		resolved, err := store.Get(name)
		if err != nil {
			return ""
		}
		return resolved
	}
	if strings.HasPrefix(v, "xor:") {
		if resolved, err := modenv.DecryptSecret(v); err == nil {
			return resolved
		}
	}
	return v
}

// RealtimeKey resolves only the global API key slot or environment (VOX-81,
// CFG-45c/d). No command, arbitrary keychain reference or plan credential.
func RealtimeKey(prefixDir string) string {
	dir := ConfigDir(prefixDir)
	raw, err := readTOML(filepath.Join(dir, ".env.toml"))
	if err != nil {
		return ""
	}
	saved := str(lookup(raw, "llm", "openai", "api_key"))
	name := secretName(prefixDir, "", "openai")
	if saved == secrets.Ref(name) {
		if key, err := secrets.Default(dir).Get(name); err == nil && strings.TrimSpace(key) != "" {
			return strings.TrimSpace(key)
		}
	}
	return strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
}

// KeySource says where a provider's key comes from.
type KeySource string

// Where a key can come from, as Describe reports it.
const (
	KeyNone        KeySource = "none"
	KeyKeychain    KeySource = "keychain"    // a reference to the OS store
	KeyPlain       KeySource = "plain"       // written in the file as is
	KeyObfuscated  KeySource = "obfuscated"  // modenv's xor: (not encryption)
	KeyEnvironment KeySource = "environment" // an environment variable
	KeyInherited   KeySource = "inherited"   // a workspace using the global key
)

// ProviderInfo describes a provider's settings in one scope, without its key.
type ProviderInfo struct {
	Name      string
	KeySource KeySource
	// KeyMissing means the file names a stored secret that isn't there.
	KeyMissing bool
	BaseURL    string
	Model      string
	// Auth is how the provider signs in, as set in this scope ("" when not:
	// an API key, or a workspace following the global setting), with its
	// Vertex AI project and location (adc) or ant profile (oauth).
	Auth      string
	ProjectID string
	Location  string
	Profile   string
}

// ScopeInfo describes the settings in one scope (workspace "" is global).
type ScopeInfo struct {
	Path         string // the settings file (it may not exist yet)
	Provider     string // llm.provider as set in this scope ("" if not)
	DefaultModel string // blitz.default_model as set in this scope
	Providers    []ProviderInfo
	SecretStore  string // where keys go
	// API is the api provider's settings, header values withheld.
	API APIProviderInfo
	// Models are each provider's own model as this scope sets it
	// (ModelSection's model), by provider.
	Models map[string]string
	// Active are the active providers as this scope lists them (none:
	// every one set up), and MenuModels each provider's models for the
	// menus (spec_061_models MOD-40, MOD-42).
	Active     []string
	MenuModels map[string][]string
	// Tiers is the [tiers] configuration as this scope sets it (Implements: TIER-01).
	Tiers TiersConfig
}

// ModelSection is the settings table holding provider's own model:
// llm.<provider>, Claude on Vertex AI using anthropic's.
func ModelSection(provider string) string {
	if provider == "vertex-anthropic" {
		provider = "anthropic"
	}
	if provider == "claude-acp" {
		return "llm.claude_acp"
	}
	return "llm." + provider
}

// modelProviders are the providers with a model of their own.
var modelProviders = []string{"gemini", "anthropic", "vertex-anthropic", "openai", "ollama", "bedrock", "azure", "api", "antigravity", "claude-acp"}

// splitModelRef splits "provider/model" as the runtime does
// (runtime.ParseModelRef): a prefix counts only when it's a provider.
func splitModelRef(ref string) (provider, name string, prefixed bool) {
	if p, rest, ok := strings.Cut(ref, "/"); ok && rest != "" && ValidProvider(strings.ToLower(p)) {
		return strings.ToLower(p), rest, true
	}
	return "", ref, false
}

// Describe reports the settings of a scope: what the file sets, and for
// each provider where its key comes from.
func Describe(prefixDir, workspace string) (ScopeInfo, error) {
	dir := scopeDir(prefixDir, workspace)
	if dir == "" {
		return ScopeInfo{}, errors.New("no settings directory")
	}
	path := filepath.Join(dir, ".env.toml")
	raw, err := readTOML(path)
	if err != nil {
		return ScopeInfo{}, err
	}
	store := secrets.Default(ConfigDir(prefixDir))
	info := ScopeInfo{
		Path:         path,
		SecretStore:  store.Kind(),
		Provider:     str(lookup(raw, "llm", "provider")),
		Active:       strs(lookup(raw, "llm", "providers")),
		MenuModels:   describeMenuModels(raw),
		DefaultModel: str(lookup(raw, "blitz", "default_model")),
		API:          describeAPI(raw),
		Models:       describeModels(raw),
		Tiers:        describeTiers(raw),
	}
	var global map[string]any
	if workspace != "" {
		global, _ = readTOML(filepath.Join(ConfigDir(prefixDir), ".env.toml"))
	}
	for _, p := range KeyedProviders {
		info.Providers = append(info.Providers, describeProvider(p, workspace, raw, global, store))
	}
	return info, nil
}

func describeMenuModels(raw map[string]any) map[string][]string {
	var menu map[string][]string
	for _, p := range []string{"gemini", "anthropic", "openai", "ollama", "api"} {
		if l := strs(lookup(raw, "llm", p, "models")); len(l) > 0 {
			if menu == nil {
				menu = map[string][]string{}
			}
			menu[p] = l
		}
	}
	return menu
}

func describeProvider(p, workspace string, raw, global map[string]any, store secrets.Store) ProviderInfo {
	pi := ProviderInfo{
		Name:      p,
		BaseURL:   str(lookup(raw, "llm", p, "base_url")),
		Model:     str(lookup(raw, "llm", p, "model")),
		Auth:      str(lookup(raw, "llm", p, "auth")),
		ProjectID: str(lookup(raw, "llm", p, "project_id")),
		Location:  str(lookup(raw, "llm", p, "location")),
		Profile:   str(lookup(raw, "llm", p, "profile")),
	}
	key := str(lookup(raw, "llm", p, "api_key"))
	pi.KeySource = keySource(key)
	if name, ok := secrets.ParseRef(key); ok {
		if _, err := store.Get(name); err != nil {
			pi.KeyMissing = true
		}
	}
	if pi.KeySource == KeyNone {
		switch {
		case workspace != "" && keySource(str(lookup(global, "llm", p, "api_key"))) != KeyNone:
			pi.KeySource = KeyInherited
		case envKey(p) != "":
			pi.KeySource = KeyEnvironment
		}
	}
	return pi
}

func describeModels(raw map[string]any) map[string]string {
	var models map[string]string
	for _, p := range modelProviders {
		if m, _ := lookup(raw, append(strings.Split(ModelSection(p), "."), "model")...).(string); m != "" {
			if models == nil {
				models = map[string]string{}
			}
			models[p] = m
		}
	}
	return models
}

func describeTiers(raw map[string]any) TiersConfig {
	var tc TiersConfig
	tc.Enabled, _ = lookup(raw, "tiers", "enabled").(bool)
	tc.Lightweight = str(lookup(raw, "tiers", "lightweight"))
	tc.Mid = str(lookup(raw, "tiers", "mid"))
	tc.Frontier = str(lookup(raw, "tiers", "frontier"))
	if n, ok := lookup(raw, "tiers", "escalate_after_failures").(int64); ok {
		tc.EscalateAfterFailures = int(n)
	}
	if n, ok := lookup(raw, "tiers", "escalate_budget_pct").(int64); ok {
		tc.EscalateBudgetPct = int(n)
	}
	tc.EdgeCompress, _ = lookup(raw, "tiers", "edge_compress").(bool)
	if n, ok := lookup(raw, "tiers", "edge_compress_bytes").(int64); ok {
		tc.EdgeCompressBytes = int(n)
	}
	tc.VerifyDiff, _ = lookup(raw, "tiers", "verify_diff").(bool)
	if b, ok := lookup(raw, "tiers", "dynamic_effort").(bool); ok {
		tc.DynamicEffort = &b
	}
	return tc
}

func str(v any) string { s, _ := v.(string); return s }

func keySource(v string) KeySource {
	switch {
	case v == "":
		return KeyNone
	case strings.HasPrefix(v, secrets.RefPrefix):
		return KeyKeychain
	case strings.HasPrefix(v, "xor:"):
		return KeyObfuscated
	}
	return KeyPlain
}

func envKey(provider string) string {
	for _, v := range keyEnv[provider] {
		if k := os.Getenv(v); k != "" {
			return k
		}
	}
	return ""
}

func scopeDir(prefixDir, workspace string) string {
	if workspace == "" {
		return ConfigDir(prefixDir)
	}
	return WorkspaceSettingsDir(prefixDir, workspace)
}

func readTOML(path string) (map[string]any, error) {
	m := map[string]any{}
	if _, err := toml.DecodeFile(path, &m); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

func lookup(m map[string]any, path ...string) any {
	var cur any = m
	for _, k := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func knownProvider(p string) bool {
	return slices.Contains(KeyedProviders, p)
}

func mustMap(text string) map[string]any {
	m := map[string]any{}
	_, _ = toml.Decode(text, &m)
	return m
}

// strs is a TOML list of strings as Go's (nil for anything else).
func strs(v any) []string {
	l, _ := v.([]any)
	var out []string
	for _, x := range l {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
