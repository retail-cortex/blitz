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

package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/config/configtest"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
)

func TestPlanModeRefusesChangesButAllowsReading(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{},
		toolCall("create_file", map[string]any{"path": "new.txt", "content": "x"}),
		toolCall("read_file", map[string]any{"path": "notes.txt"}),
		textContent("1. Do the thing"))
	os.WriteFile(filepath.Join(f.cfg.Tools.WorkspaceDir, "notes.txt"), []byte("existing notes"), 0o600)

	got, err := functionResponses(t, f.eng, "s", PlanPrompt("add a file"), WithPlanOnly())
	require.NoError(t, err)
	e, _ := got["create_file"]["error"].(string)
	require.Contains(t, e, "plan mode", "create_file not refused: %v", got["create_file"])
	_, err = os.Stat(filepath.Join(f.cfg.Tools.WorkspaceDir, "new.txt"))
	require.Error(t, err, "file created in plan mode")
	c, _ := got["read_file"]["content"].(string)
	require.Contains(t, c, "existing notes", "read_file blocked in plan mode: %v", got["read_file"])
}

func TestPlanModeCoversSubagents(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{},
		toolCall("invoke_agent", map[string]any{"agent_name": "qa", "prompt": "write a test"}),
		toolCall("create_file", map[string]any{"path": "sub.txt", "content": "x"}), // the sub-agent tries to write
		textContent("sub-agent done"),
		textContent("plan ready"))
	_, err := functionResponses(t, f.eng, "s", PlanPrompt("tests"), WithPlanOnly())
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(f.cfg.Tools.WorkspaceDir, "sub.txt"))
	require.Error(t, err, "sub-agent wrote a file in plan mode")
	// The sub-agent really ran and was refused (not skipped): its second
	// model call carries the refusal of its create_file.
	refused := false
	for _, req := range f.llm.Requests {
		for _, c := range req.Contents {
			for _, p := range c.Parts {
				if r := p.FunctionResponse; r != nil && r.Name == "create_file" {
					e, _ := r.Response["error"].(string)
					refused = refused || strings.Contains(e, "plan mode")
				}
			}
		}
	}
	require.True(t, refused, "sub-agent's create_file was never attempted and refused")
}

func TestWithoutPlanModeToolsRunNormally(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{cfg: configtest.RunTools},
		toolCall("create_file", map[string]any{"path": "new.txt", "content": "x"}),
		textContent("done"))
	_, err := functionResponses(t, f.eng, "s", "add a file")
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(f.cfg.Tools.WorkspaceDir, "new.txt"))
	require.NoError(t, err, "create_file did not run outside plan mode")
}

// Every primary agent has the workflow tools, whatever its tool list;
// sub-agents don't.
func TestPrimaryAgentsHaveWorkflowTools(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{})
	require.NoError(t, f.eng.SetActiveAgent(context.Background(), "qa"))
	_, err := collect(t, f.eng, "s", "hi")
	require.NoError(t, err)
	var names []string
	for _, tl := range f.llm.Requests[0].Config.Tools {
		for _, d := range tl.FunctionDeclarations {
			names = append(names, d.Name)
		}
	}
	for _, want := range []string{"todo", "exit_plan_mode", "enter_plan_mode", "read_file"} {
		t.Run(want, func(t *testing.T) {
			assert.Contains(t, names, want, "qa lacks %s: %v", want, names)
		})
	}
	assert.NotContains(t, names, "apply_patch", "qa got a tool its list doesn't have")
}

// A turn whose agent entered plan mode refuses tools that change things.
func TestPlanGateRefusesWrites(t *testing.T) {
	assert.NotNil(t, planRefusal(&runState{}, true, "create_file", nil), "create_file allowed while planning")
	assert.Nil(t, planRefusal(&runState{}, true, "todo", nil), "todo refused while planning")
	assert.Nil(t, planRefusal(&runState{}, true, "graph_workspace", nil), "graph_workspace refused while planning")
	assert.True(t, PlanAllows("graph_workspace"))
	assert.Nil(t, planRefusal(&runState{}, false, "create_file", nil), "create_file refused outside plan mode")
	// The blitz tool's commands that read or open run while planning; those
	// that change don't (spec_060 DRV-70).
	assert.Nil(t, planRefusal(&runState{}, true, "blitz", map[string]any{"command": "connector list"}))
	assert.Nil(t, planRefusal(&runState{}, true, "blitz", map[string]any{"command": "open file"}))
	assert.Contains(t, planRefusal(&runState{}, true, "blitz", map[string]any{"command": "connector save"})["error"], "blitz connector save is disabled")
}

