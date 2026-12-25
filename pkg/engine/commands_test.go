// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"
)

func writeCommand(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	os.MkdirAll(filepath.Dir(p), 0o755)
	require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
}

// userTextAt is the latest user text in a request's contents.
func userTextAt(contents []*genai.Content) string {
	for i := len(contents) - 1; i >= 0; i-- {
		if c := contents[i]; c.Role == genai.RoleUser {
			var sb strings.Builder
			for _, p := range c.Parts {
				sb.WriteString(p.Text)
			}
			return sb.String()
		}
	}
	return ""
}

func TestCustomCommands(t *testing.T) {
	create := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "create_file", Args: map[string]any{"path": "x.txt", "content": "x"}}}}}
	w, llm := openTestWith(t, func(c *config.Config) { c.Blitz.PermissionMode = "accept-edits" }, text("done"), create, text("ok"), create, text("reviewed"))
	writeCommand(t, config.ExpandHome("~/.blitz/commands"), "hello.md", "User hello $1.")
	writeCommand(t, w.Dir(), ".claude/commands/hello.md", "Project hello $ARGUMENTS.") // project wins
	writeCommand(t, w.Dir(), ".blitz/commands/db/migrate.md", "---\ndescription: Migrate\nallowed-tools: Read, Grep\n---\nMigrate $1.")
	writeCommand(t, w.Dir(), ".agents/workflows/broken.md", "---\nmode: fast\n---\nx")

	byName := map[string]api.CommandInfo{}
	for _, c := range w.ListCommands() {
		byName[c.Name] = c
	}
	require.Equal(t, "project", byName["hello"].Source, "commands %+v", byName)
	require.Equal(t, "Migrate", byName["db:migrate"].Description, "commands %+v", byName)
	require.Equal(t, "bundled", byName["review"].Source, "commands %+v", byName)
	_, ok := byName["broken"]
	assert.False(t, ok, "a broken command file was listed")
	assert.Equal(t, "skill", byName["code-review"].Source, "skills as commands: %+v", byName["code-review"])

	s, _ := w.NewSession()
	run := func(line string) (map[string]any, error) {
		var result map[string]any
		_, err := w.Run(context.Background(), s.ID, api.Turn{Text: line, Command: true}, func(e api.Event) {
			if e.ToolResult != nil {
				result = e.ToolResult.Result
			}
		})
		return result, err
	}
	_, err := run("/hello world")
	require.NoError(t, err)
	got := userTextAt(llm.Requests[0].Contents)
	assert.Equal(t, "Project hello world.", got, "expanded %q", got)
	// allowed-tools limits the turn: create_file is refused, even in accept-edits.
	result, _ := run("/db:migrate users")
	msg, _ := result["error"].(string)
	assert.Contains(t, msg, "isn't among the tools this command allows", "allowed-tools not applied: %v", result)
	_, err = os.Stat(filepath.Join(w.Dir(), "x.txt"))
	assert.Error(t, err, "the command's turn created a file it wasn't allowed to")
	// A bundled plan-mode command: read-only, and the prompt is the review
	// instructions as written (not a request for a plan).
	result, _ = run("/review")
	got = userTextAt(llm.Requests[3].Contents)
	assert.NotContains(t, got, "plan-only mode", "review prompt %q", got)
	assert.Contains(t, got, "Review code changes", "review prompt %q", got)
	msg, _ = result["error"].(string)
	assert.Contains(t, msg, "/review is read-only", "/review could write: %v", result)
	// The transcript records the command as typed.
	msgs := w.storage.Active().Messages
	assert.Equal(t, "/hello world", msgs[0].Content, "transcript %q", msgs[0].Content)
	_, err = run("/nope")
	assert.ErrorIs(t, err, api.ErrUnknownCommand, "unknown command: %v", err)
}

// /spec injects the spec-writer skill at frontier tier; /skills update and
// /agents update are /skills-update and /agents-update, injecting
// harness-maintain at mid tier.
func TestSpecAndUpdateCommands(t *testing.T) {
	w := openTest(t)
	ctx := context.Background()
	for _, tc := range []struct {
		line, want, args, wantSkill, wantSkillBody string
		wantOpts                                   int
	}{
		{"/spec a recipe-sharing web app", "Write this project's specification", "a recipe-sharing web app", "spec-writer", "# Spec Writer", 2},
		{"/presentation Q4 architecture", "Create a presentation", "Q4 architecture", "presentation", "# Presentation & Slide Deck Authoring", 3},
		{"/skills update the auth spec", "Update the skills", "the auth spec", "harness-maintain", "# Harness Maintain", 1},
		{"/agents Update", "Update the agents", "", "harness-maintain", "# Harness Maintain", 1},
		{"/skills-update deploys", "Update the skills", "deploys", "harness-maintain", "# Harness Maintain", 1},
	} {
		t.Run(tc.line, func(t *testing.T) {
			turn := &api.Turn{Text: tc.line}
			opts, skillName, err := w.expandCommandWithSkill(ctx, turn)
			require.NoError(t, err)
			assert.Contains(t, turn.Prompt, tc.want)
			if tc.args != "" {
				assert.Contains(t, turn.Prompt, ". "+tc.args)
			}
			assert.Contains(t, turn.Prompt, tc.wantSkillBody)
			assert.Equal(t, tc.wantSkill, skillName)
			assert.Len(t, opts, tc.wantOpts)
		})
	}
	_, err := w.expandCommand(ctx, &api.Turn{Text: "/skills list"})
	assert.ErrorIs(t, err, api.ErrUnknownCommand, "only update is a command; the rest is the front end's")
}

