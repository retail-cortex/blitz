// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package commands

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAndExpand(t *testing.T) {
	c, err := Parse("fix", "project", "", []byte("---\ndescription: Fix an issue\nargument-hint: <issue>\nagent: qa\nallowed-tools: Read, Grep Bash(git *)\nmode: plan\n---\nFix issue #$1 ($ARGUMENTS).\n"))
	require.NoError(t, err)
	assert.Equal(t, "Fix an issue", c.Description, "parsed %+v", c)
	assert.Equal(t, "<issue>", c.ArgumentHint, "parsed %+v", c)
	assert.Equal(t, "qa", c.Agent, "parsed %+v", c)
	assert.True(t, c.Plan, "parsed %+v", c)
	assert.Equal(t, []string{"Read", "Grep", "Bash(git *)"}, c.AllowedTools, "parsed %+v", c)
	got := c.Expand("42 urgent")
	assert.Equal(t, "Fix issue #42 (42 urgent).", got, "expand %q", got)
	plain, _ := Parse("note", "user", "", []byte("# Summarize\nSummarize the diff."))
	assert.Equal(t, "Summarize", plain.Description, "plain %+v / %q", plain, plain.Expand("focus on tests"))
	assert.Equal(t, "# Summarize\nSummarize the diff.\n\nfocus on tests", plain.Expand("focus on tests"), "plain %+v / %q", plain, plain.Expand("focus on tests"))
	assert.Equal(t, "# Summarize\nSummarize the diff.", plain.Expand(""), "plain %+v / %q", plain, plain.Expand("focus on tests"))
	two, _ := Parse("x", "user", "", []byte("$1 then $2, not $10"))
	got = two.Expand("a")
	assert.Equal(t, "a then , not a0", got, "positional %q", got)
	for _, bad := range []string{"---\nmode: fast\n---\nx", "---\ndescription: x\n", "---\n---\n   "} {
		t.Run(bad, func(t *testing.T) {
			_, err := Parse("b", "user", "", []byte(bad))
			assert.Error(t, err, "%q should fail", bad)
		})
	}
}

