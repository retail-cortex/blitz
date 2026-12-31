// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/pluginindex"
	engineruntime "github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingPluginScriptBox runs commands via directScriptBox while recording
// every ScriptRequest so tests can assert sandbox network=false and per-lease
// Unix socket confinement (Implements: PIDX-13, PIDX-15).
type recordingPluginScriptBox struct {
	mu       sync.Mutex
	requests []tools.ScriptRequest
}

func (b *recordingPluginScriptBox) Name() string { return "recording-direct-test" }

func (b *recordingPluginScriptBox) Run(ctx context.Context, req tools.ScriptRequest) (tools.ScriptResult, error) {
	b.mu.Lock()
	b.requests = append(b.requests, req)
	b.mu.Unlock()
	return directScriptBox{}.Run(ctx, req)
}

func (b *recordingPluginScriptBox) lastRequest(t *testing.T) tools.ScriptRequest {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	require.NotEmpty(t, b.requests)
	return b.requests[len(b.requests)-1]
}

func envSliceToMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			out[k] = v
		}
	}
	return out
}

const mockGmailPluginTOML = `name = "gmail"
version = "1.0.0"
description = "Offline mock Gmail plugin for URN indexing E2E tests"

[index]
search = true
graph = true
reason = "Local search and sender/thread graph for Gmail"
`

const mockGmailCLITOML = `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"

[[commands]]
name = "sync"
summary = "Sync synthetic email messages and sender/thread graph offline"
network = false
index = ["read", "write"]

[[commands]]
name = "query"
summary = "Query local Gmail search and sender/thread graph offline"
network = false
index = ["read"]
`

