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
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	specdoc "github.com/retail-cortex/blitz/pkg/engine/specs"
	"github.com/retail-cortex/blitz/pkg/textutil"
	"google.golang.org/adk/v2/model"
)

// ErrInvalidBaseRef means the --base git reference passed to StewardSpecs does
// not resolve to a commit in the repository (Implements: STWD-01).
var ErrInvalidBaseRef = errors.New("invalid git base ref")

// Limits on the steward's optional capped Frontier diff critique, matching
// runtime.verifyDiff bounds so normal PR diffs stay compact (Implements: STWD-01).
const (
	stewardCritiqueMaxOutputTokens int32 = 600
	stewardDiffMaxBytes                  = 12 * 1024
	stewardContextMaxBytes               = 4 * 1024
	stewardMaxCritiqueFindings           = 12
)

// stewardCritiqueTimeout bounds one Frontier diff critique call (a variable for tests).
var stewardCritiqueTimeout = 30 * time.Second

// stewardCritiqueInstruction instructs the capped Frontier reviewer to return
// structured diff-anchored JSON findings (Implements: STWD-01).
const stewardCritiqueInstruction = `You are a Frontier code reviewer performing a capped spec-aware diff critique on a pull request.
Compare the numbered git diff (lines prefixed with "L<n>:") against the specification context.
Report only concrete bugs, logic flaws, race conditions, security issues, or missed/violated spec requirements.
Use the exact workspace-relative file path and 1-based right-side line number shown as "L<n>:" in the diff (or 0 if a finding has no specific diff line).
At most 12 findings, most serious first; return an empty findings array if no critical issues are found.
Reply with JSON only, no fences: {"findings": [{"path": "pkg/foo.go", "line": 42, "severity": "error|warning|info", "requirement_id": "OPT-01", "message": "concise description of the issue and fix"}]}`

type stewardState struct {
	report        api.SpecStewardReport
	specContext   strings.Builder
	untracedCount int
	blockingCount int
	impactCount   int
}

// StewardSpecs combines spec verification (traceability, drift, blocking
// comments), AST+LSP change-impact scanning, and optional capped Frontier diff
// critique into a deterministic, diff-anchored report (Implements: STWD-01, STWD-02).
func (w *Workspace) StewardSpecs(ctx context.Context, opts api.SpecStewardOptions) (api.SpecStewardReport, error) {
	base := strings.TrimSpace(opts.Base)
	diffText, err := w.stewardDiff(ctx, base)
	if err != nil {
		return api.SpecStewardReport{}, err
	}
	diffIdx := specdoc.ParseUnifiedDiff(diffText)
	changedFiles := diffIdx.Files()
	changedSet := make(map[string]bool, len(changedFiles))
	for _, f := range changedFiles {
		changedSet[f] = true
	}

	paths, explicitPaths, err := w.stewardSpecPaths(opts.Paths)
	if err != nil {
		return api.SpecStewardReport{}, err
	}

	st := stewardState{
		report: api.SpecStewardReport{
			Base:         base,
			ChangedFiles: changedFiles,
			Findings:     make([]api.StewardFinding, 0),
			Drift:        make([]api.SpecStewardDrift, 0),
		},
	}

	for _, p := range paths {
		if err := w.stewardInspectSpec(ctx, p, explicitPaths, diffIdx, changedSet, &st); err != nil {
			return api.SpecStewardReport{}, err
		}
	}

	if shouldRunStewardCritique(opts.Critique, w.settings()) && strings.TrimSpace(diffText) != "" {
		findings, served, cost, problem := w.stewardCritique(ctx, strings.TrimSpace(opts.Model), diffText, diffIdx, st.specContext.String())
		st.report.Findings = append(st.report.Findings, findings...)
		st.report.Summary.CritiqueFindings = len(findings)
		st.report.Summary.CritiqueModel = served
		st.report.CostUSD += cost
		st.report.Problem = problem
	}

	return finalizeStewardReport(&st, len(paths), len(changedFiles)), nil
}

