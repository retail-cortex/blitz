// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprise

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	"github.com/retail-cortex/blitz/pkg/secrets"
)

func seedCatalog(s *enterprisetest.Service) {
	s.Catalog = map[string]enterprisetest.CatalogFile{
		"agents/reviewer.md":     {Kind: "agent", Name: "reviewer", Lock: "locked", Data: "---\nname: reviewer\n---\nReview."},
		"rules/style.md":         {Kind: "rule", Name: "style", Lock: "default", Data: "Use Go."},
		"skills/deploy/SKILL.md": {Kind: "skill", Name: "deploy", Lock: "default", Data: "---\nname: deploy\n---\nDeploy."},
		"skills/deploy/run.sh":   {Kind: "skill_file", Name: "deploy", Lock: "default", Data: "echo hi"},
	}
	s.CatalogPolicy = map[string]any{
		"models":     map[string]any{"own_providers": true},
		"tools":      map[string]any{"off": []string{"web_fetch"}},
		"connectors": map[string]any{"own": true, "kinds": []string{"postgres"}},
		"plugins":    map[string]any{"own": false},
	}
	s.CatalogExpiry = time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)
}

// The organization's catalog: fetched once signed in, checked, its files
// fetched by hash and laid out as default and locked layers with the
// policy beside them, asked again with its ETag, and files kept across
// versions (EN-30 to EN-33).
func TestCatalog(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	_, _, err := c.RefreshCatalog(ctx, dir)
	assert.ErrorIs(t, err, ErrNotSignedIn)
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	m, changed, err := c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)
	assert.Nil(t, m, "none published")
	assert.False(t, changed)

	seedCatalog(s)
	m, changed, err = c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)
	require.NotNil(t, m)
	assert.True(t, changed)
	assert.Len(t, m.Files, 4)
	assert.True(t, m.Policy.Models.OwnProviders)
	assert.Equal(t, []string{"web_fetch"}, m.Policy.Tools.Off)
	assert.Equal(t, s.CatalogExpiry, m.Expires.UTC())
	defaults, locked := LayerDirs(dir)
	data, err := os.ReadFile(filepath.Join(locked, "agents", "reviewer.md"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "Review.")
	assert.FileExists(t, filepath.Join(defaults, "rules", "style.md"))
	assert.FileExists(t, filepath.Join(defaults, "skills", "deploy", "run.sh"))
	assert.NoFileExists(t, filepath.Join(defaults, "agents", "reviewer.md"))
	policy, err := os.ReadFile(filepath.Join(dir, PolicyFile))
	require.NoError(t, err)
	assert.Contains(t, string(policy), `"own_providers":true`)
	// What config reads from policy.json is what the service sent,
	// connections too (N26 safety-enterprise#4).
	var st struct{ Policy config.OrgPolicy }
	require.NoError(t, json.Unmarshal(policy, &st))
	assert.True(t, st.Policy.Connectors.Own)
	assert.Equal(t, []string{"postgres"}, st.Policy.Connectors.Kinds)
	assert.Equal(t, []string{"web_fetch"}, st.Policy.Tools.Off)
	require.NotNil(t, st.Policy.Plugins.Own, "plugins too (EN-35)")
	assert.False(t, *st.Policy.Plugins.Own)
	assert.Equal(t, m, LoadCatalog(dir))

	again, changed, err := c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)
	assert.False(t, changed, "unchanged: 304")
	assert.Equal(t, m, again)

	t.Run("a new version: only its new files fetched", func(t *testing.T) {
		calls := s.FileCalls
		s.Catalog["commands/ship.md"] = enterprisetest.CatalogFile{Kind: "command", Name: "ship", Lock: "default", Data: "Ship it."}
		delete(s.Catalog, "rules/style.md")
		m, changed, err := c.RefreshCatalog(ctx, dir)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Len(t, m.Files, 4)
		assert.Equal(t, calls+1, s.FileCalls)
		assert.NoFileExists(t, filepath.Join(defaults, "rules", "style.md"), "gone from the layers")
		assert.FileExists(t, filepath.Join(defaults, "commands", "ship.md"))
	})
}