// Implements: ENG-30a, MCP-23.
func TestPlanAndAllowedToolsFilterRequestDeclarations(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{},
		textContent("normal done"),
		toolCall("create_file", map[string]any{"path": "blocked.txt", "content": "x"}),
		textContent("plan done"),
		toolCall("read_file", map[string]any{"path": "notes.txt"}),
		textContent("allowed done"),
	)
	declaredNames := func(reqIdx int) []string {
		var names []string
		for _, tl := range f.llm.Requests[reqIdx].Config.Tools {
			for _, d := range tl.FunctionDeclarations {
				names = append(names, d.Name)
			}
		}
		return names
	}

	_, err := functionResponses(t, f.eng, "s-normal", "normal turn")
	require.NoError(t, err)
	require.Len(t, f.llm.Requests, 1)
	normalNames := declaredNames(0)

	// Plan-only mode keeps static tool declarations for prompt cache stability,
	// while beforeTool enforces the write refusal.
	planResp, err := functionResponses(t, f.eng, "s-plan", PlanPrompt("plan it"), WithPlanOnly())
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(f.llm.Requests), 3)
	assert.Equal(t, normalNames, declaredNames(1), "plan-only mode must preserve static tool declarations for prompt caching")
	assert.Contains(t, declaredNames(1), "create_file")
	assert.Contains(t, declaredNames(1), "replace_in_file")
	assert.Contains(t, declaredNames(1), "run_shell_command")
	planErr, _ := planResp["create_file"]["error"].(string)
	assert.Contains(t, planErr, "plan mode", "beforeTool must still refuse disallowed tools in plan-only mode")

	// WithAllowedTools keeps static tool declarations for prompt cache stability,
	// while beforeTool refuses tools outside the allowed list.
	allowedResp, err := functionResponses(t, f.eng, "s-allowed", "just grep", WithAllowedTools([]string{"grep"}))
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(f.llm.Requests), 5)
	assert.Equal(t, normalNames, declaredNames(3), "WithAllowedTools must preserve static tool declarations for prompt caching")
	assert.Contains(t, declaredNames(3), "read_file")
	assert.Contains(t, declaredNames(3), "grep")
	allowedErr, _ := allowedResp["read_file"]["error"].(string)
	assert.Contains(t, allowedErr, "isn't among the tools this command allows", "beforeTool must still refuse tools outside WithAllowedTools")
}

