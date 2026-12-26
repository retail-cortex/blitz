// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package treeeval

import (
	"context"
	"os"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/agents"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/runtime/wirefake"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeTestFile(p, s string) error { return os.WriteFile(p, []byte(s), 0o644) }

func newFakeGeminiHarness(t *testing.T, opts Options) (*Harness, *wirefake.Fake) {
	t.Helper()
	fake := wirefake.Gemini(t)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", fake.URL())
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")

	if opts.WorkspaceDir == "" {
		opts.WorkspaceDir = t.TempDir()
	}
	prev := opts.MutateConfig
	opts.MutateConfig = func(cfg *config.Config) {
		cfg.LLM.Gemini.APIKey = "fake-gemini-key"
		cfg.LLM.MaxRetries = 0
		if prev != nil {
			prev(cfg)
		}
	}

	probeCfg := config.DefaultConfig()
	probeCfg.LLM.Gemini.APIKey = "fake-gemini-key"
	probeCfg.LLM.MaxRetries = 0
	llm, err := runtime.NewModelRef(context.Background(), probeCfg, "gemini/gemini-3.8-flash")
	require.NoError(t, err)

	h, err := New(context.Background(), llm, opts)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	return h, fake
}

func TestHarnessConstructorValidation(t *testing.T) {
	_, err := New(context.Background(), nil, Options{WorkspaceDir: t.TempDir()})
	require.ErrorContains(t, err, "llm model")

	llm := runtime.NewMockLLM("gemini-3.8-flash")
	_, err = New(context.Background(), llm, Options{})
	require.ErrorContains(t, err, "workspace directory")

	// A file path passed as WorkspaceDir fails tool registry opening.
	badFile := t.TempDir() + "/not-a-dir"
	require.NoError(t, writeTestFile(badFile, "x"))
	_, err = New(context.Background(), llm, Options{WorkspaceDir: badFile})
	assert.Error(t, err)

	h, err := New(context.Background(), llm, Options{WorkspaceDir: t.TempDir()})
	require.NoError(t, err)
	defer h.Close()

	_, err = h.ReadFile("does-not-exist.txt")
	assert.Error(t, err)

	_, err = h.AuditWorkspace(context.Background(), "unknown.audit")
	assert.Error(t, err)

	ans, err := defaultPrompter(context.Background(), "ok?", nil)
	require.NoError(t, err)
	assert.Equal(t, "yes", ans)

	assert.Empty(t, strArg(nil, "k"))
	tr := Trace{Calls: []Call{{Author: "architect", Tool: "read_skill_file", Args: map[string]any{"skill_name": "python", "path": "references/testing.md"}}}}
	assert.Empty(t, tr.ReferencesReadBy("architect", "go"))
	assert.False(t, tr.AgentCalled("sentinel", "read_skill_file"))

	var reader dirWorkspaceReader
	reader.root = h.Dir
	_, err = reader.ReadFileLimit("missing.go", 10)
	assert.Error(t, err)
	assert.Error(t, reader.Walk("missing-subdir", func(string, bool) error { return nil }))
}

func TestExecutionTreeArchitectGoSkillDepth(t *testing.T) {
	h, fake := newFakeGeminiHarness(t, Options{})
	require.NoError(t, h.SeedFiles(map[string]string{
		"go.mod":               "module example.com/discount\n\ngo 1.24\n",
		"discount/discount.go": "package discount\n\n// Apply discounts cents by pct.\nfunc Apply(cents, pct int) int { return cents * (100 - pct) / 100 }\n",
	}))

	cleanGoTest := "package discount\n\nimport \"testing\"\n\nfunc TestApply(t *testing.T) {\n\tcases := []struct {\n\t\tname       string\n\t\tcents, pct int\n\t\twant       int\n\t}{\n\t\t{\"zero\", 100, 0, 100},\n\t\t{\"half\", 200, 50, 100},\n\t}\n\tfor _, tc := range cases {\n\t\tt.Run(tc.name, func(t *testing.T) {\n\t\t\tif got := Apply(tc.cents, tc.pct); got != tc.want {\n\t\t\t\tt.Fatalf(\"got %d, want %d\", got, tc.want)\n\t\t\t}\n\t\t})\n\t}\n}\n"

	fake.Script(
		wirefake.Reply{Calls: []wirefake.Call{{Name: "invoke_agent", Args: map[string]any{"agent_name": "architect", "prompt": "Write table-driven tests for discount.Apply and run go audit."}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "activate_skill", Args: map[string]any{"skill_name": "go"}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "read_skill_file", Args: map[string]any{"skill_name": "go", "path": "references/testing.md"}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "create_file", Args: map[string]any{"path": "discount/discount_test.go", "content": cleanGoTest}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "run_skill_script", Args: map[string]any{"skill": "go", "script": "audit"}}}},
		wirefake.Reply{Text: "Added declarative table-driven tests in discount/discount_test.go; go.audit reported 0 findings."},
		wirefake.Reply{Text: "Delegated to architect: added discount/discount_test.go and verified 0 go.audit findings."},
	)

	tr, err := h.RunTurn(context.Background(), "s-architect", "Add unit tests for discount/discount.go")
	require.NoError(t, err)
	assert.Empty(t, fake.Refusals())
	assert.Empty(t, tr.ToolErrors)
	assert.Equal(t, []string{"conductor", "architect"}, tr.Authors())
	assert.Equal(t, []string{"architect"}, tr.DelegatedTo())
	assert.True(t, tr.AgentCalled("architect", "activate_skill"))
	assert.Equal(t, []string{"go"}, tr.SkillsActivatedBy("architect"))
	assert.Equal(t, []string{"references/testing.md"}, tr.ReferencesReadBy("architect", "go"))
	assert.Equal(t, []string{"go:audit"}, tr.ScriptsRunBy("architect"))

	written, err := h.ReadFile("discount/discount_test.go")
	require.NoError(t, err)
	assert.Contains(t, written, "TestApply")

	rep, err := h.AuditWorkspace(context.Background(), "go.audit")
	require.NoError(t, err)
	assert.Equal(t, 2, rep.FilesScanned)
	assert.Empty(t, rep.Findings)
}

func TestExecutionTreeSentinelAndFabricator(t *testing.T) {
	t.Run("conversational turn uses zero tools", func(t *testing.T) {
		h, fake := newFakeGeminiHarness(t, Options{})
		fake.Script(wirefake.Reply{Text: "You're welcome! Let me know what to tackle next."})
		tr, err := h.RunTurn(context.Background(), "s-talk", "Thanks!")
		require.NoError(t, err)
		assert.Equal(t, 0, tr.ToolCount())
		assert.Empty(t, tr.DelegatedTo())
		assert.Equal(t, []string{"conductor"}, tr.Authors())
		assert.Contains(t, tr.FinalText, "welcome")
	})

	t.Run("sentinel runs r.audit and enforces skill offer boundaries", func(t *testing.T) {
		h, fake := newFakeGeminiHarness(t, Options{})
		require.NoError(t, h.SeedFiles(map[string]string{
			"R/bad.R": "library(dplyr)\nf <- function(x) { for (i in 1:length(x)) {} }\n",
		}))
		fake.Script(
			wirefake.Reply{Calls: []wirefake.Call{{Name: "invoke_agent", Args: map[string]any{"agent_name": "sentinel", "prompt": "Audit R/bad.R"}}}},
			wirefake.Reply{Calls: []wirefake.Call{{Name: "activate_skill", Args: map[string]any{"skill_name": "planning"}}}},
			wirefake.Reply{Calls: []wirefake.Call{{Name: "activate_skill", Args: map[string]any{"skill_name": "r"}}}},
			wirefake.Reply{Calls: []wirefake.Call{{Name: "run_skill_script", Args: map[string]any{"skill": "r", "script": "audit"}}}},
			wirefake.Reply{Text: "R/bad.R:1 calls library() in package code and R/bad.R:2 uses 1:length(x)."},
			wirefake.Reply{Text: "Sentinel found 2 R package hazards in R/bad.R."},
		)

		tr, err := h.RunTurn(context.Background(), "s-sentinel", "Have Sentinel audit R/bad.R")
		require.NoError(t, err)
		assert.Equal(t, []string{"sentinel"}, tr.DelegatedTo())
		assert.Equal(t, []string{"r:audit"}, tr.ScriptsRunBy("sentinel"))
		require.Len(t, tr.ToolErrors, 1)
		assert.Equal(t, "sentinel", tr.ToolErrors[0].Author)
		assert.Contains(t, tr.ToolErrors[0].Message, "offered to conductor")

		rep, err := h.AuditWorkspace(context.Background(), "r.audit")
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(rep.Findings), 2)
	})

	t.Run("fabricator forges and runs dynamic tool via universal_constructor", func(t *testing.T) {
		h, fake := newFakeGeminiHarness(t, Options{})
		fake.Script(
			wirefake.Reply{Calls: []wirefake.Call{{Name: "invoke_agent", Args: map[string]any{"agent_name": "fabricator", "prompt": "Forge echo_ping bash tool"}}}},
			wirefake.Reply{Calls: []wirefake.Call{{Name: "universal_constructor", Args: map[string]any{"action": "list"}}}},
			wirefake.Reply{Calls: []wirefake.Call{{Name: "universal_constructor", Args: map[string]any{"action": "create", "tool_name": "echo_ping", "language": "bash", "description": "Prints pong", "code": "#!/usr/bin/env bash\necho pong\n"}}}},
			wirefake.Reply{Calls: []wirefake.Call{{Name: "universal_constructor", Args: map[string]any{"action": "run", "tool_name": "echo_ping"}}}},
			wirefake.Reply{Text: "Forged and verified echo_ping -> pong."},
			wirefake.Reply{Text: "Fabricator forged echo_ping and verified output 'pong'."},
		)

		tr, err := h.RunTurn(context.Background(), "s-fabricator", "Forge echo_ping tool")
		require.NoError(t, err)
		assert.Empty(t, tr.ToolErrors)
		assert.Equal(t, []string{"fabricator"}, tr.DelegatedTo())
		assert.Equal(t, []string{"list", "create", "run"}, tr.UCActionsBy("fabricator"))
		assert.Contains(t, tr.ToolsCalledBy("fabricator"), "universal_constructor")
	})
}

