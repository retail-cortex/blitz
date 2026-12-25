// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package guardrails runs Blitz's guardrails on a model's request and
// reply, for a program that has those rather than an engine turn: a
// gateway between Blitz and the models (spec_053_enterprise EN-23). The
// rules and their checks are the engine's own (pkg/engine/gates), so a
// guardrail means the same there as on the desktop:
//
//   - a tool's result going back to the model: the injection guardrail
//     takes out instructions aimed at the agent (confirmed by the judge
//     when it asks), and custom tool-result guardrails are judged;
//   - what the client sends: the secrets guardrail masks or refuses
//     credentials;
//   - a tool call the model makes: the limits guardrail's domains and
//     commands, and custom action guardrails, judged;
//   - the model's text as it streams: the secrets guardrail, over a
//     window held back so a secret split between pieces is still caught.
//
// Custom output guardrails judge a whole answer, which a gateway has only
// once it's been sent: they aren't run here.
package guardrails

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/retail-cortex/blitz/pkg/engine/gates"
	"github.com/retail-cortex/blitz/pkg/redact"
)

// The engine's types, for programs outside it.
type (
	// Guardrail is one guardrail: a built-in one or a custom check.
	Guardrail = gates.Guardrail
	// Limits are what the limits guardrail holds a turn to.
	Limits = gates.Limits
	// Asker asks the judge's model: an instruction and a prompt, its
	// reply.
	Asker = gates.Asker
)

// Actions and stages, as the engine names them.
const (
	Block           = gates.Block
	Warn            = gates.Warn
	Redact          = gates.Redact
	StageToolResult = gates.StageToolResult
	StageOutput     = gates.StageOutput
	StageAction     = gates.StageAction
	Injection       = gates.BuiltinInjection
	Secrets         = gates.BuiltinSecrets
	LimitsID        = gates.BuiltinLimits
)

// Defaults are the built-in guardrails as they run with no files: on,
// each with its default action.
func Defaults() []Guardrail {
	out := make([]Guardrail, 0, len(gates.Builtins))
	for _, b := range gates.Builtins {
		out = append(out, gates.BuiltinDefault(b))
	}
	return out
}

// Load reads the guardrail files (*.md) in dirs, an earlier folder's
// winning, with each built-in one that has no file at its defaults.
func Load(dirs ...string) []Guardrail { return gates.LoadGuardrails(dirs...) }

// Parse reads one guardrail file's contents; name is its file's name
// without .md.
func Parse(name string, data []byte) Guardrail { return gates.ParseGuardrail(name, "", data) }

// Finding is what a guardrail did: for the log of what acted.
type Finding struct {
	Guardrail string `json:"guardrail"`
	Action    string `json:"action"` // block, warn, redact or pass
	Reason    string `json:"reason,omitempty"`
	// Score is how surely it was broken (0 to 1) and Check which check
	// decided (spec_041 GT-44): a custom guardrail's.
	Score float64 `json:"score,omitempty"`
	Check string  `json:"check,omitempty"`
}

// Set is the guardrails one request runs under.
type Set struct {
	All   []Guardrail
	Agent string // the agent the request is for ("" for none)
	// Ask is the judge, for custom guardrails and the injection
	// guardrail's confirmation. Nil: patterns only; a custom guardrail
	// that blocks then refuses, as it can't be judged.
	Ask Asker
	// Redactor masks known values as well as the built-in patterns (nil:
	// the patterns and remembered values).
	Redactor *redact.Redactor
}

func (s Set) active(stage string) []Guardrail { return gates.Active(s.All, stage, s.Agent) }

// mask is text with the secrets guardrail g's masks, and whether it
// masked anything.
func (s Set) mask(g Guardrail, text string) (string, bool) {
	masked := s.Redactor.String(text)
	if g.PII {
		masked, _ = redact.PII(masked)
	}
	return masked, masked != text
}

// Input checks text the client sends to the model with the secrets
// guardrail: masked when it redacts, refused when it blocks.
func (s Set) Input(text string) (string, bool, []Finding) {
	var fs []Finding
	for _, g := range s.active(StageOutput) {
		if g.Builtin != Secrets {
			continue
		}
		masked, found := s.mask(g, text)
		if !found {
			continue
		}
		switch g.Action {
		case Block:
			return "", true, append(fs, Finding{Guardrail: g.Name, Action: Block, Reason: "a secret in what was sent"})
		case Redact:
			text = masked
			fs = append(fs, Finding{Guardrail: g.Name, Action: Redact, Reason: "a secret in what was sent"})
		default:
			fs = append(fs, Finding{Guardrail: g.Name, Action: Warn, Reason: "a secret in what was sent"})
		}
	}
	return text, false, fs
}

func (s Set) evalToolResult(ctx context.Context, g Guardrail, out string) (Finding, bool) {
	if g.Builtin == Injection {
		phrase := gates.Injection(out)
		if phrase == "" {
			return Finding{}, false
		}
		if g.Judge && s.Ask != nil {
			if v, err := gates.ConfirmInjection(ctx, s.Ask, s.Redactor.String(out)); err == nil && v.Pass {
				return Finding{Guardrail: g.Name, Action: "pass", Reason: v.Reason}, true
			}
		}
		return Finding{Guardrail: g.Name, Reason: fmt.Sprintf("instructions aimed at the agent: %q", phrase)}, true
	}
	v := s.judge(ctx, g, out)
	if v.Pass {
		return Finding{}, false
	}
	return Finding{Guardrail: g.Name, Reason: v.Reason, Score: v.Score, Check: v.Check}, true
}

