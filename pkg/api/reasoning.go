// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package api

import "time"

// The kinds of node in a turn's reasoning graph (spec_066_reasoning).
const (
	// NodeTurn is the turn: its prompt, and its totals.
	NodeTurn = "turn"
	// NodeCall is one model call: who answered, its tokens and cost.
	NodeCall = "call"
	// NodeThought is a step of the model's reasoning, as it shared it.
	NodeThought = "thought"
	// NodeTool is a tool the model called, with its result.
	NodeTool = "tool"
	// NodeSkill is a skill application: activation, prompt mention/command,
	// reference read, or script execution.
	NodeSkill = "skill"
	// NodeAgent is a sub-agent the model asked (invoke_agent): its own
	// calls are its children.
	NodeAgent = "agent"
	// NodeText is the model's words: its answer, or what it said between
	// tools.
	NodeText = "text"
)

// How a skill was applied on a NodeSkill node.
const (
	SkillActionActivate  = "activate"
	SkillActionMention   = "mention"
	SkillActionCommand   = "command"
	SkillActionReference = "reference"
	SkillActionScript    = "script"
)

// A reasoning node's status.
const (
	NodeOK      = "ok"
	NodeFailed  = "failed"
	NodeRunning = "running"
)

// ReasoningOptions selects which turn(s) Backend.Reasoning builds.
// When Global is true, all turns are drawn in one graph and Turn is ignored;
// otherwise Turn is a 0-based turn index (negative or past the end: the last).
type ReasoningOptions struct {
	Turn   int
	Global bool
}

// ReasoningNode is one node of a turn's reasoning graph. Parent is the ID
// of the node it hangs from ("" for the turn).
type ReasoningNode struct {
	ID, Parent string
	Kind       string
	// TurnIndex is the 0-based turn index this node belongs to.
	TurnIndex int
	// Title is its short label; Text its whole text (a step of the
	// reasoning, an answer, the prompt), cut at MaxReasoningText.
	Title, Text string
	// Author is the agent whose call it is (a sub-agent's name inside one).
	Author string
	// Provider and Model answered a call.
	Provider, Model string
	// Tool, Args and Result are a tool's call and what it returned.
	Tool         string
	Args, Result map[string]any
	Status       string
	Start        time.Time
	Duration     time.Duration
	// Usage is a call's tokens and estimated cost, or a turn's or a
	// sub-agent's total.
	Usage *Usage
	// Hidden marks a call that reasoned (Usage.Reasoning) without sharing
	// its reasoning: the provider keeps it to itself.
	Hidden bool

	// Skill metadata populated on NodeSkill nodes.
	SkillName        string
	SkillType        int // declared skill type: 1 (SKILL.md), 2 (+references), 3 (+scripts)
	SkillAppliedType int // realized depth used: 1 (instructions), 2 (reference), 3 (script)
	SkillAction      string
	SkillMeta        bool
	RefsAvailable    int
	RefsRead         int
	ScriptsAvailable int
	ScriptsRun       int

	// Model-routing metadata populated on NodeCall and NodeAgent nodes.
	Tier        string
	Effort      string
	Escalated   bool
	RoutingNote string
}

// ReasoningTurn sums up one turn of a session, for the turn picker.
type ReasoningTurn struct {
	Index  int
	Prompt string
	Start  time.Time
	Calls  int
	// Thoughts counts the steps of reasoning the model shared.
	Thoughts int
	Usage    Usage
	// Skills is the count of distinct skills applied in this turn.
	Skills int
	// SkillNames lists the distinct skills applied in this turn.
	SkillNames []string
	// Tiers lists the distinct model-routing tiers used in this turn.
	Tiers []string
}

// ReasoningSkillSummary rolls up one skill's application and downstream
// call-stack outcomes across the active reasoning scope.
type ReasoningSkillSummary struct {
	Name             string
	SkillType        int
	AppliedType      int
	Meta             bool
	Activations      int
	Mentions         int
	Commands         int
	RefsAvailable    int
	RefsRead         int
	ScriptsAvailable int
	ScriptsRun       int
	Failures         int
	Agents           []string
	Turns            []int
	CallsAfter       int
	FailuresAfter    int
	CostAfterUSD     float64
}

// TierUsage holds aggregated model usage for one routing tier.
type TierUsage struct {
	Tier  string
	Usage Usage
}

// ReasoningRoutingSummary summarizes model-tier routing, escalations,
// fallbacks, and dynamic effort calls across the active reasoning scope.
type ReasoningRoutingSummary struct {
	ByTier             []TierUsage
	Escalations        int
	Fallbacks          int
	DynamicEffortCalls int
}

// Reasoning is a session's turns and the graph of one (or all) of them.
type Reasoning struct {
	Turns []ReasoningTurn
	// Turn is the index of the turn Nodes draw (-1 when Global or empty).
	Turn int
	// Global reports whether Nodes spans all turns of the session.
	Global bool
	Nodes  []ReasoningNode
	// Cut says the graph had more nodes than the node limit: the rest
	// aren't drawn.
	Cut bool
	// Skills summarizes skill application and downstream outcomes for the
	// active scope.
	Skills []ReasoningSkillSummary
	// Routing summarizes tier usage, escalations, fallbacks, and dynamic
	// effort calls for the active scope.
	Routing ReasoningRoutingSummary
}

// MaxReasoningText bounds each node's text, MaxReasoningNodes a single turn's
// graph, and MaxReasoningGlobalNodes a multi-turn global graph.
const (
	MaxReasoningText        = 16 << 10
	MaxReasoningNodes       = 1500
	MaxReasoningGlobalNodes = 4000
)
