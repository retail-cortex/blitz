// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package runtime runs the agent: it wraps Google's ADK runner, builds the
// agent tree with its tools and sub-agents, runs a prompt as a turn within
// its limits, delivers steering mid-turn, answers side questions without
// touching history, compacts history, and records usage and traces. It
// also makes the models (Gemini, Anthropic, OpenAI, Ollama) and falls back
// between them (spec_016_engine, spec_015_models; .agents/specs/004 ENG-01, ENG-06).
package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/agents"
	"github.com/retail-cortex/blitz/pkg/engine/audit"
	"github.com/retail-cortex/blitz/pkg/engine/optimizer"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/retail-cortex/blitz/pkg/modelfacts"
	"github.com/retail-cortex/blitz/pkg/observability"
	"github.com/retail-cortex/blitz/pkg/textutil"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/artifact"
	"google.golang.org/adk/v2/memory"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/platform"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/session/compaction"
	"google.golang.org/genai"
)

const appName = "blitz"

// MaxSubagentDepth bounds nested invoke_agent calls so agents cannot recurse forever.
const MaxSubagentDepth = 3

var (
	// ErrSubagentDepth is returned when invoke_agent nesting exceeds MaxSubagentDepth.
	ErrSubagentDepth = errors.New("maximum sub-agent nesting depth exceeded")
)

type (
	subagentDepthKey struct{}
	runStateKey      struct{}
	turnNoticeKey    struct{}
	turnStatusKey    struct{}
)

const (
	// Escalation stages for the two-stage Advisor -> Pruned Promote state
	// machine (.agents/specs/009 TIER-05, TIER-06).
	escalationNone     int32 = 0 // not yet escalated
	escalationAdvising int32 = 1 // Stage 1 Advisor call in flight (prevents parallel batch race to Stage 2)
	escalationAdvised  int32 = 2 // Stage 1: Frontier Advisor consulted (lower-tier cache stays hot)
	escalationPromoted int32 = 3 // Stage 2: promoted directly to Frontier with pruned history

	// maxFailureHistory bounds the ring of recent failure summaries kept on
	// runState for building compact Failure Dossiers.
	maxFailureHistory = 5
)

// runState is carried in the context of one Execute call.
type runState struct {
	// conversationModel is the conversation's own model, if it has one
	// (WithConversationModel).
	conversationModel model.LLM
	sessionID         string
	// adkSessionID is the ADK runner session ID for this run when it differs
	// from sessionID (e.g. "subagent-<agent>-<seq>" or an isolated workflow
	// step session), used for isolated model history and parent-chain
	// observation recall fallback.
	adkSessionID string
	// ownerSession is an explicit parent session ID passed via
	// WithOwnerSession so recall_observation can read parent archives.
	ownerSession string
	// goal is the initial prompt for this Execute or InvokeSubagent run,
	// used to build compact Failure Dossiers during Stage 1 escalation.
	goal        string
	maxTurns    int
	turns       atomic.Int64
	attachments []*genai.Part
	planOnly    bool   // refuse tools that could change anything (see WithPlanOnly)
	mode        string // names a read-only mode other than plan in refusals (see WithReadOnly)
	// allowed limits the run to these tools (see WithAllowedTools); nil
	// means no limit.
	allowed map[string]bool
	// agent and model replace the active agent and the configured model for
	// this run only (see WithAgent, WithModel).
	agent string
	model model.LLM
	// models names the model each agent of an overridden tree runs on, for
	// pricing; nil when the run uses the engine's own tree.
	models map[string]string
	// modelKeys holds the normalized provider/model cache key per agent for
	// an overridden tree (used by beforeModel to detect cross-model switches).
	modelKeys map[string]string
	// agentTiers maps each agent in a tiered tree to its resolved tier name
	// ("" when pinned or untiered) for callbacks and telemetry (Implements: TIER-03, TIER-13).
	agentTiers map[string]string
	// activeModel dynamically resolves the active provider/model key for
	// agents whose endpoint may live-swap via escalatingModel.
	activeModel func(agentName string) string
	// taskID is the background task this run is ("" for a turn): its
	// usage is counted for the task too.
	taskID string
	// failures counts the run's failed calls by tool, arguments and error
	// (*atomic.Int32), to tell the agent when it repeats one.
	failures sync.Map
	// duplicates counts identical successful calls to pure lookup tools by
	// tool and canonical JSON arguments (*atomic.Int32), to break read-only
	// churn loops (Implements: HE-07a).
	duplicates sync.Map
	// consecutiveRefusals counts back-to-back churn refusals (repeated failure
	// or duplicate lookup) so beforeModel can stop runaway loops when tiering
	// is disabled or already on Frontier (Implements: HE-07a).
	consecutiveRefusals atomic.Int32
	// refusedResults tracks response map pointers returned by beforeTool churn
	// refusals (uintptr -> struct{}) so ADK's subsequent afterTool pass does
	// not double-count the same refused call into repeatedFailure/escalation.
	refusedResults sync.Map
	// holds are the answers streaming in the run, held back while their
	// end may be a secret still arriving (see guardOutput).
	holds sync.Map
	// optimizer is the conversation's optimizer settings (see
	// WithOptimizer); off when unset.
	optimizer optimizer.Settings
	// tiers is the conversation's model tiering settings (see WithTiers);
	// carried into sub-agents and background tasks (Implements: TIER-01).
	tiers tiers.Settings
	// resolvedTiers caches e.resolvedTiers(st) so model wrappers (such as
	// dynamic effort dialing) can read resolved tier settings without Engine.
	resolvedTiers tiers.Settings
	// tierOverride routes an unpinned root turn to a specific tier (e.g.
	// /plan -> frontier, CarryOutPrompt -> mid; Implements: TIER-11).
	tierOverride string
	// promoteModel swaps lower-tier active endpoints to Frontier after Stage 2
	// escalation triggers (Implements: TIER-05, TIER-11).
	promoteModel func(model.LLM)
	// promotedToFrontier records that promoteModel swapped this run to Frontier.
	promotedToFrontier atomic.Bool
	// promotedModel returns the promoted Frontier model's Name() and true when
	// agentName has been promoted via escalatingModel, or ("", false) for
	// non-escalated (pinned, untiered, or already-Frontier) transfer targets
	// (Implements: TIER-13).
	promotedModel func(agentName string) (string, bool)
	// tierFailures counts consecutive deterministic tool/command failures in
	// this run for waterfall and budget-cap escalation (Implements: TIER-05, TIER-06).
	tierFailures atomic.Int64
	// escalationStage tracks the two-stage Advisor -> Pruned Promote state
	// machine: 0 = none, 1 = advising, 2 = advised, 3 = promoted (Implements: TIER-05, TIER-06).
	escalationStage atomic.Int32
	// seenPruneCut and seenSwitchCut track the last pruning horizons observed
	// by beforeModel so st.duplicates clears whenever older observations are
	// pruned/archived out of context (Implements: HE-07a).
	seenPruneCut  atomic.Int64
	seenSwitchCut atomic.Int64
	// postAdvisorFailures counts deterministic failures occurring after
	// Stage 1 Advisor guidance has been delivered.
	postAdvisorFailures atomic.Int64
	// wroteFiles records whether a file-writing tool succeeded in this run
	// so verify_diff knows when to critique changes (Implements: TIER-08).
	wroteFiles atomic.Bool
	// costMicroUSD, modelCalls, inputTokens, outputTokens, and taskToolFailures
	// accumulate end-to-end task economics for OTel histograms and /reflect (Implements: TIER-13).
	costMicroUSD     atomic.Int64
	modelCalls       atomic.Int64
	inputTokens      atomic.Int64
	outputTokens     atomic.Int64
	taskToolFailures atomic.Int64
	// failureHistory holds a bounded ring of recent concise failure summaries
	// for Stage 1 Failure Dossiers (guarded by failureMu).
	failureMu      sync.Mutex
	failureHistory []string
	// touchedFiles records unique workspace file paths modified by
	// fileWriteTools during this run (guarded by touchedMu) so Failure
	// Dossiers and verify_diff scope git diff strictly to touched files.
	touchedMu    sync.Mutex
	touchedFiles []string
	touchedSet   map[string]bool
	// budgetAdvice stores durable Stage 1 budget-cap Advisor guidance and the
	// content index where it was first injected so subsequent warm turns
	// splice it identically without busting prompt caches.
	budgetAdviceMu sync.Mutex
	budgetAdvice   string
	budgetAdviceAt int
	// parent is the run a sub-agent with its own budget was called from,
	// or a budget several runs share (see Budget): its model calls count
	// toward each run up the chain too.
	parent *runState
	// pruned records that beforeModel already ran cache-safe pruning for
	// this run so downstream wrappers (imageModel, settingsModel) skip
	// redundant full-history pruning passes.
	pruned atomic.Bool
}

