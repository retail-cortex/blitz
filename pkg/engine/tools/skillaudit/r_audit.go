// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package skillaudit

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

var (
	rFnStartRE       = regexp.MustCompile(`^([A-Za-z.][A-Za-z0-9_.]*)\s*(?:<-|=)\s*(?:function|\\)\s*\(`)
	rLibraryCallRE   = regexp.MustCompile(`\b(?:library|require)\s*\(`)
	rSetwdRE         = regexp.MustCompile(`\bsetwd\s*\(`)
	rSapplyRE        = regexp.MustCompile(`\bsapply\s*\(`)
	rUnsafeSeqRE     = regexp.MustCompile(`\b1\s*:\s*(?:length|nrow|ncol|NROW|NCOL)\s*\(`)
	rDetectCoresRE   = regexp.MustCompile(`\b(?:parallel::)?detectCores\s*\(`)
	rPkgDaemonsRE    = regexp.MustCompile(`\b(?:mirai::daemons|future::plan)\s*\(`)
	rShorthandBoolRE = regexp.MustCompile(`(?:<-|=|,|\()\s*(?:T|F)\s*(?:,|\)|$)`)
	rTestThatRE      = regexp.MustCompile(`\btest_that\s*\(`)
	rControlIfElseRE = regexp.MustCompile(`\bif\s*\(|\belse\b`)
	rUnscopedStateRE = regexp.MustCompile(`\b(?:Sys\.setenv|options)\s*\(`)
)

func runRAudit(ctx context.Context, ws WorkspaceReader, opts auditOptions) (Report, error) {
	files, err := collectFiles(ctx, ws, opts.root, ".r")
	if err != nil {
		return Report{}, err
	}
	rep := Report{Analyzer: "r.audit", Root: opts.root}
	var fc findingCollector
	lits := newLiteralTracker()

	for _, rel := range files {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		src, skipped, err := readLimited(ws, rel)
		if err != nil || skipped {
			continue
		}
		rep.FilesScanned++
		auditRFile(rel, string(src), opts, &fc, lits)
	}

	lits.emit(&fc)
	rep.Findings = fc.findings
	rep.Truncated = fc.truncated
	return rep, nil
}

