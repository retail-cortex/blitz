// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/config"
)

// Environment variable names used to deliver short-lived OAuth 2.0 access
// tokens and scoped loopback TokenBroker leases to sandboxed plugin processes
// (Implements: OAUTH-11).
const (
	// OAuthTokensEnvVar carries a JSON object mapping declared OAuth provider
	// IDs to short-lived access token payloads.
	OAuthTokensEnvVar = "BLITZ_OAUTH_TOKENS"
	// OAuthTokenURLEnvVar carries the loopback TokenBroker endpoint URL
	// (http://127.0.0.1:<port>/oauth/token) for long-running plugins and
	// network-enabled micro-CLIs.
	OAuthTokenURLEnvVar = "BLITZ_OAUTH_TOKEN_URL"
	// OAuthBrokerTokenEnvVar carries the per-run bearer lease token used to
	// authenticate requests to OAuthTokenURLEnvVar.
	OAuthBrokerTokenEnvVar = "BLITZ_OAUTH_BROKER_TOKEN"
)

// OAuthRequirement declares an OAuth 2.0 provider credential requested by a
// plugin under [[oauth]] in plugin.toml (Implements: OAUTH-09, OAUTH-10).
type OAuthRequirement struct {
	Provider string   `toml:"provider"`
	Scopes   []string `toml:"scopes,omitempty"`
	Required bool     `toml:"required,omitempty"`
	Reason   string   `toml:"reason,omitempty"`
}

// oauthHeaderPlaceholderRE matches {oauth:<provider>} templates inside HTTP
// MCP server or HTTP hook headers (Implements: OAUTH-09, OAUTH-11).
var oauthHeaderPlaceholderRE = regexp.MustCompile(`\{oauth:([^}]*)\}`)