func (st *runState) escalated() bool {
	return st != nil && st.escalationStage.Load() >= escalationAdvised
}

// agentPromoted reports whether agentName's active endpoint has been promoted
// to Frontier in this run. When promotedModel is wired (tiered trees and
// escalating sub-agents), it checks that specific agent so pinned, untiered,
// or already-Frontier transfer targets keep their own tier and pricing.
func (st *runState) agentPromoted(agentName string) bool {
	if st == nil {
		return false
	}
	if st.promotedModel != nil {
		_, ok := st.promotedModel(agentName)
		return ok
	}
	return st.promotedToFrontier.Load()
}

func (st *runState) recordFailure(summary string) {
	if summary == "" {
		return
	}
	st.failureMu.Lock()
	st.failureHistory = append(st.failureHistory, summary)
	if len(st.failureHistory) > maxFailureHistory {
		st.failureHistory = append([]string(nil), st.failureHistory[len(st.failureHistory)-maxFailureHistory:]...)
	}
	st.failureMu.Unlock()
}

func (st *runState) lastFailureSummary() string {
	st.failureMu.Lock()
	defer st.failureMu.Unlock()
	if len(st.failureHistory) == 0 {
		return ""
	}
	return st.failureHistory[len(st.failureHistory)-1]
}

func (st *runState) recentFailures() []string {
	st.failureMu.Lock()
	defer st.failureMu.Unlock()
	if len(st.failureHistory) == 0 {
		return nil
	}
	return slices.Clone(st.failureHistory)
}

func (st *runState) recordTouchedFiles(paths ...string) {
	if len(paths) == 0 {
		return
	}
	st.touchedMu.Lock()
	defer st.touchedMu.Unlock()
	if st.touchedSet == nil {
		st.touchedSet = map[string]bool{}
	}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if clean == "." || st.touchedSet[clean] {
			continue
		}
		st.touchedSet[clean] = true
		st.touchedFiles = append(st.touchedFiles, clean)
	}
}

func (st *runState) touchedFileList() []string {
	st.touchedMu.Lock()
	defer st.touchedMu.Unlock()
	if len(st.touchedFiles) == 0 {
		return nil
	}
	return slices.Clone(st.touchedFiles)
}

func (st *runState) setBudgetAdvice(text string, at int) {
	st.budgetAdviceMu.Lock()
	st.budgetAdvice = text
	st.budgetAdviceAt = at
	st.budgetAdviceMu.Unlock()
}

func (st *runState) getBudgetAdvice() (string, int, bool) {
	st.budgetAdviceMu.Lock()
	defer st.budgetAdviceMu.Unlock()
	if st.budgetAdvice == "" {
		return "", 0, false
	}
	return st.budgetAdvice, st.budgetAdviceAt, true
}

