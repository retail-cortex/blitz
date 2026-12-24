// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/engine"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// Implements: DESK-09, SRV-07, DSK-122
func (h workspaceService) GetPullRequest(ctx context.Context, r req[pb.GetPullRequestRequest]) (*connect.Response[pb.GetPullRequestResponse], error) {
	msg, err := reqMsg(r)
	if err != nil {
		return nil, err
	}
	w, err := h.s.workspace(ctx, msg.Workspace)
	if err != nil {
		return nil, err
	}
	st, err := w.GetPullRequest(ctx, int(msg.Number), msg.BaseRef)
	if err != nil {
		return nil, prError(err)
	}
	return ok(&pb.GetPullRequestResponse{
		PullRequest:  pullRequestInfoMsg(st.PullRequest),
		Branch:       st.Branch,
		BaseBranch:   st.BaseBranch,
		CommitsAhead: int32(st.CommitsAhead),
		Available:    st.Available,
		Problem:      st.Problem,
	})
}

// Implements: DESK-09, SES-64, DSK-121
func (h workspaceService) CreatePullRequest(ctx context.Context, r req[pb.CreatePullRequestRequest]) (*connect.Response[pb.CreatePullRequestResponse], error) {
	msg, err := reqMsg(r)
	if err != nil {
		return nil, err
	}
	w, err := h.s.workspace(ctx, msg.Workspace)
	if err != nil {
		return nil, err
	}
	res, err := w.CreatePullRequest(ctx, engine.CreatePullRequestOptions{
		Title:      msg.Title,
		Body:       msg.Body,
		BaseBranch: msg.BaseBranch,
		Draft:      msg.Draft,
		DraftOnly:  msg.DraftOnly,
	})
	if err != nil {
		return nil, prError(err)
	}
	if res.PullRequest != nil && res.PullRequest.Number > 0 {
		// Best-effort associate created PR with the target or active session (SES-64).
		if id, _, watch, err := w.SessionPullRequest(msg.SessionId); err == nil {
			_, _, _ = w.SetSessionPullRequest(id, res.PullRequest.Number, watch)
		}
	}
	return ok(&pb.CreatePullRequestResponse{
		PullRequest: pullRequestInfoMsg(res.PullRequest),
		Title:       res.Title,
		Body:        res.Body,
		BaseBranch:  res.BaseBranch,
		Problem:     res.Problem,
	})
}

// Implements: DESK-09, DSK-122
func (h workspaceService) ListPullRequests(ctx context.Context, r req[pb.ListPullRequestsRequest]) (*connect.Response[pb.ListPullRequestsResponse], error) {
	msg, err := reqMsg(r)
	if err != nil {
		return nil, err
	}
	w, err := h.s.workspace(ctx, msg.Workspace)
	if err != nil {
		return nil, err
	}
	items, err := w.ListPullRequests(ctx, msg.Query, int(msg.Limit), msg.IncludeIssues)
	if err != nil {
		return nil, prError(err)
	}
	out := &pb.ListPullRequestsResponse{Items: make([]*pb.PullRequestItem, 0, len(items))}
	for _, it := range items {
		out.Items = append(out.Items, &pb.PullRequestItem{
			Number:      int32(it.Number),
			Title:       it.Title,
			Kind:        it.Kind,
			State:       it.State,
			Url:         it.URL,
			Author:      it.Author,
			Body:        it.Body,
			HeadBranch:  it.HeadBranch,
			BaseBranch:  it.BaseBranch,
			DiffSummary: it.DiffSummary,
			Draft:       it.Draft,
		})
	}
	return ok(out)
}