func (w *Workspace) stewardInspectSpec(
	ctx context.Context,
	p string,
	explicitPaths bool,
	diffIdx specdoc.DiffIndex,
	changedSet map[string]bool,
	st *stewardState,
) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	file, text, err := w.readSpecFile(p)
	if err != nil {
		return err
	}
	s := specdoc.Parse(file, text)
	prevLedger, err := w.readLedger(file)
	if err != nil {
		return err
	}

	// Run read-only impact and verification scans so steward checks are
	// deterministic and never dirty .agents/.ledger/ on disk (Implements: STWD-01).
	im, err := w.ImpactSpec(ctx, p, false, false)
	if err != nil {
		return err
	}
	v, err := w.verifySpec(ctx, p, false, false, false)
	if err != nil {
		return err
	}

	specPath := path.Join(specdoc.Dir, file)
	enforceTrace := shouldEnforceTrace(explicitPaths, prevLedger, s, changedSet[specPath])
	appendVerifyFindings(file, specPath, enforceTrace, prevLedger, v, diffIdx, changedSet, st)
	touched := appendImpactFindings(file, prevLedger, im, diffIdx, changedSet, st)
	appendStewardSpecContext(&st.specContext, s, enforceTrace || touched > 0 || len(im.Changes) > 0)
	return nil
}

// shouldEnforceTrace enforces requirement ID traceability on approved/active
// specs, specs modified in this PR diff, or specs explicitly targeted (STWD-02).
func shouldEnforceTrace(explicit bool, ledger specdoc.Ledger, s specdoc.Spec, inDiff bool) bool {
	return explicit || ledger.Approved != nil || inDiff ||
		s.Status == "approved" || s.Status == "changed" || s.Status == "implemented"
}

func appendVerifyFindings(
	file, specPath string,
	enforceTrace bool,
	prevLedger specdoc.Ledger,
	v api.SpecVerification,
	diffIdx specdoc.DiffIndex,
	changedSet map[string]bool,
	st *stewardState,
) {
	reqByID := make(map[string]api.SpecRequirement, len(v.Requirements))
	for _, r := range v.Requirements {
		reqByID[r.ID] = r
	}

	lostOrJudged := map[string]bool{}
	for _, d := range v.Drift {
		st.report.Drift = append(st.report.Drift, api.SpecStewardDrift{Spec: file, ID: d.ID, Why: d.Why})
		if d.Why == "lost" || d.Why == "judged" {
			lostOrJudged[d.ID] = true
		}
		anchorPath, anchorLine := driftAnchor(specPath, d, reqByID[d.ID], prevLedger, diffIdx, changedSet)
		st.report.Findings = append(st.report.Findings, api.StewardFinding{
			Source:        "verify",
			Severity:      "error",
			Code:          "spec-drift",
			Spec:          file,
			RequirementID: d.ID,
			Path:          anchorPath,
			Line:          anchorLine,
			InDiff:        diffIdx.HasLine(anchorPath, anchorLine),
			Message:       driftFindingMessage(file, d),
		})
	}

	for _, c := range v.BlockingComments {
		st.blockingCount++
		target := cmp.Or(c.RequirementID, c.ID)
		st.report.Findings = append(st.report.Findings, api.StewardFinding{
			Source:        "verify",
			Severity:      "error",
			Code:          "blocking-comment",
			Spec:          file,
			RequirementID: c.RequirementID,
			Path:          specPath,
			Line:          c.StartLine,
			InDiff:        diffIdx.HasLine(specPath, c.StartLine),
			Message:       fmt.Sprintf("Unresolved blocking spec review comment (%s): %s", target, c.Body),
		})
	}

	if !enforceTrace {
		return
	}
	for _, r := range v.Requirements {
		if r.Change == "removed" || !isUntracedState(r.State) {
			continue
		}
		st.untracedCount++
		if lostOrJudged[r.ID] {
			continue
		}
		st.report.Findings = append(st.report.Findings, api.StewardFinding{
			Source:        "verify",
			Severity:      "error",
			Code:          "missing-traceability",
			Spec:          file,
			RequirementID: r.ID,
			Path:          specPath,
			Line:          r.Line,
			InDiff:        diffIdx.HasLine(specPath, r.Line),
			Message:       fmt.Sprintf("Requirement %s in %s has no code, test, or commit traceability.", r.ID, file),
		})
	}
}

func isUntracedState(state string) bool {
	return state == specdoc.Untraced || state == specdoc.Missing || state == specdoc.Contradicted
}

