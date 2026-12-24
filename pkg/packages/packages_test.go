// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0
package packages

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
)

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(text), 0o644))
}

// archive is a GitHub archive of files, under repo-ref/ as GitHub's are.
func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for p, text := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: "skills-main/" + p, Mode: 0o644, Size: int64(len(text)), Typeflag: tar.TypeReg}))
		_, err := tw.Write([]byte(text))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	return b.Bytes()
}

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, err := zw.Write(raw)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return b.Bytes()
}

type registry map[string]map[string]string

func (r registry) Fetch(_ context.Context, host, kind, name, rng string) (string, map[string]string, error) {
	files, ok := r[kind+"/"+name]
	if !ok || host != "blitz.acme.com" {
		return "", nil, errors.New("not in the registry")
	}
	return "1.4.2", files, nil
}

func setupAddFixture(t *testing.T) (root, src string, opts Options) {
	t.Helper()
	root = Root(t.TempDir())
	src = t.TempDir()
	write(t, src, "tone/SKILL.md", "---\nname: tone\ndescription: Our tone\n---\nBe kind.\n")
	write(t, src, "tone/references/style.md", "Short sentences.")
	write(t, src, "agents/writer.md", "---\nname: writer\ndescription: Writes\n---\nWrite.\n")
	write(t, src, "brief.flow.yaml", "description: A brief\nnodes: []\n")
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/acme/skills/tar.gz/main" {
			http.NotFound(w, r)
			return
		}
		assert.Equal(t, "Bearer gh-token", r.Header.Get("Authorization"))
		_, _ = w.Write(archive(t, map[string]string{
			"sql/a/SKILL.md": "---\nname: a\ndescription: A\n---\nA.\n",
			"sql/b/SKILL.md": "---\nname: b\ndescription: B\n---\nB.\n",
			"README.md":      "x",
		}))
	}))
	t.Cleanup(gh.Close)
	reg := registry{"skill/sql-review": {"skills/sql-review/SKILL.md": "---\nname: sql-review\ndescription: Reviews SQL\n---\nReview.\n"}}
	opts = Options{Registry: reg, GitHubBase: gh.URL, GitHubToken: "gh-token"}
	return root, src, opts
}

func lockEntryKeys(entries []agentpkg.LockEntry) []string {
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, e.Kind+"/"+e.Name)
	}
	return keys
}

// PK-12: packages added from a folder, GitHub and the registry, each locked.
func TestAddAndVerify(t *testing.T) {
	ctx := context.Background()
	root, src, o := setupAddFixture(t)

	tests := []struct {
		uri  string
		kind string
		want []string
	}{
		{"file://" + filepath.Join(src, "tone"), "", []string{"skill/tone"}},
		{filepath.Join(src, "agents", "writer.md"), "", []string{"agent/writer"}},
		{filepath.Join(src, "brief.flow.yaml"), "", []string{"workflow/brief"}},
		{"github://acme/skills/sql", "", []string{"skill/a", "skill/b"}},
		{"blitz://blitz.acme.com/skill/sql-review@1.x", "", []string{"skill/sql-review"}},
	}
	for _, tt := range tests {
		t.Run(tt.uri, func(t *testing.T) {
			opts := o
			opts.Kind = tt.kind
			added, err := Add(ctx, root, tt.uri, opts)
			require.NoError(t, err)
			for _, e := range added {
				assert.NotEmpty(t, e.SHA256)
			}
			assert.Equal(t, tt.want, lockEntryKeys(added))
		})
	}

	lock, err := agentpkg.ReadLock(filepath.Join(root, agentpkg.LockFile))
	require.NoError(t, err)
	assert.Equal(t, "1.4.2", lock.Assets["skill/sql-review"].Version)
	assert.Equal(t, "github://acme/skills@main/sql", lock.Assets["skill/a"].URI)
	b, err := os.ReadFile(filepath.Join(root, "skills", "tone", "references", "style.md"))
	require.NoError(t, err)
	assert.Equal(t, "Short sentences.", string(b))

	// PK-15: verify locked assets as verified, then modified and missing.
	results, err := Verify(root)
	require.NoError(t, err)
	for _, r := range results {
		assert.Equal(t, Verified, r.Status, r.Key)
	}
	write(t, root, "skills/tone/SKILL.md", "---\nname: tone\n---\nChanged.\n")
	require.NoError(t, os.Remove(filepath.Join(root, "agents", "writer.md")))
	results, err = Verify(root)
	require.NoError(t, err)
	by := map[string]string{}
	for _, r := range results {
		by[r.Key] = r.Status
	}
	assert.Equal(t, Modified, by["skill/tone"])
	assert.Equal(t, Missing, by["agent/writer"])
	assert.Equal(t, Verified, by["workflow/brief"])
}

