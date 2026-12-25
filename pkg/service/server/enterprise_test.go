// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/enterprise"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	"github.com/retail-cortex/blitz/pkg/secrets"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type enterpriseFixture struct {
	cl  clients
	s   *Server
	srv *httptest.Server
	c   pb.ConfigServiceClient
	idp *enterprisetest.Provider
	org *enterprisetest.Service
}

func setupEnterpriseFixture(t *testing.T, mutate func(*config.Config)) enterpriseFixture {
	t.Helper()
	t.Cleanup(http.DefaultClient.CloseIdleConnections)
	cl, s := serve(t, mutate)
	secrets.SetDefault(&secrets.Memory{})
	s.ent.retry, s.ent.idle = 50*time.Millisecond, 50*time.Millisecond
	idp := enterprisetest.NewProvider(t)
	org := enterprisetest.NewService(t, idp.URL)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return enterpriseFixture{
		cl:  cl,
		s:   s,
		srv: srv,
		c:   pb.NewConfigServiceClient(http.DefaultClient, srv.URL),
		idp: idp,
		org: org,
	}
}

func enterpriseDeviceSignIn(t *testing.T, c pb.ConfigServiceClient) {
	t.Helper()
	stream, err := c.EnterpriseSignIn(context.Background(), connect.NewRequest(&pb.EnterpriseSignInRequest{Device: true}))
	require.NoError(t, err)
	defer stream.Close()
	for stream.Receive() {
	}
	require.NoError(t, stream.Err())
}

func connectAndSignInEnterprise(t *testing.T, fx enterpriseFixture) {
	t.Helper()
	_, err := fx.c.ConnectEnterprise(context.Background(), connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL}))
	require.NoError(t, err)
	enterpriseDeviceSignIn(t, fx.c)
}

func setEnterpriseTestGitHelper(t *testing.T, s *Server) string {
	t.Helper()
	token, err := s.ent.c.AccessToken(context.Background())
	require.NoError(t, err)
	t.Setenv("BLITZ_TEST_TOKEN", token)
	s.ent.gitHelper = `!f() { echo username=blitz; echo "password=$BLITZ_TEST_TOKEN"; }; f`
	return token
}

func runEnterpriseSignIn(t *testing.T, c pb.ConfigServiceClient, device bool) (*pb.EnterpriseSignInResponse, []*pb.EnterpriseSignInResponse, error) {
	t.Helper()
	stream, err := c.EnterpriseSignIn(context.Background(), connect.NewRequest(&pb.EnterpriseSignInRequest{Device: device}))
	require.NoError(t, err)
	defer stream.Close()
	var seen []*pb.EnterpriseSignInResponse
	for stream.Receive() {
		m := stream.Msg()
		seen = append(seen, m)
		if m.Done {
			return m, seen, nil
		}
		if m.Url != "" && m.Code == "" {
			enterprisetest.Browse(t)(m.Url)
		}
	}
	return nil, seen, stream.Err()
}

func assertEnterpriseJourneySubcases(t *testing.T, fx enterpriseFixture) {
	t.Helper()
	ctx := context.Background()
	t.Run("with a code, for the CLI", func(t *testing.T) {
		done, seen, err := runEnterpriseSignIn(t, fx.c, true)
		require.NoError(t, err)
		assert.Equal(t, "ABCD-EFGH", seen[0].Code)
		assert.Equal(t, "https://www.google.com/device", seen[0].Url)
		assert.True(t, done.State.SignedIn)
	})
	t.Run("one sign-in at a time", func(t *testing.T) {
		wait := signInWait
		signInWait = 10 * time.Millisecond
		defer func() { signInWait = wait }()
		end, ok := fx.s.ent.beginSignIn(context.Background())
		require.True(t, ok)
		defer end()
		_, _, err := runEnterpriseSignIn(t, fx.c, false)
		code, info := errorReason(t, err)
		assert.Equal(t, "SIGN_IN_RUNNING", info.Reason)
		assert.Equal(t, connect.CodeAlreadyExists, code, "as a provider's")
	})
	t.Run("refused", func(t *testing.T) {
		fx.idp.IDToken = "for-someone-else"
		defer func() { fx.idp.IDToken = "" }()
		_, _, err := runEnterpriseSignIn(t, fx.c, false)
		code, info := errorReason(t, err)
		assert.Equal(t, connect.CodeUnauthenticated, code)
		assert.Equal(t, "SIGN_IN_FAILED", info.Reason)
	})
	t.Run("the service unreachable when checked", func(t *testing.T) {
		down := enterprisetest.NewService(t, fx.idp.URL)
		_, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: down.URL}))
		require.NoError(t, err)
		down.Close()
		got, err := fx.c.GetEnterprise(ctx, connect.NewRequest(&pb.GetEnterpriseRequest{Check: true}))
		require.NoError(t, err)
		assert.False(t, got.Msg.State.Reachable)
		assert.Contains(t, got.Msg.State.Error, "reaching the organization's service")
	})
}

