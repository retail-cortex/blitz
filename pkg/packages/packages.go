// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0
// Package packages works with a workspace's assets as packages (spec_065
// PK-10 to PK-16): adds them from elsewhere (an organization's registry,
// GitHub, a folder) with a lockfile, verifies them against it, checks
// them, and compiles them into one manifest, Castor's too, for loaders
// outside Blitz.
package packages

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
)

// Kinds are every kind of asset, in the order they're listed.
var Kinds = []string{"agent", "skill", "workflow", "rule", "guardrail", "eval"}

// Root is a workspace's assets folder.
func Root(workspace string) string { return filepath.Join(workspace, ".agents") }

// Finding is what Validate found in one asset: problems keep it from
// being one (Blitz refuses it as it reads it); warnings are worth fixing.
type Finding struct {
	Key      string   `json:"asset"`
	Problems []string `json:"problems,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// Check is how Validate checks a file as Blitz reads it (the engine's
// parsers, pkg/catalog, which the service has and the CLI doesn't): whether
// it checks that file at all, and what's wrong with it.
type Check func(path string, data []byte) (checked bool, problems []string)

// Validate checks every asset under root (PK-14, Castor's audit): each
// file check reads (a skill's scripts and references are its own, not
// read one by one), and what's worth fixing: no description, a relative
// link to a file the asset hasn't. The assets that can't be read are
// problems too.
func Validate(root string, check Check) []Finding {
	assets, skipped := agentpkg.ReadAssets(root, Kinds...)
	var out []Finding
	for key, why := range skipped {
		out = append(out, Finding{Key: key, Problems: []string{why}})
	}
	for key, files := range assets {
		kind, name, _ := strings.Cut(key, "/")
		f := Finding{Key: key}
		for _, p := range slices.Sorted(maps.Keys(files)) {
			if check == nil {
				break
			}
			if ok, probs := check(p, []byte(files[p])); ok {
				f.Problems = append(f.Problems, probs...)
			}
		}
		f.Warnings = Warnings(kind, name, files)
		if len(f.Problems)+len(f.Warnings) > 0 {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b Finding) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// linkRE is a Markdown link's target.
var linkRE = regexp.MustCompile(`\]\(([^)\s]+)\)`)

// Warnings are what's worth fixing in an asset that can still be read
// (PK-14): no description; a relative link to a file it hasn't.
func Warnings(kind, name string, files map[string]string) []string {
	var out []string
	main := agentpkg.MainFile(kind, name)
	if kind != "eval" && Description(kind, files[main]) == "" {
		out = append(out, "it has no description: people and agents choose by it")
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if !strings.HasSuffix(p, ".md") {
			continue
		}
		out = append(out, missingLinks(p, files[p], files)...)
	}
	return out
}

func missingLinks(p, text string, files map[string]string) []string {
	var out []string
	for _, m := range linkRE.FindAllStringSubmatch(text, -1) {
		target := m[1]
		if isExternalLink(target) {
			continue
		}
		target, _, _ = strings.Cut(target, "#")
		ref := path.Clean(path.Join(path.Dir(p), target))
		if _, ok := files[ref]; !ok {
			out = append(out, fmt.Sprintf("%s links to %s, which it hasn't", p, target))
		}
	}
	return out
}

func isExternalLink(target string) bool {
	return strings.Contains(target, "://") ||
		strings.HasPrefix(target, "#") ||
		strings.HasPrefix(target, "mailto:") ||
		strings.HasPrefix(target, "/")
}

// Description is an asset's description: its front matter's (a
// workflow's top-level).
func Description(kind, text string) string {
	var meta struct {
		Description string `yaml:"description"`
	}
	src := text
	if kind != "workflow" {
		src, _ = frontMatter(text)
	}
	_ = yaml.Unmarshal([]byte(src), &meta)
	return strings.TrimSpace(meta.Description)
}

// frontMatter is text's front matter and the rest ("" and text without).
func frontMatter(text string) (string, string) {
	t := strings.TrimPrefix(text, "\ufeff")
	if !strings.HasPrefix(t, "---\n") && !strings.HasPrefix(t, "---\r\n") {
		return "", text
	}
	rest := t[strings.Index(t, "\n")+1:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", text
	}
	body := rest[end+4:]
	body = strings.TrimPrefix(strings.TrimPrefix(body, "\r"), "\n")
	return rest[:end], body
}

// deps are what an agent's or workflow's front matter says it depends on
// (an agent's skills:).
func deps(kind, text string) []agentpkg.Dep {
	if kind != "agent" {
		return nil
	}
	head, _ := frontMatter(text)
	var meta struct {
		Skills []agentpkg.Dep `yaml:"skills"`
	}
	if yaml.Unmarshal([]byte(head), &meta) != nil {
		return nil
	}
	return meta.Skills
}

// Compile writes root's assets into one manifest (PK-13): root/
// agents_manifest.json, each asset with its files, digest, version and
// source (from the lockfile, else its file), and, with castor, Castor's
// skills_manifest.json beside it for Castor's loaders (its skills: name,
// description, instructions, path, source URI and digest). It says the
// files it wrote.
func Compile(root string, castor bool) ([]string, error) {
	assets, _ := agentpkg.ReadAssets(root, Kinds...)
	lock, err := agentpkg.ReadLock(filepath.Join(root, agentpkg.LockFile))
	if err != nil {
		return nil, err
	}
	m := agentpkg.Manifest{Schema: 1, Assets: map[string]agentpkg.ManifestAsset{}}
	skills := map[string]map[string]any{}
	for key, files := range assets {
		kind, name, _ := strings.Cut(key, "/")
		main := agentpkg.MainFile(kind, name)
		a := agentpkg.ManifestAsset{
			Kind:        kind,
			Name:        name,
			Description: Description(kind, files[main]),
			SHA256:      agentpkg.Digest(files),
			SourceURI:   "file://" + main,
			Deps:        deps(kind, files[main]),
			Files:       files,
		}
		if e, ok := lock.Assets[key]; ok {
			a.SourceURI, a.Version = e.URI, e.Version
		}
		m.Assets[key] = a
		if kind == "skill" {
			skills[name] = castorSkill(name, a, files[main])
		}
	}
	outputs := []struct {
		name  string
		value any
	}{{agentpkg.ManifestFile, m}}
	if castor {
		outputs = append(outputs, struct {
			name  string
			value any
		}{"skills_manifest.json", skills})
	}
	var wrote []string
	for _, out := range outputs {
		b, _ := json.MarshalIndent(out.value, "", "  ") // maps of strings: always JSON
		p := filepath.Join(root, out.name)
		if err := os.WriteFile(p, append(b, '\n'), 0o644); err != nil {
			return wrote, err
		}
		wrote = append(wrote, p)
	}
	return wrote, nil
}

func castorSkill(name string, a agentpkg.ManifestAsset, mainText string) map[string]any {
	_, body := frontMatter(mainText)
	return map[string]any{
		"name":         name,
		"description":  a.Description,
		"instructions": strings.TrimSpace(body),
		"version":      a.Version,
		"path":         "skills/" + name,
		"source_uri":   a.SourceURI,
		"sha256_hash":  a.SHA256,
		"references":   refs(a.Files, "skills/"+name+"/references/"),
		"examples":     refs(a.Files, "skills/"+name+"/examples/"),
	}
}

// refs are a skill's files under prefix, by their name there.
func refs(files map[string]string, prefix string) map[string]string {
	out := map[string]string{}
	for p, t := range files {
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			out[rest] = t
		}
	}
	return out
}

// Result is one locked asset's verification (PK-15): verified (its files
// are as added), modified (they changed since) or missing.
type Result struct {
	Key      string `json:"asset"`
	URI      string `json:"uri"`
	Status   string `json:"status"`
	Expected string `json:"expected_sha256"`
	Actual   string `json:"actual_sha256,omitempty"`
}

// The verification statuses.
const (
	Verified = "verified"
	Modified = "modified"
	Missing  = "missing"
)

// Verify checks each asset root's lockfile holds against its files now.
func Verify(root string) ([]Result, error) {
	lock, err := agentpkg.ReadLock(filepath.Join(root, agentpkg.LockFile))
	if err != nil {
		return nil, err
	}
	var out []Result
	for _, key := range lock.Keys() {
		e := lock.Assets[key]
		r := Result{Key: key, URI: e.URI, Expected: e.SHA256, Status: Verified}
		files, why := agentpkg.ReadAsset(root, e.Kind, e.Name)
		switch {
		case why != "" && len(files) == 0:
			r.Status = Missing
		default:
			r.Actual = agentpkg.Digest(files)
			if r.Actual != e.SHA256 {
				r.Status = Modified
			}
		}
		out = append(out, r)
	}
	return out, nil
}
