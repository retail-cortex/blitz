// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `blitz sessions usage` lists each call, then the totals (spec_056
// CA-125); a session with none says so.
func TestSessionUsageText(t *testing.T) {
	when := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	calls := []api.Call{
		{Time: when, Model: "gemini-3-pro", Purpose: api.PurposeTurn, Usage: api.Usage{Calls: 1, Input: 1200, Output: 80, CostUSD: 0.0034, Priced: true}},
		{Time: when, Model: "llama", Purpose: api.PurposeCompaction, Usage: api.Usage{Calls: 1, Input: 900, Output: 40, Unpriced: 1}},
		{Purpose: api.PurposeBefore, Usage: api.Usage{Calls: 3, CostUSD: 0.1, Priced: true}},
	}
	out := sessionUsageText("abc", calls, api.Sum(calls))
	assert.Contains(t, out, "Session usage (abc):")
	assert.Contains(t, out, "the conversation")
	assert.Contains(t, out, "1200 in, 80 out, $0.0034")
	assert.Contains(t, out, "900 in, 40 out, no price")
	assert.Contains(t, out, "before calls were recorded one by one")
	assert.Contains(t, out, "Estimated cost: $0.1034, plus 1 calls with no price")
	assert.Contains(t, out, "By model:")

	assert.Equal(t, "No usage recorded for abc.\n", sessionUsageText("abc", nil, api.Totals{}))
	all := []api.Call{{Model: "m", Usage: api.Usage{Calls: 1, CostUSD: 0.5, Priced: true}}}
	assert.Contains(t, sessionUsageText("abc", all, api.Sum(all)), "Estimated cost: $0.5000")
}

func TestSessionsExport(t *testing.T) {
	isolate(t)
	store, err := session.NewStorage(config.DefaultConfig().Session.StorageDir)
	require.NoError(t, err)
	rec, err := store.CreateSession("", "Fix the build", "blitz")
	require.NoError(t, err)
	require.NoError(t, store.AddMessage("user", "why does it fail?"))
	require.NoError(t, store.AddMessage("model", "A missing import."))

	out, err := runCLI(t, "sessions", "export", rec.ID)
	require.NoError(t, err)
	assert.Contains(t, out, "# Fix the build")
	assert.Contains(t, out, "why does it fail?")
	assert.Contains(t, out, "A missing import.")

	file := filepath.Join(t.TempDir(), "s.md")
	_, err = runCLI(t, "sessions", "export", rec.ID, "-o", file)
	require.NoError(t, err)
	data, _ := os.ReadFile(file)
	assert.Contains(t, string(data), "A missing import.")

	_, err = runCLI(t, "sessions", "export", "nope")
	assert.Equal(t, exitUsage, exitCodeFor(err))
}

// `blitz sessions usage <id>` lists a saved session's calls through the
// service; one it doesn't have is a usage error (spec_056 CA-125).
func TestSessionsUsageCommand(t *testing.T) {
	isolate(t)
	store, err := session.NewStorage(config.DefaultConfig().Session.StorageDir)
	require.NoError(t, err)
	rec, err := store.CreateSession("", "Fix the build", "blitz")
	require.NoError(t, err)
	require.NoError(t, store.AddMessage("user", "why does it fail?"))

	out, err := runCLI(t, "sessions", "usage", rec.ID)
	require.NoError(t, err)
	assert.Contains(t, out, rec.ID)
	_, err = runCLI(t, "sessions", "usage", "nope")
	assert.Equal(t, exitUsage, exitCodeFor(err))
}

func TestForkAndNameFlags(t *testing.T) {
	isolate(t)
	for name, args := range map[string][]string{
		"fork without resume": {"--fork", "hi"},
		"name with continue":  {"--name", "x", "--continue", "hi"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runCLI(t, args...)
			assert.Equal(t, exitUsage, exitCodeFor(err), "%v", err)
		})
	}
}

// export needs a workspace and somewhere to write.
func TestSessionsExportErrors(t *testing.T) {
	isolate(t)
	store, err := session.NewStorage(config.DefaultConfig().Session.StorageDir)
	require.NoError(t, err)
	rec, err := store.CreateSession("", "t", "blitz")
	require.NoError(t, err)
	_, err = runCLI(t, "-d", filepath.Join(t.TempDir(), "missing"), "sessions", "export", rec.ID)
	assert.Equal(t, exitUsage, exitCodeFor(err))
	_, err = runCLI(t, "sessions", "export", rec.ID, "-o", filepath.Join(t.TempDir(), "no", "such", "file.md"))
	assert.Error(t, err)
}