// Connecting to the organization's service, signing in through the
// browser and with a code, checking it, signing out and disconnecting,
// as the desktop app and the CLI do it (spec_053_enterprise EN-10 to
// EN-14).
func TestEnterpriseJourney(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	ctx := context.Background()

	got, err := fx.c.GetEnterprise(ctx, connect.NewRequest(&pb.GetEnterpriseRequest{}))
	require.NoError(t, err)
	assert.Empty(t, got.Msg.State.Url, "not connected")

	_, _, err = runEnterpriseSignIn(t, fx.c, false)
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "NOT_CONNECTED", info.Reason)

	t.Run("addresses that aren't a service", func(t *testing.T) {
		_, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: "http://blitz.acme.com"}))
		assert.Equal(t, "INVALID_ADDRESS", reason(t, err))
		_, err = fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: "http://127.0.0.1:1"}))
		code, info := errorReason(t, err)
		assert.Equal(t, connect.CodeUnavailable, code)
		assert.Equal(t, "UNREACHABLE", info.Reason)
	})

	conn, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL + "/"}))
	require.NoError(t, err)
	st := conn.Msg.State
	assert.Equal(t, fx.org.URL, st.Url)
	assert.Equal(t, "Acme Assist", st.Name)
	assert.Equal(t, []string{"gateway", "jobs", "branding"}, st.Capabilities)
	assert.True(t, st.Reachable)
	assert.False(t, st.SignedIn)
	cfg, err := config.Load("")
	require.NoError(t, err)
	assert.Equal(t, fx.org.URL, cfg.Enterprise.URL, "kept in the global settings")
	models, err := fx.c.ListModels(ctx, connect.NewRequest(&pb.ListModelsRequest{}))
	require.NoError(t, err)
	assert.Equal(t, "enterprise", models.Msg.DefaultProvider)
	require.Len(t, models.Msg.Providers, 1)
	assert.Equal(t, "enterprise", models.Msg.Providers[0].Provider)

	done, seen, err := runEnterpriseSignIn(t, fx.c, false)
	require.NoError(t, err)
	assert.Contains(t, seen[0].Url, fx.idp.URL+"/authorize?")
	assert.True(t, done.State.SignedIn)
	assert.Equal(t, "ana@acme.com", done.State.Email)
	assert.Equal(t, []string{"blitz dev"}, fx.org.SignIns)

	checked, err := fx.c.GetEnterprise(ctx, connect.NewRequest(&pb.GetEnterpriseRequest{Check: true}))
	require.NoError(t, err)
	assert.True(t, checked.Msg.State.Checked && checked.Msg.State.Reachable && checked.Msg.State.SignedIn)

	out, err := fx.c.EnterpriseSignOut(ctx, connect.NewRequest(&pb.EnterpriseSignOutRequest{}))
	require.NoError(t, err)
	assert.False(t, out.Msg.State.SignedIn)
	assert.True(t, fx.org.Ended["s1"])

	assertEnterpriseJourneySubcases(t, fx)

	gone, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{}))
	require.NoError(t, err)
	assert.Empty(t, gone.Msg.State.Url)
	cfg, err = config.Load("")
	require.NoError(t, err)
	assert.Empty(t, cfg.Enterprise.URL)
	out, err = fx.c.EnterpriseSignOut(ctx, connect.NewRequest(&pb.EnterpriseSignOutRequest{}))
	require.NoError(t, err)
	assert.Empty(t, out.Msg.State.Url, "nothing to sign out of")
}

