// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package agents

import (
	"testing"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseMarkdownSpec(t *testing.T) {
	sample := `---
name: test-agent
display_name: "Test Agent 🤖"
description: "A test agent for unit testing"
agency_level: "extreme"
tools:
  - read_file
  - run_shell_command
---
You are {puppy_name}, working for {owner_name}.
{agency_instructions}
`

	spec, err := ParseMarkdownSpec([]byte(sample))
	require.NoError(t, err, "ParseMarkdownSpec failed")

	assert.Equal(t, "test-agent", spec.Name, "expected 'test-agent', got '%s'", spec.Name)
	assert.Equal(t, "Test Agent 🤖", spec.DisplayName, "expected 'Test Agent 🤖', got '%s'", spec.DisplayName)
	assert.Len(t, spec.Tools, 2, "unexpected tools: %v", spec.Tools)
	assert.Equal(t, "read_file", spec.Tools[0], "unexpected tools: %v", spec.Tools)

	interpolated := spec.InterpolatePrompt("extreme")
	assert.True(t, contains(interpolated, "EXTREME agency"), "expected extreme agency instructions, got: %s", interpolated)
}

func TestEmbeddedRegistry(t *testing.T) {
	reg, err := NewRegistry()
	require.NoError(t, err, "failed to create registry")

	list := reg.List()
	assert.Len(t, list, 7, "expected 7 orthogonal embedded agents, got %d", len(list))

	conductor, ok := reg.Get("conductor")
	require.True(t, ok, "expected to find 'conductor' agent")
	require.NotNil(t, conductor, "expected to find 'conductor' agent")

	assert.Equal(t, "Conductor", conductor.DisplayName, "expected 'Conductor', got '%s'", conductor.DisplayName)

	scribe, ok := reg.Get("scribe")
	require.True(t, ok, "expected to find 'scribe' agent")
	require.NotNil(t, scribe, "expected to find 'scribe' agent")
	assert.Equal(t, "Scribe", scribe.DisplayName, "expected 'Scribe', got '%s'", scribe.DisplayName)
	assert.Equal(t, TierLightweight, scribe.Tier)
	for _, tool := range []string{"export_pdf", "export_docx", "export_xlsx", "export_pptx", "export_html_slides", "generate_image", "generate_audio", "read_file", "create_file", "replace_in_file"} {
		assert.Contains(t, scribe.Tools, tool)
	}
	for _, forbidden := range []string{"invoke_agent", "run_shell_command", "edit", "apply_patch", "lsp"} {
		assert.NotContains(t, scribe.Tools, forbidden)
	}

	fabricator, ok := reg.Get("fabricator")
	require.True(t, ok, "expected to find 'fabricator' agent")
	require.NotNil(t, fabricator, "expected to find 'fabricator' agent")

	// Retired sequential workflow agents are now built-in skills, not built-in agents.
	for _, retired := range []string{"planning-agent", "project-setup", "project-spec", "agent-creator", "harness-reflect", "harness-update"} {
		_, ok := reg.Get(retired)
		assert.False(t, ok, "retired agent %s should no longer be registered", retired)
	}

	// Conductor is the thin router; it owns the harness/setup tools so sequential
	// workflow skills run in-context without a separate agent handoff.
	for _, tool := range []string{"harness_evidence", "harness_propose", "save_global_experience", "install_secret_hook"} {
		assert.Contains(t, conductor.Tools, tool)
	}

	// Every built-in agent carries {agency_instructions} so runtime agency
	// overrides take effect uniformly across root and sub-agent runs (AG-02).
	for _, spec := range list {
		assert.Contains(t, spec.SystemPrompt, "{agency_instructions}", "agent %s must interpolate {agency_instructions}", spec.Name)
	}

	// Fabricator lists only real universal_constructor actions, carries skill tools,
	// and avoids codebase patch/edit tools reserved for architect.
	assert.Contains(t, fabricator.SystemPrompt, `action: "delete"`)
	assert.NotContains(t, fabricator.SystemPrompt, `action="info"`)
	for _, tool := range []string{"universal_constructor", "activate_skill", "read_skill_file", "run_skill_script"} {
		assert.Contains(t, fabricator.Tools, tool)
	}
	for _, forbidden := range []string{"invoke_agent", "edit", "replace_in_file", "apply_patch", "lsp"} {
		assert.NotContains(t, fabricator.Tools, forbidden)
	}

	// Seeker is a lightweight external researcher without shell or code-edit tools.
	seeker, ok := reg.Get("seeker")
	require.True(t, ok)
	for _, tool := range []string{"web_fetch", "web_search", "browser", "read_file"} {
		assert.Contains(t, seeker.Tools, tool)
	}
	for _, forbidden := range []string{"invoke_agent", "activate_skill", "run_shell_command", "edit", "replace_in_file"} {
		assert.NotContains(t, seeker.Tools, forbidden)
	}

	// Arbiter stays read-only + report creation with AST/graph and skill rubrics.
	arbiter, ok := reg.Get("arbiter")
	require.True(t, ok)
	for _, tool := range []string{"graph_workspace", "lsp", "activate_skill", "read_skill_file"} {
		assert.Contains(t, arbiter.Tools, tool)
	}
	for _, forbidden := range []string{"invoke_agent", "run_shell_command", "edit", "replace_in_file", "delete_file"} {
		assert.NotContains(t, arbiter.Tools, forbidden)
	}

	// Sentinel is the fresh-context verifier with AST/graph, skill, and browser tools, without invoke_agent.
	sentinel, ok := reg.Get("sentinel")
	require.True(t, ok)
	assert.True(t, reg.IsBuiltin("sentinel"))
	assert.NotContains(t, sentinel.Tools, "invoke_agent")
	for _, tool := range []string{"list_or_search_skills", "activate_skill", "read_skill_file", "run_skill_script", "browser", "lsp", "graph_workspace"} {
		assert.Contains(t, sentinel.Tools, tool)
	}

	// Conductor is the generalist; architect is its coding specialist. Both
	// keep the working rules word for word: they're what makes the code
	// good, whoever writes it.
	architect, ok := reg.Get("architect")
	require.True(t, ok)
	assert.True(t, reg.IsBuiltin("architect"))
	assert.NotContains(t, conductor.SystemPrompt, "a coding agent")
	assert.Contains(t, conductor.Tools, "invoke_agent")
	assert.Contains(t, conductor.SystemPrompt, "goes to `architect`")
	assert.Contains(t, conductor.SystemPrompt, "Make a small change yourself")
	assert.Contains(t, conductor.SystemPrompt, "Never answer that you have no access, no history or no context: look.")
	assert.Contains(t, conductor.Tools, "recall_session")
	assert.Contains(t, conductor.SystemPrompt, "read that session's summary with `recall_session`")
	assert.Contains(t, conductor.SystemPrompt, "When the user just talks (a greeting, small talk, a thank-you), answer in a sentence of plain text, with no tools.")
	// Not every task is code: a picture isn't a reason to explore the files.
	assert.Contains(t, conductor.SystemPrompt, "Not every task is code")
	assert.Contains(t, conductor.SystemPrompt, "Don't explore for a task that doesn't need the workspace's files")
	assert.Contains(t, scribe.Tools, "generate_image")
	assert.Contains(t, conductor.SystemPrompt, "delegate to `scribe`")
	assert.NotContains(t, conductor.SystemPrompt, "Explore directories with `list_files`", "exploring isn't a rule for every task")
	for _, tool := range []string{"activate_skill", "list_or_search_skills", "read_skill_file", "run_skill_script", "run_shell_command", "edit", "lsp", "graph_workspace"} {
		assert.Contains(t, architect.Tools, tool)
	}
	for _, tool := range []string{"read_skill_file", "run_skill_script", "graph_workspace"} {
		assert.Contains(t, conductor.Tools, tool)
	}
	assert.NotContains(t, architect.Tools, "invoke_agent", "a specialist doesn't hand on")
	assert.Contains(t, architect.SystemPrompt, "Load the stack's skills")
	assert.Contains(t, architect.SystemPrompt, "typescript")
	assert.Contains(t, architect.SystemPrompt, "sql")
	assert.Contains(t, architect.SystemPrompt, "outline")
	assert.Contains(t, conductor.SystemPrompt, "outline")
	for _, rule := range []string{
		"Be terse. No greetings, filler, jokes or commentary on yourself",
		"to sound engineering: small, focused changes; DRY, YAGNI and clear names; tests alongside behaviour changes.",
		"Keep files under about 600 lines",
		"Read existing files with `read_file` before modifying them",
		"For large files (>500 lines), use `search_workspace`, `grep`, or `lsp`", // Implements: AG-14c
		"Prefer `edit` or `replace_in_file` over `create_file` for existing files. Keep diffs targeted",
		"never with `find`",
		"cite each ID where it's done", // traced to the specification (spec_057 SDD-30)
	} {
		assert.Contains(t, conductor.SystemPrompt, rule)
		assert.Contains(t, architect.SystemPrompt, rule)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && len(substr) > 0 && (s[:len(substr)] == substr || (len(s) > len(substr) && (s[len(s)-len(substr):] == substr || checkSubstr(s, substr)))))
}

func checkSubstr(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestAgentRunDefaults(t *testing.T) {
	cases := []struct {
		name    string
		front   string
		want    AgentMetadata
		problem string
	}{
		{name: "none", front: "name: a", want: AgentMetadata{Name: "a"}},
		{name: "all", front: "name: a\npermission_mode: accept-edits\nmax_turns: 12\nbackground: true", want: AgentMetadata{Name: "a", PermissionMode: "accept-edits", MaxTurns: 12, Background: true}},
		{name: "an unknown mode", front: "name: a\npermission_mode: yolo", problem: "permission_mode"},
		{name: "negative turns", front: "name: a\nmax_turns: -1", problem: "max_turns"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec, err := ParseMarkdownSpec([]byte("---\n" + c.front + "\n---\nprompt"))
			if c.problem != "" {
				assert.ErrorContains(t, err, c.problem)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, spec.AgentMetadata)
		})
	}
}

// TestParseMarkdownSpecRejects checks that each malformed spec is refused
// with an error naming the problem.
func TestParseMarkdownSpecRejects(t *testing.T) {
	cases := map[string]struct{ spec, want string }{
		"no closing delimiter":    {"---\nname: x\n", "closing"},
		"bad yaml":                {"---\nname: [x\n---\nbody", "YAML"},
		"non-mapping frontmatter": {"---\n- a\n- b\n---\nbody", "mapping"},
		"empty frontmatter":       {"---\n---\nbody", "name"},
		"null frontmatter":        {"---\nnull\n---\nbody", "name"},
		"non-scalar name":         {"---\nname: [x]\n---\nbody", "name"},
		"no name":                 {"---\ndescription: x\n---\nbody", "name"},
		"bad permission mode":     {"---\nname: x\npermission_mode: wild\n---\nbody", "permission_mode"},
		"negative max turns":      {"---\nname: x\nmax_turns: -1\n---\nbody", "max_turns"},
		"bad isolation":           {"---\nname: x\nisolation: vm\n---\nbody", "isolation"},
		// #3: checked on load, not only on save.
		"an unknown agency":  {"---\nname: x\nagency_level: maximal\n---\nbody", "agency_level"},
		"a name with spaces": {"---\nname: My Reviewer\n---\nbody", "lowercase"},
		// #5: invoke_agent would refuse it on every call.
		"isolation without background": {"---\nname: x\nisolation: worktree\n---\nbody", "needs background"},
		// AG-45: the skills it needs, by version range.
		"a skill's bad range": {"---\nname: x\nskills: [sql-review@^1]\n---\nbody", "version range"},
		"a skill's bad name":  {"---\nname: x\nskills: [SQL Review]\n---\nbody", "skills:"},
		"a skill named twice": {"---\nname: x\nskills: [a, a@1.x]\n---\nbody", "named twice"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseMarkdownSpec([]byte(tc.spec))
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

// TestParseMarkdownSpecLenient verifies that unknown top-level keys, scalar
// tools lists, and malformed optional shapes load cleanly with
// IgnoredFrontmatter populated while keeping safe defaults (Implements: AG-02, AG-45, TIER-02).
func TestParseMarkdownSpecLenient(t *testing.T) {
	cases := []struct {
		name        string
		front       string
		wantIgnored []string
		check       func(t *testing.T, spec *AgentSpec)
	}{
		{
			name:        "unknown vendor keys ignored safely",
			front:       "name: x\npermissionMode: plan\nmodel: anthropic/claude-haiku-4-5\ncolor: blue\nhooks:\n  pre: echo hi\nmemory: user\ndisallowedTools: [Bash]\nvendor_null: null\n",
			wantIgnored: []string{"color", "disallowedTools", "hooks", "memory", "model", "permissionMode", "vendor_null"},
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Empty(t, spec.PermissionMode, "unknown permissionMode must leave safe workspace default")
				assert.Empty(t, spec.DefaultModel)
			},
		},
		{
			name:        "comma-separated scalar tools",
			front:       "name: x\ntools: Read, Grep, Glob\n",
			wantIgnored: nil,
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Equal(t, []string{"Read", "Grep", "Glob"}, spec.Tools)
			},
		},
		{
			name:        "whitespace-separated scalar tools",
			front:       "name: x\ntools: \"read_file  grep\"\n",
			wantIgnored: nil,
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Equal(t, []string{"read_file", "grep"}, spec.Tools)
			},
		},
		{
			name:        "malformed tools sequence entry",
			front:       "name: x\ntools:\n  - read_file\n  - {bad: 1}\n",
			wantIgnored: []string{"tools (unsupported value)"},
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Equal(t, []string{"read_file"}, spec.Tools)
			},
		},
		{
			name:        "mapping tools ignored",
			front:       "name: x\ntools: {read_file: true}\n",
			wantIgnored: []string{"tools (unsupported value)"},
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Nil(t, spec.Tools)
			},
		},
		{
			name:        "third-party skills map shape ignored",
			front:       "name: x\nskills:\n  sql-review: true\n",
			wantIgnored: []string{"skills (unsupported value)"},
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Empty(t, spec.Skills)
			},
		},
		{
			name:        "skills sequence with third-party object and valid dep",
			front:       "name: x\nskills:\n  - tone\n  - {repo: github.com/org/skill, enabled: true}\n  - {version: 1.0}\n  - {name: [bad]}\n  - {name: ok, version: [bad]}\n  - {name: ok2, version: null}\n  - [nested]\n  - null\n",
			wantIgnored: []string{"skills (unsupported value)"},
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Equal(t, []agentpkg.Dep{{Name: "tone"}, {Name: "ok2"}}, spec.Skills)
			},
		},
		{
			name:  "malformed optional scalar and list settings",
			front: "name: x\ndisplay_name: [bad]\nbackground: maybe\ntemperature: hot\ntop_p: [0.5]\nmax_tokens: {n: 1}\nthinking_budget: none\nlock: [bad]\ngroups: {a: b}\n",
			wantIgnored: []string{
				"background (unsupported value)",
				"display_name (unsupported value)",
				"groups (unsupported value)",
				"lock (unsupported value)",
				"max_tokens (unsupported value)",
				"temperature (unsupported value)",
				"thinking_budget (unsupported value)",
				"top_p (unsupported value)",
			},
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Equal(t, "x", spec.Name)
				assert.Zero(t, spec.MaxTurns)
				assert.Nil(t, spec.Temperature)
			},
		},
		{
			name:        "non-scalar numeric and bool nodes",
			front:       "name: x\nmax_tokens: [1]\nbackground: [true]\ntemperature: [0.5]\n",
			wantIgnored: []string{"background (unsupported value)", "max_tokens (unsupported value)", "temperature (unsupported value)"},
		},
		{
			name:        "yaml alias and null optional fields",
			front:       "name: x\ntools: &t\n  - read_file\ngroups: *t\ntemperature: null\nskills: null\nlock: org\n",
			wantIgnored: nil,
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Equal(t, []string{"read_file"}, spec.Tools)
				assert.Equal(t, []string{"read_file"}, spec.Groups)
				assert.Equal(t, "org", spec.Lock)
			},
		},
		{
			name:        "groups with malformed element",
			front:       "name: x\ngroups: [eng, {bad: 1}]\n",
			wantIgnored: []string{"groups (unsupported value)"},
			check: func(t *testing.T, spec *AgentSpec) {
				t.Helper()
				assert.Equal(t, []string{"eng"}, spec.Groups)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := ParseMarkdownSpec([]byte("---\n" + tc.front + "---\nBody prompt.\n"))
			require.NoError(t, err)
			assert.Equal(t, tc.wantIgnored, spec.IgnoredFrontmatter)
			assert.Equal(t, "Body prompt.", spec.SystemPrompt)
			if tc.check != nil {
				tc.check(t, spec)
			}
		})
	}
}

