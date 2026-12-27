// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"bytes"
	"context"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type graphStubBackend struct {
	api.Backend
	got api.GraphQuery
	res api.GraphResult
	err error
}

func (g *graphStubBackend) QueryGraph(_ context.Context, q api.GraphQuery) (api.GraphResult, error) {
	g.got = q
	return g.res, g.err
}

func TestParseSlashGraphQuery(t *testing.T) {
	cases := []struct {
		name    string
		rest    string
		want    api.GraphQuery
		wantErr bool
	}{
		{name: "empty", rest: "", want: api.GraphQuery{Operation: "overview"}},
		{name: "overview", rest: "overview", want: api.GraphQuery{Operation: "overview"}},
		{name: "query", rest: "query auth flow", want: api.GraphQuery{Operation: "query", Query: "auth flow"}},
		{name: "shorthand", rest: "auth flow", want: api.GraphQuery{Operation: "query", Query: "auth flow"}},
		{name: "neighbors", rest: "neighbors HandleLogin", want: api.GraphQuery{Operation: "neighbors", Query: "HandleLogin"}},
		{name: "path", rest: "path A B", want: api.GraphQuery{Operation: "path", Query: "A", Target: "B"}},
		{name: "community", rest: "community 3", want: api.GraphQuery{Operation: "community", CommunityID: 3}},
		{name: "namespace flag", rest: "--namespace urn:blitz:plugins:gmail query Alice", want: api.GraphQuery{Operation: "query", Query: "Alice", Namespace: "urn:blitz:plugins:gmail"}},
		{name: "urn flag", rest: "--urn=urn:blitz:plugins:gmail overview", want: api.GraphQuery{Operation: "overview", Namespace: "urn:blitz:plugins:gmail"}},
		{name: "bad community", rest: "community xyz", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseSlashGraphQuery(tc.rest)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestRunSlashGraphAndPrint(t *testing.T) {
	app := newTestApp(t, nil)
	stub := &graphStubBackend{
		Backend: app.Workspace,
		res:     api.GraphResult{Operation: "overview", Text: "Graph: 5 nodes, 4 edges"},
	}
	app.Workspace = stub

	out := stripANSI(captureStdout(t, func() {
		runSlashGraph(context.Background(), app, "overview", nil)
	}))
	assert.Equal(t, api.GraphQuery{Operation: "overview"}, stub.got)
	assert.Contains(t, out, "Graph: 5 nodes, 4 edges")

	stub.err = api.ErrGraphDisabled
	out = stripANSI(captureStdout(t, func() {
		runSlashGraph(context.Background(), app, "query x", nil)
	}))
	assert.Contains(t, out, api.ErrGraphDisabled.Error())

	var buf bytes.Buffer
	PrintGraphResult(&buf, api.GraphResult{Operation: "query", Summary: "2 nodes matched"})
	assert.Equal(t, "2 nodes matched\n", buf.String())

	buf.Reset()
	PrintGraphResult(&buf, api.GraphResult{Operation: "community", Nodes: make([]api.GraphNode, 2), Edges: make([]api.GraphEdge, 1)})
	assert.Equal(t, "graph (community): 2 nodes, 1 edges, 0 communities\n", buf.String())
}