// addCallUsage accumulates a priced model call's tokens, call count, and USD
// cost onto st and every enclosing parent runState without double-counting
// session billing (Implements: TIER-13).
func (st *runState) addCallUsage(call api.Call) {
	microUSD := int64(math.Round(call.Usage.CostUSD * 1e6))
	for cur := st; cur != nil; cur = cur.parent {
		cur.modelCalls.Add(1)
		if call.Usage.Input > 0 {
			cur.inputTokens.Add(call.Usage.Input)
		}
		if call.Usage.Output > 0 {
			cur.outputTokens.Add(call.Usage.Output)
		}
		if microUSD > 0 {
			cur.costMicroUSD.Add(microUSD)
		}
	}
}

// effectiveTiers returns st's resolved tier settings, falling back to
// resolving st.tiers against defaults when st was constructed directly in tests.
func (st *runState) effectiveTiers() tiers.Settings {
	if st == nil {
		return tiers.Settings{}
	}
	if st.resolvedTiers.Enabled != nil {
		return st.resolvedTiers
	}
	return st.tiers.Resolve(config.TiersConfig{})
}

// child is the state of a run started from st (nil: none): the same
// session, the same restrictions (plan-only or read-only, allowed tools)
// and overrides (agent, model, task, optimizer), with its own model-call
// budget.
// The caller sets parent when the calls should still count toward st's.
func (st *runState) child(maxTurns int) *runState {
	c := &runState{maxTurns: maxTurns}
	if st != nil {
		c.sessionID, c.planOnly, c.mode, c.allowed = st.sessionID, st.planOnly, st.mode, st.allowed
		c.agent, c.model, c.conversationModel, c.models, c.taskID = st.agent, st.model, st.conversationModel, st.models, st.taskID
		c.optimizer = st.optimizer
		c.tiers = st.tiers.Clone()
		c.resolvedTiers = st.resolvedTiers.Clone()
	}
	return c
}

// Budget is a model-call budget several Execute calls share: the runs of
// one turn (its first, an approved plan's, a stop hook's, a goal's or a
// rule's continuation), or a job's workflow steps.
type Budget struct{ st *runState }

// NewBudget is a budget of max model calls (0: no limit of its own) whose
// calls count toward within too (nil: none).
func NewBudget(max int, within *Budget) *Budget {
	b := &Budget{st: &runState{maxTurns: max}}
	if within != nil {
		b.st.parent = within.st
	}
	return b
}

// Exhausted reports whether a run was stopped at this budget's own limit
// (not one it counts toward).
func (b *Budget) Exhausted() bool {
	return b != nil && b.st.maxTurns > 0 && b.st.turns.Load() > int64(b.st.maxTurns)
}

func stateFrom(ctx context.Context) *runState {
	s, _ := ctx.Value(runStateKey{}).(*runState)
	return s
}

// Engine orchestrates the Google ADK execution lifecycle for Blitz.
// It is safe for concurrent use.
type Engine struct {
	// guard checks each step (guardrails; nil: none).
	guard Guard
	// secrets expands {secrets:key} as the model is called (nil: none).
	secrets func(text string) (string, []string)
	// hookContext is pre_tool hooks' additional_context, by tool call ID,
	// until the result goes back.
	hookContext sync.Map
	// hookModels judge prompt hooks naming a model, by its reference.
	hookModels map[string]model.LLM

	cfg   *config.Config
	tasks *taskManager
	// compactAt is the active model's compaction point (spec_056 CA-110),
	// set as the agents are built (under mu).
	compactAt int
	// projectTrusted means the project's agents may loosen the mode.
	projectTrusted bool
	// reviewModel reviews actions in the auto mode (nil: e.llm).
	reviewModel model.LLM
	agentReg    *agents.Registry
	skillProv   *skills.Provider
	toolReg     *tools.Registry
	usage       *UsageTracker
	media       *mediaSource // stored attachments, and the uploader

	// Shared across runner rebuilds so switching agent or model keeps history.
	sessions  session.Service
	artifacts artifact.Service
	memories  memory.Service

	subagentSeq atomic.Int64
	turns       TurnStore       // nil: turns are not chained
	usageStore  UsageStore      // nil: usage lasts as long as the process
	skillUsage  SkillUsageStore // nil: skill usage is not persisted per session

	steerMu sync.Mutex
	steers  map[string][]string // session ID -> messages sent mid-turn
	// steering are the sessions whose turn takes steer messages: from its
	// start until it collects the unread ones (CloseSteers).
	steering map[string]int // runs taking steer messages, by session (parallel workflow steps share one)

	notice     func(string)
	onCompact  func(sessionID, reason string) // notified after compaction completes (Implements: MEM-01)
	settingsMu sync.RWMutex
	settings   map[string]config.ModelSettings // model name -> [model_settings]
	effort     string                          // session-wide reasoning effort (/effort)
	agency     string                          // the agency level the root agent's prompt names (/set agency)

	scoped scopedRules // path-scoped project rules

	fallbackMu sync.Mutex
	// fallbackBy is, by run (session and task), the fallback answering
	// now and the primary it stands in for; absent while the primary is.
	fallbackBy map[string]fallbackState

	cacheStateMu sync.Mutex
	cacheState   map[string]sessionCacheState
	now          func() time.Time // injectable clock for tests; defaults to time.Now
	obsDir       string
	obs          *obsArchive

	tierBuilder  func(ctx context.Context, ref string) (model.LLM, error)
	listedModels func() []string
	tierMu       sync.Mutex
	tierModels   map[string]model.LLM // lazy cache keyed by resolved model ref
	edgeCache    sync.Map             // deterministic cache of edge-compressed tool outputs (TIER-07)

	mu                sync.RWMutex
	llm               model.LLM
	agentModels       map[string]model.LLM // pinned agents; others use llm
	runner            *runner.Runner
	rootAgent         agent.Agent        // the runner's agent tree, for Aside
	compactionCfg     *compaction.Config // the runner's, for Aside
	active            string
	extraInstructions string
	// personality is the root agent's in attended runs, after every other
	// instruction ("": none).
	personality string
	streaming   bool
}

