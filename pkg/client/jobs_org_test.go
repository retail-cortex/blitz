// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeConfigHandler struct {
	pb.UnimplementedConfigServiceHandler
	err           error
	jobFound      bool
	watchMode     string // "normal", "cancel", "err"
	signInNoDone  bool
	orgSignInDrop bool
}

func (h *fakeConfigHandler) sampleRun() *pb.ServiceRun {
	return &pb.ServiceRun{
		Id: "run-1", Trigger: "now", Status: "paused", Note: "waiting", Output: "ok", CostUsd: 0.12,
		Created: timestamppb.New(time.Unix(1700000000, 0).UTC()), Branch: "job/1", Merged: true,
		MergeNote: "fast-forward", Artifacts: "urn:blitz:artifacts:1",
		Pending: &pb.ServiceRequest{Tool: "shell", Kind: "exec", Detail: "rm -rf build"},
	}
}

func (h *fakeConfigHandler) GetBranding(_ context.Context, _ *connect.Request[pb.GetBrandingRequest]) (*connect.Response[pb.GetBrandingResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetBrandingResponse{
		Branding: &pb.Branding{
			Name: "Acme Corp", ShortName: "Acme", Support: "https://help.acme.test", About: "Internal",
			Documents: []*pb.OrgDocument{{Document: "terms", Version: "v2", Text: "Be good", Url: "https://acme.test/terms"}},
		},
		Error: "stale cache",
	}), nil
}

func (h *fakeConfigHandler) GetOrgSync(_ context.Context, _ *connect.Request[pb.GetOrgSyncRequest]) (*connect.Response[pb.GetOrgSyncResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetOrgSyncResponse{
		State: "conflicts", Error: "merge conflict", Failed: true,
		Pairs: []*pb.OrgSyncPair{{Shared: "a.md", Mine: "a.mine.md"}},
	}), nil
}

func (h *fakeConfigHandler) SaveOrgSync(_ context.Context, _ *connect.Request[pb.SaveOrgSyncRequest]) (*connect.Response[pb.SaveOrgSyncResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.SaveOrgSyncResponse{
		State: "saved", Pairs: []*pb.OrgSyncPair{{Shared: "b.md", Mine: "b.mine.md"}},
	}), nil
}

func (h *fakeConfigHandler) ListServiceJobs(_ context.Context, _ *connect.Request[pb.ListServiceJobsRequest]) (*connect.Response[pb.ListServiceJobsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListServiceJobsResponse{
		Jobs: []*pb.ServiceJob{{
			Id: "job-1", Name: "nightly", Schedule: "0 2 * * *", Workspace: "acme/app", Dir: "/ws",
			Enabled: true, NextRun: timestamppb.New(time.Unix(1700001000, 0).UTC()),
		}},
	}), nil
}

func (h *fakeConfigHandler) GetServiceJob(_ context.Context, _ *connect.Request[pb.GetServiceJobRequest]) (*connect.Response[pb.GetServiceJobResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetServiceJobResponse{
		Found: h.jobFound, Reason: "not_pushed", Detail: "commit first", SyncState: "offline",
		Runs: []*pb.ServiceRun{h.sampleRun()},
	}), nil
}

func (h *fakeConfigHandler) PushServiceJob(_ context.Context, _ *connect.Request[pb.PushServiceJobRequest]) (*connect.Response[pb.PushServiceJobResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.PushServiceJobResponse{
		Job: &pb.GetServiceJobResponse{Found: h.jobFound, Reason: "saving", SyncState: "saving"},
	}), nil
}

func (h *fakeConfigHandler) TakeServiceRun(_ context.Context, _ *connect.Request[pb.TakeServiceRunRequest]) (*connect.Response[pb.TakeServiceRunResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.TakeServiceRunResponse{Run: h.sampleRun()}), nil
}

func (h *fakeConfigHandler) RunServiceJob(_ context.Context, _ *connect.Request[pb.RunServiceJobRequest]) (*connect.Response[pb.RunServiceJobResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.RunServiceJobResponse{Run: h.sampleRun()}), nil
}

