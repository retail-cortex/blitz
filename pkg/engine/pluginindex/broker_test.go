// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pluginindex

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/graph"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestBroker(t *testing.T, opts ...BrokerOption) (*Manager, *Broker) {
	t.Helper()
	mgr := NewManager(Config{BaseDir: t.TempDir()})
	t.Cleanup(func() { _ = mgr.Close() })
	broker := NewBroker(mgr, opts...)
	t.Cleanup(func() { _ = broker.Close() })
	return mgr, broker
}

func unixHTTPClient(socketPath string) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socketPath)
			},
		},
	}
}

func doBrokerRequest(t *testing.T, client *http.Client, method, url, bearer string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		case io.Reader:
			reader = v
		default:
			raw, err := json.Marshal(v)
			require.NoError(t, err)
			reader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequestWithContext(context.Background(), method, url, reader)
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, data
}

func assertSearchAndGraphLifecycle(t *testing.T, client *http.Client, baseURL, token string) {
	t.Helper()

	code, body := doBrokerRequest(t, client, http.MethodPost, baseURL+"/v1/search/upsert", token, SearchUpsertRequest{
		Namespace: "urn:blitz:plugins:gmail:inbox",
		Docs: []BrokerSearchDoc{{
			PushDoc: search.PushDoc{Ref: "msg-1", Title: "Roadmap", Text: "Project Helios launches in Q4."},
		}},
	})
	require.Equal(t, http.StatusOK, code, string(body))
	var upStats search.UpsertStats
	require.NoError(t, json.Unmarshal(body, &upStats))
	assert.Equal(t, 1, upStats.Upserted)

	code, body = doBrokerRequest(t, client, http.MethodPost, baseURL+"/v1/search/query", token, SearchQueryRequest{
		Namespace: "urn:blitz:plugins:gmail:inbox", Query: "Helios", Limit: 5,
	})
	require.Equal(t, http.StatusOK, code, string(body))
	var sqResp SearchQueryResponse
	require.NoError(t, json.Unmarshal(body, &sqResp))
	assert.Equal(t, "urn:blitz:plugins:gmail", sqResp.Namespace)
	require.Len(t, sqResp.Hits, 1)
	assert.Equal(t, "msg-1", sqResp.Hits[0].Ref)

	code, body = doBrokerRequest(t, client, http.MethodGet, baseURL+"/v1/search/status", token, nil)
	require.Equal(t, http.StatusOK, code, string(body))
	var st PluginStatus
	require.NoError(t, json.Unmarshal(body, &st))
	assert.Equal(t, 1, st.Docs)
	assert.Empty(t, st.Dir)

	code, body = doBrokerRequest(t, client, http.MethodPost, baseURL+"/v1/graph/upsert", token, GraphUpsertRequest{
		Namespace: "urn:blitz:plugins:gmail:threads",
		Records: []graph.EntityDoc{{
			Ref: "thread-1",
			Nodes: []graph.Node{
				{ID: "person:alice", Label: "Alice", Kind: graph.KindPerson},
				{ID: "thread:helios", Label: "Helios Launch", Kind: graph.KindThread},
			},
			Edges: []graph.Edge{{SourceID: "person:alice", TargetID: "thread:helios", Relation: "authored"}},
		}},
	})
	require.Equal(t, http.StatusOK, code, string(body))

	for _, op := range []GraphQueryRequest{
		{Operation: "overview"},
		{Operation: "query", Query: "Alice"},
		{Operation: "neighbors", Query: "Alice", Relation: "authored"},
		{Operation: "path", Query: "Alice", Target: "Helios Launch"},
		{Operation: "community", CommunityID: 9999},
		{Query: "Alice"}, // default op -> query
		{},               // default op -> overview
	} {
		code, body = doBrokerRequest(t, client, http.MethodPost, baseURL+"/v1/graph/query", token, op)
		require.Equal(t, http.StatusOK, code, "op=%+v body=%s", op, string(body))
	}

	code, body = doBrokerRequest(t, client, http.MethodPost, baseURL+"/v1/search/delete", token, SearchDeleteRequest{
		Namespace: "urn:blitz:plugins:gmail:inbox", Refs: []string{"msg-1"},
	})
	require.Equal(t, http.StatusOK, code, string(body))

	code, body = doBrokerRequest(t, client, http.MethodPost, baseURL+"/v1/graph/delete", token, GraphDeleteRequest{
		DocRefs: []string{"thread-1"},
	})
	require.Equal(t, http.StatusOK, code, string(body))
}