// warmCacheWindow is the standard provider prompt-cache TTL (Anthropic /
// OpenAI). While a session's last model call is within this window, the
// prune horizon stays frozen so the cached prefix remains byte-for-byte
// identical and new turns are strictly append-only.
const warmCacheWindow = 5 * time.Minute

type sessionCacheState struct {
	lastCall  time.Time
	pruneCut  int
	switchCut int
	lastModel string
}

func (e *Engine) nowTime() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// pruneHorizonFor returns the cache-safe pruning horizon (cut), the prefix
// boundary that crossed a cross-model switch (switchCut), and whether this
// call itself crossed a model switch.
//
// On warm turns with the same modelKey (lastCall within warmCacheWindow), both
// cut and switchCut stay frozen so contents[:cut] stays byte-for-byte stable
// and contents[cut:] stays strictly append-only. On a cross-model switch
// (lastModel != "" && lastModel != modelKey), the destination model's prefix
// cache is guaranteed cold so both cut and switchCut advance immediately to n.
// Once idle for at least warmCacheWindow on the same model, cut advances to n
// while preserving switchCut.
func (e *Engine) pruneHorizonFor(sessionID, modelKey string, n int) (cut, switchCut int, modelSwitch bool) {
	now := e.nowTime()
	e.cacheStateMu.Lock()
	defer e.cacheStateMu.Unlock()
	if e.cacheState == nil {
		e.cacheState = map[string]sessionCacheState{}
	}
	st := e.cacheState[sessionID]
	if n < st.pruneCut {
		st = sessionCacheState{}
	}
	switch {
	case st.lastCall.IsZero():
		st.pruneCut = 0
		st.switchCut = 0
	case modelKey != "" && st.lastModel != "" && st.lastModel != modelKey:
		st.pruneCut = n
		st.switchCut = n
		modelSwitch = true
	case now.Sub(st.lastCall) >= warmCacheWindow:
		st.pruneCut = n
	}
	st.lastCall = now
	if modelKey != "" {
		st.lastModel = modelKey
	}
	e.cacheState[sessionID] = st
	return st.pruneCut, st.switchCut, modelSwitch
}

// pruneCutFor returns the cache-safe pruning horizon for sessionID and whether
// modelKey crossed a cross-model switch boundary.
func (e *Engine) pruneCutFor(sessionID, modelKey string, n int) (cut int, modelSwitch bool) {
	cut, _, modelSwitch = e.pruneHorizonFor(sessionID, modelKey, n)
	return cut, modelSwitch
}

func (e *Engine) forgetCacheState(sessionID string) {
	e.cacheStateMu.Lock()
	delete(e.cacheState, sessionID)
	e.cacheStateMu.Unlock()
}

// EventHandler receives events (text tokens, function calls, function responses) from the runner.
type EventHandler func(ev *session.Event) error

// NewEngine creates and wires the ADK runtime engine, registering itself as
// the sub-agent invoker for the invoke_agent tool.
func NewEngine(
	ctx context.Context,
	cfg *config.Config,
	agentReg *agents.Registry,
	skillProv *skills.Provider,
	toolReg *tools.Registry,
	llm model.LLM,
	opts ...Option,
) (*Engine, error) {
	// The models' records read the settings' prices and what was learned
	// of them, kept in Blitz's home (spec_056 CA-11, CA-14).
	setPricing(cfg.Pricing)
	if learnedStore() == nil {
		SetLearnedStore(modelfacts.Open(modelfacts.Path(config.Dir())))
	}
	e := &Engine{
		agency:    cfg.Blitz.AgencyLevel,
		cfg:       cfg,
		agentReg:  agentReg,
		skillProv: skillProv,
		toolReg:   toolReg,
		usage:     NewUsageTracker(cfg.Pricing),
		sessions:  session.InMemoryService(),
		artifacts: artifact.InMemoryService(),
		memories:  memory.InMemoryService(),
		media:     &mediaSource{store: toolReg.Images()},
		active:    cfg.Blitz.DefaultAgent,
		settings:  map[string]config.ModelSettings{},
		tasks:     newTaskManager(),
		now:       time.Now,
	}
	if cfg.Enterprise.URL != "" {
		e.usage.SetCatalogPrices(catalogPrices(cfg))
	}
	// Sorted, so that when "gpt-5" and "openai/gpt-5" are both written the
	// bare name wins every time.
	for _, key := range slices.Sorted(maps.Keys(cfg.ModelSettings)) {
		name := settingsName(key)
		if _, bare := cfg.ModelSettings[name]; bare && key != name {
			continue
		}
		if s := cfg.ModelSettings[key]; !s.IsZero() {
			e.settings[name] = s
		}
	}
	for _, o := range opts {
		o(e)
	}
	e.obs = newObsArchive(e.obsDir)

	e.llm = withImages(llm, e.media)
	e.mu.Lock()
	err := e.rebuildLocked()
	e.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize ADK runner: %w", err)
	}

	toolReg.Hooks().SetSubagentInvoker(e.InvokeSubagent)
	toolReg.Hooks().SetTaskRunner(e)
	toolReg.Hooks().SetReviewer(e.review)
	toolReg.SetObservationRecaller(e.RecallObservation)
	if s := toolReg.ScriptHooks(); s != nil { // http and prompt hooks, and their messages
		s.Judge = e.judgeHook
		s.Notify = func(ctx context.Context, msg string) {
			if n := e.noticeTo(ctx); n != nil {
				n(msg)
			}
		}
	}
	return e, nil
}

const (
	maxReasoningRecoveries  = 2
	reasoningRecoveryPrompt = "Your previous response contained only internal reasoning and no visible reply or tool call. Please provide your final answer to the user now, or call a tool if more work is needed."
)

