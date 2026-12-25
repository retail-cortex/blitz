// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprise

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
)

func samplePolicy() map[string]any {
	return map[string]any{
		"schema":     2,
		"policy":     map[string]any{"refresh": "5m", "connectors": map[string]any{"own": true}, "models": map[string]any{"own": map[string]any{"ollama": map[string]any{"allowed": true, "models": []string{"llama3*"}}}}},
		"explain":    map[string]any{"connectors.own": map[string]any{"value": true, "level": "group", "by": []string{"Data"}}},
		"rules":      []map[string]any{{"kind": "rule", "name": "tested", "body": "Say how it was tested."}},
		"guardrails": []map[string]any{{"kind": "guardrail", "name": "no-pii", "body": "---\nstage: output\n---\nNo personal data."}},
		"expires":    time.Now().Add(7 * 24 * time.Hour).UTC().Truncate(time.Second),
	}
}

// EN-38, EN-39: the person's own policy from /api/v1/policy, with why,
// and their rules and guardrails laid out; the catalog's policy.json no
// longer overwrites it; a service before it (404) leaves the catalog's.
func TestPolicy(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	_, err := c.RefreshPolicy(ctx, dir)
	assert.ErrorIs(t, err, ErrNoPolicyAPI, "a service before /api/v1/policy")

	s.Policy = samplePolicy()
	changed, err := c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)
	assert.True(t, changed)
	raw, err := os.ReadFile(filepath.Join(dir, PolicyFile))
	require.NoError(t, err)
	var st struct {
		Policy  config.OrgPolicy
		Explain map[string]config.PolicyDecision
	}
	require.NoError(t, json.Unmarshal(raw, &st))
	assert.True(t, st.Policy.Connectors.Own)
	ok, models := st.Policy.OwnProvider("ollama")
	assert.True(t, ok)
	assert.Equal(t, []string{"llama3*"}, models)
	assert.Equal(t, []string{"Data"}, st.Explain["connectors.own"].By)
	assert.FileExists(t, filepath.Join(dir, "policy", "rules", "tested.md"))
	assert.FileExists(t, filepath.Join(dir, "policy", "guardrails", "no-pii.md"))

	changed, err = c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)
	assert.False(t, changed, "unchanged: 304")

	// A catalog version now leaves the policy's policy.json as it is.
	s.Catalog = map[string]enterprisetest.CatalogFile{"rules/style.md": {Kind: "rule", Name: "style", Lock: "default", Data: "Use Go."}}
	s.CatalogPolicy = map[string]any{"connectors": map[string]any{"own": false}}
	_, _, err = c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)
	again, err := os.ReadFile(filepath.Join(dir, PolicyFile))
	require.NoError(t, err)
	assert.Equal(t, string(raw), string(again))
}

func TestPolicyErrors(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	s.Policy = samplePolicy()
	_, err := c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)

	t.Run("a rule named to leave its folder is refused", func(t *testing.T) {
		s.Policy["rules"] = []map[string]any{{"kind": "rule", "name": "../evil", "body": "x"}}
		_, err := c.RefreshPolicy(ctx, dir)
		assert.ErrorContains(t, err, "can't be a file")
		assert.FileExists(t, filepath.Join(dir, "policy", "rules", "tested.md"), "the last kept")
	})
	t.Run("refused: says so, the last kept", func(t *testing.T) {
		s.PolicyRefused = http.StatusForbidden
		defer func() { s.PolicyRefused = 0 }()
		_, err := c.RefreshPolicy(ctx, dir)
		ref, ok := errors.AsType[*Refusal](err)
		require.True(t, ok, "%v", err)
		assert.Equal(t, "Not for you.", ref.Message)
		assert.FileExists(t, filepath.Join(dir, "policy", "rules", "tested.md"))
	})
	t.Run("signed out by the service: renewed next time", func(t *testing.T) {
		s.PolicyRefused = http.StatusUnauthorized
		defer func() { s.PolicyRefused = 0 }()
		_, err := c.RefreshPolicy(ctx, dir)
		ref, ok := errors.AsType[*Refusal](err)
		require.True(t, ok, "%v", err)
		assert.Equal(t, http.StatusUnauthorized, ref.Status)
	})
	t.Run("a folder that can't be written", func(t *testing.T) {
		s.Policy["rules"] = []map[string]any{{"kind": "rule", "name": "other", "body": "x"}}
		file := filepath.Join(t.TempDir(), "a-file")
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		_, err := c.RefreshPolicy(ctx, file)
		assert.Error(t, err)
	})
	t.Run("forged: refused, the last kept", func(t *testing.T) {
		s.Policy["rules"] = []map[string]any{}
		s.Forged = true
		defer func() { s.Forged = false }()
		_, err := c.RefreshPolicy(ctx, dir)
		assert.ErrorIs(t, err, ErrSignature)
	})
}