// PK-12: re-adding from the same package replaces; workspace-owned assets
// are protected unless Force is set (including skill dirs without SKILL.md).
func TestAddOwnershipAndForce(t *testing.T) {
	ctx := context.Background()
	root, src, o := setupAddFixture(t)

	_, err := Add(ctx, root, "file://"+filepath.Join(src, "tone"), o)
	require.NoError(t, err)
	_, err = Add(ctx, root, "file://"+filepath.Join(src, "tone"), o)
	assert.NoError(t, err)

	write(t, root, "rules/mine.md", "Mine.")
	write(t, src, "rules/mine.md", "Theirs.")
	_, err = Add(ctx, root, filepath.Join(src, "rules", "mine.md"), o)
	assert.ErrorIs(t, err, ErrTaken)

	forced := o
	forced.Force = true
	_, err = Add(ctx, root, filepath.Join(src, "rules", "mine.md"), forced)
	assert.NoError(t, err)

	// A skill's folder of the workspace's own without a SKILL.md is its
	// own too (security review packages#5): kept, not replaced.
	write(t, root, "skills/mynotes/notes.md", "my notes")
	write(t, src, "skills/mynotes/SKILL.md", "---\nname: mynotes\ndescription: d\n---\nx\n")
	_, err = Add(ctx, root, "file://"+filepath.Join(src, "skills", "mynotes"), o)
	assert.ErrorIs(t, err, ErrTaken)
	assert.FileExists(t, filepath.Join(root, "skills", "mynotes", "notes.md"))
}