func (h *fakeConfigHandler) SetServiceJobEnabled(_ context.Context, _ *connect.Request[pb.SetServiceJobEnabledRequest]) (*connect.Response[pb.SetServiceJobEnabledResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.SetServiceJobEnabledResponse{}), nil
}

func (h *fakeConfigHandler) ListServiceRunFiles(_ context.Context, _ *connect.Request[pb.ListServiceRunFilesRequest]) (*connect.Response[pb.ListServiceRunFilesResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListServiceRunFilesResponse{
		Files: []*pb.ServiceRunFile{{Urn: "urn:blitz:artifacts:1/out.csv", Path: "out.csv", Size: 42}},
	}), nil
}

func (h *fakeConfigHandler) SaveServiceRunFile(_ context.Context, _ *connect.Request[pb.SaveServiceRunFileRequest]) (*connect.Response[pb.SaveServiceRunFileResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.SaveServiceRunFileResponse{Path: "/tmp/out.csv"}), nil
}

func (h *fakeConfigHandler) ListServiceApprovals(_ context.Context, _ *connect.Request[pb.ListServiceApprovalsRequest]) (*connect.Response[pb.ListServiceApprovalsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListServiceApprovalsResponse{
		Runs: []*pb.GoingServiceRun{{Run: h.sampleRun(), JobName: "nightly", Workspace: "acme/app"}},
	}), nil
}

func (h *fakeConfigHandler) AnswerServiceRun(_ context.Context, _ *connect.Request[pb.AnswerServiceRunRequest]) (*connect.Response[pb.AnswerServiceRunResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.AnswerServiceRunResponse{Run: h.sampleRun()}), nil
}

func (h *fakeConfigHandler) GetOrgUsage(_ context.Context, _ *connect.Request[pb.GetOrgUsageRequest]) (*connect.Response[pb.GetOrgUsageResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetOrgUsageResponse{}), nil
}

func (h *fakeConfigHandler) ListOrgItems(_ context.Context, _ *connect.Request[pb.ListOrgItemsRequest]) (*connect.Response[pb.ListOrgItemsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListOrgItemsResponse{Version: 3, Items: []*pb.OrgItem{{Kind: "skill", Name: "audit"}}}), nil
}

func (h *fakeConfigHandler) SetOrgItem(_ context.Context, _ *connect.Request[pb.SetOrgItemRequest]) (*connect.Response[pb.SetOrgItemResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.SetOrgItemResponse{Item: &pb.OrgItem{Kind: "skill", Name: "audit", On: true}}), nil
}

func (h *fakeConfigHandler) RefreshEnterprise(_ context.Context, _ *connect.Request[pb.RefreshEnterpriseRequest]) (*connect.Response[pb.RefreshEnterpriseResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.RefreshEnterpriseResponse{Changed: true}), nil
}

func (h *fakeConfigHandler) GetConnectorConsent(_ context.Context, _ *connect.Request[pb.GetConnectorConsentRequest]) (*connect.Response[pb.GetConnectorConsentResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetConnectorConsentResponse{Connectors: []string{"bq"}, Consented: true, Url: "https://consent.test"}), nil
}

func (h *fakeConfigHandler) RevokeConnectorConsent(_ context.Context, _ *connect.Request[pb.RevokeConnectorConsentRequest]) (*connect.Response[pb.RevokeConnectorConsentResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.RevokeConnectorConsentResponse{}), nil
}

func (h *fakeConfigHandler) GetEnterprise(_ context.Context, _ *connect.Request[pb.GetEnterpriseRequest]) (*connect.Response[pb.GetEnterpriseResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetEnterpriseResponse{
		State: &pb.EnterpriseState{Policy: []*pb.PolicySetting{{Path: "models.default", ValueJson: `"gemini"`}}},
	}), nil
}

func (h *fakeConfigHandler) GetOrgNotices(_ context.Context, _ *connect.Request[pb.GetOrgNoticesRequest]) (*connect.Response[pb.GetOrgNoticesResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetOrgNoticesResponse{Notices: &pb.OrgNotices{Email: true}}), nil
}