func makePolicyItem(kind, name, version, state string, on bool, files map[string]string, deps ...map[string]any) map[string]any {
	it := map[string]any{"kind": kind, "name": name, "version": version, "sha256": agentpkg.Digest(files), "state": state, "on": on, "deps": deps}
	if on {
		it["files"] = files
	}
	return it
}

func samplePolicyItems() ([]map[string]any, map[string]string, map[string]string, map[string]string) {
	agentFiles := map[string]string{"agents/reviewer.md": "---\nname: reviewer\nskills: [sql-review@1.x]\n---\nReview."}
	v1 := map[string]string{"skills/sql-review/SKILL.md": "---\nname: sql-review\ndescription: v1\n---\nOne.", "skills/sql-review/scripts/a.sh": "echo 1"}
	v2 := map[string]string{"skills/sql-review/SKILL.md": "---\nname: sql-review\ndescription: v2\n---\nTwo."}
	flow := map[string]string{"workflows/notes.flow.yaml": "nodes: [{id: a, type: read_file, path: x.md}]\n"}
	items := []map[string]any{
		makePolicyItem("agent", "reviewer", "1.0.0", "required", true, agentFiles, map[string]any{"kind": "skill", "name": "sql-review", "range": "1.x", "resolved": "1.0.0"}),
		makePolicyItem("skill", "sql-review", "1.0.0", "dependency", true, v1),
		makePolicyItem("skill", "sql-review", "2.0.0", "available", true, v2),
		makePolicyItem("workflow", "notes", "1.0.0", "available", false, flow),
	}
	return items, agentFiles, v2, flow
}

// EN-80, EN-82, EN-83: the library's assets the person has, laid out by
// state, each skill's versions side by side, the index of what's offered;
// an available one switched on, a required one not off.
func TestPolicyItems(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	items, _, _, flow := samplePolicyItems()
	s.Policy = map[string]any{
		"schema": 2, "policy": map[string]any{"refresh": "5m"}, "explain": map[string]any{},
		"rules": []any{}, "guardrails": []any{}, "items": items,
		"expires": time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC),
	}
	_, err := c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)
	pol := filepath.Join(dir, "policy")
	assert.FileExists(t, filepath.Join(pol, "required", "agents", "reviewer.md"))
	assert.FileExists(t, filepath.Join(pol, "available", "skills", "sql-review", "SKILL.md"))
	assert.NoFileExists(t, filepath.Join(pol, "available", "skills", "sql-review", "scripts", "a.sh"), "2.0.0's files alone")
	assert.FileExists(t, filepath.Join(pol, "versions", "skills", "sql-review@1.0.0", "scripts", "a.sh"))
	assert.FileExists(t, filepath.Join(pol, "versions", "skills", "sql-review@2.0.0", "SKILL.md"))
	assert.NoFileExists(t, filepath.Join(pol, "available", "workflows", "notes.flow.yaml"), "available and off: not laid out")
	org := config.OrgLayer{PolicyDir: pol}
	assets := org.Assets()
	require.Len(t, assets, 4)
	assert.Equal(t, "1.0.0", assets[0].Deps[0].Resolved)
	assert.Equal(t, filepath.Join(pol, "required", "agents"), org.ItemDir(config.OrgRequired, "agents"))
	assert.Equal(t, filepath.Join(pol, "versions", "skills", "sql-review@1.0.0"), org.VersionDir("sql-review", "1.0.0"))

	// Switched on, it comes with the next policy.
	a, err := c.SetItem(ctx, "workflow", "notes", true)
	require.NoError(t, err)
	assert.True(t, a.On)
	items[3]["files"] = flow
	_, err = c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(pol, "available", "workflows", "notes.flow.yaml"))
	_, err = c.SetItem(ctx, "agent", "reviewer", false)
	ref, ok := errors.AsType[*Refusal](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, "required", ref.Code)
}