func TestAddErrors(t *testing.T) {
	ctx := context.Background()
	root, src, o := setupAddFixture(t)

	notFetched := []string{"castor://tone", "mod://github.com/acme/x@v1", "maven://a:b:1"}
	for _, uri := range notFetched {
		t.Run("not_fetched_"+uri, func(t *testing.T) {
			_, err := Add(ctx, root, uri, o)
			assert.ErrorIs(t, err, ErrNotFetched)
		})
	}

	errCases := []struct {
		name string
		uri  string
		opts Options
		want string
	}{
		{"github_404", "github://acme/nope", o, "404"},
		{"github_missing_subpath", "github://acme/skills/missing", o, "no such file"},
		{"blitz_no_registry", "blitz://blitz.acme.com/skill/sql-review", Options{}, "registry"},
		{"blitz_unknown_host", "blitz://other.example/skill/x", o, "not in the registry"},
		{"missing_file", filepath.Join(src, "nothing"), o, "no such file"},
		{"empty_uri", "", o, ""},
	}
	for _, tt := range errCases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Add(ctx, root, tt.uri, tt.opts)
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

// PK-13, PK-14: the assets compiled into one manifest (and Castor's), and
// checked: what Blitz refuses, what's worth fixing.
func TestCompileAndValidate(t *testing.T) {
	ws := t.TempDir()
	root := Root(ws)
	write(t, root, "skills/tone/SKILL.md", "---\nname: tone\ndescription: Our tone\n---\nBe kind. See [the style](references/style.md), [gone](references/gone.md) and [the web](https://example.com).\n")
	write(t, root, "skills/tone/references/style.md", "Short.")
	write(t, root, "agents/writer.md", "---\nname: writer\nskills: [tone@1.x]\n---\nWrite.\n")
	write(t, root, "workflows/brief.flow.yaml", "description: A brief\nnodes: [{id: a, type: nope}]\n")
	write(t, root, "evals/cases.md", "| ID | Prompt | Output |\n|---|---|---|\n| a | b | c |\n")
	write(t, root, "skills/Bad Name/SKILL.md", "x")
	write(t, root, "agents/.draft.md", "hidden: not an asset")

	check := func(p string, data []byte) (bool, []string) {
		if strings.Contains(p, "/references/") {
			return false, nil
		}
		if strings.Contains(string(data), "type: nope") {
			return true, []string{p + ": a step type Blitz hasn't"}
		}
		return true, nil
	}
	found := Validate(root, check)
	assert.Empty(t, Validate(t.TempDir(), nil), "nothing there")
	assert.Len(t, Validate(root, nil), len(Validate(root, func(string, []byte) (bool, []string) { return true, nil })), "no checker: the warnings alone")
	by := map[string]Finding{}
	for _, f := range found {
		by[f.Key] = f
	}
	assert.Contains(t, by["skill/tone"].Warnings, "skills/tone/SKILL.md links to references/gone.md, which it hasn't")
	assert.Contains(t, by["agent/writer"].Warnings[0], "no description")
	assert.NotEmpty(t, by["workflow/brief"].Problems, "a step type Blitz hasn't")
	assert.NotEmpty(t, by["skill/Bad Name"].Problems)
	assert.NotContains(t, by, "eval/cases", "fine")

	wrote, err := Compile(root, false)
	require.NoError(t, err)
	assert.Len(t, wrote, 1)

	// Compile with lockfile metadata and Castor manifest enabled.
	lock := agentpkg.Lock{
		Version: "1",
		Assets: map[string]agentpkg.LockEntry{
			"skill/tone": {Kind: "skill", Name: "tone", URI: "blitz://acme/skill/tone", Version: "2.1.0"},
		},
	}
	require.NoError(t, lock.Write(filepath.Join(root, agentpkg.LockFile)))

	wrote, err = Compile(root, true)
	require.NoError(t, err)
	assert.Len(t, wrote, 2)
	var m agentpkg.Manifest
	b, err := os.ReadFile(filepath.Join(root, agentpkg.ManifestFile))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &m))
	assert.Equal(t, 1, m.Schema)
	assert.Equal(t, "Our tone", m.Assets["skill/tone"].Description)
	assert.Equal(t, "blitz://acme/skill/tone", m.Assets["skill/tone"].SourceURI)
	assert.Equal(t, "2.1.0", m.Assets["skill/tone"].Version)
	assert.Equal(t, []agentpkg.Dep{{Name: "tone", Version: "1.x"}}, m.Assets["agent/writer"].Deps)
	var castor map[string]map[string]any
	b, err = os.ReadFile(filepath.Join(root, "skills_manifest.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &castor))
	assert.Contains(t, castor["tone"]["instructions"], "Be kind.")
	assert.Equal(t, map[string]any{"style.md": "Short."}, castor["tone"]["references"])
	assert.Equal(t, m.Assets["skill/tone"].SHA256, castor["tone"]["sha256_hash"])
}

func TestFrontMatterAndDeps(t *testing.T) {
	assert.Equal(t, "", Description("rule", "no front matter"))
	head, body := frontMatter("---\nunclosed")
	assert.Empty(t, head)
	assert.Equal(t, "---\nunclosed", body)

	tests := []struct {
		name string
		kind string
		text string
		want []agentpkg.Dep
	}{
		{"non_agent", "skill", "---\nskills: [tone]\n---\n", nil},
		{"invalid_yaml", "agent", "---\nskills: [\n---\n", nil},
		{"valid_deps", "agent", "---\nskills: [tone@1.x]\n---\n", []agentpkg.Dep{{Name: "tone", Version: "1.x"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, deps(tt.kind, tt.text))
		})
	}
}

// What a folder or file holds: a folder laid out as .agents, a folder of
// skills, and a file of the kind its folder names.
func TestFromFolder(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	write(t, src, "layout/rules/brief.md", "Be brief.")
	write(t, src, "layout/evals/cases.md", "| ID |")
	write(t, src, "many/a/SKILL.md", "---\nname: a\n---\nA.")
	write(t, src, "many/b/SKILL.md", "---\nname: b\n---\nB.")
	write(t, src, "many/notes.txt", "not a skill")
	write(t, src, "many/other/readme.txt", "not a skill dir")
	write(t, src, "guardrails/pii.md", "No PII.")

	tests := []struct {
		name string
		path string
		kind string
		want []string
	}{
		{"layout", filepath.Join(src, "layout"), "", []string{"eval/cases", "rule/brief"}},
		{"folder_of_skills", filepath.Join(src, "many"), "", []string{"skill/a", "skill/b"}},
		{"inferred_kind", filepath.Join(src, "guardrails", "pii.md"), "", []string{"guardrail/pii"}},
		{"explicit_kind", filepath.Join(src, "guardrails", "pii.md"), "rule", []string{"rule/pii"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			added, err := Add(ctx, Root(t.TempDir()), tt.path, Options{Kind: tt.kind})
			require.NoError(t, err)
			assert.Equal(t, tt.want, lockEntryKeys(added))
		})
	}
}

func TestFromFolderErrors(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	write(t, src, "guardrails/pii.md", "No PII.")
	write(t, src, "Bad Name.md", "x")
	write(t, src, "notes.txt", "x")
	write(t, src, "empty/readme.txt", "x")
	write(t, src, "broken/skills/Bad Name/SKILL.md", "x")

	tests := []struct {
		name string
		path string
		kind string
		want string
	}{
		{"skill_kind_for_file", filepath.Join(src, "guardrails", "pii.md"), "skill", "--kind"},
		{"bad_asset_name", filepath.Join(src, "Bad Name.md"), "", "isn't a name"},
		{"non_asset_ext", filepath.Join(src, "notes.txt"), "", "isn't an asset"},
		{"empty_dir", filepath.Join(src, "empty"), "", "holds no agent"},
		{"skipped_asset", filepath.Join(src, "broken"), "", "Bad Name"},
		{"missing_path", filepath.Join(src, "nope"), "", "no such file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Add(ctx, Root(t.TempDir()), tt.path, Options{Kind: tt.kind})
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestSingleAndCopyDirEdgeCases(t *testing.T) {
	_, err := single(t.TempDir(), "missing.md", "agent", "missing")
	assert.Error(t, err)

	_, err = single(t.TempDir(), "x.md", "unknown", "x")
	assert.ErrorContains(t, err, "--kind")

	// copyDir skips non-regular files (symlinks) and reports read/walk errors.
	src := t.TempDir()
	write(t, src, "SKILL.md", "---\nname: s\n---\nBody.\n")
	require.NoError(t, os.Symlink(filepath.Join(src, "SKILL.md"), filepath.Join(src, "link.md")))
	dst := filepath.Join(t.TempDir(), "out")
	require.NoError(t, copyDir(src, dst))
	assert.FileExists(t, filepath.Join(dst, "SKILL.md"))
	assert.NoFileExists(t, filepath.Join(dst, "link.md"))

	assert.Error(t, copyDir(filepath.Join(src, "does-not-exist"), t.TempDir()))

	// Unreadable file inside a skill folder triggers error in fromSkillDir and fromSkillsDir.
	unreadableSkill := filepath.Join(t.TempDir(), "locked")
	write(t, unreadableSkill, "SKILL.md", "---\nname: locked\n---\nBody.\n")
	secret := filepath.Join(unreadableSkill, "secret.md")
	require.NoError(t, os.WriteFile(secret, []byte("secret"), 0o000))
	t.Cleanup(func() { _ = os.Chmod(secret, 0o644) })

	_, err = fromFolder(unreadableSkill, "")
	assert.Error(t, err)

	parent := filepath.Dir(unreadableSkill)
	_, err = fromFolder(parent, "")
	assert.Error(t, err)
}

// A GitHub archive that isn't one, or holds a path out of its folder: the
// first refused, the second's path left out.
func TestFetchGitHub(t *testing.T) {
	ctx := context.Background()
	var body []byte
	var gotAuth string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write(body)
	}))
	defer gh.Close()

	o := Options{GitHubBase: gh.URL, HTTP: gh.Client()}
	body = []byte("not a gzip")
	_, err := Add(ctx, Root(t.TempDir()), "github://acme/skills", o)
	assert.Error(t, err)
	assert.Empty(t, gotAuth)

	body = archive(t, map[string]string{"../evil/SKILL.md": "x", "tone/SKILL.md": "---\nname: tone\n---\nT."})
	o.GitHubToken = "tok-123"
	added, err := Add(ctx, Root(t.TempDir()), "github://acme/skills", o)
	require.NoError(t, err)
	require.Len(t, added, 1)
	assert.Equal(t, "tone", added[0].Name)
	assert.Equal(t, "Bearer tok-123", gotAuth)

	errCases := []struct {
		name string
		opts Options
	}{
		{"bad_url", Options{GitHubBase: "http://\x7f"}},
		{"unreachable", Options{GitHubBase: "http://127.0.0.1:1"}},
	}
	for _, tt := range errCases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Add(ctx, Root(t.TempDir()), "github://acme/skills", tt.opts)
			assert.Error(t, err)
		})
	}
}