func (h *fakeConfigHandler) SetOrgNotices(_ context.Context, req *connect.Request[pb.SetOrgNoticesRequest]) (*connect.Response[pb.SetOrgNoticesResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.SetOrgNoticesResponse{Notices: req.Msg.Notices}), nil
}

func (h *fakeConfigHandler) WatchServiceRuns(ctx context.Context, _ *connect.Request[pb.WatchServiceRunsRequest], stream *connect.ServerStream[pb.WatchServiceRunsResponse]) error {
	if h.err != nil {
		return h.err
	}
	if err := stream.Send(&pb.WatchServiceRunsResponse{Listed: false}); err != nil {
		return err
	}
	if err := stream.Send(&pb.WatchServiceRunsResponse{
		Listed: true,
		Runs:   []*pb.GoingServiceRun{{Run: h.sampleRun(), JobId: "job-1", JobName: "nightly", Workspace: "acme/app", Dir: "/ws"}},
	}); err != nil {
		return err
	}
	switch h.watchMode {
	case "cancel":
		<-ctx.Done()
		return ctx.Err()
	case "err":
		return connect.NewError(connect.CodeInternal, assert.AnError)
	default:
		return nil
	}
}

func (h *fakeConfigHandler) SyncOwnItems(_ context.Context, _ *connect.Request[pb.SyncOwnItemsRequest]) (*connect.Response[pb.SyncOwnItemsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.SyncOwnItemsResponse{Sent: []string{"skill/a"}}), nil
}

func (h *fakeConfigHandler) ShareOwnItem(_ context.Context, _ *connect.Request[pb.ShareOwnItemRequest]) (*connect.Response[pb.ShareOwnItemResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ShareOwnItemResponse{Submission: &pb.Submission{Id: 7, Kind: "skill", Name: "a", State: "judging"}}), nil
}

func (h *fakeConfigHandler) ListSubmissions(_ context.Context, _ *connect.Request[pb.ListSubmissionsRequest]) (*connect.Response[pb.ListSubmissionsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListSubmissionsResponse{Contribute: []string{"skill"}}), nil
}

func (h *fakeConfigHandler) ListOrgWorkspaces(_ context.Context, _ *connect.Request[pb.ListOrgWorkspacesRequest]) (*connect.Response[pb.ListOrgWorkspacesResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListOrgWorkspacesResponse{
		Organization: "Acme",
		Workspaces:   []*pb.OrgWorkspace{{Handle: "acme/app", Name: "App", Role: "owner", Sync: true, Dir: "/ws", Cloned: true}},
	}), nil
}

func (h *fakeConfigHandler) CreateOrgWorkspace(_ context.Context, _ *connect.Request[pb.CreateOrgWorkspaceRequest]) (*connect.Response[pb.CreateOrgWorkspaceResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.CreateOrgWorkspaceResponse{Workspace: &pb.OrgWorkspace{Handle: "acme/new", Name: "New"}}), nil
}

func (h *fakeConfigHandler) ShareWithOrganization(_ context.Context, _ *connect.Request[pb.ShareWithOrganizationRequest]) (*connect.Response[pb.ShareWithOrganizationResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ShareWithOrganizationResponse{Workspace: &pb.OrgWorkspace{Handle: "acme/shared"}, Notes: []string{"pushed"}}), nil
}

func (h *fakeConfigHandler) OpenOrgWorkspace(_ context.Context, _ *connect.Request[pb.OpenOrgWorkspaceRequest]) (*connect.Response[pb.OpenOrgWorkspaceResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.OpenOrgWorkspaceResponse{Dir: "/ws/app", Cloned: true}), nil
}

func (h *fakeConfigHandler) GitCredential(_ context.Context, _ *connect.Request[pb.GitCredentialRequest]) (*connect.Response[pb.GitCredentialResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GitCredentialResponse{Ok: true, Username: "tok", Password: "secret"}), nil
}

func (h *fakeConfigHandler) ListModels(_ context.Context, _ *connect.Request[pb.ListModelsRequest]) (*connect.Response[pb.ListModelsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListModelsResponse{
		Providers: []*pb.ProviderModels{{
			Provider: "gemini",
			Models:   []*pb.ListedModel{{Id: "gemini-3.8-flash", HasPrice: true, InputPerMtok: 0.5, OutputPerMtok: 1.5, IsDefault: true}},
		}},
	}), nil
}