// RecallObservation returns a paged Unicode slice of an archived tool
// observation belonging to sessionID, falling back read-only to the owning
// parent session chain (tools.OwnerSession / runState parents) for sub-agents.
func (e *Engine) RecallObservation(ctx context.Context, sessionID, observationID string, offset, limit int) (tools.RecallObservationOutput, error) {
	if e.obs == nil {
		return tools.RecallObservationOutput{}, errors.New("observation archive is not initialized")
	}
	out, err := e.obs.Recall(sessionID, observationID, offset, limit)
	if err == nil {
		return out, nil
	}
	seen := map[string]bool{sessionID: true}
	tryFallback := func(candidate string) (tools.RecallObservationOutput, bool) {
		if candidate == "" || seen[candidate] {
			return tools.RecallObservationOutput{}, false
		}
		seen[candidate] = true
		if res, rerr := e.obs.Recall(candidate, observationID, offset, limit); rerr == nil {
			return res, true
		}
		return tools.RecallObservationOutput{}, false
	}
	if owner := tools.OwnerSession(ctx); owner != "" {
		if res, ok := tryFallback(owner); ok {
			return res, nil
		}
	}
	for st := stateFrom(ctx); st != nil; st = st.parent {
		if res, ok := tryFallback(st.adkSessionID); ok {
			return res, nil
		}
		if res, ok := tryFallback(st.sessionID); ok {
			return res, nil
		}
	}
	return tools.RecallObservationOutput{}, err
}

// Execute runs a prompt within a session and streams ADK events to the handler.
func (e *Engine) Execute(ctx context.Context, sessionID, prompt string, handler EventHandler, opts ...ExecOption) (err error) {
	if sessionID == "" {
		sessionID = "default"
	}
	st := &runState{sessionID: sessionID, goal: prompt}
	for _, o := range opts {
		o(st)
	}
	st.resolvedTiers = e.resolvedTiers(st)
	ctx = context.WithValue(ctx, runStateKey{}, st)
	ctx = audit.WithSession(ctx, sessionID)
	r, agentName, modelName, activeTier, err := e.runnerFor(ctx, st, tools.Attended(ctx))
	if err != nil {
		return err
	}
	// Tag the resolved tier (or clear any inherited tier when untiered or
	// pinned) so cache keys, dynamic effort, and telemetry stay aligned
	// (Implements: TIER-03, TIER-09, TIER-11).
	ctx = setActiveTier(ctx, activeTier)
	defer func() { e.recordTaskOutcome(ctx, st, agentName, activeTier, err) }()
	// MCP servers without an agents list are the turn's own agent's.
	ctx = tools.WithPrimaryAgent(ctx, agentName)
	ctx = withSettingsLookup(ctx, e.lookupSettings)
	ctx = WithProviderToolPolicy(ctx, e.providerToolPolicy())
	if n := e.cfg.Tools.MaxParallel; n > 0 {
		ctx = platform.WithTaskRunner(ctx, boundedRunner(n))
	}
	rc := agent.RunConfig{}
	if e.streaming {
		rc.StreamingMode = agent.StreamingModeSSE
	}

	turnAttrs := []attribute.KeyValue{
		attribute.String("agent", agentName),
		attribute.String("model", modelName),
		attribute.Int("prompt.chars", len(prompt)),
		attribute.Int("attachments", len(st.attachments)),
		attribute.Int("max_turns", st.maxTurns),
		attribute.Bool("plan_only", st.planOnly),
	}
	if activeTier != "" {
		turnAttrs = append(turnAttrs, attribute.String("tier", activeTier))
	}
	ctx, span, index := e.startTurn(ctx, sessionID, turnAttrs...)
	defer e.recordTurn(ctx, sessionID, span, index)
	adkID := cmp.Or(st.adkSessionID, sessionID)
	if owner := cmp.Or(st.ownerSession, func() string {
		if st.adkSessionID != "" {
			return sessionID
		}
		return ""
	}()); owner != "" && tools.OwnerSession(ctx) == "" {
		ctx = tools.WithOwnerSession(ctx, owner)
	}
	if p, ok := e.sessions.(pinner); ok {
		defer p.Pin(adkID)() // its events go to the session the runner loaded
	}
	before := e.Usage(sessionID)
	answered := false
	hasThought := false
	hasVisible := false
	seen := func(ev *session.Event) error {
		if ev != nil && ev.Author != "user" && ev.Content != nil {
			answered = true
			if !ev.Partial && ev.Content.Role != genai.RoleUser {
				thought, visible, isModel := false, false, false
				for _, p := range ev.Content.Parts {
					if p == nil || p.FunctionResponse != nil {
						continue
					}
					isModel = true
					if p.Thought || len(p.ThoughtSignature) > 0 {
						thought = true
					}
					if (!p.Thought && strings.TrimSpace(p.Text) != "") || p.FunctionCall != nil || p.InlineData != nil || p.FileData != nil {
						visible = true
					}
				}
				if isModel {
					hasThought, hasVisible = thought, visible
				}
			}
		}
		if handler == nil {
			return nil
		}
		return handler(ev)
	}
	compactionsBefore := 0
	if e.onCompact != nil && st.adkSessionID == "" {
		compactionsBefore = e.compactionCount(ctx, adkID)
	}
	err = drain(r.Run(ctx, "user", adkID, userContent(prompt, st.attachments), rc), seen)
	if e.onCompact != nil && st.adkSessionID == "" && e.compactionCount(ctx, adkID) > compactionsBefore {
		// ADK automatic compaction appended a summary event during this turn (Implements: MEM-01).
		e.onCompact(sessionID, "auto")
	}
	if errors.Is(err, api.ErrContextLength) && !answered && ctx.Err() == nil {
		// Longer than the model reads: summarised to fit, without asking
		// (the owner's decision), and the same model tried once more
		// (spec_056 CA-111). The turn's prompt is in the session already.
		if _, cerr := e.Compact(ctx, adkID, "", 1); cerr == nil {
			if notice := e.noticeTo(ctx); notice != nil {
				notice(i18n.T("model.context_summarised", "model", modelName))
			}
			hasThought, hasVisible = false, false
			err = drain(r.Run(withCompactedRetry(ctx), "user", adkID, nil, rc), seen)
		}
	}
	for recoveries := 0; err == nil && ctx.Err() == nil && hasThought && !hasVisible && recoveries < maxReasoningRecoveries; recoveries++ {
		hasThought, hasVisible = false, false
		err = drain(r.Run(ctx, "user", adkID, userContent(reasoningRecoveryPrompt, nil), rc), seen)
	}
	after := e.usage.Session(sessionID)
	span.SetAttributes(
		attribute.Int64("model_calls", int64(after.Calls-before.Calls)),
		attribute.Int64("tokens.input", after.Input-before.Input),
		attribute.Int64("tokens.output", after.Output-before.Output),
	)
	if after.Priced {
		span.SetAttributes(attribute.Float64("cost_usd", after.CostUSD-before.CostUSD))
	}
	observability.End(span, err)
	if err != nil && ctx.Err() == nil {
		slog.ErrorContext(ctx, "turn failed", "session", sessionID, "error", err)
	}
	return err
}

