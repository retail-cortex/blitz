// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprise

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
)

func TestPolicyRefreshAndFetchErrors(t *testing.T) {
	ctx := context.Background()
	_, s, c, _, _ := setup(t)
	dir := t.TempDir()

	_, err := c.RefreshPolicy(ctx, dir)
	assert.ErrorIs(t, err, ErrNotSignedIn)

	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	// Network error via closed server.
	s.Close()
	_, err = c.RefreshPolicy(ctx, dir)
	assert.ErrorContains(t, err, "reaching the organization's service")

	// Body read error via custom transport.
	c.hc = &http.Client{Transport: errBodyTransport{status: http.StatusOK}}
	_, err = c.RefreshPolicy(ctx, dir)
	assert.ErrorContains(t, err, "read boom")

	// Invalid URL triggers NewRequestWithContext error.
	c.url = "http://[::1]:namedport"
	_, err = c.RefreshPolicy(ctx, dir)
	assert.Error(t, err)
}

func TestPolicyCommitRestoreAndStageErrors(t *testing.T) {
	t.Run("restorePolicyFile restores previous or removes when absent", func(t *testing.T) {
		dir := t.TempDir()
		restorePolicyFile(dir, []byte(`{"old":true}`), nil)
		got, err := os.ReadFile(filepath.Join(dir, PolicyFile))
		require.NoError(t, err)
		assert.Equal(t, `{"old":true}`, string(got))

		restorePolicyFile(dir, nil, os.ErrNotExist)
		assert.NoFileExists(t, filepath.Join(dir, PolicyFile))
	})

	t.Run("commitPolicy rolls back when swapPolicy fails", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, writeFile(dir, PolicyFile, []byte(`{"prev":true}`)))
		changed, err := commitPolicy(dir, filepath.Join(dir, "missing-next"), `"e1"`, PolicyEnvelope{})
		assert.Error(t, err)
		assert.False(t, changed)
		got, readErr := os.ReadFile(filepath.Join(dir, PolicyFile))
		require.NoError(t, readErr)
		assert.Equal(t, `{"prev":true}`, string(got))
	})

	t.Run("commitPolicy fails writing policy.json or policy.etag", func(t *testing.T) {
		blocked := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(blocked, nil, 0o600))
		_, err := commitPolicy(blocked, filepath.Join(t.TempDir(), "next"), `"e1"`, PolicyEnvelope{})
		assert.Error(t, err)

		dir := t.TempDir()
		next := filepath.Join(dir, "policy.next")
		require.NoError(t, os.MkdirAll(next, 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, policyETag, "child"), 0o700))
		changed, err := commitPolicy(dir, next, `"e1"`, PolicyEnvelope{})
		assert.Error(t, err)
		assert.True(t, changed)
	})

	t.Run("stagePolicy MkdirAll error", func(t *testing.T) {
		blocked := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(blocked, nil, 0o600))
		_, err := stagePolicy(blocked, PolicyEnvelope{})
		assert.Error(t, err)
	})
}

func TestPolicyItemValidationAndExpiry(t *testing.T) {
	t.Run("itemRoot", func(t *testing.T) {
		cases := []struct {
			name       string
			kind, item string
			wantPath   string
			wantFolder bool
		}{
			{name: "agent", kind: "agent", item: "a", wantPath: "agents/a.md", wantFolder: false},
			{name: "skill", kind: "skill", item: "s", wantPath: "skills/s/", wantFolder: true},
			{name: "workflow", kind: "workflow", item: "w", wantPath: "workflows/w.flow.yaml", wantFolder: false},
			{name: "unknown", kind: "rule", item: "r", wantPath: "", wantFolder: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p, folder := itemRoot(tc.kind, tc.item)
				assert.Equal(t, tc.wantPath, p)
				assert.Equal(t, tc.wantFolder, folder)
			})
		}
	})

	t.Run("validatePolicyItem invalid skill version", func(t *testing.T) {
		files := map[string]string{"skills/s/SKILL.md": "x"}
		it := PolicyItem{
			OrgAsset: config.OrgAsset{Kind: "skill", Name: "s", Version: "../bad", SHA256: agentpkg.Digest(files)},
			Files:    files,
		}
		assert.ErrorContains(t, validatePolicyItem(it), "version that can't be a folder")
	})

	t.Run("validItemPath rejects traversal and uncleaned paths", func(t *testing.T) {
		assert.False(t, validItemPath("skills/s/../x", "skills/s/", true))
		assert.False(t, validItemPath("skills//s/SKILL.md", "skills/s/", true))
	})

	t.Run("writePolicyItemFiles write error when destination is directory", func(t *testing.T) {
		next := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(next, config.OrgAvailable, "agents", "a.md", "child"), 0o700))
		it := PolicyItem{
			OrgAsset: config.OrgAsset{Kind: "agent", Name: "a", State: config.OrgAvailable, On: true},
			Files:    map[string]string{"agents/a.md": "body"},
		}
		assert.Error(t, writePolicyItemFiles(next, it, "agents/a.md", false))
	})

	t.Run("keptExpiry missing and corrupt", func(t *testing.T) {
		dir := t.TempDir()
		assert.True(t, keptExpiry(dir).IsZero())
		require.NoError(t, os.WriteFile(filepath.Join(dir, PolicyFile), []byte("{corrupt"), 0o600))
		assert.True(t, keptExpiry(dir).IsZero())
	})
}

func TestCatalogErrorAndStreamEdgeCases(t *testing.T) {
	ctx := context.Background()
	_, s, c, _, _ := setup(t)
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	t.Run("WatchCatalog ended stream and bad URL", func(t *testing.T) {
		close(s.Announce)
		err := c.WatchCatalog(ctx, func() {})
		assert.ErrorContains(t, err, "ended the catalog's stream")

		origURL := c.url
		c.url = "http://[::1]:namedport"
		t.Cleanup(func() { c.url = origURL })
		assert.Error(t, c.WatchCatalog(ctx, func() {}))
	})

	t.Run("fetchCatalog bad URL and body read error", func(t *testing.T) {
		_, _, c2, _, _ := setup(t)
		c2.url = "http://[::1]:namedport"
		_, _, _, err := c2.fetchCatalog(ctx, "tok", t.TempDir())
		assert.Error(t, err)

		_, _, c3, _, _ := setup(t)
		c3.hc = &http.Client{Transport: errBodyTransport{status: http.StatusOK}}
		_, _, _, err = c3.fetchCatalog(ctx, "tok", t.TempDir())
		assert.ErrorContains(t, err, "read boom")
	})

	t.Run("pruneCatalogFiles and dropCatalog error paths", func(t *testing.T) {
		err := pruneCatalogFiles(filepath.Join(t.TempDir(), "missing"), map[string]bool{})
		assert.ErrorContains(t, err, "listing catalog files")

		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, catalogFile, "child"), 0o700))
		assert.Error(t, dropCatalog(dir, true))
	})

	t.Run("applyCatalog writeFiles error when etag path is directory", func(t *testing.T) {
		_, s2, c2, _, _ := setup(t)
		require.NoError(t, c2.SignInBrowser(ctx, browse(t), nil))
		s2.Mu.Lock()
		s2.Catalog = map[string]enterprisetest.CatalogFile{"rules/a.md": {Kind: "rule", Name: "a", Lock: "default", Data: "ok"}}
		s2.Mu.Unlock()

		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, catalogETag, "child"), 0o700))
		_, changed, err := c2.RefreshCatalog(ctx, dir)
		assert.Error(t, err)
		assert.True(t, changed)
	})
}