func (h *fakeConfigHandler) CheckApiKey(_ context.Context, _ *connect.Request[pb.CheckApiKeyRequest]) (*connect.Response[pb.CheckApiKeyResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.CheckApiKeyResponse{Works: true, Models: []string{"gpt-5"}}), nil
}

func (h *fakeConfigHandler) SignIn(_ context.Context, _ *connect.Request[pb.SignInRequest], stream *connect.ServerStream[pb.SignInResponse]) error {
	if h.signInNoDone {
		return stream.Send(&pb.SignInResponse{Line: "opening"})
	}
	return h.err
}

func (h *fakeConfigHandler) EnterpriseSignIn(_ context.Context, _ *connect.Request[pb.EnterpriseSignInRequest], stream *connect.ServerStream[pb.EnterpriseSignInResponse]) error {
	if h.orgSignInDrop {
		return stream.Send(&pb.EnterpriseSignInResponse{Url: "https://login.test"})
	}
	return h.err
}

func newFakeSettings(t *testing.T, h *fakeConfigHandler) *Settings {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(pb.NewConfigServiceHandler(h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return AttachSettingsHTTP(srv.Client(), srv.URL)
}

func TestSettingsBrandingAndOrgSync(t *testing.T) {
	ctx := context.Background()
	okClient := newFakeSettings(t, &fakeConfigHandler{})
	errClient := newFakeSettings(t, &fakeConfigHandler{err: connect.NewError(connect.CodeInternal, assert.AnError)})

	b, why, err := okClient.Branding(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, "Acme Corp", b.Name)
	assert.Equal(t, "stale cache", why)
	require.Len(t, b.Documents, 1)
	assert.Equal(t, "terms", b.Documents[0].Document)

	syncState, err := okClient.OrgSync(ctx, "/ws")
	require.NoError(t, err)
	assert.Equal(t, "conflicts", syncState.State)
	assert.True(t, syncState.Failed)
	assert.Equal(t, [][2]string{{"a.md", "a.mine.md"}}, syncState.Pairs)

	saved, err := okClient.SaveOrgSync(ctx, "/ws")
	require.NoError(t, err)
	assert.Equal(t, "saved", saved.State)
	assert.Equal(t, [][2]string{{"b.md", "b.mine.md"}}, saved.Pairs)

	for _, tc := range []struct {
		name string
		call func() error
	}{
		{name: "Branding error", call: func() error { _, _, e := errClient.Branding(ctx, false); return e }},
		{name: "OrgSync error", call: func() error { _, e := errClient.OrgSync(ctx, "/ws"); return e }},
		{name: "SaveOrgSync error", call: func() error { _, e := errClient.SaveOrgSync(ctx, "/ws"); return e }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Error(t, tc.call())
		})
	}
}

func TestSettingsServiceJobsSuccess(t *testing.T) {
	ctx := context.Background()
	h := &fakeConfigHandler{jobFound: true}
	c := newFakeSettings(t, h)

	jobs, err := c.ServiceJobs(ctx)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, "nightly", jobs[0].Name)
	assert.False(t, jobs[0].NextRun.IsZero())

	runs, err := c.ServiceJobRuns(ctx, "/ws", "nightly")
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "run-1", runs[0].ID)
	require.NotNil(t, runs[0].Pending)
	assert.Equal(t, "shell", runs[0].Pending.Tool)

	miss, err := c.WhyNotServiceJob(ctx, "/ws", "nightly")
	require.NoError(t, err)
	assert.Nil(t, miss)

	pushed, err := c.PushServiceJob(ctx, "/ws", "nightly")
	require.NoError(t, err)
	assert.Nil(t, pushed)

	notFound := newFakeSettings(t, &fakeConfigHandler{jobFound: false})
	miss, err = notFound.WhyNotServiceJob(ctx, "/ws", "nightly")
	require.NoError(t, err)
	require.NotNil(t, miss)
	assert.Equal(t, "not_pushed", miss.Reason)

	pushed, err = notFound.PushServiceJob(ctx, "/ws", "nightly")
	require.NoError(t, err)
	require.NotNil(t, pushed)
	assert.Equal(t, "saving", pushed.Reason)

	taken, err := c.TakeServiceRun(ctx, "/ws", "job-1", "run-1")
	require.NoError(t, err)
	assert.Equal(t, "run-1", taken.ID)

	started, err := c.RunServiceJob(ctx, "job-1")
	require.NoError(t, err)
	assert.Equal(t, "run-1", started.ID)

	require.NoError(t, c.SetServiceJobEnabled(ctx, "job-1", true))

	files, err := c.ServiceRunFiles(ctx, "urn:blitz:artifacts:1")
	require.NoError(t, err)
	assert.Equal(t, []ServiceFile{{URN: "urn:blitz:artifacts:1/out.csv", Path: "out.csv", Size: 42}}, files)

	savedPath, err := c.SaveServiceRunFile(ctx, "urn:blitz:artifacts:1/out.csv")
	require.NoError(t, err)
	assert.Equal(t, "/tmp/out.csv", savedPath)

	approvals, err := c.ServiceApprovals(ctx)
	require.NoError(t, err)
	require.Len(t, approvals, 1)
	assert.Equal(t, "nightly", approvals[0].JobName)

	answered, err := c.AnswerServiceRun(ctx, "run-1", true, "ok")
	require.NoError(t, err)
	assert.Equal(t, "run-1", answered.ID)
}

