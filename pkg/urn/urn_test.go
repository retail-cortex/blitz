// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package urn

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	ws  = "9b2f0c4e-1d2a-4b7e-9f00-1c2d3e4f5a6b"
	job = "51aa7e10-0b6c-4c2a-8d1e-2f3a4b5c6d7e"
	run = "e8030f9a-7b1c-4d2e-a3f4-5b6c7d8e9f01"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		name, in, out string
		want          Name
	}{
		{name: "a run", in: "urn:blitz:runs:" + run, want: Name{Kind: Runs, IDs: []string{run}}},
		{name: "any case", in: "URN:Blitz:runs:" + "E8030F9A-7B1C-4D2E-A3F4-5B6C7D8E9F01", out: "urn:blitz:runs:" + run, want: Name{Kind: Runs, IDs: []string{run}}},
		{name: "a collection", in: "urn:blitz:jobs", want: Name{Kind: Jobs}},
		{name: "a run's artifacts", in: "urn:blitz:artifacts:" + ws + ":" + job + ":" + run, want: Name{Kind: Artifacts, IDs: []string{ws, job, run}}},
		{name: "one job's artifacts", in: "urn:blitz:artifacts:" + ws + ":" + job, want: Name{Kind: Artifacts, IDs: []string{ws, job}}},
		{name: "a file", in: "urn:blitz:artifacts:" + ws + ":" + job + ":" + run + "/out/sales%20by%20week.png",
			want: Name{Kind: Artifacts, IDs: []string{ws, job, run}, Path: "out/sales by week.png"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, err := Parse(tc.in)
			require.NoError(t, err)
			assert.Equal(t, tc.want, n)
			out := tc.out
			if out == "" {
				out = tc.in
			}
			assert.Equal(t, out, n.String())
		})
	}
}

func TestParseRefuses(t *testing.T) {
	for _, in := range []string{
		"",
		"urn:other:runs:" + run,
		"urn:blitz:",
		"urn:blitz:moons:" + run,
		"urn:blitz:runs:not-an-id",
		"urn:blitz:runs:" + run + ":" + run,
		"urn:blitz:runs:" + run + "/a.txt",
		"urn:blitz:artifacts:" + ws + ":" + job + "/a.txt",
		"urn:blitz:artifacts:" + ws + ":" + job + ":" + run + "/",
		"urn:blitz:artifacts:" + ws + ":" + job + ":" + run + "/a//b",
		"urn:blitz:artifacts:" + ws + ":" + job + ":" + run + "/../x",
		"urn:blitz:artifacts:" + ws + ":" + job + ":" + run + "/a%2Fb",
		"urn:blitz:artifacts:" + ws + ":" + job + ":" + run + "/a%zz",
	} {
		t.Run(in, func(t *testing.T) {
			_, err := Parse(in)
			assert.ErrorIs(t, err, ErrName)
		})
	}
}

func TestNew(t *testing.T) {
	n, err := New(Artifacts, ws, job, run)
	require.NoError(t, err)
	assert.False(t, n.IsCollection())
	f, err := n.File("out/report.csv")
	require.NoError(t, err)
	assert.Equal(t, "urn:blitz:artifacts:"+ws+":"+job+":"+run+"/out/report.csv", f.String())

	p, ok := f.Parent()
	require.True(t, ok)
	assert.Equal(t, n, p)
	p, ok = n.Parent()
	require.True(t, ok)
	assert.Equal(t, "urn:blitz:artifacts:"+ws+":"+job, p.String())
	_, ok = Name{Kind: Runs}.Parent()
	assert.False(t, ok)
	assert.True(t, Name{Kind: Runs}.IsCollection())

	_, err = New(Runs, "x")
	require.ErrorIs(t, err, ErrName)
	r, err := New(Runs, run)
	require.NoError(t, err)
	_, err = r.File("a.txt")
	require.ErrorIs(t, err, ErrName)
}

func TestText(t *testing.T) {
	n, err := New(Jobs, job)
	require.NoError(t, err)
	b, err := json.Marshal(struct{ URN Name }{n})
	require.NoError(t, err)
	assert.JSONEq(t, `{"URN": "urn:blitz:jobs:`+job+`"}`, string(b))

	var back struct{ URN Name }
	require.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, n, back.URN)
	assert.Error(t, json.Unmarshal([]byte(`{"URN": "urn:blitz:moons"}`), &back))
}

