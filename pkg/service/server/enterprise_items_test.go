// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/agentpkg"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertOrgSharedConnectorConsent(t *testing.T, fx enterpriseFixture) {
	t.Helper()
	ctx := context.Background()
	consent, err := fx.c.GetConnectorConsent(ctx, connect.NewRequest(&pb.GetConnectorConsentRequest{}))
	require.NoError(t, err)
	assert.Empty(t, consent.Msg.Connectors)

	fx.org.Mu.Lock()
	fx.org.Shared = append(fx.org.Shared, map[string]any{"name": "warehouse", "kind": "bigquery", "auth": "person", "max_rows": 100})
	fx.org.Mu.Unlock()
	consent, err = fx.c.GetConnectorConsent(ctx, connect.NewRequest(&pb.GetConnectorConsentRequest{}))
	require.NoError(t, err)
	assert.Equal(t, []string{"warehouse"}, consent.Msg.Connectors)
	assert.Empty(t, consent.Msg.Url, "a service that can't")

	fx.org.Mu.Lock()
	fx.org.ConsentURL, fx.org.Consented = "https://accounts.google.com/x", true
	fx.org.Mu.Unlock()
	consent, err = fx.c.GetConnectorConsent(ctx, connect.NewRequest(&pb.GetConnectorConsentRequest{}))
	require.NoError(t, err)
	assert.Equal(t, "https://accounts.google.com/x", consent.Msg.Url)
	assert.True(t, consent.Msg.Consented)
	_, err = fx.c.RevokeConnectorConsent(ctx, connect.NewRequest(&pb.RevokeConnectorConsentRequest{}))
	require.NoError(t, err)
	consent, err = fx.c.GetConnectorConsent(ctx, connect.NewRequest(&pb.GetConnectorConsentRequest{}))
	require.NoError(t, err)
	assert.False(t, consent.Msg.Consented)
}

// The organization's shared connectors over the API (EN-72): listed with
// the workspace's connections in the organization's scope, and a query on
// one run by its service; saved queries refused.
func TestOrgSharedConnectors(t *testing.T) {
	fx := setupEnterpriseFixture(t, func(cfg *config.Config) {
		if loaded, err := config.Load(""); err == nil {
			cfg.Enterprise, cfg.Org = loaded.Enterprise, loaded.Org
		}
	})
	fx.org.Catalog = map[string]enterprisetest.CatalogFile{}
	fx.org.Policy = map[string]any{
		"schema":  2,
		"policy":  map[string]any{"refresh": "1h"},
		"explain": map[string]any{"connectors.shared.shop.use": map[string]any{"value": true, "level": "group", "by": []string{"Data"}}},
	}
	fx.org.Shared = []map[string]any{{"name": "shop", "kind": "postgres", "description": "Orders", "read_only": true, "max_rows": 100}}
	fx.org.SharedResults = map[string]map[string]any{"select id from orders": {"columns": []map[string]any{{"name": "id"}}, "rows": [][]any{{1}}, "total": 1}}
	ctx := context.Background()

	connectAndSignInEnterprise(t, fx)
	require.Eventually(t, func() bool {
		cfg, err := config.Load("")
		return err == nil && cfg.Org.Explain["connectors.shared.shop.use"].Level == "group"
	}, 5*time.Second, 20*time.Millisecond)

	dir, _ := filepath.EvalSymlinks(t.TempDir())
	var shop *pb.Connector
	require.Eventually(t, func() bool {
		list, err := fx.cl.workspaces.ListConnectors(ctx, connect.NewRequest(&pb.ListConnectorsRequest{Workspace: dir}))
		if err != nil {
			return false
		}
		for _, m := range list.Msg.Connections {
			if m.Name == "shop" {
				shop = m
			}
		}
		return shop != nil
	}, 5*time.Second, 50*time.Millisecond)
	assert.Equal(t, "org-shared", shop.Scope)
	assert.True(t, shop.ReadOnly)

	run, err := fx.cl.workspaces.RunConnectorQuery(ctx, connect.NewRequest(&pb.RunConnectorQueryRequest{Workspace: dir, Connection: shop, Statement: "select id from orders"}))
	require.NoError(t, err)
	require.Empty(t, run.Msg.Problem)
	assert.Equal(t, int32(1), run.Msg.Table.Total)
	run, err = fx.cl.workspaces.RunConnectorQuery(ctx, connect.NewRequest(&pb.RunConnectorQueryRequest{Workspace: dir, Connection: shop, Query: "saved"}))
	require.NoError(t, err)
	assert.Contains(t, run.Msg.Problem, "without saved queries")
	run, err = fx.cl.workspaces.RunConnectorQuery(ctx, connect.NewRequest(&pb.RunConnectorQueryRequest{Workspace: dir, Connection: shop, Statement: "select nope"}))
	require.NoError(t, err)
	assert.Contains(t, run.Msg.Problem, "relation does not exist")
	data, err := fx.cl.workspaces.ListDataConnections(ctx, connect.NewRequest(&pb.ListDataConnectionsRequest{Workspace: dir}))
	require.NoError(t, err)
	require.Len(t, data.Msg.Connections, 1)
	assert.True(t, data.Msg.Connections[0].Org)

	assertOrgSharedConnectorConsent(t, fx)
}

