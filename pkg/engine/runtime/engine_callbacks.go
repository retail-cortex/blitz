// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"strings"
	"sync/atomic"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/audit"
	blitzsession "github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/retail-cortex/blitz/pkg/observability"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/retail-cortex/blitz/pkg/textutil"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"
)

// repeatWarnAt is how many times the same call may fail the same way in a
// run before the agent is told to stop repeating it; repeatRefuseAt is
// when the call is refused outright before running (Implements: HE-07, HE-07a).
// duplicateWarnAt and duplicateRefuseAt apply the same circuit-breaker to
// identical successful calls to pureLookupTools, and
// maxConsecutiveChurnRefusals is the hard stop when refused calls keep
// repeating without progress (Implements: HE-07a).
const (
	repeatWarnAt                = 3
	repeatRefuseAt              = 4
	duplicateWarnAt             = 2
	duplicateRefuseAt           = 3
	maxConsecutiveChurnRefusals = 6
)

// pureLookupTools are local read-only lookup/search tools whose identical calls
// in the same turn (with no intervening workspace mutation) return the same
// result and therefore indicate a churn loop when repeated (Implements: HE-07a).
// External/mutable network & MCP tools (web_fetch, web_search,
// list_mcp_resources, read_mcp_resource) and polling, interactive,
// plan-transition, and mutating tools (e.g. task_output, list_tasks, list_jobs,
// todo, ask_user_question, invoke_agent, enter_plan_mode, exit_plan_mode,
// open_file, remember, harness_propose) are intentionally excluded.
var pureLookupTools = map[string]bool{
	"read_file":             true,
	"list_files":            true,
	"glob":                  true,
	"grep":                  true,
	"search_workspace":      true,
	"graph_workspace":       true,
	"lsp":                   true,
	"inspect_table":         true,
	"view_image":            true,
	"view_document":         true,
	"view_media":            true,
	"list_agents":           true,
	"list_or_search_skills": true,
	"activate_skill":        true,
	"read_skill_file":       true,
	"recall_session":        true,
	"recall_observation":    true,
	"harness_evidence":      true,
}

type callFailure struct {
	count int
	why   string
}

func canonicalCallKey(toolName string, args map[string]any) string {
	if len(args) == 0 {
		return toolName + "\x00{}"
	}
	b, _ := json.Marshal(args) // map keys sorted: the same arguments, the same key
	return toolName + "\x00" + string(b)
}

func cloneResultMap(m map[string]any) map[string]any {
	cp := maps.Clone(m)
	if cp == nil {
		return map[string]any{}
	}
	return cp
}

// repeatedFailure counts a failed call in ctx's run and returns how often
// this tool, with these arguments, failed with this error in it (0 outside
// a run).
func repeatedFailure(ctx context.Context, tool string, args map[string]any, why string) int {
	st := stateFrom(ctx)
	if st == nil {
		return 0
	}
	callKey := canonicalCallKey(tool, args)
	n, _ := st.failures.LoadOrStore(callKey+"\x00"+why, new(atomic.Int32))
	count := int(n.(*atomic.Int32).Add(1))
	st.failures.Store(callKey, callFailure{count: count, why: why})
	return count
}

// clearFailures resets the run's repeated-failure and duplicate-lookup
// breakers after a tool call that may have changed workspace state, so a
// previously failing or repeated lookup call may run again (Implements: HE-07a).
func clearFailures(ctx context.Context) {
	if st := stateFrom(ctx); st != nil {
		st.failures.Clear()
		st.duplicates.Clear()
	}
}

// repeatedRefusal checks whether this exact call has already failed at least
// repeatWarnAt times with the same error in ctx's run, and refuses it on the
// repeatRefuseAt-th attempt before running the tool (Implements: HE-07a).
func repeatedRefusal(ctx context.Context, tool string, args map[string]any) map[string]any {
	st := stateFrom(ctx)
	if st == nil {
		return nil
	}
	v, ok := st.failures.Load(canonicalCallKey(tool, args))
	if !ok {
		return nil
	}
	cf, ok := v.(callFailure)
	if !ok || cf.count < repeatWarnAt {
		return nil
	}
	return map[string]any{
		"error": fmt.Sprintf("refused: this exact call has already failed %d times in this turn with the same error (%s). Change the arguments, try another approach, or ask the user.", cf.count, cf.why),
	}
}

