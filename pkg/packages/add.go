// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0
package packages

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
)

// Registry is an organization's registry, for blitz:// packages (the
// service's spec_016 RG-10): the version a range resolves to, and its
// files.
type Registry interface {
	Fetch(ctx context.Context, host, kind, name, rng string) (version string, files map[string]string, err error)
}

// Options are how Add adds: Kind says what a bare file is (an agent, a
// rule …) when its folder doesn't; Force replaces an asset of the name
// that didn't come from a package; Registry fetches blitz:// ones;
// GitHub is GitHub's archive address (codeload.github.com) and its token.
type Options struct {
	Kind        string
	Force       bool
	Registry    Registry
	GitHubBase  string
	GitHubToken string
	HTTP        *http.Client
}

// ErrNotFetched is a package Blitz doesn't fetch itself (castor://,
// mod://, maven://): Castor's cstr does.
var ErrNotFetched = errors.New("these aren't fetched by Blitz itself: use Castor's cstr for castor://, mod:// and maven:// packages, or a github://, file:// or blitz:// address")

// ErrTaken is an asset of the name the workspace has that didn't come from
// a package (or came from another): --force replaces it.
var ErrTaken = errors.New("the workspace has its own of that name: --force replaces it")

type fetchedAsset struct {
	kind, name, version string
	files               map[string]string
}

// Add adds the package at uri to root (PK-12): its assets written where
// Blitz reads them, each recorded in the lockfile with where it came
// from, the version and its digest. It says what it added.
func Add(ctx context.Context, root, uri string, o Options) ([]agentpkg.LockEntry, error) {
	u, err := agentpkg.ParseURI(uri)
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(root, agentpkg.LockFile)
	lock, err := agentpkg.ReadLock(lockPath)
	if err != nil {
		return nil, err
	}
	got, err := resolveSource(ctx, u, uri, o)
	if err != nil {
		return nil, err
	}
	if len(got) == 0 {
		return nil, fmt.Errorf("%s holds no agent, skill, workflow, rule, guardrail or eval", uri)
	}
	slices.SortFunc(got, func(a, b fetchedAsset) int {
		return strings.Compare(a.kind+"/"+a.name, b.kind+"/"+b.name)
	})
	var added []agentpkg.LockEntry
	for _, f := range got {
		e, err := installAsset(root, u.String(), &lock, f, o.Force)
		if err != nil {
			return added, err
		}
		added = append(added, e)
	}
	return added, lock.Write(lockPath)
}

func resolveSource(ctx context.Context, u agentpkg.URI, uri string, o Options) ([]fetchedAsset, error) {
	switch u.Scheme {
	case agentpkg.SchemeBlitz:
		return fetchRegistry(ctx, u, o)
	case agentpkg.SchemeFile:
		assets, err := fromFolder(u.Target, o.Kind)
		if err != nil {
			return nil, err
		}
		return collectAssets(assets, ""), nil
	case agentpkg.SchemeGitHub:
		return fetchGitHubAssets(ctx, u, o)
	default:
		return nil, fmt.Errorf("%s: %w", uri, ErrNotFetched)
	}
}

func fetchRegistry(ctx context.Context, u agentpkg.URI, o Options) ([]fetchedAsset, error) {
	if o.Registry == nil {
		return nil, errors.New("blitz:// packages come from your organization's registry: connect to it (blitz enterprise connect) or set BLITZ_REGISTRY_TOKEN")
	}
	version, files, err := o.Registry.Fetch(ctx, u.Host, u.Kind, u.Name, u.Ref)
	if err != nil {
		return nil, err
	}
	return []fetchedAsset{{kind: u.Kind, name: u.Name, version: version, files: files}}, nil
}

func fetchGitHubAssets(ctx context.Context, u agentpkg.URI, o Options) ([]fetchedAsset, error) {
	dir, err := fetchGitHub(ctx, u, o)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	assets, err := fromFolder(filepath.Join(dir, filepath.FromSlash(u.Subpath)), o.Kind)
	if err != nil {
		return nil, err
	}
	return collectAssets(assets, u.Ref), nil
}

