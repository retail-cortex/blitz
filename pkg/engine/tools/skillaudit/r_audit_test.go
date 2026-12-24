// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package skillaudit

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRAuditRules(t *testing.T) {
	longLit := "https://internal.example.com/v1/analytics/dataset/exports"
	var longFnLines strings.Builder
	longFnLines.WriteString("big_fn <- function(x) {\n")
	for i := 0; i < 82; i++ {
		fmt.Fprintf(&longFnLines, "  x <- x + %d\n", i)
	}
	longFnLines.WriteString("  x\n}\n")

	cases := []struct {
		name     string
		files    map[string][]byte
		wantRule string
		wantHit  bool
	}{
		{
			name:     "library in package R directory",
			files:    map[string][]byte{"R/transform.R": []byte("library(dplyr)\n")},
			wantRule: "package-library-call",
			wantHit:  true,
		},
		{
			name:     "library in script outside R directory is allowed",
			files:    map[string][]byte{"scripts/run.R": []byte("library(dplyr)\n")},
			wantRule: "package-library-call",
			wantHit:  false,
		},
		{
			name:     "setwd flagged",
			files:    map[string][]byte{"R/io.R": []byte("setwd(\"/tmp/data\")\n")},
			wantRule: "unsafe-setwd",
			wantHit:  true,
		},
		{
			name:     "sapply flagged in package code",
			files:    map[string][]byte{"R/utils.R": []byte("res <- sapply(xs, mean)\n")},
			wantRule: "sapply-usage",
			wantHit:  true,
		},
		{
			name:     "1:length flagged",
			files:    map[string][]byte{"R/loop.R": []byte("for (i in 1:length(xs)) {}\n")},
			wantRule: "unsafe-seq",
			wantHit:  true,
		},
		{
			name:     "detectCores flagged",
			files:    map[string][]byte{"R/parallel.R": []byte("n <- parallel::detectCores()\n")},
			wantRule: "detect-cores",
			wantHit:  true,
		},
		{
			name:     "mirai daemons in package R directory",
			files:    map[string][]byte{"R/async.R": []byte("mirai::daemons(4)\n")},
			wantRule: "package-daemons-config",
			wantHit:  true,
		},
		{
			name:     "shorthand T/F flagged",
			files:    map[string][]byte{"R/flags.R": []byte("check <- function(x, na.rm = T) {\n  x\n}\n")},
			wantRule: "shorthand-bool",
			wantHit:  true,
		},
		{
			name:     "comment and string contents do not trigger code rules",
			files:    map[string][]byte{"R/safe.R": []byte("# library(dplyr) setwd(\"/tmp\")\nmsg <- \"1:length(x) sapply(a, b)\"\nx <- TRUE\n")},
			wantRule: "package-library-call",
			wantHit:  false,
		},
		{
			name:     "long function flagged",
			files:    map[string][]byte{"R/big.R": []byte(longFnLines.String())},
			wantRule: "long-function",
			wantHit:  true,
		},
		{
			name:     "monolithic file flagged",
			files:    map[string][]byte{"R/huge.R": []byte(strings.Repeat("x <- 1\n", 460))},
			wantRule: "monolithic-file",
			wantHit:  true,
		},
		{
			name: "deep nesting flagged",
			files: map[string][]byte{"R/nest.R": []byte(
				"f <- function(a) {\n  if (a) {\n    for (i in seq_len(a)) {\n      if (i > 1) {\n        if (i > 2) {\n          return(i)\n        }\n      }\n    }\n  }\n}\n",
			)},
			wantRule: "deep-nesting",
			wantHit:  true,
		},
		{
			name: "repeated long string literal",
			files: map[string][]byte{
				"R/a.R": []byte(fmt.Sprintf("url_a <- %q\n", longLit)),
				"R/b.R": []byte(fmt.Sprintf("url_b <- %q\n", longLit)),
			},
			wantRule: "dry-repeated-literal",
			wantHit:  true,
		},
		{
			name: "unscoped Sys.setenv in testthat file flagged",
			files: map[string][]byte{
				"tests/testthat/test-env.R": []byte("test_that(\"env\", {\n  Sys.setenv(API_URL = \"http://localhost\")\n  expect_equal(1, 1)\n})\n"),
			},
			wantRule: "test-unscoped-state",
			wantHit:  true,
		},
		{
			name: "if/else branching inside test_that flagged",
			files: map[string][]byte{
				"tests/testthat/test-branch.R": []byte("test_that(\"branch\", {\n  if (x > 0) {\n    expect_equal(x, 1)\n  } else {\n    expect_equal(x, 0)\n  }\n})\n"),
			},
			wantRule: "test-branching",
			wantHit:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep := runReport(t, memWorkspace{files: tc.files}, "r.audit")
			assert.Equal(t, "r.audit", rep.Analyzer)
			assert.Equal(t, tc.wantHit, hasRule(rep, tc.wantRule), "findings: %+v", rep.Findings)
		})
	}
}