func TestSettingsOrgAssetsAndEnterpriseSuccess(t *testing.T) {
	ctx := context.Background()
	c := newFakeSettings(t, &fakeConfigHandler{})

	usage, err := c.OrgUsage(ctx)
	require.NoError(t, err)
	assert.NotNil(t, usage)

	items, err := c.OrgItems(ctx, "/ws", "skill")
	require.NoError(t, err)
	assert.Equal(t, int32(3), items.Version)

	item, err := c.SetOrgItem(ctx, "skill", "audit", true)
	require.NoError(t, err)
	assert.True(t, item.On)

	changed, err := c.RefreshOrganization(ctx)
	require.NoError(t, err)
	assert.True(t, changed)

	consent, err := c.ConnectorConsent(ctx)
	require.NoError(t, err)
	assert.True(t, consent.Consented)
	require.NoError(t, c.RevokeConnectorConsent(ctx))

	policy, err := c.Policy(ctx)
	require.NoError(t, err)
	require.Len(t, policy, 1)

	notices, err := c.OrgNotices(ctx)
	require.NoError(t, err)
	assert.True(t, notices.Email)

	setN, err := c.SetOrgNotices(ctx, &pb.OrgNotices{Webhook: "https://hook.test"})
	require.NoError(t, err)
	assert.Equal(t, "https://hook.test", setN.Webhook)

	synced, err := c.SyncOwnItems(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"skill/a"}, synced.Sent)

	sub, err := c.ShareOwnItem(ctx, "skill", "a", "useful")
	require.NoError(t, err)
	assert.Equal(t, int64(7), sub.Id)

	subs, err := c.ListSubmissions(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"skill"}, subs.Contribute)

	workspaces, orgName, err := c.OrgWorkspaces(ctx)
	require.NoError(t, err)
	assert.Equal(t, "Acme", orgName)
	require.Len(t, workspaces, 1)
	assert.Equal(t, "acme/app", workspaces[0].Handle)

	created, err := c.CreateOrgWorkspace(ctx, "New", "acme/new", false)
	require.NoError(t, err)
	assert.Equal(t, "acme/new", created.Handle)

	shared, notes, err := c.ShareWithOrganization(ctx, "/ws", "Shared", "acme/shared", false)
	require.NoError(t, err)
	assert.Equal(t, "acme/shared", shared.Handle)
	assert.Equal(t, []string{"pushed"}, notes)

	dir, cloned, err := c.OpenOrgWorkspace(ctx, "acme/app")
	require.NoError(t, err)
	assert.Equal(t, "/ws/app", dir)
	assert.True(t, cloned)

	user, pass, ok, err := c.GitCredential(ctx, "https", "git.acme.test")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "tok", user)
	assert.Equal(t, "secret", pass)
}