// recordDuplicateCall counts identical successful calls to pureLookupTools in
// ctx's run and returns the updated count (0 for non-pure tools or outside a
// run; Implements: HE-07a).
func recordDuplicateCall(ctx context.Context, toolName string, args map[string]any) int {
	if !pureLookupTools[toolName] {
		return 0
	}
	st := stateFrom(ctx)
	if st == nil {
		return 0
	}
	n, _ := st.duplicates.LoadOrStore(canonicalCallKey(toolName, args), new(atomic.Int32))
	return int(n.(*atomic.Int32).Add(1))
}

// duplicateRefusal checks whether this exact pure lookup call has already
// succeeded at least duplicateRefuseAt-1 times in ctx's run without any
// intervening workspace change, and refuses it before execution (Implements: HE-07a).
func duplicateRefusal(ctx context.Context, toolName string, args map[string]any) map[string]any {
	if !pureLookupTools[toolName] {
		return nil
	}
	st := stateFrom(ctx)
	if st == nil {
		return nil
	}
	v, ok := st.duplicates.Load(canonicalCallKey(toolName, args))
	if !ok {
		return nil
	}
	c, ok := v.(*atomic.Int32)
	if !ok {
		return nil
	}
	count := int(c.Load())
	if count < duplicateRefuseAt-1 {
		return nil
	}
	return map[string]any{
		"error": fmt.Sprintf("refused: this exact %s call has already succeeded %d times in this turn with identical arguments and no intervening changes. Use the previous result, change the arguments, try another approach, or answer the user.", toolName, count),
	}
}

// escalateToolIssue records a deterministic tool failure, duplicate-call
// warning, or churn refusal onto runState and drives the two-stage Frontier
// escalation state machine (Implements: TIER-05, TIER-11, TIER-13).
func (e *Engine) escalateToolIssue(ctx agent.Context, toolName string, args map[string]any, errMsg, detail string) string {
	st := stateFrom(ctx)
	if st == nil {
		return ""
	}
	st.taskToolFailures.Add(1)
	fails := st.tierFailures.Add(1)
	st.recordFailure(formatFailureSummary(toolName, args, errMsg, detail))
	return e.maybeEscalateFailures(tierCtxForAgent(ctx), st, fails)
}

// handleChurnRefusal tracks consecutive churn refusals and feeds them into
// Frontier escalation (Implements: HE-07a, TIER-05, TIER-11, TIER-13).
func (e *Engine) handleChurnRefusal(ctx agent.Context, toolName string, args, refusal map[string]any) map[string]any {
	if st := stateFrom(ctx); st != nil {
		st.consecutiveRefusals.Add(1)
		if refusal != nil {
			st.refusedResults.Store(reflect.ValueOf(refusal).Pointer(), struct{}{})
		}
	}
	errMsg, _ := refusal["error"].(string)
	if diag := e.escalateToolIssue(ctx, toolName, args, errMsg, ""); diag != "" {
		refusal["frontier_escalation"] = diag
	}
	return refusal
}