var (
	reviewerFiles = map[string]string{"agents/reviewer.md": "---\nname: reviewer\n---\nReview."}
	toneFiles     = map[string]string{"skills/tone/SKILL.md": "---\nname: tone\ndescription: Tone\n---\nBe kind."}
)

func seedOrgItemsCatalogAndPolicy(org *enterprisetest.Service) {
	org.Catalog = map[string]enterprisetest.CatalogFile{
		"agents/reviewer.md":     {Kind: "agent", Name: "reviewer", Lock: "locked", Data: "---\nname: reviewer\n---\nReview."},
		"rules/style.md":         {Kind: "rule", Name: "style", Lock: "locked", Data: "Use Go."},
		"guardrails/no-pii.md":   {Kind: "guardrail", Name: "no-pii", Lock: "locked", Data: "---\nstage: output\n---\nNo personal data."},
		"skills/deploy/SKILL.md": {Kind: "skill", Name: "deploy", Lock: "default", Data: "---\nname: deploy\n---\nDeploy."},
	}
	org.Policy = map[string]any{
		"schema":  2,
		"policy":  map[string]any{"refresh": "1h"},
		"explain": map[string]any{"rules.style": map[string]any{"value": true, "level": "group", "by": []string{"Data"}}},
		"rules":   []map[string]any{{"kind": "rule", "name": "style", "body": "Use Go."}},
		"items": []map[string]any{
			{
				"kind": "agent", "name": "reviewer", "version": "1.0.0", "sha256": agentpkg.Digest(reviewerFiles), "state": "required", "on": true, "files": reviewerFiles,
				"deps": []any{map[string]any{"kind": "skill", "name": "tone", "range": "2.x", "resolved": "2.0.0"}, map[string]any{"kind": "skill", "name": "builtin", "range": ""}},
			},
			{"kind": "rule", "name": "style", "version": "1.1.0", "sha256": "", "state": "required", "on": true, "deps": []any{}},
			{"kind": "skill", "name": "tone", "version": "2.0.0", "sha256": agentpkg.Digest(toneFiles), "state": "available", "on": false, "files": toneFiles, "description": "Tone", "deps": []any{}},
		},
	}
}

