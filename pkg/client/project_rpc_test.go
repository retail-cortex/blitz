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
	"github.com/retail-cortex/blitz/pkg/api"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeWorkspaceHandler struct {
	pb.UnimplementedWorkspaceServiceHandler
	err        error
	evalNoDone bool
}

func (h *fakeWorkspaceHandler) GetModel(_ context.Context, _ *connect.Request[pb.GetModelRequest]) (*connect.Response[pb.GetModelResponse], error) {
	return connect.NewResponse(&pb.GetModelResponse{}), nil
}

func (h *fakeWorkspaceHandler) sampleRequirement() *pb.SpecRequirement {
	return &pb.SpecRequirement{
		Spec: "001-a.md", Id: "REQ-1", Text: "must work", Line: 10, Change: "added", State: "verified",
		Judged: true, Reason: "tested", Stale: false, VerifiedAt: timestamppb.New(time.Unix(1700000000, 0).UTC()),
		Evidence: []*pb.SpecEvidence{{Path: "a.go", Line: 12, Kind: "test", Text: "TestA"}},
	}
}

func (h *fakeWorkspaceHandler) sampleComment() *pb.SpecReviewComment {
	return &pb.SpecReviewComment{
		Id: "c-1", Spec: "001-a.md", RequirementId: "REQ-1", StartLine: 5, EndLine: 8, Snippet: "foo",
		Body: "fix it", Author: "alice", Blocking: true, Resolved: true, Resolution: "done", ResolvedBy: "bob",
		CreatedAt:  timestamppb.New(time.Unix(1700000000, 0).UTC()),
		ResolvedAt: timestamppb.New(time.Unix(1700000100, 0).UTC()),
	}
}

func (h *fakeWorkspaceHandler) ListNotes(_ context.Context, _ *connect.Request[pb.ListNotesRequest]) (*connect.Response[pb.ListNotesResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListNotesResponse{
		Notes: []*pb.Note{{Name: "n1", Kind: "fact", Text: "remember", Time: timestamppb.New(time.Unix(1700000000, 0).UTC()), Path: "n1.md"}},
	}), nil
}

func (h *fakeWorkspaceHandler) ListSpecs(_ context.Context, _ *connect.Request[pb.ListSpecsRequest]) (*connect.Response[pb.ListSpecsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListSpecsResponse{
		Specs: []*pb.SpecSummary{{
			File: "001-a.md", Path: ".agents/specs/001-a.md", Number: 1, Title: "Alpha", Status: "approved",
			DependsOn: []int32{0}, Items: 3, Errors: 0, Warnings: 1, OpenQuestions: 0, Approved: true,
			Traced: 3, Implemented: 2, Changed: 1, Done: false, Next: true, BlockedBy: []int32{2},
			UnresolvedComments: 1, BlockingComments: 1,
		}},
	}), nil
}

func (h *fakeWorkspaceHandler) ReviewSpec(_ context.Context, _ *connect.Request[pb.ReviewSpecRequest]) (*connect.Response[pb.ReviewSpecResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ReviewSpecResponse{
		CostUsd: 0.02, Problem: "minor",
		Findings: []*pb.SpecFinding{{Line: 4, Id: "REQ-1", Severity: "warning", Code: "W1", Message: "unclear", Judged: true}},
	}), nil
}

func (h *fakeWorkspaceHandler) TraceSpecs(_ context.Context, _ *connect.Request[pb.TraceSpecsRequest]) (*connect.Response[pb.TraceSpecsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.TraceSpecsResponse{Requirements: []*pb.SpecRequirement{h.sampleRequirement()}}), nil
}

func (h *fakeWorkspaceHandler) ApproveSpec(_ context.Context, _ *connect.Request[pb.ApproveSpecRequest]) (*connect.Response[pb.ApproveSpecResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ApproveSpecResponse{Text: "approved", Diff: "+approved"}), nil
}

func (h *fakeWorkspaceHandler) VerifySpec(_ context.Context, _ *connect.Request[pb.VerifySpecRequest]) (*connect.Response[pb.VerifySpecResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.VerifySpecResponse{
		Requirements: []*pb.SpecRequirement{h.sampleRequirement()}, BlockingComments: []*pb.SpecReviewComment{h.sampleComment()},
		CostUsd: 0.05, EstimatedUsd: 0.06, Priced: true, Problem: "",
		Drift: []*pb.SpecDrift{{Id: "REQ-1", Why: "changed"}},
	}), nil
}