func TestLoadNamespacesAndBundled(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "db"), 0o755)
	os.WriteFile(filepath.Join(dir, "db", "migrate.md"), []byte("Run migrations."), 0o644)
	os.WriteFile(filepath.Join(dir, "Deploy.md"), []byte("Deploy it."), 0o644)
	os.WriteFile(filepath.Join(dir, "bad name.md"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)
	list, err := Load(dir, "project")
	var names []string
	for _, c := range list {
		names = append(names, c.Name)
	}
	assert.Equal(t, "db:migrate,deploy", strings.Join(names, ","), "loaded %v, err %v", names, err)
	assert.Error(t, err, "loaded %v, err", names)
	assert.Contains(t, err.Error(), "bad name", "loaded %v, err %v", names, err)
	list, err = Load(filepath.Join(dir, "missing"), "user")
	assert.Len(t, list, 0, "missing dir: %v %v", list, err)
	assert.NoError(t, err, "missing dir: %v", list)
	bundled := map[string]Command{}
	for _, c := range Bundled() {
		bundled[c.Name] = c
	}
	files, _ := fs.ReadDir(builtinFS, "builtin")
	assert.Len(t, bundled, len(files), "every bundled file parses: one that doesn't is skipped without a word")
	for _, name := range []string{"review", "security-review", "simplify", "verify", "grill-me", "setup", "spec", "skills-update", "agents-update", "rules-update", "reflect"} {
		t.Run(name, func(t *testing.T) {
			_, ok := bundled[name]
			assert.True(t, ok, "bundled command %s missing", name)
		})
	}
	assert.Empty(t, bundled["setup"].Agent, "/setup runs in-context on blitz via project-setup skill")
	assert.Equal(t, "project-setup", bundled["setup"].Skill, "/setup loads the project-setup skill")
	assert.Equal(t, "mid", bundled["setup"].Tier, "/setup runs at mid tier")
	assert.Contains(t, bundled["setup"].Body, "spec-writer skill", "/setup writes the specification first with the spec-writer skill")
	assert.Empty(t, bundled["spec"].Agent, "/spec runs in-context on blitz via spec-writer skill")
	assert.Equal(t, "spec-writer", bundled["spec"].Skill, "/spec loads the spec-writer skill")
	assert.Equal(t, "frontier", bundled["spec"].Tier, "/spec preserves frontier tier quality")
	assert.NotEmpty(t, bundled["spec"].AllowedTools, "/spec restricts tools to read/write without shell")
	assert.NotContains(t, bundled["spec"].AllowedTools, "run_shell_command")
	assert.Contains(t, bundled["spec"].Expand("a recipe app"), ".agents/specs/ in the order the work happens. a recipe app")
	assert.Contains(t, bundled["spec"].Body, "what kind of project", "/spec asks the kind first: not only software")
	assert.Equal(t, "harness-maintain", bundled["skills-update"].Skill)
	assert.Equal(t, "mid", bundled["skills-update"].Tier)
	assert.Contains(t, bundled["skills-update"].Body, "references/update.md")
	assert.Equal(t, "harness-maintain", bundled["agents-update"].Skill)
	assert.Equal(t, "mid", bundled["agents-update"].Tier)
	assert.Contains(t, bundled["agents-update"].Expand(""), "Update the agents")
	assert.Equal(t, "harness-maintain", bundled["rules-update"].Skill, "/rules update: the update's third mode")
	assert.Equal(t, "mid", bundled["rules-update"].Tier)
	assert.Contains(t, bundled["rules-update"].Expand(""), "Update the rules")
	assert.Equal(t, "harness-maintain", bundled["reflect"].Skill, "/reflect runs with harness-maintain")
	assert.Equal(t, "mid", bundled["reflect"].Tier)
	assert.Contains(t, bundled["reflect"].Body, "references/reflect.md")
	assert.Contains(t, bundled["reflect"].Expand("30"), "Evidence since: 30")
	assert.True(t, bundled["review"].Plan, "review should be read-only (plan), simplify shouldn't")
	assert.False(t, bundled["simplify"].Plan, "review should be read-only (plan), simplify shouldn't")
	// /grill-me <task> (BL-CLI-02): read-only, questions before any proposal.
	grill := bundled["grill-me"]
	assert.True(t, grill.Plan, "grill-me writes nothing")
	prompt := grill.Expand("add rate limiting")
	assert.Contains(t, prompt, "Task: add rate limiting")
	assert.Contains(t, prompt, "ask_user_question")
	assert.Contains(t, prompt, "Don't change any files.")
}

// /skills update, /agents update and /rules update name the update
// commands; the rest of /skills, /agents and /rules is the front ends'.
func TestAlias(t *testing.T) {
	for _, tc := range []struct{ name, args, wantName, wantArgs string }{
		{"skills", "update", "skills-update", ""},
		{"skills", " update  the auth spec ", "skills-update", "the auth spec"},
		{"Agents", "UPDATE x", "agents-update", "x"},
		{"rules", "update", "rules-update", ""},
		{"skills", "list", "skills", "list"},
		{"skills", "updated", "skills", "updated"},
		{"review", "update", "review", "update"},
		{"skills", "", "skills", ""},
	} {
		t.Run(tc.name+" "+tc.args, func(t *testing.T) {
			n, a := Alias(tc.name, tc.args)
			assert.Equal(t, tc.wantName, n)
			assert.Equal(t, tc.wantArgs, a)
		})
	}
}

// TestParseEdgeCases checks frontmatter and description corner cases.
func TestParseEdgeCases(t *testing.T) {
	_, err := Parse("b", "user", "", []byte("---\ndescription: [unclosed\n---\nx"))
	assert.ErrorContains(t, err, "frontmatter", "malformed YAML")

	_, err = Parse("b", "user", "", []byte("---\ndescription: x\n---"))
	assert.ErrorContains(t, err, "no prompt", "nothing after the closing line")

	c, err := Parse("b", "user", "", []byte("---\nallowed-tools: [Read, \" \", Bash(git *)]\n---\n#"))
	require.NoError(t, err)
	assert.Equal(t, []string{"Read", "Bash(git *)"}, c.AllowedTools, "a YAML list keeps the non-blank strings")
	assert.Empty(t, c.Description, "a heading with no text gives no description")

	long := strings.Repeat("a", 100)
	c, err = Parse("b", "user", "", []byte(long))
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("a", 79)+"…", c.Description, "a long first line is shortened")
}