// beforeModel enforces the per-run model-call budget (a sub-agent's own
// and every calling run's), runs the conversation's optimizer over copies
// of the request's messages (.agents/specs/008), tells the read log which
// read_file results the request carries (FS-83), and puts {secrets:key}
// values into the request's messages.
func (e *Engine) beforeModel(ctx agent.Context, req *model.LLMRequest) (*model.LLMResponse, error) {
	if st := stateFrom(ctx); st != nil {
		if n := st.consecutiveRefusals.Load(); n >= maxConsecutiveChurnRefusals {
			return nil, fmt.Errorf("stopped: agent repeated refused tool calls %d times without progress", n)
		}
	}
	for st := stateFrom(ctx); st != nil; st = st.parent {
		n := st.turns.Add(1)
		if st.maxTurns > 0 && n > int64(st.maxTurns) {
			return nil, fmt.Errorf("%w (%d model calls)", api.ErrMaxTurns, st.maxTurns)
		}
	}
	if req != nil {
		sessionID := cmp.Or(ctx.SessionID(), e.sessionOf(ctx))
		modelKey := e.activeModelKey(ctx, req)
		cut, switchCut, _ := e.pruneHorizonFor(sessionID, modelKey, len(req.Contents))
		var archive observationArchiver
		if e.obs != nil && sessionID != "" {
			archive = func(_, _, raw string) string {
				return e.obs.Archive(sessionID, raw)
			}
		}
		req.Contents = pruneRequestContentsWithSwitch(req.Contents, cut, switchCut, archive)
		if st := stateFrom(ctx); st != nil {
			prevCut := st.seenPruneCut.Swap(int64(cut))
			prevSwitch := st.seenSwitchCut.Swap(int64(switchCut))
			if (cut > 0 && int64(cut) > prevCut) || (switchCut > 0 && int64(switchCut) > prevSwitch) {
				st.duplicates.Clear()
			}
			st.pruned.Store(true)
		}
		tctx := tierCtxForAgent(ctx)
		req.Contents = e.maybeEscalateBudget(tctx, req.Contents)
		req.Contents = e.edgeCompress(tctx, req.Contents)
		req.Contents = e.optimize(ctx, req.Contents)
		if e.toolReg != nil {
			e.toolReg.Workspace().Reads().Shown(ctx, req.Contents)
		}
		req.Contents = e.expandContents(req.Contents)
	}
	return nil, nil
}

// resolveAgentCtxTier returns the effective tier for ctx.AgentName() and
// whether it came from an explicit promotion or per-agent tree mapping.
func resolveAgentCtxTier(ctx agent.Context) (string, bool) {
	if st := stateFrom(ctx); st != nil {
		agentName := ""
		if ctx != nil {
			agentName = ctx.AgentName()
		}
		if st.agentPromoted(agentName) {
			return tiers.Frontier, true
		}
		if ctx != nil && st.agentTiers != nil {
			if t, ok := st.agentTiers[agentName]; ok {
				return t, true
			}
		}
	}
	return activeTierFrom(ctx), false
}

// tierForAgentCtx returns the active tier for ctx.AgentName(), honoring
// promoted runs and per-agent tree tier mappings (Implements: TIER-03, TIER-13).
func tierForAgentCtx(ctx agent.Context) string {
	t, _ := resolveAgentCtxTier(ctx)
	return t
}

func tierCtxForAgent(ctx agent.Context) context.Context {
	if t, explicit := resolveAgentCtxTier(ctx); explicit {
		return setActiveTier(ctx, t)
	}
	return ctx
}

// modelKeyOf returns a normalized "provider/model" key for llm (or llm.Name()
// when provider cannot be determined), used to detect cross-model switches.
func modelKeyOf(llm model.LLM, cfg *config.Config) string {
	if llm == nil {
		return ""
	}
	name := strings.TrimSpace(llm.Name())
	if name == "" {
		return ""
	}
	if prov := providerForModel(llm, cfg); prov != "" {
		if p, m := ParseModelRef(name, prov); p != "" {
			return p + "/" + m
		}
		return prov + "/" + name
	}
	return name
}

// activeModelKey resolves the normalized provider/model key for the model
// about to serve req in beforeModel.
func (e *Engine) activeModelKey(ctx agent.Context, req *model.LLMRequest) string {
	if st := stateFrom(ctx); st != nil {
		if st.activeModel != nil {
			agentName := ""
			if ctx != nil {
				agentName = ctx.AgentName()
			}
			if k := st.activeModel(agentName); k != "" {
				return k
			}
		}
		if ctx != nil && st.modelKeys[ctx.AgentName()] != "" {
			return st.modelKeys[ctx.AgentName()]
		}
	}
	var agentLLM model.LLM
	if ctx != nil {
		e.mu.RLock()
		agentLLM = e.modelForLocked(ctx.AgentName())
		e.mu.RUnlock()
	}
	if req != nil && req.Model != "" {
		if agentLLM != nil && req.Model == agentLLM.Name() {
			return modelKeyOf(agentLLM, e.cfg)
		}
		p, m := ParseModelRef(req.Model, DefaultProvider(e.cfg))
		if p != "" {
			return p + "/" + m
		}
		return m
	}
	if st := stateFrom(ctx); st != nil && ctx != nil && st.models[ctx.AgentName()] != "" {
		p, m := ParseModelRef(st.models[ctx.AgentName()], DefaultProvider(e.cfg))
		if p != "" {
			return p + "/" + m
		}
		return m
	}
	return modelKeyOf(agentLLM, e.cfg)
}