func TestSettingsJobsAndStreamsErrors(t *testing.T) {
	ctx := context.Background()
	errClient := newFakeSettings(t, &fakeConfigHandler{err: connect.NewError(connect.CodeInternal, assert.AnError)})
	for _, tc := range []struct {
		name string
		call func() error
	}{
		{name: "WhyNotServiceJob", call: func() error { _, e := errClient.WhyNotServiceJob(ctx, "/ws", "n"); return e }},
		{name: "PushServiceJob", call: func() error { _, e := errClient.PushServiceJob(ctx, "/ws", "n"); return e }},
		{name: "TakeServiceRun", call: func() error { _, e := errClient.TakeServiceRun(ctx, "/ws", "j", "r"); return e }},
		{name: "SetOrgItem", call: func() error { _, e := errClient.SetOrgItem(ctx, "skill", "a", true); return e }},
		{name: "ConnectorConsent", call: func() error { _, e := errClient.ConnectorConsent(ctx); return e }},
		{name: "RevokeConnectorConsent", call: func() error { return errClient.RevokeConnectorConsent(ctx) }},
		{name: "SyncOwnItems", call: func() error { _, e := errClient.SyncOwnItems(ctx); return e }},
		{name: "ShareOwnItem", call: func() error { _, e := errClient.ShareOwnItem(ctx, "skill", "a", ""); return e }},
		{name: "ListSubmissions", call: func() error { _, e := errClient.ListSubmissions(ctx); return e }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Error(t, tc.call())
		})
	}

	// WatchServiceRuns: normal stream, cancelled stream, stream error, and closed server.
	var received [][]GoingServiceRun
	okWatch := newFakeSettings(t, &fakeConfigHandler{watchMode: "normal"})
	require.NoError(t, okWatch.WatchServiceRuns(ctx, func(runs []GoingServiceRun) { received = append(received, runs) }))
	require.Len(t, received, 1)
	assert.Equal(t, "job-1", received[0][0].JobID)

	cancelCtx, cancel := context.WithCancel(ctx)
	cancelWatch := newFakeSettings(t, &fakeConfigHandler{watchMode: "cancel"})
	require.NoError(t, cancelWatch.WatchServiceRuns(cancelCtx, func([]GoingServiceRun) { cancel() }))

	errWatch := newFakeSettings(t, &fakeConfigHandler{watchMode: "err"})
	assert.Error(t, errWatch.WatchServiceRuns(ctx, func([]GoingServiceRun) {}))

	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	deadClient := AttachSettingsHTTP(http.DefaultClient, dead.URL)
	assert.Error(t, deadClient.WatchServiceRuns(ctx, func([]GoingServiceRun) {}))
}

func TestSettingsChatModelsAndUnfinishedStreams(t *testing.T) {
	ctx := context.Background()
	c := newFakeSettings(t, &fakeConfigHandler{signInNoDone: true, orgSignInDrop: true})

	models, err := c.ListChatModels(ctx, "/ws", "gemini")
	require.NoError(t, err)
	require.Len(t, models, 1)
	require.Len(t, models[0].Models, 1)
	assert.Equal(t, "gemini-3.8-flash", models[0].Models[0].ID)

	check, err := c.CheckAPIKey(ctx, "/ws", "openai", "sk-test")
	require.NoError(t, err)
	assert.True(t, check.Works)
	assert.Equal(t, []string{"gpt-5"}, check.Models)

	assert.Equal(t, SignInStatus{}, signInStatus(nil))
	assert.NotNil(t, AttachSettings("/tmp/nonexistent.sock"))

	_, err = c.SignIn(ctx, "", "google", "", func(SignInEvent) {})
	assert.Error(t, err)

	_, err = c.SignInOrganization(ctx, false, func(OrganizationPrompt) {})
	assert.Error(t, err)

	// Cancelled contexts trigger stream creation errors on SignIn and SignInOrganization.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = c.SignIn(cancelled, "", "google", "", func(SignInEvent) {})
	assert.Error(t, err)
	_, err = c.SignInOrganization(cancelled, false, func(OrganizationPrompt) {})
	assert.Error(t, err)
}