// pinner is a session service that keeps only some sessions in memory
// (session.PersistentService): a session a turn runs in must stay.
type pinner interface {
	Pin(id string) (unpin func())
}

// runnerFor returns the runner for a run and the root agent, model, and active
// tier it uses: the engine's own, or, when the run names an agent, a model, or
// a subtask tier override (Implements: TIER-11), one built for it alone
// (st.models then names each agent's model for pricing). An unattended run
// (attended false) never gets the personality (spec_064_personality PER-02),
// so it gets a tree of its own when there's one.
func (e *Engine) runnerFor(ctx context.Context, st *runState, attended bool) (*runner.Runner, string, string, string, error) {
	e.mu.RLock()
	active := cmp.Or(st.agent, e.active)
	_, activePinned := e.agentModels[active]
	var rootTier string
	var tierLLMs map[string]model.LLM
	resolved := st.resolvedTiers
	tierEnabled := resolved.IsEnabled() && st.model == nil
	var needed map[string]bool
	if tierEnabled {
		needed = map[string]bool{}
		if !activePinned {
			if overrideTier := strings.ToLower(strings.TrimSpace(st.tierOverride)); tiers.ValidTier(overrideTier) {
				rootTier = overrideTier
			} else if rootSpec, ok := e.agentReg.Get(active); ok {
				if specTier := strings.ToLower(strings.TrimSpace(rootSpec.Tier)); tiers.ValidTier(specTier) {
					rootTier = specTier
				}
			}
			if rootTier != "" {
				needed[rootTier] = true
			}
		}
		for _, spec := range e.agentReg.List() {
			if spec.Name == active {
				continue
			}
			if _, pinned := e.agentModels[spec.Name]; !pinned {
				if specTier := strings.ToLower(strings.TrimSpace(spec.Tier)); tiers.ValidTier(specTier) {
					needed[specTier] = true
				}
			}
		}
	}
	e.mu.RUnlock()

	if len(needed) > 0 {
		tierLLMs = make(map[string]model.LLM, len(needed))
		for _, tier := range []string{tiers.Lightweight, tiers.Mid, tiers.Frontier} {
			if !needed[tier] {
				continue
			}
			if m, rerr := e.resolveTierLLM(ctx, resolved, tier); rerr == nil && m != nil {
				tierLLMs[tier] = withImages(m, e.media)
			} else if rerr != nil {
				slog.WarnContext(ctx, "tier model unavailable; falling back to active model",
					"tier", tier, "error", rerr)
			}
		}
	}

	e.mu.RLock()
	defer e.mu.RUnlock()
	if !tierEnabled && st.agent == "" && st.model == nil && st.conversationModel == nil && (attended || e.personality == "") {
		if e.runner == nil {
			return nil, "", "", "", fmt.Errorf("runner is not initialized")
		}
		return e.runner, e.active, e.modelForLocked(e.active).Name(), "", nil
	}
	active = cmp.Or(st.agent, e.active)
	rm := e.runModelOf(st)
	if tierEnabled {
		rm.tierLLMs = tierLLMs
		rm.rootTier = rootTier
		rm.tierEnabled = true
	}
	t, err := e.buildTreeLocked(active, rm, attended)
	if err != nil {
		return nil, "", "", "", err
	}
	st.models = make(map[string]string, len(t.models))
	st.modelKeys = make(map[string]string, len(t.models))
	for name, m := range t.models {
		st.models[name] = m.Name()
		st.modelKeys[name] = modelKeyOf(m, e.cfg)
	}
	st.agentTiers = t.tiers
	if len(t.escalators) > 0 {
		escalators := t.escalators
		st.promoteModel = func(promoted model.LLM) {
			if promoted == nil {
				return
			}
			wrapped := withImages(promoted, e.media)
			for _, esc := range escalators {
				esc.promote(wrapped)
			}
			st.promotedToFrontier.Store(true)
		}
		st.activeModel = func(agentName string) string {
			if esc, ok := escalators[agentName]; ok {
				return modelKeyOf(esc, e.cfg)
			}
			return ""
		}
		st.promotedModel = func(agentName string) (string, bool) {
			if esc, ok := escalators[agentName]; ok {
				if cur, promoted := esc.current(); promoted {
					return cur.Name(), true
				}
			}
			return "", false
		}
	}
	return t.runner, active, t.models[active].Name(), t.tiers[active], nil
}