func TestExportData(t *testing.T) {
	md, err := exportData("# Chat", "chat.md")
	require.NoError(t, err)
	assert.Equal(t, "# Chat", string(md))
	doc, err := exportData("# Chat", "out/Chat.DOCX")
	require.NoError(t, err)
	assert.Equal(t, "PK", string(doc[:2]), "a Word document is a zip")
}

func TestSessionsServiceDown(t *testing.T) {
	isolate(t)
	inner := startShared
	startShared = func(context.Context, string) error { return errors.New("service down") }
	t.Cleanup(func() { startShared = inner })
	for _, args := range [][]string{
		{"sessions", "export", "s1"},
		{"sessions", "usage", "s1"},
	} {
		_, err := runCLI(t, args...)
		assert.ErrorContains(t, err, "service down")
	}
}

// blitz sessions list and reasoning (spec_067_cli_parity CLP-47, CLP-48).
func TestSessionsListAndReasoning(t *testing.T) {
	isolate(t)
	store, err := session.NewStorage(config.DefaultConfig().Session.StorageDir)
	require.NoError(t, err)
	rec, err := store.CreateSession("", "Fix the build", "blitz")
	require.NoError(t, err)
	require.NoError(t, store.AddMessage("user", "why does it fail?"))

	out, err := runCLI(t, "sessions", "list", "--all")
	require.NoError(t, err)
	assert.Contains(t, out, rec.ID)
	assert.Contains(t, out, "Fix the build")
	out, err = runCLI(t, "sessions", "list", "--all", "--json")
	require.NoError(t, err)
	var list []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &list))
	require.NotEmpty(t, list)
	assert.Equal(t, rec.ID, list[0]["ID"])

	out, err = runCLI(t, "sessions", "reasoning", rec.ID)
	require.NoError(t, err)
	assert.Contains(t, out, "No turn to show yet", "no event log yet: nothing to draw")
}

// blitz help with a question and no model answers from the docs; blitz
// configure without one says why (CLP-22, CLP-23, CLP-30).
func TestHelpQuestionAndConfigureWithoutAModel(t *testing.T) {
	isolate(t)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	out, err := runCLI(t, "help", "how", "do", "I", "add", "an", "MCP", "server")
	require.NoError(t, err)
	assert.Contains(t, out, "MCP servers")
	assert.Contains(t, out, "blitz config set-key")
	_, err = runCLI(t, "configure", "the", "dracula", "theme")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blitz doctor")
}

// The JSON is for scripts: an empty list is [], a session without turns has
// none, and the session list names what was saved (CLP-53).
func TestRunsAndReasoningJSON(t *testing.T) {
	isolate(t)
	store, err := session.NewStorage(config.DefaultConfig().Session.StorageDir)
	require.NoError(t, err)
	rec, err := store.CreateSession("", "Fix the build", "blitz")
	require.NoError(t, err)
	require.NoError(t, store.AddMessage("user", "why does it fail?")) // an empty session isn't listed

	out, err := runCLI(t, "sessions", "reasoning", rec.ID, "--json")
	require.NoError(t, err)
	var r api.Reasoning
	require.NoError(t, json.Unmarshal([]byte(out), &r))
	assert.Empty(t, r.Turns, "nothing has run in it")

	out, err = runCLI(t, "runs", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, "[]", out, "no runs is an empty list, not null")

	out, err = runCLI(t, "sessions", "list")
	require.NoError(t, err)
	assert.Contains(t, out, "No saved sessions here yet", "it belongs to no workspace, so not this one")
	out, err = runCLI(t, "sessions", "list", "--all")
	require.NoError(t, err)
	assert.Contains(t, out, rec.ID+"  Fix the build  1 message")
}

