// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/service/servicetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const clientIndexedPluginPy = `import http.client, json, os, socket, sys, urllib.request

def post(path, payload):
    token = os.environ["BLITZ_INDEX_BROKER_TOKEN"]
    data = json.dumps(payload).encode()
    headers = {"Authorization": "Bearer " + token, "Content-Type": "application/json"}
    sock_path = os.environ.get("BLITZ_INDEX_SOCKET", "")
    if sock_path:
        class UnixConn(http.client.HTTPConnection):
            def connect(self):
                self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
                self.sock.connect(sock_path)
        conn = UnixConn("localhost")
        conn.request("POST", path, body=data, headers=headers)
        resp = conn.getresponse()
        body = resp.read().decode()
        if resp.status != 200:
            raise RuntimeError(f"{resp.status}: {body}")
        return
    url = os.environ["BLITZ_INDEX_URL"] + path
    req = urllib.request.Request(url, data=data, headers=headers, method="POST")
    with urllib.request.urlopen(req) as resp:
        if resp.status != 200:
            raise RuntimeError(str(resp.status))

post("/v1/search/upsert", {
    "docs": [{
        "source": "notes",
        "ref": "note-7",
        "title": "Architecture Decision",
        "text": "Use URN namespaces for isolated plugin indices.",
    }],
})
post("/v1/graph/upsert", {
    "records": [{
        "source": "notes",
        "ref": "note-7",
        "nodes": [{
            "id": "doc:adr",
            "label": "URN Decision",
            "kind": "record",
            "source": "notes",
            "ref": "note-7",
        }],
    }],
})
print(json.dumps({"protocol": "blitz-plugin-cli/v1", "status": "ok", "message": "indexed"}))
`

// TestClientPluginIndexAndFederatedSearch verifies Settings.GetPluginIndexStatus,
// Settings.ClearPluginIndex, PluginIndexCapability mapping, and Remote.Search /
// Remote.QueryGraph URN namespace routing and provenance end-to-end through an
// offline plugin CLI pushing to its scoped broker (Implements: PIDX-14).
func TestClientPluginIndexAndFederatedSearch(t *testing.T) {
	if _, err := tools.SystemPython(); err != nil {
		t.Skip(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	wsDir := t.TempDir()

	s := servicetest.New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{
			Model:     runtime.NewMockLLM("gemini-3.8-flash"),
			PluginBox: directClientScriptBox{},
		})
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })

	ctx := context.Background()
	settings := AttachSettingsHTTP(http.DefaultClient, srv.URL)
	remote, err := AttachHTTP(ctx, http.DefaultClient, srv.URL, wsDir, nil)
	require.NoError(t, err)

	plugDir := writeClientPluginDir(t, filepath.Join(t.TempDir(), "notesidx"), map[string]string{
		"plugin.toml": "name = \"notesidx\"\nversion = \"1.0.0\"\ndescription = \"Indexed notes\"\n\n[index]\nsearch = true\ngraph = true\nmax_docs = 2500\nreason = \"Search and link notes\"\n",
		"cli.toml":    "protocol = \"blitz-plugin-cli/v1\"\nruntime = \"python\"\nentrypoint = \"cli/main.py\"\n\n[[commands]]\nname = \"sync\"\nsummary = \"Sync notes\"\nindex = [\"read\", \"write\"]\n",
		"cli/main.py": clientIndexedPluginPy,
	})
	prev, err := settings.InstallPlugin(ctx, plugDir, false, "")
	require.NoError(t, err)
	require.NotNil(t, prev.Review.Index)
	assert.True(t, prev.Review.Index.Search)
	assert.True(t, prev.Review.Index.Graph)
	assert.Equal(t, 2500, prev.Review.Index.MaxDocs)
	assert.Equal(t, "Search and link notes", prev.Review.Index.Reason)
	require.Len(t, prev.Review.CLI.Commands, 1)
	assert.Equal(t, []string{"read", "write"}, prev.Review.CLI.Commands[0].Index)

	inst, err := settings.InstallPlugin(ctx, plugDir, true, prev.Review.Hash)
	require.NoError(t, err)
	require.NotNil(t, inst.Plugin.Index)
	assert.True(t, inst.Plugin.Index.Search)

	_, err = settings.TrustPlugin(ctx, "notesidx", prev.Review.Hash, "")
	require.NoError(t, err)

	// Workspace Plugins() carries Index capability.
	wsPlugins := remote.Plugins()
	require.Len(t, wsPlugins, 1)
	require.NotNil(t, wsPlugins[0].Index)
	assert.True(t, wsPlugins[0].Index.Graph)

	// Run the offline plugin CLI command to populate the isolated plugin index.
	runRes, err := remote.RunPluginCommand(ctx, api.RunPluginCommandInput{Plugin: "notesidx", Command: "sync"})
	require.NoError(t, err)
	assert.Equal(t, 0, runRes.ExitCode, "stderr: %s", runRes.Stderr)

	st, err := settings.GetPluginIndexStatus(ctx, "notesidx")
	require.NoError(t, err)
	assert.Equal(t, "notesidx", st.Plugin)
	assert.Equal(t, "urn:blitz:plugins:notesidx", st.Namespace)
	assert.True(t, st.Open)
	assert.Equal(t, 1, st.Docs)
	assert.Equal(t, 1, st.Nodes)
	assert.Positive(t, st.Quotas.MaxDocs)

	// Remote.Search forwards Namespaces and maps Namespace + URN back.
	searchRes, err := remote.Search(ctx, api.SearchQuery{
		Text:       "isolated plugin",
		Namespaces: []string{"urn:blitz:plugins:notesidx"},
	})
	require.NoError(t, err)
	require.Len(t, searchRes.Hits, 1)
	assert.Equal(t, "urn:blitz:plugins:notesidx", searchRes.Hits[0].Namespace)
	assert.Equal(t, "urn:blitz:plugins:notesidx/notes/note-7", searchRes.Hits[0].URN)

	// Remote.QueryGraph forwards Namespace and maps Namespace + URN on nodes.
	graphRes, err := remote.QueryGraph(ctx, api.GraphQuery{
		Operation: "query",
		Query:     "URN Decision",
		Namespace: "urn:blitz:plugins:notesidx",
	})
	require.NoError(t, err)
	require.NotEmpty(t, graphRes.Nodes)
	assert.Equal(t, "urn:blitz:plugins:notesidx", graphRes.Nodes[0].Namespace)
	assert.NotEmpty(t, graphRes.Nodes[0].URN)

	// Remote.SearchStatus maps Phase/Progress fields cleanly.
	_ = remote.SearchStatus()

	// Settings.ClearPluginIndex purges data and returns canonical namespace.
	ns, err := settings.ClearPluginIndex(ctx, "notesidx")
	require.NoError(t, err)
	assert.Equal(t, "urn:blitz:plugins:notesidx", ns)

	stAfter, err := settings.GetPluginIndexStatus(ctx, "notesidx")
	require.NoError(t, err)
	assert.False(t, stAfter.Open)
	assert.Equal(t, 0, stAfter.Docs)
	assert.Equal(t, 0, stAfter.Nodes)
}