func collectAssets(assets map[string]map[string]string, version string) []fetchedAsset {
	got := make([]fetchedAsset, 0, len(assets))
	for key, files := range assets {
		kind, name, _ := strings.Cut(key, "/")
		got = append(got, fetchedAsset{kind: kind, name: name, version: version, files: files})
	}
	return got
}

func installAsset(root, uri string, lock *agentpkg.Lock, f fetchedAsset, force bool) (agentpkg.LockEntry, error) {
	key := f.kind + "/" + f.name
	// One of the name the workspace has is replaced only when it came
	// from this very package, or with Force.
	prev, locked := lock.Assets[key]
	// A skill is its folder, which writing it replaces: one there
	// without a SKILL.md is the workspace's own too (security review
	// packages#5).
	have := filepath.Join(root, filepath.FromSlash(agentpkg.MainFile(f.kind, f.name)))
	if f.kind == "skill" {
		have = filepath.Join(root, "skills", f.name)
	}
	if _, err := os.Lstat(have); err == nil && !force && (!locked || prev.URI != uri) {
		return agentpkg.LockEntry{}, fmt.Errorf("%s: %w", key, ErrTaken)
	}
	if err := agentpkg.WriteAsset(root, f.kind, f.name, f.files); err != nil {
		return agentpkg.LockEntry{}, fmt.Errorf("%s: %w", key, err)
	}
	e := agentpkg.LockEntry{
		Kind:    f.kind,
		Name:    f.name,
		URI:     uri,
		Version: f.version,
		SHA256:  agentpkg.Digest(f.files),
		Added:   time.Now().UTC(),
	}
	lock.Assets[key] = e
	return e, nil
}

// fromFolder are the assets at p: a folder holding assets as .agents
// does (agents/, skills/ …); a skill's folder (SKILL.md); a folder of
// skills; a workflow file; or another Markdown file, of kind (its
// folder's name, else kind, else an agent's).
func fromFolder(p, kind string) (map[string]map[string]string, error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return fromFile(p, kind)
	}
	if _, err := os.Stat(filepath.Join(p, "SKILL.md")); err == nil {
		return fromSkillDir(p)
	}
	if hasAssetFolder(p) {
		return read(p, Kinds)
	}
	// A folder of skills, as Castor's roots are.
	return fromSkillsDir(p)
}

func fromFile(p, kind string) (map[string]map[string]string, error) {
	dir, base := filepath.Dir(p), filepath.Base(p)
	if name, ok := strings.CutSuffix(base, ".flow.yaml"); ok {
		return single(dir, base, "workflow", name)
	}
	name, ok := strings.CutSuffix(base, ".md")
	if !ok {
		return nil, fmt.Errorf("%s isn't an asset: a skill's folder, a .md or a .flow.yaml", p)
	}
	return single(dir, base, inferFileKind(dir, kind), name)
}

func inferFileKind(dir, kind string) string {
	if kind != "" {
		return kind
	}
	for kk, folder := range agentpkg.Folders {
		if filepath.Base(dir) == folder && kk != "skill" {
			return kk
		}
	}
	return cmp.Or(kind, "agent")
}

func fromSkillDir(p string) (map[string]map[string]string, error) {
	tmp, err := os.MkdirTemp("", "blitz-pkg-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	if err := copyDir(p, filepath.Join(tmp, "skills", filepath.Base(p))); err != nil {
		return nil, err
	}
	return read(tmp, Kinds)
}

func hasAssetFolder(p string) bool {
	for _, folder := range agentpkg.Folders {
		if st, err := os.Stat(filepath.Join(p, folder)); err == nil && st.IsDir() {
			return true
		}
	}
	return false
}

func fromSkillsDir(p string) (map[string]map[string]string, error) {
	tmp, err := os.MkdirTemp("", "blitz-pkg-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	entries, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(p, e.Name(), "SKILL.md")); err != nil {
			continue
		}
		if err := copyDir(filepath.Join(p, e.Name()), filepath.Join(tmp, "skills", e.Name())); err != nil {
			return nil, err
		}
	}
	return read(tmp, []string{"skill"})
}