// TestPlanCarryOutPrunesAndAllowsRecallObservation verifies Phase 3:
//   - Frontier /plan exploration (read_file, grep) is archived into obsArchive
//     when CarryOutPrompt switches to Mid on the same session.
//   - CarryOutPrompt informs Mid about recall_observation(observation_id).
//   - Mid's warm follow-up turn keeps the pruned prefix byte-for-byte identical.
//   - Mid AND delegated Mid sub-agents (including agents that don't explicitly
//     list recall_observation) have recall_observation available and can recall
//     parent planning observations via tools.OwnerSession fallback.
func TestPlanCarryOutPrunesAndAllowsRecallObservation(t *testing.T) {
	assert.Contains(t, CarryOutPrompt(".blitz/plans/s-1.md"), "recall_observation(observation_id)")

	ws := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(ws, "spec.txt"), []byte("SECRET_PLAN_DETAIL: use atomic swaps everywhere\n"), 0o600))

	frontierLLM := NewMockLLM("gpt-5.4-pro",
		toolCall("read_file", map[string]any{"path": "spec.txt"}),
		toolCall("grep", map[string]any{"query": "SECRET_PLAN_DETAIL"}),
		textContent("Plan: update code to use atomic swaps."),
	)
	var midObsID string
	midLLM := NewMockLLM("gpt-5",
		textContent("Ready to implement step 1."),
		textContent("Completed step 2."),
	)

	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = ws
	cfg.LLM.Provider = "openai"
	cfg.Tiers.Enabled = true

	eng := newEscalationTestEngine(t, cfg, midLLM,
		WithObservationDir(t.TempDir()),
		WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
			if ref == "gpt-5.4-pro" {
				return frontierLLM, nil
			}
			return midLLM, nil
		}),
	)

	// 1. Run /plan on Frontier.
	require.NoError(t, eng.Execute(context.Background(), "s-plan-handoff", PlanPrompt("plan atomic swap"), nil,
		WithPlanOnly(), WithTierOverride(tiers.Frontier)))
	require.Len(t, frontierLLM.Requests, 3)

	// 2. Run CarryOutPrompt on Mid in the same session: model switch advances
	// pruneCut and archives Frontier's read_file + grep payloads into obsArchive.
	require.NoError(t, eng.Execute(context.Background(), "s-plan-handoff", CarryOutPrompt(".blitz/plans/s-plan-handoff-1.md"), nil,
		WithTierOverride(tiers.Mid)))
	require.Len(t, midLLM.Requests, 1)

	midReq1 := midLLM.Requests[0]
	var readResp, grepResp map[string]any
	for _, c := range midReq1.Contents {
		for _, p := range c.Parts {
			if p != nil && p.FunctionResponse != nil {
				switch p.FunctionResponse.Name {
				case "read_file":
					readResp = p.FunctionResponse.Response
				case "grep":
					grepResp = p.FunctionResponse.Response
				}
			}
		}
	}
	require.NotNil(t, readResp)
	assert.Nil(t, readResp["content"], "Frontier read_file content must be masked on switch to Mid")
	midObsID, _ = readResp["observation_id"].(string)
	require.Regexp(t, `^obs_[0-9a-f]{64}$`, midObsID)
	assert.Contains(t, readResp["status"], "recall_observation")

	require.NotNil(t, grepResp)
	assert.Nil(t, grepResp["matches"], "Frontier grep payload must be masked on switch to Mid")
	grepObsID, _ := grepResp["observation_id"].(string)
	require.Regexp(t, `^obs_[0-9a-f]{64}$`, grepObsID)

	// 3. Second warm turn on Mid keeps the switched prefix byte-for-byte identical.
	switchCut := len(midReq1.Contents)
	prefix1, err := json.Marshal(midReq1.Contents[:switchCut])
	require.NoError(t, err)

	require.NoError(t, eng.Execute(context.Background(), "s-plan-handoff", "continue step 2", nil,
		WithTierOverride(tiers.Mid)))
	require.Len(t, midLLM.Requests, 2)
	prefix2, err := json.Marshal(midLLM.Requests[1].Contents[:switchCut])
	require.NoError(t, err)
	assert.Equal(t, string(prefix1), string(prefix2), "Mid warm turn must preserve byte-for-byte switched prefix")

	// 4. Mid recalls the archived planning observation directly.
	recalled, err := eng.RecallObservation(context.Background(), "s-plan-handoff", midObsID, 0, 4000)
	require.NoError(t, err)
	assert.Contains(t, recalled.Text, "SECRET_PLAN_DETAIL: use atomic swaps everywhere")

	// 5. Delegated Mid sub-agent automatically gets recall_observation and can
	// recall the parent planning session's obsID via tools.OwnerSession fallback!
	subLLM := NewMockLLM("gpt-5",
		toolCall("recall_observation", map[string]any{"observation_id": midObsID}),
		textContent("Subagent recalled planning detail."),
	)
	eng2 := newEscalationTestEngine(t, cfg, subLLM,
		WithObservationDir(eng.obsDir),
		WithTierBuilder(func(_ context.Context, _ string) (model.LLM, error) { return subLLM, nil }),
	)
	// Load a minimal Mid-tier sub-agent that does NOT explicitly list
	// recall_observation in its tool list to prove automatic injection when obsArchive is active.
	agentDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(agentDir, "mini-mid.md"), []byte("---\nname: mini-mid\ndescription: minimal helper\ntier: mid\ntools:\n  - read_file\n---\nYou are a minimal mid-tier helper.\n"), 0o600))
	require.NoError(t, eng2.agentReg.LoadExternalAgents(agentDir))
	parentState := &runState{sessionID: "s-plan-handoff"}
	parentCtx := context.WithValue(context.Background(), runStateKey{}, parentState)
	subOut, err := eng2.InvokeSubagent(parentCtx, "mini-mid", "recall "+midObsID)
	require.NoError(t, err)
	assert.Equal(t, "Subagent recalled planning detail.", subOut)

	// Confirm mini-mid declared recall_observation and received the parent's archived text!
	require.GreaterOrEqual(t, len(subLLM.Requests), 2)
	var declared []string
	for _, tl := range subLLM.Requests[0].Config.Tools {
		for _, d := range tl.FunctionDeclarations {
			declared = append(declared, d.Name)
		}
	}
	assert.Contains(t, declared, "recall_observation", "Mid sub-agent must automatically receive recall_observation when obsArchive is active")

	var subRecallResp map[string]any
	for _, c := range subLLM.Requests[1].Contents {
		for _, p := range c.Parts {
			if p != nil && p.FunctionResponse != nil && p.FunctionResponse.Name == "recall_observation" {
				subRecallResp = p.FunctionResponse.Response
			}
		}
	}
	require.NotNil(t, subRecallResp)
	assert.Empty(t, subRecallResp["error"])
	assert.Contains(t, subRecallResp["text"], "SECRET_PLAN_DETAIL: use atomic swaps everywhere")

	// Also verify Engine.RecallObservation directly with tools.WithOwnerSession.
	ownerCtx := tools.WithOwnerSession(context.Background(), "s-plan-handoff")
	recalledViaOwner, err := eng.RecallObservation(ownerCtx, "subagent-other-99", midObsID, 0, 4000)
	require.NoError(t, err)
	assert.Contains(t, recalledViaOwner.Text, "SECRET_PLAN_DETAIL")
}