// The organization's rules and guardrails the person works under (EN-34,
// EN-39): only those, each with who decided it when the policy says;
// none of its agents or skills.
func TestOrgItems(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	seedOrgItemsCatalogAndPolicy(fx.org)
	ctx := context.Background()
	list := func(kind string) *pb.ListOrgItemsResponse {
		t.Helper()
		res, err := fx.c.ListOrgItems(ctx, connect.NewRequest(&pb.ListOrgItemsRequest{Kind: kind}))
		require.NoError(t, err)
		return res.Msg
	}

	assert.Equal(t, "NOT_CONNECTED", reason(t, unary(fx.c.ListOrgItems, &pb.ListOrgItemsRequest{})))
	_, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL}))
	require.NoError(t, err)
	assert.Empty(t, list("").Items, "no catalog yet")
	assert.Equal(t, "NOT_SIGNED_IN", reason(t, unary(fx.c.SetOrgItem, &pb.SetOrgItemRequest{Kind: "skill", Name: "tone", On: true})))

	enterpriseDeviceSignIn(t, fx.c)
	require.Eventually(t, func() bool { return len(list("").Items) == 3 }, 5*time.Second, 20*time.Millisecond)

	all := list("")
	var names []string
	for _, it := range all.Items {
		names = append(names, it.Kind+"/"+it.Name+" "+it.State)
	}
	assert.Equal(t, []string{"agent/reviewer required", "rule/style required", "skill/tone available"}, names)
	rules := list("rule")
	require.Len(t, rules.Items, 1)
	assert.Equal(t, "the policy for Data", rules.Items[0].DecidedBy)
	assert.Equal(t, "locked", rules.Items[0].Lock)
	assert.Equal(t, "locked", all.Items[0].Lock)
	assert.Equal(t, []string{"skill tone 2.0.0"}, all.Items[0].Locks)
	assert.Equal(t, "1.1.0", rules.Items[0].Version)
	assert.Equal(t, "default", all.Items[2].Lock)
	assert.False(t, all.Items[2].On)

	set, err := fx.c.SetOrgItem(ctx, connect.NewRequest(&pb.SetOrgItemRequest{Kind: "skill", Name: "tone", On: true}))
	require.NoError(t, err)
	assert.True(t, set.Msg.Item.On)
	assert.True(t, list("skill").Items[0].On)
	assert.Equal(t, "REQUIRED", reason(t, unary(fx.c.SetOrgItem, &pb.SetOrgItemRequest{Kind: "agent", Name: "reviewer", On: false})))
	assert.Equal(t, "NOT_FOUND", reason(t, unary(fx.c.SetOrgItem, &pb.SetOrgItemRequest{Kind: "skill", Name: "nope", On: true})))

	notices, err := fx.c.GetOrgNotices(ctx, connect.NewRequest(&pb.GetOrgNoticesRequest{}))
	require.NoError(t, err)
	assert.True(t, notices.Msg.Notices.Email)
	setN, err := fx.c.SetOrgNotices(ctx, connect.NewRequest(&pb.SetOrgNoticesRequest{Notices: &pb.OrgNotices{Webhook: "https://hooks.example/x", EveryRun: true}}))
	require.NoError(t, err)
	assert.Equal(t, "https://hooks.example/x", setN.Msg.Notices.Webhook)
	assert.False(t, setN.Msg.Notices.Email)
	assert.Error(t, unary(fx.c.SetOrgNotices, &pb.SetOrgNoticesRequest{Notices: &pb.OrgNotices{Webhook: "http://x"}}))
}