func TestExecutionTreeInContextAgentCreatorWorkflow(t *testing.T) {
	h, fake := newFakeGeminiHarness(t, Options{})
	agentMD := "---\nname: proto-auditor\ndisplay_name: \"Proto Auditor\"\ndescription: \"Read-only protobuf schema reviewer\"\npermission_mode: \"plan\"\nagency_level: \"medium\"\ntools:\n  - read_file\n  - glob\n  - grep\n---\nAudit protobuf schemas for breaking wire changes.\n{agency_instructions}\n"
	fake.Script(
		wirefake.Reply{Calls: []wirefake.Call{{Name: "activate_skill", Args: map[string]any{"skill_name": "agent-creator"}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "ask_user_question", Args: map[string]any{"question": "Scope?", "options": []any{"Workspace (.agents/agents)", "User (~/.blitz/agents)"}}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "create_file", Args: map[string]any{"path": ".agents/agents/proto-auditor.md", "content": agentMD}}}},
		wirefake.Reply{Text: "Created .agents/agents/proto-auditor.md in plan mode."},
	)

	tr, err := h.RunTurn(context.Background(), "s-workflow", "Create a read-only proto-auditor agent")
	require.NoError(t, err)
	assert.Empty(t, tr.DelegatedTo(), "workflow skills run in-context on conductor")
	assert.Equal(t, []string{"agent-creator"}, tr.SkillsActivatedBy("conductor"))

	raw, err := h.ReadFile(".agents/agents/proto-auditor.md")
	require.NoError(t, err)
	spec, err := agents.ParseMarkdownSpec([]byte(raw))
	require.NoError(t, err)
	assert.Equal(t, "proto-auditor", spec.Name)
	assert.Equal(t, "plan", spec.PermissionMode)
	assert.Equal(t, "medium", spec.AgencyLevel)
}

