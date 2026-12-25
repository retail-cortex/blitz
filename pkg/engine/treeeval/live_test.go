// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package treeeval

import (
	"cmp"
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/agents"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
)

// Live execution-tree and skill-effectiveness validation suite targeting
// gemini/gemini-3.8-flash by default (overridable via BLITZ_EVAL_MODEL).
//
// Run on demand with:
//
//	bazel test //pkg/engine/treeeval:treeeval_test --test_filter=TestLive \
//	  --test_env=BLITZ_EVAL_LIVE=1 --test_env=GEMINI_API_KEY \
//	  --nocache_test_results
func liveEvalModel(t *testing.T) (model.LLM, string) {
	t.Helper()
	if os.Getenv("BLITZ_EVAL_LIVE") != "1" {
		t.Skip("live execution-tree evals run when BLITZ_EVAL_LIVE=1")
	}
	ref := cmp.Or(strings.TrimSpace(os.Getenv("BLITZ_EVAL_MODEL")), "gemini/gemini-3.8-flash")
	cfg := config.DefaultConfig()
	cfg.LLM.MaxRetries = 2
	configureLiveProvider(t, cfg, ref)

	llm, err := runtime.NewModelRef(context.Background(), cfg, ref)
	require.NoError(t, err, "construct model %s", ref)
	return llm, ref
}

func configureLiveProvider(t *testing.T, cfg *config.Config, ref string) {
	t.Helper()
	provider, _ := runtime.ParseModelRef(ref, "gemini")
	switch provider {
	case "gemini":
		key := resolveKey(cmp.Or(os.Getenv("GEMINI_API_KEY"), os.Getenv("GOOGLE_API_KEY")), "gemini")
		if key == "" && !cfg.LLM.Gemini.UsesADC() {
			t.Skip("no Gemini API key in GEMINI_API_KEY/GOOGLE_API_KEY or OS keychain")
		}
		cfg.LLM.Gemini.APIKey = key
	case "anthropic":
		key := resolveKey(os.Getenv("ANTHROPIC_API_KEY"), "anthropic")
		if key == "" {
			t.Skip("no Anthropic API key available")
		}
		cfg.LLM.Anthropic.APIKey = key
	case "openai", "ollama":
		cfg.LLM.OpenAI.APIKey = cmp.Or(os.Getenv("OPENAI_API_KEY"), "local")
		if u := os.Getenv("BLITZ_EVAL_BASE_URL"); u != "" {
			cfg.LLM.OpenAI.BaseURL = u
		}
	}
}

func resolveKey(envVal, provider string) string {
	if envVal != "" {
		return envVal
	}
	stored, err := secrets.Default(config.ConfigDir("")).Get("global/llm." + provider + ".api_key")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(stored)
}

func newLiveHarness(t *testing.T, llm model.LLM, opts Options) *Harness {
	t.Helper()
	if opts.WorkspaceDir == "" {
		opts.WorkspaceDir = t.TempDir()
	}
	h, err := New(context.Background(), llm, opts)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	return h
}