// What goes wrong: settings that can't be read or name no service, the
// organization's service down when signing out or switching (signed out
// here all the same), and a sign-in given up on.
func TestEnterpriseErrors(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	ctx := context.Background()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	settings := filepath.Join(home, ".blitz", ".env.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o700))

	for name, file := range map[string]string{
		"unreadable settings":     "[enterprise\n",
		"not a service's address": "[enterprise]\nurl = \"http://evil.example\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(settings, []byte(file), 0o600))
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(unary(fx.c.GetEnterprise, &pb.GetEnterpriseRequest{})))
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(unary(fx.c.EnterpriseSignOut, &pb.EnterpriseSignOutRequest{})))
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(streamErr(fx.c.EnterpriseSignIn(ctx, connect.NewRequest(&pb.EnterpriseSignInRequest{})))))
		})
	}
	require.NoError(t, os.Remove(settings))

	fx.s.ent.http = &http.Client{}
	_, err = fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL}))
	require.NoError(t, err)

	t.Run("a sign-in given up on", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		stream, err := fx.c.EnterpriseSignIn(cctx, connect.NewRequest(&pb.EnterpriseSignInRequest{}))
		require.NoError(t, err)
		require.True(t, stream.Receive(), "the address to open")
		cancel()
		for stream.Receive() {
		}
		assert.Equal(t, connect.CodeCanceled, connect.CodeOf(stream.Err()))
		_ = stream.Close()
	})

	enterpriseDeviceSignIn(t, fx.c)
	fx.org.Offline = true
	out, err := fx.c.EnterpriseSignOut(ctx, connect.NewRequest(&pb.EnterpriseSignOutRequest{}))
	require.NoError(t, err, "signed out here, the service down")
	assert.False(t, out.Msg.State.SignedIn)

	fx.org.Offline = false
	enterpriseDeviceSignIn(t, fx.c)
	fx.org.Offline = true
	gone, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{}))
	require.NoError(t, err, "disconnected, the service down")
	assert.Empty(t, gone.Msg.State.Url)
}

func assertEnterpriseTermsAndCleanup(t *testing.T, fx enterpriseFixture) {
	t.Helper()
	ctx := context.Background()
	org2 := enterprisetest.NewService(t, fx.idp.URL)
	org2.Version = "v2"
	_, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: org2.URL}))
	require.NoError(t, err)
	assert.Equal(t, "NOT_SIGNED_IN", reason(t, unary(fx.c.GetTerms, &pb.GetTermsRequest{})))
	enterpriseDeviceSignIn(t, fx.c)

	terms, err := fx.c.GetTerms(ctx, connect.NewRequest(&pb.GetTermsRequest{}))
	require.NoError(t, err)
	assert.Equal(t, "v2", terms.Msg.Version)
	assert.False(t, terms.Msg.Accepted)
	assert.Equal(t, "Be kind.", terms.Msg.Text)
	_, err = fx.c.AcceptTerms(ctx, connect.NewRequest(&pb.AcceptTermsRequest{Version: "v1"}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeAborted, code)
	assert.Equal(t, "CONFLICT", info.Reason)
	accepted, err := fx.c.AcceptTerms(ctx, connect.NewRequest(&pb.AcceptTermsRequest{Version: "v2"}))
	require.NoError(t, err)
	assert.Empty(t, accepted.Msg.State.TermsVersion)

	home, _ := os.UserHomeDir()
	entries, _ := os.ReadDir(filepath.Join(home, ".blitz", "enterprise"))
	assert.Empty(t, entries, "the second published no branding; the first's is gone")
	_, err = fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{}))
	require.NoError(t, err)
	b, err := fx.c.GetBranding(ctx, connect.NewRequest(&pb.GetBrandingRequest{Refresh: true}))
	require.NoError(t, err)
	assert.Nil(t, b.Msg.Branding)

	t.Run("errors from the service", func(t *testing.T) {
		assert.Equal(t, "UNREACHABLE", errorInfo(enterpriseError(errors.New("connection refused"))).GetReason())
		assert.Equal(t, "TERMS_REQUIRED", errorInfo(enterpriseError(&enterprise.Refusal{Status: http.StatusForbidden, Code: "terms_required"})).GetReason())
		assert.Equal(t, "REFUSED", errorInfo(enterpriseError(&enterprise.Refusal{Status: http.StatusForbidden})).GetReason())
	})
}