func (h *fakeWorkspaceHandler) ListSpecComments(_ context.Context, _ *connect.Request[pb.ListSpecCommentsRequest]) (*connect.Response[pb.ListSpecCommentsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListSpecCommentsResponse{Comments: []*pb.SpecReviewComment{h.sampleComment()}}), nil
}

func (h *fakeWorkspaceHandler) AddSpecComment(_ context.Context, _ *connect.Request[pb.AddSpecCommentRequest]) (*connect.Response[pb.AddSpecCommentResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.AddSpecCommentResponse{Comment: h.sampleComment()}), nil
}

func (h *fakeWorkspaceHandler) ResolveSpecComment(_ context.Context, _ *connect.Request[pb.ResolveSpecCommentRequest]) (*connect.Response[pb.ResolveSpecCommentResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ResolveSpecCommentResponse{Comment: h.sampleComment()}), nil
}

func (h *fakeWorkspaceHandler) StewardSpecs(_ context.Context, _ *connect.Request[pb.StewardSpecsRequest]) (*connect.Response[pb.StewardSpecsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.StewardSpecsResponse{
		Base: "main", ChangedFiles: []string{"a.go"}, CostUsd: 0.03, Problem: "",
		Findings: []*pb.StewardFinding{{
			Source: "trace", Severity: "error", Code: "E1", Spec: "001-a.md", RequirementId: "REQ-1",
			Path: "a.go", Line: 9, InDiff: true, Message: "missing test",
		}},
		Drift: []*pb.SpecStewardDrift{{Spec: "001-a.md", Id: "REQ-1", Why: "stale"}},
		Summary: &pb.SpecStewardSummary{
			SpecsChecked: 1, ChangedFiles: 1, Findings: 1, Errors: 1, Warnings: 0,
			DriftCount: 1, UntracedCount: 0, BlockingComments: 1, ImpactPlaces: 2,
			CritiqueFindings: 1, CritiqueModel: "gemini", Passed: false, Text: "failed",
		},
	}), nil
}

func (h *fakeWorkspaceHandler) PlanSpec(_ context.Context, _ *connect.Request[pb.PlanSpecRequest]) (*connect.Response[pb.PlanSpecResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.PlanSpecResponse{
		Pending: []*pb.SpecRequirement{h.sampleRequirement()}, BlockedBy: []int32{2}, Prompt: "implement REQ-1",
	}), nil
}

func (h *fakeWorkspaceHandler) RecordSpecChange(_ context.Context, _ *connect.Request[pb.RecordSpecChangeRequest]) (*connect.Response[pb.RecordSpecChangeResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.RecordSpecChangeResponse{
		Changes: []*pb.SpecChange{{Id: "REQ-1", Kind: "modified", Old: "a", New: "b"}}, Diff: "-a\n+b", Text: "updated",
	}), nil
}

func (h *fakeWorkspaceHandler) ImpactSpec(_ context.Context, _ *connect.Request[pb.ImpactSpecRequest]) (*connect.Response[pb.ImpactSpecResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ImpactSpecResponse{
		Changes: []*pb.SpecChange{{Id: "REQ-1", Kind: "modified", Old: "a", New: "b"}}, Summary: "1 symbol",
		Report: "details", CostUsd: 0.01, EstimatedUsd: 0.02, Priced: true,
		Symbols:   []*pb.SpecSymbol{{Name: "Foo", Path: "a.go", Line: 3, Uses: 4}},
		Places:    []*pb.SpecPlace{{Path: "b.go", Line: 7, Kind: "call", Text: "Foo()", Why: "uses Foo"}},
		Steps:     []*pb.SpecStep{{Title: "Update callers", Detail: "fix b.go", Files: []string{"b.go"}}},
		Conflicts: []*pb.SpecConflict{{Id: "REQ-2", Why: "overlap"}},
	}), nil
}

func (h *fakeWorkspaceHandler) GetReflection(_ context.Context, _ *connect.Request[pb.GetReflectionRequest]) (*connect.Response[pb.GetReflectionResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetReflectionResponse{Patterns: 3, Proposals: 1, Score: 8, Threshold: 5}), nil
}