func appendImpactFindings(
	file string,
	prevLedger specdoc.Ledger,
	im api.SpecImpact,
	diffIdx specdoc.DiffIndex,
	changedSet map[string]bool,
	st *stewardState,
) int {
	changedIDs := make(map[string]bool, len(im.Changes))
	for _, ch := range im.Changes {
		changedIDs[ch.ID] = true
	}
	for _, pl := range im.Places {
		st.impactCount++
		reqID := impactRequirementID(pl.Why, changedIDs)
		f := api.StewardFinding{
			Source:        "impact",
			Severity:      "warning",
			Code:          "impact-place",
			Spec:          file,
			RequirementID: reqID,
		}
		if pl.Kind == "commit" {
			f.Message = fmt.Sprintf("Spec change in %s impacts commit %s (%s): %s", file, pl.Path, pl.Why, pl.Text)
		} else {
			f.Path = pl.Path
			f.Line = pl.Line
			f.InDiff = diffIdx.HasLine(pl.Path, pl.Line)
			f.Message = fmt.Sprintf("Spec change in %s impacts %s (%s): %s", file, pl.Path, pl.Why, pl.Text)
		}
		st.report.Findings = append(st.report.Findings, f)
	}

	// Surface approved requirements whose traced files were modified in the PR diff.
	touched := specdoc.Touched(prevLedger, changedSet)
	for _, id := range touched {
		st.impactCount++
		anchorPath, anchorLine := bestEvidenceAnchor(prevLedger.Items[id], diffIdx, changedSet)
		st.report.Findings = append(st.report.Findings, api.StewardFinding{
			Source:        "impact",
			Severity:      "info",
			Code:          "impact-touched",
			Spec:          file,
			RequirementID: id,
			Path:          anchorPath,
			Line:          anchorLine,
			InDiff:        diffIdx.HasLine(anchorPath, anchorLine),
			Message:       fmt.Sprintf("Modified code implements approved requirement %s (%s); verify behavior still matches spec.", id, file),
		})
	}
	return len(touched)
}

func finalizeStewardReport(st *stewardState, specsChecked, changedFiles int) api.SpecStewardReport {
	st.report.Findings = normalizeStewardFindings(st.report.Findings)
	slices.SortFunc(st.report.Drift, func(a, b api.SpecStewardDrift) int {
		return cmp.Or(strings.Compare(a.Spec, b.Spec), strings.Compare(a.ID, b.ID), strings.Compare(a.Why, b.Why))
	})

	sum := &st.report.Summary
	sum.SpecsChecked = specsChecked
	sum.ChangedFiles = changedFiles
	sum.Findings = len(st.report.Findings)
	sum.DriftCount = len(st.report.Drift)
	sum.UntracedCount = st.untracedCount
	sum.BlockingComments = st.blockingCount
	sum.ImpactPlaces = st.impactCount
	for _, f := range st.report.Findings {
		switch f.Severity {
		case "error":
			sum.Errors++
		case "warning":
			sum.Warnings++
		}
	}
	// Implements: STWD-02 — fail when spec drift, missing requirement ID
	// traceability, or unresolved blocking spec comments are detected.
	sum.Passed = sum.DriftCount == 0 && sum.UntracedCount == 0 && sum.BlockingComments == 0
	sum.Text = formatStewardSummary(*sum)
	return st.report
}

func (w *Workspace) stewardSpecPaths(requested []string) ([]string, bool, error) {
	if len(requested) > 0 {
		out := make([]string, len(requested))
		copy(out, requested)
		return out, true, nil
	}
	specs, err := w.ListSpecs()
	if err != nil {
		return nil, false, err
	}
	var out []string
	for _, s := range specs {
		if s.Number > 0 {
			out = append(out, s.Path)
		}
	}
	return out, false, nil
}

func (w *Workspace) stewardDiff(ctx context.Context, base string) (string, error) {
	if !w.inRepository(ctx) {
		return "", nil
	}
	if base != "" {
		if _, err := w.git(ctx, nil, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
			return "", fmt.Errorf("%w: %s", ErrInvalidBaseRef, base)
		}
		out, err := w.git(ctx, nil, "diff", "--no-color", "--unified=3", base+"...HEAD")
		if err != nil || len(bytes.TrimSpace(out)) == 0 {
			if fallback, ferr := w.git(ctx, nil, "diff", "--no-color", "--unified=3", base); ferr == nil && len(bytes.TrimSpace(fallback)) > 0 {
				return string(fallback), nil
			}
			if err != nil {
				return "", nil
			}
		}
		return string(out), nil
	}
	out, err := w.git(ctx, nil, "diff", "--no-color", "--unified=3", "HEAD")
	if err != nil {
		out, err = w.git(ctx, nil, "diff", "--no-color", "--unified=3")
		if err != nil {
			return "", nil
		}
	}
	return string(out), nil
}