// The organization's branding and terms through the service: none until
// connected, kept after a refresh and read back offline, the terms asked
// for and accepted, and all of it gone on disconnecting (EN-50 to EN-54).
func TestEnterpriseBrandingAndTerms(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	ctx := context.Background()

	b, err := fx.c.GetBranding(ctx, connect.NewRequest(&pb.GetBrandingRequest{Refresh: true}))
	require.NoError(t, err)
	assert.Nil(t, b.Msg.Branding, "not connected")
	assert.Equal(t, "NOT_CONNECTED", reason(t, unary(fx.c.GetTerms, &pb.GetTermsRequest{})))
	assert.Equal(t, "NOT_CONNECTED", reason(t, unary(fx.c.AcceptTerms, &pb.AcceptTermsRequest{Version: "v1"})))

	fx.org.Branding = map[string]any{
		"name":   "Acme Assist",
		"accent": "#1a56db",
		"images": map[string]string{"logo.svg": "data:image/svg+xml;base64,PHN2Zy8+"},
		"terms":  []map[string]string{{"document": "privacy", "version": "p1", "url": "https://acme.com/privacy"}},
	}
	_, err = fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL}))
	require.NoError(t, err)
	b, err = fx.c.GetBranding(ctx, connect.NewRequest(&pb.GetBrandingRequest{}))
	require.NoError(t, err)
	assert.Nil(t, b.Msg.Branding, "none kept yet")
	b, err = fx.c.GetBranding(ctx, connect.NewRequest(&pb.GetBrandingRequest{Refresh: true}))
	require.NoError(t, err)
	require.NotNil(t, b.Msg.Branding, b.Msg.Error)
	assert.Equal(t, "Acme Assist", b.Msg.Branding.Name)
	assert.Equal(t, "https://acme.com/privacy", b.Msg.Branding.Documents[0].Url)

	fx.org.Offline = true
	fx.org.Close()
	b, err = fx.c.GetBranding(ctx, connect.NewRequest(&pb.GetBrandingRequest{Refresh: true}))
	require.NoError(t, err)
	assert.Equal(t, "Acme Assist", b.Msg.Branding.GetName())
	assert.Contains(t, b.Msg.Error, "reaching the organization's service")

	assertEnterpriseTermsAndCleanup(t, fx)
}

// The service keeps the organization's catalog current: fetched once
// signed in, again for each version its stream announces, loaded into
// the settings, and removed on disconnecting (EN-30 to EN-33).
func TestEnterpriseCatalogLoop(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	fx.org.Catalog = map[string]enterprisetest.CatalogFile{
		"agents/reviewer.md": {Kind: "agent", Name: "reviewer", Lock: "locked", Data: "---\nname: reviewer\n---\nReview."},
	}
	fx.org.CatalogPolicy = map[string]any{"tools": map[string]any{"off": []string{"web_fetch"}}, "refresh": "1h"}
	ctx := context.Background()

	_, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL}))
	require.NoError(t, err)
	dir := config.EnterpriseDir("", fx.org.URL)
	time.Sleep(100 * time.Millisecond)
	assert.NoFileExists(t, filepath.Join(dir, "policy.json"), "not signed in: nothing fetched")

	enterpriseDeviceSignIn(t, fx.c)
	locked := filepath.Join(dir, "catalog", "locked")
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(locked, "agents", "reviewer.md")); return err == nil }, 5*time.Second, 20*time.Millisecond)
	var cfg *config.Config
	require.Eventually(t, func() bool {
		cfg, err = config.Load("")
		return err == nil && slices.Contains(cfg.Permissions.Deny, "web_fetch")
	}, 5*time.Second, 20*time.Millisecond)
	assert.True(t, cfg.Org.Active())

	fx.org.Mu.Lock()
	fx.org.Catalog["rules/style.md"] = enterprisetest.CatalogFile{Kind: "rule", Name: "style", Lock: "locked", Data: "Use Go."}
	fx.org.Mu.Unlock()
	fx.org.Announce <- 2
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(locked, "rules", "style.md")); return err == nil }, 5*time.Second, 20*time.Millisecond)

	_, err = fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{}))
	require.NoError(t, err)
	assert.NoDirExists(t, dir)
	cfg, err = config.Load("")
	require.NoError(t, err)
	assert.False(t, cfg.Org.Active())
}

