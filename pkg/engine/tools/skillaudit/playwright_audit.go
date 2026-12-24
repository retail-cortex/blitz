// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package skillaudit

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
)

type pwLineRule struct {
	re       *regexp.Regexp
	rule     string
	severity string
	message  string
}

var (
	pwImportRE      = regexp.MustCompile(`@playwright/test`)
	pwTestStartRE   = regexp.MustCompile(`\btest\s*\(`)
	pwControlIfElse = regexp.MustCompile(`\bif\s*\(|\belse\b`)
	pwLineRules     = []pwLineRule{
		{
			re:       regexp.MustCompile(`\.\s*waitForTimeout\s*\(`),
			rule:     "playwright-wait-timeout",
			severity: "warn",
			message:  "avoid waitForTimeout() hard sleeps; rely on web-first expect(locator) auto-waiting or page.waitForResponse()",
		},
		{
			re:       regexp.MustCompile(`\b(?:test|it|describe)\s*\.\s*only\s*\(|\btest\.describe\.only\s*\(`),
			rule:     "playwright-focused-test",
			severity: "warn",
			message:  "remove .only() focus before committing so the full Playwright suite runs in CI",
		},
		{
			re:       regexp.MustCompile(`\.\s*pause\s*\(\s*\)`),
			rule:     "playwright-page-pause",
			severity: "warn",
			message:  "remove page.pause() interactive debugger call; it hangs headless CI runs",
		},
		{
			re:       regexp.MustCompile(`\.\s*locator\s*\(\s*["'` + "`" + `](?:xpath=|//|[.#][A-Za-z0-9_-]+\s*>\s*|[^"'` + "`" + `]*:nth-child\()`),
			rule:     "playwright-fragile-locator",
			severity: "info",
			message:  "fragile XPath or structural CSS locator; prefer getByRole(), getByLabel(), getByText(), or getByTestId()",
		},
	}
)

func runPlaywrightAudit(ctx context.Context, ws WorkspaceReader, opts auditOptions) (Report, error) {
	files, err := collectFiles(ctx, ws, opts.root, ".ts", ".tsx", ".js", ".mjs")
	if err != nil {
		return Report{}, err
	}
	rep := Report{Analyzer: "playwright.audit", Root: opts.root}
	var fc findingCollector
	lits := newLiteralTracker()

	for _, rel := range files {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		if strings.HasSuffix(rel, ".d.ts") {
			continue
		}
		src, skipped, err := readLimited(ws, rel)
		if err != nil || skipped {
			continue
		}
		content := string(src)
		if !isPlaywrightFile(rel, content) {
			continue
		}
		rep.FilesScanned++
		auditPlaywrightFile(rel, content, opts, &fc, lits)
	}

	lits.emit(&fc)
	rep.Findings = fc.findings
	rep.Truncated = fc.truncated
	return rep, nil
}

func isPlaywrightFile(rel, src string) bool {
	base := strings.ToLower(path.Base(rel))
	slash := strings.ToLower(rel)
	if strings.HasPrefix(base, "playwright.config.") {
		return true
	}
	if strings.HasPrefix(slash, "e2e/") || strings.Contains(slash, "/e2e/") ||
		strings.HasPrefix(slash, "playwright/") || strings.Contains(slash, "/playwright/") {
		return true
	}
	return pwImportRE.MatchString(src)
}

func auditPlaywrightFile(rel, src string, opts auditOptions, fc *findingCollector, lits *literalTracker) {
	lines := strings.Split(src, "\n")
	maxLines := 450
	if opts.maxLines > 0 {
		maxLines = opts.maxLines
	}
	if len(lines) > maxLines {
		fc.add(Finding{
			File:     rel,
			Line:     1,
			Rule:     "monolithic-file",
			Severity: "warn",
			Message:  fmt.Sprintf("spec file has %d lines (limit %d); split into focused flow specs or fixtures", len(lines), maxLines),
		})
	}

	var st pwBlockState
	for idx, raw := range lines {
		st.scanLine(rel, idx+1, raw, fc, lits)
	}
}

type pwBlockState struct {
	braceDepth     int
	inTest         bool
	testDepth      int
	branchReported bool
}

func (st *pwBlockState) scanLine(rel string, lineNum int, raw string, fc *findingCollector, lits *literalTracker) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "//") {
		return
	}
	for _, lr := range pwLineRules {
		if lr.re.MatchString(raw) {
			fc.add(Finding{File: rel, Line: lineNum, Rule: lr.rule, Severity: lr.severity, Message: lr.message})
		}
	}
	if !st.inTest && pwTestStartRE.MatchString(raw) {
		st.inTest = true
		st.testDepth = st.braceDepth
		st.branchReported = false
	}
	if st.inTest && !st.branchReported && pwControlIfElse.MatchString(trimmed) {
		st.branchReported = true
		fc.add(Finding{
			File:     rel,
			Line:     lineNum,
			Rule:     "test-branching",
			Severity: "info",
			Message:  "if/else branching inside Playwright test; prefer deterministic state setup and parameterized test loops",
		})
	}
	for _, m := range tsQuotedRE.FindAllString(raw, -1) {
		if len(m) >= 2 {
			lits.record(m[1:len(m)-1], rel, lineNum)
		}
	}
	st.advanceDepth(raw)
}

func (st *pwBlockState) advanceDepth(raw string) {
	st.braceDepth += strings.Count(raw, "{") - strings.Count(raw, "}")
	if st.braceDepth < 0 {
		st.braceDepth = 0
	}
	if st.inTest && st.braceDepth <= st.testDepth && strings.Contains(raw, "}") {
		st.inTest = false
	}
}
