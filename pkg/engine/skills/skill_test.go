// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hostSkill writes a skill named s with a script into a new directory and
// returns it as discovered, with the skill's directory.
func hostSkill(t *testing.T) (*Skill, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "s")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "scripts"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: s\n---\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "scripts", "run.py"), []byte("print(1)"), 0o644))
	p, err := NewProvider()
	require.NoError(t, err)
	require.NoError(t, p.DiscoverExternal([]string{filepath.Dir(dir)}))
	s, ok := p.Get("s")
	require.True(t, ok)
	return s, dir
}

// TestParseSkillMDRejects checks each malformed SKILL.md is refused.
func TestParseSkillMDRejects(t *testing.T) {
	cases := map[string]struct{ doc, want string }{
		"no frontmatter":       {"just text", "starting"},
		"no closing delimiter": {"---\nname: x\n", "closing"},
		"bad yaml":             {"---\nname: [x\n---\n", "frontmatter"},
		"no name":              {"---\ndescription: x\n---\n", "name"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseSkillMD([]byte(tc.doc), "SKILL.md")
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

// TestMatches checks matching on name, description and tags, ignoring case.
func TestMatches(t *testing.T) {
	s := &Skill{SkillMetadata: SkillMetadata{Name: "deploy", Description: "Ship containers", Tags: []string{"Docker"}}}
	for q, want := range map[string]bool{"DEP": true, "contain": true, "docker": true, "python": false} {
		t.Run(q, func(t *testing.T) {
			assert.Equal(t, want, s.Matches(q))
		})
	}
}

// TestReadScript checks reading scripts from disk and from built-in skills,
// and refusing paths outside the skill.
func TestReadScript(t *testing.T) {
	s, _ := hostSkill(t)
	b, err := s.ReadScript("scripts/run.py")
	require.NoError(t, err)
	assert.Equal(t, "print(1)", string(b))
	_, err = s.ReadScript("../x.py")
	assert.Error(t, err, "outside the skill")

	p, err := NewProvider()
	require.NoError(t, err)
	builtin, ok := p.Get("code-review")
	require.True(t, ok)
	b, err = builtin.ReadScript("SKILL.md")
	require.NoError(t, err)
	assert.Contains(t, string(b), "name:")
	_, err = builtin.ReadScript("../other/SKILL.md")
	assert.Error(t, err, "outside the built-in skill")
	_, err = (&Skill{}).ReadScript("x")
	assert.Error(t, err, "a skill with no files")
}

// TestSkillFilesErrors checks hashing and copying a skill whose files are
// missing or unreadable.
func TestSkillFilesErrors(t *testing.T) {
	_, err := (&Skill{}).ContentHash()
	assert.Error(t, err, "no files to hash")
	assert.Error(t, (&Skill{}).CopyTo(t.TempDir()), "no files to copy")

	s, dir := hostSkill(t)
	require.NoError(t, os.Symlink("/etc/hosts", filepath.Join(dir, "link")))
	out := t.TempDir()
	require.NoError(t, s.CopyTo(out))
	assert.FileExists(t, filepath.Join(out, "scripts", "run.py"))
	assert.NoFileExists(t, filepath.Join(out, "link"), "symbolic links aren't copied")

	script := filepath.Join(dir, "scripts", "run.py")
	require.NoError(t, os.Chmod(script, 0o000))
	t.Cleanup(func() { _ = os.Chmod(script, 0o644) })
	if _, err := os.ReadFile(script); err == nil {
		t.Skip("running with privileges that ignore file modes")
	}
	_, err = s.ContentHash()
	assert.Error(t, err, "an unreadable file")
	assert.Error(t, s.CopyTo(t.TempDir()), "an unreadable file")

	require.NoError(t, os.RemoveAll(dir))
	_, err = s.ContentHash()
	assert.Error(t, err, "the directory is gone")
	assert.Error(t, s.CopyTo(t.TempDir()), "the directory is gone")
	_, err = s.ScriptPath("scripts/run.py")
	assert.Error(t, err, "the directory is gone")
}

// TestDefinitionDetails checks tier names, the unspecified language, the
// resource category short form, the legacy allowed_tools key and the
// remaining definition problems.
func TestDefinitionDetails(t *testing.T) {
	assert.Equal(t, "TIER_UNSPECIFIED", HITLTier(99).String())
	assert.Equal(t, "document_text", ResourceRequirement{Category: "RESOURCE_CATEGORY_DOCUMENT_TEXT"}.CategoryName())

	s, err := ParseSkillMD([]byte("---\nname: x\nallowed_tools: Read, Bash\nexecution_hints: {timeout_seconds: -5}\nscripts:\n  - language: unspecified\n    inline_code: \"x\"\n---\n"), "")
	require.NoError(t, err)
	assert.Equal(t, "Read, Bash", s.AllowedToolsLegacy, "the legacy key is read")
	require.Len(t, s.Scripts, 1)
	assert.Equal(t, LanguageUnspecified, s.Scripts[0].Language)
	assert.Contains(t, s.Problems, "execution_hints: timeout_seconds can't be negative")
	assert.Contains(t, s.Problems, "scripts[0]: needs a name")
}

// TestEvaluateBlocks checks the policy reasons not covered elsewhere: an
// unhashable skill with scripts, an untrusted project root, a denied tool
// without scopes, and trusted hashes when there is no hash.
func TestEvaluateBlocks(t *testing.T) {
	s := skillFrom(t, withScript("tool_requirements:\n  - name: Bash"))
	p := defaultPolicy()
	p.UntrustedRoots = []string{"/elsewhere", filepath.Dir(s.HostDir())}
	p.DenyTools = []string{"bash"}
	ev := Evaluate(s, p)
	all := strings.Join(ev.Blocked, "\n")
	assert.Contains(t, all, "settings aren't trusted")
	assert.Contains(t, all, "needs Bash, denied")

	require.NoError(t, os.RemoveAll(s.HostDir()))
	p = defaultPolicy()
	p.TrustedHashes = []string{"sha256:abc"}
	ev = Evaluate(s, p)
	all = strings.Join(ev.Blocked, "\n")
	assert.Contains(t, all, "content can't be hashed")
	assert.Contains(t, all, "its content (none)")

	assert.Empty(t, untrustedRoot(&Skill{}, []string{"/"}), "built-in skills have no root")
}

// The front matter ends at a --- line only, so a --- inside a value
// keeps the keys after it (N26 engine-sub-2#2); Render quotes what needs
// it, so Studio's file reads back as written.
func TestFrontMatterEndsAtALine(t *testing.T) {
	tests := map[string]string{
		"--- inside a value": "---\nname: s\ndescription: Slides from notes --- fast\nagents: [writer]\nexecution_hints: {requires_human_approval: true}\n---\nBody.\n",
		"a byte order mark":  "\ufeff---\nname: s\ndescription: Slides from notes --- fast\nagents: [writer]\nexecution_hints: {requires_human_approval: true}\n---\nBody.\n",
	}
	for name, doc := range tests {
		t.Run(name, func(t *testing.T) {
			s, err := ParseSkillMD([]byte(doc), "SKILL.md")
			require.NoError(t, err)
			assert.Equal(t, "Slides from notes --- fast", s.Description)
			assert.Equal(t, []string{"writer"}, s.Agents)
			assert.Equal(t, Tier3MandatoryApproval, s.DeclaredTier())
			assert.Equal(t, "Body.", s.Content)
		})
	}
	for _, desc := range []string{"Slides from notes --- fast", "--- leads", "two\n---\nlines", "true", "1.10", "null", "a: b"} {
		t.Run("render "+desc, func(t *testing.T) {
			data, err := Render(nil, Spec{Name: "s", Description: desc, Agents: []string{"writer", "yes"}, Instructions: "Body."})
			require.NoError(t, err)
			s, err := ParseSkillMD(data, "SKILL.md")
			require.NoError(t, err, string(data))
			assert.Equal(t, desc, s.Description, string(data))
			assert.Equal(t, []string{"writer", "yes"}, s.Agents)
			assert.Equal(t, "Body.", s.Content)
		})
	}
}

// A typo where Blitz would lose protection silently is a problem (which
// keeps the skill's scripts from running); other tools' keys aren't
// (N26 engine-sub-2#3).
func TestUnknownKeysAreProblems(t *testing.T) {
	tests := []struct {
		name, front string
		want        []string
	}{
		{"execution_hints typo", "execution_hints:\n  require_human_approval: true\n", []string{`execution_hints: unknown key "require_human_approval" (did you mean "requires_human_approval"?)`}},
		{"scripts typo", "scripts:\n  - name: a\n    language: python\n    relative_path: scripts/a.py\n    writes_workspace: true\n", []string{`scripts[0]: unknown key "writes_workspace"`}},
		{"compiled_reference typo", "compiled_reference: {sha256: x}\n", []string{`compiled_reference: unknown key "sha256"`}},
		{"agents misspelt", "agent: [reviewer]\n", []string{`unknown key "agent" (did you mean "agents"?)`}},
		{"one letter off", "trigger_phrase: [x]\nagnets: [a]\n", []string{`unknown key "trigger_phrase" (did you mean "trigger_phrases"?)`, `unknown key "agnets" (did you mean "agents"?)`}},
		{"Claude Code's agent", "agent: Explore\ncontext: fork\nmodel: opus\nuser-invocable: true\n", nil},
		{"known keys", "agents: [a]\nexecution_hints: {hitl_tier: tier_2, writes_workspace: true, custom_hints: {network: true}}\n", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := ParseSkillMD([]byte("---\nname: s\n"+tc.front+"---\n"), "SKILL.md")
			require.NoError(t, err)
			assert.Equal(t, tc.want, s.Problems)
		})
	}
}

func TestSkillTypeClassification(t *testing.T) {
	t.Run("SkillTypeFromArtifacts", func(t *testing.T) {
		tests := []struct {
			name       string
			hasRefs    bool
			hasScripts bool
			want       int
		}{
			{"instructions only", false, false, SkillTypeInstructions},
			{"with references", true, false, SkillTypeReferences},
			{"with scripts only", false, true, SkillTypeScripts},
			{"with references and scripts", true, true, SkillTypeScripts},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, SkillTypeFromArtifacts(tc.hasRefs, tc.hasScripts))
			})
		}
	})

	t.Run("Skill.SkillType", func(t *testing.T) {
		var nilSkill *Skill
		assert.Equal(t, SkillTypeInstructions, nilSkill.SkillType())
		assert.Equal(t, SkillTypeInstructions, (&Skill{}).SkillType())
		assert.Equal(t, SkillTypeReferences, (&Skill{References: []string{"references/a.md"}}).SkillType())
		assert.Equal(t, SkillTypeScripts, (&Skill{SkillMetadata: SkillMetadata{Scripts: []ScriptDefinition{{Name: "run"}}}}).SkillType())
		assert.Equal(t, SkillTypeScripts, (&Skill{
			SkillMetadata: SkillMetadata{Scripts: []ScriptDefinition{{Name: "run"}}},
			References:    []string{"references/a.md"},
		}).SkillType())
	})
}