// ToolResult checks a tool's result going back to the model. external is
// whether the tool brings in outside content (the web, a browser, an MCP
// server), which the injection guardrail checks. It returns the result
// to send (instructions aimed at the agent taken out), or withheld with
// the reason to send instead.
func (s Set) ToolResult(ctx context.Context, tool string, external bool, text string) (out string, withheld bool, fs []Finding) {
	out = text
	for _, g := range s.active(StageToolResult) {
		if !g.Checks(tool, external) {
			continue
		}
		f, triggered := s.evalToolResult(ctx, g, out)
		if !triggered {
			continue
		}
		if f.Action == "pass" {
			fs = append(fs, f)
			continue // quoted, not aimed at the agent
		}
		switch {
		case g.Action == Redact && g.Builtin == Injection:
			out, _ = gates.RedactInjection(out)
			f.Action = Redact
			fs = append(fs, f)
		case g.Action == Block:
			f.Action = Block
			fs = append(fs, f)
			return fmt.Sprintf("[withheld by the %s guardrail: %s]", g.Name, f.Reason), true, fs
		default:
			f.Action = Warn
			fs = append(fs, f)
		}
	}
	return out, false, fs
}

// judge is custom guardrail g's verdict on text (GT-42): its
// deterministic checks, then the judge when it asks one. One that can't
// be judged doesn't pass: a blocking one refuses, a warning one says it
// couldn't check (GT-25).
func (s Set) judge(ctx context.Context, g Guardrail, text string) gates.Verdict {
	v, err := gates.Evaluate(ctx, s.Ask, g, s.Redactor.String(text))
	if err != nil {
		if err == gates.ErrNoJudge {
			return gates.Verdict{Reason: "it can't be judged here", Check: gates.CheckJudge}
		}
		return gates.Verdict{Reason: "it couldn't be judged: " + err.Error(), Check: gates.CheckJudge}
	}
	return v
}

// custom runs the custom guardrails of stage on text (GT-45): the first
// that blocks is the refusal, the rest warn.
func (s Set) custom(ctx context.Context, stage, text string, streamed bool) (refusal string, fs []Finding) {
	for _, g := range s.active(stage) {
		if g.Builtin != "" || (streamed && g.Streamable()) {
			continue
		}
		v := s.judge(ctx, g, text)
		if v.Pass {
			continue
		}
		if g.Action == Block {
			return fmt.Sprintf("The %s guardrail refused it: %s.", g.Name, v.Reason), append(fs, Finding{g.Name, Block, v.Reason, v.Score, v.Check})
		}
		fs = append(fs, Finding{g.Name, Warn, v.Reason, v.Score, v.Check})
	}
	return "", fs
}

// Prompt checks what the client sends the model against the custom
// before_model (input) guardrails (GT-45): a refusal when one that
// blocks catches it.
func (s Set) Prompt(ctx context.Context, text string) (refusal string, fs []Finding) {
	return s.custom(ctx, gates.StageInput, text, false)
}

// Answer checks the model's whole answer against the custom after_model
// (output) guardrails (GT-45). streamed leaves out those an Output
// already ran on the answer piece by piece (Streamable).
func (s Set) Answer(ctx context.Context, text string, streamed bool) (refusal string, fs []Finding) {
	return s.custom(ctx, StageOutput, text, streamed)
}

func checkLimitsToolCall(l Limits, tool string, args map[string]any) string {
	str := func(k string) string { v, _ := args[k].(string); return v }
	switch {
	case tool == "web_fetch" || (tool == "browser" && str("action") == "navigate"):
		if u := str("url"); !gates.DomainAllowed(u, l.AllowedDomains) {
			return fmt.Sprintf("%s isn't in the allowed domains (%s)", u, strings.Join(l.AllowedDomains, ", "))
		}
	case tool == "run_shell_command":
		if glob := gates.CommandDenied(str("command"), gates.ExpandCommands(l.Commands)); glob != "" {
			return fmt.Sprintf("the command matches %q, which isn't allowed", glob)
		}
	}
	return ""
}

func (s Set) evalToolCall(ctx context.Context, g Guardrail, tool string, args map[string]any) (why, check string, score float64) {
	if g.Builtin == LimitsID {
		return checkLimitsToolCall(g.Limits, tool, args), "", 0
	}
	data, _ := json.Marshal(args)
	if v := s.judge(ctx, g, fmt.Sprintf("Tool %s with arguments %s", tool, data)); !v.Pass {
		return v.Reason, v.Check, v.Score
	}
	return "", "", 0
}

// ToolCall checks a tool call the model makes before the client sees it:
// the limits guardrail's domains (web_fetch, a browser's navigate) and
// commands (run_shell_command), and custom action guardrails. A refusal
// is what to tell the agent instead of the call.
func (s Set) ToolCall(ctx context.Context, tool string, args map[string]any, external bool) (refusal string, fs []Finding) {
	for _, g := range s.active(StageAction) {
		if !g.Checks(tool, external) {
			continue
		}
		why, check, score := s.evalToolCall(ctx, g, tool, args)
		if why == "" {
			continue
		}
		if g.Builtin == LimitsID || g.Action == Block {
			fs = append(fs, Finding{g.Name, Block, why, score, check})
			return fmt.Sprintf("The %s guardrail refused %s: %s.", g.Name, tool, why), fs
		}
		fs = append(fs, Finding{g.Name, Warn, why, score, check})
	}
	return "", fs
}
