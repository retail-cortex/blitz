// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package catalog checks an organization's catalog: a repository laid
// out as a workspace's .agents folder, whose agents, rules, skills,
// guardrails, commands, MCP servers and connectors every person's Blitz
// works under (spec_053_enterprise EN-30, EN-31). Each file is read as
// Blitz reads it, by the engine's own parsers, so a file Blitz would
// refuse can't be published. Each item may say how it applies: lock
// (locked, or a default a workspace or person may override) and groups
// (who it's for; everyone when it names none).
//
//	agents/<name>.md          an agent
//	rules/<name>.md           a rule
//	skills/<name>/SKILL.md    a skill, and its other files beside it
//	guardrails/<name>.md      a guardrail
//	commands/<name>.md        a slash command
//	workflows/<name>.flow.yaml  a workflow
//	evals/<name>.md           an eval (the cases an agent or skill is
//	                          checked against; an organization's stay on
//	                          its service)
//	mcp/<name>.toml           an MCP server: [mcp.servers]'s fields, with
//	                          secrets as {secrets:<name>}, never values
//	connectors/…/<name>.yaml  a connector's descriptor or connection, its
//	                          lock and groups in "# lock:" and "# groups:"
//	                          comments
package catalog

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/agents"
	"github.com/retail-cortex/blitz/pkg/engine/commands"
	"github.com/retail-cortex/blitz/pkg/engine/evals"
	"github.com/retail-cortex/blitz/pkg/engine/flows"
	"github.com/retail-cortex/blitz/pkg/engine/gates"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/retail-cortex/blitz/pkg/secretscan"
)

// Kinds of item.
const (
	Agent     = "agent"
	Rule      = "rule"
	Skill     = "skill"
	SkillFile = "skill_file" // a file in a skill's folder beside SKILL.md
	Guardrail = "guardrail"
	Command   = "command"
	Workflow  = "workflow"
	Eval      = "eval"
	MCP       = "mcp"
	Connector = "connector"
)

// How an item applies (EN-31).
const (
	// Locked applies, and can't be changed or switched off.
	Locked = "locked"
	// Default applies unless a workspace or the person overrides it.
	Default = "default"
)

// Item is a catalog file as an item.
type Item struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	Path   string   `json:"path"`
	Lock   string   `json:"lock"`             // Locked or Default
	Groups []string `json:"groups,omitempty"` // who it's for; everyone when empty
}

// For is whether the item applies to someone in groups.
func (it Item) For(groups []string) bool {
	if len(it.Groups) == 0 {
		return true
	}
	for _, g := range it.Groups {
		for _, h := range groups {
			if g == h {
				return true
			}
		}
	}
	return false
}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

var flatCatalogKinds = map[string]struct{ kind, ext string }{
	"agents":     {Agent, ".md"},
	"rules":      {Rule, ".md"},
	"guardrails": {Guardrail, ".md"},
	"commands":   {Command, ".md"},
	"evals":      {Eval, ".md"},
	"mcp":        {MCP, ".toml"},
}

// Of is what kind of item a path in the repository is, and its name; ok
// is false for a path that isn't an item (a README, policy.toml).
func Of(p string) (kind, name string, ok bool) {
	parts := strings.Split(path.Clean(p), "/")
	if len(parts) < 2 {
		return "", "", false
	}
	base := parts[len(parts)-1]
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	switch parts[0] {
	case "skills":
		return skillKindOf(parts, base)
	case "connectors":
		return connectorKindOf(ext, stem)
	}
	if len(parts) != 2 {
		return "", "", false
	}
	if parts[0] == "workflows" {
		if wfName, matched := strings.CutSuffix(base, flows.Suffix); matched {
			return Workflow, wfName, true
		}
		return "", "", false
	}
	if spec, found := flatCatalogKinds[parts[0]]; found && ext == spec.ext {
		return spec.kind, stem, true
	}
	return "", "", false
}

func skillKindOf(parts []string, base string) (string, string, bool) {
	if len(parts) < 3 {
		return "", "", false
	}
	if len(parts) == 3 && base == "SKILL.md" {
		return Skill, parts[1], true
	}
	return SkillFile, parts[1], true
}

func connectorKindOf(ext, stem string) (string, string, bool) {
	if ext == ".yaml" || ext == ".yml" {
		return Connector, stem, true
	}
	return "", "", false
}

// meta is an item's catalog fields.
type meta struct {
	Lock   string   `yaml:"lock" toml:"lock"`
	Groups []string `yaml:"groups" toml:"groups"`
}

// frontMatter is a Markdown file's YAML front matter ("" for none).
func frontMatter(data []byte) []byte {
	t := bytes.TrimLeft(data, "\uFEFF \t\r\n")
	if !bytes.HasPrefix(t, []byte("---")) {
		return nil
	}
	end := bytes.Index(t[3:], []byte("\n---"))
	if end < 0 {
		return nil
	}
	return t[3 : 3+end]
}

