// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReadIndexManifest verifies parsing of [index] in plugin.toml, index = [...]
// across cli.toml, hooks.toml, and mcp.toml, summary formatting, and Apply
// metadata propagation (Implements: PIDX-11).
func TestReadIndexManifest(t *testing.T) {
	t.Parallel()

	dir := files(t, t.TempDir(), map[string]string{
		"plugin.toml": `name = "mail-index"
version = "1.0.0"
description = "Indexed Gmail plugin"

[index]
search = true
graph = true
embeddings = true
max_docs = 25000
reason = "Index synced emails and conversation threads locally"
`,
		"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"

[[commands]]
name = "sync"
summary = "Fetch and index emails"
network = true
index = ["read", "write"]

[[commands]]
name = "offline-query"
summary = "Search local email index offline"
network = false
index = ["read"]
`,
		"cli/main.py": "print('ok')\n",
		"hooks.toml": `[[post_tool]]
command = "${BLITZ_PLUGIN_ROOT}/hook.sh"
index = ["write"]
`,
		"mcp.toml": `[[servers]]
name = "mail-mcp"
command = "${BLITZ_PLUGIN_ROOT}/mcp-server"
index = ["read", "write"]
`,
	})

	p, err := Read(dir)
	require.NoError(t, err)

	require.NotNil(t, p.Index)
	assert.True(t, p.Index.Enabled())
	assert.Equal(t, &IndexCapability{
		Search:     true,
		Graph:      true,
		Embeddings: true,
		MaxDocs:    25000,
		Reason:     "Index synced emails and conversation threads locally",
	}, p.Index)

	require.NotNil(t, p.CLI)
	syncCmd, ok := p.CLI.Command("sync")
	require.True(t, ok)
	assert.Equal(t, []string{"read", "write"}, syncCmd.Index)

	offlineCmd, ok := p.CLI.Command("offline-query")
	require.True(t, ok)
	assert.Equal(t, []string{"read"}, offlineCmd.Index)
	assert.False(t, offlineCmd.Network)

	readOnly, writeOnly := IndexAccessFlags(offlineCmd.Index)
	assert.True(t, readOnly)
	assert.False(t, writeOnly)

	readBoth, writeBoth := IndexAccessFlags(syncCmd.Index)
	assert.True(t, readBoth)
	assert.True(t, writeBoth)

	require.Len(t, p.Hooks.PostTool, 1)
	assert.Equal(t, []string{"write"}, p.Hooks.PostTool[0].Index)

	require.Len(t, p.MCP, 1)
	assert.Equal(t, []string{"read", "write"}, p.MCP[0].Index)

	// Verify summary surfaces [index] capability and reason alongside CLI index flags.
	summary := p.Summary()
	require.NotEmpty(t, summary)
	assert.Equal(t, "Index access: search, graph (embeddings; max_docs: 25000) — Index synced emails and conversation threads locally", summary[0])
	assert.Contains(t, summary, "runs code: CLI command sync [network, index: read, write]: Fetch and index emails")
	assert.Contains(t, summary, "runs code: CLI command offline-query [index: read]: Search local email index offline")

	// Verify Apply attaches owning plugin index metadata to hooks and MCP servers.
	cfg := config.DefaultConfig()
	cfg.Plugins.Dirs = []string{dir}
	loaded, problems := Apply(cfg, &Store{Dir: t.TempDir()})
	require.Empty(t, problems)
	require.Len(t, loaded, 1)

	require.Len(t, cfg.Hooks.PostTool, 1)
	h := cfg.Hooks.PostTool[0]
	assert.Equal(t, []string{"write"}, h.Index)
	assert.Equal(t, "mail-index", h.IndexPlugin)
	assert.True(t, h.IndexSearch)
	assert.True(t, h.IndexGraph)

	require.Len(t, cfg.MCP.Servers, 1)
	s := cfg.MCP.Servers[0]
	assert.Equal(t, []string{"read", "write"}, s.Index)
	assert.Equal(t, "mail-index", s.IndexPlugin)
	assert.True(t, s.IndexSearch)
	assert.True(t, s.IndexGraph)
}

// TestReadIndexValidation verifies PIDX-11 rejects unknown access levels,
// duplicates, invalid max_docs bounds, undecoded TOML keys, and sub-manifest
// privilege escalation without [index] search or graph enabled.
// Implements: PIDX-11
func TestReadIndexValidation(t *testing.T) {
	t.Parallel()

	const validIndexManifest = `name = "test-idx"
version = "1.0.0"

[index]
search = true
`

	cases := []struct {
		name    string
		tree    map[string]string
		wantErr string
	}{
		{
			name: "negative max_docs rejected",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n[index]\nsearch = true\nmax_docs = -1\n",
			},
			wantErr: "max_docs -1 must be between 0 and 500000",
		},
		{
			name: "max_docs above 500000 rejected",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n[index]\nsearch = true\nmax_docs = 500001\n",
			},
			wantErr: "max_docs 500001 must be between 0 and 500000",
		},
		{
			name: "undecoded key in plugin.toml rejected",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n[index]\nsearch = true\nunknown_field = 123\n",
			},
			wantErr: "unknown keys index.unknown_field",
		},
		{
			name: "undecoded top-level key in plugin.toml rejected",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\nbogus = true\n",
			},
			wantErr: "unknown keys bogus",
		},
		{
			name: "cli.toml unknown access level rejected",
			tree: map[string]string{
				"plugin.toml": validIndexManifest,
				"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "main.py"

[[commands]]
name = "sync"
index = ["admin"]
`,
				"main.py": "print('hi')\n",
			},
			wantErr: `invalid index access level "admin"`,
		},
		{
			name: "cli.toml duplicate access level rejected",
			tree: map[string]string{
				"plugin.toml": validIndexManifest,
				"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "main.py"

[[commands]]
name = "sync"
index = ["read", "read"]
`,
				"main.py": "print('hi')\n",
			},
			wantErr: `duplicate index access level "read"`,
		},
		{
			name: "cli.toml escalation without [index] in plugin.toml rejected",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\nversion = \"1.0.0\"\n",
				"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "main.py"

[[commands]]
name = "sync"
index = ["write"]
`,
				"main.py": "print('hi')\n",
			},
			wantErr: "without [index] search = true or graph = true",
		},
		{
			name: "cli.toml escalation with [index] both false rejected",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n[index]\nsearch = false\ngraph = false\n",
				"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "main.py"

[[commands]]
name = "sync"
index = ["read"]
`,
				"main.py": "print('hi')\n",
			},
			wantErr: "without [index] search = true or graph = true",
		},
		{
			name: "hooks.toml escalation without [index] rejected",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n",
				"hooks.toml":  "[[post_tool]]\ncommand = \"echo hi\"\nindex = [\"write\"]\n",
			},
			wantErr: "without [index] search = true or graph = true",
		},
		{
			name: "hooks.toml unknown index access level rejected",
			tree: map[string]string{
				"plugin.toml": validIndexManifest,
				"hooks.toml":  "[[post_tool]]\ncommand = \"echo hi\"\nindex = [\"delete\"]\n",
			},
			wantErr: `invalid index access level "delete"`,
		},
		{
			name: "mcp.toml escalation without [index] rejected",
			tree: map[string]string{
				"plugin.toml": "name = \"p\"\n",
				"mcp.toml":    "[[servers]]\nname = \"s1\"\ncommand = \"/bin/echo\"\nindex = [\"read\"]\n",
			},
			wantErr: "without [index] search = true or graph = true",
		},
		{
			name: "mcp.toml unknown index access level rejected",
			tree: map[string]string{
				"plugin.toml": validIndexManifest,
				"mcp.toml":    "[[servers]]\nname = \"s1\"\ncommand = \"/bin/echo\"\nindex = [\"root\"]\n",
			},
			wantErr: `invalid index access level "root"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Read(files(t, t.TempDir(), tc.tree))
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestIndexCapabilitySummaryAndBounds verifies boundary max_docs values (0 and
// 500000) and minimal summary formatting (Implements: PIDX-11).
func TestIndexCapabilitySummaryAndBounds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		manifest    string
		wantSummary string
		wantEnabled bool
	}{
		{
			name:        "search only no details",
			manifest:    "name = \"s\"\n[index]\nsearch = true\n",
			wantSummary: "Index access: search",
			wantEnabled: true,
		},
		{
			name:        "graph only at max_docs boundary",
			manifest:    "name = \"g\"\n[index]\ngraph = true\nmax_docs = 500000\nreason = \"Entity graph\"\n",
			wantSummary: "Index access: graph (max_docs: 500000) — Entity graph",
			wantEnabled: true,
		},
		{
			name:        "disabled index omitted from summary",
			manifest:    "name = \"none\"\n[index]\nsearch = false\ngraph = false\n",
			wantSummary: "",
			wantEnabled: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, err := Read(files(t, t.TempDir(), map[string]string{"plugin.toml": tc.manifest}))
			require.NoError(t, err)
			assert.Equal(t, tc.wantEnabled, p.Index.Enabled())
			if tc.wantSummary == "" {
				assert.Empty(t, p.Summary())
				return
			}
			require.Len(t, p.Summary(), 1)
			assert.Equal(t, tc.wantSummary, p.Summary()[0])
		})
	}
}