// writeReasoningEvents writes a two-turn session event log exercising Type 2
// (+references) and Type 3 (+scripts, with one failed script) skills plus mid
// and escalated frontier routing metadata.
func writeReasoningEvents(t *testing.T, storageDir, sessionID string) {
	t.Helper()
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	at := func(sec int) string { return t0.Add(time.Duration(sec) * time.Second).Format(time.RFC3339) }
	origin := func(model string) map[string]any {
		return map[string]any{"api": "gemini", "provider": "google", "model": model}
	}
	events := []map[string]any{
		// Turn 1: mid tier, Type 2 skill "go" (activate, then read_skill_file) + regular tool.
		{
			"id": "e1", "invocationId": "inv-1", "author": "user", "timestamp": at(0),
			"content": map[string]any{"role": "user", "parts": []map[string]any{{"text": "check go tests"}}},
		},
		{
			"id": "e2", "invocationId": "inv-1", "author": "blitz", "timestamp": at(1),
			"content": map[string]any{
				"role": "model",
				"parts": []map[string]any{
					{"functionCall": map[string]any{"id": "fc1", "name": "activate_skill", "args": map[string]any{"skill_name": "go"}}},
				},
			},
			"usageMetadata": map[string]any{"promptTokenCount": 300, "candidatesTokenCount": 40},
			"customMetadata": map[string]any{
				runtime.OriginKey:  origin("gemini-2.5-flash"),
				runtime.RoutingKey: map[string]any{"tier": "mid"},
			},
		},
		{
			"id": "e3", "invocationId": "inv-1", "author": "user", "timestamp": at(2),
			"content": map[string]any{
				"role": "user",
				"parts": []map[string]any{
					{"functionResponse": map[string]any{"id": "fc1", "name": "activate_skill", "response": map[string]any{"skill_name": "go", "references": []string{"references/testing.md", "references/sdlc.md"}}}},
				},
			},
		},
		{
			"id": "e3b", "invocationId": "inv-1", "author": "blitz", "timestamp": at(3),
			"content": map[string]any{
				"role": "model",
				"parts": []map[string]any{
					{"functionCall": map[string]any{"id": "fc2", "name": "read_skill_file", "args": map[string]any{"skill_name": "go", "path": "references/testing.md"}}},
					{"functionCall": map[string]any{"id": "fc3", "name": "read_file", "args": map[string]any{"path": "main.go"}}},
				},
			},
			"usageMetadata": map[string]any{"promptTokenCount": 500, "candidatesTokenCount": 80},
			"customMetadata": map[string]any{
				runtime.OriginKey:  origin("gemini-2.5-flash"),
				runtime.RoutingKey: map[string]any{"tier": "mid"},
			},
		},
		{
			"id": "e3c", "invocationId": "inv-1", "author": "user", "timestamp": at(4),
			"content": map[string]any{
				"role": "user",
				"parts": []map[string]any{
					{"functionResponse": map[string]any{"id": "fc2", "name": "read_skill_file", "response": map[string]any{"content": "table-driven tests"}}},
					{"functionResponse": map[string]any{"id": "fc3", "name": "read_file", "response": map[string]any{"content": "package main"}}},
				},
			},
		},
		// Turn 2: frontier tier (escalated, effort=high), Type 3 skill "testing-tdd" with failed script.
		{
			"id": "e4", "invocationId": "inv-2", "author": "user", "timestamp": at(10),
			"content": map[string]any{"role": "user", "parts": []map[string]any{{"text": "audit tests"}}},
		},
		{
			"id": "e5", "invocationId": "inv-2", "author": "blitz", "timestamp": at(11),
			"content": map[string]any{
				"role": "model",
				"parts": []map[string]any{
					{"functionCall": map[string]any{"id": "fc4", "name": "activate_skill", "args": map[string]any{"skill_name": "testing-tdd"}}},
					{"functionCall": map[string]any{"id": "fc5", "name": "run_skill_script", "args": map[string]any{"skill": "testing-tdd", "script": "audit.py"}}},
				},
			},
			"usageMetadata": map[string]any{"promptTokenCount": 1200, "candidatesTokenCount": 200},
			"customMetadata": map[string]any{
				runtime.OriginKey:  origin("gemini-2.5-pro"),
				runtime.RoutingKey: map[string]any{"tier": "frontier", "effort": "high", "escalated": true},
			},
		},
		{
			"id": "e6", "invocationId": "inv-2", "author": "user", "timestamp": at(12),
			"content": map[string]any{
				"role": "user",
				"parts": []map[string]any{
					{"functionResponse": map[string]any{"id": "fc4", "name": "activate_skill", "response": map[string]any{"skill_name": "testing-tdd", "scripts": []map[string]any{{"name": "audit.py"}}}}},
					{"functionResponse": map[string]any{"id": "fc5", "name": "run_skill_script", "response": map[string]any{"exit_code": 1, "stderr": "lint failed"}}},
				},
			},
		},
	}
	var buf bytes.Buffer
	for _, ev := range events {
		line, err := json.Marshal(ev)
		require.NoError(t, err)
		buf.Write(line)
		buf.WriteByte('\n')
	}
	require.NoError(t, os.WriteFile(filepath.Join(storageDir, sessionID+".events.jsonl"), buf.Bytes(), 0o600))
}