// TestBrokerLoopbackHTTP verifies loopback HTTP transport, redact registration,
// Env() helper, search/graph lifecycle, and immediate Revoke() (Implements: PIDX-12).
func TestBrokerLoopbackHTTP(t *testing.T) {
	t.Parallel()

	_, broker := newTestBroker(t)
	lease, err := broker.IssueLease(LeaseRequest{
		Plugin: "gmail", AllowSearch: true, AllowGraph: true, AllowRead: true, AllowWrite: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "urn:blitz:plugins:gmail", lease.URNPrefix)
	assert.GreaterOrEqual(t, len(lease.Token), 43)
	assert.NotContains(t, redact.New().String("tok="+lease.Token), lease.Token)

	env := lease.Env()
	assert.Contains(t, env, plugins.IndexURLEnvVar+"="+lease.URL)
	assert.Contains(t, env, plugins.IndexBrokerTokenEnvVar+"="+lease.Token)
	assert.Contains(t, env, plugins.IndexNamespaceEnvVar+"=urn:blitz:plugins:gmail")

	client := &http.Client{Timeout: 5 * time.Second}
	assertSearchAndGraphLifecycle(t, client, lease.URL, lease.Token)

	broker.Revoke(lease.ID)
	code, _ := doBrokerRequest(t, client, http.MethodGet, lease.URL+"/v1/search/status", lease.Token, nil)
	assert.Equal(t, http.StatusUnauthorized, code)
}

// TestBrokerOfflineUnixSocket verifies per-lease Unix socket transport outside
// ~/.blitz/run, cross-lease token pinning, and socket teardown on Revoke()
// (Implements: PIDX-12).
func TestBrokerOfflineUnixSocket(t *testing.T) {
	t.Parallel()

	_, broker := newTestBroker(t)
	lease, err := broker.IssueLease(LeaseRequest{
		Plugin: "gmail", AllowSearch: true, AllowGraph: true, AllowRead: true, AllowWrite: true, UseUnixSocket: true,
	})
	require.NoError(t, err)
	require.NotEmpty(t, lease.SocketPath)
	assert.Empty(t, lease.URL)
	assert.False(t, isUnderDir(lease.SocketPath, canonicalOrClean(config.ExpandHome("~/.blitz/run"))))

	env := lease.Env()
	assert.Contains(t, env, plugins.IndexSocketEnvVar+"="+lease.SocketPath)
	assert.Contains(t, env, plugins.IndexBrokerTokenEnvVar+"="+lease.Token)

	uClient := unixHTTPClient(lease.SocketPath)
	assertSearchAndGraphLifecycle(t, uClient, "http://localhost", lease.Token)

	other, err := broker.IssueLease(LeaseRequest{Plugin: "slack", AllowSearch: true, AllowRead: true})
	require.NoError(t, err)
	code, _ := doBrokerRequest(t, uClient, http.MethodGet, "http://localhost/v1/search/status", other.Token, nil)
	assert.Equal(t, http.StatusUnauthorized, code)

	broker.Revoke(lease.ID)
	_, sockErr := os.Stat(lease.SocketPath)
	assert.True(t, os.IsNotExist(sockErr))
	_, dirErr := os.Stat(filepath.Dir(lease.SocketPath))
	assert.True(t, os.IsNotExist(dirErr))
}

// TestBrokerAuthAndAccessControl verifies constant-time auth, read/write and
// search/graph permission boundaries (Implements: PIDX-12).
func TestBrokerAuthAndAccessControl(t *testing.T) {
	t.Parallel()

	_, broker := newTestBroker(t)
	client := &http.Client{Timeout: 5 * time.Second}

	ro, err := broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true, AllowGraph: true, AllowRead: true})
	require.NoError(t, err)
	wo, err := broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true, AllowGraph: true, AllowWrite: true})
	require.NoError(t, err)
	so, err := broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true, AllowRead: true, AllowWrite: true})
	require.NoError(t, err)
	goOnly, err := broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowGraph: true, AllowRead: true, AllowWrite: true})
	require.NoError(t, err)

	cases := []struct {
		name     string
		method   string
		path     string
		token    string
		body     any
		wantCode int
		wantErr  string
	}{
		{"missing auth", http.MethodGet, "/v1/search/status", "", nil, http.StatusUnauthorized, "invalid_lease"},
		{"blank bearer", http.MethodGet, "/v1/search/status", "   ", nil, http.StatusUnauthorized, "invalid_lease"},
		{"wrong bearer", http.MethodGet, "/v1/search/status", "wrong-token", nil, http.StatusUnauthorized, "invalid_lease"},
		{"wrong method", http.MethodPost, "/v1/search/status", ro.Token, nil, http.StatusMethodNotAllowed, "method_not_allowed"},
		{"ro search upsert 403", http.MethodPost, "/v1/search/upsert", ro.Token, SearchUpsertRequest{}, http.StatusForbidden, "write_not_allowed"},
		{"ro search delete 403", http.MethodPost, "/v1/search/delete", ro.Token, SearchDeleteRequest{}, http.StatusForbidden, "write_not_allowed"},
		{"ro graph upsert 403", http.MethodPost, "/v1/graph/upsert", ro.Token, GraphUpsertRequest{}, http.StatusForbidden, "write_not_allowed"},
		{"ro graph delete 403", http.MethodPost, "/v1/graph/delete", ro.Token, GraphDeleteRequest{}, http.StatusForbidden, "write_not_allowed"},
		{"wo search query 403", http.MethodPost, "/v1/search/query", wo.Token, SearchQueryRequest{Query: "hi"}, http.StatusForbidden, "read_not_allowed"},
		{"wo search status 403", http.MethodGet, "/v1/search/status", wo.Token, nil, http.StatusForbidden, "read_not_allowed"},
		{"wo graph query 403", http.MethodPost, "/v1/graph/query", wo.Token, GraphQueryRequest{Operation: "overview"}, http.StatusForbidden, "read_not_allowed"},
		{"so graph query 403", http.MethodPost, "/v1/graph/query", so.Token, GraphQueryRequest{Operation: "overview"}, http.StatusForbidden, "graph_not_allowed"},
		{"so graph upsert 403", http.MethodPost, "/v1/graph/upsert", so.Token, GraphUpsertRequest{}, http.StatusForbidden, "graph_not_allowed"},
		{"go search query 403", http.MethodPost, "/v1/search/query", goOnly.Token, SearchQueryRequest{Query: "hi"}, http.StatusForbidden, "search_not_allowed"},
		{"go search upsert 403", http.MethodPost, "/v1/search/upsert", goOnly.Token, SearchUpsertRequest{}, http.StatusForbidden, "search_not_allowed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := doBrokerRequest(t, client, tc.method, ro.URL+tc.path, tc.token, tc.body)
			assert.Equal(t, tc.wantCode, code, string(body))
			assert.Contains(t, string(body), tc.wantErr)
		})
	}
}