const mockGmailMainPy = `import http.client
import json
import os
import socket
import sys


class UnixHTTPConnection(http.client.HTTPConnection):
    def __init__(self, sock_path):
        super().__init__("localhost", timeout=15)
        self.sock_path = sock_path

    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.connect(self.sock_path)
        self.sock = s


def broker_request(method, path, payload=None, allow_status=(200,)):
    sock_path = os.environ.get("BLITZ_INDEX_SOCKET", "")
    url_env = os.environ.get("BLITZ_INDEX_URL", "")
    token = os.environ.get("BLITZ_INDEX_BROKER_TOKEN", "")
    ns = os.environ.get("BLITZ_INDEX_NAMESPACE", "")
    if not sock_path:
        sys.stderr.write("missing BLITZ_INDEX_SOCKET\n")
        sys.exit(10)
    if url_env:
        sys.stderr.write(f"unexpected BLITZ_INDEX_URL for offline command: {url_env}\n")
        sys.exit(11)
    if not token:
        sys.stderr.write("missing BLITZ_INDEX_BROKER_TOKEN\n")
        sys.exit(12)
    if ns != "urn:blitz:plugins:gmail":
        sys.stderr.write(f"unexpected BLITZ_INDEX_NAMESPACE: {ns}\n")
        sys.exit(13)

    headers = {"Authorization": "Bearer " + token}
    body = None
    if payload is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(payload).encode("utf-8")

    conn = UnixHTTPConnection(sock_path)
    conn.request(method, path, body=body, headers=headers)
    resp = conn.getresponse()
    raw = resp.read().decode("utf-8")
    conn.close()
    if resp.status not in allow_status:
        sys.stderr.write(f"HTTP {resp.status} on {path}: {raw}\n")
        sys.exit(2)
    return resp.status, json.loads(raw) if raw else {}


def run_sync():
    ns = os.environ["BLITZ_INDEX_NAMESPACE"]
    _, search_res = broker_request("POST", "/v1/search/upsert", {
        "namespace": ns,
        "docs": [
            {
                "source": "inbox",
                "ref": "msg-001",
                "title": "Project Zephyr Budget Signoff",
                "text": "Alice shared the zephyr rollout milestone and vendor budget numbers with Bob and Carol.",
                "tags": ["zephyr", "budget"],
            },
            {
                "source": "sent",
                "ref": "msg-002",
                "title": "Re: Project Zephyr Budget Signoff",
                "text": "Bob confirmed zephyr rollout milestone approval and forwarded notes to Carol and Dave.",
                "tags": ["zephyr", "approval"],
            },
            {
                "source": "inbox",
                "ref": "msg-003",
                "title": "Quarterly Security Audit",
                "text": "Eve sent quarterly security audit findings and remediation checklist to Frank.",
                "tags": ["security", "audit"],
            },
        ],
    })

    _, graph_res = broker_request("POST", "/v1/graph/upsert", {
        "namespace": ns,
        "records": [
            {
                "source": "threads",
                "ref": "thread-zephyr",
                "title": "Project Zephyr Signoff",
                "nodes": [
                    {"id": "person:alice", "label": "Alice Chen", "kind": "person"},
                    {"id": "person:bob", "label": "Bob Patel", "kind": "person"},
                    {"id": "person:carol", "label": "Carol Vance", "kind": "person"},
                    {"id": "person:dave", "label": "Dave Kim", "kind": "person"},
                    {"id": "thread:zephyr", "label": "Project Zephyr Signoff", "kind": "thread"},
                    {"id": "message:msg-001", "label": "Zephyr Budget Signoff", "kind": "message"},
                    {"id": "message:msg-002", "label": "Re: Zephyr Budget Signoff", "kind": "message"},
                ],
                "edges": [
                    {"source_id": "person:alice", "target_id": "message:msg-001", "relation": "sent"},
                    {"source_id": "message:msg-001", "target_id": "thread:zephyr", "relation": "in_thread"},
                    {"source_id": "message:msg-001", "target_id": "person:bob", "relation": "to"},
                    {"source_id": "person:bob", "target_id": "message:msg-002", "relation": "sent"},
                    {"source_id": "message:msg-002", "target_id": "thread:zephyr", "relation": "in_thread"},
                    {"source_id": "message:msg-002", "target_id": "person:carol", "relation": "to"},
                    {"source_id": "person:carol", "target_id": "person:dave", "relation": "cc"},
                ],
            },
            {
                "source": "threads",
                "ref": "thread-audit",
                "title": "Quarterly Security Audit",
                "nodes": [
                    {"id": "person:eve", "label": "Eve Morales", "kind": "person"},
                    {"id": "person:frank", "label": "Frank Wu", "kind": "person"},
                    {"id": "thread:audit", "label": "Quarterly Security Audit", "kind": "thread"},
                    {"id": "message:msg-003", "label": "Security Audit Findings", "kind": "message"},
                ],
                "edges": [
                    {"source_id": "person:eve", "target_id": "message:msg-003", "relation": "sent"},
                    {"source_id": "message:msg-003", "target_id": "thread:audit", "relation": "in_thread"},
                    {"source_id": "message:msg-003", "target_id": "person:frank", "relation": "to"},
                ],
            },
        ],
    })
    print(json.dumps({"search": search_res, "graph": graph_res}))


def run_query(args):
    ns = os.environ["BLITZ_INDEX_NAMESPACE"]
    if not args:
        sys.stderr.write("query requires a subcommand\n")
        sys.exit(3)
    sub = args[0]
    if sub == "search":
        _, res = broker_request("POST", "/v1/search/query", {
            "namespace": ns,
            "query": args[1],
            "limit": 10,
        })
        print(json.dumps(res))
    elif sub == "neighbors":
        _, res = broker_request("POST", "/v1/graph/query", {
            "namespace": ns,
            "operation": "neighbors",
            "query": args[1],
        })
        print(json.dumps(res))
    elif sub == "path":
        _, res = broker_request("POST", "/v1/graph/query", {
            "namespace": ns,
            "operation": "path",
            "query": args[1],
            "target": args[2],
            "depth": 6,
        })
        print(json.dumps(res))
    elif sub == "overview":
        _, res = broker_request("POST", "/v1/graph/query", {
            "namespace": ns,
            "operation": "overview",
        })
        print(json.dumps(res))
    elif sub == "community":
        _, res = broker_request("POST", "/v1/graph/query", {
            "namespace": ns,
            "operation": "community",
            "community_id": int(args[1]),
        })
        print(json.dumps(res))
    elif sub == "write-attempt":
        status, res = broker_request("POST", "/v1/search/upsert", {
            "namespace": ns,
            "docs": [{"source": "inbox", "ref": "denied-1", "text": "must be denied"}],
        }, allow_status=(403,))
        print(json.dumps({"status": status, "body": res}))
    else:
        sys.stderr.write(f"unknown query subcommand: {sub}\n")
        sys.exit(4)


def main():
    cmd = sys.argv[1]
    if cmd == "sync":
        run_sync()
    elif cmd == "query":
        run_query(sys.argv[2:])
    else:
        sys.stderr.write(f"unknown command: {cmd}\n")
        sys.exit(5)


if __name__ == "__main__":
    main()
`

