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
	"encoding/json"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	specdoc "github.com/retail-cortex/blitz/pkg/engine/specs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Proves REV-03 and REV-04: adding, listing, and resolving persisted spec
// review comments in .agents/.ledger/, summary counts, and VerifySpec
// diagnostics for unresolved blocking comments.
func TestSpecReviewComments(t *testing.T) {
	w := openTest(t)
	at := time.Date(2026, 11, 8, 9, 30, 0, 0, time.UTC)
	specNow = func() time.Time { return at }
	t.Cleanup(func() { specNow = time.Now })
	ctx := context.Background()

	writeSpecs(t, w, map[string]string{
		"README.md":       "# Specs\n- 001-overview.md\n- 002-orders.md\n",
		"001-overview.md": shopSpecs["001-overview.md"],
		"002-orders.md":   ordersSpec,
	})
	specPath := ".agents/specs/002-orders.md"

	// Validation errors (REV-03).
	_, err := w.AddSpecComment(ctx, ".agents/specs/README.md", api.SpecCommentInput{Body: "x"})
	assert.ErrorIs(t, err, ErrNotASpec)
	_, err = w.AddSpecComment(ctx, specPath, api.SpecCommentInput{Body: "   "})
	assert.ErrorIs(t, err, ErrEmptyComment)
	_, err = w.ListSpecComments("docs/not-a-spec.md", true)
	assert.ErrorIs(t, err, ErrNotASpec)
	_, err = w.ResolveSpecComment(ctx, ".agents/specs/README.md", "rev-1", true, "")
	assert.ErrorIs(t, err, ErrNotASpec)
	_, err = w.ResolveSpecComment(ctx, specPath, "rev-missing", true, "")
	assert.ErrorIs(t, err, ErrSpecCommentNotFound)

	// Add a blocking requirement comment and a non-blocking line comment (REV-03).
	c1, err := w.AddSpecComment(ctx, specPath, api.SpecCommentInput{
		RequirementID: "ORD-01",
		StartLine:     5,
		EndLine:       5,
		Snippet:       "- **ORD-01** Checkout takes under 30 s at a till.",
		Body:          "Define timeout fallback behavior.",
		Author:        "alice",
		Blocking:      true,
	})
	require.NoError(t, err)
	assert.Equal(t, "002-orders.md", c1.Spec)
	assert.Equal(t, "ORD-01", c1.RequirementID)
	assert.Equal(t, "alice", c1.Author)
	assert.True(t, c1.Blocking)
	assert.False(t, c1.Resolved)
	assert.Equal(t, at, c1.CreatedAt)

	c2, err := w.AddSpecComment(ctx, specPath, api.SpecCommentInput{
		StartLine: 6,
		Body:      "Consider clarifying queue ordering.",
		Blocking:  false,
	})
	require.NoError(t, err)
	assert.Equal(t, 6, c2.EndLine)
	assert.False(t, c2.Blocking)

	// Persisted in .agents/.ledger/specs/002-orders.json (REV-03).
	var ledger specdoc.Ledger
	require.NoError(t, json.Unmarshal([]byte(readWS(t, w, ".agents/.ledger/specs/002-orders.json")), &ledger))
	require.Len(t, ledger.Comments, 2)

	// List comments for one spec and across all specs.
	list, err := w.ListSpecComments(specPath, false)
	require.NoError(t, err)
	require.Len(t, list, 2)

	allList, err := w.ListSpecComments("", true)
	require.NoError(t, err)
	require.Len(t, allList, 2)

	// ListSpecs includes unresolved & blocking comment counts (REV-04).
	summaries, err := w.ListSpecs()
	require.NoError(t, err)
	var ordSummary api.SpecSummary
	for _, s := range summaries {
		if s.File == "002-orders.md" {
			ordSummary = s
		}
	}
	assert.Equal(t, 2, ordSummary.UnresolvedComments)
	assert.Equal(t, 1, ordSummary.BlockingComments)

	// VerifySpec surfaces unresolved blocking comments in diagnostics (REV-04).
	v, err := w.VerifySpec(ctx, specPath, false, false)
	require.NoError(t, err)
	require.Len(t, v.BlockingComments, 1)
	assert.Equal(t, c1.ID, v.BlockingComments[0].ID)
	assert.Equal(t, "ORD-01", v.BlockingComments[0].RequirementID)

	// Resolve blocking comment -> excluded when includeResolved=false, included when true,
	// and VerifySpec no longer reports blocking comments (REV-03, REV-04).
	at = at.Add(30 * time.Minute)
	resolved, err := w.ResolveSpecComment(ctx, specPath, c1.ID, true, "Added fallback clause")
	require.NoError(t, err)
	assert.True(t, resolved.Resolved)
	assert.Equal(t, "Added fallback clause", resolved.Resolution)
	assert.Equal(t, at, resolved.ResolvedAt)

	openOnly, err := w.ListSpecComments(specPath, false)
	require.NoError(t, err)
	require.Len(t, openOnly, 1)
	assert.Equal(t, c2.ID, openOnly[0].ID)

	withResolved, err := w.ListSpecComments(specPath, true)
	require.NoError(t, err)
	require.Len(t, withResolved, 2)

	v, err = w.VerifySpec(ctx, specPath, false, false)
	require.NoError(t, err)
	assert.Empty(t, v.BlockingComments)

	// Reopen comment -> blocks VerifySpec again.
	reopened, err := w.ResolveSpecComment(ctx, specPath, c1.ID, false, "")
	require.NoError(t, err)
	assert.False(t, reopened.Resolved)
	assert.True(t, reopened.ResolvedAt.IsZero())

	v, err = w.VerifySpec(ctx, specPath, false, false)
	require.NoError(t, err)
	require.Len(t, v.BlockingComments, 1)
}