// TestBrokerCrossPluginURNSpoofing verifies server-side URN prefix confinement
// rejects cross-plugin, workspace, and malformed URN spoofing with HTTP 403
// (Implements: PIDX-12).
func TestBrokerCrossPluginURNSpoofing(t *testing.T) {
	t.Parallel()

	_, broker := newTestBroker(t)
	lease, err := broker.IssueLease(LeaseRequest{
		Plugin: "gmail", AllowSearch: true, AllowGraph: true, AllowRead: true, AllowWrite: true,
	})
	require.NoError(t, err)
	client := &http.Client{Timeout: 5 * time.Second}

	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"search upsert other plugin", http.MethodPost, "/v1/search/upsert", SearchUpsertRequest{Namespace: "urn:blitz:plugins:slack"}},
		{"search upsert workspace", http.MethodPost, "/v1/search/upsert", SearchUpsertRequest{Namespace: "urn:blitz:workspaces:11111111-1111-4111-8111-111111111111"}},
		{"search upsert doc namespace", http.MethodPost, "/v1/search/upsert", SearchUpsertRequest{Docs: []BrokerSearchDoc{{PushDoc: search.PushDoc{Ref: "m1", Text: "x"}, Namespace: "urn:blitz:plugins:slack"}}}},
		{"search upsert doc URN", http.MethodPost, "/v1/search/upsert", SearchUpsertRequest{Docs: []BrokerSearchDoc{{PushDoc: search.PushDoc{Ref: "m1", Text: "x"}, URN: "urn:blitz:plugins:slack/c/m1"}}}},
		{"search upsert doc ref URN", http.MethodPost, "/v1/search/upsert", SearchUpsertRequest{Docs: []BrokerSearchDoc{{PushDoc: search.PushDoc{Ref: "urn:blitz:plugins:slack/c/m1", Text: "x"}}}}},
		{"search delete namespace", http.MethodPost, "/v1/search/delete", SearchDeleteRequest{Namespace: "urn:blitz:plugins:slack", Refs: []string{"m1"}}},
		{"search delete ref URN", http.MethodPost, "/v1/search/delete", SearchDeleteRequest{Refs: []string{"urn:blitz:plugins:slack/c/m1"}}},
		{"search query namespace", http.MethodPost, "/v1/search/query", SearchQueryRequest{Namespace: "urn:blitz:plugins:slack", Query: "x"}},
		{"search status namespace", http.MethodGet, "/v1/search/status?namespace=urn:blitz:plugins:slack", nil},
		{"graph upsert namespace", http.MethodPost, "/v1/graph/upsert", GraphUpsertRequest{Namespace: "urn:blitz:plugins:slack"}},
		{"graph upsert rec ref URN", http.MethodPost, "/v1/graph/upsert", GraphUpsertRequest{Records: []graph.EntityDoc{{Ref: "urn:blitz:plugins:slack/t1"}}}},
		{"graph upsert node namespace", http.MethodPost, "/v1/graph/upsert", GraphUpsertRequest{Records: []graph.EntityDoc{{Ref: "t1", Nodes: []graph.Node{{ID: "n1", Label: "x", Kind: graph.KindEntity, Namespace: "urn:blitz:plugins:slack"}}}}}},
		{"graph upsert node URN", http.MethodPost, "/v1/graph/upsert", GraphUpsertRequest{Records: []graph.EntityDoc{{Ref: "t1", Nodes: []graph.Node{{ID: "n1", Label: "x", Kind: graph.KindEntity, URN: "urn:blitz:plugins:slack/t1"}}}}}},
		{"graph upsert node ref URN", http.MethodPost, "/v1/graph/upsert", GraphUpsertRequest{Records: []graph.EntityDoc{{Ref: "t1", Nodes: []graph.Node{{ID: "n1", Label: "x", Kind: graph.KindEntity, Ref: "urn:blitz:plugins:slack/t1"}}}}}},
		{"graph delete namespace", http.MethodPost, "/v1/graph/delete", GraphDeleteRequest{Namespace: "urn:blitz:plugins:slack", DocRefs: []string{"t1"}}},
		{"graph delete ref URN", http.MethodPost, "/v1/graph/delete", GraphDeleteRequest{DocRefs: []string{"urn:blitz:plugins:slack/t1"}}},
		{"graph query namespace", http.MethodPost, "/v1/graph/query", GraphQueryRequest{Namespace: "urn:blitz:plugins:slack", Operation: "overview"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := doBrokerRequest(t, client, tc.method, lease.URL+tc.path, lease.Token, tc.body)
			assert.Equal(t, http.StatusForbidden, code, string(body))
			assert.Contains(t, string(body), "namespace_forbidden")
		})
	}
}

