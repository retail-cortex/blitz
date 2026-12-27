// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/config"
)

// Plugin index access levels, bounds, and runtime environment variables
// (Implements: PIDX-11, PIDX-12, PIDX-13).
const (
	// IndexAccessRead grants read-only search/graph query access to a plugin's
	// isolated index namespace.
	IndexAccessRead = "read"
	// IndexAccessWrite grants incremental upsert/delete access to a plugin's
	// isolated index namespace.
	IndexAccessWrite = "write"

	// MaxPluginIndexDocs is the upper bound on [index] max_docs in plugin.toml.
	MaxPluginIndexDocs = 500000

	// IndexURLEnvVar carries the loopback PluginIndexBroker base URL
	// (http://127.0.0.1:<port>) for network-enabled micro-CLIs and MCP servers.
	IndexURLEnvVar = "BLITZ_INDEX_URL"
	// IndexSocketEnvVar carries the per-lease Unix domain socket path for
	// offline (network = false) POSIX micro-CLIs.
	IndexSocketEnvVar = "BLITZ_INDEX_SOCKET"
	// IndexBrokerTokenEnvVar carries the per-run bearer lease token used to
	// authenticate requests to PluginIndexBroker.
	IndexBrokerTokenEnvVar = "BLITZ_INDEX_BROKER_TOKEN"
	// IndexNamespaceEnvVar carries the canonical URN namespace assigned to
	// the plugin (urn:blitz:plugins:<name>).
	IndexNamespaceEnvVar = "BLITZ_INDEX_NAMESPACE"
)

// IndexCapability declares search and/or knowledge-graph indexing capabilities
// under [index] in plugin.toml (Implements: PIDX-11).
type IndexCapability struct {
	Search     bool   `toml:"search,omitempty"`
	Graph      bool   `toml:"graph,omitempty"`
	Embeddings bool   `toml:"embeddings,omitempty"`
	MaxDocs    int    `toml:"max_docs,omitempty"`
	Reason     string `toml:"reason,omitempty"`
}

// Enabled reports whether c enables at least search or graph indexing
// (Implements: PIDX-11).
func (c *IndexCapability) Enabled() bool {
	return c != nil && (c.Search || c.Graph)
}

// IndexAccessFlags parses a validated sub-manifest index access slice into
// allowRead and allowWrite booleans (Implements: PIDX-11, PIDX-12).
func IndexAccessFlags(access []string) (allowRead, allowWrite bool) {
	for _, level := range access {
		switch level {
		case IndexAccessRead:
			allowRead = true
		case IndexAccessWrite:
			allowWrite = true
		}
	}
	return allowRead, allowWrite
}

// summaryLine formats an [index] capability declaration for plugin install and
// trust review summaries (Implements: PIDX-11).
func (c *IndexCapability) summaryLine() string {
	var kinds []string
	if c.Search {
		kinds = append(kinds, "search")
	}
	if c.Graph {
		kinds = append(kinds, "graph")
	}
	var details []string
	if c.Embeddings {
		details = append(details, "embeddings")
	}
	if c.MaxDocs > 0 {
		details = append(details, fmt.Sprintf("max_docs: %d", c.MaxDocs))
	}
	line := "Index access: " + strings.Join(kinds, ", ")
	if len(details) > 0 {
		line += " (" + strings.Join(details, "; ") + ")"
	}
	if reason := strings.TrimSpace(c.Reason); reason != "" {
		line += " — " + reason
	}
	return line
}

// validatePluginIndex enforces PIDX-11 across plugin.toml, cli.toml,
// hooks.toml, and mcp.toml: valid max_docs bounds, valid access levels
// ("read", "write"), no duplicates, and no sub-manifest index privilege
// escalation without [index] declaring search = true or graph = true.
// Implements: PIDX-11
func validatePluginIndex(p *Plugin) error {
	if p.Index != nil {
		if p.Index.MaxDocs < 0 || p.Index.MaxDocs > MaxPluginIndexDocs {
			return fmt.Errorf("%s: [index] max_docs %d must be between 0 and %d", Manifest, p.Index.MaxDocs, MaxPluginIndexDocs)
		}
	}
	if err := validateCLIIndex(p.CLI, p.Index); err != nil {
		return err
	}
	if err := validateHooksIndex(p.Hooks, p.Index); err != nil {
		return err
	}
	return validateMCPIndex(p.MCP, p.Index)
}

func validateCLIIndex(cli *CLISpec, cap *IndexCapability) error {
	if cli == nil {
		return nil
	}
	for _, cmd := range cli.Commands {
		scope := fmt.Sprintf("%s: command %q", CLIFile, cmd.Name)
		if err := validateIndexAccessList(scope, cmd.Index, cap); err != nil {
			return err
		}
	}
	return nil
}

func validateHooksIndex(hooks config.HooksConfig, cap *IndexCapability) error {
	byEvent := hooks.ByEvent()
	for _, event := range slices.Sorted(maps.Keys(byEvent)) {
		for _, h := range byEvent[event] {
			scope := fmt.Sprintf("%s: %s hook %q", HooksFile, event, h.Describe())
			if err := validateIndexAccessList(scope, h.Index, cap); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateMCPIndex(servers []config.MCPServerConfig, cap *IndexCapability) error {
	for _, s := range servers {
		scope := fmt.Sprintf("%s: server %q", MCPFile, s.Name)
		if err := validateIndexAccessList(scope, s.Index, cap); err != nil {
			return err
		}
	}
	return nil
}

func validateIndexAccessList(scope string, access []string, cap *IndexCapability) error {
	if len(access) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(access))
	for _, level := range access {
		if level != IndexAccessRead && level != IndexAccessWrite {
			return fmt.Errorf("%s: invalid index access level %q (allowed: %q, %q)", scope, level, IndexAccessRead, IndexAccessWrite)
		}
		if _, dup := seen[level]; dup {
			return fmt.Errorf("%s: duplicate index access level %q", scope, level)
		}
		seen[level] = struct{}{}
	}
	if !cap.Enabled() {
		return fmt.Errorf("%s: declares index access %v without [index] search = true or graph = true in %s", scope, access, Manifest)
	}
	return nil
}