// Corrupt hashes, path escapes, forged manifests, and catalog watch streams.
func TestCatalogValidationAndWatch(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	seedCatalog(s)
	_, _, err := c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)
	defaults, _ := LayerDirs(dir)

	t.Run("a file that doesn't match its hash: the last catalog kept", func(t *testing.T) {
		s.Catalog["rules/bad.md"] = enterprisetest.CatalogFile{Kind: "rule", Name: "bad", Lock: "default", Data: "Bad.", Corrupt: true}
		got, _, err := c.RefreshCatalog(ctx, dir)
		assert.ErrorIs(t, err, ErrSignature)
		assert.Len(t, got.Files, 4)
		assert.NoFileExists(t, filepath.Join(defaults, "rules", "bad.md"))
		delete(s.Catalog, "rules/bad.md")
	})
	t.Run("a path outside the catalog is refused", func(t *testing.T) {
		s.Catalog["../escape.md"] = enterprisetest.CatalogFile{Kind: "rule", Name: "escape", Lock: "default", Data: "Out."}
		_, _, err := c.RefreshCatalog(ctx, dir)
		assert.ErrorContains(t, err, "outside it")
		assert.NoFileExists(t, filepath.Join(dir, "catalog", "escape.md"))
		delete(s.Catalog, "../escape.md")
	})
	t.Run("forged: the last catalog kept", func(t *testing.T) {
		s.Forged = true
		s.Catalog["rules/evil.md"] = enterprisetest.CatalogFile{Kind: "rule", Name: "evil", Lock: "locked", Data: "Evil."}
		got, _, err := c.RefreshCatalog(ctx, dir)
		assert.ErrorIs(t, err, ErrSignature)
		assert.Len(t, got.Files, 4)
		s.Forged = false
		delete(s.Catalog, "rules/evil.md")
	})
	t.Run("the stream announces a version", func(t *testing.T) {
		wctx, cancel := context.WithCancel(ctx)
		defer cancel()
		seen := make(chan struct{}, 1)
		done := make(chan error, 1)
		go func() { done <- c.WatchCatalog(wctx, func() { seen <- struct{}{} }) }()
		s.Announce <- 7
		select {
		case <-seen:
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
		}
		cancel()
		assert.Error(t, <-done)
	})
	t.Run("signed out of the stream", func(t *testing.T) {
		_, _, c2, _, _ := setup(t)
		assert.ErrorIs(t, c2.WatchCatalog(ctx, func() {}), ErrNotSignedIn)
	})
}

// Unsigned 404 leaves kept catalog intact; retired catalog is dropped only
// after /api/v1/policy took over; an empty signed manifest withdraws it (EN-33a).
func TestCatalogWithdrawalAndRetirement(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	seedCatalog(s)
	_, _, err := c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)
	defaults, locked := LayerDirs(dir)

	// An unsigned 404 (a proxy, a misrouted deploy) leaves the kept
	// catalog and its policy as they are (N26 safety-enterprise#5).
	s.Catalog = nil
	kept, changed, err := c.RefreshCatalog(ctx, dir)
	var refusal *Refusal
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, http.StatusNotFound, refusal.Status)
	assert.False(t, changed)
	require.NotNil(t, kept)
	assert.Len(t, kept.Files, 4)
	assert.FileExists(t, filepath.Join(dir, PolicyFile))
	assert.DirExists(t, filepath.Join(dir, "catalog"))

	// A service that retired its catalog: unsigned, believed only once the
	// policy API's signed policy is kept (EN-33a, security review enterprise#8).
	s.CatalogRemoved = true
	kept, changed, err = c.RefreshCatalog(ctx, dir)
	require.ErrorAs(t, err, &refusal)
	assert.False(t, changed)
	require.NotNil(t, kept)
	assert.DirExists(t, filepath.Join(dir, "catalog"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, policyETag), []byte(`"v1"`), 0o600))
	require.NoError(t, os.Chmod(dir, 0o500))
	_, _, err = c.RefreshCatalog(ctx, dir)
	assert.Error(t, err, "can't remove it")
	require.NoError(t, os.Chmod(dir, 0o700))
	kept, changed, err = c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Nil(t, kept)
	assert.Nil(t, LoadCatalog(dir))
	kept, changed, err = c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Nil(t, kept)
	s.CatalogRemoved = false

	// A signed manifest with nothing in it withdraws the catalog.
	s.Catalog = map[string]enterprisetest.CatalogFile{}
	m, changed, err := c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)
	assert.Empty(t, m.Files, "withdrawn")
	assert.True(t, changed)
	assert.NoFileExists(t, filepath.Join(defaults, "agents", "reviewer.md"))
	assert.NoFileExists(t, filepath.Join(locked, "agents", "reviewer.md"))

	t.Run("the service down: the kept catalog", func(t *testing.T) {
		s.Close()
		_, _, err := c.RefreshCatalog(ctx, dir)
		assert.Error(t, err)
		assert.Error(t, c.WatchCatalog(ctx, func() {}))
	})
}

