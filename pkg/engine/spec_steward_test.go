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
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	specdoc "github.com/retail-cortex/blitz/pkg/engine/specs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, string(out))
}

// Proves STWD-01 and STWD-02: StewardSpecs combines verify, impact, and
// optional capped Frontier diff critique into deterministic diff-anchored
// findings, and fails when drift, missing requirement ID traceability, or
// unresolved blocking spec comments are detected.
func TestStewardSpecs(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}

	w := openTest(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	specNow = func() time.Time { return at }
	t.Cleanup(func() { specNow = time.Now })

	writeSpecs(t, w, map[string]string{
		"001-overview.md": "# 001. Overview\nStatus: approved\n- **OV-01** One store with 3 tills.\nDone when: tills run.\n",
		"002-draft.md":    "# 002. Future\nStatus: draft\n- **FUT-01** Planned feature.\nDone when: later.\n",
	})
	writeTree(t, w, map[string]string{
		"internal/tills.go": "package internal\n\n// Open opens a till (OV-01).\nfunc Open() int {\n\treturn 3\n}\n",
	})

	_, err := w.ApproveSpec(ctx, ".agents/specs/001-overview.md", false)
	require.NoError(t, err)
	_, err = w.VerifySpec(ctx, ".agents/specs/001-overview.md", false, false)
	require.NoError(t, err)

	gitRun(t, w.Dir(), "init", "-q", "-b", "main")
	gitRun(t, w.Dir(), "add", "-A")
	gitRun(t, w.Dir(), "commit", "-q", "-m", "Initial baseline")

	// Clean passing run: draft spec 002 is untouched and unapproved so it does not fail.
	rep, err := w.StewardSpecs(ctx, api.SpecStewardOptions{Base: "main", Critique: "off"})
	require.NoError(t, err)
	assert.True(t, rep.Summary.Passed)
	assert.Equal(t, 2, rep.Summary.SpecsChecked)
	assert.Zero(t, rep.Summary.DriftCount)
	assert.Zero(t, rep.Summary.UntracedCount)
	assert.Zero(t, rep.Summary.BlockingComments)
	assert.Empty(t, rep.Findings)
	assert.Empty(t, rep.Drift)
	assert.Contains(t, rep.Summary.Text, "passed")

	// Invalid --base ref returns ErrInvalidBaseRef.
	_, err = w.StewardSpecs(ctx, api.SpecStewardOptions{Base: "does-not-exist-ref"})
	assert.ErrorIs(t, err, ErrInvalidBaseRef)

	// Branch PR: modify code (still tracing OV-01), modify spec (introducing drift + untraced OV-02),
	// and add an unresolved blocking review comment.
	gitRun(t, w.Dir(), "checkout", "-q", "-b", "pr-branch")
	writeTree(t, w, map[string]string{
		"internal/tills.go": "package internal\n\n// Open opens a till (OV-01).\nfunc Open() int {\n\treturn 4\n}\n",
	})
	writeSpecs(t, w, map[string]string{
		"001-overview.md": "# 001. Overview\nStatus: approved\n- **OV-01** One store with 4 tills.\n- **OV-02** Failover till ready.\nDone when: tills run.\n",
	})
	_, err = w.AddSpecComment(ctx, ".agents/specs/001-overview.md", api.SpecCommentInput{
		RequirementID: "OV-01",
		StartLine:     3,
		EndLine:       3,
		Body:          "Confirm till count limit",
		Author:        "reviewer",
		Blocking:      true,
	})
	require.NoError(t, err)
	gitRun(t, w.Dir(), "add", "-A")
	gitRun(t, w.Dir(), "commit", "-q", "-m", "Update tills and spec")

	// Run steward with capped Frontier critique enabled via fake model (STWD-01).
	llm := &promptLLM{reply: `{"findings": [
		{"path": "internal/tills.go", "line": 5, "severity": "warning", "requirement_id": "OV-01", "message": "Hardcoded till count 4 should be configurable."},
		{"path": "internal/tills.go", "line": 999, "severity": "info", "requirement_id": "OV-01", "message": "Line outside diff should not be marked in_diff."}
	]}`}
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return llm, nil }

	rep, err = w.StewardSpecs(ctx, api.SpecStewardOptions{Base: "main", Critique: "on"})
	require.NoError(t, err)
	assert.False(t, rep.Summary.Passed)
	assert.Equal(t, "main", rep.Base)
	assert.Contains(t, rep.ChangedFiles, "internal/tills.go")
	assert.Contains(t, rep.ChangedFiles, ".agents/specs/001-overview.md")
	assert.Equal(t, 1, rep.Summary.DriftCount, "OV-01 changed since approval")
	assert.Equal(t, 1, rep.Summary.UntracedCount, "OV-02 has no code/test traceability")
	assert.Equal(t, 1, rep.Summary.BlockingComments)
	assert.Equal(t, 2, rep.Summary.CritiqueFindings)
	assert.GreaterOrEqual(t, rep.Summary.ImpactPlaces, 1)
	assert.Empty(t, rep.Problem)
	require.Len(t, llm.prompts, 1)
	assert.Contains(t, llm.prompts[0], "L5: +\treturn 4")

	// Verify structured JSON round-trip and diff anchoring accuracy.
	rawJSON, err := json.Marshal(rep)
	require.NoError(t, err)
	assert.Contains(t, string(rawJSON), `"findings"`)
	assert.Contains(t, string(rawJSON), `"summary"`)
	assert.Contains(t, string(rawJSON), `"drift"`)

	var byCode = map[string][]api.StewardFinding{}
	for _, f := range rep.Findings {
		byCode[f.Code] = append(byCode[f.Code], f)
	}
	require.Len(t, byCode["spec-drift"], 1)
	assert.Equal(t, "OV-01", byCode["spec-drift"][0].RequirementID)
	require.Len(t, byCode["missing-traceability"], 1)
	assert.Equal(t, "OV-02", byCode["missing-traceability"][0].RequirementID)
	assert.Equal(t, ".agents/specs/001-overview.md", byCode["missing-traceability"][0].Path)
	assert.Equal(t, 4, byCode["missing-traceability"][0].Line)
	assert.True(t, byCode["missing-traceability"][0].InDiff)

	require.Len(t, byCode["blocking-comment"], 1)
	assert.Equal(t, 3, byCode["blocking-comment"][0].Line)
	assert.True(t, byCode["blocking-comment"][0].InDiff)

	require.Len(t, byCode["diff-critique"], 2)
	inDiffCritique, offDiffCritique := 0, 0
	for _, f := range byCode["diff-critique"] {
		if f.Line == 5 {
			assert.True(t, f.InDiff)
			inDiffCritique++
		}
		if f.Line == 999 {
			assert.False(t, f.InDiff, "hallucinated line must not be marked in_diff")
			offDiffCritique++
		}
	}
	assert.Equal(t, 1, inDiffCritique)
	assert.Equal(t, 1, offDiffCritique)

	// Deterministic ordering across repeated invocations and read-only ledger behavior.
	ledgerBefore, _, err := w.files().UserReadFile(".agents/.ledger/specs/001-overview.json", specMaxBytes)
	require.NoError(t, err)
	rep2, err := w.StewardSpecs(ctx, api.SpecStewardOptions{Base: "main", Critique: "on"})
	require.NoError(t, err)
	assert.Equal(t, rep.Findings, rep2.Findings)
	assert.Equal(t, rep.Drift, rep2.Drift)
	ledgerAfter, _, err := w.files().UserReadFile(".agents/.ledger/specs/001-overview.json", specMaxBytes)
	require.NoError(t, err)
	assert.Equal(t, string(ledgerBefore), string(ledgerAfter), "steward must not mutate .agents/.ledger on disk")

	// Explicit Model override is forwarded to the critique model factory (STWD-01).
	var gotModelRef string
	w.newModel = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
		gotModelRef = ref
		return &promptLLM{reply: `{"findings": []}`}, nil
	}
	_, err = w.StewardSpecs(ctx, api.SpecStewardOptions{Base: "main", Critique: "on", Model: "anthropic/claude-opus-4-6"})
	require.NoError(t, err)
	assert.Equal(t, "anthropic/claude-opus-4-6", gotModelRef)
}