// expandSecrets is text with {secrets:key} values put in, and those used
// remembered for the redactors.
func (e *Engine) expandSecrets(text string) string {
	if e.secrets == nil {
		return text
	}
	out, used := e.secrets(text)
	redact.Remember(used...)
	return out
}

// expandContents puts secrets into copies of the messages that name them:
// the session's own stay as they were, so nothing stores a value.
func (e *Engine) expandContents(contents []*genai.Content) []*genai.Content {
	if e.secrets == nil {
		return contents
	}
	var out []*genai.Content
	for i, c := range contents {
		if c == nil || !partsNameSecrets(c.Parts) {
			if out != nil {
				out = append(out, c)
			}
			continue
		}
		if out == nil {
			out = append(make([]*genai.Content, 0, len(contents)), contents[:i]...)
		}
		cp := &genai.Content{Role: c.Role, Parts: make([]*genai.Part, len(c.Parts))}
		for j, p := range c.Parts {
			if p == nil || !secrets.HasPlaceholders(p.Text) {
				cp.Parts[j] = p
				continue
			}
			q := *p
			q.Text = e.expandSecrets(p.Text)
			cp.Parts[j] = &q
		}
		out = append(out, cp)
	}
	if out == nil {
		return contents
	}
	return out
}

func partsNameSecrets(parts []*genai.Part) bool {
	for _, p := range parts {
		if p != nil && secrets.HasPlaceholders(p.Text) {
			return true
		}
	}
	return false
}

// afterModel records token usage for the run's session.
func (e *Engine) afterModel(ctx agent.Context, resp *model.LLMResponse, respErr error) (*model.LLMResponse, error) {
	e.guardOutput(ctx, resp) // secrets it echoes, and guardrails on the answer: secrets, personal data, custom checks
	if resp == nil || resp.Partial {
		return nil, nil
	}
	e.noteFallback(ctx, resp)
	e.noteUnshown(ctx, resp)
	if lines, _ := resp.CustomMetadata[LearnedKey].([]string); len(lines) > 0 {
		// What a refusal taught about the model, told once (spec_056 CA-13).
		if notice := e.noticeTo(ctx); notice != nil {
			for _, l := range lines {
				notice(l)
			}
		}
	}
	if resp.UsageMetadata == nil && resp.Content == nil {
		return nil, nil // not an answer (nothing to count)
	}
	// An answer without usage (a server that doesn't send it) is still a
	// call, of unknown cost: the session's usage stops claiming a price.
	id := "default"
	if st := stateFrom(ctx); st != nil {
		id = st.sessionID
	}
	// Price by the model that actually answered: with server-side fallback
	// it can differ from the configured one.
	served := resp.ModelVersion
	if o, ok := originOf(resp); ok && (served == "" || !e.usage.HasPrice(served)) {
		// The model that answered, priced or not: a fallback with no price
		// is unpriced, never charged at the primary's (spec_056 CA-92).
		served = o.Model
	}
	if served == "" || (!e.usage.HasPrice(served) && !isFallback(resp)) {
		name, _ := e.AgentModel(ctx.AgentName()) // the calling agent's model (it may be pinned)
		if st := stateFrom(ctx); st != nil {
			if st.models[ctx.AgentName()] != "" {
				name = st.models[ctx.AgentName()] // a run with its own agent or model
			}
			if st.promotedModel != nil {
				if promoted, ok := st.promotedModel(ctx.AgentName()); ok && promoted != "" {
					name = promoted // promoted live to Frontier (Implements: TIER-13)
				}
			}
		}
		served = name
	}
	var writes int64
	switch v := resp.CustomMetadata[CacheWriteTokensKey].(type) {
	case int64:
		writes = v
	case int:
		writes = int64(v)
	case float64:
		writes = int64(v)
	}
	o, _ := originOf(resp)
	scope := id
	if ctx != nil && ctx.SessionID() != "" {
		scope = ctx.SessionID()
	}
	c := Charge{Session: id, Scope: scope, Purpose: api.PurposeTurn, Model: served, Origin: o, Usage: resp.UsageMetadata, CacheWrites: writes}
	st := stateFrom(ctx)
	tier := tierForAgentCtx(ctx)
	if tier != "" {
		observability.RecordTierCall(ctx, tier, ctx.AgentName(), served)
	}
	if st != nil && st.taskID != "" {
		c.Task, c.Purpose = st.taskID, api.PurposeTask // its cost cap counts its own
	}
	if st == nil {
		e.restoreUsage(id)
		e.usage.Charge(ctx, c) // no session to keep it in
		return nil, nil
	}
	call := e.charge(ctx, c)
	st.addCallUsage(call)
	return nil, nil
}