// A lockfile that doesn't read stops Add, Verify and Compile; an assets
// folder that can't be written stops Add.
func TestBrokenLock(t *testing.T) {
	ctx := context.Background()
	root := Root(t.TempDir())
	write(t, root, agentpkg.LockFile, "{nope")
	_, err := Add(ctx, root, "x", Options{})
	assert.Error(t, err)
	_, err = Verify(root)
	assert.Error(t, err)
	_, err = Compile(root, false)
	assert.Error(t, err)
	src := t.TempDir()
	write(t, src, "agents/a.md", "---\nname: a\n---\nA.")
	ro := Root(t.TempDir())
	write(t, ro, "agents/.keep", "")
	require.NoError(t, os.Chmod(filepath.Join(ro, "agents"), 0o500))
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(ro, "agents"), 0o755) })
	_, err = Add(ctx, ro, filepath.Join(src, "agents", "a.md"), Options{})
	assert.Error(t, err, "can't write")
}

// A manifest that can't be written says so.
func TestCompileUnwritable(t *testing.T) {
	root := Root(t.TempDir())
	write(t, root, "agents/a.md", "---\nname: a\n---\nA.")
	require.NoError(t, os.Chmod(root, 0o500))
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	_, err := Compile(root, true)
	assert.Error(t, err)
}