// boundedRunner runs the tool calls of one model response with at most
// limit in flight. The limit is per batch, not global: a tool that runs a
// sub-agent holds a slot while the sub-agent's own batch runs, and a shared
// pool could deadlock with every slot held by a waiting parent. Every task
// runs exactly once, as the ADK requires; after cancellation queued tasks
// still start and fail fast on their cancelled context.
func boundedRunner(limit int) platform.TaskRunner {
	return func(ctx context.Context, tasks []func(context.Context)) {
		sem := make(chan struct{}, limit)
		var wg sync.WaitGroup
		for _, task := range tasks {
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				task(ctx)
			})
		}
		wg.Wait()
	}
}

// startTurn starts the span for one turn. Each turn is its own trace (a
// session can last days and resume in another process, so it can't be one
// long-lived span); turns of a session share gen_ai.conversation.id and each
// links to the previous turn, so a session reads as a chain.
func (e *Engine) startTurn(ctx context.Context, sessionID string, attrs ...attribute.KeyValue) (context.Context, trace.Span, int) {
	index := 1
	opts := []trace.SpanStartOption{trace.WithNewRoot()}
	if e.turns != nil {
		tp, last := e.turns.LastTurn(sessionID)
		index = last + 1
		if prev, ok := observability.ParseTraceparent(tp); ok {
			opts = append(opts, trace.WithLinks(trace.Link{
				SpanContext: prev,
				Attributes:  []attribute.KeyValue{attribute.String("link.type", "previous_turn"), attribute.Int("turn.index", last)},
			}))
		}
	}
	attrs = append(attrs, observability.ConversationID.String(sessionID), attribute.Int("turn.index", index))
	opts = append(opts, trace.WithAttributes(attrs...))
	ctx, span := observability.StartWith(ctx, "turn", opts...)
	return ctx, span, index
}

// recordTurn saves the turn as the session's latest. With telemetry off the
// span has no trace context and nothing is written.
func (e *Engine) recordTurn(ctx context.Context, sessionID string, span trace.Span, index int) {
	if e.turns == nil {
		return
	}
	if tp := observability.Traceparent(span); tp != "" {
		if err := e.turns.SetLastTurn(sessionID, tp, index); err != nil {
			slog.WarnContext(ctx, "could not save turn trace link", "session", sessionID, "error", err)
		}
	}
}

// drain runs a turn's events through handler. A turn whose last model
// reply stopped at the output limit ends with ErrOutputLimit: the reply,
// or the tool call it was writing, was cut off, and without a word the
// turn would seem to have done nothing.
func drain(events func(yield func(*session.Event, error) bool), handler EventHandler) error {
	var ended error // why the last model reply ended badly (spec_056 CA-31)
	for ev, err := range events {
		if err != nil {
			if errors.Is(err, api.ErrMaxTurns) {
				return err
			}
			return fmt.Errorf("agent execution error: %w", err)
		}
		if ev != nil && !ev.Partial && ev.Author != "user" {
			// The last model reply decides: a tool's result after a cut-off
			// one (the call was whole) clears it.
			ended = finishError(&ev.LLMResponse)
		}
		if handler != nil && ev != nil {
			if hErr := handler(ev); hErr != nil {
				return hErr
			}
		}
	}
	return ended
}