func (h *fakeWorkspaceHandler) ListHooks(_ context.Context, _ *connect.Request[pb.ListHooksRequest]) (*connect.Response[pb.ListHooksResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListHooksResponse{
		Hooks: []*pb.Hook{{
			Event: "pre_tool", Type: "cmd", Match: "shell",
			Failures: []*pb.HookFailure{{Time: timestamppb.New(time.Unix(1700000000, 0).UTC()), Error: "exit 1"}},
		}},
	}), nil
}

func (h *fakeWorkspaceHandler) RunBlitzCommand(_ context.Context, _ *connect.Request[pb.RunBlitzCommandRequest]) (*connect.Response[pb.RunBlitzCommandResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.RunBlitzCommandResponse{ResultJson: `{"ok":true}`, Help: "usage"}), nil
}

func (h *fakeWorkspaceHandler) ListPictureModels(_ context.Context, _ *connect.Request[pb.ListPictureModelsRequest]) (*connect.Response[pb.ListPictureModelsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListPictureModelsResponse{Folder: "pictures"}), nil
}

func (h *fakeWorkspaceHandler) MakePicture(_ context.Context, _ *connect.Request[pb.MakePictureRequest]) (*connect.Response[pb.MakePictureResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.MakePictureResponse{Session: &pb.PictureSession{Id: "ps-1"}, CostUsd: 0.04, Priced: true}), nil
}

func (h *fakeWorkspaceHandler) SavePicture(_ context.Context, _ *connect.Request[pb.SavePictureRequest]) (*connect.Response[pb.SavePictureResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.SavePictureResponse{Path: "pictures/cat.png"}), nil
}

func (h *fakeWorkspaceHandler) ListPictureSessions(_ context.Context, _ *connect.Request[pb.ListPictureSessionsRequest]) (*connect.Response[pb.ListPictureSessionsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ListPictureSessionsResponse{Sessions: []*pb.PictureSession{{Id: "ps-1", Name: "Cats"}}}), nil
}

func (h *fakeWorkspaceHandler) GetPictureSession(_ context.Context, _ *connect.Request[pb.GetPictureSessionRequest]) (*connect.Response[pb.GetPictureSessionResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetPictureSessionResponse{Session: &pb.PictureSession{Id: "ps-1", Name: "Cats"}}), nil
}

func (h *fakeWorkspaceHandler) DeletePictureSession(_ context.Context, _ *connect.Request[pb.DeletePictureSessionRequest]) (*connect.Response[pb.DeletePictureSessionResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.DeletePictureSessionResponse{}), nil
}

func (h *fakeWorkspaceHandler) GetSearchProvider(_ context.Context, _ *connect.Request[pb.GetSearchProviderRequest]) (*connect.Response[pb.GetSearchProviderResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.GetSearchProviderResponse{Provider: "brave"}), nil
}

func (h *fakeWorkspaceHandler) SearchWeb(_ context.Context, _ *connect.Request[pb.SearchWebRequest]) (*connect.Response[pb.SearchWebResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.SearchWebResponse{
		Prompt: "results", Links: []*pb.Link{{Title: "Go", Url: "https://go.dev"}},
	}), nil
}

func (h *fakeWorkspaceHandler) QueryGraph(_ context.Context, _ *connect.Request[pb.QueryGraphRequest]) (*connect.Response[pb.QueryGraphResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.QueryGraphResponse{
		Operation: "overview", Summary: "ok", Text: "graph", Truncated: true,
		Nodes:       []*pb.GraphNode{{Id: "n1", Label: "Foo", Kind: "func", Source: "code", Ref: "a.go", Line: 1, EndLine: 5, Lines: "1-5", Community: 0, Degree: 2}},
		Edges:       []*pb.GraphEdge{{Source: "n1", Target: "n2", Relation: "calls", Confidence: "extracted", Weight: 1.0}},
		Hubs:        []*pb.GraphHub{{Id: "n1", Label: "Foo", Kind: "func", Ref: "a.go", Line: 1, Lines: "1-5", Degree: 2, Community: 0}},
		Bridges:     []*pb.GraphBridge{{Id: "n2", Label: "Bar", Kind: "func", Ref: "b.go", Line: 2, Lines: "2-6", Score: 0.8, Community: 1}},
		Surprises:   []*pb.GraphSurprise{{Source: "n1", Target: "n3", Relation: "refs", Confidence: "inferred", Why: "cross-pkg", Score: 0.9}},
		Communities: []*pb.GraphCommunity{{Id: 0, Label: "core", Cohesion: 0.7, Size: 3, TopNodes: []string{"Foo"}}},
		Stats:       &pb.GraphStats{Nodes: 3, Edges: 2, Communities: 1, Docs: 1, ExtractedEdges: 1, InferredEdges: 1, AmbiguousEdges: 0},
	}), nil
}