func invokeWorkspaceTool(t *testing.T, w *Workspace, llm *engineruntime.MockLLM, sessID, name string, args map[string]any) map[string]any {
	t.Helper()
	llm.Responses = append(llm.Responses, toolCall(name, args), text("done"))
	var result map[string]any
	_, err := w.Run(context.Background(), sessID, api.Turn{Text: "run " + name}, func(ev api.Event) {
		if ev.ToolResult != nil && ev.ToolResult.Name == name {
			result = ev.ToolResult.Result
		}
	})
	require.NoError(t, err)
	require.NotNil(t, result, "expected tool result for %s", name)
	return result
}

func assertOfflineLeaseRequest(t *testing.T, box *recordingPluginScriptBox, wantNamespace string) {
	t.Helper()
	req := box.lastRequest(t)
	assert.False(t, req.Network, "offline plugin command must run with Network=false")
	require.Len(t, req.AllowUnixSockets, 1, "offline plugin command must expose only its per-lease Unix socket")
	env := envSliceToMap(req.Env)
	assert.Equal(t, req.AllowUnixSockets[0], env[plugins.IndexSocketEnvVar])
	assert.Empty(t, env[plugins.IndexURLEnvVar])
	assert.Equal(t, wantNamespace, env[plugins.IndexNamespaceEnvVar])
	assert.NotEmpty(t, env[plugins.IndexBrokerTokenEnvVar])
	_, err := os.Stat(req.AllowUnixSockets[0])
	assert.True(t, os.IsNotExist(err), "per-lease Unix socket must be cleaned up after exit")
}