func TestPluginsAndHelpers(t *testing.T) {
	// PIDX-01: valid plugin URNs
	for _, tc := range []struct {
		name, in, out, ns string
		want              Name
	}{
		{name: "collection", in: "urn:blitz:plugins", ns: "urn:blitz:plugins", want: Name{Kind: Plugins}},
		{name: "plugin only", in: "urn:blitz:plugins:gmail", ns: "urn:blitz:plugins:gmail", want: Name{Kind: Plugins, IDs: []string{"gmail"}}},
		{name: "upper case normalized", in: "URN:BLITZ:plugins:GMAIL:Primary", out: "urn:blitz:plugins:gmail:primary", ns: "urn:blitz:plugins:gmail:primary", want: Name{Kind: Plugins, IDs: []string{"gmail", "primary"}}},
		{name: "plugin with path", in: "urn:blitz:plugins:gmail/threads/123", ns: "urn:blitz:plugins:gmail", want: Name{Kind: Plugins, IDs: []string{"gmail"}, Path: "threads/123"}},
		{name: "plugin partition and path", in: "urn:blitz:plugins:gmail:work/msg%201", ns: "urn:blitz:plugins:gmail:work", want: Name{Kind: Plugins, IDs: []string{"gmail", "work"}, Path: "msg 1"}},
		{name: "punctuation allowed", in: "urn:blitz:plugins:my_plugin-v1.2", ns: "urn:blitz:plugins:my_plugin-v1.2", want: Name{Kind: Plugins, IDs: []string{"my_plugin-v1.2"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, err := Parse(tc.in)
			require.NoError(t, err)
			assert.Equal(t, tc.want, n)
			out := tc.out
			if out == "" {
				out = tc.in
			}
			assert.Equal(t, out, n.String())
			assert.Equal(t, tc.ns, n.Namespace())
		})
	}

	// PIDX-01: invalid plugin URNs
	for _, in := range []string{
		"urn:blitz:plugins:",
		"urn:blitz:plugins:-bad",
		"urn:blitz:plugins:bad$name",
		"urn:blitz:plugins:a:b:c",
		"urn:blitz:plugins/orphan",
		"urn:blitz:plugins:gmail/../escape",
		"urn:blitz:plugins:gmail/a//b",
	} {
		t.Run("reject_"+in, func(t *testing.T) {
			_, err := Parse(in)
			assert.ErrorIs(t, err, ErrName)
		})
	}

	p, err := ForPlugin("Gmail", "Work", "msg/42")
	require.NoError(t, err)
	assert.Equal(t, "urn:blitz:plugins:gmail:work/msg/42", p.String())
	assert.Equal(t, "urn:blitz:plugins:gmail:work", p.Namespace())

	_, err = ForPlugin("", "", "msg/42")
	assert.ErrorIs(t, err, ErrName)

	// PIDX-02: deterministic local workspace UUIDv5
	w1 := ForWorkspace("/tmp/repo-a")
	w2 := ForWorkspace("/tmp/repo-a")
	w3 := ForWorkspace("/tmp/repo-b")
	assert.Equal(t, w1, w2)
	assert.NotEqual(t, w1, w3)
	parsed, err := Parse(w1.String())
	require.NoError(t, err)
	assert.Equal(t, w1, parsed)
	assert.Equal(t, w1.String(), w1.Namespace())
	assert.Equal(t, LocalWorkspaceID("/tmp/repo-a"), w1.IDs[0])

	// PIDX-03: HasPrefix
	scopeAll, _ := Parse("urn:blitz:plugins")
	scopeGmail, _ := Parse("urn:blitz:plugins:gmail")
	scopeWork, _ := Parse("urn:blitz:plugins:gmail:work")
	scopeMsg, _ := Parse("urn:blitz:plugins:gmail:work/msg")
	scopeOther, _ := Parse("urn:blitz:plugins:slack")

	assert.True(t, p.HasPrefix(scopeAll))
	assert.True(t, p.HasPrefix(scopeGmail))
	assert.True(t, p.HasPrefix(scopeWork))
	assert.True(t, p.HasPrefix(scopeMsg))
	assert.False(t, p.HasPrefix(scopeOther))
	assert.False(t, scopeGmail.HasPrefix(scopeWork))
	assert.False(t, p.HasPrefix(w1))

	msgExact, _ := Parse("urn:blitz:plugins:gmail:work/msg")
	msgSibling, _ := Parse("urn:blitz:plugins:gmail:work/msg2")
	assert.True(t, msgExact.HasPrefix(scopeMsg))
	assert.False(t, msgSibling.HasPrefix(scopeMsg))
}