// Implements: DESK-09, SRV-07, SES-64, SES-65, DSK-123
func (h workspaceService) SetWatchPullRequest(ctx context.Context, r req[pb.SetWatchPullRequestRequest]) (*connect.Response[pb.SetWatchPullRequestResponse], error) {
	msg, err := reqMsg(r)
	if err != nil {
		return nil, err
	}
	w, err := h.s.workspace(ctx, msg.Workspace)
	if err != nil {
		return nil, err
	}
	sessionID, existingNum, _, err := w.SessionPullRequest(msg.SessionId)
	if err != nil {
		return nil, toAPI(err)
	}
	prNum, err := h.resolveWatchPRNumber(ctx, w, int(msg.PrNumber), existingNum, msg.Watch)
	if err != nil {
		return nil, err
	}
	sessionID, effNum, err := w.SetSessionPullRequest(sessionID, prNum, msg.Watch)
	if err != nil {
		return nil, toAPI(err)
	}
	h.s.setWatchPR(w, sessionID, effNum, msg.Watch)
	return ok(&pb.SetWatchPullRequestResponse{
		SessionId: sessionID,
		PrNumber:  int32(effNum),
		Watch:     msg.Watch,
	})
}

func (h workspaceService) resolveWatchPRNumber(ctx context.Context, w *workspace, requested, existing int, watch bool) (int, error) {
	prNum := requested
	if prNum <= 0 {
		prNum = existing
	}
	if !watch || prNum > 0 {
		return prNum, nil
	}
	st, err := h.s.fetchPR(ctx, w, 0)
	if err != nil {
		return 0, prError(err)
	}
	if st.PullRequest == nil || st.PullRequest.Number <= 0 {
		return 0, apiError(connect.CodeFailedPrecondition, "PR_NOT_FOUND", engine.ErrPRNotFound)
	}
	return st.PullRequest.Number, nil
}

func pullRequestInfoMsg(pr *engine.PullRequestInfo) *pb.PullRequestInfo {
	if pr == nil {
		return nil
	}
	msg := &pb.PullRequestInfo{
		Number:         int32(pr.Number),
		Title:          pr.Title,
		Body:           pr.Body,
		Url:            pr.URL,
		State:          pr.State,
		Draft:          pr.Draft,
		HeadBranch:     pr.HeadBranch,
		BaseBranch:     pr.BaseBranch,
		Author:         pr.Author,
		ReviewDecision: pr.ReviewDecision,
		Mergeable:      pr.Mergeable,
		DiffSummary:    pr.DiffSummary,
		Updated:        timestamp(pr.Updated),
	}
	for _, c := range pr.Checks {
		msg.Checks = append(msg.Checks, &pb.PullRequestCheck{
			Name:       c.Name,
			Status:     c.Status,
			Conclusion: c.Conclusion,
			DetailsUrl: c.DetailsURL,
			Summary:    c.Summary,
		})
	}
	for _, c := range pr.Comments {
		msg.Comments = append(msg.Comments, &pb.PullRequestComment{
			Id:       c.ID,
			Author:   c.Author,
			Body:     c.Body,
			Path:     c.Path,
			Line:     int32(c.Line),
			Url:      c.URL,
			Created:  timestamp(c.Created),
			Resolved: c.Resolved,
		})
	}
	return msg
}

func prError(err error) error {
	switch {
	case errors.Is(err, engine.ErrNotARepository):
		return apiError(connect.CodeFailedPrecondition, "NOT_A_REPOSITORY", err)
	case errors.Is(err, engine.ErrNoRemote):
		return apiError(connect.CodeFailedPrecondition, "NO_REMOTE", err)
	case errors.Is(err, engine.ErrEmptyPRTitle):
		return apiError(connect.CodeInvalidArgument, "EMPTY_PR_TITLE", err)
	case errors.Is(err, engine.ErrBadBranchName):
		return apiError(connect.CodeInvalidArgument, "BAD_BRANCH_NAME", err)
	case errors.Is(err, engine.ErrPRUnavailable):
		return apiError(connect.CodeFailedPrecondition, "PR_UNAVAILABLE", err)
	case errors.Is(err, engine.ErrPRNotFound):
		return apiError(connect.CodeNotFound, "PR_NOT_FOUND", err)
	default:
		return apiError(connect.CodeFailedPrecondition, "GIT_FAILED", err)
	}
}