// TestPluginIndexGmailOfflineE2E exercises the complete Step 14 end-to-end
// plugin indexing lifecycle: an offline (network=false) Python Gmail-style
// plugin syncing email docs + sender/thread graph over BLITZ_INDEX_SOCKET,
// offline search & multi-hop graph queries (neighbors, path, communities) via
// both the plugin CLI and agent tools (search_workspace / graph_workspace),
// federated RRF search preserving canonical Namespace/URN, default workspace
// privacy isolation, and immediate access revocation + storage cleanup on trust
// revocation and plugin removal (Implements: PIDX-15).
func TestPluginIndexGmailOfflineE2E(t *testing.T) {
	if _, err := tools.SystemPython(); err != nil {
		t.Skipf("python unavailable: %v", err)
	}

	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	t.Chdir(t.TempDir())

	wsDir := t.TempDir()
	write(t, wsDir, "docs/zephyr.md", "# Zephyr Rollout\n\nWorkspace engineering notes for the zephyr rollout milestone.\n")
	write(t, wsDir, "pkg/zephyr/plan.go", "package zephyr\n\n// RolloutMilestone coordinates the zephyr rollout milestone.\nfunc RolloutMilestone() {}\n")

	installCLIPlugin(t, "gmail", map[string]string{
		"plugin.toml": mockGmailPluginTOML,
		"cli.toml":    mockGmailCLITOML,
		"cli/main.py": mockGmailMainPy,
	})

	box := &recordingPluginScriptBox{}
	llm := engineruntime.NewMockLLM("gemini-3.8-flash")

	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = wsDir
	cfg.Sandbox.Shell = "off"
	cfg.Audit.Enabled = false
	cfg.Search.Enabled = true
	cfg.Search.Graph = true
	cfg.Session.StorageDir = t.TempDir()
	cfg.Tools.ApprovalsFile = filepath.Join(t.TempDir(), "a.json")
	cfg.Blitz.PermissionMode = "default"

	w, err := Open(ctx, cfg, Options{
		Model:     llm,
		NewModel:  mockModels,
		PluginBox: box,
	})
	require.NoError(t, err)
	t.Cleanup(func() { w.Close() })
	waitScanned(t, w, time.Time{})

	wsNS := w.URN().Namespace()
	const gmailNS = "urn:blitz:plugins:gmail"

	// 1. Review and trust the gmail plugin.
	rev, err := w.PluginReview("gmail")
	require.NoError(t, err)
	require.NotNil(t, rev.Index)
	assert.True(t, rev.Index.Search)
	assert.True(t, rev.Index.Graph)
	assert.Equal(t, "Local search and sender/thread graph for Gmail", rev.Index.Reason)
	require.NoError(t, w.TrustPlugin("gmail", rev.Hash))

	// 2. Sync synthetic emails + sender/recipient/thread graph offline via Unix socket.
	syncRes, err := w.RunPluginCommand(ctx, RunPluginCommandInput{
		Plugin:  "gmail",
		Command: "sync",
	})
	require.NoError(t, err)
	require.Equal(t, 0, syncRes.ExitCode, "stderr=%s stdout=%s", syncRes.Stderr, syncRes.Stdout)
	assertOfflineLeaseRequest(t, box, gmailNS)

	var syncOut struct {
		Search struct {
			Upserted int `json:"upserted"`
		} `json:"search"`
		Graph struct {
			Upserted int `json:"upserted"`
		} `json:"graph"`
	}
	require.NoError(t, json.Unmarshal([]byte(syncRes.Stdout), &syncOut))
	assert.Equal(t, 3, syncOut.Search.Upserted)
	assert.Equal(t, 2, syncOut.Graph.Upserted)

	// 3. Verify offline plugin query command: search, neighbors, multi-hop path,
	// overview/communities, community drill-down, and read-only write denial.
	firstCommunityID := assertOfflineGmailCLISearchAndGraph(t, ctx, w, box, gmailNS)

	// 4. Agent tools (search_workspace & graph_workspace) via real workspace turns.
	sess, err := w.NewSession()
	require.NoError(t, err)
	assertAgentToolSearchAndGraph(t, ctx, w, llm, sess.ID, wsNS, gmailNS, firstCommunityID)

	// 5-6. Trust revocation and plugin removal immediately block access and clean up storage.
	assertTrustRevocationAndRemovalCleanup(t, ctx, w, llm, sess.ID, rev.Hash, wsNS, gmailNS)
}