func TestProviderEffectiveSkillType(t *testing.T) {
	root := t.TempDir()
	writeSkill := func(name, front string, refs, scripts []string) {
		t.Helper()
		dir := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\n"+front+"---\nBody\n"), 0o644))
		for _, r := range refs {
			p := filepath.Join(dir, "references", r)
			require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
			require.NoError(t, os.WriteFile(p, []byte("ref"), 0o644))
		}
		for _, sc := range scripts {
			p := filepath.Join(dir, "scripts", sc)
			require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
			require.NoError(t, os.WriteFile(p, []byte("print(1)"), 0o644))
		}
	}

	writeSkill("s-simple", "", nil, nil)
	writeSkill("s-refs", "", []string{"guide.md"}, nil)
	writeSkill("s-scripts", "", nil, []string{"run.py"})
	writeSkill("s-both", "", []string{"guide.md"}, []string{"run.py"})
	writeSkill("m-simple", "skills: [s-simple]\n", nil, nil)
	writeSkill("m-refs", "skills: [s-simple, s-refs]\n", nil, nil)
	writeSkill("m-transitive", "skills: [m-refs, s-scripts]\n", nil, nil)
	writeSkill("m-cycle-a", "skills: [m-cycle-b, s-refs]\n", nil, nil)
	writeSkill("m-cycle-b", "skills: [m-cycle-a, s-simple]\n", nil, nil)
	writeSkill("m-missing", "skills: [does-not-exist, s-simple]\n", nil, nil)

	// Chain exceeding maxMembers to verify traversal cap.
	for i := range maxMembers + 4 {
		next := ""
		if i+1 < maxMembers+4 {
			next = "skills: [chain-" + string(rune('a'+i+1)) + "]\n"
		}
		var sc []string
		if i == maxMembers+3 {
			sc = []string{"late.py"}
		}
		writeSkill("chain-"+string(rune('a'+i)), next, nil, sc)
	}

	p, err := NewProvider()
	require.NoError(t, err)
	require.NoError(t, p.DiscoverExternal([]string{root}))

	// Agent-specific version override upgrades s-simple to Type 2 for "coder".
	overrideDir := filepath.Join(t.TempDir(), "s-simple")
	require.NoError(t, os.MkdirAll(filepath.Join(overrideDir, "references"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, "SKILL.md"), []byte("---\nname: s-simple\n---\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, "references", "extra.md"), []byte("x"), 0o644))
	p.SetVersions(func(agent string) map[string]string {
		if agent == "coder" {
			return map[string]string{"s-simple": overrideDir}
		}
		return nil
	})

	var nilProv *Provider
	gotType, gotMeta := nilProv.EffectiveSkillType("blitz", "s-simple")
	assert.Equal(t, 0, gotType)
	assert.False(t, gotMeta)

	tests := []struct {
		name     string
		agent    string
		skill    string
		wantType int
		wantMeta bool
	}{
		{"empty name", "blitz", "", 0, false},
		{"unknown skill", "blitz", "nope", 0, false},
		{"type 1 simple", "blitz", "s-simple", SkillTypeInstructions, false},
		{"type 2 references", "blitz", "s-refs", SkillTypeReferences, false},
		{"type 3 scripts", "blitz", "s-scripts", SkillTypeScripts, false},
		{"type 3 refs+scripts", "blitz", "s-both", SkillTypeScripts, false},
		{"meta simple", "blitz", "m-simple", SkillTypeInstructions, true},
		{"meta refs", "blitz", "m-refs", SkillTypeReferences, true},
		{"meta transitive scripts", "blitz", "m-transitive", SkillTypeScripts, true},
		{"meta cycle safe", "blitz", "m-cycle-a", SkillTypeReferences, true},
		{"meta missing member ignored", "blitz", "m-missing", SkillTypeInstructions, true},
		{"meta bounded by maxMembers", "blitz", "chain-a", SkillTypeInstructions, true},
		{"agent version override", "coder", "s-simple", SkillTypeReferences, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, meta := p.EffectiveSkillType(tc.agent, tc.skill)
			assert.Equal(t, tc.wantType, st)
			assert.Equal(t, tc.wantMeta, meta)
		})
	}
}