// Proves STWD-01 & STWD-02: lost traceability drift anchors to changed code,
// and Frontier diff critique fails open on model errors or invalid JSON while
// preserving deterministic verify/impact findings.
func TestStewardCritiqueFailOpenAndLostDrift(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}

	w := openTest(t)
	ctx := context.Background()
	writeSpecs(t, w, map[string]string{
		"001-overview.md": "# 001. Overview\nStatus: approved\n- **OV-01** One store with 3 tills.\nDone when: tills run.\n",
	})
	writeTree(t, w, map[string]string{
		"internal/tills.go": "package internal\n\n// OV-01: three tills.\nfunc Open() {}\n",
	})
	_, err := w.ApproveSpec(ctx, ".agents/specs/001-overview.md", false)
	require.NoError(t, err)
	_, err = w.VerifySpec(ctx, ".agents/specs/001-overview.md", false, false)
	require.NoError(t, err)

	gitRun(t, w.Dir(), "init", "-q", "-b", "main")
	gitRun(t, w.Dir(), "add", "-A")
	gitRun(t, w.Dir(), "commit", "-q", "-m", "Base")

	// Remove OV-01 citation from code (lost traceability drift).
	writeTree(t, w, map[string]string{
		"internal/tills.go": "package internal\n\n// Removed citation.\nfunc Open() {}\n",
	})
	gitRun(t, w.Dir(), "add", "-A")
	gitRun(t, w.Dir(), "commit", "-q", "-m", "Drop citation")

	// Enable auto critique via tiers config, and test model error fail-open.
	w.setSettings(func(c *config.Config) {
		c.Tiers.Enabled = true
		c.Tiers.VerifyDiff = true
	})
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return &promptLLM{err: errors.New("rate limited")}, nil
	}

	rep, err := w.StewardSpecs(ctx, api.SpecStewardOptions{Base: "HEAD~1"})
	require.NoError(t, err)
	assert.False(t, rep.Summary.Passed)
	assert.Equal(t, 1, rep.Summary.DriftCount)
	assert.Equal(t, "lost", rep.Drift[0].Why)
	assert.Contains(t, rep.Problem, "rate limited")

	// Lost drift finding anchors to the changed code line in the diff.
	foundLost := false
	for _, f := range rep.Findings {
		if f.Code == "spec-drift" && f.RequirementID == "OV-01" {
			foundLost = true
			assert.Equal(t, "internal/tills.go", f.Path)
			assert.Equal(t, 3, f.Line)
			assert.True(t, f.InDiff)
		}
	}
	assert.True(t, foundLost)

	// Unparseable critique reply also fails open cleanly while preserving lost drift deterministically.
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return &promptLLM{reply: "not json at all"}, nil
	}
	rep, err = w.StewardSpecs(ctx, api.SpecStewardOptions{Base: "HEAD~1", Critique: "on"})
	require.NoError(t, err)
	assert.False(t, rep.Summary.Passed)
	assert.Equal(t, 1, rep.Summary.DriftCount, "read-only steward preserves lost drift on repeated runs")
	assert.Contains(t, rep.Problem, "couldn't be parsed")

	// Model creation error fails open cleanly.
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return nil, errors.New("no api key")
	}
	rep, err = w.StewardSpecs(ctx, api.SpecStewardOptions{Base: "HEAD~1", Critique: "on"})
	require.NoError(t, err)
	assert.Contains(t, rep.Problem, "no api key")

	// Empty Base inspects working-tree changes against HEAD without failing.
	writeTree(t, w, map[string]string{
		"internal/tills.go": "package internal\n\n// Working tree edit.\nfunc Open() {}\n",
	})
	rep, err = w.StewardSpecs(ctx, api.SpecStewardOptions{Critique: "off"})
	require.NoError(t, err)
	assert.Contains(t, rep.ChangedFiles, "internal/tills.go")
}