func shouldRunStewardCritique(mode string, cfg *config.Config) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "on", "true":
		return true
	case "off", "false":
		return false
	default:
		return cfg != nil && cfg.Tiers.Enabled && cfg.Tiers.VerifyDiff
	}
}

func (w *Workspace) frontierModel(ctx context.Context, override string) (model.LLM, error) {
	cfg := w.settings()
	ref := strings.TrimSpace(override)
	if ref == "" {
		ref = frontierModelRef(cfg)
	}
	return w.newModel(ctx, cfg, ref)
}

func (w *Workspace) stewardCritique(ctx context.Context, modelOverride, diffText string, diffIdx specdoc.DiffIndex, specContext string) ([]api.StewardFinding, string, float64, string) {
	llm, err := w.frontierModel(ctx, modelOverride)
	if err != nil || llm == nil {
		if err != nil {
			return nil, "", 0, ModelErrorSummary(err, w.settings())
		}
		return nil, "", 0, "frontier model unavailable"
	}

	redact := w.secretRedactor().String
	var prompt strings.Builder
	if strings.TrimSpace(specContext) != "" {
		fmt.Fprintf(&prompt, "Specification context:\n%s\n\n", textutil.Ellipsize(redact(specContext), stewardContextMaxBytes))
	}
	fmt.Fprintf(&prompt, "Numbered git diff:\n%s", redact(specdoc.FormatNumberedDiff(diffText, stewardDiffMaxBytes)))

	cctx, cancel := context.WithTimeout(ctx, stewardCritiqueTimeout)
	defer cancel()
	reply, served, usage, err := runtime.AskCapped(cctx, llm, stewardCritiqueInstruction, prompt.String(), stewardCritiqueMaxOutputTokens)
	cost := 0.0
	if usage != nil {
		cost = w.engine.EstimateUsage(served, usage).CostUSD
		slog.Info("spec steward critique", "model", served, "input_tokens", usage.PromptTokenCount, "output_tokens", usage.CandidatesTokenCount)
	}
	if err != nil {
		return nil, served, cost, ModelErrorSummary(err, w.settings())
	}
	findings, ok := parseStewardCritique(reply, diffIdx)
	if !ok {
		return nil, served, cost, "the frontier diff critique reply couldn't be parsed"
	}
	return findings, served, cost, ""
}

