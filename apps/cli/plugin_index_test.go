// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePluginIndexSettings struct {
	status    *client.PluginIndexStatus
	statusErr error
	clearNS   string
	clearErr  error
	gotName   string
}

func (f *fakePluginIndexSettings) GetPluginIndexStatus(_ context.Context, name string) (*client.PluginIndexStatus, error) {
	f.gotName = name
	return f.status, f.statusErr
}

func (f *fakePluginIndexSettings) ClearPluginIndex(_ context.Context, name string) (string, error) {
	f.gotName = name
	return f.clearNS, f.clearErr
}

// TestPluginIndexCommands verifies `blitz plugin index status|clear <name>` in
// text, JSON, and error modes (Implements: PIDX-14).
func TestPluginIndexCommands(t *testing.T) {
	isolate(t)
	orig := attachPluginIndexSettings
	t.Cleanup(func() { attachPluginIndexSettings = orig })

	fake := &fakePluginIndexSettings{
		status: &client.PluginIndexStatus{
			Plugin:      "gmail",
			Namespace:   "urn:blitz:plugins:gmail",
			Dir:         "/home/u/.blitz/plugins/gmail/index",
			Open:        true,
			Docs:        42,
			Nodes:       18,
			Edges:       30,
			Communities: 3,
			Quotas: client.PluginIndexQuotas{
				MaxDocs:     100000,
				MaxNodes:    50000,
				MaxEdges:    200000,
				MaxDocBytes: 262144,
			},
		},
		clearNS: "urn:blitz:plugins:gmail",
	}
	attachPluginIndexSettings = func(context.Context) (pluginIndexSettingsClient, error) {
		return fake, nil
	}

	out, err := runCLI(t, "plugin", "index", "status", "gmail")
	require.NoError(t, err, out)
	assert.Equal(t, "gmail", fake.gotName)
	assert.Contains(t, out, "urn:blitz:plugins:gmail")
	assert.Contains(t, out, "open")
	assert.Contains(t, out, "42 / 100000")
	assert.Contains(t, out, "18 / 50000")
	assert.Contains(t, out, "30 / 200000")

	out, err = runCLI(t, "plugin", "index", "status", "--json", "gmail")
	require.NoError(t, err, out)
	var gotStatus client.PluginIndexStatus
	require.NoError(t, json.Unmarshal([]byte(out), &gotStatus))
	assert.Equal(t, "urn:blitz:plugins:gmail", gotStatus.Namespace)
	assert.Equal(t, 42, gotStatus.Docs)

	out, err = runCLI(t, "plugin", "index", "clear", "gmail")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Cleared plugin index for gmail (urn:blitz:plugins:gmail).")

	out, err = runCLI(t, "plugin", "index", "clear", "--json", "gmail")
	require.NoError(t, err, out)
	var gotClear map[string]string
	require.NoError(t, json.Unmarshal([]byte(out), &gotClear))
	assert.Equal(t, "cleared", gotClear["status"])
	assert.Equal(t, "urn:blitz:plugins:gmail", gotClear["namespace"])

	// Unknown plugin maps to exitUsage.
	fake.statusErr = api.ErrPluginNotFound
	_, err = runCLI(t, "plugin", "index", "status", "missing")
	assert.Equal(t, exitUsage, exitCodeFor(err))

	fake.clearErr = errors.New("boom")
	_, err = runCLI(t, "plugin", "index", "clear", "gmail")
	assert.ErrorContains(t, err, "boom")
}

// TestSearchAndGraphNamespaceFlags verifies --namespace / --urn parsing and
// helper behavior for `blitz search` and `blitz graph` (Implements: PIDX-14).
func TestSearchAndGraphNamespaceFlags(t *testing.T) {
	assert.Equal(t, []string{"urn:blitz:plugins:gmail", "workspace"}, combineSearchNamespaces([]string{" urn:blitz:plugins:gmail "}, []string{"workspace", ""}))
	assert.True(t, includesWorkspaceNamespace(nil))
	assert.True(t, includesWorkspaceNamespace([]string{"workspace", "urn:blitz:plugins:gmail"}))
	assert.False(t, includesWorkspaceNamespace([]string{"urn:blitz:plugins:gmail"}))

	q, err := parseGraphArgs(graphOptions{namespace: "urn:blitz:plugins:gmail"}, []string{"query", "Alice"})
	require.NoError(t, err)
	assert.Equal(t, "urn:blitz:plugins:gmail", q.Namespace)
	assert.Equal(t, "query", q.Operation)
	assert.Equal(t, "Alice", q.Query)

	q2, err := parseGraphArgs(graphOptions{urn: "urn:blitz:plugins:gmail"}, []string{"overview"})
	require.NoError(t, err)
	assert.Equal(t, "urn:blitz:plugins:gmail", q2.Namespace)

	_, err = parseGraphArgs(graphOptions{namespace: "urn:blitz:plugins:a", urn: "urn:blitz:plugins:b"}, []string{"overview"})
	assert.Equal(t, exitUsage, exitCodeFor(err))
}
