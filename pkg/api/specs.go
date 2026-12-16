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

package api

import "time"

// SpecSummary is one file of the project's specification (.agents/specs),
// as read: what spec_057_spec_driven's list shows (SDD-01).
type SpecSummary struct {
	// File is its name (001-overview.md); Path is it in the workspace.
	File string
	Path string
	// Number is its place in the order (0 for the index or an unnumbered file).
	Number int
	Title  string
	// Status is its Status: line ("" when there's none).
	Status    string
	DependsOn []int
	// Items counts its requirements with IDs.
	Items int
	// Errors and Warnings count what the checks without a model found.
	Errors   int
	Warnings int
	// OpenQuestions counts its open questions.
	OpenQuestions int
	// Approved reports that the ledger has its approval (SDD-11).
	Approved bool
	// Traced counts its requirements the work names (or the model found
	// implemented); Implemented those the model judged so; Changed those
	// added or changed since it was approved (SDD-10, SDD-12).
	Traced      int
	Implemented int
	Changed     int
	// Done: approved, unchanged, every requirement found in the work.
	// Next: the first in order not done whose dependencies are; BlockedBy:
	// the dependencies not done it waits for (SDD-32).
	Done      bool
	Next      bool
	BlockedBy []int
	// UnresolvedComments and BlockingComments count persisted review comments
	// in .agents/.ledger/ (Implements: REV-04).
	UnresolvedComments int
	BlockingComments   int
}

// SpecFinding is something a review found in a spec.
type SpecFinding struct {
	// Line is where (1-based; 0 for the whole spec).
	Line int
	// ID is the requirement it's about, if one.
	ID string
	// Severity is "error", "warning" or "info".
	Severity string
	// Code names the check (no-title, vague, …; "judged" for the model's).
	Code    string
	Message string
	// Judged marks the model's findings (SDD-03), not the checks'.
	Judged bool
}

// SpecReview is a spec's review: the checks' findings, and the model's
// when asked, with what it cost. Problem says why the model's review
// didn't come (the checks' findings are there all the same).
type SpecReview struct {
	Findings []SpecFinding
	CostUSD  float64
	Problem  string
}

// SpecRequirement is one requirement as traced (SDD-10, SDD-12): where it
// is in its spec, how it differs from what was approved, and its last
// verification.
type SpecRequirement struct {
	// Spec is its spec's file; Line its line there (0 when removed).
	Spec string
	ID   string
	Text string
	Line int
	// Change is "added" or "changed" since the spec was approved, or
	// "removed" (still in the approval, gone from the spec); "" otherwise.
	Change string
	// State is its last verification's: traced or untraced (the check
	// without a model), implemented, partial, missing or contradicted (the
	// model's, Judged); "" when never verified.
	State  string
	Judged bool
	Reason string
	// Stale reports that its text changed since it was verified.
	Stale      bool
	VerifiedAt time.Time
	Evidence   []SpecEvidence
}

// SpecEvidence is where a requirement was found: a file's line (code,
// test or doc) or a commit (Path is its hash).
type SpecEvidence struct {
	Path string
	Line int
	Kind string
	Text string
}

// SpecApproved is an approved spec: its text as written (Status:
// approved) and the diff kept of what changed since its last approval
// ("" when there was none).
type SpecApproved struct {
	Text string
	Diff string
}

// SpecDrift is an approved requirement that no longer holds (SDD-31):
// Why is "changed" (since approval), "lost" (no longer found in the work)
// or "judged" (the model said missing or contradicted).
type SpecDrift struct {
	ID  string
	Why string
}

// SpecVerification is a spec's verification: its requirements as found,
// (an approved spec's) those that drifted, and any unresolved blocking review
// comments (REV-04); with the model, what it cost, or (estimate) what it would
// cost and whether the model has a price.
type SpecVerification struct {
	Requirements     []SpecRequirement
	Drift            []SpecDrift
	BlockingComments []SpecComment
	CostUSD          float64
	EstimatedUSD     float64
	Priced           bool
	Problem          string
}

// SpecComment is a persisted inline review comment stored in .agents/.ledger/
// tied to a spec requirement ID and/or line range (Implements: REV-03, REV-04).
type SpecComment struct {
	ID            string
	Spec          string
	RequirementID string
	StartLine     int
	EndLine       int
	Snippet       string
	Body          string
	Author        string
	Blocking      bool
	Resolved      bool
	Resolution    string
	ResolvedBy    string
	CreatedAt     time.Time
	ResolvedAt    time.Time
}

// SpecCommentInput holds the fields required to add a persisted spec review
// comment (Implements: REV-03).
type SpecCommentInput struct {
	RequirementID string
	StartLine     int
	EndLine       int
	Snippet       string
	Body          string
	Author        string
	Blocking      bool
}

// SpecChange is a requirement that differs from its spec's approval: its
// kind (added, changed, removed) and its text then and now.
type SpecChange struct {
	ID   string
	Kind string
	Old  string
	New  string
}

// SpecRecorded is a saved change to an approved spec (SDD-20): what
// changed, the diff kept in the ledger, and the spec's text now that it
// says Status: changed ("" when nothing changed, or it said so already).
type SpecRecorded struct {
	Changes []SpecChange
	Diff    string
	Text    string
}

