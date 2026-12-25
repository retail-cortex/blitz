// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package treeeval records and validates multi-agent execution trees,
// progressive skill consumption (activate_skill -> read_skill_file ->
// run_skill_script), and ground-truth workspace outputs across Blitz's
// built-in agents and skills.
package treeeval

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/retail-cortex/blitz/pkg/api"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// Call records one non-partial tool invocation observed in the execution tree.
type Call struct {
	Seq      int
	Author   string
	Subagent bool
	Tool     string
	Args     map[string]any
}

// ToolError records a tool response carrying a non-empty "error" field.
type ToolError struct {
	Author   string
	Subagent bool
	Tool     string
	Message  string
}

// Trace is the complete execution trajectory of a single orchestrated turn,
// combining root-agent events and foreground sub-agent events.
type Trace struct {
	Calls       []Call
	ToolErrors  []ToolError
	RootReplies []string
	SubReplies  map[string][]string
	FinalText   string
	Usage       api.Usage
}

// ToolCount returns the total number of tool calls across root and sub-agents.
func (tr Trace) ToolCount() int { return len(tr.Calls) }

// Authors returns the unique non-user agents that emitted tool calls or text,
// preserving first-seen order.
func (tr Trace) Authors() []string {
	var out []string
	add := func(a string) {
		if a != "" && a != "user" && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	for _, c := range tr.Calls {
		add(c.Author)
	}
	if len(tr.RootReplies) > 0 && len(out) == 0 {
		add("conductor")
	}
	for _, a := range slices.Sorted(maps.Keys(tr.SubReplies)) {
		add(a)
	}
	return out
}

// DelegatedTo returns the ordered unique sub-agent names targeted via
// invoke_agent or transfer_to_agent, or observed directly on sub-agent events.
func (tr Trace) DelegatedTo() []string {
	var out []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	for _, c := range tr.Calls {
		if c.Tool == "invoke_agent" || c.Tool == "transfer_to_agent" {
			add(strArg(c.Args, "agent_name"))
		}
		if c.Subagent || (c.Author != "" && c.Author != "conductor" && c.Author != "user") {
			add(c.Author)
		}
	}
	return out
}

// AgentCalled reports whether author (or any agent when author == "") invoked tool.
func (tr Trace) AgentCalled(author, tool string) bool {
	for _, c := range tr.Calls {
		if (author == "" || c.Author == author) && c.Tool == tool {
			return true
		}
	}
	return false
}

// ToolsCalledBy returns the ordered tool names called by author ("" matches all agents).
func (tr Trace) ToolsCalledBy(author string) []string {
	var out []string
	for _, c := range tr.Calls {
		if author == "" || c.Author == author {
			out = append(out, c.Tool)
		}
	}
	return out
}

// SkillsActivatedBy returns the ordered unique skill names activated via
// activate_skill by author ("" matches all agents).
func (tr Trace) SkillsActivatedBy(author string) []string {
	var out []string
	for _, c := range tr.Calls {
		if (author == "" || c.Author == author) && c.Tool == "activate_skill" {
			name := strArg(c.Args, "skill_name")
			if name != "" && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// ReferencesReadBy returns the ordered unique skill file paths read via
// read_skill_file by author ("" matches all agents) for skill ("" matches all skills).
func (tr Trace) ReferencesReadBy(author, skill string) []string {
	var out []string
	for _, c := range tr.Calls {
		if (author != "" && c.Author != author) || c.Tool != "read_skill_file" {
			continue
		}
		if skill != "" && strArg(c.Args, "skill_name") != skill {
			continue
		}
		if p := strArg(c.Args, "path"); p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// ScriptsRunBy returns the ordered unique "<skill>:<script>" identifiers run
// via run_skill_script by author ("" matches all agents).
func (tr Trace) ScriptsRunBy(author string) []string {
	var out []string
	for _, c := range tr.Calls {
		if (author != "" && c.Author != author) || c.Tool != "run_skill_script" {
			continue
		}
		sk, sc := strArg(c.Args, "skill"), strArg(c.Args, "script")
		if sk != "" && sc != "" {
			key := sk + ":" + sc
			if !slices.Contains(out, key) {
				out = append(out, key)
			}
		}
	}
	return out
}

// UCActionsBy returns the ordered universal_constructor action names ("list",
// "create", "run", "delete") invoked by author ("" matches all agents).
func (tr Trace) UCActionsBy(author string) []string {
	var out []string
	for _, c := range tr.Calls {
		if (author == "" || c.Author == author) && c.Tool == "universal_constructor" {
			if act := strArg(c.Args, "action"); act != "" {
				out = append(out, act)
			}
		}
	}
	return out
}

func strArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

type traceCollector struct {
	mu  sync.Mutex
	seq int
	tr  Trace
}

func newTraceCollector() *traceCollector {
	return &traceCollector{tr: Trace{SubReplies: map[string][]string{}}}
}

func (c *traceCollector) record(ev *session.Event, subagent bool) {
	if ev == nil || ev.Partial || ev.Content == nil || ev.Author == "user" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	var textBuf strings.Builder
	for _, p := range ev.Content.Parts {
		c.recordPart(ev.Author, subagent, p, &textBuf)
	}
	c.recordText(ev.Author, subagent, strings.TrimSpace(textBuf.String()))
}

func (c *traceCollector) recordPart(author string, subagent bool, p *genai.Part, textBuf *strings.Builder) {
	if p == nil {
		return
	}
	if fc := p.FunctionCall; fc != nil {
		c.seq++
		c.tr.Calls = append(c.tr.Calls, Call{
			Seq:      c.seq,
			Author:   author,
			Subagent: subagent,
			Tool:     fc.Name,
			Args:     maps.Clone(fc.Args),
		})
	}
	if fr := p.FunctionResponse; fr != nil && fr.Response != nil {
		if msg, _ := fr.Response["error"].(string); strings.TrimSpace(msg) != "" {
			c.tr.ToolErrors = append(c.tr.ToolErrors, ToolError{
				Author:   author,
				Subagent: subagent,
				Tool:     fr.Name,
				Message:  msg,
			})
		}
	}
	if !p.Thought && strings.TrimSpace(p.Text) != "" {
		textBuf.WriteString(p.Text)
	}
}

func (c *traceCollector) recordText(author string, subagent bool, txt string) {
	if txt == "" {
		return
	}
	if subagent {
		c.tr.SubReplies[author] = append(c.tr.SubReplies[author], txt)
		return
	}
	c.tr.RootReplies = append(c.tr.RootReplies, txt)
	c.tr.FinalText = txt
}

func (c *traceCollector) snapshot(u api.Usage) Trace {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.tr
	out.Calls = slices.Clone(c.tr.Calls)
	out.ToolErrors = slices.Clone(c.tr.ToolErrors)
	out.RootReplies = slices.Clone(c.tr.RootReplies)
	out.SubReplies = make(map[string][]string, len(c.tr.SubReplies))
	for k, v := range c.tr.SubReplies {
		out.SubReplies[k] = slices.Clone(v)
	}
	out.Usage = u
	return out
}