// Check reads the file at p (a path in the repository) as Blitz would,
// and says what's wrong with it: nothing when it can be published.
func Check(p string, data []byte) (Item, []string) {
	kind, name, ok := Of(p)
	if !ok {
		return Item{}, []string{p + ": not a catalog item (agents/, rules/, skills/, guardrails/, commands/, workflows/, evals/, mcp/, connectors/)"}
	}
	it := Item{Kind: kind, Name: name, Path: p, Lock: Default}
	var problems []string
	if !nameRE.MatchString(name) {
		problems = append(problems, fmt.Sprintf("%s: the name %q: letters, digits, '.', '_' and '-', at most 64", p, name))
	}
	problems = append(problems, checkItemMeta(kind, p, data, &it)...)
	problems = append(problems, checkItemContent(kind, name, p, data)...)
	if kind != MCP {
		// What every person gets holds no secret (an MCP server's fields
		// are checked one by one, above).
		problems = append(problems, scanItemSecrets(p, data)...)
	}
	return it, problems
}

func checkItemMeta(kind, p string, data []byte, it *Item) []string {
	var (
		m        meta
		problems []string
	)
	switch kind {
	case Agent, Rule, Guardrail, Command, Skill:
		if fm := frontMatter(data); fm != nil {
			problems = append(problems, decodeMetaYAML(p, fm, &m)...)
		}
	case MCP:
		if _, err := toml.Decode(string(data), &m); err != nil {
			problems = append(problems, p+": "+err.Error())
		}
	case Connector:
		problems = append(problems, decodeMetaYAML(p, data, &m)...)
		// A connector says it in comments (Place): its YAML is read
		// strictly, or by Toolbox, where a lock: key isn't allowed.
		if lock, groups, ok := connectorMeta(data); ok {
			m = meta{Lock: lock, Groups: groups}
		}
	}
	if kind != SkillFile {
		problems = append(problems, applyItemMeta(p, m, it)...)
	}
	return problems
}

// decodeMetaYAML reads YAML whole first: into a struct, keys it doesn't have
// are skipped, mistakes in them too.
func decodeMetaYAML(p string, b []byte, m *meta) []string {
	var v any
	if err := yaml.Unmarshal(b, &v); err != nil {
		return []string{p + ": " + err.Error()}
	}
	if err := yaml.Unmarshal(b, m); err != nil {
		return []string{p + ": " + err.Error()}
	}
	return nil
}

func applyItemMeta(p string, m meta, it *Item) []string {
	it.Groups = m.Groups
	switch m.Lock {
	case "", Default:
		return nil
	case Locked:
		it.Lock = Locked
		return nil
	default:
		return []string{fmt.Sprintf("%s: lock %q: locked or default", p, m.Lock)}
	}
}

var itemContentCheckers = map[string]func(name, p string, data []byte) []string{
	Agent:     checkAgentItem,
	Rule:      checkRuleItem,
	Guardrail: checkGuardrailItem,
	Command:   checkCommandItem,
	Workflow:  checkWorkflowItem,
	Eval:      checkEvalItem,
	Skill:     checkSkillItem,
	MCP:       func(_, p string, data []byte) []string { return checkMCP(p, data) },
}

func checkItemContent(kind, name, p string, data []byte) []string {
	fn, ok := itemContentCheckers[kind]
	if !ok {
		return nil
	}
	return fn(name, p, data)
}

func checkAgentItem(_, p string, data []byte) []string {
	if _, err := agents.ParseMarkdownSpec(data); err != nil {
		return []string{p + ": " + err.Error()}
	}
	return nil
}

func checkRuleItem(name, p string, data []byte) []string {
	if r := gates.Parse(name, p, data); r.Problem != "" {
		return []string{p + ": " + r.Problem}
	}
	return nil
}

func checkGuardrailItem(name, p string, data []byte) []string {
	if g := gates.ParseGuardrail(name, p, data); g.Problem != "" {
		return []string{p + ": " + g.Problem}
	}
	return nil
}

func checkCommandItem(name, p string, data []byte) []string {
	if _, err := commands.Parse(name, "organization", p, data); err != nil {
		return []string{p + ": " + err.Error()}
	}
	return nil
}

func checkWorkflowItem(name, p string, data []byte) []string {
	if f := flows.Parse(name, p, data); f.Problem != "" {
		return []string{p + ": " + f.Problem}
	}
	return nil
}

func checkEvalItem(name, p string, data []byte) []string {
	if e := evals.Parse(name, p, data); e.Problem != "" {
		return []string{p + ": " + e.Problem}
	}
	return nil
}

func checkSkillItem(name, p string, data []byte) []string {
	s, err := skills.ParseSkillMD(data, p)
	if err != nil {
		return []string{p + ": " + err.Error()}
	}
	if s.Name != name {
		return []string{fmt.Sprintf("%s: the skill's name %q isn't its folder's, %q", p, s.Name, name)}
	}
	var problems []string
	for _, pr := range s.Problems {
		problems = append(problems, p+": "+pr)
	}
	return problems
}

func scanItemSecrets(p string, data []byte) []string {
	var problems []string
	lines := strings.Split(string(data), "\n")
	for _, f := range secretscan.Scan(p, data) {
		if !strings.Contains(lines[f.Line-1], "{secrets:") {
			problems = append(problems, fmt.Sprintf("%s: line %d holds what looks like a secret (%s %s): keep it in Secret Manager and name it, as {secrets:name}", p, f.Line, f.Kind, f.Masked))
		}
	}
	return problems
}

