// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"cmp"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/pluginindex"
	"github.com/retail-cortex/blitz/pkg/plugins"
)

// PluginIndexBroker issues and revokes scoped plugin index leases for sandboxed
// plugin micro-CLIs, hooks, and MCP servers (satisfied by *pluginindex.Broker;
// Implements: PIDX-12, PIDX-13).
type PluginIndexBroker interface {
	IssueLease(req pluginindex.LeaseRequest) (pluginindex.IndexLease, error)
	Revoke(leaseID string)
}

func pluginCLIIndexLeaseRequest(plug *plugins.Plugin, cmd plugins.CLICommand) (pluginindex.LeaseRequest, bool) {
	if plug == nil || !plug.Index.Enabled() || len(cmd.Index) == 0 {
		return pluginindex.LeaseRequest{}, false
	}
	allowRead, allowWrite := plugins.IndexAccessFlags(cmd.Index)
	if !allowRead && !allowWrite {
		return pluginindex.LeaseRequest{}, false
	}
	return pluginindex.LeaseRequest{
		Plugin:        plug.Name,
		AllowSearch:   plug.Index.Search,
		AllowGraph:    plug.Index.Graph,
		AllowRead:     allowRead,
		AllowWrite:    allowWrite,
		UseUnixSocket: !cmd.Network,
	}, true
}

func mcpIndexLeaseRequest(c config.MCPServerConfig) (pluginindex.LeaseRequest, bool) {
	if len(c.Index) == 0 || (!c.IndexSearch && !c.IndexGraph) {
		return pluginindex.LeaseRequest{}, false
	}
	allowRead, allowWrite := plugins.IndexAccessFlags(c.Index)
	if !allowRead && !allowWrite {
		return pluginindex.LeaseRequest{}, false
	}
	return pluginindex.LeaseRequest{
		Plugin:        cmp.Or(c.IndexPlugin, c.Name),
		AllowSearch:   c.IndexSearch,
		AllowGraph:    c.IndexGraph,
		AllowRead:     allowRead,
		AllowWrite:    allowWrite,
		UseUnixSocket: false,
	}, true
}

func hookIndexLeaseRequest(h config.HookConfig) (pluginindex.LeaseRequest, bool) {
	if len(h.Index) == 0 || h.IndexPlugin == "" || (!h.IndexSearch && !h.IndexGraph) {
		return pluginindex.LeaseRequest{}, false
	}
	allowRead, allowWrite := plugins.IndexAccessFlags(h.Index)
	if !allowRead && !allowWrite {
		return pluginindex.LeaseRequest{}, false
	}
	return pluginindex.LeaseRequest{
		Plugin:        h.IndexPlugin,
		AllowSearch:   h.IndexSearch,
		AllowGraph:    h.IndexGraph,
		AllowRead:     allowRead,
		AllowWrite:    allowWrite,
		UseUnixSocket: false,
	}, true
}