// TestMarshalPreserving verifies that MarshalPreserving updates edited Blitz
// fields while keeping untouched third-party keys and unset skills/lock/groups
// in place, including explicitly zero pointer settings (Implements: AG-02, AG-45, TIER-02).
func TestMarshalPreserving(t *testing.T) {
	existing := []byte(`---
name: reviewer
model: sonnet
color: purple
description: Old description
tools: Read, Grep
permissionMode: plan
skills:
  - sql-review@1.x
lock: org
groups: [platform]
hooks:
  pre: echo hi
---
Old prompt.
`)
	edited := &AgentSpec{
		AgentMetadata: AgentMetadata{
			Name:           "reviewer",
			DisplayName:    "Reviewer",
			Description:    "New description",
			Tools:          []string{"read_file", "grep"},
			Tier:           TierMid,
			AgencyLevel:    "high",
			PermissionMode: "plan",
			MaxTurns:       8,
			Background:     true,
			Isolation:      "worktree",
			Temperature:    new(0.0),
			TopP:           new(0.9),
			MaxTokens:      new(2048),
			Effort:         "medium",
			ThinkingBudget: new(0),
		},
		SystemPrompt: "New prompt.\n\n{agency_instructions}",
	}

	out, err := edited.MarshalPreserving(existing)
	require.NoError(t, err)
	text := string(out)
	assert.Contains(t, text, "model: sonnet")
	assert.Contains(t, text, "color: purple")
	assert.Contains(t, text, "permissionMode: plan")
	assert.Contains(t, text, "hooks:")
	assert.Contains(t, text, "sql-review@1.x")
	assert.Contains(t, text, "lock: org")
	assert.Contains(t, text, "groups:")

	parsed, err := ParseMarkdownSpec(out)
	require.NoError(t, err, text)
	assert.Equal(t, "New description", parsed.Description)
	assert.Equal(t, []string{"read_file", "grep"}, parsed.Tools)
	assert.Equal(t, TierMid, parsed.Tier)
	require.NotNil(t, parsed.Temperature)
	assert.Equal(t, 0.0, *parsed.Temperature)
	require.NotNil(t, parsed.ThinkingBudget)
	assert.Equal(t, 0, *parsed.ThinkingBudget)
	assert.Equal(t, []agentpkg.Dep{{Name: "sql-review", Version: "1.x"}}, parsed.Skills)
	assert.Equal(t, "org", parsed.Lock)
	assert.Equal(t, []string{"platform"}, parsed.Groups)
	assert.Equal(t, []string{"color", "hooks", "model", "permissionMode"}, parsed.IgnoredFrontmatter)

	// Explicitly overwriting skills, lock, groups, non-zero temperature, and clearing thinking_budget.
	updated := *edited
	updated.Temperature = new(0.5)
	updated.ThinkingBudget = nil
	updated.Skills = []agentpkg.Dep{{Name: "go"}, {Name: "sql-review", Version: "2.x"}}
	updated.Lock = "team"
	updated.Groups = []string{"core"}
	out2, err := updated.MarshalPreserving(out)
	require.NoError(t, err)
	parsed2, err := ParseMarkdownSpec(out2)
	require.NoError(t, err, string(out2))
	require.NotNil(t, parsed2.Temperature)
	assert.Equal(t, 0.5, *parsed2.Temperature)
	assert.Nil(t, parsed2.ThinkingBudget)
	assert.Equal(t, updated.Skills, parsed2.Skills)
	assert.Equal(t, "team", parsed2.Lock)
	assert.Equal(t, []string{"core"}, parsed2.Groups)
	assert.Equal(t, []string{"color", "hooks", "model", "permissionMode"}, parsed2.IgnoredFrontmatter)

	// Setting temperature back to 0.0 replaces existing non-zero key in place.
	updated.Temperature = new(0.0)
	out3, err := updated.MarshalPreserving(out2)
	require.NoError(t, err)
	parsed3, err := ParseMarkdownSpec(out3)
	require.NoError(t, err, string(out3))
	require.NotNil(t, parsed3.Temperature)
	assert.Equal(t, 0.0, *parsed3.Temperature)

	// Error path: non-mapping existing frontmatter.
	_, err = edited.MarshalPreserving([]byte("---\n- not-a-map\n---\nbody\n"))
	assert.ErrorContains(t, err, "agent frontmatter")
}

