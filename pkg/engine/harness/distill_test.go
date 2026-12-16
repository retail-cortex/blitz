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

package harness

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParseDistilled verifies structured extraction parsing, fence tolerance,
// section/kind normalization, empty-item filtering, and item count capping
// (Implements: MEM-02).
func TestParseDistilled(t *testing.T) {
	tests := []struct {
		name    string
		reply   string
		want    []DistilledItem
		wantErr string
	}{
		{
			name:  "object with items",
			reply: `{"items":[{"section":"this_project","kind":"fact","text":"Run tests with bazel test --config=race."},{"section":"how-to-work","kind":"preference","text":"- Keep diffs small.\nNo extra files."}]}`,
			want: []DistilledItem{
				{Section: SectionThisProject, Kind: "fact", Text: "Run tests with bazel test --config=race."},
				{Section: SectionHowToWork, Kind: "preference", Text: "Keep diffs small. No extra files."},
			},
		},
		{
			name:  "fenced JSON with preamble and unknown kind",
			reply: "Here are the facts:\n```json\n{\"items\":[{\"section\":\"unknown\",\"kind\":\"tip\",\"text\":\"  Format with bazel run //tools:tidy  \"},{\"section\":\"this_project\",\"kind\":\"fact\",\"text\":\"   \"}]}\n```",
			want: []DistilledItem{
				{Section: SectionThisProject, Kind: "fact", Text: "Format with bazel run //tools:tidy"},
			},
		},
		{
			name:  "bare JSON array",
			reply: `[{"section":"How to work","kind":"correction","text":"Read the file before editing."}]`,
			want: []DistilledItem{
				{Section: SectionHowToWork, Kind: "correction", Text: "Read the file before editing."},
			},
		},
		{
			name:  "empty items array",
			reply: `{"items":[]}`,
			want:  []DistilledItem{},
		},
		{
			name:    "invalid non-JSON reply",
			reply:   "nothing to distill here",
			wantErr: "valid JSON items",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDistilled(tc.reply)
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseDistilledCapsCountAndLength(t *testing.T) {
	long := strings.Repeat("x", maxDistilledItemChars+80)
	reply := `{"items":[` +
		`{"text":"` + long + `"},` +
		`{"text":"two"},{"text":"three"},{"text":"four"},{"text":"five"},{"text":"six"}` +
		`]}`
	got, err := ParseDistilled(reply)
	require.NoError(t, err)
	require.Len(t, got, maxDistilledItems)
	assert.LessOrEqual(t, len(got[0].Text), maxDistilledItemChars+8)
}

// TestExperienceEntriesAndProposalText verifies bullet extraction from
// .agents/EXPERIENCE.md (with citation stripping) and core text extraction
// from formatted harness proposals (Implements: MEM-02).
func TestExperienceEntriesAndProposalText(t *testing.T) {
	md := `# Experience

## How to work

- Read files before editing them. (2026-10-01 "Fix bug"; 2026-10-02 "Add test")

## This project

- Run tests with bazel test --config=race. (2026-10-05 "CI fixes")
* Never invoke host go directly.
Not a bullet line.
`
	assert.Equal(t, []string{
		"Read files before editing them.",
		"Run tests with bazel test --config=race.",
		"Never invoke host go directly.",
	}, ExperienceEntries(md))

	assert.Equal(t, "Run tests with bazel test --config=race.",
		ProposalEntryText(`add .agents/EXPERIENCE.md (This project): Run tests with bazel test --config=race. — distilled from session "CI" (2026-10-05)`))
	assert.Equal(t, "Run make deploy",
		ProposalEntryText(`update .agents/EXPERIENCE.md: Run make deploy -- 2 failed runs`))
}

// TestDeduplicateDistilled verifies deterministic deduplication against
// remember notes, .agents/EXPERIENCE.md entries, pending proposals, and
// intra-batch duplicates while preserving distinct facts and opposite polarity
// (Implements: MEM-02).
func TestDeduplicateDistilled(t *testing.T) {
	notes := []string{
		"(fact) Use bazel test --config=race for running Go tests.",
		"(preference) Use tabs for indentation.",
	}
	experience := ExperienceEntries(`
## This project
- Deploy with make deploy; there is no make push. (2026-10-09 "Deploy fix")
`)
	proposals := []string{
		`add .agents/EXPERIENCE.md (How to work): Pass multiline python scripts via heredoc — distilled from session "Scripts" (2026-10-10)`,
	}

	candidates := []DistilledItem{
		{Section: SectionThisProject, Kind: "fact", Text: "Run Go tests with bazel test --config=race."},        // dup of remember note
		{Section: SectionThisProject, Kind: "fact", Text: "Deploy with make deploy; there is no make push."},    // dup of EXPERIENCE.md
		{Section: SectionHowToWork, Kind: "preference", Text: "Pass multiline python scripts via heredoc."},     // dup of pending proposal
		{Section: SectionThisProject, Kind: "preference", Text: "Never use tabs for indentation."},              // opposite polarity -> keep
		{Section: SectionThisProject, Kind: "fact", Text: "Format BUILD files with bazel run //tools:tidy."},    // genuinely new -> keep
		{Section: SectionThisProject, Kind: "fact", Text: "Format BUILD files using `bazel run //tools:tidy`."}, // intra-batch dup -> drop
	}

	got := DeduplicateDistilled(candidates, notes, experience, proposals)
	assert.Equal(t, []DistilledItem{
		{Section: SectionThisProject, Kind: "preference", Text: "Never use tabs for indentation."},
		{Section: SectionThisProject, Kind: "fact", Text: "Format BUILD files with bazel run //tools:tidy."},
	}, got)
}

// TestFormatAndMergeProposals verifies proposal formatting and bounded,
// deduplicated merging into existing harnessState.Proposals (Implements: MEM-02).
func TestFormatAndMergeProposals(t *testing.T) {
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	p1 := FormatDistilledProposal(DistilledItem{
		Section: SectionThisProject,
		Kind:    "fact",
		Text:    "Use Colima to test Linux builds locally.",
	}, "Linux CI check", at)
	assert.Equal(t, `add .agents/EXPERIENCE.md (This project): Use Colima to test Linux builds locally. — distilled from session "Linux CI check" (2026-12-15)`, p1)

	p2 := FormatDistilledProposal(DistilledItem{
		Section: SectionHowToWork,
		Kind:    "preference",
		Text:    "Keep files under 600 lines.",
	}, "", at)
	assert.Equal(t, `add .agents/EXPERIENCE.md (How to work): Keep files under 600 lines. — distilled on 2026-12-15`, p2)

	existing := []string{p1}
	merged, added := MergeProposals(existing, []string{p1, p2, "add .agents/EXPERIENCE.md (This project): Third item — distilled on 2026-12-15"}, 2)
	assert.Equal(t, 1, added)
	assert.Equal(t, []string{p1, p2}, merged)
}