func TestExecutionTreeScribeDocumentationAndExport(t *testing.T) {
	h, fake := newFakeGeminiHarness(t, Options{})
	require.NoError(t, h.SeedFiles(map[string]string{
		"docs/arch.md": "# Architecture\n\nOverview of the system.\n",
	}))
	fake.Script(
		wirefake.Reply{Calls: []wirefake.Call{{Name: "invoke_agent", Args: map[string]any{"agent_name": "scribe", "prompt": "Export architecture doc to PDF"}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "read_file", Args: map[string]any{"path": "docs/arch.md"}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "export_pdf", Args: map[string]any{"path": "docs/arch.md", "output": "docs/arch.pdf"}}}},
		wirefake.Reply{Text: "Exported docs/arch.md to docs/arch.pdf."},
		wirefake.Reply{Text: "Scribe exported docs/arch.md to docs/arch.pdf."},
	)

	tr, err := h.RunTurn(context.Background(), "s-scribe", "Export the architecture doc to PDF")
	require.NoError(t, err)
	assert.Empty(t, tr.ToolErrors)
	assert.Equal(t, []string{"conductor", "scribe"}, tr.Authors())
	assert.Equal(t, []string{"scribe"}, tr.DelegatedTo())
	assert.Contains(t, tr.ToolsCalledBy("scribe"), "export_pdf")
}

func TestExecutionTreeScribePresentationAndPptx(t *testing.T) {
	h, fake := newFakeGeminiHarness(t, Options{})
	require.NoError(t, h.SeedFiles(map[string]string{
		"slides.md": "# Q4 Review\n## Architecture\n---\n# Metrics\n### $10M\n- ARR\n",
	}))
	fake.Script(
		wirefake.Reply{Calls: []wirefake.Call{{Name: "invoke_agent", Args: map[string]any{"agent_name": "scribe", "prompt": "Generate PowerPoint slides from slides.md"}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "read_file", Args: map[string]any{"path": "slides.md"}}}},
		wirefake.Reply{Calls: []wirefake.Call{{Name: "export_pptx", Args: map[string]any{"path": "slides.md", "output": "slides.pptx"}}}},
		wirefake.Reply{Text: "Exported slides.md to slides.pptx."},
		wirefake.Reply{Text: "Scribe generated 16:9 PowerPoint slides at slides.pptx."},
	)

	tr, err := h.RunTurn(context.Background(), "s-pptx", "Generate PowerPoint slides from slides.md")
	require.NoError(t, err)
	assert.Empty(t, tr.ToolErrors)
	assert.Equal(t, []string{"conductor", "scribe"}, tr.Authors())
	assert.Equal(t, []string{"scribe"}, tr.DelegatedTo())
	assert.Contains(t, tr.ToolsCalledBy("scribe"), "export_pptx")
}