// /plan and plan mode automatically inject the built-in planning skill
// alongside PlanPrompt without duplicating it when \planning is also mentioned.
func TestPlanInjectsPlanningSkill(t *testing.T) {
	w, llm := openTestWith(t, nil, text("plan 1"), text("plan 2"))
	s, err := w.NewSession()
	require.NoError(t, err)
	ctx := context.Background()

	_, err = w.Run(ctx, s.ID, api.Turn{Text: "add caching", Plan: true}, ignore)
	require.NoError(t, err)
	req1 := userTextAt(llm.Requests[0].Contents)
	assert.Contains(t, req1, "plan-only mode")
	assert.Equal(t, 1, strings.Count(req1, `The user asked for the skill "planning"`))

	_, err = w.Run(ctx, s.ID, api.Turn{Text: "add caching with \\planning", Plan: true}, ignore)
	require.NoError(t, err)
	req2 := userTextAt(llm.Requests[1].Contents)
	assert.Equal(t, 1, strings.Count(req2, `The user asked for the skill "planning"`), "no duplicate planning skill injection")
}

// A command's frontmatter picks the agent and model of its turn; an
// unknown agent or a model that can't be built is an error naming it.
func TestCommandAgentAndModel(t *testing.T) {
	w := openTest(t)
	writeCommand(t, w.Dir(), ".blitz/commands/sentinel.md", "---\nagent: sentinel\nmodel: gemini-3.8-pro\n---\nTest $1.")
	writeCommand(t, w.Dir(), ".blitz/commands/ghost.md", "---\nagent: ghost\n---\nBoo.")
	writeCommand(t, w.Dir(), ".blitz/commands/broken.md", "---\nmodel: broken\n---\nx")
	ctx := context.Background()

	turn := &api.Turn{Text: "/sentinel cart"}
	opts, err := w.expandCommand(ctx, turn)
	require.NoError(t, err)
	assert.Equal(t, "Test cart.", turn.Prompt)
	assert.Len(t, opts, 2, "the agent and the model")

	_, err = w.expandCommand(ctx, &api.Turn{Text: "/ghost"})
	var unknown *api.UnknownAgentError
	assert.ErrorAs(t, err, &unknown)
	_, err = w.expandCommand(ctx, &api.Turn{Text: "/broken"})
	assert.ErrorContains(t, err, `/broken: model "broken": no such model`)
}

// A skill whose name isn't a valid command, or that a bundled command
// already has, isn't a command.
func TestSkillsAsCommandsSkipClashes(t *testing.T) {
	w := openTest(t)
	dir := t.TempDir()
	for name, desc := range map[string]string{"review": "a skill named like a bundled command", "Bad_Name!": "invalid"} {
		writeCommand(t, dir, name+"/SKILL.md", "---\nname: "+name+"\ndescription: "+desc+"\n---\nDo it.")
	}
	require.NoError(t, w.Skills().DiscoverExternal([]string{dir}))
	byName, err := w.commands()
	require.NoError(t, err)
	assert.Equal(t, "bundled", byName["review"].Source)
	_, ok := byName["bad_name!"]
	assert.False(t, ok, "an invalid name became a command")
}

// A skill's allowed-tools hold /skill-name to them, as a command's do,
// with the skill tools its files and scripts need; none means no limit
// (N26 engine-sub-2#17).
func TestSkillCommandAllowedTools(t *testing.T) {
	w := openTest(t)
	dir := t.TempDir()
	writeCommand(t, dir, "notes/SKILL.md", "---\nname: notes\ndescription: d\nallowed-tools: Read, Bash(git *)\n---\nDo it.")
	writeCommand(t, dir, "legacy/SKILL.md", "---\nname: legacy\ndescription: d\nallowed_tools: Grep\n---\nDo it.")
	writeCommand(t, dir, "open/SKILL.md", "---\nname: open\ndescription: d\n---\nDo it.")
	require.NoError(t, w.Skills().DiscoverExternal([]string{dir}))
	byName, err := w.commands()
	require.NoError(t, err)
	skillTools := []string{"activate_skill", "read_skill_file", "run_skill_script"}
	tests := map[string][]string{
		"notes":  append([]string{"Read", "Bash(git *)"}, skillTools...),
		"legacy": append([]string{"Grep"}, skillTools...),
		"open":   nil,
	}
	for name, want := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, want, byName[name].AllowedTools)
		})
	}
}