// SpecPlace is a place a change reaches: where a requirement was found,
// a use of a symbol it sits in, or a passage search found; Why says which.
type SpecPlace struct {
	Path string
	Line int
	Kind string
	Text string
	Why  string
}

// SpecSymbol is a declaration a changed requirement's work sits in, and
// how many uses of it were found.
type SpecSymbol struct {
	Name string
	Path string
	Line int
	Uses int
}

// SpecStep is one step of an impact report's fix, with the files it touches.
type SpecStep struct {
	Title  string
	Detail string
	Files  []string
}

// SpecConflict is another spec's requirement a change contradicts.
type SpecConflict struct {
	ID  string
	Why string
}

// SpecImpact is a change's impact on the work (SDD-20, SDD-21): the
// changes, the symbols and places they reach (found without a model), and
// with the model its summary, the steps to fix it and the conflicts, the
// report written, and what it cost (or, estimated, would cost).
type SpecImpact struct {
	Changes      []SpecChange
	Symbols      []SpecSymbol
	Places       []SpecPlace
	Summary      string
	Steps        []SpecStep
	Conflicts    []SpecConflict
	Report       string
	CostUSD      float64
	EstimatedUSD float64
	Priced       bool
	Problem      string
}

// SpecPlan is how a spec is implemented (SDD-30): its requirements not
// implemented yet, in order, the dependencies not done that it waits for,
// and the prompt that has an agent do it.
type SpecPlan struct {
	Pending   []SpecRequirement
	BlockedBy []int
	Prompt    string
}

// SpecStewardOptions configures a Spec-Aware PR Steward run (Implements: STWD-01).
type SpecStewardOptions struct {
	// Base is the git base ref to diff against (e.g. "origin/main" or "HEAD~1").
	// When empty, working-tree changes against HEAD are inspected.
	Base string
	// Paths restricts analysis to specific spec paths; empty inspects all numbered specs.
	Paths []string
	// Critique controls optional capped Frontier diff critique:
	// "" or "auto" runs when tiers.enabled && tiers.verify_diff is configured,
	// "on" always attempts it, and "off" disables it.
	Critique string
	// Model optionally overrides the Frontier critique model ("model" or "provider/model").
	Model string
}

// StewardFinding is one structured finding emitted by blitz spec steward,
// optionally anchored to a file and 1-based line in the PR diff
// (Implements: STWD-01, STWD-03).
type StewardFinding struct {
	// Source is "verify", "impact", or "critique".
	Source string `json:"source"`
	// Severity is "error", "warning", or "info".
	Severity string `json:"severity"`
	// Code classifies the finding (spec-drift, missing-traceability,
	// blocking-comment, impact-place, impact-touched, diff-critique).
	Code string `json:"code"`
	// Spec is the spec file name (e.g. "011-spec-pr-steward.md"), if applicable.
	Spec string `json:"spec,omitempty"`
	// RequirementID is the requirement ID (e.g. "STWD-01"), if applicable.
	RequirementID string `json:"requirement_id,omitempty"`
	// Path is the workspace-relative slash-separated file path, if anchored.
	Path string `json:"path,omitempty"`
	// Line is the 1-based right-side line number in Path (0 when not line-anchored).
	Line int `json:"line,omitempty"`
	// InDiff reports whether Path:Line falls on a valid right-side diff hunk line.
	InDiff bool `json:"in_diff"`
	// Message describes the finding.
	Message string `json:"message"`
}

// SpecStewardDrift records an approved requirement that drifted during a
// steward run (Implements: STWD-01, STWD-02).
type SpecStewardDrift struct {
	Spec string `json:"spec"`
	ID   string `json:"id"`
	Why  string `json:"why"`
}

// SpecStewardSummary aggregates counts and pass/fail status for a steward run
// (Implements: STWD-01, STWD-02).
type SpecStewardSummary struct {
	SpecsChecked     int    `json:"specs_checked"`
	ChangedFiles     int    `json:"changed_files"`
	Findings         int    `json:"findings"`
	Errors           int    `json:"errors"`
	Warnings         int    `json:"warnings"`
	DriftCount       int    `json:"drift_count"`
	UntracedCount    int    `json:"untraced_count"`
	BlockingComments int    `json:"blocking_comments"`
	ImpactPlaces     int    `json:"impact_places"`
	CritiqueFindings int    `json:"critique_findings"`
	CritiqueModel    string `json:"critique_model,omitempty"`
	Passed           bool   `json:"passed"`
	Text             string `json:"text"`
}

// SpecStewardReport is the structured JSON output of blitz spec steward
// (Implements: STWD-01, STWD-02).
type SpecStewardReport struct {
	Base         string             `json:"base,omitempty"`
	ChangedFiles []string           `json:"changed_files,omitempty"`
	Findings     []StewardFinding   `json:"findings"`
	Drift        []SpecStewardDrift `json:"drift"`
	Summary      SpecStewardSummary `json:"summary"`
	CostUSD      float64            `json:"cost_usd,omitempty"`
	Problem      string             `json:"problem,omitempty"`
}