// ExtractOAuthHeaderProviders returns the unique provider tokens referenced via
// {oauth:<provider>} placeholders across headers, in deterministic order.
// Implements: OAUTH-09, OAUTH-11
func ExtractOAuthHeaderProviders(headers map[string]string) []string {
	if len(headers) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, k := range slices.Sorted(maps.Keys(headers)) {
		for _, match := range oauthHeaderPlaceholderRE.FindAllStringSubmatch(headers[k], -1) {
			id := match[1]
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

// OAuthByProvider returns a map from provider ID to its declared
// OAuthRequirement in plugin.toml (Implements: OAUTH-09).
func (p *Plugin) OAuthByProvider() map[string]OAuthRequirement {
	if p == nil || len(p.OAuth) == 0 {
		return nil
	}
	out := make(map[string]OAuthRequirement, len(p.OAuth))
	for _, req := range p.OAuth {
		out[req.Provider] = req
	}
	return out
}

// summaryLine formats an OAuth requirement for plugin install and trust review
// summaries so users see provider access, scopes, and reasons up front
// (Implements: OAUTH-10).
func (r OAuthRequirement) summaryLine() string {
	kind := "optional"
	if r.Required {
		kind = "required"
	}
	parts := []string{kind}
	if len(r.Scopes) > 0 {
		parts = append(parts, "scopes: "+strings.Join(r.Scopes, ", "))
	}
	line := fmt.Sprintf("OAuth access: %s (%s)", r.Provider, strings.Join(parts, "; "))
	if reason := strings.TrimSpace(r.Reason); reason != "" {
		line += " — " + reason
	}
	return line
}

// validatePluginOAuth enforces OAUTH-09 across plugin.toml, cli.toml,
// hooks.toml, and mcp.toml: valid provider IDs, no duplicate entries, no
// sub-manifest references to undeclared providers, and network = true for
// micro-CLI commands declaring oauth.
// Implements: OAUTH-09
func validatePluginOAuth(p *Plugin) error {
	declared, err := validateDeclaredOAuth(p.OAuth)
	if err != nil {
		return err
	}
	if err := validateCLIOAuth(p.CLI, declared); err != nil {
		return err
	}
	if err := validateHooksOAuth(p.Hooks, declared); err != nil {
		return err
	}
	return validateMCPOAuth(p.MCP, declared)
}

func validateDeclaredOAuth(reqs []OAuthRequirement) (map[string]OAuthRequirement, error) {
	declared := make(map[string]OAuthRequirement, len(reqs))
	for _, req := range reqs {
		if !config.ValidOAuthProviderID(req.Provider) {
			return nil, fmt.Errorf("%s: oauth provider %q is not a valid provider ID", Manifest, req.Provider)
		}
		if _, dup := declared[req.Provider]; dup {
			return nil, fmt.Errorf("%s: duplicate oauth provider %q", Manifest, req.Provider)
		}
		for _, scope := range req.Scopes {
			if strings.TrimSpace(scope) == "" {
				return nil, fmt.Errorf("%s: oauth provider %q contains an empty scope", Manifest, req.Provider)
			}
		}
		declared[req.Provider] = req
	}
	return declared, nil
}

func validateCLIOAuth(cli *CLISpec, declared map[string]OAuthRequirement) error {
	if cli == nil {
		return nil
	}
	for _, cmd := range cli.Commands {
		if len(cmd.OAuth) == 0 {
			continue
		}
		if !cmd.Network {
			return fmt.Errorf("%s: command %q declares oauth %v with network = false (oauth requires network = true)", CLIFile, cmd.Name, cmd.OAuth)
		}
		if err := validateOAuthRefList(fmt.Sprintf("%s: command %q", CLIFile, cmd.Name), cmd.OAuth, declared); err != nil {
			return err
		}
	}
	return nil
}

func validateHooksOAuth(hooks config.HooksConfig, declared map[string]OAuthRequirement) error {
	byEvent := hooks.ByEvent()
	for _, event := range slices.Sorted(maps.Keys(byEvent)) {
		for _, h := range byEvent[event] {
			scope := fmt.Sprintf("%s: %s hook %q", HooksFile, event, h.Describe())
			if err := validateOAuthRefList(scope, h.OAuth, declared); err != nil {
				return err
			}
			if err := validateHeaderOAuthRefs(scope, h.Headers, h.OAuth); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateMCPOAuth(servers []config.MCPServerConfig, declared map[string]OAuthRequirement) error {
	for _, s := range servers {
		scope := fmt.Sprintf("%s: server %q", MCPFile, s.Name)
		if err := validateOAuthRefList(scope, s.OAuth, declared); err != nil {
			return err
		}
		if err := validateHeaderOAuthRefs(scope, s.Headers, s.OAuth); err != nil {
			return err
		}
	}
	return nil
}

func validateOAuthRefList(scope string, refs []string, declared map[string]OAuthRequirement) error {
	seen := make(map[string]struct{}, len(refs))
	for _, id := range refs {
		if !config.ValidOAuthProviderID(id) {
			return fmt.Errorf("%s: invalid oauth provider ID %q", scope, id)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("%s: duplicate oauth provider %q", scope, id)
		}
		seen[id] = struct{}{}
		if _, ok := declared[id]; !ok {
			return fmt.Errorf("%s: references undeclared oauth provider %q (declare it under [[oauth]] in %s)", scope, id, Manifest)
		}
	}
	return nil
}

func validateHeaderOAuthRefs(scope string, headers map[string]string, allowed []string) error {
	for _, id := range ExtractOAuthHeaderProviders(headers) {
		if !config.ValidOAuthProviderID(id) {
			return fmt.Errorf("%s: header references invalid oauth provider ID %q", scope, id)
		}
		if !slices.Contains(allowed, id) {
			return fmt.Errorf("%s: header references {oauth:%s} which is not listed in oauth", scope, id)
		}
	}
	return nil
}

// filterOAuthMetadata returns the scopes and required flags restricted strictly
// to providers declared by a hook or MCP server (Implements: OAUTH-09, OAUTH-11).
func filterOAuthMetadata(declared map[string]OAuthRequirement, providers []string) (map[string][]string, map[string]bool) {
	if len(providers) == 0 {
		return nil, nil
	}
	scopes := make(map[string][]string, len(providers))
	required := make(map[string]bool, len(providers))
	for _, id := range providers {
		if req, ok := declared[id]; ok {
			scopes[id] = slices.Clone(req.Scopes)
			required[id] = req.Required
		} else {
			required[id] = true
		}
	}
	return scopes, required
}