// An asset whose files aren't its own, clash, have a bad name, or don't
// match its digest is refused and the last policy kept (EN-80).
func TestPolicyItemValidation(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	items, agentFiles, v2, _ := samplePolicyItems()
	s.Policy = map[string]any{
		"schema": 2, "policy": map[string]any{"refresh": "5m"}, "explain": map[string]any{},
		"rules": []any{}, "guardrails": []any{}, "items": items,
		"expires": time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC),
	}
	_, err := c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)
	pol := filepath.Join(dir, "policy")

	t.Run("files that aren't its digest's", func(t *testing.T) {
		items[0]["sha256"] = "0000"
		defer func() { items[0]["sha256"] = agentpkg.Digest(agentFiles) }()
		_, err := c.RefreshPolicy(ctx, dir)
		assert.ErrorContains(t, err, "doesn't match its digest")
		assert.FileExists(t, filepath.Join(pol, "required", "agents", "reviewer.md"), "the last kept")
	})
	t.Run("a file that isn't its own", func(t *testing.T) {
		bad := map[string]string{"skills/sql-review/SKILL.md": "x", "agents/evil.md": "x"}
		items[2]["files"], items[2]["sha256"] = bad, agentpkg.Digest(bad)
		defer func() { items[2]["files"], items[2]["sha256"] = v2, agentpkg.Digest(v2) }()
		_, err := c.RefreshPolicy(ctx, dir)
		assert.ErrorContains(t, err, "isn't its own")
	})
	t.Run("files that can't be laid out", func(t *testing.T) {
		clash := map[string]string{"skills/sql-review/SKILL.md": "x", "skills/sql-review/SKILL.md/more": "y"}
		items[2]["files"], items[2]["sha256"] = clash, agentpkg.Digest(clash)
		defer func() { items[2]["files"], items[2]["sha256"] = v2, agentpkg.Digest(v2) }()
		_, err := c.RefreshPolicy(ctx, dir)
		assert.Error(t, err)
		assert.FileExists(t, filepath.Join(pol, "required", "agents", "reviewer.md"), "the last kept")
	})
	t.Run("a name that can't be a file", func(t *testing.T) {
		evil := map[string]string{"agents/../x.md": "x"}
		items[0]["name"], items[0]["files"], items[0]["sha256"] = "../x", evil, agentpkg.Digest(evil)
		defer func() {
			items[0]["name"], items[0]["files"], items[0]["sha256"] = "reviewer", agentFiles, agentpkg.Digest(agentFiles)
		}()
		_, err := c.RefreshPolicy(ctx, dir)
		assert.ErrorContains(t, err, "can't be a file")
	})
}

// A policy newer than this client reads isn't taken: it may hold
// restrictions it doesn't know, so the policy kept stays (EN-33b;
// security review enterprise#6).
func TestPolicyNewerSchemaRefused(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	s.Mu.Lock()
	s.Policy = map[string]any{"schema": PolicySchema, "policy": map[string]any{"refresh": "5m"}, "explain": map[string]any{}, "rules": []any{}, "guardrails": []any{}}
	s.Mu.Unlock()
	_, err := c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)
	kept, err := os.ReadFile(filepath.Join(dir, "policy.json"))
	require.NoError(t, err)

	s.Mu.Lock()
	s.Policy = map[string]any{"schema": PolicySchema + 1, "policy": map[string]any{"refresh": "1m"}, "explain": map[string]any{}, "rules": []any{}, "guardrails": []any{}}
	s.Mu.Unlock()
	_, err = c.RefreshPolicy(ctx, dir)
	require.ErrorIs(t, err, ErrPolicySchema)
	now, err := os.ReadFile(filepath.Join(dir, "policy.json"))
	require.NoError(t, err)
	assert.Equal(t, string(kept), string(now), "the policy kept stays")

	// With policy.json gone, the ETag isn't sent: the policy comes again
	// (security review enterprise#9: a 304 left none for ever).
	s.Mu.Lock()
	s.Policy["schema"] = PolicySchema
	s.Mu.Unlock()
	require.NoError(t, os.Remove(filepath.Join(dir, "policy.json")))
	changed, err := c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.FileExists(t, filepath.Join(dir, "policy.json"))
}