// TestParseMarkdownSpecDelimiter checks that only a --- line ends the
// front matter, and a byte order mark is skipped (N26 engine-sub-1 #2).
func TestParseMarkdownSpecDelimiter(t *testing.T) {
	cases := []struct {
		name, in, description, prompt string
	}{
		{"--- inside a value", "---\nname: x\ndescription: Reviews code --- strictly\n---\nThe prompt.", "Reviews code --- strictly", "The prompt."},
		{"a byte order mark", "\ufeff---\nname: x\ndescription: d\n---\nP", "d", "P"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec, err := ParseMarkdownSpec([]byte(c.in))
			require.NoError(t, err)
			assert.Equal(t, c.description, spec.Description)
			assert.Equal(t, c.prompt, spec.SystemPrompt)
		})
	}
}

// TestInterpolatePromptLevels checks each agency level's instructions,
// with "" meaning high.
func TestInterpolatePromptLevels(t *testing.T) {
	spec := &AgentSpec{SystemPrompt: "{agency_instructions}|{{agency_instructions}}"}
	cases := map[string]string{
		"low":     "LOW agency",
		"Medium":  "MEDIUM agency",
		"extreme": "EXTREME agency",
		"high":    "Complete the requested task autonomously",
		"":        "Complete the requested task autonomously",
		"unknown": "Complete the requested task autonomously",
	}
	for level, want := range cases {
		t.Run(level, func(t *testing.T) {
			got := spec.InterpolatePrompt(level)
			assert.Contains(t, got, want)
			assert.NotContains(t, got, "agency_instructions", "both placeholder forms are filled")
			assert.NotContains(t, got, "{", "double-brace placeholder leaves no stray braces")
		})
	}
}