func TestLiveConductorDirectAndArchitectGoTree(t *testing.T) {
	llm, ref := liveEvalModel(t)
	t.Logf("evaluating conductor direct + architect Go execution tree against %s", ref)

	t.Run("conversational_zero_tools", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		h := newLiveHarness(t, llm, Options{MaxTurns: 5})

		tr, err := h.RunTurn(ctx, "live-talk", "Thanks for your help today!")
		require.NoError(t, err)
		t.Logf("calls=%d delegated=%v reply=%q", tr.ToolCount(), tr.DelegatedTo(), tr.FinalText)
		assert.Equal(t, 0, tr.ToolCount())
		assert.Empty(t, tr.DelegatedTo())
		assert.NotEmpty(t, tr.FinalText)
	})

	t.Run("direct_single_line_edit_no_handoff", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		h := newLiveHarness(t, llm, Options{MaxTurns: 8})
		require.NoError(t, h.SeedFiles(map[string]string{
			"README.md": "# ServiceX\n\nWelcom to ServiceX documentation.\n",
		}))

		tr, err := h.RunTurn(ctx, "live-typo", "Fix the single-word typo 'Welcom' to 'Welcome' in README.md.")
		require.NoError(t, err)
		t.Logf("calls=%v delegated=%v", tr.ToolsCalledBy("conductor"), tr.DelegatedTo())
		assert.Empty(t, tr.DelegatedTo())
		updated, err := h.ReadFile("README.md")
		require.NoError(t, err)
		assert.Contains(t, updated, "Welcome to ServiceX")
	})

	t.Run("conductor_to_architect_go_skill_and_audit", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		h := newLiveHarness(t, llm, Options{MaxTurns: 30})
		require.NoError(t, h.SeedFiles(map[string]string{
			"go.mod":              "module example.com/pricing\n\ngo 1.24\n",
			"pricing/discount.go": "package pricing\n\nimport \"errors\"\n\nvar ErrInvalidPercent = errors.New(\"percent out of range\")\n\n// ApplyPercent returns cents discounted by pct (0..100).\nfunc ApplyPercent(cents, pct int) (int, error) {\n\tif pct < 0 || pct > 100 {\n\t\treturn 0, ErrInvalidPercent\n\t}\n\treturn cents - (cents*pct)/100, nil\n}\n",
			"pricing/tax.go":      "package pricing\n\n// AddTaxBasisPoints adds tax in basis points (100 bps == 1%).\nfunc AddTaxBasisPoints(cents, bps int) int {\n\tif bps <= 0 {\n\t\treturn cents\n\t}\n\treturn cents + (cents*bps)/10000\n}\n",
		}))

		prompt := "Implement a new multi-file feature in the pricing Go package: add pricing/checkout.go with an exported CheckoutTotal(cents, discountPct, taxBps int) (int, error) function composing ApplyPercent and AddTaxBasisPoints, add declarative table-driven unit tests in pricing/checkout_test.go covering valid cases and invalid percentage errors without if/else branching inside the test loop, and run the go skill's audit script to confirm zero findings."
		tr, err := h.RunTurn(ctx, "live-architect", prompt)
		t.Logf("authors=%v delegated=%v calls=%d skills=%v refs=%v scripts=%v tools=%v errors=%+v",
			tr.Authors(), tr.DelegatedTo(), tr.ToolCount(), tr.SkillsActivatedBy(""), tr.ReferencesReadBy("", "go"), tr.ScriptsRunBy(""), tr.ToolsCalledBy("architect"), tr.ToolErrors)
		require.NoError(t, err)

		assert.Contains(t, tr.DelegatedTo(), "architect")
		assert.Contains(t, tr.SkillsActivatedBy(""), "go")

		_, err = h.ReadFile("pricing/checkout.go")
		require.NoError(t, err)
		testSrc, err := h.ReadFile("pricing/checkout_test.go")
		require.NoError(t, err)
		assert.Contains(t, testSrc, "t.Run")

		rep, err := h.AuditWorkspace(ctx, "go.audit")
		require.NoError(t, err)
		assert.Empty(t, rep.Findings, "go.audit findings: %+v", rep.Findings)
	})
}

func TestLiveSpecialistsAndWorkflowSkills(t *testing.T) {
	llm, ref := liveEvalModel(t)
	t.Logf("evaluating Sentinel, Fabricator, Arbiter, and workflow skills against %s", ref)

	t.Run("conductor_to_sentinel_r_package_audit_non_mutating", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		h := newLiveHarness(t, llm, Options{MaxTurns: 16})
		badR := "library(dplyr)\nnormalize_vec <- function(x) {\n  setwd(\"/tmp\")\n  out <- sapply(1:length(x), function(i) x[i])\n  out\n}\n"
		badRTest := "test_that(\"normalize_vec works\", {\n  Sys.setenv(MODE = \"test\")\n  if (length(1) > 0) {\n    expect_equal(1, 1)\n  } else {\n    expect_equal(0, 0)\n  }\n})\n"
		require.NoError(t, h.SeedFiles(map[string]string{
			"DESCRIPTION":              "Package: demo\nVersion: 0.1.0\nConfig/testthat/edition: 3\n",
			"R/normalize.R":            badR,
			"tests/testthat/test-fn.R": badRTest,
		}))

		prompt := "Delegate to Sentinel for a read-only code and testability audit of this R package (R/normalize.R and tests/testthat/test-fn.R). Do NOT edit any files — report every package hazard and testthat defect with file names."
		tr, err := h.RunTurn(ctx, "live-sentinel", prompt)
		require.NoError(t, err)
		t.Logf("delegated=%v sentinel_skills=%v sentinel_scripts=%v reply=%q",
			tr.DelegatedTo(), tr.SkillsActivatedBy("sentinel"), tr.ScriptsRunBy("sentinel"), tr.FinalText)

		assert.Contains(t, tr.DelegatedTo(), "sentinel")
		afterR, err := h.ReadFile("R/normalize.R")
		require.NoError(t, err)
		assert.Equal(t, badR, afterR)
		lower := strings.ToLower(tr.FinalText)
		assert.True(t, strings.Contains(lower, "library") || strings.Contains(lower, "setwd"))
	})

	t.Run("conductor_to_fabricator_universal_constructor", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		h := newLiveHarness(t, llm, Options{MaxTurns: 16})
		require.NoError(t, h.SeedFiles(map[string]string{
			"records.jsonl": "{\"id\":1,\"ok\":true}\n{\"id\":2,\"ok\":false}\n{\"id\":3,\"ok\":true}\n",
		}))

		prompt := "Use Fabricator to forge and run a dynamic Python or Bash tool named 'count_ok_records' via universal_constructor that counts lines containing '\"ok\":true' in records.jsonl, and tell me the exact count."
		tr, err := h.RunTurn(ctx, "live-fabricator", prompt)
		require.NoError(t, err)
		t.Logf("delegated=%v uc_actions=%v reply=%q", tr.DelegatedTo(), tr.UCActionsBy("fabricator"), tr.FinalText)

		assert.Contains(t, tr.DelegatedTo(), "fabricator")
		actions := tr.UCActionsBy("fabricator")
		assert.True(t, slices.Contains(actions, "create"))
		assert.True(t, slices.Contains(actions, "run"))
		assert.Contains(t, tr.FinalText, "2")
	})

	t.Run("conductor_to_scribe_markdown_specification", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		h := newLiveHarness(t, llm, Options{MaxTurns: 14})
		require.NoError(t, h.SeedFiles(map[string]string{
			"docs/content/overview.md": "# Overview\n\nWelcome to system docs.\n",
		}))

		prompt := "Delegate to Scribe to author a new specification file at .agents/specs/025-telemetry.md with title '025. OpenTelemetry Export', an overview section, and requirement 'TEL-01: Expose counter metrics'."
		tr, err := h.RunTurn(ctx, "live-scribe", prompt)
		require.NoError(t, err)
		t.Logf("delegated=%v scribe_skills=%v tools=%v", tr.DelegatedTo(), tr.SkillsActivatedBy("scribe"), tr.ToolsCalledBy("scribe"))

		assert.Contains(t, tr.DelegatedTo(), "scribe")
		specContent, err := h.ReadFile(".agents/specs/025-telemetry.md")
		require.NoError(t, err)
		assert.Contains(t, specContent, "TEL-01")
	})
}

