// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/retail-cortex/blitz/pkg/images"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// LoadImage prepares the image at path (in the workspace) for a prompt
// (WorkspaceService.LoadImage).
func (r *Remote) LoadImage(path string) (*images.Image, error) {
	res, err := r.workspaces.LoadImage(context.Background(), connect.NewRequest(&pb.LoadImageRequest{Workspace: r.dir, Path: path}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return imageOf(res.Msg.Image), nil
}

// AddImage prepares an image from its bytes (a paste) for a prompt
// (WorkspaceService.AddImage).
func (r *Remote) AddImage(name string, data []byte) (*images.Image, error) {
	res, err := r.workspaces.AddImage(context.Background(), connect.NewRequest(&pb.AddImageRequest{Workspace: r.dir, Name: name, Data: data}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return imageOf(res.Msg.Image), nil
}

// LoadAttachments loads image files (failures are errors naming the path)
// and @image mentions in prompt (failures are warnings), as the local
// workspace does.
func (r *Remote) LoadAttachments(paths []string, prompt string, warn func(string)) ([]*images.Image, error) {
	var out []*images.Image
	seen := map[string]bool{}
	add := func(img *images.Image) {
		if !seen[img.SHA256] {
			seen[img.SHA256] = true
			out = append(out, img)
		}
	}
	for _, p := range paths {
		img, err := r.LoadImage(strings.TrimPrefix(p, "@"))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		add(img)
	}
	for _, p := range images.Mentions(prompt) {
		img, err := r.LoadImage(p)
		if err != nil {
			warn(i18n.T("attach.failed", "path", p, "error", err.Error()))
			continue
		}
		add(img)
	}
	return out, nil
}

// SearchProvider names the web search provider the workspace uses
// (WorkspaceService.GetSearchProvider).
func (r *Remote) SearchProvider() (string, error) {
	res, err := r.workspaces.GetSearchProvider(context.Background(), connect.NewRequest(&pb.GetSearchProviderRequest{Workspace: r.dir}))
	if err != nil {
		return "", fromAPI(err)
	}
	return res.Msg.Provider, nil
}

// SearchWeb searches the web for terms and returns the links and the
// prompt that hands them to the agent (WorkspaceService.SearchWeb).
func (r *Remote) SearchWeb(ctx context.Context, terms string) (api.WebSearch, error) {
	res, err := r.workspaces.SearchWeb(ctx, connect.NewRequest(&pb.SearchWebRequest{Workspace: r.dir, Terms: terms}))
	if err != nil {
		return api.WebSearch{}, fromAPI(err)
	}
	out := api.WebSearch{Prompt: res.Msg.Prompt}
	for _, l := range res.Msg.Links {
		out.Links = append(out.Links, api.Link{Title: l.Title, URL: l.Url})
	}
	return out, nil
}

// Search searches the workspace's index (WorkspaceService.SearchWorkspace).
func (r *Remote) Search(ctx context.Context, q api.SearchQuery) (api.SearchResult, error) {
	res, err := r.workspaces.SearchWorkspace(ctx, connect.NewRequest(&pb.SearchWorkspaceRequest{
		Workspace:  r.dir,
		Query:      q.Text,
		Sources:    q.Sources,
		Limit:      int32(q.Limit),
		Mode:       q.Mode,
		Hidden:     q.Hidden,
		Folder:     q.Folder,
		Namespaces: q.Namespaces,
	}))
	if err != nil {
		return api.SearchResult{}, fromAPI(err)
	}
	out := api.SearchResult{Sources: res.Msg.Sources}
	for _, h := range res.Msg.Hits {
		out.Hits = append(out.Hits, api.SearchHit{
			Namespace: h.Namespace,
			URN:       h.Urn,
			Source:    h.Source,
			Ref:       h.Ref,
			Title:     h.Title,
			Line:      int(h.Line),
			Section:   h.Section,
			Snippet:   h.Snippet,
			Score:     h.Score,
			Summary:   h.Summary,
			Tags:      h.Tags,
		})
	}
	return out, nil
}

// QueryGraph queries the workspace's knowledge graph (WorkspaceService.QueryGraph).
func (r *Remote) QueryGraph(ctx context.Context, q api.GraphQuery) (api.GraphResult, error) {
	res, err := r.workspaces.QueryGraph(ctx, connect.NewRequest(&pb.QueryGraphRequest{
		Workspace:   r.dir,
		Operation:   q.Operation,
		Query:       q.Query,
		Target:      q.Target,
		Relation:    q.Relation,
		Mode:        q.Mode,
		Depth:       int32(q.Depth),
		CommunityId: int32(q.CommunityID),
		TokenBudget: int32(q.TokenBudget),
		Namespace:   q.Namespace,
	}))
	if err != nil {
		return api.GraphResult{}, fromAPI(err)
	}
	return graphResultFromPB(res.Msg), nil
}

func graphResultFromPB(msg *pb.QueryGraphResponse) api.GraphResult {
	return api.GraphResult{
		Operation:   msg.Operation,
		Summary:     msg.Summary,
		Text:        msg.Text,
		Truncated:   msg.Truncated,
		Nodes:       graphNodesFromPB(msg.Nodes),
		Edges:       graphEdgesFromPB(msg.Edges),
		Hubs:        graphHubsFromPB(msg.Hubs),
		Bridges:     graphBridgesFromPB(msg.Bridges),
		Surprises:   graphSurprisesFromPB(msg.Surprises),
		Communities: graphCommunitiesFromPB(msg.Communities),
		Stats:       graphStatsFromPB(msg.Stats),
	}
}

func graphNodesFromPB(nodes []*pb.GraphNode) []api.GraphNode {
	var out []api.GraphNode
	for _, n := range nodes {
		out = append(out, api.GraphNode{
			ID: n.Id, Namespace: n.Namespace, URN: n.Urn, Label: n.Label, Kind: n.Kind, Source: n.Source, Ref: n.Ref,
			Line: int(n.Line), EndLine: int(n.EndLine), Lines: n.Lines,
			Community: int(n.Community), Degree: int(n.Degree),
		})
	}
	return out
}

func graphEdgesFromPB(edges []*pb.GraphEdge) []api.GraphEdge {
	var out []api.GraphEdge
	for _, e := range edges {
		out = append(out, api.GraphEdge{
			Source: e.Source, Target: e.Target, Relation: e.Relation,
			Confidence: e.Confidence, Weight: e.Weight,
		})
	}
	return out
}

func graphHubsFromPB(hubs []*pb.GraphHub) []api.GraphHub {
	var out []api.GraphHub
	for _, hb := range hubs {
		out = append(out, api.GraphHub{
			ID: hb.Id, Label: hb.Label, Kind: hb.Kind, Ref: hb.Ref,
			Line: int(hb.Line), Lines: hb.Lines, Degree: int(hb.Degree), Community: int(hb.Community),
		})
	}
	return out
}

func graphBridgesFromPB(bridges []*pb.GraphBridge) []api.GraphBridge {
	var out []api.GraphBridge
	for _, b := range bridges {
		out = append(out, api.GraphBridge{
			ID: b.Id, Label: b.Label, Kind: b.Kind, Ref: b.Ref,
			Line: int(b.Line), Lines: b.Lines, Score: b.Score, Community: int(b.Community),
		})
	}
	return out
}

func graphSurprisesFromPB(surprises []*pb.GraphSurprise) []api.GraphSurprise {
	var out []api.GraphSurprise
	for _, s := range surprises {
		out = append(out, api.GraphSurprise{
			Source: s.Source, Target: s.Target, Relation: s.Relation,
			Confidence: s.Confidence, Why: s.Why, Score: s.Score,
		})
	}
	return out
}

func graphCommunitiesFromPB(communities []*pb.GraphCommunity) []api.GraphCommunity {
	var out []api.GraphCommunity
	for _, c := range communities {
		out = append(out, api.GraphCommunity{
			ID: int(c.Id), Label: c.Label, Cohesion: c.Cohesion,
			Size: int(c.Size), TopNodes: c.TopNodes,
		})
	}
	return out
}

func graphStatsFromPB(stats *pb.GraphStats) *api.GraphStats {
	if stats == nil {
		return nil
	}
	return &api.GraphStats{
		Nodes: int(stats.Nodes), Edges: int(stats.Edges),
		Communities: int(stats.Communities), Docs: int(stats.Docs),
		ExtractedEdges: int(stats.ExtractedEdges), InferredEdges: int(stats.InferredEdges),
		AmbiguousEdges: int(stats.AmbiguousEdges),
	}
}

// SearchStatus is how the workspace's search index is
// (WorkspaceService.GetSearchStatus); on failure, warn is told and it's
// the zero status.
func (r *Remote) SearchStatus() api.SearchStatus {
	res, err := r.workspaces.GetSearchStatus(context.Background(), connect.NewRequest(&pb.GetSearchStatusRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("reading the search index's status", err)
		return api.SearchStatus{}
	}
	s := res.Msg.Status
	out := api.SearchStatus{
		Enabled:        s.GetEnabled(),
		Scanning:       s.GetScanning(),
		LastScan:       timeOf(s.GetLastScan()),
		Unreadable:     int(s.GetUnreadable()),
		Error:          s.GetError(),
		Phase:          s.GetPhase(),
		ProgressDone:   int(s.GetProgressDone()),
		ProgressTotal:  int(s.GetProgressTotal()),
		Items:          map[string]int{},
		EmbeddingModel: s.GetEmbeddingModel(),
		Embedded:       int(s.GetEmbedded()),
		EmbedError:     s.GetEmbedError(),
		Enriched:       int(s.GetEnriched()),
		EnrichError:    s.GetEnrichError(),
		Problem:        s.GetProblem(),
		Settings: api.SearchSettings{
			Enabled:          s.GetSettings().GetEnabled(),
			Sources:          s.GetSettings().GetSources(),
			EmbeddingModel:   s.GetSettings().GetEmbeddingModel(),
			Enrich:           s.GetSettings().GetEnrich(),
			EnrichModel:      s.GetSettings().GetEnrichModel(),
			EnrichDailyLimit: int(s.GetSettings().GetEnrichDailyLimit()),
			IncludeIgnored:   s.GetSettings().GetIncludeIgnored(),
		},
	}
	for k, v := range s.GetItems() {
		out.Items[k] = int(v)
	}
	return out
}

// Reindex starts a scan for search (WorkspaceService.Reindex).
func (r *Remote) Reindex() error {
	_, err := r.workspaces.Reindex(context.Background(), connect.NewRequest(&pb.ReindexRequest{Workspace: r.dir}))
	return fromAPI(err)
}

// SearchSession searches the session's history for terms and returns the
// number of passages found and a prompt with them
// (SessionService.SearchSession) (on failure, warn is told and it returns nothing).
func (r *Remote) SearchSession(terms string) (int, string) {
	res, err := r.sessions.SearchSession(context.Background(), connect.NewRequest(&pb.SearchSessionRequest{Workspace: r.dir, Terms: terms}))
	if err != nil {
		r.failed("searching the session", err)
		return 0, ""
	}
	return int(res.Msg.Found), res.Msg.Prompt
}

// RunEval runs the workspace's eval name (WorkspaceService.RunEval),
// telling o of the run's start and each result as they stream in.
func (r *Remote) RunEval(ctx context.Context, name string, o api.EvalOptions) (api.EvalRun, error) {
	stream, err := r.workspaces.RunEval(ctx, connect.NewRequest(&pb.RunEvalRequest{Workspace: r.dir, Name: name, Cases: o.Cases}))
	if err != nil {
		return api.EvalRun{}, fromAPI(err)
	}
	defer stream.Close()
	for stream.Receive() {
		switch k := stream.Msg().Event.(type) {
		case *pb.RunEvalResponse_Started:
			if o.OnStart != nil {
				o.OnStart(evalRunOf(k.Started, r.dir))
			}
		case *pb.RunEvalResponse_Result:
			if o.OnResult != nil {
				o.OnResult(evalResultOf(k.Result))
			}
		case *pb.RunEvalResponse_Finished:
			return evalRunOf(k.Finished, r.dir), nil
		}
	}
	if err := stream.Err(); err != nil {
		return api.EvalRun{}, fromAPI(err)
	}
	return api.EvalRun{}, errors.New(i18n.T("attached.eval_unfinished"))
}

// ValidateAssets checks the workspace's assets
// (WorkspaceService.ValidateAssets, spec_065 PK-14).
func (r *Remote) ValidateAssets(ctx context.Context) ([]api.AssetFinding, error) {
	res, err := r.workspaces.ValidateAssets(ctx, connect.NewRequest(&pb.ValidateAssetsRequest{Workspace: r.dir}))
	if err != nil {
		return nil, fromAPI(err)
	}
	out := make([]api.AssetFinding, 0, len(res.Msg.Findings))
	for _, f := range res.Msg.Findings {
		out = append(out, api.AssetFinding{Key: f.Asset, Problems: f.Problems, Warnings: f.Warnings})
	}
	return out, nil
}

// RunGitHook runs the workflows that run on the git hook event on input
// (WorkspaceService.RunGitHook, spec_043 WF-32).
func (r *Remote) RunGitHook(ctx context.Context, event, input string) ([]api.HookResult, error) {
	res, err := r.workspaces.RunGitHook(ctx, connect.NewRequest(&pb.RunGitHookRequest{Workspace: r.dir, Event: event, Input: input}))
	if err != nil {
		return nil, fromAPI(err)
	}
	out := make([]api.HookResult, 0, len(res.Msg.Results))
	for _, x := range res.Msg.Results {
		out = append(out, api.HookResult{Workflow: x.Workflow, Version: x.Version, Passed: x.Passed, Output: x.Output, Error: x.Error})
	}
	return out, nil
}