func assertEnterprisePolicyRefreshAndDisconnect(t *testing.T, fx enterpriseFixture) {
	t.Helper()
	ctx := context.Background()

	fx.org.Mu.Lock()
	fx.org.Policy["explain"].(map[string]any)["mcp.own"] = map[string]any{"value": true, "level": "person", "by": []string{"ana@acme.com"}}
	fx.org.Mu.Unlock()
	res, err := fx.c.RefreshEnterprise(ctx, connect.NewRequest(&pb.RefreshEnterpriseRequest{}))
	require.NoError(t, err)
	assert.True(t, res.Msg.Changed)
	assert.Len(t, res.Msg.State.Policy, 3)
	res, err = fx.c.RefreshEnterprise(ctx, connect.NewRequest(&pb.RefreshEnterpriseRequest{}))
	require.NoError(t, err)
	assert.False(t, res.Msg.Changed)

	fx.org.Mu.Lock()
	fx.org.PolicyRefused = http.StatusForbidden
	fx.org.Mu.Unlock()
	assert.Equal(t, "REFUSED", reason(t, unary(fx.c.RefreshEnterprise, &pb.RefreshEnterpriseRequest{})))
	fx.org.Mu.Lock()
	fx.org.PolicyRefused = 0
	fx.org.Mu.Unlock()

	_, err = fx.c.EnterpriseSignOut(ctx, connect.NewRequest(&pb.EnterpriseSignOutRequest{}))
	require.NoError(t, err)
	assert.Equal(t, "NOT_SIGNED_IN", reason(t, unary(fx.c.RefreshEnterprise, &pb.RefreshEnterpriseRequest{})))
	_, err = fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{}))
	require.NoError(t, err)
	assert.Equal(t, "NOT_CONNECTED", reason(t, unary(fx.c.RefreshEnterprise, &pb.RefreshEnterpriseRequest{})))
	assert.Equal(t, "NOT_CONNECTED", reason(t, unary(fx.c.GetConnectorConsent, &pb.GetConnectorConsentRequest{})))
	assert.Equal(t, "NOT_CONNECTED", reason(t, unary(fx.c.RevokeConnectorConsent, &pb.RevokeConnectorConsentRequest{})))
}

// The person's own policy, from a service that serves /api/v1/policy:
// fetched once signed in, its rules first, and the window told each
// setting, who decided it, and the providers of their own it allows
// (EN-35, EN-38, EN-39).
func TestEnterprisePolicyLoop(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	fx.org.Catalog = map[string]enterprisetest.CatalogFile{}
	fx.org.CatalogPolicy = map[string]any{"connectors": map[string]any{"own": false}}
	fx.org.Policy = map[string]any{
		"schema": 2,
		"policy": map[string]any{"refresh": "1h", "connectors": map[string]any{"own": true}, "models": map[string]any{"own": map[string]any{"ollama": map[string]any{"allowed": true, "models": []string{"llama3*"}}}}},
		"explain": map[string]any{
			"connectors.own":            map[string]any{"value": true, "level": "group", "by": []string{"Data"}},
			"models.own.ollama.allowed": map[string]any{"value": true, "level": "global", "locked": true},
		},
		"rules": []map[string]any{{"kind": "rule", "name": "tested", "body": "Say how it was tested."}},
	}
	connectAndSignInEnterprise(t, fx)

	dir := config.EnterpriseDir("", fx.org.URL)
	var cfg *config.Config
	require.Eventually(t, func() bool {
		var err error
		cfg, err = config.Load("")
		return err == nil && cfg.Org.Policy.Connectors.Own
	}, 5*time.Second, 20*time.Millisecond, "the policy's, not the catalog's")
	assert.Equal(t, filepath.Join(dir, "policy", "rules"), cfg.Org.LockedFirst(nil, "rules")[0])

	got, err := fx.c.GetEnterprise(context.Background(), connect.NewRequest(&pb.GetEnterpriseRequest{}))
	require.NoError(t, err)
	st := got.Msg.State
	require.Len(t, st.Policy, 2)
	assert.Equal(t, "connectors.own", st.Policy[0].Path)
	assert.Equal(t, "true", st.Policy[0].ValueJson)
	assert.Equal(t, "group", st.Policy[0].Level)
	assert.Equal(t, []string{"Data"}, st.Policy[0].By)
	assert.True(t, st.Policy[1].Locked)
	require.Len(t, st.OwnProviders, 1)
	assert.Equal(t, "ollama", st.OwnProviders[0].Provider)
	assert.Equal(t, []string{"llama3*"}, st.OwnProviders[0].Models)

	assertEnterprisePolicyRefreshAndDisconnect(t, fx)
}