// InvokeSubagent runs a single registered agent on prompt in a fresh, isolated
// session and returns the text it produced. Nesting is limited to
// MaxSubagentDepth to stop agents delegating to each other indefinitely.
// Usage and turn limits of the calling run still apply.
func (e *Engine) InvokeSubagent(ctx context.Context, agentName, prompt string) (_ string, err error) {
	depth, _ := ctx.Value(subagentDepthKey{}).(int)
	if depth >= MaxSubagentDepth {
		return "", fmt.Errorf("%w (%d): an agent this deep can't delegate; do the work itself, or have a shallower agent hand it out", ErrSubagentDepth, MaxSubagentDepth)
	}
	spec, ok := e.agentReg.Get(agentName)
	if !ok {
		return "", &api.UnknownAgentError{Name: agentName}
	}

	llm, activeTier := e.modelForAgent(ctx, spec, tools.InvokeTier(ctx))
	resolved := e.resolvedTiers(stateFrom(ctx))
	var esc *escalatingModel
	if resolved.IsEnabled() && isLowerTier(activeTier) && llm != nil {
		esc = &escalatingModel{primary: llm}
		llm = esc
	}

	e.mu.RLock()
	reg := e.toolReg
	if r, ok := ctx.Value(isolatedToolsKey{}).(*tools.Registry); ok { // a task in its own worktree
		reg = r
	}
	sub, err := e.newLLMAgentWith(reg, spec, llm, e.subInstruction(spec), nil, e.toolReg.MCP().ToolsetsFor(agentName, false))
	e.mu.RUnlock()
	if err != nil {
		return "", fmt.Errorf("failed to build sub-agent %s: %w", agentName, err)
	}

	r, err := runner.NewInMemory(appName+"-subagent", sub)
	if err != nil {
		return "", fmt.Errorf("failed to create sub-agent runner: %w", err)
	}

	subCtx := WithProviderToolPolicy(withSettingsLookup(context.WithValue(ctx, subagentDepthKey{}, depth+1), e.lookupSettings), e.providerToolPolicy())
	subCtx = e.agentRun(subCtx, spec)
	sessionID := fmt.Sprintf("subagent-%s-%d", agentName, e.subagentSeq.Add(1))
	subState := stateFrom(subCtx)
	if subState != nil {
		subState.goal = prompt
		subState.adkSessionID = sessionID
		subState.resolvedTiers = e.resolvedTiers(subState)
		if llm != nil {
			subState.activeModel = func(string) string { return modelKeyOf(llm, e.cfg) }
		}
		if esc != nil {
			subState.promoteModel = func(promoted model.LLM) {
				if promoted == nil {
					return
				}
				esc.promote(withImages(promoted, e.media))
				subState.promotedToFrontier.Store(true)
			}
			subState.promotedModel = func(name string) (string, bool) {
				if name != "" && name != agentName {
					return "", false
				}
				if cur, promoted := esc.current(); promoted {
					return cur.Name(), true
				}
				return "", false
			}
		}
	}
	subCtx = setActiveTier(subCtx, activeTier)
	// A sub-agent is never the primary one: only servers naming it are its.
	subCtx = tools.WithPrimaryAgent(subCtx, "")
	// Its shells and tasks count for the session that started it; derive a
	// stable prompt_cache_key from <parentSessionID>:<agentName>:<modelID> so
	// repeated invocations reuse cached system instructions and tool schemas
	// (Implements: TIER-09).
	parentSession := cmp.Or(e.sessionOf(ctx), tools.OwnerSession(ctx))
	subCtx = tools.WithOwnerSession(subCtx, e.sessionOf(ctx))
	subCtx = withSubagentCacheIdentity(subCtx, parentSession, agentName)
	observe, _ := ctx.Value(subagentEventKey{}).(func(*session.Event))
	hooks := e.toolReg.ScriptHooks()
	hooks.Async(ctx, "subagent_start", agentName, tools.HookEvent{SessionID: e.sessionOf(ctx), Subagent: agentName, Prompt: prompt})
	var lastReply string
	defer func() {
		e.recordTaskOutcome(subCtx, subState, agentName, activeTier, err)
		e.scoped.forget(sessionID) // its session ends here: what it was handed goes with it
		e.forgetCacheState(sessionID)
		e.usage.Forget(sessionID)
		if e.obs != nil {
			e.obs.Forget(sessionID)
		}
		ev := tools.HookEvent{SessionID: e.sessionOf(ctx), Subagent: agentName, Output: lastReply}
		if err != nil {
			ev.Error = err.Error()
		}
		hooks.Async(ctx, "subagent_stop", agentName, ev)
	}()
	err = drain(r.Run(subCtx, "user", sessionID, genai.NewContentFromText(prompt, genai.RoleUser), agent.RunConfig{}),
		func(ev *session.Event) error {
			if observe != nil {
				observe(ev)
			}
			if ev.Author != agentName || ev.Partial || ev.Content == nil {
				return nil
			}
			var turnText strings.Builder
			for _, part := range ev.Content.Parts {
				if part.Text != "" && !part.Thought {
					turnText.WriteString(part.Text)
				}
			}
			if s := turnText.String(); s != "" {
				lastReply = s // keep only the latest non-empty model reply (Implements: ENG-70c, AG-31b)
			}
			return nil
		})
	if err == nil {
		subState := stateFrom(subCtx)
		resolved := e.resolvedTiers(subState)
		if resolved.IsEnabled() && resolved.VerifyDiffEnabled() && activeTier == tiers.Mid && subState != nil && subState.wroteFiles.Load() && !subState.promotedToFrontier.Load() {
			if review := e.verifyDiff(subCtx, resolved, agentName, prompt, lastReply, subState.touchedFileList()); review != "" {
				lastReply = strings.TrimRight(lastReply, "\n") + "\n\n### Frontier Review\n" + review
			}
		}
	}
	return distillSubagentReply(lastReply, e.sessionOf(ctx)), err
}

// maxSubagentReplyChars caps the final text a sub-agent returns to its caller
// (ENG-70c, AG-31b).
const maxSubagentReplyChars = 8000

// distillSubagentReply caps a sub-agent's final reply at maxSubagentReplyChars,
// keeping the head and tail when longer (Implements: ENG-70c, AG-31b).
func distillSubagentReply(s, sessionID string) string {
	if len(s) <= maxSubagentReplyChars {
		return s
	}
	half := maxSubagentReplyChars / 2
	head, tail := textutil.HeadTail(s, half, half)
	logName := "<session>.subagents.jsonl"
	if sessionID != "" {
		logName = sessionID + ".subagents.jsonl"
	}
	return fmt.Sprintf("%s\n\n... [sub-agent reply truncated (%d chars omitted; full events in %s)] ...\n\n%s",
		head, len(s)-len(head)-len(tail), logName, tail)
}

// taskOutcomeLabel classifies a finished turn or sub-agent error into a
// canonical outcome tag for cost-per-finished-task telemetry (Implements: TIER-13).
func taskOutcomeLabel(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, api.ErrMaxTurns) || errors.Is(err, ErrSubagentDepth) || api.IsLimit(err):
		return "limit"
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return "canceled"
	default:
		return "error"
	}
}

// recordTaskOutcome exports end-to-end cost, model calls, failures, escalation,
// and outcome for a finished Execute turn or InvokeSubagent run to OTel
// histograms and the audit log (Implements: TIER-13). Runs with zero model
// calls are skipped so pre-call setup errors do not skew averages.
func (e *Engine) recordTaskOutcome(ctx context.Context, st *runState, agentName, tier string, err error) {
	if st == nil {
		return
	}
	calls := st.modelCalls.Load()
	if calls == 0 {
		return
	}
	outcome := taskOutcomeLabel(err)
	costUSD := float64(st.costMicroUSD.Load()) / 1e6
	failures := st.taskToolFailures.Load()
	escalated := st.escalated()
	tierLabel := cmp.Or(tier, "default")
	observability.RecordTaskOutcome(ctx, agentName, tierLabel, escalated, outcome, costUSD, calls)
	if e.toolReg != nil {
		e.toolReg.Hooks().Audit().LogContext(ctx, audit.Entry{
			Kind:     audit.KindTaskOutcome,
			Agent:    agentName,
			Decision: outcome,
			Args: map[string]any{
				"tier":          tierLabel,
				"escalated":     escalated,
				"cost_usd":      costUSD,
				"calls":         calls,
				"failures":      failures,
				"input_tokens":  st.inputTokens.Load(),
				"output_tokens": st.outputTokens.Load(),
			},
		})
	}
}
