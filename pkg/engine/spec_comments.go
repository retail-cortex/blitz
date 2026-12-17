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

package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
	specdoc "github.com/retail-cortex/blitz/pkg/engine/specs"
)

// ErrSpecCommentNotFound means no review comment with the requested ID exists
// in the spec's ledger (Implements: REV-03).
var ErrSpecCommentNotFound = errors.New("spec review comment not found")

// ErrEmptyComment means an inline review comment had an empty body
// (Implements: REV-03).
var ErrEmptyComment = errors.New("review comment body is required")

// toAPISpecComment converts a ledger ReviewComment into an api.SpecComment.
func toAPISpecComment(specFile string, c specdoc.ReviewComment) api.SpecComment {
	out := api.SpecComment{
		ID:            c.ID,
		Spec:          specFile,
		RequirementID: c.RequirementID,
		StartLine:     c.StartLine,
		EndLine:       c.EndLine,
		Snippet:       c.Snippet,
		Body:          c.Body,
		Author:        c.Author,
		Blocking:      c.Blocking,
		Resolved:      c.Resolved,
		Resolution:    c.Resolution,
		ResolvedBy:    c.ResolvedBy,
		CreatedAt:     c.CreatedAt,
	}
	if c.ResolvedAt != nil {
		out.ResolvedAt = *c.ResolvedAt
	}
	return out
}

// ListSpecComments lists persisted review comments for the spec at p (or all
// specs when p is empty) from .agents/.ledger/. When includeResolved is false,
// only unresolved comments are returned (Implements: REV-03, REV-04).
func (w *Workspace) ListSpecComments(p string, includeResolved bool) ([]api.SpecComment, error) {
	all, _, err := w.readSpecs(nil)
	if err != nil {
		return nil, err
	}
	only := ""
	if p != "" {
		file, _, err := w.readSpecFile(p)
		if err != nil {
			return nil, err
		}
		only = file
	}
	var out []api.SpecComment
	for _, s := range all {
		if s.Number == 0 && strings.EqualFold(s.File, specdoc.Index) || only != "" && s.File != only {
			continue
		}
		l, err := w.readLedger(s.File)
		if err != nil {
			return nil, err
		}
		for _, c := range l.Comments {
			if !includeResolved && c.Resolved {
				continue
			}
			out = append(out, toAPISpecComment(s.File, c))
		}
	}
	return out, nil
}

// AddSpecComment persists a new inline review comment in the spec's ledger
// under .agents/.ledger/ (Implements: REV-03).
func (w *Workspace) AddSpecComment(ctx context.Context, p string, in api.SpecCommentInput) (api.SpecComment, error) {
	file, _, err := w.readSpecFile(p)
	if err != nil {
		return api.SpecComment{}, err
	}
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return api.SpecComment{}, ErrEmptyComment
	}
	l, err := w.readLedger(file)
	if err != nil {
		return api.SpecComment{}, err
	}
	author := strings.TrimSpace(in.Author)
	if author == "" {
		author = w.approver(ctx)
	}
	added := l.AddComment(specdoc.ReviewComment{
		RequirementID: in.RequirementID,
		StartLine:     in.StartLine,
		EndLine:       in.EndLine,
		Snippet:       in.Snippet,
		Body:          body,
		Author:        author,
		Blocking:      in.Blocking,
		CreatedAt:     specNow().UTC(),
	})
	if err := w.writeWorkspaceFile(ctx, specdoc.LedgerPath(file), l.Bytes()); err != nil {
		return api.SpecComment{}, err
	}
	return toAPISpecComment(file, added), nil
}

// ResolveSpecComment marks an existing spec review comment resolved (or
// reopens it when resolved is false) in .agents/.ledger/ (Implements: REV-03).
func (w *Workspace) ResolveSpecComment(ctx context.Context, p, id string, resolved bool, resolution string) (api.SpecComment, error) {
	file, _, err := w.readSpecFile(p)
	if err != nil {
		return api.SpecComment{}, err
	}
	l, err := w.readLedger(file)
	if err != nil {
		return api.SpecComment{}, err
	}
	by := ""
	if resolved {
		by = w.approver(ctx)
	}
	updated, ok := l.ResolveComment(id, resolved, by, resolution, specNow().UTC())
	if !ok {
		return api.SpecComment{}, fmt.Errorf("%w: %s", ErrSpecCommentNotFound, id)
	}
	if err := w.writeWorkspaceFile(ctx, specdoc.LedgerPath(file), l.Bytes()); err != nil {
		return api.SpecComment{}, err
	}
	return toAPISpecComment(file, updated), nil
}