// TestLoadReportsBadFiles checks that unreadable and malformed command files
// are reported while the rest load.
func TestLoadReportsBadFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "good.md"), []byte("Do it."), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "empty.md"), []byte("---\n---\n"), 0o644))
	require.NoError(t, os.Symlink(filepath.Join(dir, "gone.md"), filepath.Join(dir, "dangling.md")))
	locked := filepath.Join(dir, "locked")
	require.NoError(t, os.Mkdir(locked, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(locked, "x.md"), []byte("x"), 0o644))
	require.NoError(t, os.Chmod(locked, 0o000))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	list, err := Load(dir, "project")
	require.Len(t, list, 1)
	assert.Equal(t, "good", list[0].Name)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty.md", "the malformed file is named")
	assert.Contains(t, err.Error(), "dangling.md", "the unreadable file is reported")
	assert.Contains(t, err.Error(), "locked", "the unreadable folder is reported (N26 engine-sub-1 #14)")
}

// TestAllowedTools checks that allowed-tools is read strictly: a misspelt
// key or a value it can't read is the command's problem, and an empty one
// allows no tools, never all of them (N26 engine-sub-1 #12).
func TestAllowedTools(t *testing.T) {
	cases := []struct {
		name, front string
		want        []string
		problem     string
	}{
		{name: "none: no limit", front: "description: d", want: nil},
		{name: "a string", front: "allowed-tools: Read, Grep", want: []string{"Read", "Grep"}},
		{name: "a list", front: "allowed-tools: [Read]", want: []string{"Read"}},
		{name: "an empty list: no tools", front: "allowed-tools: []", want: []string{}},
		{name: "no value: no tools", front: "allowed-tools:", want: []string{}},
		{name: "an empty string: no tools", front: `allowed-tools: ""`, want: []string{}},
		{name: "Claude Code's disable-model-invocation", front: "disable-model-invocation: true\nallowed-tools: Read", want: []string{"Read"}},
		{name: "the underscore spelling", front: "allowed_tools: Read, Grep", problem: `unknown key "allowed_tools"`},
		{name: "camel case", front: "allowedTools: [Read]", problem: `unknown key "allowedTools"`},
		{name: "a mapping", front: "allowed-tools: {Read: true}", problem: "allowed-tools: line 2"},
		{name: "a number in the list", front: "allowed-tools: [Read, 3]", problem: "a tool's name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd, err := Parse("x", "user", "", []byte("---\n"+c.front+"\n---\nDo it."))
			if c.problem != "" {
				assert.ErrorContains(t, err, c.problem)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, cmd.AllowedTools)
		})
	}
}

func TestSkillAndTierFrontmatter(t *testing.T) {
	cases := []struct {
		name      string
		front     string
		wantSkill string
		wantTier  string
		wantErr   string
	}{
		{name: "none", front: "description: d", wantSkill: "", wantTier: ""},
		{name: "skill and frontier tier", front: "skill: spec-writer\ntier: frontier", wantSkill: "spec-writer", wantTier: "frontier"},
		{name: "tier normalized to lowercase", front: "skill:  project-setup \ntier:  Mid ", wantSkill: "project-setup", wantTier: "mid"},
		{name: "lightweight tier", front: "tier: LIGHTWEIGHT", wantTier: "lightweight"},
		{name: "invalid tier rejected", front: "tier: turbo", wantErr: `tier "turbo": must be lightweight, mid, or frontier`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := Parse("x", "project", "", []byte("---\n"+tc.front+"\n---\nRun it."))
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantSkill, cmd.Skill)
			assert.Equal(t, tc.wantTier, cmd.Tier)
		})
	}
}