// fallbackState is a fallback model answering for primary.
type fallbackState struct{ served, primary string }

// noteFallback tells the user when a fallback model starts answering and
// when the primary is back, once per change in the session (a background
// task's apart) rather than on every call.
func (e *Engine) noteFallback(ctx context.Context, resp *model.LLMResponse) {
	primary, _ := resp.CustomMetadata[FallbackFromKey].(string)
	now := fallbackState{primary: primary}
	if primary != "" {
		now.served = resp.ModelVersion
	}
	key := ""
	if st := stateFrom(ctx); st != nil {
		key = st.sessionID + "\x00" + st.taskID
	}
	e.fallbackMu.Lock()
	prev := e.fallbackBy[key]
	if now.served == "" {
		delete(e.fallbackBy, key)
	} else {
		if e.fallbackBy == nil {
			e.fallbackBy = map[string]fallbackState{}
		}
		e.fallbackBy[key] = now
	}
	e.fallbackMu.Unlock()
	notice := e.noticeTo(ctx)
	if now.served == prev.served || notice == nil {
		return
	}
	msg := i18n.T("model.fallback_recovered", "model", prev.primary) // the model that recovered
	if now.served != "" {
		msg = i18n.T("model.fallback", "primary", primary, "model", now.served)
		if reason, _ := resp.CustomMetadata[FallbackReasonKey].(string); reason != "" {
			msg = i18n.T("model.fallback_error", "primary", primary, "model", now.served, "error", reason)
		}
	}
	slog.InfoContext(ctx, msg)
	notice(msg)
}