// A fetched archive expands to at most maxArchiveFiles files and maxArchiveBytes
// bytes (security review packages#4: a crafted one could fill the disk).
func TestUntarCapsAndErrors(t *testing.T) {
	var tooMany bytes.Buffer
	zw := gzip.NewWriter(&tooMany)
	tw := tar.NewWriter(zw)
	for i := range maxArchiveFiles + 1 {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: fmt.Sprintf("repo/f%d.txt", i), Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}))
		_, err := tw.Write([]byte("x"))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	assert.ErrorContains(t, untar(&tooMany, t.TempDir()), "more than 20000 files")

	// Truncated tar entry inside valid gzip triggers read error on entry body.
	var truncTar bytes.Buffer
	ttw := tar.NewWriter(&truncTar)
	require.NoError(t, ttw.WriteHeader(&tar.Header{Name: "repo/a.txt", Mode: 0o644, Size: 100, Typeflag: tar.TypeReg}))
	_, err := ttw.Write([]byte("short"))
	require.NoError(t, err)
	truncGzip := gzipBytes(t, truncTar.Bytes())

	// Blocking file triggers MkdirAll error; blocking dir triggers WriteFile error.
	mkdirBlocked := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(mkdirBlocked, "sub"), []byte("file"), 0o644))
	writeBlocked := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(writeBlocked, "a.txt"), 0o755))

	tests := []struct {
		name     string
		data     []byte
		dir      string
		maxBytes int64
		want     string
	}{
		{"corrupt_tar", gzipBytes(t, []byte("not a tar header at all")), t.TempDir(), maxArchiveBytes, ""},
		{"truncated_entry", truncGzip, t.TempDir(), maxArchiveBytes, "EOF"},
		{"oversized_bytes", archive(t, map[string]string{"a.txt": "0123456789"}), t.TempDir(), 5, "more than"},
		{"mkdir_error", archive(t, map[string]string{"sub/a.txt": "x"}), mkdirBlocked, maxArchiveBytes, ""},
		{"write_error", archive(t, map[string]string{"a.txt": "x"}), writeBlocked, maxArchiveBytes, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := untarLimited(bytes.NewReader(tt.data), tt.dir, maxArchiveFiles, tt.maxBytes)
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.want)
		})
	}
}
