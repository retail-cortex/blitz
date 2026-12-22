// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package graph

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func indexNodesByID(t *testing.T, nodes []Node) map[string]Node {
	t.Helper()
	out := make(map[string]Node, len(nodes))
	for _, n := range nodes {
		out[n.ID] = n
	}
	return out
}

func hasGraphEdge(t *testing.T, edges []Edge, want Edge) bool {
	t.Helper()
	for _, e := range edges {
		if e.SourceID == want.SourceID &&
			e.TargetID == want.TargetID &&
			e.Relation == want.Relation &&
			(want.Confidence == "" || e.Confidence == want.Confidence) {
			return true
		}
	}
	return false
}

func TestExtractRScriptsAndLibraries(t *testing.T) {
	tests := []struct {
		name           string
		doc            DocInput
		wantNodes      map[string]Kind
		wantLines      map[string]int
		forbidNodeIDs  []string
		wantEdges      []Edge
		forbidEdgeTgts []string
	}{
		{
			name: "functions classes libraries namespaces box source data paths and specs",
			doc: DocInput{
				Source: "files",
				Ref:    "R/model.R",
				Text: strings.Join([]string{
					"# Implements STAT-01 for regression modeling",
					`library(dplyr)`,
					`library("ggplot2", warn.conflicts = FALSE)`,
					`library(package = "data.table", quietly = TRUE)`,
					`library(character.only = TRUE, package = "scales")`,
					`library(dynamic_pkg, character.only = TRUE)`,
					`library(quietly = TRUE)`,
					`require('MASS', quietly = TRUE)`,
					`if (requireNamespace("jsonlite", quietly = TRUE)) NULL`,
					`source("helpers.R")`,
					`sys.source("../shared/init.R", envir = env)`,
					`box::use(tidyr[pivot_longer, pivot_wider], stats)`,
					`box::use(`,
					`  p = purrr[map],`,
					`  ./local_mod[clean],`,
					`  modpkg/sub[run]`,
					`)`,
					`setClass("ModelSpec", slots = c(formula = "character"))`,
					`Tracker <- R6::R6Class("Tracker", public = list(x = 1))`,
					`Metric <- R6Class(classname = "Metric")`,
					`Range <- S7::new_class("Range")`,
					`fit_model <- function(df) {`,
					`  msg <- "ignore std::vector and # fake::pkg"`,
					`  raw <- readRDS("../data/train.rds") # comment::ignored`,
					`  load("../data/state.RData")`,
					`  stats::lm(y ~ x, data = df)`,
					`  utils:::capture.output(df)`,
					"  rlang::`%||%`(df, raw)",
					`}`,
					`clean.data = function(x) x`,
					`add_one <- \(x) x + 1`,
					`.hidden_helper <- function() NULL`,
				}, "\n"),
			},
			wantNodes: map[string]Kind{
				"file:R/model.R":        KindFile,
				"spec:STAT-01":          KindSpec,
				"file:R/helpers.R":      KindFile,
				"file:shared/init.R":    KindFile,
				"file:R/local_mod.R":    KindFile,
				"file:data/train.rds":   KindFile,
				"file:data/state.RData": KindFile,
				"sym:ModelSpec":         KindType,
				"sym:Tracker":           KindType,
				"sym:Metric":            KindType,
				"sym:Range":             KindType,
				"sym:fit_model":         KindFunc,
				"sym:clean.data":        KindFunc,
				"sym:add_one":           KindFunc,
				"sym:.hidden_helper":    KindFunc,
			},
			wantLines: map[string]int{
				"sym:ModelSpec":      18,
				"sym:Tracker":        19,
				"sym:Metric":         20,
				"sym:Range":          21,
				"sym:fit_model":      22,
				"sym:clean.data":     30,
				"sym:add_one":        31,
				"sym:.hidden_helper": 32,
			},
			wantEdges: []Edge{
				{SourceID: "file:R/model.R", TargetID: "spec:STAT-01", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:dplyr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:ggplot2", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:data.table", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:scales", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:MASS", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:jsonlite", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:box", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:tidyr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:stats", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:purrr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:modpkg", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:R6", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:S7", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:utils", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "pkg:rlang", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "file:R/helpers.R", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "file:shared/init.R", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "file:R/local_mod.R", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "file:data/train.rds", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "file:data/state.RData", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "sym:ModelSpec", Relation: RelDefines, Confidence: ConfExtracted},
				{SourceID: "file:R/model.R", TargetID: "sym:fit_model", Relation: RelDefines, Confidence: ConfExtracted},
			},
			forbidEdgeTgts: []string{
				"pkg:dynamic_pkg",
				"pkg:quietly",
				"pkg:character.only",
				"pkg:std",
				"pkg:fake",
				"pkg:comment",
			},
		},
		{
			name: "rprofile with quoted paths and external root scoping",
			doc: DocInput{
				Source:  "files",
				Ref:     "/ext/rproj/.Rprofile",
				RootDir: "/ext/rproj",
				RelPath: ".Rprofile",
				Text: strings.Join([]string{
					`source("renv/activate.R")`,
					`x <- readRDS("cache/weights.RDA")`,
					`boot_env <- function() knitr::knit("docs/report.Rnw")`,
				}, "\n"),
			},
			wantNodes: map[string]Kind{
				"file:/ext/rproj/.Rprofile":         KindFile,
				"file:/ext/rproj/renv/activate.R":   KindFile,
				"file:/ext/rproj/cache/weights.RDA": KindFile,
				"file:/ext/rproj/docs/report.Rnw":   KindFile,
				"sym:ext:/ext/rproj::boot_env":      KindFunc,
			},
			wantEdges: []Edge{
				{SourceID: "file:/ext/rproj/.Rprofile", TargetID: "file:/ext/rproj/renv/activate.R", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:/ext/rproj/.Rprofile", TargetID: "file:/ext/rproj/cache/weights.RDA", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:/ext/rproj/.Rprofile", TargetID: "file:/ext/rproj/docs/report.Rnw", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:/ext/rproj/.Rprofile", TargetID: "pkg:ext:/ext/rproj::knitr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:/ext/rproj/.Rprofile", TargetID: "sym:ext:/ext/rproj::boot_env", Relation: RelDefines, Confidence: ConfExtracted},
			},
		},
		{
			name: "skips oversized lines",
			doc: DocInput{
				Source: "files",
				Ref:    "R/big.R",
				Text:   "skipped_fn <- function() { \"" + strings.Repeat("x", 4100) + "\" }\nkept_fn <- function() 1\n",
			},
			wantNodes: map[string]Kind{
				"file:R/big.R": KindFile,
				"sym:kept_fn":  KindFunc,
			},
			forbidNodeIDs: []string{"sym:skipped_fn"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges := ExtractDoc(tc.doc)
			nodeMap := indexNodesByID(t, nodes)

			for id, kind := range tc.wantNodes {
				n, ok := nodeMap[id]
				require.True(t, ok, "missing node %s", id)
				assert.Equal(t, kind, n.Kind, "kind mismatch for %s", id)
			}
			for id, line := range tc.wantLines {
				assert.Equal(t, line, nodeMap[id].Line, "line mismatch for %s", id)
			}
			for _, id := range tc.forbidNodeIDs {
				assert.NotContains(t, nodeMap, id)
			}
			for _, want := range tc.wantEdges {
				assert.True(t, hasGraphEdge(t, edges, want), "missing edge %+v", want)
			}
			for _, forbiddenTgt := range tc.forbidEdgeTgts {
				for _, e := range edges {
					assert.NotEqual(t, forbiddenTgt, e.TargetID, "unexpected edge %+v", e)
				}
			}
		})
	}
}

func TestExtractRDescriptionAndNamespace(t *testing.T) {
	tests := []struct {
		name           string
		doc            DocInput
		wantNodes      map[string]Kind
		wantLines      map[string]int
		wantEdges      []Edge
		forbidEdgeTgts []string
	}{
		{
			name: "DESCRIPTION with folded multiline Depends Imports Suggests LinkingTo",
			doc: DocInput{
				Source: "files",
				Ref:    "pkg/DESCRIPTION",
				Text: strings.Join([]string{
					"Package: retailstats",
					"Title: Retail Statistical Models",
					"Version: 0.2.0",
					"Depends:",
					"    R (>= 4.1.0),",
					"    methods",
					"Imports:",
					"    dplyr (>= 1.1.0),",
					"    ggplot2,",
					"    retailstats,",
					"    tidyr (>= 1.3.0)",
					"Suggests:",
					"    testthat (>= 3.0.0),",
					"    knitr, rmarkdown",
					"LinkingTo: Rcpp (>= 1.0.0), RcppArmadillo",
				}, "\r\n"),
			},
			wantNodes: map[string]Kind{
				"file:pkg/DESCRIPTION": KindFile,
				"pkg:retailstats":      KindPackage,
			},
			wantLines: map[string]int{
				"pkg:retailstats": 1,
			},
			wantEdges: []Edge{
				{SourceID: "pkg:retailstats", TargetID: "file:pkg/DESCRIPTION", Relation: RelDefines, Confidence: ConfExtracted},
				{SourceID: "file:pkg/DESCRIPTION", TargetID: "pkg:methods", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/DESCRIPTION", TargetID: "pkg:dplyr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/DESCRIPTION", TargetID: "pkg:ggplot2", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/DESCRIPTION", TargetID: "pkg:tidyr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/DESCRIPTION", TargetID: "pkg:testthat", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/DESCRIPTION", TargetID: "pkg:knitr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/DESCRIPTION", TargetID: "pkg:rmarkdown", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/DESCRIPTION", TargetID: "pkg:Rcpp", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/DESCRIPTION", TargetID: "pkg:RcppArmadillo", Relation: RelImports, Confidence: ConfExtracted},
			},
			forbidEdgeTgts: []string{"pkg:R", "pkg:retailstats"},
		},
		{
			name: "non-R DESCRIPTION without Package falls back to plain file node",
			doc: DocInput{
				Source: "files",
				Ref:    "docs/DESCRIPTION",
				Text:   "This is a plain text description file without DCF package metadata.\n",
			},
			wantNodes: map[string]Kind{
				"file:docs/DESCRIPTION": KindFile,
			},
		},
		{
			name: "NAMESPACE with import importFrom export multiline and comments",
			doc: DocInput{
				Source: "files",
				Ref:    "pkg/NAMESPACE",
				Text: strings.Join([]string{
					"# Generated by roxygen2: do not edit by hand",
					`export(fit_model, "predict.model")`,
					`S3method(print, model_result)`,
					`import(dplyr)`,
					`import(tidyr, except = c(extract, smiths))`,
					`importFrom(`,
					`  ggplot2,`,
					`  ggplot,`,
					`  aes`,
					`)`,
					`importFrom("rlang", ".data")`,
					`importClassesFrom(Matrix, dgCMatrix)`,
					`useDynLib(retailstats, .registration = TRUE)`,
				}, "\n"),
			},
			wantNodes: map[string]Kind{
				"file:pkg/NAMESPACE": KindFile,
			},
			wantEdges: []Edge{
				{SourceID: "file:pkg/NAMESPACE", TargetID: "sym:fit_model", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:pkg/NAMESPACE", TargetID: "sym:predict.model", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:pkg/NAMESPACE", TargetID: "pkg:dplyr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/NAMESPACE", TargetID: "pkg:tidyr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/NAMESPACE", TargetID: "pkg:ggplot2", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/NAMESPACE", TargetID: "pkg:rlang", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:pkg/NAMESPACE", TargetID: "pkg:Matrix", Relation: RelImports, Confidence: ConfExtracted},
			},
			forbidEdgeTgts: []string{"pkg:retailstats", "pkg:extract"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges := ExtractDoc(tc.doc)
			nodeMap := indexNodesByID(t, nodes)

			for id, kind := range tc.wantNodes {
				n, ok := nodeMap[id]
				require.True(t, ok, "missing node %s", id)
				assert.Equal(t, kind, n.Kind)
			}
			for id, line := range tc.wantLines {
				assert.Equal(t, line, nodeMap[id].Line)
			}
			for _, want := range tc.wantEdges {
				assert.True(t, hasGraphEdge(t, edges, want), "missing edge %+v", want)
			}
			for _, forbiddenTgt := range tc.forbidEdgeTgts {
				for _, e := range edges {
					assert.NotEqual(t, forbiddenTgt, e.TargetID, "unexpected edge %+v", e)
				}
			}
		})
	}
}

func TestExtractRMarkdownQuartoAndIRkernelNotebook(t *testing.T) {
	tests := []struct {
		name          string
		doc           DocInput
		wantNodes     map[string]Kind
		wantLines     map[string]int
		forbidNodeIDs []string
		wantEdges     []Edge
	}{
		{
			name: "Rmd with markdown headings links specs and R chunks with line offsets",
			doc: DocInput{
				Source: "files",
				Ref:    "reports/sales.Rmd",
				Text: strings.Join([]string{
					"# Sales Report",
					"",
					"Implements RPT-01. See [schema](../db/schema.sql) and [input](../data/sales.csv).",
					"",
					"```{r setup, include=FALSE}",
					"library(dplyr)",
					`source("../R/prep.R")`,
					"```",
					"",
					"## Modeling",
					"",
					"```python",
					"def ignored_py_fn():",
					"    pass",
					"```",
					"",
					"```r",
					"# RPT-01 model fit",
					"fit_sales <- function(df) {",
					`  readRDS("../data/model.rds")`,
					`  read.csv("../data/sales.csv")`,
					"  stats::lm(y ~ x, data = df)",
					"}",
					"```",
				}, "\n"),
			},
			wantNodes: map[string]Kind{
				"file:reports/sales.Rmd":             KindFile,
				"sec:reports/sales.Rmd#sales-report": KindSection,
				"sec:reports/sales.Rmd#modeling":     KindSection,
				"spec:RPT-01":                        KindSpec,
				"file:db/schema.sql":                 KindFile,
				"file:data/sales.csv":                KindFile,
				"file:R/prep.R":                      KindFile,
				"file:data/model.rds":                KindFile,
				"sym:fit_sales":                      KindFunc,
			},
			wantLines: map[string]int{
				"sec:reports/sales.Rmd#sales-report": 1,
				"sec:reports/sales.Rmd#modeling":     10,
				"sym:fit_sales":                      19,
			},
			forbidNodeIDs: []string{"sym:ignored_py_fn"},
			wantEdges: []Edge{
				{SourceID: "file:reports/sales.Rmd", TargetID: "file:db/schema.sql", Relation: RelLinksTo, Confidence: ConfExtracted},
				{SourceID: "file:reports/sales.Rmd", TargetID: "file:data/sales.csv", Relation: RelLinksTo, Confidence: ConfExtracted},
				{SourceID: "file:reports/sales.Rmd", TargetID: "file:data/sales.csv", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:reports/sales.Rmd", TargetID: "file:R/prep.R", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:reports/sales.Rmd", TargetID: "file:data/model.rds", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:reports/sales.Rmd", TargetID: "pkg:dplyr", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:reports/sales.Rmd", TargetID: "pkg:stats", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:reports/sales.Rmd", TargetID: "sym:fit_sales", Relation: RelDefines, Confidence: ConfExtracted},
				{SourceID: "file:reports/sales.Rmd", TargetID: "spec:RPT-01", Relation: RelReferences, Confidence: ConfExtracted},
			},
		},
		{
			name: "Quarto qmd with YAML frontmatter and Quarto R chunk",
			doc: DocInput{
				Source: "files",
				Ref:    "docs/forecast.qmd",
				Text: strings.Join([]string{
					"---",
					`title: "Forecast"`,
					"format: html",
					"---",
					"",
					"# Forecast",
					"",
					"```{r}",
					"#| echo: false",
					"ForecastModel <- R6::R6Class(\"ForecastModel\")",
					"run_forecast <- \\(x) ggplot2::ggplot(x)",
					"```",
				}, "\n"),
			},
			wantNodes: map[string]Kind{
				"file:docs/forecast.qmd":         KindFile,
				"sec:docs/forecast.qmd#forecast": KindSection,
				"sym:ForecastModel":              KindType,
				"sym:run_forecast":               KindFunc,
			},
			wantLines: map[string]int{
				"sec:docs/forecast.qmd#forecast": 6,
				"sym:ForecastModel":              10,
				"sym:run_forecast":               11,
			},
			wantEdges: []Edge{
				{SourceID: "file:docs/forecast.qmd", TargetID: "pkg:R6", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:docs/forecast.qmd", TargetID: "pkg:ggplot2", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:docs/forecast.qmd", TargetID: "sym:ForecastModel", Relation: RelDefines, Confidence: ConfExtracted},
				{SourceID: "file:docs/forecast.qmd", TargetID: "sym:run_forecast", Relation: RelDefines, Confidence: ConfExtracted},
			},
		},
		{
			name: "IRkernel ipynb notebook with R code cell and line numbers",
			doc: DocInput{
				Source: "documents",
				Ref:    "notebooks/explore.ipynb",
				Text: strings.Join([]string{
					"## Cell 1 [markdown]",
					"See [report](../reports/sales.Rmd).",
					"",
					"## Cell 2 [code]",
					"```R",
					"library(tidyverse)",
					`source("../R/utils.R")`,
					"summarize_sales <- function(df) {",
					`  readRDS("../data/sales.rds")`,
					"}",
					"```",
				}, "\n"),
			},
			wantNodes: map[string]Kind{
				"file:notebooks/explore.ipynb":       KindFile,
				"sec:notebooks/explore.ipynb#cell-1": KindSection,
				"sec:notebooks/explore.ipynb#cell-2": KindSection,
				"file:reports/sales.Rmd":             KindFile,
				"file:R/utils.R":                     KindFile,
				"file:data/sales.rds":                KindFile,
				"sym:summarize_sales":                KindFunc,
			},
			wantLines: map[string]int{
				"sec:notebooks/explore.ipynb#cell-1": 1,
				"sec:notebooks/explore.ipynb#cell-2": 4,
				"sym:summarize_sales":                8,
			},
			wantEdges: []Edge{
				{SourceID: "file:notebooks/explore.ipynb", TargetID: "file:reports/sales.Rmd", Relation: RelLinksTo, Confidence: ConfExtracted},
				{SourceID: "file:notebooks/explore.ipynb", TargetID: "pkg:tidyverse", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:notebooks/explore.ipynb", TargetID: "file:R/utils.R", Relation: RelImports, Confidence: ConfExtracted},
				{SourceID: "file:notebooks/explore.ipynb", TargetID: "file:data/sales.rds", Relation: RelReferences, Confidence: ConfExtracted},
				{SourceID: "file:notebooks/explore.ipynb", TargetID: "sym:summarize_sales", Relation: RelDefines, Confidence: ConfExtracted},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodes, edges := ExtractDoc(tc.doc)
			nodeMap := indexNodesByID(t, nodes)

			for id, kind := range tc.wantNodes {
				n, ok := nodeMap[id]
				require.True(t, ok, "missing node %s", id)
				assert.Equal(t, kind, n.Kind, "kind mismatch for %s", id)
			}
			for id, line := range tc.wantLines {
				assert.Equal(t, line, nodeMap[id].Line, "line mismatch for %s", id)
			}
			for _, id := range tc.forbidNodeIDs {
				assert.NotContains(t, nodeMap, id)
			}
			for _, want := range tc.wantEdges {
				assert.True(t, hasGraphEdge(t, edges, want), "missing edge %+v", want)
			}
		})
	}
}

func TestExtractREdgeCases(t *testing.T) {
	t.Run("extractRDescription without Package returns file node only", func(t *testing.T) {
		nodes, edges := extractRDescription(DocInput{
			Source: "files",
			Ref:    "DESCRIPTION",
			Text:   "Title: Missing Package Field\nImports: dplyr\n",
		})
		require.Len(t, nodes, 1)
		assert.Equal(t, "file:DESCRIPTION", nodes[0].ID)
		assert.Empty(t, edges)
	})

	t.Run("extractRMarkdown handles empty chunks, unclosed chunk, chunk-only spec, and duplicate symbols across chunks", func(t *testing.T) {
		doc := DocInput{
			Source: "files",
			Ref:    "notes/unclosed.Rmd",
			Text: strings.Join([]string{
				"Spec DUP-01 in prose.",
				"```{r}",
				"```",
				"```{r}",
				"# DUP-01 in chunk and CHNK-02 new spec",
				"f1 <- function() 1",
				"```",
				"```{r}",
				"f1 <- function() 2",
			}, "\n"),
		}
		nodes, _ := extractRMarkdown(doc)
		counts := make(map[string]int)
		for _, n := range nodes {
			counts[n.ID]++
		}
		assert.Equal(t, 1, counts["spec:DUP-01"])
		assert.Equal(t, 1, counts["spec:CHNK-02"])
		assert.Equal(t, 1, counts["sym:f1"])
	})

	t.Run("extractRNamespace skips oversized lines, non-call identifiers, and named export args", func(t *testing.T) {
		doc := DocInput{
			Source: "files",
			Ref:    "NAMESPACE",
			Text: strings.Join([]string{
				"export(my_fn, pattern = \"^foo\")",
				"bare_token",
				"import (dplyr)",
				"export(" + strings.Repeat("a", 4100) + ")",
			}, "\n"),
		}
		_, edges := ExtractDoc(doc)
		assert.True(t, hasGraphEdge(t, edges, Edge{SourceID: "file:NAMESPACE", TargetID: "sym:my_fn", Relation: RelReferences, Confidence: ConfExtracted}))
		assert.True(t, hasGraphEdge(t, edges, Edge{SourceID: "file:NAMESPACE", TargetID: "pkg:dplyr", Relation: RelImports, Confidence: ConfExtracted}))
	})

	t.Run("extractR handles escaped quotes in strings and nested parens in box::use", func(t *testing.T) {
		doc := DocInput{
			Source: "files",
			Ref:    "R/quotes.R",
			Text: strings.Join([]string{
				`x <- "escaped \"quote\" and fake::pkg"`,
				`box::use(`,
				`  dplyr[filter],`,
				`  tidyr[pivot_longer] # comment with (paren)`,
				`)`,
			}, "\n"),
		}
		_, edges := ExtractDoc(doc)
		assert.True(t, hasGraphEdge(t, edges, Edge{SourceID: "file:R/quotes.R", TargetID: "pkg:dplyr", Relation: RelImports, Confidence: ConfExtracted}))
		assert.True(t, hasGraphEdge(t, edges, Edge{SourceID: "file:R/quotes.R", TargetID: "pkg:tidyr", Relation: RelImports, Confidence: ConfExtracted}))
		for _, e := range edges {
			assert.NotEqual(t, "pkg:fake", e.TargetID)
		}
	})
}