func auditRFile(rel, src string, opts auditOptions, fc *findingCollector, lits *literalTracker) {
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
			Message:  fmt.Sprintf("file has %d lines (limit %d); consider splitting into focused R modules", len(lines), maxLines),
		})
	}

	isTestFile := strings.HasPrefix(rel, "tests/") || strings.Contains(rel, "/tests/")
	isPkgSource := !isTestFile && (strings.HasPrefix(rel, "R/") || strings.Contains(rel, "/R/"))

	braceDepth := 0
	deepReported := false
	type fnTrack struct {
		name      string
		startLine int
		baseDepth int
	}
	var curFn *fnTrack
	inTestThat := false
	testThatDepth := 0
	testBranchReported := false

	for idx, raw := range lines {
		lineNum := idx + 1
		code, stringsInLine := scanRLine(raw)
		for _, lit := range stringsInLine {
			lits.record(lit, rel, lineNum)
		}
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}

		if isPkgSource && hasStandaloneCall(code, rLibraryCallRE) {
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "package-library-call",
				Severity: "warn",
				Message:  "avoid library()/require() in R/ package code; declare Imports in DESCRIPTION and use pkg::fn() or @importFrom",
			})
		}
		if hasStandaloneCall(code, rSetwdRE) {
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "unsafe-setwd",
				Severity: "warn",
				Message:  "avoid setwd(); use here::here() for projects or system.file() for package assets",
			})
		}
		if !isTestFile && hasStandaloneCall(code, rSapplyRE) {
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "sapply-usage",
				Severity: "info",
				Message:  "avoid sapply() due to inconsistent return types; use vapply() for type-safe output",
			})
		}
		if rUnsafeSeqRE.MatchString(code) {
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "unsafe-seq",
				Severity: "warn",
				Message:  "1:length(x) fails on empty inputs; use seq_along(x) or seq_len(n)",
			})
		}
		if hasStandaloneCall(code, rDetectCoresRE) {
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "detect-cores",
				Severity: "warn",
				Message:  "avoid hardcoded detectCores(); respect CRAN 2-core limits and let callers configure workers",
			})
		}
		if isPkgSource && rPkgDaemonsRE.MatchString(code) {
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "package-daemons-config",
				Severity: "warn",
				Message:  "do not configure mirai::daemons() or future::plan() inside package code; leave worker setup to the caller",
			})
		}
		if rShorthandBoolRE.MatchString(trimmed) {
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "shorthand-bool",
				Severity: "info",
				Message:  "use TRUE/FALSE instead of T/F shorthand, which can be shadowed by variables",
			})
		}
		if isTestFile && hasStandaloneCall(code, rUnscopedStateRE) {
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "test-unscoped-state",
				Severity: "info",
				Message:  "avoid bare Sys.setenv()/options() in tests; use withr::local_envvar() or withr::local_options() for automatic teardown",
			})
		}
		if isTestFile && !inTestThat && rTestThatRE.MatchString(code) {
			inTestThat = true
			testThatDepth = braceDepth
			testBranchReported = false
		}
		if isTestFile && inTestThat && !testBranchReported && rControlIfElseRE.MatchString(trimmed) {
			testBranchReported = true
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "test-branching",
				Severity: "info",
				Message:  "if/else branching inside test_that(); prefer patrick::with_parameters_test_that() or separate test_that() blocks",
			})
		}

		if curFn == nil {
			if m := rFnStartRE.FindStringSubmatch(trimmed); m != nil {
				curFn = &fnTrack{name: m[1], startLine: lineNum, baseDepth: braceDepth}
			}
		}

		braceDepth += strings.Count(code, "{") - strings.Count(code, "}")
		if braceDepth < 0 {
			braceDepth = 0
		}
		if braceDepth >= 5 && !deepReported {
			deepReported = true
			fc.add(Finding{
				File:     rel,
				Line:     lineNum,
				Rule:     "deep-nesting",
				Severity: "warn",
				Message:  "brace nesting depth >= 5; consider early returns or helper functions",
			})
		}
		if curFn != nil && braceDepth <= curFn.baseDepth && strings.Contains(code, "}") {
			if length := lineNum - curFn.startLine + 1; length > 80 {
				fc.add(Finding{
					File:     rel,
					Line:     curFn.startLine,
					Rule:     "long-function",
					Severity: "warn",
					Message:  fmt.Sprintf("function %s is %d lines (limit 80)", curFn.name, length),
				})
			}
			curFn = nil
		}
		if inTestThat && braceDepth <= testThatDepth && strings.Contains(code, "}") {
			inTestThat = false
		}
	}
}

// hasStandaloneCall ensures a matched function call is not an object field ($fn) or namespaced call (pkg::fn)
// when the regex itself targets an unqualified symbol.
func hasStandaloneCall(code string, re *regexp.Regexp) bool {
	for _, loc := range re.FindAllStringIndex(code, -1) {
		idx := loc[0]
		if idx > 0 {
			prev := code[idx-1]
			if prev == ':' || prev == '$' || prev == '@' {
				continue
			}
		}
		return true
	}
	return false
}

// scanRLine strips # comments and replaces string literal contents with spaces so
// regex checks never fire on comments or string text, while returning extracted literals.
func scanRLine(raw string) (string, []string) {
	var code strings.Builder
	var lits []string
	code.Grow(len(raw))

	inQuote := byte(0)
	escaped := false
	var lit strings.Builder

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inQuote != 0 {
			if escaped {
				lit.WriteByte(c)
				escaped = false
				code.WriteByte(' ')
				continue
			}
			if c == '\\' {
				lit.WriteByte(c)
				escaped = true
				code.WriteByte(' ')
				continue
			}
			if c == inQuote {
				lits = append(lits, lit.String())
				lit.Reset()
				inQuote = 0
				code.WriteByte(c)
				continue
			}
			lit.WriteByte(c)
			code.WriteByte(' ')
			continue
		}

		if c == '#' {
			break
		}
		if c == '"' || c == '\'' {
			inQuote = c
			code.WriteByte(c)
			continue
		}
		code.WriteByte(c)
	}
	return code.String(), lits
}