// The catalog is fetched again while its stream is up but silent: soon
// while Blitz has none (and so no policy, and the organization's models
// wait), then at the policy's refresh. A service that answered 404 at
// sign-in and serves a catalog later, announced or not, is picked up.
func TestEnterpriseCatalogUnannounced(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	connectAndSignInEnterprise(t, fx)

	dir := config.EnterpriseDir("", fx.org.URL)
	policy := filepath.Join(dir, "policy.json")
	time.Sleep(100 * time.Millisecond)
	assert.NoFileExists(t, policy, "none published")

	fx.org.Mu.Lock()
	fx.org.Catalog = map[string]enterprisetest.CatalogFile{}
	fx.org.CatalogPolicy = map[string]any{"refresh": "100ms"}
	fx.org.Mu.Unlock()
	require.Eventually(t, func() bool { _, err := os.Stat(policy); return err == nil }, 5*time.Second, 20*time.Millisecond, "fetched with no announcement")

	fx.org.Mu.Lock()
	fx.org.CatalogPolicy = map[string]any{"refresh": "100ms", "tools": map[string]any{"off": []string{"web_fetch"}}}
	fx.org.Mu.Unlock()
	require.Eventually(t, func() bool {
		cfg, err := config.Load("")
		return err == nil && slices.Contains(cfg.Permissions.Deny, "web_fetch")
	}, 5*time.Second, 20*time.Millisecond, "the policy's refresh, with the stream still up")
}

// A scheduled WatchCatalog rollover (including short retry intervals) cancels
// the stream without poisoning reach.RoundTrip as ErrUnreachable (EN-37).
func TestStartCatalogRolloverDoesNotMarkServiceDown(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	fx.s.ent.retry, fx.s.ent.idle = 15*time.Millisecond, 15*time.Millisecond
	connectAndSignInEnterprise(t, fx)

	time.Sleep(150 * time.Millisecond)
	_, err := fx.c.ListOrgWorkspaces(context.Background(), connect.NewRequest(&pb.ListOrgWorkspacesRequest{}))
	require.NoError(t, err)
}

// Device management's organization (EN-10): connected from the start,
// said to be managed, and neither changed nor disconnected here.
func TestManagedOrganization(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	managed := filepath.Join(t.TempDir(), "managed.toml")
	require.NoError(t, os.WriteFile(managed, []byte("[enterprise]\nurl = \""+fx.org.URL+"\"\n"), 0o644))
	t.Setenv(config.ManagedEnv, managed)

	got, err := fx.c.GetEnterprise(context.Background(), connect.NewRequest(&pb.GetEnterpriseRequest{}))
	require.NoError(t, err)
	assert.Equal(t, fx.org.URL, got.Msg.State.Url)
	assert.True(t, got.Msg.State.Managed)
	for _, u := range []string{"", "https://other.example"} {
		assert.Equal(t, "MANAGED", reason(t, unary(fx.c.ConnectEnterprise, &pb.ConnectEnterpriseRequest{Url: u})), u)
	}
}