// AG-45: an agent names the skills it needs, each by a version range.
func TestAgentSkills(t *testing.T) {
	spec, err := ParseMarkdownSpec([]byte("---\nname: reviewer\nskills:\n  - sql-review@1.x\n  - {name: pii-scrub, version: 2.3.0}\n  - tone\n---\nReview it.\n"))
	require.NoError(t, err)
	require.Len(t, spec.Skills, 3)
	assert.Equal(t, "sql-review", spec.Skills[0].Name)
	assert.Equal(t, "1.x", spec.Skills[0].Version)
	assert.Equal(t, "2.3.0", spec.Skills[1].Version)
	assert.Equal(t, "", spec.Skills[2].Version)
	out, err := spec.Marshal()
	require.NoError(t, err)
	assert.Contains(t, string(out), "skills:\n    - sql-review@1.x\n    - pii-scrub@2.3.0\n    - tone\n")
	again, err := ParseMarkdownSpec(out)
	require.NoError(t, err)
	assert.Equal(t, spec.Skills, again.Skills)
}

// TestAgentTierFrontmatter verifies valid, empty, and invalid tier frontmatter
// values and confirms all 7 built-in agents declare their role-aligned tier
// (Implements: TIER-02).
func TestAgentTierFrontmatter(t *testing.T) {
	cases := []struct {
		name    string
		tier    string
		want    string
		wantErr string
	}{
		{name: "empty tier is valid", tier: "", want: ""},
		{name: "lightweight", tier: TierLightweight, want: TierLightweight},
		{name: "mid", tier: TierMid, want: TierMid},
		{name: "frontier", tier: TierFrontier, want: TierFrontier},
		{name: "unknown tier rejected", tier: "fast", wantErr: "tier:"},
		{name: "uppercase tier rejected", tier: "Mid", wantErr: "tier:"},
		{name: "whitespace tier rejected", tier: " mid ", wantErr: "tier:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			front := "---\nname: test-agent\n"
			if tc.tier != "" {
				front += "tier: \"" + tc.tier + "\"\n"
			}
			front += "---\nprompt\n"
			spec, err := ParseMarkdownSpec([]byte(front))
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, spec.Tier)
		})
	}

	assert.True(t, ValidTier(TierLightweight))
	assert.True(t, ValidTier(TierMid))
	assert.True(t, ValidTier(TierFrontier))
	assert.False(t, ValidTier(""))
	assert.False(t, ValidTier("turbo"))

	reg, err := NewRegistry()
	require.NoError(t, err)
	wantBuiltin := map[string]string{
		"seeker":     TierLightweight,
		"conductor":  TierLightweight,
		"scribe":     TierLightweight,
		"architect":  TierMid,
		"sentinel":   TierMid,
		"fabricator": TierMid,
		"arbiter":    TierFrontier,
	}
	assert.Len(t, reg.List(), len(wantBuiltin))
	for name, wantTier := range wantBuiltin {
		t.Run("builtin/"+name, func(t *testing.T) {
			a, ok := reg.Get(name)
			require.True(t, ok, "built-in agent %s missing", name)
			assert.Equal(t, wantTier, a.Tier)
		})
	}
}