// keyFlag is a command-line option that takes a secret (--api-key,
// --token=…).
var keyFlag = regexp.MustCompile(`(?i)^--?[a-z0-9_-]*(?:token|key|secret|password|passwd|credential)[a-z0-9_-]*$`)

// keyParam is a URL's query parameter that holds a secret.
var keyParam = regexp.MustCompile(`(?i)token|key|secret|password|passwd|sig|auth|credential`)

// secretRef is a value that names a secret rather than holding one.
var secretRef = regexp.MustCompile(`^\{secrets:[A-Za-z0-9_.-]+\}$`)

// credentialName is an env variable's or a header's name that says its
// value is a credential (Authorization, X-Api-Key, GITHUB_TOKEN,
// DB_PASSWORD): whole parts of the name, so MONKEY or AUTHOR aren't.
var credentialName = regexp.MustCompile(`(?i)(^|[_-])(api[_-]?key|key|token|secret|password|passwd|auth|authorization|credentials?|bearer)($|[_-])`)

// checkMCP checks an MCP server's file: [mcp.servers]'s fields, and no
// secret written in it.
func checkMCP(p string, data []byte) []string {
	var s struct {
		config.MCPServerConfig
		meta
	}
	md, err := toml.Decode(string(data), &s)
	if err != nil {
		return nil // reported with its meta
	}
	var problems []string
	for _, k := range md.Undecoded() {
		problems = append(problems, fmt.Sprintf("%s: unknown setting %q", p, k.String()))
	}
	problems = append(problems, checkMCPTransport(p, s.Command, s.URL)...)

	values := map[string]string{}
	problems = append(problems, checkMCPNamedValues(p, "env", s.Env, values)...)
	problems = append(problems, checkMCPNamedValues(p, "header", s.Headers, values)...)
	problems = append(problems, checkMCPArgs(p, s.Args, values)...)
	problems = append(problems, checkMCPURL(p, s.URL)...)
	problems = append(problems, checkMCPSecretValues(p, values)...)
	return problems
}

func checkMCPTransport(p, command, rawURL string) []string {
	switch {
	case command == "" && rawURL == "":
		return []string{p + ": a command (a stdio server) or a url (an HTTP one)"}
	case command != "" && rawURL != "":
		return []string{p + ": a command or a url, not both"}
	default:
		return nil
	}
}

// checkMCPNamedValues flags any value under a credential's name as a secret
// whatever it looks like (an opaque bearer token matches no key format): it's
// named in Secret Manager (N26 safety-enterprise#15).
func checkMCPNamedValues(p, kind string, entries, values map[string]string) []string {
	var problems []string
	for k, v := range entries {
		where := kind + " " + k
		if credentialName.MatchString(k) && strings.TrimSpace(v) != "" && !strings.Contains(v, "{secrets:") {
			problems = append(problems, fmt.Sprintf("%s: %s holds a secret (its name says it's a credential): name one in Secret Manager instead, as {secrets:name}", p, where))
			continue
		}
		values[where] = v
	}
	return problems
}

func checkMCPArgs(p string, args []string, values map[string]string) []string {
	var problems []string
	for i, a := range args {
		if name, v, ok := strings.Cut(a, "="); ok && keyFlag.MatchString(name) {
			values[fmt.Sprintf("args[%d] %s", i, name)] = v
			continue
		}
		if i > 0 && keyFlag.MatchString(args[i-1]) && !secretRef.MatchString(a) {
			problems = append(problems, fmt.Sprintf("%s: args[%d], after %s, holds a secret: name one in Secret Manager instead, as {secrets:name}", p, i, args[i-1]))
			continue
		}
		values[fmt.Sprintf("args[%d]", i)] = a
	}
	return problems
}

func checkMCPURL(p, rawURL string) []string {
	if rawURL == "" {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	var problems []string
	if _, ok := u.User.Password(); ok {
		problems = append(problems, fmt.Sprintf("%s: url holds a password: name one in Secret Manager instead, in a header, as {secrets:name}", p))
	}
	for k, vs := range u.Query() {
		for _, v := range vs {
			if keyParam.MatchString(k) && v != "" && !secretRef.MatchString(v) {
				problems = append(problems, fmt.Sprintf("%s: url's %s holds a secret: name one in Secret Manager instead, as {secrets:name}", p, k))
			}
		}
	}
	return problems
}

func checkMCPSecretValues(p string, values map[string]string) []string {
	var problems []string
	for where, v := range values {
		if strings.Contains(v, "{secrets:") && !secretRef.MatchString(v) {
			problems = append(problems, fmt.Sprintf("%s: %s: a secret is its whole value, as {secrets:name}", p, where))
		} else if !secretRef.MatchString(v) && redact.New().String(v) != v {
			problems = append(problems, fmt.Sprintf("%s: %s holds a secret: name one in Secret Manager instead, as {secrets:name}", p, where))
		}
	}
	return problems
}