// A swap that can't put the new policy in place puts the old one back:
// never no policy/ at all (EN-33c, security review enterprise#10).
func TestSwapPolicyFailureKeepsTheOld(t *testing.T) {
	dir := t.TempDir()
	cur := filepath.Join(dir, policyDir)
	require.NoError(t, os.MkdirAll(filepath.Join(cur, "rules"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(cur, "rules", "kept.md"), []byte("x"), 0o600))
	err := swapPolicy(dir, filepath.Join(dir, "no-such-next"))
	require.Error(t, err)
	assert.FileExists(t, filepath.Join(cur, "rules", "kept.md"), "the old policy is back")
	assert.NoDirExists(t, filepath.Join(dir, policyDir+".old"))

	next := filepath.Join(dir, "staged")
	require.NoError(t, os.MkdirAll(filepath.Join(next, "rules"), 0o700))
	require.NoError(t, swapPolicy(dir, next))
	assert.NoFileExists(t, filepath.Join(cur, "rules", "kept.md"), "swapped")
	assert.False(t, policyTookOver(dir), "no ETag, no policy.json")
}

// A policy kept within a day of its expiry is fetched whole, not asked
// for with its ETag: a service whose ETag leaves the expiry out answers
// 304 to an unchanged policy for ever, and the policy ran out however
// often Blitz asked (EN-33d; the owner, 2026-11-24).
func TestPolicyRenewedNearItsExpiry(t *testing.T) {
	_, s, c, _, clock := setup(t)
	now := *clock
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	policy := func(expires time.Time) map[string]any {
		return map[string]any{"schema": PolicySchema, "policy": map[string]any{"refresh": "15m"}, "explain": map[string]any{},
			"rules": []any{}, "guardrails": []any{}, "expires": expires.UTC().Truncate(time.Second)}
	}
	kept := func() time.Time { return keptExpiry(dir) }

	s.Mu.Lock()
	s.Policy = policy(now.Add(5 * 24 * time.Hour))
	s.Mu.Unlock()
	_, err := c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)
	first := kept()

	// Days left: an unchanged policy is a 304, the expiry kept.
	s.Mu.Lock()
	s.Policy = policy(now.Add(7 * 24 * time.Hour))
	s.Mu.Unlock()
	changed, err := c.RefreshPolicy(ctx, dir)
	require.NoError(t, err)
	assert.False(t, changed, "304")
	assert.True(t, first.Equal(kept()))

	// Kept with 12 hours left, the same policy is fetched whole, renewed.
	for _, left := range []time.Duration{12 * time.Hour, -time.Hour} {
		s.Mu.Lock()
		s.Policy = policy(now.Add(left))
		s.Mu.Unlock()
		require.NoError(t, os.Remove(filepath.Join(dir, policyETag))) // so it's kept with that expiry
		_, err = c.RefreshPolicy(ctx, dir)
		require.NoError(t, err)
		require.WithinDuration(t, now.Add(left), kept(), time.Minute)
		s.Mu.Lock()
		s.Policy = policy(now.Add(7 * 24 * time.Hour))
		s.Mu.Unlock()
		_, err = c.RefreshPolicy(ctx, dir)
		require.NoError(t, err)
		assert.WithinDuration(t, now.Add(7*24*time.Hour), kept(), time.Minute, "%s left: renewed though unchanged", left)
	}
}