// Proves STWD-01: critique parser handles code fences, "No critical issues found.",
// invalid severities, and non-git workspaces gracefully.
func TestParseStewardCritiqueAndNonGit(t *testing.T) {
	diffIdx := specdoc.ParseUnifiedDiff("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n")

	f, ok := parseStewardCritique("No critical issues found.", diffIdx)
	assert.True(t, ok)
	assert.Empty(t, f)

	f, ok = parseStewardCritique("```json\n{\"findings\": [{\"path\": \"./a.go\", \"line\": 1, \"severity\": \"bogus\", \"requirement_id\": \"STWD-01\", \"message\": \"check nil\"}, {\"path\": \"a.go\", \"line\": 1, \"message\": \"   \"}]}\n```", diffIdx)
	require.True(t, ok)
	require.Len(t, f, 1)
	assert.Equal(t, "warning", f[0].Severity)
	assert.Equal(t, "a.go", f[0].Path)
	assert.True(t, f[0].InDiff)

	_, ok = parseStewardCritique("{bad", diffIdx)
	assert.False(t, ok)

	// Non-git workspace still runs verify + traceability cleanly.
	w := openTest(t)
	writeSpecs(t, w, map[string]string{
		"001-overview.md": "# 001. Overview\nStatus: approved\n- **OV-01** One store.\nDone when: works.\n",
	})
	rep, err := w.StewardSpecs(context.Background(), api.SpecStewardOptions{Base: "main", Paths: []string{".agents/specs/001-overview.md"}})
	require.NoError(t, err)
	assert.False(t, rep.Summary.Passed)
	assert.Equal(t, 1, rep.Summary.UntracedCount)
	assert.True(t, strings.Contains(rep.Summary.Text, "1 untraced"))

	// Helper edge cases (STWD-01, STWD-02).
	assert.Empty(t, cleanStewardPath(" . "))
	assert.Equal(t, "a/b.go", cleanStewardPath("./a//b.go"))
	assert.Contains(t, driftFindingMessage("001.md", api.SpecDrift{ID: "A-01", Why: "judged"}), "judged")
	assert.Contains(t, driftFindingMessage("001.md", api.SpecDrift{ID: "A-01", Why: "other"}), "other")
	assert.Equal(t, "A-01", impactRequirementID("search: A-01", map[string]bool{"A-01": true}))
	assert.Empty(t, impactRequirementID("Open", map[string]bool{"A-01": true}))
	p, l := bestEvidenceAnchor(nil, diffIdx, nil)
	assert.Empty(t, p)
	assert.Zero(t, l)
	p, l = bestEvidenceAnchor(&specdoc.Trace{Evidence: []specdoc.Evidence{
		{Path: "abc123", Kind: "commit"},
		{Path: "a.go", Line: 50, Kind: "code"},
	}}, diffIdx, map[string]bool{"a.go": true})
	assert.Equal(t, "a.go", p)
	assert.Equal(t, 50, l)

	// Deduplication and commit impact findings.
	st := stewardState{}
	appendImpactFindings("001.md", specdoc.Ledger{}, api.SpecImpact{
		Changes: []api.SpecChange{{ID: "A-01", Kind: "changed"}},
		Places:  []api.SpecPlace{{Path: "abc123", Kind: "commit", Why: "A-01", Text: "feat: A-01"}},
	}, diffIdx, nil, &st)
	require.Len(t, st.report.Findings, 1)
	assert.Empty(t, st.report.Findings[0].Path)
	assert.Contains(t, st.report.Findings[0].Message, "commit abc123")
	st.report.Findings = append(st.report.Findings, st.report.Findings[0])
	assert.Len(t, normalizeStewardFindings(st.report.Findings), 1)

	// Nil model from factory fails open cleanly.
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) { return nil, nil }
	_, _, _, problem := w.stewardCritique(context.Background(), "", "diff --git a/a.go b/a.go\n", diffIdx, "")
	assert.Equal(t, "frontier model unavailable", problem)
}