// TestBrokerValidationErrorsAndGraphEdgeCases covers malformed JSON, trailing
// JSON, streaming 413, index error status mapping, and graph edge cases
// (Implements: PIDX-12).
func TestBrokerValidationErrorsAndGraphEdgeCases(t *testing.T) {
	t.Parallel()

	mgr, broker := newTestBroker(t, WithMaxRequestBytes(512))
	require.NoError(t, mgr.SetQuotas("tiny", Quotas{MaxDocs: 1, MaxNodes: 1, MaxEdges: 1, MaxDocBytes: 16}))

	lease, err := broker.IssueLease(LeaseRequest{
		Plugin: "tiny", AllowSearch: true, AllowGraph: true, AllowRead: true, AllowWrite: true,
	})
	require.NoError(t, err)
	client := &http.Client{Timeout: 5 * time.Second}

	// Empty graph query/neighbors/path/community edge cases.
	for _, op := range []GraphQueryRequest{
		{Operation: "query", Query: "missing"},
		{Operation: "neighbors", Query: "missing"},
		{Operation: "path", Query: "a", Target: "b"},
	} {
		code, _ := doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/query", lease.Token, op)
		assert.Equal(t, http.StatusOK, code)
	}

	// Bad payloads and index errors.
	cases := []struct {
		name     string
		path     string
		body     any
		wantCode int
	}{
		{"invalid JSON", "/v1/search/upsert", "{bad", http.StatusBadRequest},
		{"trailing JSON", "/v1/search/upsert", "{}{}", http.StatusBadRequest},
		{"streaming 413", "/v1/search/upsert", io.NopCloser(strings.NewReader(`{"docs":[{"ref":"a","text":"` + strings.Repeat("x", 600) + `"}]}`)), http.StatusRequestEntityTooLarge},
		{"invalid search ref", "/v1/search/upsert", SearchUpsertRequest{Docs: []BrokerSearchDoc{{PushDoc: search.PushDoc{Ref: "../bad", Text: "ok"}}}}, http.StatusBadRequest},
		{"doc too large", "/v1/search/upsert", SearchUpsertRequest{Docs: []BrokerSearchDoc{{PushDoc: search.PushDoc{Ref: "ok", Text: "this exceeds 16 bytes"}}}}, http.StatusRequestEntityTooLarge},
		{"unknown graph op", "/v1/graph/query", GraphQueryRequest{Operation: "bogus"}, http.StatusBadRequest},
		{"invalid graph node", "/v1/graph/upsert", GraphUpsertRequest{Records: []graph.EntityDoc{{Ref: "d1", Nodes: []graph.Node{{ID: "", Kind: graph.KindEntity}}}}}, http.StatusBadRequest},
		{"invalid graph ref", "/v1/graph/upsert", GraphUpsertRequest{Records: []graph.EntityDoc{{Ref: "../bad", Nodes: []graph.Node{{ID: "n1", Label: "N", Kind: graph.KindEntity}}}}}, http.StatusBadRequest},
		{"invalid graph relation", "/v1/graph/upsert", GraphUpsertRequest{Records: []graph.EntityDoc{{Ref: "d1", Nodes: []graph.Node{{ID: "n1", Label: "N", Kind: graph.KindEntity}}, Edges: []graph.Edge{{SourceID: "n1", TargetID: "n1", Relation: "BAD!"}}}}}, http.StatusBadRequest},
		{"graph quota exceeded", "/v1/graph/upsert", GraphUpsertRequest{Records: []graph.EntityDoc{{Ref: "d1", Nodes: []graph.Node{{ID: "n1", Label: "A", Kind: graph.KindEntity}, {ID: "n2", Label: "B", Kind: graph.KindEntity}}}}}, http.StatusTooManyRequests},
		{"search empty results", "/v1/search/query", SearchQueryRequest{Query: "nothing"}, http.StatusOK},
		{"search delete invalid source", "/v1/search/delete", SearchDeleteRequest{Source: "bad/src", Refs: []string{"r1"}}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := doBrokerRequest(t, client, http.MethodPost, lease.URL+tc.path, lease.Token, tc.body)
			assert.Equal(t, tc.wantCode, code, string(body))
		})
	}

	// Quota exceeded returns 429.
	code, _ := doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/search/upsert", lease.Token,
		SearchUpsertRequest{Docs: []BrokerSearchDoc{{PushDoc: search.PushDoc{Ref: "d1", Text: "hi"}}}})
	require.Equal(t, http.StatusOK, code)
	code, _ = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/search/upsert", lease.Token,
		SearchUpsertRequest{Docs: []BrokerSearchDoc{{PushDoc: search.PushDoc{Ref: "d2", Text: "hi"}}}})
	assert.Equal(t, http.StatusTooManyRequests, code)

	// Closed manager surfaces 500 on status.
	require.NoError(t, mgr.Close())
	code, _ = doBrokerRequest(t, client, http.MethodGet, lease.URL+"/v1/search/status", lease.Token, nil)
	assert.Equal(t, http.StatusInternalServerError, code)
}