// single is the one asset of a file.
func single(dir, base, kind, name string) (map[string]map[string]string, error) {
	if !slices.Contains(Kinds, kind) || kind == "skill" {
		return nil, fmt.Errorf("--kind: one of agent, workflow, rule, guardrail or eval for a file")
	}
	b, err := os.ReadFile(filepath.Join(dir, base))
	if err != nil {
		return nil, err
	}
	if !agentpkg.ValidName(name) {
		return nil, fmt.Errorf("%q isn't a name Blitz gives an asset", name)
	}
	return map[string]map[string]string{kind + "/" + name: {agentpkg.MainFile(kind, name): string(b)}}, nil
}

// read are the assets under root, any that can't be read an error.
func read(root string, kinds []string) (map[string]map[string]string, error) {
	assets, skipped := agentpkg.ReadAssets(root, kinds...)
	for _, key := range slices.Sorted(maps.Keys(skipped)) {
		return nil, fmt.Errorf("%s: %s", key, skipped[key])
	}
	return assets, nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}

// fetchGitHub downloads u's repository at its ref into a new folder (its
// archive, as codeload.github.com serves it), and says where.
func fetchGitHub(ctx context.Context, u agentpkg.URI, o Options) (dir string, err error) {
	base := cmp.Or(o.GitHubBase, "https://codeload.github.com")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/"+u.Target+"/tar.gz/"+u.Ref, nil)
	if err != nil {
		return "", err
	}
	if o.GitHubToken != "" {
		req.Header.Set("Authorization", "Bearer "+o.GitHubToken)
	}
	hc := cmp.Or(o.HTTP, &http.Client{Timeout: 2 * time.Minute})
	res, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github://%s@%s: GitHub answered %s", u.Target, u.Ref, res.Status)
	}
	if dir, err = os.MkdirTemp("", "blitz-pkg-"); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
			dir = ""
		}
	}()
	return dir, untar(res.Body, dir)
}

// The most of a fetched repository's archive written out: files, and
// bytes (each file is at most agentpkg.MaxFile).
const (
	maxArchiveFiles = 20_000
	maxArchiveBytes = 500 << 20
)

// untar writes a GitHub archive's files into dir: each under the
// archive's one folder (repo-ref/), only plain files, none outside dir.
func untar(r io.Reader, dir string) error {
	return untarLimited(r, dir, maxArchiveFiles, maxArchiveBytes)
}

func untarLimited(r io.Reader, dir string, maxFiles int, maxBytes int64) error {
	zr, err := gzip.NewReader(io.LimitReader(r, 200<<20))
	if err != nil {
		return err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	// The compressed size is capped above; what it expands to, in files
	// and bytes, is capped here (security review packages#4: a crafted
	// archive could fill the disk).
	files, total := 0, int64(0)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok := archiveRelPath(h)
		if !ok {
			continue
		}
		if files++; files > maxFiles {
			return fmt.Errorf("the archive holds more than %d files", maxFiles)
		}
		if err := extractArchiveFile(tr, dir, rel, maxBytes, &total); err != nil {
			return err
		}
	}
}

func archiveRelPath(h *tar.Header) (string, bool) {
	_, rel, ok := strings.Cut(h.Name, "/")
	if !ok || rel == "" || strings.Contains(rel, "..") || h.Typeflag != tar.TypeReg {
		return "", false
	}
	return rel, true
}

func extractArchiveFile(tr *tar.Reader, dir, rel string, maxBytes int64, total *int64) error {
	b, err := io.ReadAll(io.LimitReader(tr, agentpkg.MaxFile+1))
	if err != nil {
		return err
	}
	if *total += int64(len(b)); *total > maxBytes {
		return fmt.Errorf("the archive holds more than %d MB", maxBytes>>20)
	}
	target := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, b, 0o644)
}