// beforeTool audits the call, gates MCP tools, and runs pre_tool hooks.
// Returning a result map skips the tool and hands that result to the model.
func (e *Engine) beforeTool(ctx agent.Context, t tool.Tool, args map[string]any) (map[string]any, error) {
	log := e.toolReg.Hooks().Audit()
	name := t.Name()
	if c, ok := args["command"].(string); ok && name == "blitz" {
		name = "blitz:" + strings.Join(strings.Fields(strings.ToLower(c)), " ") // the command, in the audit (spec_060 DRV-73)
	}
	log.LogContext(ctx, audit.Entry{Kind: audit.KindToolCall, Tool: name, Args: args})

	if r := planRefusal(stateFrom(ctx), tools.PlanGateFrom(ctx).Planning(), t.Name(), args); r != nil {
		return r, nil
	}
	if r := allowedRefusal(stateFrom(ctx), t.Name()); r != nil {
		return r, nil
	}
	if r := repeatedRefusal(ctx, t.Name(), args); r != nil {
		return e.handleChurnRefusal(ctx, t.Name(), args, r), nil
	}
	if r := duplicateRefusal(ctx, t.Name(), args); r != nil {
		errMsg, _ := r["error"].(string)
		log.LogContext(ctx, audit.Entry{
			Kind:     audit.KindDenial,
			Tool:     t.Name(),
			Args:     args,
			Decision: "duplicate-call",
			Detail:   errMsg,
		})
		return e.handleChurnRefusal(ctx, t.Name(), args, r), nil
	}
	if rule := e.toolReg.Rules().ToolDenied(t.Name(), args); rule != nil {
		log.LogContext(ctx, audit.Entry{Kind: audit.KindDenial, Tool: t.Name(), Decision: "rule-deny " + rule.String()})
		return map[string]any{"error": fmt.Sprintf("denied by the permission rule deny %s", rule)}, nil
	}
	if r := e.preToolHooks(ctx, t, args); r != nil {
		return r, nil
	}
	if e.guard != nil { // guardrails on the action: limits, custom checks
		v := e.guard.ToolCall(ctx, e.guardCall(ctx, ctx, t.Name(), args))
		e.tell(ctx, v.Notices)
		if v.Refusal != "" {
			log.LogContext(ctx, audit.Entry{Kind: audit.KindDenial, Tool: t.Name(), Decision: "guardrail", Detail: v.Refusal})
			return map[string]any{"error": v.Refusal}, nil
		}
	}
	if err := e.toolReg.ApproveMCP(ctx, t.Name(), args); err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	return nil, nil
}

// preToolHooks runs pre_tool hooks (spec_027_parity PAR-HK-10): a block or
// deny stops the call; updated_args replace its arguments (checked against
// the deny rules again; the tool still checks paths and the sandbox);
// allow lets the call through its approvals, and ask puts it to the user
// first; additional_context goes to the agent with the result.
func (e *Engine) preToolHooks(ctx agent.Context, t tool.Tool, args map[string]any) map[string]any {
	scripts := e.toolReg.ScriptHooks()
	if !scripts.Has("pre_tool") {
		return nil
	}
	out := scripts.PreTool(ctx, e.sessionOf(ctx), t.Name(), args)
	if out.Blocked {
		return map[string]any{"error": "blocked by pre_tool hook: " + out.Reason}
	}
	if out.UpdatedArgs != nil {
		clear(args) // the same map the tool gets
		maps.Copy(args, out.UpdatedArgs)
		if rule := e.toolReg.Rules().ToolDenied(t.Name(), args); rule != nil {
			return map[string]any{"error": fmt.Sprintf("denied by the permission rule deny %s", rule)}
		}
	}
	hooks := e.toolReg.Hooks()
	id := tools.CallID(ctx)
	switch out.Decision {
	case "ask":
		why := out.Reason
		if why == "" {
			why = "a pre_tool hook asks"
		}
		if err := hooks.Approve(ctx, api.ApprovalRequest{
			Tool: t.Name(), Kind: api.ActionCommand, Detail: fmt.Sprintf("%s %s (%s)", t.Name(), argsSummary(args), why), MustAsk: true,
		}); err != nil {
			return map[string]any{"error": err.Error()}
		}
		hooks.GrantCall(ctx)
	case "allow":
		hooks.GrantCall(ctx)
	}
	if out.Context != "" && id != "" {
		e.hookContext.Store(id, out.Context)
	}
	return nil
}

// argsSummary is a call's arguments in brief, for a question.
func argsSummary(args map[string]any) string {
	b, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return textutil.Ellipsize(string(b), 300)
}

// exitCode is a command's exit code in a tool's result (run_shell_command,
// run_skill_script); 0 when there's none.
func exitCode(result map[string]any) int {
	switch c := result["exit_code"].(type) {
	case int:
		return c
	case int64:
		return int(c)
	case float64:
		return int(c)
	}
	return 0
}