func assertOfflineGmailCLISearchAndGraph(t *testing.T, ctx context.Context, w *Workspace, box *recordingPluginScriptBox, gmailNS string) int {
	t.Helper()

	searchCLI, err := w.RunPluginCommand(ctx, RunPluginCommandInput{
		Plugin:  "gmail",
		Command: "query",
		Args:    []string{"search", "zephyr"},
	})
	require.NoError(t, err)
	require.Equal(t, 0, searchCLI.ExitCode, "stderr=%s", searchCLI.Stderr)
	assertOfflineLeaseRequest(t, box, gmailNS)

	var cliSearchResp pluginindex.SearchQueryResponse
	require.NoError(t, json.Unmarshal([]byte(searchCLI.Stdout), &cliSearchResp))
	assert.Equal(t, gmailNS, cliSearchResp.Namespace)
	require.Len(t, cliSearchResp.Hits, 2)
	for _, h := range cliSearchResp.Hits {
		assert.Equal(t, gmailNS, h.Namespace)
		assert.True(t, strings.HasPrefix(h.URN, gmailNS+"/"))
	}

	neighborsCLI, err := w.RunPluginCommand(ctx, RunPluginCommandInput{
		Plugin:  "gmail",
		Command: "query",
		Args:    []string{"neighbors", "Alice Chen"},
	})
	require.NoError(t, err)
	require.Equal(t, 0, neighborsCLI.ExitCode, "stderr=%s", neighborsCLI.Stderr)
	var cliNeighborsResp pluginindex.GraphQueryResponse
	require.NoError(t, json.Unmarshal([]byte(neighborsCLI.Stdout), &cliNeighborsResp))
	assert.Equal(t, gmailNS, cliNeighborsResp.Namespace)
	assert.NotEmpty(t, cliNeighborsResp.Nodes)
	assert.NotEmpty(t, cliNeighborsResp.Edges)

	pathCLI, err := w.RunPluginCommand(ctx, RunPluginCommandInput{
		Plugin:  "gmail",
		Command: "query",
		Args:    []string{"path", "Alice Chen", "Dave Kim"},
	})
	require.NoError(t, err)
	require.Equal(t, 0, pathCLI.ExitCode, "stderr=%s", pathCLI.Stderr)
	var cliPathResp pluginindex.GraphQueryResponse
	require.NoError(t, json.Unmarshal([]byte(pathCLI.Stdout), &cliPathResp))
	assert.Equal(t, "path", cliPathResp.Operation)
	assert.GreaterOrEqual(t, len(cliPathResp.Edges), 4, "Alice -> msg-001 -> Bob -> msg-002 -> Carol -> Dave must traverse multiple hops")
	pathIDs := make([]string, 0, len(cliPathResp.Nodes))
	for _, n := range cliPathResp.Nodes {
		pathIDs = append(pathIDs, n.ID)
	}
	assert.Contains(t, pathIDs, gmailNS+"/person:alice")
	assert.Contains(t, pathIDs, gmailNS+"/person:bob")
	assert.Contains(t, pathIDs, gmailNS+"/person:carol")
	assert.Contains(t, pathIDs, gmailNS+"/person:dave")

	overviewCLI, err := w.RunPluginCommand(ctx, RunPluginCommandInput{
		Plugin:  "gmail",
		Command: "query",
		Args:    []string{"overview"},
	})
	require.NoError(t, err)
	require.Equal(t, 0, overviewCLI.ExitCode, "stderr=%s", overviewCLI.Stderr)
	var cliOverviewResp pluginindex.GraphQueryResponse
	require.NoError(t, json.Unmarshal([]byte(overviewCLI.Stdout), &cliOverviewResp))
	require.NotNil(t, cliOverviewResp.Stats)
	assert.Equal(t, 11, cliOverviewResp.Stats.Nodes)
	assert.Equal(t, 10, cliOverviewResp.Stats.Edges)
	require.GreaterOrEqual(t, len(cliOverviewResp.Communities), 2, "two disconnected email threads must produce >= 2 communities")

	firstCommunityID := cliOverviewResp.Communities[0].ID
	commCLI, err := w.RunPluginCommand(ctx, RunPluginCommandInput{
		Plugin:  "gmail",
		Command: "query",
		Args:    []string{"community", fmt.Sprintf("%d", firstCommunityID)},
	})
	require.NoError(t, err)
	require.Equal(t, 0, commCLI.ExitCode, "stderr=%s", commCLI.Stderr)
	var cliCommResp pluginindex.GraphQueryResponse
	require.NoError(t, json.Unmarshal([]byte(commCLI.Stdout), &cliCommResp))
	assert.Equal(t, "community", cliCommResp.Operation)
	assert.NotEmpty(t, cliCommResp.Nodes)

	writeAttemptCLI, err := w.RunPluginCommand(ctx, RunPluginCommandInput{
		Plugin:  "gmail",
		Command: "query",
		Args:    []string{"write-attempt"},
	})
	require.NoError(t, err)
	require.Equal(t, 0, writeAttemptCLI.ExitCode, "stderr=%s", writeAttemptCLI.Stderr)
	var writeAttemptOut struct {
		Status int               `json:"status"`
		Body   map[string]string `json:"body"`
	}
	require.NoError(t, json.Unmarshal([]byte(writeAttemptCLI.Stdout), &writeAttemptOut))
	assert.Equal(t, 403, writeAttemptOut.Status)
	assert.Equal(t, "write_not_allowed", writeAttemptOut.Body["error"])
	return firstCommunityID
}