// What goes wrong with the catalog: a kept copy without its keys or
// changed on disk isn't read, an access token the service no longer takes
// is refused (and renewed next time), and a missing file stops the version.
func TestCatalogFailures(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "blitz.acme.com")
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	s.Catalog = map[string]enterprisetest.CatalogFile{"rules/a.md": {Kind: "rule", Name: "a", Lock: "default", Data: "A."}}
	_, _, err := c.RefreshCatalog(ctx, dir)
	require.NoError(t, err)

	t.Run("a kept copy that doesn't check", func(t *testing.T) {
		other := t.TempDir()
		require.NoError(t, os.CopyFS(other, os.DirFS(dir)))
		data, _ := os.ReadFile(filepath.Join(other, "catalog.json"))
		require.NoError(t, os.WriteFile(filepath.Join(other, "catalog.json"), []byte(strings.Replace(string(data), `"payload":"`, `"payload":"x`, 1)), 0o600))
		assert.Nil(t, LoadCatalog(other))
		require.NoError(t, os.Remove(filepath.Join(other, "keys.json")))
		assert.Nil(t, LoadCatalog(other))
		assert.Nil(t, LoadCatalog(t.TempDir()))
	})
	t.Run("an access token the service stopped taking", func(t *testing.T) {
		s.Mu.Lock()
		s.Access = map[string]string{}
		s.Mu.Unlock()
		got, _, err := c.RefreshCatalog(ctx, dir)
		var ref *Refusal
		require.ErrorAs(t, err, &ref)
		assert.Equal(t, http.StatusUnauthorized, ref.Status)
		assert.NotNil(t, got, "the kept one")
		_, _, err = c.RefreshCatalog(ctx, dir)
		assert.NoError(t, err, "renewed")
		s.Mu.Lock()
		s.Access = map[string]string{}
		s.Mu.Unlock()
		assert.Error(t, c.WatchCatalog(ctx, func() {}), "the stream refused")
		_, _, err = c.RefreshCatalog(ctx, dir)
		assert.NoError(t, err, "the stream's refusal renews it too")
	})
	t.Run("a call the service refuses the token for: renewed and asked again", func(t *testing.T) {
		before := s.Refreshes
		s.Mu.Lock()
		s.Access = map[string]string{}
		s.Mu.Unlock()
		_, err := c.Workspaces(ctx)
		require.NoError(t, err)
		assert.Equal(t, before+1, s.Refreshes)
		s.Mu.Lock()
		s.Access = map[string]string{}
		s.Mu.Unlock()
		_, err = c.OpenResource(ctx, "urn:blitz:x")
		assert.Error(t, err)
		_, err = c.Terms(ctx)
		require.NoError(t, err, "renewed after the refusal")
		assert.Equal(t, before+2, s.Refreshes)
	})
	t.Run("a file the service won't give", func(t *testing.T) {
		s.Catalog["rules/b.md"] = enterprisetest.CatalogFile{Kind: "rule", Name: "b", Lock: "default", Data: "B.", Missing: true}
		got, _, err := c.RefreshCatalog(ctx, dir)
		assert.ErrorContains(t, err, "rules/b.md")
		assert.Len(t, got.Files, 1)
		delete(s.Catalog, "rules/b.md")
	})
}

func TestWorkspaces(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	t.Run("the organization's workspaces, signed out", func(t *testing.T) {
		_, _, c2, _, _ := setup(t)
		_, err := c2.Workspaces(ctx)
		assert.ErrorIs(t, err, ErrNotSignedIn)
		_, err = c2.CreateWorkspace(ctx, "x", "", false)
		assert.ErrorIs(t, err, ErrNotSignedIn)
		assert.ErrorIs(t, c2.WatchWorkspace(ctx, "x", func(string, string, string) {}), ErrNotSignedIn)
		assert.Equal(t, "", New("::", &secrets.Memory{}, Options{}).Host())
	})
	t.Run("a workspace's stream", func(t *testing.T) {
		s.AddWorkspace(t, "plans", "Plans", "editor")
		wctx, cancel := context.WithCancel(ctx)
		defer cancel()
		seen := make(chan string, 1)
		done := make(chan error, 1)
		go func() { done <- c.WatchWorkspace(wctx, "plans", func(ref, _, by string) { seen <- ref + " " + by }) }()
		s.Pushes <- "plans"
		select {
		case got := <-seen:
			assert.Equal(t, "refs/heads/main bo@acme.com", got)
		case <-time.After(5 * time.Second):
			t.Fatal("no push")
		}
		cancel()
		assert.Error(t, <-done)
		s.Mu.Lock()
		s.Workspaces["../escape"] = enterprisetest.Workspace{Name: "Escape", Role: "owner"}
		s.Mu.Unlock()
		list, err := c.Workspaces(ctx)
		require.NoError(t, err)
		require.Len(t, list, 1, "never a handle that isn't one")
		assert.Equal(t, "plans", list[0].Handle)
		made, err := c.CreateWorkspace(ctx, "Q4", "q4", false)
		require.NoError(t, err)
		assert.Equal(t, "q4", made.Handle)
		assert.NotEmpty(t, s.Repo("q4"))
	})
	t.Run("the service down", func(t *testing.T) {
		s.Close()
		_, err := c.Workspaces(ctx)
		assert.Error(t, err)
		assert.Error(t, c.WatchWorkspace(ctx, "plans", func(string, string, string) {}))
	})
}

// A handle is a team's word or a person's ~<person>/<name>, nothing that
// could be a folder elsewhere.
func TestValidHandle(t *testing.T) {
	for h, want := range map[string]bool{
		"plans": true, "~ana/home": true, "~ana-2/q4-plan": true,
		"": false, "../escape": false, "~ana/../x": false, "~ana/home/more": false, "Plans": false, "/abs": false, "~/home": false,
	} {
		assert.Equal(t, want, ValidHandle(h), h)
	}
}
