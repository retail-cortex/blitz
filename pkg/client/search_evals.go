// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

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
	res, err := r.workspaces.SearchWorkspace(ctx, connect.NewRequest(&pb.SearchWorkspaceRequest{Workspace: r.dir, Query: q.Text, Sources: q.Sources, Limit: int32(q.Limit), Mode: q.Mode, Hidden: q.Hidden, Folder: q.Folder}))
	if err != nil {
		return api.SearchResult{}, fromAPI(err)
	}
	out := api.SearchResult{Sources: res.Msg.Sources}
	for _, h := range res.Msg.Hits {
		out.Hits = append(out.Hits, api.SearchHit{Source: h.Source, Ref: h.Ref, Title: h.Title, Line: int(h.Line), Section: h.Section, Snippet: h.Snippet, Score: h.Score, Summary: h.Summary, Tags: h.Tags})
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
	}))
	if err != nil {
		return api.GraphResult{}, fromAPI(err)
	}
	msg := res.Msg
	out := api.GraphResult{
		Operation: msg.Operation,
		Summary:   msg.Summary,
		Text:      msg.Text,
		Truncated: msg.Truncated,
	}
	for _, n := range msg.Nodes {
		out.Nodes = append(out.Nodes, api.GraphNode{
			ID:        n.Id,
			Label:     n.Label,
			Kind:      n.Kind,
			Source:    n.Source,
			Ref:       n.Ref,
			Line:      int(n.Line),
			EndLine:   int(n.EndLine),
			Lines:     n.Lines,
			Community: int(n.Community),
			Degree:    int(n.Degree),
		})
	}
	for _, e := range msg.Edges {
		out.Edges = append(out.Edges, api.GraphEdge{
			Source:     e.Source,
			Target:     e.Target,
			Relation:   e.Relation,
			Confidence: e.Confidence,
			Weight:     e.Weight,
		})
	}
	for _, hb := range msg.Hubs {
		out.Hubs = append(out.Hubs, api.GraphHub{
			ID:        hb.Id,
			Label:     hb.Label,
			Kind:      hb.Kind,
			Ref:       hb.Ref,
			Line:      int(hb.Line),
			Lines:     hb.Lines,
			Degree:    int(hb.Degree),
			Community: int(hb.Community),
		})
	}
	for _, b := range msg.Bridges {
		out.Bridges = append(out.Bridges, api.GraphBridge{
			ID:        b.Id,
			Label:     b.Label,
			Kind:      b.Kind,
			Ref:       b.Ref,
			Line:      int(b.Line),
			Lines:     b.Lines,
			Score:     b.Score,
			Community: int(b.Community),
		})
	}
	for _, s := range msg.Surprises {
		out.Surprises = append(out.Surprises, api.GraphSurprise{
			Source:     s.Source,
			Target:     s.Target,
			Relation:   s.Relation,
			Confidence: s.Confidence,
			Why:        s.Why,
			Score:      s.Score,
		})
	}
	for _, c := range msg.Communities {
		out.Communities = append(out.Communities, api.GraphCommunity{
			ID:       int(c.Id),
			Label:    c.Label,
			Cohesion: c.Cohesion,
			Size:     int(c.Size),
			TopNodes: c.TopNodes,
		})
	}
	if msg.Stats != nil {
		out.Stats = &api.GraphStats{
			Nodes:          int(msg.Stats.Nodes),
			Edges:          int(msg.Stats.Edges),
			Communities:    int(msg.Stats.Communities),
			Docs:           int(msg.Stats.Docs),
			ExtractedEdges: int(msg.Stats.ExtractedEdges),
			InferredEdges:  int(msg.Stats.InferredEdges),
			AmbiguousEdges: int(msg.Stats.AmbiguousEdges),
		}
	}
	return out, nil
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
	out := api.SearchStatus{Enabled: s.GetEnabled(), Scanning: s.GetScanning(), LastScan: timeOf(s.GetLastScan()), Unreadable: int(s.GetUnreadable()), Error: s.GetError(), Items: map[string]int{},
		EmbeddingModel: s.GetEmbeddingModel(), Embedded: int(s.GetEmbedded()), EmbedError: s.GetEmbedError(), Enriched: int(s.GetEnriched()), EnrichError: s.GetEnrichError(),
		Problem: s.GetProblem(), Settings: api.SearchSettings{Enabled: s.GetSettings().GetEnabled(), Sources: s.GetSettings().GetSources(), EmbeddingModel: s.GetSettings().GetEmbeddingModel(),
			Enrich: s.GetSettings().GetEnrich(), EnrichModel: s.GetSettings().GetEnrichModel(), EnrichDailyLimit: int(s.GetSettings().GetEnrichDailyLimit()), IncludeIgnored: s.GetSettings().GetIncludeIgnored()}}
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