// TestBrokerRateLimitSocketGuardAndClose verifies 429 per-lease rate limiting,
// socket directory rejection under ~/.blitz/run, nil-safe guards, and Close()
// (Implements: PIDX-12).
func TestBrokerRateLimitSocketGuardAndClose(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	_, broker := newTestBroker(t,
		WithMaxRequestBytes(256),
		WithRateLimit(1, 2),
		WithBrokerNow(func() time.Time { return now }),
	)

	var nilBroker *Broker
	nilBroker.Revoke("x")
	assert.NoError(t, nilBroker.Close())
	_, err := NewBroker(nil).IssueLease(LeaseRequest{Plugin: "a", AllowSearch: true, AllowRead: true})
	require.Error(t, err)

	_, err = broker.IssueLease(LeaseRequest{Plugin: "", AllowSearch: true, AllowRead: true})
	require.ErrorIs(t, err, ErrInvalidLease)
	_, err = broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowRead: true})
	require.ErrorIs(t, err, ErrInvalidLease)
	_, err = broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true})
	require.ErrorIs(t, err, ErrInvalidLease)

	// Socket temp dir inside ~/.blitz/run is rejected.
	runDir := config.ExpandHome("~/.blitz/run")
	if info, statErr := os.Stat(runDir); statErr == nil && info.IsDir() {
		_, guardedBroker := newTestBroker(t, WithSocketTempDir(runDir))
		_, serr := guardedBroker.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true, AllowRead: true, UseUnixSocket: true})
		require.Error(t, serr)
	}

	lease, err := broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true, AllowRead: true, AllowWrite: true})
	require.NoError(t, err)
	client := &http.Client{Timeout: 5 * time.Second}

	code, _ := doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/search/upsert", lease.Token,
		SearchUpsertRequest{Docs: []BrokerSearchDoc{{PushDoc: search.PushDoc{Ref: "big", Text: strings.Repeat("a", 512)}}}})
	assert.Equal(t, http.StatusRequestEntityTooLarge, code)

	code, _ = doBrokerRequest(t, client, http.MethodGet, lease.URL+"/v1/search/status", lease.Token, nil)
	assert.Equal(t, http.StatusOK, code)

	code, body := doBrokerRequest(t, client, http.MethodGet, lease.URL+"/v1/search/status", lease.Token, nil)
	assert.Equal(t, http.StatusTooManyRequests, code, string(body))

	now = now.Add(time.Second)
	code, _ = doBrokerRequest(t, client, http.MethodGet, lease.URL+"/v1/search/status", lease.Token, nil)
	assert.Equal(t, http.StatusOK, code)

	require.NoError(t, broker.Close())
	require.NoError(t, broker.Close())
	_, err = broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true, AllowRead: true})
	require.ErrorIs(t, err, ErrBrokerClosed)
}