func assertAgentToolSearchAndGraph(t *testing.T, ctx context.Context, w *Workspace, llm *engineruntime.MockLLM, sessID, wsNS, gmailNS string, firstCommunityID int) {
	t.Helper()

	// Default workspace search MUST NOT return Gmail emails (privacy boundary).
	defaultSearchOut := invokeWorkspaceTool(t, w, llm, sessID, "search_workspace", map[string]any{
		"query": "zephyr rollout milestone",
	})
	assert.Empty(t, defaultSearchOut["error"])
	rawDefaultHits, ok := defaultSearchOut["hits"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, rawDefaultHits)
	for _, raw := range rawDefaultHits {
		h := raw.(map[string]any)
		assert.Equal(t, wsNS, h["namespace"], "default search_workspace must isolate hits to workspace URN")
		assert.NotContains(t, h["urn"], gmailNS)
		assert.NotContains(t, h["where"], "msg-001")
		assert.NotContains(t, h["where"], "msg-002")
	}

	// Explicit plugin search_workspace returns Gmail emails with canonical provenance.
	gmailSearchOut := invokeWorkspaceTool(t, w, llm, sessID, "search_workspace", map[string]any{
		"query":      "zephyr rollout milestone",
		"namespaces": []any{gmailNS},
	})
	assert.Empty(t, gmailSearchOut["error"])
	rawGmailHits, ok := gmailSearchOut["hits"].([]any)
	require.True(t, ok)
	require.Len(t, rawGmailHits, 2)
	for _, raw := range rawGmailHits {
		h := raw.(map[string]any)
		assert.Equal(t, gmailNS, h["namespace"])
		assert.True(t, strings.HasPrefix(fmt.Sprint(h["urn"]), gmailNS+"/"))
	}

	// Federated search_workspace fuses workspace + gmail hits via RRF with canonical Namespace & URN.
	fedToolOut := invokeWorkspaceTool(t, w, llm, sessID, "search_workspace", map[string]any{
		"query":      "zephyr rollout milestone",
		"namespaces": []any{wsNS, gmailNS},
	})
	assert.Empty(t, fedToolOut["error"])
	rawFedHits, ok := fedToolOut["hits"].([]any)
	require.True(t, ok)
	seenToolNS := map[string]bool{}
	for _, raw := range rawFedHits {
		h := raw.(map[string]any)
		ns := fmt.Sprint(h["namespace"])
		seenToolNS[ns] = true
		assert.True(t, strings.HasPrefix(fmt.Sprint(h["urn"]), ns+"/"), "hit URN must match its Namespace")
	}
	assert.True(t, seenToolNS[wsNS], "federated search_workspace must include workspace hits")
	assert.True(t, seenToolNS[gmailNS], "federated search_workspace must include gmail hits")

	// Also verify Workspace.Search RRF scores directly.
	fedAPIRes, err := w.Search(ctx, api.SearchQuery{
		Text:       "zephyr rollout milestone",
		Namespaces: []string{wsNS, gmailNS},
	})
	require.NoError(t, err)
	seenAPINS := map[string]bool{}
	for _, h := range fedAPIRes.Hits {
		seenAPINS[h.Namespace] = true
		assert.True(t, strings.HasPrefix(h.URN, h.Namespace+"/"))
		assert.Greater(t, h.Score, 0.0)
	}
	assert.True(t, seenAPINS[wsNS])
	assert.True(t, seenAPINS[gmailNS])

	// Agent graph_workspace traversal against urn:blitz:plugins:gmail.
	toolNeighbors := invokeWorkspaceTool(t, w, llm, sessID, "graph_workspace", map[string]any{
		"operation": "neighbors",
		"query":     "Alice Chen",
		"namespace": gmailNS,
	})
	assert.Empty(t, toolNeighbors["error"])
	assert.NotEmpty(t, toolNeighbors["nodes"])
	assert.NotEmpty(t, toolNeighbors["edges"])

	toolPath := invokeWorkspaceTool(t, w, llm, sessID, "graph_workspace", map[string]any{
		"operation": "path",
		"query":     "Alice Chen",
		"target":    "Dave Kim",
		"depth":     6,
		"namespace": gmailNS,
	})
	assert.Empty(t, toolPath["error"])
	toolPathNodes, ok := toolPath["nodes"].([]any)
	require.True(t, ok)
	assert.GreaterOrEqual(t, len(toolPathNodes), 5)
	for _, raw := range toolPathNodes {
		n := raw.(map[string]any)
		assert.Equal(t, gmailNS, n["Namespace"])
		assert.True(t, strings.HasPrefix(fmt.Sprint(n["URN"]), gmailNS+"/"))
	}

	toolOverview := invokeWorkspaceTool(t, w, llm, sessID, "graph_workspace", map[string]any{
		"operation": "overview",
		"namespace": gmailNS,
	})
	assert.Empty(t, toolOverview["error"])
	toolComms, ok := toolOverview["communities"].([]any)
	require.True(t, ok)
	require.GreaterOrEqual(t, len(toolComms), 2)

	toolComm := invokeWorkspaceTool(t, w, llm, sessID, "graph_workspace", map[string]any{
		"operation":    "community",
		"community_id": firstCommunityID,
		"namespace":    gmailNS,
	})
	assert.Empty(t, toolComm["error"])
	assert.NotEmpty(t, toolComm["nodes"])
}

