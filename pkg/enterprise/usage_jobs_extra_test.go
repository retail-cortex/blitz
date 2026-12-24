// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprise

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	"github.com/retail-cortex/blitz/pkg/secretscan"
)

type errBodyTransport struct {
	status int
}

func (e errBodyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: e.status,
		Header:     http.Header{},
		Body:       io.NopCloser(errReader{}),
	}, nil
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read boom") }

func TestUsageAndNotices(t *testing.T) {
	ctx := context.Background()
	_, s, c, _, _ := setup(t)

	_, err := c.Usage(ctx)
	assert.ErrorIs(t, err, ErrNotSignedIn)
	_, err = c.Notices(ctx)
	assert.ErrorIs(t, err, ErrNotSignedIn)

	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	s.Mu.Lock()
	s.Usage = map[string]any{
		"today":       map[string]any{"fast": map[string]any{"requests": 3, "cost_usd": 0.25}},
		"month":       map[string]any{},
		"limits":      []any{},
		"rate_limits": []any{},
		"prompt_logs": true,
	}
	s.Mu.Unlock()

	u, err := c.Usage(ctx)
	require.NoError(t, err)
	assert.True(t, u.PromptLogs)
	assert.Equal(t, int64(3), u.Today["fast"].Requests)

	n, err := c.Notices(ctx)
	require.NoError(t, err)
	assert.True(t, n.Email)
	assert.True(t, n.EmailAvailable)

	updated, err := c.SetNotices(ctx, Notices{Email: false, Webhook: "https://hooks.example/blitz", EveryRun: true})
	require.NoError(t, err)
	assert.Equal(t, "https://hooks.example/blitz", updated.Webhook)
	assert.True(t, updated.EveryRun)

	_, err = c.SetNotices(ctx, Notices{Webhook: "http://insecure.example/hook"})
	assert.Error(t, err)
}

func TestJobsReadMergedPendingAndStreamEnd(t *testing.T) {
	ctx := context.Background()
	_, s, c, _, _ := setup(t)
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	seedServiceJob(s)
	s.AddWorkspace(t, "plans", "Plans", "owner")

	jobs, skipped, err := c.ReadJobs(ctx, "plans")
	require.NoError(t, err)
	assert.Len(t, jobs, 1)
	assert.Empty(t, skipped)

	merged, err := c.RunMerged(ctx, "j1", "r1")
	require.NoError(t, err)
	assert.True(t, merged.Merged)

	s.Mu.Lock()
	s.Waiting = []enterprisetest.GoingRun{{
		ServiceRun: enterprisetest.ServiceRun{ID: "r-wait", Status: "paused", Pending: map[string]string{"tool": "shell"}},
		Job:        "j1", JobName: "digest", Workspace: "plans",
	}}
	s.Mu.Unlock()

	pending, err := c.PendingRuns(ctx)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, "r-wait", pending[0].ID)

	answered, err := c.AnswerRun(ctx, "r-wait", true, "approved")
	require.NoError(t, err)
	assert.Equal(t, "running", answered.Status)

	close(s.EndRunStreams)
	err = c.WatchRuns(ctx, func(RunChange) {})
	assert.ErrorContains(t, err, "ended the runs' stream")

	_, err = c.OpenResource(ctx, "urn:blitz:jobs/\x7f")
	assert.Error(t, err)
}

func TestSignedCallRetryRefreshFails(t *testing.T) {
	ctx := context.Background()
	_, s, c, _, _ := setup(t)
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

	// Drop the current access token on the server and take refresh offline so
	// signedCall's 401 retry fails when renewing the token.
	s.Mu.Lock()
	s.Access = map[string]string{}
	s.Offline = true
	s.Mu.Unlock()

	_, err := c.Jobs(ctx)
	assert.Error(t, err)
}

func TestRegistryAssetLabel(t *testing.T) {
	cases := []struct {
		name  string
		asset RegistryAsset
		want  string
	}{
		{name: "empty", asset: RegistryAsset{}, want: ""},
		{name: "lifecycle only", asset: RegistryAsset{Lifecycle: "deprecated"}, want: "(deprecated)"},
		{name: "lifecycle with note", asset: RegistryAsset{Lifecycle: "deprecated", Note: "use v2"}, want: "(deprecated: use v2)"},
		{name: "tags only", asset: RegistryAsset{Tags: []string{"sql", "retail"}}, want: "#sql #retail"},
		{
			name:  "lifecycle note and tags",
			asset: RegistryAsset{Lifecycle: "obsolete", Note: "retired", Tags: []string{"legacy"}},
			want:  "(obsolete: retired) #legacy",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.asset.Label())
		})
	}
}

func TestModelsCachedAndErrors(t *testing.T) {
	ctx := context.Background()
	_, _, c, _, _ := setup(t)
	assert.Empty(t, c.CachedModels())

	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	list, err := c.Models(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, list)

	cached := c.CachedModels()
	assert.Equal(t, list, cached)

	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{not-json"))
	}))
	t.Cleanup(badJSON.Close)

	c.url = badJSON.URL
	c.models.etag = ""
	_, err = c.Models(ctx)
	assert.ErrorContains(t, err, "the organization's models")

	c.hc = &http.Client{Transport: errBodyTransport{status: http.StatusOK}}
	_, err = c.Models(ctx)
	assert.ErrorContains(t, err, "read boom")

	c.url = "http://[::1]:namedport"
	_, err = c.Models(ctx)
	assert.Error(t, err)
}