// afterTool runs post_tool hooks, audits the outcome, and attaches messages
// the user sent while the turn was running (see Steer).
func (e *Engine) afterTool(ctx agent.Context, t tool.Tool, args, result map[string]any, toolErr error) (map[string]any, error) {
	id := tools.CallID(ctx)
	alreadyRefused := false
	if result != nil {
		if st := stateFrom(ctx); st != nil {
			_, alreadyRefused = st.refusedResults.LoadAndDelete(reflect.ValueOf(result).Pointer())
		}
	}
	e.toolReg.Hooks().EndCall(ctx)
	e.toolReg.ScriptHooks().PostTool(ctx, e.sessionOf(ctx), t.Name(), args, result, toolErr)
	entry := audit.Entry{Kind: audit.KindToolResult, Tool: t.Name(), Decision: "ok"}
	if toolErr != nil {
		entry.Decision, entry.Error = "error", toolErr.Error()
	} else if msg, _ := result["error"].(string); msg != "" {
		entry.Decision, entry.Error = "error", msg
	}
	observability.RecordToolCall(ctx, t.Name(), entry.Decision)
	// What failed, for what agents learn from their runs
	// (spec_048_harness_learning HE-02): the call's arguments, and for a
	// command that exited nonzero its code and the end of its output.
	if code := exitCode(result); entry.Decision == "ok" && code != 0 {
		out, _ := result["output"].(string)
		entry.Decision, entry.Error, entry.Detail = "exit", fmt.Sprintf("exit code %d", code), textutil.Tail(strings.TrimSpace(out), 300)
	}
	if !alreadyRefused {
		e.recordSkillTool(ctx, t.Name(), args, result, entry.Decision)
	}
	inPlanMode := tools.PlanGateFrom(ctx).Planning()
	if st := stateFrom(ctx); st != nil && st.planOnly {
		inPlanMode = true
	}
	if entry.Decision != "ok" {
		entry.Args = args
	} else {
		if st := stateFrom(ctx); st != nil && isFileWriteTool(t.Name()) {
			st.wroteFiles.Store(true)
			st.recordTouchedFiles(writtenPathsFrom(t.Name(), args, result)...)
		}
		stateChanging := !PlanAllows(t.Name()) && !pureLookupTools[t.Name()]
		if stateChanging || (t.Name() == "invoke_agent" && !inPlanMode) {
			clearFailures(ctx) // a successful state-changing call resets the churn breaker (Implements: HE-07a)
		}
		if stateChanging {
			if st := stateFrom(ctx); st != nil {
				st.tierFailures.Store(0) // reset deterministic failure streak (Implements: TIER-05)
			}
		}
	}
	e.toolReg.Hooks().Audit().LogContext(ctx, entry)
	out := result
	changed := false
	if e.guard != nil && toolErr == nil { // guardrails on what the tool brought back: injection, custom checks
		v := e.guard.ToolResult(ctx, e.guardCall(ctx, ctx, t.Name(), args), out)
		e.tell(ctx, v.Notices)
		if v.Result != nil {
			out, changed = v.Result, true
		}
	}
	if r := e.attachRules(ctx, t.Name(), args, out, toolErr); r != nil {
		out, changed = r, true
	}
	if r := e.attachSteers(ctx, out, toolErr); r != nil {
		out, changed = r, true
	}
	if d := e.toolReg.EditDiagnostics(ctx, t.Name(), args, out); len(d) > 0 {
		out = cloneResultMap(out)
		out["diagnostics"] = d
		changed = true
	}
	// The same call failing the same way again (spec_048_harness_learning
	// HE-07): say so, so the agent changes course instead of retrying.
	if entry.Decision != "ok" {
		if !alreadyRefused {
			if n := repeatedFailure(ctx, t.Name(), args, entry.Error); n >= repeatWarnAt {
				if st := stateFrom(ctx); st != nil {
					st.consecutiveRefusals.Add(1)
				}
				out = cloneResultMap(out)
				out["repeated_failure"] = fmt.Sprintf("This exact call has now failed %d times in this turn with the same error. Don't make it again: read the error, then change the call, try another way, or ask the user.", n)
				changed = true
			}
			// Confidence-based waterfall escalation on deterministic tool/command
			// failures (.agents/specs/009 TIER-05, TIER-13).
			if diag := e.escalateToolIssue(ctx, t.Name(), args, entry.Error, entry.Detail); diag != "" {
				out = cloneResultMap(out)
				out["frontier_escalation"] = diag
				changed = true
			}
		}
	} else {
		dupCount := recordDuplicateCall(ctx, t.Name(), args)
		if dupCount >= duplicateWarnAt {
			warn := fmt.Sprintf("This exact %s call has now succeeded %d times in this turn with identical arguments and no intervening changes. Don't repeat it again (the next identical call will be refused): use the previous result, change the arguments, or answer the user.", t.Name(), dupCount)
			out = cloneResultMap(out)
			out["repeated_call"] = warn
			changed = true
			if diag := e.escalateToolIssue(ctx, t.Name(), args, warn, ""); diag != "" {
				out["frontier_escalation"] = diag
			}
		} else if st := stateFrom(ctx); st != nil {
			st.consecutiveRefusals.Store(0)
		}
	}
	if text, ok := e.hookContext.LoadAndDelete(id); ok && id != "" {
		out = cloneResultMap(out)
		out["hook_context"] = text
		changed = true
	}
	if changed {
		if toolErr != nil { // returning a result replaces the error; keep it visible
			out["error"] = toolErr.Error()
		}
		return out, nil
	}
	return nil, nil
}

