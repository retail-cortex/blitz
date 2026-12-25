// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/memory"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// searxng is a SearXNG instance answering every search with one page.
func searxng(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"results":[{"title":"Go","url":"https://go.dev/doc","content":"docs"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func assertUserAgentsToggleAndDelete(t *testing.T, w pb.WorkspaceServiceClient, dir, home string) {
	t.Helper()
	ctx := context.Background()
	const ws, user = pb.AgentScope_AGENT_SCOPE_WORKSPACE, pb.AgentScope_AGENT_SCOPE_USER

	_, err := w.SaveAgentFile(ctx, connect.NewRequest(&pb.SaveAgentFileRequest{Scope: user, Agent: &pb.AgentDefinition{Name: "mine", Description: "Mine"}}))
	require.NoError(t, err)
	mine, err := w.ListAgentFiles(ctx, connect.NewRequest(&pb.ListAgentFilesRequest{Scope: user}))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".blitz", "agents"), mine.Msg.Dir)
	require.Len(t, mine.Msg.Files, 1)

	_, err = w.SetAgentEnabled(ctx, connect.NewRequest(&pb.SetAgentEnabledRequest{Workspace: dir, Name: "mine", Enabled: false}))
	require.NoError(t, err)
	here, err := w.ListAgentFiles(ctx, connect.NewRequest(&pb.ListAgentFilesRequest{Workspace: dir, Scope: user}))
	require.NoError(t, err)
	require.Len(t, here.Msg.Files, 1)
	assert.True(t, here.Msg.Files[0].OffHere)
	code, info := errorReason(t, unary(w.SetAgentEnabled, &pb.SetAgentEnabledRequest{Workspace: dir, Name: "nobody"}))
	assert.Equal(t, connect.CodeNotFound, code)
	assert.Equal(t, "UNKNOWN_AGENT", info.Reason)
	_, err = w.SetAgentEnabled(ctx, connect.NewRequest(&pb.SetAgentEnabledRequest{Workspace: dir, Name: "mine", Enabled: true}))
	require.NoError(t, err)
	_, err = w.SetAgent(ctx, connect.NewRequest(&pb.SetAgentRequest{Workspace: dir, Name: "mine"}))
	require.NoError(t, err)
	code, info = errorReason(t, unary(w.SetAgentEnabled, &pb.SetAgentEnabledRequest{Workspace: dir, Name: "mine"}))
	assert.Equal(t, connect.CodeFailedPrecondition, code)
	assert.Equal(t, "AGENT_IN_USE", info.Reason)
	_, err = w.SetAgent(ctx, connect.NewRequest(&pb.SetAgentRequest{Workspace: dir, Name: "conductor"}))
	require.NoError(t, err)

	_, err = w.DeleteAgentFile(ctx, connect.NewRequest(&pb.DeleteAgentFileRequest{Workspace: dir, Scope: ws, Name: "quote"}))
	require.NoError(t, err)
	code, info = errorReason(t, unary(w.DeleteAgentFile, &pb.DeleteAgentFileRequest{Workspace: dir, Scope: ws, Name: "quote"}))
	assert.Equal(t, connect.CodeNotFound, code)
	assert.Equal(t, "UNKNOWN_AGENT", info.Reason)
	assert.Error(t, unary(w.ListAgentFiles, &pb.ListAgentFilesRequest{}), "a scope is required")

	broken := filepath.Join(mine.Msg.Dir, "broken.md")
	require.NoError(t, os.WriteFile(broken, []byte("not an agent"), 0o644))
	_, err = w.DeleteAgentFile(ctx, connect.NewRequest(&pb.DeleteAgentFileRequest{Scope: user, Path: broken}))
	require.NoError(t, err, "a file that names no agent goes by its path")
	assert.NoFileExists(t, broken)
	assert.Error(t, unary(w.DeleteAgentFile, &pb.DeleteAgentFileRequest{Scope: user, Path: filepath.Join(dir, "x.md")}), "only the scope's files")
}

// The agent editors save, list and delete agent files in each scope, and
// a workspace offers its new agent at once.
func TestAgentFilesOverTheAPI(t *testing.T) {
	c, _ := serveEvery(t, nil)
	home := os.Getenv("HOME")
	w := c.workspaces
	ctx := context.Background()
	dir := t.TempDir()
	const ws = pb.AgentScope_AGENT_SCOPE_WORKSPACE

	quote := &pb.AgentDefinition{Name: "quote", Description: "Quotes", Tools: []string{"read_file"}, Temperature: new(0.4), MaxTokens: new(int32(512)), Prompt: "You write quotes."}
	saved, err := w.SaveAgentFile(ctx, connect.NewRequest(&pb.SaveAgentFileRequest{Workspace: dir, Scope: ws, Agent: quote}))
	require.NoError(t, err)
	require.Empty(t, saved.Msg.Problems)
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(real, ".agents", "agents", "quote.md"), saved.Msg.File.Path)

	agentsNow, err := w.ListAgents(ctx, connect.NewRequest(&pb.ListAgentsRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(agentsNow.Msg.Agents, func(a *pb.AgentInfo) bool { return a.Name == "quote" }), "offered at once")

	listed, err := w.ListAgentFiles(ctx, connect.NewRequest(&pb.ListAgentFilesRequest{Workspace: dir, Scope: ws}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.Files, 1)
	got := listed.Msg.Files[0].Agent
	assert.Equal(t, 0.4, got.GetTemperature())
	assert.Equal(t, int32(512), got.GetMaxTokens())
	assert.Nil(t, got.TopP, "unset stays unset")

	bad, err := w.SaveAgentFile(ctx, connect.NewRequest(&pb.SaveAgentFileRequest{Workspace: dir, Scope: ws, Agent: &pb.AgentDefinition{Name: "conductor", Description: "d"}}))
	require.NoError(t, err)
	assert.NotEmpty(t, bad.Msg.Problems, "a built-in's name")
	assert.Nil(t, bad.Msg.File)

	assertUserAgentsToggleAndDelete(t, w, dir, home)

	all, err := w.ListTools(ctx, connect.NewRequest(&pb.ListToolsRequest{Workspace: dir, All: true}))
	require.NoError(t, err)
	active, err := w.ListTools(ctx, connect.NewRequest(&pb.ListToolsRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(all.Msg.Tools), len(active.Msg.Tools))
	assert.True(t, slices.ContainsFunc(all.Msg.Tools, func(t *pb.ToolInfo) bool { return t.Name == "universal_constructor" }), "tools the active agent lacks")
}

func assertWorkspaceAgentsAndModels(t *testing.T, w pb.WorkspaceServiceClient, dir string) {
	t.Helper()
	ctx := context.Background()
	assert.Error(t, unary(w.SetAgent, &pb.SetAgentRequest{Workspace: dir, Name: "nobody"}))
	a, err := w.SetAgent(ctx, connect.NewRequest(&pb.SetAgentRequest{Workspace: dir, Name: "sentinel"}))
	require.NoError(t, err)
	assert.True(t, a.Msg.Agent.Active)
	pin, err := w.SetModel(ctx, connect.NewRequest(&pb.SetModelRequest{Workspace: dir, Ref: "gemini/gemini-2.5-pro"}))
	require.NoError(t, err)
	assert.Empty(t, pin.Msg.ActivePin)
	_, err = w.PinModel(ctx, connect.NewRequest(&pb.PinModelRequest{Workspace: dir, Agent: "sentinel", Ref: "anthropic/claude-haiku-4-5"}))
	require.NoError(t, err)
	un, err := w.UnpinModel(ctx, connect.NewRequest(&pb.UnpinModelRequest{Workspace: dir, Agent: "sentinel"}))
	require.NoError(t, err)
	assert.Equal(t, "sentinel", un.Msg.Agent)
	assert.Equal(t, "UNKNOWN_AGENT", reason(t, unary(w.UnpinModel, &pb.UnpinModelRequest{Workspace: dir, Agent: "nobody"})))

	_, err = w.UpdateModelSettings(ctx, connect.NewRequest(&pb.UpdateModelSettingsRequest{Workspace: dir, Ref: "gpt-5", Changes: []*pb.Setting{
		{Key: "temperature", Value: "0.5"}, {Key: "max_tokens", Value: "100"}, {Key: "seed", Value: "7"}, {Key: "thinking_budget", Value: "64"},
	}}))
	require.NoError(t, err)
	all, err := w.GetModelSettings(ctx, connect.NewRequest(&pb.GetModelSettingsRequest{Workspace: dir}))
	require.NoError(t, err)
	require.Contains(t, all.Msg.All, "gpt-5")
	assert.Equal(t, int32(100), all.Msg.All["gpt-5"].GetMaxTokens())
	assert.Equal(t, int32(7), all.Msg.All["gpt-5"].GetSeed())
	one, err := w.GetModelSettings(ctx, connect.NewRequest(&pb.GetModelSettingsRequest{Workspace: dir, Ref: "openai/gpt-5"}))
	require.NoError(t, err)
	assert.Equal(t, int32(64), one.Msg.Model.Settings.GetThinkingBudget())
	assert.Equal(t, "BAD_MODEL_REF", reason(t, unary(w.GetModelSettings, &pb.GetModelSettingsRequest{Workspace: dir, Ref: "a=b"})))
	assert.Equal(t, "INVALID_SETTING", reason(t, unary(w.UpdateModelSettings, &pb.UpdateModelSettingsRequest{Workspace: dir, Ref: "gpt-5", Changes: []*pb.Setting{{Key: "nope", Value: "1"}}})))
}

func assertWorkspaceSettingsAndRules(t *testing.T, w pb.WorkspaceServiceClient, dir string) {
	t.Helper()
	ctx := context.Background()
	st, err := w.GetSettings(ctx, connect.NewRequest(&pb.GetSettingsRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.NotEmpty(t, st.Msg.Model)
	kinds := map[string][]string{}
	for _, m := range st.Msg.AcceptedMedia {
		kinds[m.Kind] = m.Extensions
		assert.Positive(t, m.MaxBytes)
	}
	assert.Contains(t, kinds["image"], ".png", "what the model takes, with extensions")
	assert.Contains(t, kinds["text"], ".md")
	assert.NotContains(t, kinds, "video", "the test model takes no video")
	assert.Equal(t, "UNSUPPORTED_MEDIA", reason(t, unary(w.AddImage, &pb.AddImageRequest{Workspace: dir, Name: "clip.webm", Data: []byte{0x1A, 0x45, 0xDF, 0xA3}})))

	key, err := w.SetSetting(ctx, connect.NewRequest(&pb.SetSettingRequest{Workspace: dir, Key: "Effort", Value: "low"}))
	require.NoError(t, err)
	assert.Equal(t, "effort", key.Msg.Key)
	assert.Equal(t, "UNKNOWN_SETTING", reason(t, unary(w.SetSetting, &pb.SetSettingRequest{Workspace: dir, Key: "nope", Value: "1"})))
	mode, err := w.SetPermissionMode(ctx, connect.NewRequest(&pb.SetPermissionModeRequest{Workspace: dir, Mode: "plan"}))
	require.NoError(t, err)
	assert.Equal(t, "plan", mode.Msg.Mode)
	assert.Equal(t, "UNKNOWN_MODE", reason(t, unary(w.SetPermissionMode, &pb.SetPermissionModeRequest{Workspace: dir, Mode: "yolo"})))
	for _, scope := range []string{"workspace", "global"} {
		t.Run(scope, func(t *testing.T) {
			added, err := w.AddPermissionRule(ctx, connect.NewRequest(&pb.AddPermissionRuleRequest{Workspace: dir, Effect: "ask", Rule: "shell(git push)", Save: true, Scope: scope}))
			require.NoError(t, err)
			assert.NotEmpty(t, added.Msg.Saved.Path, "saved to a file")
			removed, err := w.RemovePermissionRule(ctx, connect.NewRequest(&pb.RemovePermissionRuleRequest{Workspace: dir, Rule: "shell(git push)", Save: true, Scope: scope}))
			require.NoError(t, err)
			assert.Equal(t, int32(1), removed.Msg.Removed)
		})
	}
	assert.Equal(t, "BAD_RULE", reason(t, unary(w.AddPermissionRule, &pb.AddPermissionRuleRequest{Workspace: dir, Effect: "deny", Rule: "nope("})))
	for _, effect := range []string{"deny", "ask"} {
		_, err := w.AddPermissionRule(ctx, connect.NewRequest(&pb.AddPermissionRuleRequest{Workspace: dir, Effect: effect, Rule: "shell(make clean)"}))
		require.NoError(t, err)
	}
	gone, err := w.RemovePermissionRule(ctx, connect.NewRequest(&pb.RemovePermissionRuleRequest{Workspace: dir, Rule: "shell(make clean)", Effect: "ask"}))
	require.NoError(t, err)
	assert.Equal(t, int32(1), gone.Msg.Removed, "only the ask")
	assert.Equal(t, "BAD_RULE", reason(t, unary(w.RemovePermissionRule, &pb.RemovePermissionRuleRequest{Workspace: dir, Rule: "shell(make clean)", Effect: "block"})))
	rules, err := w.ListPermissionRules(ctx, connect.NewRequest(&pb.ListPermissionRulesRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.NotEmpty(t, rules.Msg.Rules, "the built-in rules")
	cmds, err := w.ListCommands(ctx, connect.NewRequest(&pb.ListCommandsRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.NotEmpty(t, cmds.Msg.Commands)
	styles, err := w.ListStyles(ctx, connect.NewRequest(&pb.ListStylesRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.NotEmpty(t, styles.Msg.Styles)
	hooks, err := w.ListHooks(ctx, connect.NewRequest(&pb.ListHooksRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.NotEmpty(t, hooks.Msg.Hooks, "the configured hook")
	sandbox, err := w.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.NotEmpty(t, sandbox.Msg.Summary)
}

func assertWorkspaceSkillsMemoryAndImages(t *testing.T, w pb.WorkspaceServiceClient, dir string) {
	t.Helper()
	ctx := context.Background()

	skills, err := w.ListSkills(ctx, connect.NewRequest(&pb.ListSkillsRequest{Workspace: dir}))
	require.NoError(t, err)
	require.NotEmpty(t, skills.Msg.Skills, "the built-in skills")
	name := skills.Msg.Skills[0].Name
	found, err := w.ListSkills(ctx, connect.NewRequest(&pb.ListSkillsRequest{Workspace: dir, Query: name}))
	require.NoError(t, err)
	assert.NotEmpty(t, found.Msg.Skills)
	sk, err := w.GetSkill(ctx, connect.NewRequest(&pb.GetSkillRequest{Workspace: dir, Name: name}))
	require.NoError(t, err)
	assert.Equal(t, name, sk.Msg.Skill.Name)
	assert.Equal(t, "SKILL_NOT_FOUND", reason(t, unary(w.GetSkill, &pb.GetSkillRequest{Workspace: dir, Name: "nope"})))
	toolList, err := w.ListTools(ctx, connect.NewRequest(&pb.ListToolsRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.NotEmpty(t, toolList.Msg.Tools)
	mcp, err := w.ListMCPServers(ctx, connect.NewRequest(&pb.ListMCPServersRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Empty(t, mcp.Msg.Servers)
	envs, err := w.ListEnvs(ctx, connect.NewRequest(&pb.ListEnvsRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Empty(t, envs.Msg.Envs)
	assert.NoError(t, unary(w.RemoveEnv, &pb.RemoveEnvRequest{Workspace: dir, Key: "nope"}), "nothing to remove")
	pruned, err := w.PruneEnvs(ctx, connect.NewRequest(&pb.PruneEnvsRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Zero(t, pruned.Msg.Removed)

	added, err := w.AddMemory(ctx, connect.NewRequest(&pb.AddMemoryRequest{Workspace: dir, Text: "Run make test."}))
	require.NoError(t, err)
	assert.FileExists(t, added.Msg.Path)
	mem, err := w.ReloadMemory(ctx, connect.NewRequest(&pb.ReloadMemoryRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Contains(t, mem.Msg.Paths, added.Msg.Path)
	reloaded, err := w.ReloadAgentFiles(ctx, connect.NewRequest(&pb.ReloadAgentFilesRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Contains(t, reloaded.Msg.Files, added.Msg.Path)
	assert.Empty(t, reloaded.Msg.Problems)
	note, err := memory.SaveNote(memory.NotesDir(dir), memory.NoteFact, "The tests need Docker.")
	require.NoError(t, err)
	notes, err := w.ListNotes(ctx, connect.NewRequest(&pb.ListNotesRequest{Workspace: dir}))
	require.NoError(t, err)
	require.Len(t, notes.Msg.Notes, 1)
	assert.Equal(t, "The tests need Docker.", notes.Msg.Notes[0].Text)
	require.NoError(t, unary(w.ForgetNote, &pb.ForgetNoteRequest{Workspace: dir, Name: note.Name}))
	assert.Equal(t, "NO_NOTE", reason(t, unary(w.ForgetNote, &pb.ForgetNoteRequest{Workspace: dir, Name: note.Name})))
	refl, err := w.GetReflection(ctx, connect.NewRequest(&pb.GetReflectionRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Zero(t, refl.Msg.Proposals)
	require.NoError(t, unary(w.SnoozeReflection, &pb.SnoozeReflectionRequest{Workspace: dir}))
	assert.Error(t, unary(w.SnoozeReflection, &pb.SnoozeReflectionRequest{Workspace: filepath.Join(t.TempDir(), "gone")}))

	locales, err := w.ListLocales(ctx, connect.NewRequest(&pb.ListLocalesRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.NotEmpty(t, locales.Msg.Locales)
	set, err := w.SetLocale(ctx, connect.NewRequest(&pb.SetLocaleRequest{Workspace: dir, Input: "fr-CA"}))
	require.NoError(t, err)
	assert.Equal(t, "fr-CA", set.Msg.Tag)
	assert.Equal(t, "UNKNOWN_LOCALE", reason(t, unary(w.SetLocale, &pb.SetLocaleRequest{Workspace: dir, Input: "not a language at all"})))
}

func collectRunShell(t *testing.T, stream *connect.ServerStreamForClient[pb.RunShellResponse]) (string, *pb.RunShellResponse) {
	t.Helper()
	defer stream.Close()
	var out string
	var end *pb.RunShellResponse
	for stream.Receive() {
		m := stream.Msg()
		if m.Done {
			end = m
			continue
		}
		out += m.Output
	}
	require.NoError(t, stream.Err())
	return out, end
}

func assertWorkspaceImagesSearchTasksAndGit(t *testing.T, w pb.WorkspaceServiceClient, dir string) {
	t.Helper()
	ctx := context.Background()

	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.png"), buf.Bytes(), 0o644))
	loaded, err := w.LoadImage(ctx, connect.NewRequest(&pb.LoadImageRequest{Workspace: dir, Path: "a.png"}))
	require.NoError(t, err)
	assert.Equal(t, int32(4), loaded.Msg.Image.Width)
	added, err := w.AddImage(ctx, connect.NewRequest(&pb.AddImageRequest{Workspace: dir, Name: "paste.png", Data: buf.Bytes()}))
	require.NoError(t, err)
	assert.Equal(t, loaded.Msg.Image.Id, added.Msg.Image.Id)
	assert.Error(t, unary(w.LoadImage, &pb.LoadImageRequest{Workspace: dir, Path: "missing.png"}))
	assert.Error(t, unary(w.AddImage, &pb.AddImageRequest{Workspace: dir, Name: "x.png", Data: []byte("not an image")}))
	stored, err := w.ReadStoredFile(ctx, connect.NewRequest(&pb.ReadStoredFileRequest{Workspace: dir, Uri: "blitz-image:" + added.Msg.Image.Id}))
	require.NoError(t, err)
	assert.Equal(t, "image/png", stored.Msg.MimeType)
	assert.NotEmpty(t, stored.Msg.Data)
	assert.Equal(t, "FILE_NOT_FOUND", reason(t, unary(w.ReadStoredFile, &pb.ReadStoredFileRequest{Workspace: dir, Uri: "blitz-image:" + strings.Repeat("0", 64)})))

	p, err := w.GetSearchProvider(ctx, connect.NewRequest(&pb.GetSearchProviderRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, "searxng", p.Msg.Provider)
	res, err := w.SearchWeb(ctx, connect.NewRequest(&pb.SearchWebRequest{Workspace: dir, Terms: "go docs"}))
	require.NoError(t, err)
	require.Len(t, res.Msg.Links, 1)
	assert.Equal(t, "https://go.dev/doc", res.Msg.Links[0].Url)
	assert.NotEmpty(t, res.Msg.Prompt)

	tasks, err := w.ListTasks(ctx, connect.NewRequest(&pb.ListTasksRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Empty(t, tasks.Msg.Tasks)
	reqs, err := w.ListTaskRequests(ctx, connect.NewRequest(&pb.ListTaskRequestsRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Empty(t, reqs.Msg.Requests)
	assert.Equal(t, "UNKNOWN_TASK", reason(t, unary(w.GetTask, &pb.GetTaskRequest{Workspace: dir, Id: "task-9"})))
	assert.Equal(t, "UNKNOWN_TASK", reason(t, unary(w.StopTask, &pb.StopTaskRequest{Workspace: dir, Id: "task-9"})))
	_, err = w.AuditShell(ctx, connect.NewRequest(&pb.AuditShellRequest{Workspace: dir, Command: "nosuch", ExitCode: -1, StartError: "not found"}))
	assert.NoError(t, err)

	run, err := w.RunShell(ctx, connect.NewRequest(&pb.RunShellRequest{Workspace: dir, Command: "echo hello; exit 4"}))
	require.NoError(t, err)
	out, end := collectRunShell(t, run)
	assert.Equal(t, "hello\n", out)
	require.NotNil(t, end)
	assert.EqualValues(t, 4, end.ExitCode)
	assert.Empty(t, end.Error)

	emptyRun, err := w.RunShell(ctx, connect.NewRequest(&pb.RunShellRequest{Workspace: dir, Command: "   "}))
	require.NoError(t, err)
	_, emptyEnd := collectRunShell(t, emptyRun)
	require.NotNil(t, emptyEnd)
	assert.Contains(t, emptyEnd.Error, "no command")
}

func TestWorkspaceHandlers(t *testing.T) {
	search := searxng(t)
	c, _ := serveEvery(t, func(cfg *config.Config) {
		cfg.Web.Enabled, cfg.Web.SearchProvider, cfg.Web.SearchURL, cfg.Web.AllowPrivate = true, "searxng", search, true
		cfg.Hooks.PromptSubmit = []config.HookConfig{{Command: "true"}}
	})
	w := c.workspaces
	dir := t.TempDir()

	t.Run("agents and models", func(t *testing.T) { assertWorkspaceAgentsAndModels(t, w, dir) })
	t.Run("settings and rules", func(t *testing.T) { assertWorkspaceSettingsAndRules(t, w, dir) })
	t.Run("skills, memory and locales", func(t *testing.T) { assertWorkspaceSkillsMemoryAndImages(t, w, dir) })
	t.Run("images, search and tasks", func(t *testing.T) { assertWorkspaceImagesSearchTasksAndGit(t, w, dir) })
	t.Run("git", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("no git")
		}
		assert.Equal(t, "GIT_FAILED", reason(t, unary(w.GetDiff, &pb.GetDiffRequest{Workspace: dir, Git: true})), "not a repository")
		assert.Equal(t, "GIT_FAILED", reason(t, unary(w.GetDiff, &pb.GetDiffRequest{Workspace: dir, Scope: "branch"})), "branch diff on non-repository")
		_, err := w.GetDiff(context.Background(), connect.NewRequest(&pb.GetDiffRequest{Workspace: dir, Scope: "commit", Commit: "nonexistent"}))
		require.Error(t, err)
	})
}

// Without web access, the search handlers refuse with NO_FETCH.
func TestWebSearchNeedsFetch(t *testing.T) {
	c, _ := serveEvery(t, func(cfg *config.Config) { cfg.Web.Enabled = false })
	dir := t.TempDir()
	w := c.workspaces
	assert.Equal(t, "NO_FETCH", reason(t, unary(w.GetSearchProvider, &pb.GetSearchProviderRequest{Workspace: dir})))
	assert.Equal(t, "NO_FETCH", reason(t, unary(w.SearchWeb, &pb.SearchWebRequest{Workspace: dir, Terms: "x"})))
}

// Workspace search over the API: the status says what's indexed, a search
// finds the file with its line, Reindex scans again, and failures arrive
// as reasons.
func TestSearchOverTheAPI(t *testing.T) {
	c, _ := serve(t, nil)
	w := c.workspaces
	ctx := context.Background()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hangar.md"), []byte("# Hangar\n\nThe zeppelin docks here.\n"), 0o644))

	var status *pb.SearchStatus
	require.Eventually(t, func() bool {
		res, err := w.GetSearchStatus(ctx, connect.NewRequest(&pb.GetSearchStatusRequest{Workspace: dir}))
		require.NoError(t, err)
		status = res.Msg.Status
		return status.LastScan != nil && !status.Scanning
	}, 20*time.Second, 20*time.Millisecond)
	assert.True(t, status.Enabled)
	assert.Equal(t, int32(1), status.Items["files"])

	res, err := w.SearchWorkspace(ctx, connect.NewRequest(&pb.SearchWorkspaceRequest{Workspace: dir, Query: "zeppelin"}))
	require.NoError(t, err)
	require.Len(t, res.Msg.Hits, 1)
	hit := res.Msg.Hits[0]
	assert.Equal(t, "hangar.md", hit.Ref)
	assert.Equal(t, int32(3), hit.Line)
	assert.Contains(t, hit.Snippet, "The zeppelin docks here.")
	assert.Equal(t, []string{"files", "documents"}, res.Msg.Sources)

	_, err = w.Reindex(ctx, connect.NewRequest(&pb.ReindexRequest{Workspace: dir}))
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		req    *pb.SearchWorkspaceRequest
		code   connect.Code
		reason string
	}{
		"unknown source":  {&pb.SearchWorkspaceRequest{Workspace: dir, Query: "x", Sources: []string{"email"}}, connect.CodeInvalidArgument, "UNKNOWN_SEARCH_SOURCE"},
		"nothing to find": {&pb.SearchWorkspaceRequest{Workspace: dir, Query: " "}, connect.CodeInvalidArgument, "EMPTY_SEARCH"},
		"no embeddings":   {&pb.SearchWorkspaceRequest{Workspace: dir, Query: "x", Mode: "semantic"}, connect.CodeFailedPrecondition, "NO_EMBEDDINGS"},
		"unknown mode":    {&pb.SearchWorkspaceRequest{Workspace: dir, Query: "x", Mode: "psychic"}, connect.CodeInvalidArgument, "UNKNOWN_SEARCH_MODE"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := w.SearchWorkspace(ctx, connect.NewRequest(tc.req))
			code, info := errorReason(t, err)
			assert.Equal(t, tc.code, code)
			assert.Equal(t, tc.reason, info.Reason)
		})
	}
}

// With search off, searching and reindexing say so.
func TestSearchDisabledOverTheAPI(t *testing.T) {
	c, _ := serve(t, func(cfg *config.Config) { cfg.Search.Enabled = false })
	ctx := context.Background()
	dir := t.TempDir()
	_, err := c.workspaces.SearchWorkspace(ctx, connect.NewRequest(&pb.SearchWorkspaceRequest{Workspace: dir, Query: "x"}))
	_, info := errorReason(t, err)
	assert.Equal(t, "SEARCH_DISABLED", info.Reason)
	_, err = c.workspaces.Reindex(ctx, connect.NewRequest(&pb.ReindexRequest{Workspace: dir}))
	_, info = errorReason(t, err)
	assert.Equal(t, "SEARCH_DISABLED", info.Reason)
	st, err := c.workspaces.GetSearchStatus(ctx, connect.NewRequest(&pb.GetSearchStatusRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.False(t, st.Msg.Status.Enabled)
}

// The search calls refuse a workspace that isn't one.
func TestSearchInvalidWorkspace(t *testing.T) {
	c, _ := serve(t, nil)
	for name, call := range map[string]func() error{
		"search": func() error {
			return unary(c.workspaces.SearchWorkspace, &pb.SearchWorkspaceRequest{Workspace: "relative/dir", Query: "x"})
		},
		"status": func() error {
			return unary(c.workspaces.GetSearchStatus, &pb.GetSearchStatusRequest{Workspace: "relative/dir"})
		},
		"reindex": func() error { return unary(c.workspaces.Reindex, &pb.ReindexRequest{Workspace: "relative/dir"}) },
	} {
		assert.Error(t, call(), name)
	}
}