func TestWorkspacesEdgeCases(t *testing.T) {
	ctx := context.Background()
	_, _, c, _, _ := setup(t)
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	assert.NotEmpty(t, c.Host())

	eofSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/workspaces":
			_, _ = w.Write([]byte(`{"workspace":{"id":"w1","handle":"../escape","name":"Bad"},"clone_url":"http://x"}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(eofSrv.Close)

	c.url = eofSrv.URL
	_, err := c.CreateWorkspace(ctx, "Bad", "bad", false)
	assert.ErrorIs(t, err, errHandle)

	err = c.WatchWorkspace(ctx, "plans", func(string, string, string) {})
	assert.ErrorContains(t, err, "ended the workspace's stream")

	err = c.events(ctx, "/bad/\x7f", func(string) {})
	assert.Error(t, err)
}

func TestSigninAndBrandingHelpers(t *testing.T) {
	t.Run("nonceMatches edge cases", func(t *testing.T) {
		badJSON := "hdr." + base64.RawURLEncoding.EncodeToString([]byte("not-json")) + ".sig"
		noNonce := "hdr." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"1"}`)) + ".sig"
		cases := []struct {
			name, tok, nonce string
			want             bool
		}{
			{name: "bad base64 payload", tok: "hdr.!!!.sig", nonce: "n", want: true},
			{name: "invalid json payload", tok: badJSON, nonce: "n", want: true},
			{name: "missing nonce claim", tok: noNonce, nonce: "n", want: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, nonceMatches(tc.tok, tc.nonce))
			})
		}
	})

	t.Run("signInBrand missing branding and duplicate callback", func(t *testing.T) {
		_, _, c, _, _ := setup(t)
		c.brand = t.TempDir()
		assert.Nil(t, c.signInBrand())

		codes := make(chan url.Values, 1)
		codes <- url.Values{"code": {"first"}}
		h := c.callbackHandler("st", codes)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/callback?state=st&code=second", nil)
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("openSigned invalid base64 payload", func(t *testing.T) {
		pub, _, err := ed25519.GenerateKey(nil)
		require.NoError(t, err)
		keys := map[string]string{"k1": base64.StdEncoding.EncodeToString(pub)}
		env, err := json.Marshal(envelope{KeyID: "k1", Payload: "!!!", Signature: "sig"})
		require.NoError(t, err)
		var dst map[string]any
		assert.ErrorIs(t, openSigned(env, keys, &dst), ErrSignature)
	})
}

func TestPersonalSecretsSummaryAndSyncErrors(t *testing.T) {
	t.Run("SecretsSummary formatting and truncation", func(t *testing.T) {
		findings := make([]secretscan.Finding, 12)
		for i := range findings {
			findings[i] = secretscan.Finding{Path: "f.md", Line: i + 1, Kind: "tok", Masked: "abc..."}
		}
		summary := SecretsSummary(findings)
		assert.Contains(t, summary, "; ")
		assert.Contains(t, summary, "; and 2 more")
	})

	t.Run("syncLocalOnly and syncRemoteOnly error paths", func(t *testing.T) {
		ctx := context.Background()
		_, s, c, _, _ := setup(t)
		require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))

		// Set up a personal library where DeletePersonal fails with a 409 conflict
		// because the remote revision is 2 while local sync state thinks it's 1.
		root := t.TempDir()
		skillFiles := map[string]string{"skills/gone/SKILL.md": "---\nname: gone\n---\nBody\n"}
		s.Mu.Lock()
		s.Personal = map[string]*enterprisetest.PersonalAsset{
			"skill/gone": {Revision: 2, Files: skillFiles},
		}
		s.PersonalAllowed = map[string]bool{"skill": true}
		s.Mu.Unlock()

		ps := personalSync{
			ctx: ctx, c: c, root: root,
			st:  &syncState{Items: map[string]syncedItem{"skill/gone": {Revision: 1, SHA256: agentpkg.Digest(skillFiles)}}},
			rep: &SyncReport{Skipped: map[string]string{}},
		}
		// Pass r.Revision = 1 so syncRemoteOnly calls DeletePersonal(..., 1) while server has Revision 2 -> 409 error.
		ps.syncRemoteOnly("skill/gone", "skill", "gone", PersonalItem{Kind: "skill", Name: "gone", Revision: 1}, ps.st.Items["skill/gone"], true)
		assert.NotEmpty(t, ps.errs)

		// Trigger removePersonal error in syncLocalOnly by placing a non-empty dir at the agent file path.
		agentPath := filepath.Join(root, "agents", "bad.md")
		require.NoError(t, os.MkdirAll(filepath.Join(agentPath, "child"), 0o700))
		agentFiles := map[string]string{"agents/bad.md": "x"}
		sum := agentpkg.Digest(agentFiles)
		ps.errs = nil
		ps.syncLocalOnly("agent/bad", "agent", "bad", agentFiles, syncedItem{Revision: 1, SHA256: sum}, true, sum)
		assert.NotEmpty(t, ps.errs)
	})
}