func parseStewardCritique(reply string, diffIdx specdoc.DiffIndex) ([]api.StewardFinding, bool) {
	trimmed := strings.TrimSpace(reply)
	if trimmed == "" || strings.EqualFold(trimmed, "no critical issues found.") || strings.EqualFold(trimmed, "no critical issues found") {
		return nil, true
	}
	if i, j := strings.Index(trimmed, "{"), strings.LastIndex(trimmed, "}"); i >= 0 && j > i {
		trimmed = trimmed[i : j+1]
	}
	var got struct {
		Findings []struct {
			Path          string `json:"path"`
			Line          int    `json:"line"`
			Severity      string `json:"severity"`
			RequirementID string `json:"requirement_id"`
			Message       string `json:"message"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(trimmed), &got); err != nil {
		return nil, false
	}
	var out []api.StewardFinding
	for _, f := range got.Findings {
		msg := strings.TrimSpace(f.Message)
		if msg == "" || len(out) >= stewardMaxCritiqueFindings {
			continue
		}
		p := cleanStewardPath(f.Path)
		line := max(f.Line, 0)
		out = append(out, api.StewardFinding{
			Source:        "critique",
			Severity:      normalizeCritiqueSeverity(f.Severity),
			Code:          "diff-critique",
			RequirementID: strings.TrimSpace(f.RequirementID),
			Path:          p,
			Line:          line,
			InDiff:        p != "" && diffIdx.HasLine(p, line),
			Message:       msg,
		})
	}
	return out, true
}

func normalizeCritiqueSeverity(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "error", "warning", "info":
		return strings.ToLower(strings.TrimSpace(sev))
	default:
		return "warning"
	}
}

func cleanStewardPath(p string) string {
	p = strings.TrimSpace(filepath.ToSlash(p))
	p = strings.TrimPrefix(p, "./")
	if p == "" || p == "." {
		return ""
	}
	return path.Clean(p)
}

func driftAnchor(specPath string, d api.SpecDrift, req api.SpecRequirement, prev specdoc.Ledger, diffIdx specdoc.DiffIndex, changed map[string]bool) (string, int) {
	if d.Why == "lost" {
		if p, l := bestEvidenceAnchor(prev.Items[d.ID], diffIdx, changed); p != "" {
			return p, l
		}
	}
	return specPath, req.Line
}

func bestEvidenceAnchor(tr *specdoc.Trace, diffIdx specdoc.DiffIndex, changed map[string]bool) (string, int) {
	if tr == nil {
		return "", 0
	}
	fallbackPath, fallbackLine := "", 0
	for _, e := range tr.Evidence {
		if e.Kind == "commit" || e.Path == "" {
			continue
		}
		if diffIdx.HasLine(e.Path, e.Line) {
			return e.Path, e.Line
		}
		if changed[e.Path] && fallbackPath == "" {
			fallbackPath, fallbackLine = e.Path, e.Line
		}
	}
	return fallbackPath, fallbackLine
}

func driftFindingMessage(file string, d api.SpecDrift) string {
	switch d.Why {
	case "changed":
		return fmt.Sprintf("Requirement %s in %s changed since approval; update implementation and re-approve.", d.ID, file)
	case "lost":
		return fmt.Sprintf("Approved requirement %s (%s) is no longer traced in code, tests, or commits.", d.ID, file)
	case "judged":
		return fmt.Sprintf("Approved requirement %s (%s) was judged missing or contradicted.", d.ID, file)
	default:
		return fmt.Sprintf("Approved requirement %s (%s) drifted (%s).", d.ID, file, d.Why)
	}
}

func impactRequirementID(why string, changedIDs map[string]bool) string {
	if changedIDs[why] {
		return why
	}
	if rest, ok := strings.CutPrefix(why, "search: "); ok && changedIDs[rest] {
		return rest
	}
	return ""
}

func appendStewardSpecContext(b *strings.Builder, s specdoc.Spec, include bool) {
	if !include || len(s.Items) == 0 || b.Len() >= stewardContextMaxBytes {
		return
	}
	fmt.Fprintf(b, "- %s (%s):\n", s.File, s.Title)
	for _, it := range s.Items {
		fmt.Fprintf(b, "  - %s: %s\n", it.ID, it.Text)
	}
}

func severityRank(sev string) int {
	switch sev {
	case "error":
		return 0
	case "warning":
		return 1
	default:
		return 2
	}
}

func normalizeStewardFindings(in []api.StewardFinding) []api.StewardFinding {
	slices.SortFunc(in, func(a, b api.StewardFinding) int {
		return cmp.Or(
			cmp.Compare(severityRank(a.Severity), severityRank(b.Severity)),
			strings.Compare(a.Path, b.Path),
			cmp.Compare(a.Line, b.Line),
			strings.Compare(a.Source, b.Source),
			strings.Compare(a.Code, b.Code),
			strings.Compare(a.RequirementID, b.RequirementID),
			strings.Compare(a.Message, b.Message),
		)
	})
	out := make([]api.StewardFinding, 0, len(in))
	for _, f := range in {
		if len(out) > 0 && out[len(out)-1] == f {
			continue
		}
		out = append(out, f)
	}
	return out
}

func formatStewardSummary(s api.SpecStewardSummary) string {
	if s.Passed {
		return fmt.Sprintf("Spec steward passed: %d spec(s) checked, %d changed file(s), %d finding(s).", s.SpecsChecked, s.ChangedFiles, s.Findings)
	}
	var reasons []string
	if s.DriftCount > 0 {
		reasons = append(reasons, fmt.Sprintf("%d drift", s.DriftCount))
	}
	if s.UntracedCount > 0 {
		reasons = append(reasons, fmt.Sprintf("%d untraced", s.UntracedCount))
	}
	if s.BlockingComments > 0 {
		reasons = append(reasons, fmt.Sprintf("%d blocking comment(s)", s.BlockingComments))
	}
	return fmt.Sprintf("Spec steward failed (%s): %d spec(s) checked, %d changed file(s), %d finding(s).",
		strings.Join(reasons, ", "), s.SpecsChecked, s.ChangedFiles, s.Findings)
}