// blitz sessions reasoning --all, --skills, --skill-type, --tier, --failed,
// and --json round-trip through the service (spec_066_reasoning).
func TestSessionsReasoningGlobalAndFilters(t *testing.T) {
	isolate(t)
	storageDir := config.DefaultConfig().Session.StorageDir
	store, err := session.NewStorage(storageDir)
	require.NoError(t, err)
	rec, err := store.CreateSession("", "Skill & routing session", "blitz")
	require.NoError(t, err)
	require.NoError(t, store.AddMessage("user", "check go tests"))
	writeReasoningEvents(t, storageDir, rec.ID)

	cases := []struct {
		name    string
		args    []string
		wantIn  []string
		wantOut []string
	}{
		{
			name: "all turns with summary",
			args: []string{"sessions", "reasoning", rec.ID, "--all"},
			wantIn: []string{
				"All turns (2)",
				"Turn 1 of 2  check go tests",
				"Turn 2 of 2  audit tests",
				"[T2] go",
				"[T3] testing-tdd",
				"[mid]",
				"[frontier]",
				"[escalated]",
				"Skill & Routing Summary",
			},
		},
		{
			name:    "skills filter",
			args:    []string{"sessions", "reasoning", rec.ID, "--all", "--skills"},
			wantIn:  []string{"[T2] go", "[T3] testing-tdd"},
			wantOut: []string{"read_file"},
		},
		{
			name:    "skill-type 2",
			args:    []string{"sessions", "reasoning", rec.ID, "--all", "--skill-type", "2"},
			wantIn:  []string{"Turn 1 of 2", "[T2] go", "references/testing.md"},
			wantOut: []string{"Turn 2 of 2", "[T3] testing-tdd"},
		},
		{
			name:    "skill-type 3",
			args:    []string{"sessions", "reasoning", rec.ID, "--all", "--skill-type", "3"},
			wantIn:  []string{"Turn 2 of 2", "[T3] testing-tdd", "script=audit.py"},
			wantOut: []string{"Turn 1 of 2", "[T2] go"},
		},
		{
			name:    "tier mid",
			args:    []string{"sessions", "reasoning", rec.ID, "--all", "--tier", "mid"},
			wantIn:  []string{"Turn 1 of 2", "gemini-2.5-flash [mid]", "[T2] go"},
			wantOut: []string{"Turn 2 of 2", "gemini-2.5-pro"},
		},
		{
			name:    "tier frontier",
			args:    []string{"sessions", "reasoning", rec.ID, "--all", "--tier", "frontier"},
			wantIn:  []string{"Turn 2 of 2", "gemini-2.5-pro [frontier] [escalated]", "[T3] testing-tdd"},
			wantOut: []string{"Turn 1 of 2", "gemini-2.5-flash"},
		},
		{
			name:    "tier escalated",
			args:    []string{"sessions", "reasoning", rec.ID, "--all", "--tier", "escalated"},
			wantIn:  []string{"Turn 2 of 2", "gemini-2.5-pro [frontier] [escalated]", "[T3] testing-tdd"},
			wantOut: []string{"Turn 1 of 2", "gemini-2.5-flash"},
		},
		{
			name:    "failed only",
			args:    []string{"sessions", "reasoning", rec.ID, "--all", "--failed"},
			wantIn:  []string{"Turn 2 of 2", "✗ [T3] testing-tdd", "script=audit.py"},
			wantOut: []string{"Turn 1 of 2", "[T2] go", "read_file"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runCLI(t, tc.args...)
			require.NoError(t, err)
			for _, w := range tc.wantIn {
				assert.Contains(t, out, w)
			}
			for _, wo := range tc.wantOut {
				assert.NotContains(t, out, wo)
			}
		})
	}

	t.Run("all json", func(t *testing.T) {
		out, err := runCLI(t, "sessions", "reasoning", rec.ID, "--all", "--json")
		require.NoError(t, err)
		var r api.Reasoning
		require.NoError(t, json.Unmarshal([]byte(out), &r))
		assert.True(t, r.Global)
		assert.Len(t, r.Turns, 2)
		assert.Len(t, r.Skills, 2)
		assert.Equal(t, 1, r.Routing.Escalations)
		assert.Len(t, r.Routing.ByTier, 2)
	})

	t.Run("filtered json", func(t *testing.T) {
		out, err := runCLI(t, "sessions", "reasoning", rec.ID, "--all", "--skill-type", "2", "--json")
		require.NoError(t, err)
		var r api.Reasoning
		require.NoError(t, json.Unmarshal([]byte(out), &r))
		require.Len(t, r.Skills, 1)
		assert.Equal(t, "go", r.Skills[0].Name)
		assert.Equal(t, 2, r.Skills[0].SkillType)
		for _, n := range r.Nodes {
			if n.Kind == api.NodeSkill {
				assert.Equal(t, 2, n.SkillType)
			}
		}
	})

	t.Run("invalid flags", func(t *testing.T) {
		_, err := runCLI(t, "sessions", "reasoning", rec.ID, "--skill-type", "9")
		assert.Equal(t, exitUsage, exitCodeFor(err))
		_, err = runCLI(t, "sessions", "reasoning", rec.ID, "--tier", "bogus")
		assert.Equal(t, exitUsage, exitCodeFor(err))
	})
}