func assertTrustRevocationAndRemovalCleanup(t *testing.T, ctx context.Context, w *Workspace, llm *engineruntime.MockLLM, sessID, pluginHash, wsNS, gmailNS string) {
	t.Helper()

	gmailIndexDir, err := w.PluginIndexManager().PluginDir("gmail")
	require.NoError(t, err)
	require.DirExists(t, gmailIndexDir)

	require.NoError(t, w.RevokePluginTrust("gmail"))
	_, statErr := os.Stat(gmailIndexDir)
	assert.True(t, os.IsNotExist(statErr), "RevokePluginTrust must purge plugin index dir %s", gmailIndexDir)

	_, err = w.Search(ctx, api.SearchQuery{Text: "zephyr", Namespaces: []string{gmailNS}})
	require.ErrorIs(t, err, ErrPluginNotTrusted)
	_, err = w.QueryGraph(ctx, api.GraphQuery{Operation: "overview", Namespace: gmailNS})
	require.ErrorIs(t, err, ErrPluginNotTrusted)
	_, err = w.RunPluginCommand(ctx, RunPluginCommandInput{Plugin: "gmail", Command: "query", Args: []string{"overview"}})
	require.ErrorIs(t, err, ErrPluginNotTrusted)

	revokedSearchTool := invokeWorkspaceTool(t, w, llm, sessID, "search_workspace", map[string]any{
		"query":      "zephyr",
		"namespaces": []any{gmailNS},
	})
	assert.Contains(t, fmt.Sprint(revokedSearchTool["error"]), ErrPluginNotTrusted.Error())

	revokedGraphTool := invokeWorkspaceTool(t, w, llm, sessID, "graph_workspace", map[string]any{
		"operation": "overview",
		"namespace": gmailNS,
	})
	assert.Contains(t, fmt.Sprint(revokedGraphTool["error"]), ErrPluginNotTrusted.Error())

	// Re-trust, re-sync, then remove the plugin completely -> blocks access and deletes storage.
	require.NoError(t, w.TrustPlugin("gmail", pluginHash))
	resync, err := w.RunPluginCommand(ctx, RunPluginCommandInput{Plugin: "gmail", Command: "sync"})
	require.NoError(t, err)
	require.Equal(t, 0, resync.ExitCode)
	require.DirExists(t, gmailIndexDir)

	require.NoError(t, w.PurgePluginIndex("gmail"))
	require.NoError(t, w.pluginStoreOrDefault().Remove("gmail"))
	w.ReloadPlugins(ctx)

	_, statErr = os.Stat(gmailIndexDir)
	assert.True(t, os.IsNotExist(statErr), "plugin removal must clean up index directory")
	_, err = w.Search(ctx, api.SearchQuery{Text: "zephyr", Namespaces: []string{gmailNS}})
	require.ErrorIs(t, err, ErrPluginNotFound)
	_, err = w.QueryGraph(ctx, api.GraphQuery{Operation: "overview", Namespace: gmailNS})
	require.ErrorIs(t, err, ErrPluginNotFound)

	// Workspace search continues working normally after plugin removal.
	wsAfter, err := w.Search(ctx, api.SearchQuery{Text: "zephyr"})
	require.NoError(t, err)
	require.NotEmpty(t, wsAfter.Hits)
	for _, h := range wsAfter.Hits {
		assert.Equal(t, wsNS, h.Namespace)
	}
}