func (h *fakeWorkspaceHandler) RunEval(_ context.Context, _ *connect.Request[pb.RunEvalRequest], stream *connect.ServerStream[pb.RunEvalResponse]) error {
	if h.evalNoDone {
		return stream.Send(&pb.RunEvalResponse{Event: &pb.RunEvalResponse_Started{Started: &pb.EvalRun{}}})
	}
	return h.err
}

func (h *fakeWorkspaceHandler) ValidateAssets(_ context.Context, _ *connect.Request[pb.ValidateAssetsRequest]) (*connect.Response[pb.ValidateAssetsResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.ValidateAssetsResponse{
		Findings: []*pb.AssetFinding{{Asset: "skill/a", Problems: []string{"bad"}, Warnings: []string{"warn"}}},
	}), nil
}

func newFakeWorkspaceRemote(t *testing.T, h *fakeWorkspaceHandler) *Remote {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(pb.NewWorkspaceServiceHandler(h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	r, err := AttachHTTP(context.Background(), srv.Client(), srv.URL, t.TempDir(), nil)
	require.NoError(t, err)
	return r
}

func TestRemoteProjectSpecsAndNotes(t *testing.T) {
	ctx := context.Background()
	r := newFakeWorkspaceRemote(t, &fakeWorkspaceHandler{})

	notes, err := r.ListNotes()
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, "n1", notes[0].Name)

	specs, err := r.ListSpecs()
	require.NoError(t, err)
	require.Len(t, specs, 1)
	assert.Equal(t, []int{0}, specs[0].DependsOn)
	assert.Equal(t, []int{2}, specs[0].BlockedBy)

	rev, err := r.ReviewSpec(ctx, "001-a.md", "text", true)
	require.NoError(t, err)
	require.Len(t, rev.Findings, 1)
	assert.Equal(t, "W1", rev.Findings[0].Code)

	traced, err := r.TraceSpecs("001-a.md")
	require.NoError(t, err)
	require.Len(t, traced, 1)
	assert.False(t, traced[0].VerifiedAt.IsZero())
	require.Len(t, traced[0].Evidence, 1)

	approved, err := r.ApproveSpec(ctx, "001-a.md", false)
	require.NoError(t, err)
	assert.Equal(t, "approved", approved.Text)

	verified, err := r.VerifySpec(ctx, "001-a.md", true, true)
	require.NoError(t, err)
	require.Len(t, verified.Drift, 1)
	require.Len(t, verified.BlockingComments, 1)

	comments, err := r.ListSpecComments("001-a.md", true)
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.False(t, comments[0].CreatedAt.IsZero())
	assert.False(t, comments[0].ResolvedAt.IsZero())

	added, err := r.AddSpecComment(ctx, "001-a.md", api.SpecCommentInput{Body: "fix it"})
	require.NoError(t, err)
	assert.Equal(t, "c-1", added.ID)

	resolved, err := r.ResolveSpecComment(ctx, "001-a.md", "c-1", true, "done")
	require.NoError(t, err)
	assert.True(t, resolved.Resolved)
	assert.Equal(t, api.SpecComment{}, fromSpecComment(nil))
	assert.Nil(t, fromSpecComments(nil))
}

func TestRemoteProjectStewardImpactAndBlitzCommand(t *testing.T) {
	ctx := context.Background()
	r := newFakeWorkspaceRemote(t, &fakeWorkspaceHandler{})

	rep, err := r.StewardSpecs(ctx, api.SpecStewardOptions{Base: "main", Critique: "always"})
	require.NoError(t, err)
	assert.Equal(t, "main", rep.Base)
	require.Len(t, rep.Findings, 1)
	require.Len(t, rep.Drift, 1)
	assert.Equal(t, 1, rep.Summary.SpecsChecked)

	plan, err := r.PlanSpec("001-a.md")
	require.NoError(t, err)
	assert.Equal(t, "implement REQ-1", plan.Prompt)

	rec, err := r.RecordSpecChange(ctx, "001-a.md")
	require.NoError(t, err)
	require.Len(t, rec.Changes, 1)

	imp, err := r.ImpactSpec(ctx, "001-a.md", true, true)
	require.NoError(t, err)
	require.Len(t, imp.Symbols, 1)
	require.Len(t, imp.Places, 1)
	require.Len(t, imp.Steps, 1)
	require.Len(t, imp.Conflicts, 1)

	refl, err := r.Reflection()
	require.NoError(t, err)
	assert.Equal(t, 3, refl.Patterns)

	hooks := r.ListHooks()
	require.Len(t, hooks, 1)
	require.Len(t, hooks[0].Failures, 1)

	cmdRes, err := r.RunBlitzCommand(ctx, "status", "{}", false, nil)
	require.NoError(t, err)
	assert.Equal(t, `{"ok":true}`, cmdRes.ResultJson)

	errRemote := newFakeWorkspaceRemote(t, &fakeWorkspaceHandler{err: connect.NewError(connect.CodeInternal, assert.AnError)})
	_, err = errRemote.Reflection()
	assert.Error(t, err)
	_, err = errRemote.RunBlitzCommand(ctx, "status", "{}", false, nil)
	assert.Error(t, err)
}

func TestRemotePicturesAndSearchEvals(t *testing.T) {
	ctx := context.Background()
	r := newFakeWorkspaceRemote(t, &fakeWorkspaceHandler{evalNoDone: true})

	models, err := r.PictureModels(ctx)
	require.NoError(t, err)
	assert.Equal(t, "pictures", models.Folder)

	made, err := r.MakePicture(ctx, &pb.MakePictureRequest{Prompt: "a cat"})
	require.NoError(t, err)
	assert.Equal(t, "ps-1", made.Session.Id)

	saved, err := r.SavePicture(ctx, "ps-1", "p-1", "")
	require.NoError(t, err)
	assert.Equal(t, "pictures/cat.png", saved)

	sessions, err := r.PictureSessions(ctx)
	require.NoError(t, err)
	require.Len(t, sessions, 1)

	sess, err := r.PictureSession(ctx, "ps-1")
	require.NoError(t, err)
	assert.Equal(t, "Cats", sess.Name)

	require.NoError(t, r.DeletePictureSession(ctx, "ps-1"))

	prov, err := r.SearchProvider()
	require.NoError(t, err)
	assert.Equal(t, "brave", prov)

	web, err := r.SearchWeb(ctx, "golang")
	require.NoError(t, err)
	assert.Equal(t, []api.Link{{Title: "Go", URL: "https://go.dev"}}, web.Links)

	graph, err := r.QueryGraph(ctx, api.GraphQuery{Operation: "overview"})
	require.NoError(t, err)
	assert.Equal(t, "overview", graph.Operation)
	require.Len(t, graph.Nodes, 1)
	require.Len(t, graph.Edges, 1)
	require.Len(t, graph.Hubs, 1)
	require.Len(t, graph.Bridges, 1)
	require.Len(t, graph.Surprises, 1)
	require.Len(t, graph.Communities, 1)
	require.NotNil(t, graph.Stats)
	assert.Nil(t, graphStatsFromPB(nil))

	findings, err := r.ValidateAssets(ctx)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	assert.Equal(t, "skill/a", findings[0].Key)

	// RunEval unfinished stream + cancelled context connect error.
	_, err = r.RunEval(ctx, "e1", api.EvalOptions{})
	assert.Error(t, err)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = r.RunEval(cancelled, "e1", api.EvalOptions{})
	assert.Error(t, err)

	errRemote := newFakeWorkspaceRemote(t, &fakeWorkspaceHandler{err: connect.NewError(connect.CodeInternal, assert.AnError)})
	assert.Error(t, errRemote.DeletePictureSession(ctx, "ps-1"))
}