// TestBrokerGraphAndSearchConfinement verifies node/edge URN confinement,
// partition-vs-source conflict rejection (403 namespace_forbidden), and
// partition-scoped graph delete and query isolation (Implements: PIDX-08, PIDX-09, PIDX-12).
func TestBrokerGraphAndSearchConfinement(t *testing.T) {
	t.Parallel()
	_, broker := newTestBroker(t)

	lease, err := broker.IssueLease(LeaseRequest{
		Plugin:      "gmail",
		AllowSearch: true,
		AllowGraph:  true,
		AllowRead:   true,
		AllowWrite:  true,
	})
	require.NoError(t, err)
	client := &http.Client{Timeout: 5 * time.Second}

	forbiddenCases := []struct {
		name string
		path string
		body any
	}{
		{
			name: "graph node ID forged workspace URN",
			path: "/v1/graph/upsert",
			body: GraphUpsertRequest{
				Namespace: "urn:blitz:plugins:gmail",
				Records: []graph.EntityDoc{{
					Ref:   "r1",
					Nodes: []graph.Node{{ID: "urn:blitz:workspaces:11111111-1111-4111-8111-111111111111", Kind: graph.KindEntity}},
				}},
			},
		},
		{
			name: "graph node ID forged other plugin URN",
			path: "/v1/graph/upsert",
			body: GraphUpsertRequest{
				Namespace: "urn:blitz:plugins:gmail",
				Records: []graph.EntityDoc{{
					Ref:   "r1",
					Nodes: []graph.Node{{ID: "urn:blitz:plugins:slack/user/1", Kind: graph.KindPerson}},
				}},
			},
		},
		{
			name: "graph edge SourceID forged cross-namespace URN",
			path: "/v1/graph/upsert",
			body: GraphUpsertRequest{
				Namespace: "urn:blitz:plugins:gmail",
				Records: []graph.EntityDoc{{
					Ref:   "r1",
					Nodes: []graph.Node{{ID: "a", Kind: graph.KindEntity}},
					Edges: []graph.Edge{{SourceID: "urn:blitz:plugins:slack/a", TargetID: "a", Relation: "links_to"}},
				}},
			},
		},
		{
			name: "graph edge TargetID forged cross-namespace URN",
			path: "/v1/graph/upsert",
			body: GraphUpsertRequest{
				Namespace: "urn:blitz:plugins:gmail",
				Records: []graph.EntityDoc{{
					Ref:   "r1",
					Nodes: []graph.Node{{ID: "a", Kind: graph.KindEntity}},
					Edges: []graph.Edge{{SourceID: "a", TargetID: "urn:blitz:workspaces:11111111-1111-4111-8111-111111111111", Relation: "links_to"}},
				}},
			},
		},
		{
			name: "graph upsert source conflicts with partition",
			path: "/v1/graph/upsert",
			body: GraphUpsertRequest{
				Namespace: "urn:blitz:plugins:gmail:inbox",
				Records: []graph.EntityDoc{{
					Source: "sent",
					Ref:    "r1",
					Nodes:  []graph.Node{{ID: "a", Kind: graph.KindEntity}},
				}},
			},
		},
		{
			name: "graph node source conflicts with partition",
			path: "/v1/graph/upsert",
			body: GraphUpsertRequest{
				Namespace: "urn:blitz:plugins:gmail:inbox",
				Records: []graph.EntityDoc{{
					Ref:   "r1",
					Nodes: []graph.Node{{ID: "a", Source: "sent", Kind: graph.KindEntity}},
				}},
			},
		},
		{
			name: "graph node ID targets another partition",
			path: "/v1/graph/upsert",
			body: GraphUpsertRequest{
				Namespace: "urn:blitz:plugins:gmail:inbox",
				Records: []graph.EntityDoc{{
					Ref:   "r1",
					Nodes: []graph.Node{{ID: "urn:blitz:plugins:gmail:sent/a", Kind: graph.KindEntity}},
				}},
			},
		},
		{
			name: "search upsert source conflicts with partition",
			path: "/v1/search/upsert",
			body: SearchUpsertRequest{
				Namespace: "urn:blitz:plugins:gmail:inbox",
				Docs: []BrokerSearchDoc{{
					PushDoc: search.PushDoc{Source: "sent", Ref: "m1", Text: "secret"},
				}},
			},
		},
		{
			name: "search delete source conflicts with partition",
			path: "/v1/search/delete",
			body: SearchDeleteRequest{
				Namespace: "urn:blitz:plugins:gmail:inbox",
				Source:    "sent",
				Refs:      []string{"m1"},
			},
		},
		{
			name: "search query source conflicts with partition",
			path: "/v1/search/query",
			body: SearchQueryRequest{
				Namespace: "urn:blitz:plugins:gmail:inbox",
				Query:     "secret",
				Sources:   []string{"sent"},
			},
		},
	}

	for _, tc := range forbiddenCases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := doBrokerRequest(t, client, http.MethodPost, lease.URL+tc.path, lease.Token, tc.body)
			assert.Equal(t, http.StatusForbidden, code, string(body))
			assert.Contains(t, string(body), "namespace_forbidden")
		})
	}

	// Upsert same doc ref into two separate partitions ("inbox" and "sent").
	code, body := doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/upsert", lease.Token, GraphUpsertRequest{
		Namespace: "urn:blitz:plugins:gmail:inbox",
		Records: []graph.EntityDoc{{
			Ref: "shared-doc",
			Nodes: []graph.Node{
				{ID: "inbox:alice", Label: "Alice SharedTerm", Kind: graph.KindPerson},
				{ID: "inbox:t1", Label: "Inbox Topic", Kind: graph.KindThread},
			},
			Edges: []graph.Edge{{SourceID: "inbox:alice", TargetID: "inbox:t1", Relation: "authored"}},
		}},
	})
	require.Equal(t, http.StatusOK, code, string(body))

	code, body = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/upsert", lease.Token, GraphUpsertRequest{
		Namespace: "urn:blitz:plugins:gmail:sent",
		Records: []graph.EntityDoc{{
			Ref: "shared-doc",
			Nodes: []graph.Node{
				{ID: "sent:bob", Label: "Bob SharedTerm", Kind: graph.KindPerson},
				{ID: "sent:t2", Label: "Sent Topic", Kind: graph.KindThread},
			},
			Edges: []graph.Edge{{SourceID: "sent:bob", TargetID: "sent:t2", Relation: "authored"}},
		}},
	})
	require.Equal(t, http.StatusOK, code, string(body))

	// Partition-scoped overview and query return ONLY "inbox" data.
	code, body = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/query", lease.Token, GraphQueryRequest{
		Namespace: "urn:blitz:plugins:gmail:inbox",
		Operation: "overview",
	})
	require.Equal(t, http.StatusOK, code, string(body))
	var ov GraphQueryResponse
	require.NoError(t, json.Unmarshal(body, &ov))
	require.NotNil(t, ov.Stats)
	assert.Equal(t, 1, ov.Stats.Docs)
	assert.Equal(t, 2, ov.Stats.Nodes)

	code, body = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/query", lease.Token, GraphQueryRequest{
		Namespace: "urn:blitz:plugins:gmail:inbox",
		Operation: "query",
		Query:     "SharedTerm",
	})
	require.Equal(t, http.StatusOK, code, string(body))
	var qr GraphQueryResponse
	require.NoError(t, json.Unmarshal(body, &qr))
	require.NotEmpty(t, qr.Nodes)
	for _, n := range qr.Nodes {
		assert.Equal(t, "inbox", n.Source)
	}

	// Partition-scoped delete removes only "inbox"'s shared-doc, preserving "sent".
	code, body = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/delete", lease.Token, GraphDeleteRequest{
		Namespace: "urn:blitz:plugins:gmail:inbox",
		DocRefs:   []string{"shared-doc"},
	})
	require.Equal(t, http.StatusOK, code, string(body))

	code, body = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/query", lease.Token, GraphQueryRequest{
		Namespace: "urn:blitz:plugins:gmail:inbox",
		Operation: "overview",
	})
	require.Equal(t, http.StatusOK, code, string(body))
	var ovInbox GraphQueryResponse
	require.NoError(t, json.Unmarshal(body, &ovInbox))
	assert.Equal(t, 0, ovInbox.Stats.Nodes)

	code, body = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/query", lease.Token, GraphQueryRequest{
		Namespace: "urn:blitz:plugins:gmail:sent",
		Operation: "overview",
	})
	require.Equal(t, http.StatusOK, code, string(body))
	var ovSent GraphQueryResponse
	require.NoError(t, json.Unmarshal(body, &ovSent))
	assert.Equal(t, 2, ovSent.Stats.Nodes)
}

