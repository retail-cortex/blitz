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
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"
)

// ReviewComment is a persisted inline review comment anchored to a requirement
// ID and/or line range in a specification document, stored in the spec's
// ledger under .agents/.ledger/ (Implements: REV-03, REV-04).
type ReviewComment struct {
	ID            string     `json:"id"`
	RequirementID string     `json:"requirement_id,omitempty"`
	StartLine     int        `json:"start_line,omitempty"`
	EndLine       int        `json:"end_line,omitempty"`
	Snippet       string     `json:"snippet,omitempty"`
	Body          string     `json:"body"`
	Author        string     `json:"author,omitempty"`
	Blocking      bool       `json:"blocking,omitempty"`
	Resolved      bool       `json:"resolved,omitempty"`
	Resolution    string     `json:"resolution,omitempty"`
	ResolvedBy    string     `json:"resolved_by,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	ResolvedAt    *time.Time `json:"resolved_at,omitempty"`
}

// newCommentID generates a short collision-resistant identifier ("rev-<8hex>").
var newCommentID = func() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "rev-" + hex.EncodeToString(b[:])
}

// AddComment normalizes and appends c to l.Comments, assigning an ID if empty
// (Implements: REV-03).
func (l *Ledger) AddComment(c ReviewComment) ReviewComment {
	c.ID = strings.TrimSpace(c.ID)
	if c.ID == "" {
		c.ID = newCommentID()
	}
	c.RequirementID = strings.TrimSpace(c.RequirementID)
	c.Snippet = strings.TrimRight(c.Snippet, "\r\n")
	c.Body = strings.TrimSpace(c.Body)
	c.Author = strings.TrimSpace(c.Author)
	if c.StartLine < 0 {
		c.StartLine = 0
	}
	if c.StartLine == 0 {
		c.EndLine = 0
	} else if c.EndLine < c.StartLine {
		c.EndLine = c.StartLine
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	} else {
		c.CreatedAt = c.CreatedAt.UTC()
	}
	l.Comments = append(l.Comments, c)
	return c
}

// ResolveComment updates the resolution state of the comment matching id.
// When resolved is false, resolution metadata is cleared so the comment is
// reopened (Implements: REV-03).
func (l *Ledger) ResolveComment(id string, resolved bool, by, resolution string, at time.Time) (ReviewComment, bool) {
	id = strings.TrimSpace(id)
	for i := range l.Comments {
		if l.Comments[i].ID != id {
			continue
		}
		l.Comments[i].Resolved = resolved
		if resolved {
			ts := at.UTC()
			if ts.IsZero() {
				ts = time.Now().UTC()
			}
			l.Comments[i].ResolvedAt = &ts
			l.Comments[i].ResolvedBy = strings.TrimSpace(by)
			l.Comments[i].Resolution = strings.TrimSpace(resolution)
		} else {
			l.Comments[i].ResolvedAt = nil
			l.Comments[i].ResolvedBy = ""
			l.Comments[i].Resolution = ""
		}
		return l.Comments[i], true
	}
	return ReviewComment{}, false
}

// UnresolvedBlocking returns every unresolved comment marked blocking, in
// ledger order (Implements: REV-04).
func (l Ledger) UnresolvedBlocking() []ReviewComment {
	var out []ReviewComment
	for _, c := range l.Comments {
		if c.Blocking && !c.Resolved {
			out = append(out, c)
		}
	}
	return out
}

// CommentCounts returns the counts of unresolved, unresolved-blocking, and
// resolved comments on the ledger (Implements: REV-04).
func (l Ledger) CommentCounts() (unresolved, blocking, resolved int) {
	for _, c := range l.Comments {
		if c.Resolved {
			resolved++
			continue
		}
		unresolved++
		if c.Blocking {
			blocking++
		}
	}
	return unresolved, blocking, resolved
}
