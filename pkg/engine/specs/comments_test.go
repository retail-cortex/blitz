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

package specs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Proves REV-03 and REV-04: persisted spec review comments round-trip through
// the ledger JSON, support resolve/reopen, track blocking counts, and block
// Done when unresolved blocking comments exist.
func TestLedgerReviewComments(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	later := now.Add(time.Hour)

	l, err := ReadLedger("010-inline-review-comments.md", nil)
	require.NoError(t, err)

	c1 := l.AddComment(ReviewComment{
		RequirementID: "REV-01",
		StartLine:     19,
		EndLine:       10, // normalized up to StartLine
		Snippet:       "- `REV-01`: VisualEditor\n",
		Body:          "  Clarify read-only behavior  ",
		Author:        "alice",
		Blocking:      true,
		CreatedAt:     now,
	})
	assert.Regexp(t, `^rev-[0-9a-f]{8}$`, c1.ID)
	assert.Equal(t, 19, c1.StartLine)
	assert.Equal(t, 19, c1.EndLine)
	assert.Equal(t, "- `REV-01`: VisualEditor", c1.Snippet)
	assert.Equal(t, "Clarify read-only behavior", c1.Body)
	assert.True(t, c1.Blocking)
	assert.False(t, c1.Resolved)

	c2 := l.AddComment(ReviewComment{
		ID:        "custom-id",
		StartLine: -3,
		EndLine:   5,
		Body:      "Non-blocking nit",
	})
	assert.Equal(t, "custom-id", c2.ID)
	assert.Equal(t, 0, c2.StartLine)
	assert.Equal(t, 0, c2.EndLine)
	assert.False(t, c2.CreatedAt.IsZero())

	// Round-trip through JSON ledger bytes (REV-03).
	reloaded, err := ReadLedger("010-inline-review-comments.md", l.Bytes())
	require.NoError(t, err)
	require.Len(t, reloaded.Comments, 2)
	assert.Equal(t, c1.ID, reloaded.Comments[0].ID)

	unresolved, blocking, resolved := reloaded.CommentCounts()
	assert.Equal(t, 2, unresolved)
	assert.Equal(t, 1, blocking)
	assert.Equal(t, 0, resolved)
	require.Len(t, reloaded.UnresolvedBlocking(), 1)
	assert.Equal(t, c1.ID, reloaded.UnresolvedBlocking()[0].ID)

	// An approved & traced spec is NOT Done while a blocking comment is open (REV-04).
	spec := Parse("010-inline-review-comments.md", "# 10. Comments\n\nStatus: approved\n\n- REV-01: Must work\n")
	reloaded.Approve(spec, "# 10. Comments\n\nStatus: approved\n\n- REV-01: Must work\n", now, "alice")
	reloaded.Items["REV-01"].State = Traced
	assert.False(t, Done(spec, reloaded), "unresolved blocking comment should prevent Done")

	// Resolve missing ID returns false.
	_, ok := reloaded.ResolveComment("missing", true, "bob", "done", later)
	assert.False(t, ok)

	// Resolve blocking comment -> Done becomes true (REV-03, REV-04).
	updated, ok := reloaded.ResolveComment(c1.ID, true, "bob", "Updated wording", later)
	require.True(t, ok)
	assert.True(t, updated.Resolved)
	assert.Equal(t, "bob", updated.ResolvedBy)
	assert.Equal(t, "Updated wording", updated.Resolution)
	require.NotNil(t, updated.ResolvedAt)
	assert.Equal(t, later, *updated.ResolvedAt)
	assert.Empty(t, reloaded.UnresolvedBlocking())
	assert.True(t, Done(spec, reloaded))

	unresolved, blocking, resolved = reloaded.CommentCounts()
	assert.Equal(t, 1, unresolved)
	assert.Equal(t, 0, blocking)
	assert.Equal(t, 1, resolved)

	// Resolve with zero time defaults to UTC now.
	resolvedDefault, ok := reloaded.ResolveComment(c2.ID, true, "bob", "", time.Time{})
	require.True(t, ok)
	require.NotNil(t, resolvedDefault.ResolvedAt)
	assert.False(t, resolvedDefault.ResolvedAt.IsZero())

	// Reopen clears resolution fields.
	reopened, ok := reloaded.ResolveComment(c1.ID, false, "", "", time.Time{})
	require.True(t, ok)
	assert.False(t, reopened.Resolved)
	assert.Nil(t, reopened.ResolvedAt)
	assert.Empty(t, reopened.ResolvedBy)
	assert.Empty(t, reopened.Resolution)
	assert.Len(t, reloaded.UnresolvedBlocking(), 1)
}