// TestBrokerRevokePlugin verifies bulk per-plugin lease revocation across HTTP
// and Unix domain socket transports without affecting other plugins (Implements: PIDX-12).
func TestBrokerRevokePlugin(t *testing.T) {
	t.Parallel()
	_, broker := newTestBroker(t)

	var nilBroker *Broker
	assert.Equal(t, 0, nilBroker.RevokePlugin("gmail"))
	assert.Equal(t, 0, broker.RevokePlugin(""))
	assert.Equal(t, 0, broker.RevokePlugin("unknown"))

	lHTTP, err := broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true, AllowRead: true})
	require.NoError(t, err)
	lUnix, err := broker.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true, AllowRead: true, UseUnixSocket: true})
	require.NoError(t, err)
	lOther, err := broker.IssueLease(LeaseRequest{Plugin: "slack", AllowSearch: true, AllowRead: true})
	require.NoError(t, err)

	require.FileExists(t, lUnix.SocketPath)
	assert.Equal(t, 2, broker.RevokePlugin("Gmail"))
	assert.Equal(t, 0, broker.RevokePlugin("gmail"))
	_, statErr := os.Stat(lUnix.SocketPath)
	assert.True(t, os.IsNotExist(statErr), "Unix socket should be removed after RevokePlugin")

	client := &http.Client{Timeout: 5 * time.Second}
	code, _ := doBrokerRequest(t, client, http.MethodGet, lHTTP.URL+"/v1/search/status", lHTTP.Token, nil)
	assert.Equal(t, http.StatusUnauthorized, code)

	code, _ = doBrokerRequest(t, client, http.MethodGet, lOther.URL+"/v1/search/status", lOther.Token, nil)
	assert.Equal(t, http.StatusOK, code)
}