func (e *Engine) sessionOf(ctx context.Context) string {
	if st := stateFrom(ctx); st != nil {
		return st.sessionID
	}
	return ""
}

// recordSkillTool records OTel metrics and per-session skill usage metadata
// when a skill tool (activate_skill, read_skill_file, or run_skill_script)
// finishes.
func (e *Engine) recordSkillTool(ctx agent.Context, toolName string, args, result map[string]any, decision string) {
	var skillName, action string
	switch toolName {
	case "activate_skill":
		skillName = audit.Arg(args, "skill_name", "skill", "name")
		action = "activate"
	case "read_skill_file":
		skillName = audit.Arg(args, "skill_name", "skill", "name")
		action = "reference"
	case "run_skill_script":
		skillName = audit.Arg(args, "skill", "skill_name", "name")
		action = "script"
	default:
		return
	}
	if skillName == "" {
		return
	}
	agentName := ""
	if ctx != nil {
		agentName = ctx.AgentName()
	}
	tier := tierForAgentCtx(ctx)
	timedOut, _ := result["timed_out"].(bool)
	failed := decision != "ok" || timedOut
	outcome := "ok"
	if failed {
		outcome = "error"
	}
	skillType, isMeta := e.skillProv.EffectiveSkillType(agentName, skillName)
	if skillType == 0 && !failed {
		switch toolName {
		case "run_skill_script":
			skillType = skills.SkillTypeScripts
		case "read_skill_file":
			skillType = skills.SkillTypeReferences
		default:
			skillType = skills.SkillTypeInstructions
		}
	}
	observability.RecordSkillApplication(ctx, skillName, skillType, action, agentName, tier, outcome)
	sessionID := e.sessionOf(ctx)
	if e.skillUsage == nil || sessionID == "" {
		return
	}
	delta := blitzsession.SkillUsageDelta{
		Name: skillName,
		Type: skillType,
		Meta: isMeta,
	}
	switch toolName {
	case "activate_skill":
		if failed {
			delta.Failures = 1
		} else {
			delta.AppliedType = skills.SkillTypeInstructions
			delta.Activations = 1
		}
	case "read_skill_file":
		if failed {
			delta.Failures = 1
		} else {
			delta.AppliedType = skills.SkillTypeReferences
			delta.RefsRead = 1
		}
	case "run_skill_script":
		if failed {
			delta.Failures = 1
			if decision == "exit" || timedOut {
				delta.AppliedType = skills.SkillTypeScripts
				delta.ScriptsRun = 1
			}
		} else {
			delta.AppliedType = skills.SkillTypeScripts
			delta.ScriptsRun = 1
		}
	}
	if err := e.skillUsage.RecordSkillUsage(sessionID, delta); err != nil {
		slog.DebugContext(ctx, "record skill usage failed", "session", sessionID, "skill", skillName, "error", err)
	}
}