func assertOwnItemSharingAndRemoteSync(t *testing.T, fx enterpriseFixture, home string) {
	t.Helper()
	ctx := context.Background()

	// What looks like a secret never leaves the computer (EN-36a).
	keyed := filepath.Join(home, "skills", "keyed", "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(keyed), 0o755))
	require.NoError(t, os.WriteFile(keyed, []byte("---\nname: keyed\n---\nUse "+testAWSSecretKey+".\n"), 0o644))
	_, err := fx.c.ShareOwnItem(ctx, connect.NewRequest(&pb.ShareOwnItemRequest{Kind: "skill", Name: "keyed"}))
	assert.Equal(t, "SECRETS_FOUND", reason(t, err))
	assert.ErrorContains(t, err, "skills/keyed/SKILL.md:4")
	fx.org.Mu.Lock()
	assert.Empty(t, fx.org.Submissions, "a skill with a key was submitted")
	fx.org.Mu.Unlock()
	require.NoError(t, os.RemoveAll(filepath.Dir(keyed)))

	assert.Equal(t, "INVALID_ARGUMENT", reason(t, unary(fx.c.ShareOwnItem, &pb.ShareOwnItemRequest{Kind: "skill", Name: "Big Notes"})))
	assert.Equal(t, "NOT_FOUND", reason(t, unary(fx.c.ShareOwnItem, &pb.ShareOwnItemRequest{Kind: "skill", Name: "nope"})))
	sub, err := fx.c.ShareOwnItem(ctx, connect.NewRequest(&pb.ShareOwnItemRequest{Kind: "skill", Name: "tone", Note: "ours"}))
	require.NoError(t, err)
	assert.Equal(t, "judging", sub.Msg.Submission.State)

	fx.org.Mu.Lock()
	fx.org.Submissions[0]["decided_at"] = time.Now()
	fx.org.Submissions[0]["verdicts"] = []map[string]any{{"check": "audit", "score": 1, "passed": true, "reason": "ok"}}
	fx.org.ShareRefusal = "name_taken"
	fx.org.Mu.Unlock()
	subs, err := fx.c.ListSubmissions(ctx, connect.NewRequest(&pb.ListSubmissionsRequest{}))
	require.NoError(t, err)
	require.Len(t, subs.Msg.Submissions, 1)
	assert.NotNil(t, subs.Msg.Submissions[0].DecidedAt)
	assert.Len(t, subs.Msg.Submissions[0].Verdicts, 1)
	assert.Equal(t, "NAME_TAKEN", reason(t, unary(fx.c.ShareOwnItem, &pb.ShareOwnItemRequest{Kind: "skill", Name: "tone"})))

	fx.org.Mu.Lock()
	fx.org.Personal["agent/writer"] = &enterprisetest.PersonalAsset{Revision: 1, Files: map[string]string{"agents/writer.md": "---\nname: writer\n---\nWrite."}}
	fx.org.Mu.Unlock()
	require.Eventually(t, func() bool {
		if _, err := os.Stat(filepath.Join(home, "agents", "writer.md")); err == nil {
			return true
		}
		_, _ = fx.c.SyncOwnItems(ctx, connect.NewRequest(&pb.SyncOwnItemsRequest{}))
		return false
	}, 5*time.Second, 20*time.Millisecond)
	fx.org.Mu.Lock()
	fx.org.Personal = nil
	fx.org.Mu.Unlock()
	assert.Error(t, unary(fx.c.SyncOwnItems, &pb.SyncOwnItemsRequest{}))
}

// EN-93, EN-95: the person's own assets synced and shared through the
// service: not before signing in; one brought in from another computer
// tells the workspaces; one that can't sync is listed with why; one they
// haven't, or one that can't be read, isn't shared; the service's
// refusal passes its code on.
func TestOwnItems(t *testing.T) {
	fx := setupEnterpriseFixture(t, nil)
	fx.org.Policy = map[string]any{
		"schema": 2, "policy": map[string]any{"refresh": "1h"}, "rules": []any{}, "guardrails": []any{},
		"explain": map[string]any{"library.contribute.skills": map[string]any{"value": true, "level": "global"}},
	}
	fx.org.Personal = map[string]*enterprisetest.PersonalAsset{"agent/helper": {Revision: 1, Files: map[string]string{"agents/helper.md": "---\nname: helper\n---\nHelp."}}}
	fx.org.PersonalAllowed = map[string]bool{"skill": true, "agent": true}
	home := config.ConfigDir(fx.s.configDir)
	for rel, text := range map[string]string{"skills/tone/SKILL.md": "---\nname: tone\n---\nT.", "skills/Big Notes/SKILL.md": "x"} {
		p := filepath.Join(home, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(text), 0o644))
	}

	ctx := context.Background()
	_, err := fx.c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: fx.org.URL}))
	require.NoError(t, err)
	for _, call := range []func() error{
		func() error { return unary(fx.c.SyncOwnItems, &pb.SyncOwnItemsRequest{}) },
		func() error { return unary(fx.c.ListSubmissions, &pb.ListSubmissionsRequest{}) },
		func() error { return unary(fx.c.ShareOwnItem, &pb.ShareOwnItemRequest{Kind: "skill", Name: "tone"}) },
	} {
		assert.Equal(t, "NOT_SIGNED_IN", reason(t, call()))
	}
	enterpriseDeviceSignIn(t, fx.c)

	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(home, "agents", "helper.md"))
		return err == nil
	}, 5*time.Second, 20*time.Millisecond, "brought in by the sync after the policy")
	res, err := fx.c.SyncOwnItems(ctx, connect.NewRequest(&pb.SyncOwnItemsRequest{}))
	require.NoError(t, err)
	assert.Contains(t, res.Msg.Skipped, "skill/Big Notes")

	subs, err := fx.c.ListSubmissions(ctx, connect.NewRequest(&pb.ListSubmissionsRequest{}))
	require.NoError(t, err)
	assert.Equal(t, []string{"skill"}, subs.Msg.Contribute)
	var skipped string
	for _, o := range subs.Msg.Own {
		if o.Name == "Big Notes" {
			skipped = o.Skipped
		}
	}
	assert.Contains(t, skipped, "its name")

	assertOwnItemSharingAndRemoteSync(t, fx, home)
}

// EN-97: the retired catalog's calls, kept deprecated, fail plainly.
func TestCatalogCallsRemoved(t *testing.T) {
	c, _ := serveEvery(t, nil)
	cfg := c.config
	for name, call := range map[string]func() error{
		"ListPublishable":       func() error { return unary(cfg.ListPublishable, &pb.ListPublishableRequest{}) },
		"PublishToOrganization": func() error { return unary(cfg.PublishToOrganization, &pb.PublishToOrganizationRequest{}) },
		"ListCatalogReviews":    func() error { return unary(cfg.ListCatalogReviews, &pb.ListCatalogReviewsRequest{}) },
		"CopyOrgItem":           func() error { return unary(cfg.CopyOrgItem, &pb.CopyOrgItemRequest{}) },
	} {
		err := call()
		assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err), name)
		assert.Equal(t, "CATALOG_REMOVED", reason(t, err), name)
	}
}