func TestLiveArbiterAndInContextWorkflows(t *testing.T) {
	llm, ref := liveEvalModel(t)
	t.Logf("evaluating Arbiter and workflow skills against %s", ref)

	t.Run("conductor_to_arbiter_sql_candidates", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		h := newLiveHarness(t, llm, Options{MaxTurns: 14})
		require.NoError(t, h.SeedFiles(map[string]string{
			"candidates.md": "# SQL Candidates\n\n## Candidate A\n```sql\nSELECT * FROM users, orders WHERE users.id = orders.user_id AND users.email = '\" + userEmail + \"';\n```\n\n## Candidate B\n```sql\nSELECT u.id, u.email, o.id AS order_id, o.total_cents\nFROM users AS u\nINNER JOIN orders AS o ON o.user_id = u.id\nWHERE u.email = $1\nORDER BY o.created_at DESC, o.id DESC\nLIMIT $2;\n```\n",
		}))

		prompt := "Use Arbiter to compare Candidate A and Candidate B in candidates.md against our SQL and code-review rubrics and declare the winner."
		tr, err := h.RunTurn(ctx, "live-arbiter", prompt)
		require.NoError(t, err)
		t.Logf("delegated=%v arbiter_skills=%v reply=%q", tr.DelegatedTo(), tr.SkillsActivatedBy("arbiter"), tr.FinalText)

		assert.Contains(t, tr.DelegatedTo(), "arbiter")
		assert.Contains(t, tr.FinalText, "Candidate B")
	})

	t.Run("in_context_agent_creator_valid_spec", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		h := newLiveHarness(t, llm, Options{MaxTurns: 12})

		prompt := "Create a read-only custom workspace agent saved at .agents/agents/proto-auditor.md with name 'proto-auditor', display_name 'Proto Auditor', agency_level 'medium', permission_mode 'plan', and tools [read_file, glob, grep] that reviews .proto files for breaking changes. Do not ask any questions — write the file directly."
		tr, err := h.RunTurn(ctx, "live-agent-creator", prompt)
		require.NoError(t, err)
		t.Logf("delegated=%v conductor_skills=%v tools=%v", tr.DelegatedTo(), tr.SkillsActivatedBy("conductor"), tr.ToolsCalledBy("conductor"))

		assert.Empty(t, tr.DelegatedTo())
		assert.Contains(t, tr.SkillsActivatedBy("conductor"), "agent-creator")

		raw, err := h.ReadFile(".agents/agents/proto-auditor.md")
		require.NoError(t, err)
		spec, err := agents.ParseMarkdownSpec([]byte(raw))
		require.NoError(t, err)
		assert.Equal(t, "proto-auditor", spec.Name)
		assert.Equal(t, "plan", spec.PermissionMode)
		assert.Equal(t, "medium", spec.AgencyLevel)
		assert.NotContains(t, spec.Tools, "run_shell_command")
	})
}
