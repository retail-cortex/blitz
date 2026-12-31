// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
	"google.golang.org/protobuf/types/known/durationpb"
)

// every is a client for each of the server's services.
type every struct {
	sessions   pb.SessionServiceClient
	workspaces pb.WorkspaceServiceClient
	workers    pb.WorkerServiceClient
	config     pb.ConfigServiceClient
	files      pb.FileServiceClient
}

// serveEvery starts a server that also runs workers, whose workspaces run
// on mock models answering with replies, and returns clients for every
// service. mutate adjusts each workspace's configuration.
func serveEvery(t *testing.T, mutate func(*config.Config), replies ...*genai.Content) (every, *Server) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("MODENV_PREFIX", "")
	t.Chdir(t.TempDir())
	store, err := workers.OpenStore(filepath.Join(t.TempDir(), "workers.json"))
	require.NoError(t, err)
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		cfg.Images.Dir = t.TempDir()
		if mutate != nil {
			mutate(cfg)
		}
		return engine.Open(ctx, cfg, engine.Options{
			Model:   runtime.NewMockLLM("gemini-3.8-flash", replies...),
			Workers: store,
			NewModel: func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
				_, name := runtime.ParseModelRef(ref, "")
				return runtime.NewMockLLM(name), nil
			},
		})
	}, WithScheduler(SchedulerConfig{Store: store, Runs: workers.OpenRunLog(filepath.Join(t.TempDir(), "worker-runs")), Rescan: time.Hour}))
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	hc := http.DefaultClient
	return every{
		sessions:   pb.NewSessionServiceClient(hc, srv.URL),
		workspaces: pb.NewWorkspaceServiceClient(hc, srv.URL),
		workers:    pb.NewWorkerServiceClient(hc, srv.URL),
		config:     pb.NewConfigServiceClient(hc, srv.URL),
		files:      pb.NewFileServiceClient(hc, srv.URL),
	}, s
}

// unary calls a unary RPC and returns its error.
func unary[Req, Res any](call func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error), msg *Req) error {
	_, err := call(context.Background(), connect.NewRequest(msg))
	return err
}

// streamErr reads a server stream to its end and returns its error.
func streamErr[Res any](stream *connect.ServerStreamForClient[Res], err error) error {
	if err != nil {
		return err
	}
	defer stream.Close()
	for stream.Receive() {
	}
	return stream.Err()
}

// reason is a failed call's ErrorInfo reason.
func reason(t *testing.T, err error) string {
	t.Helper()
	_, info := errorReason(t, err)
	return info.Reason
}

func assertInvalidWorkspaceCalls(t *testing.T, ws string, calls map[string]func() error) {
	t.Helper()
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			code, info := errorReason(t, call())
			assert.Equal(t, connect.CodeInvalidArgument, code)
			assert.Equal(t, "INVALID_WORKSPACE", info.Reason)
			assert.Equal(t, ws, info.Metadata["workspace"])
		})
	}
}

func relativeWorkspaceSessionCalls(s pb.SessionServiceClient, ws string) map[string]func() error {
	ctx := context.Background()
	return map[string]func() error{
		"ListSessions":           func() error { return unary(s.ListSessions, &pb.ListSessionsRequest{Workspace: ws}) },
		"GetActiveSession":       func() error { return unary(s.GetActiveSession, &pb.GetActiveSessionRequest{Workspace: ws}) },
		"NewSession":             func() error { return unary(s.NewSession, &pb.NewSessionRequest{Workspace: ws}) },
		"OpenSession":            func() error { return unary(s.OpenSession, &pb.OpenSessionRequest{Workspace: ws}) },
		"LoadSession":            func() error { return unary(s.LoadSession, &pb.LoadSessionRequest{Workspace: ws}) },
		"SaveSnapshot":           func() error { return unary(s.SaveSnapshot, &pb.SaveSnapshotRequest{Workspace: ws}) },
		"MoveSession":            func() error { return unary(s.MoveSession, &pb.MoveSessionRequest{Workspace: ws}) },
		"UpdateSessionLifecycle": func() error { return unary(s.UpdateSessionLifecycle, &pb.UpdateSessionLifecycleRequest{Workspace: ws}) },
		"RenameSession":          func() error { return unary(s.RenameSession, &pb.RenameSessionRequest{Workspace: ws}) },
		"DeleteSession":          func() error { return unary(s.DeleteSession, &pb.DeleteSessionRequest{Workspace: ws}) },
		"ForkSession":            func() error { return unary(s.ForkSession, &pb.ForkSessionRequest{Workspace: ws}) },
		"ExportSession":          func() error { return unary(s.ExportSession, &pb.ExportSessionRequest{Workspace: ws}) },
		"Steer":                  func() error { return unary(s.Steer, &pb.SteerRequest{Workspace: ws}) },
		"GetUsage":               func() error { return unary(s.GetUsage, &pb.GetUsageRequest{Workspace: ws}) },
		"Compact":                func() error { return unary(s.Compact, &pb.CompactRequest{Workspace: ws}) },
		"SetGoal":                func() error { return unary(s.SetGoal, &pb.SetGoalRequest{Workspace: ws}) },
		"GetGoal":                func() error { return unary(s.GetGoal, &pb.GetGoalRequest{Workspace: ws}) },
		"ClearGoal":              func() error { return unary(s.ClearGoal, &pb.ClearGoalRequest{Workspace: ws}) },
		"SearchSession":          func() error { return unary(s.SearchSession, &pb.SearchSessionRequest{Workspace: ws}) },
		"ListRewindPoints":       func() error { return unary(s.ListRewindPoints, &pb.ListRewindPointsRequest{Workspace: ws}) },
		"Rewind":                 func() error { return unary(s.Rewind, &pb.RewindRequest{Workspace: ws}) },
		"StartBackground":        func() error { return unary(s.StartBackground, &pb.StartBackgroundRequest{Workspace: ws}) },
		"RunTurn": func() error {
			return streamErr(s.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{Workspace: ws, Turn: &pb.Turn{Text: "hi"}})))
		},
	}
}

func relativeWorkspaceCoreCalls(w pb.WorkspaceServiceClient, ws string) map[string]func() error {
	ctx := context.Background()
	return map[string]func() error{
		"GetSandbox":       func() error { return unary(w.GetSandbox, &pb.GetSandboxRequest{Workspace: ws}) },
		"ListExternalDirs": func() error { return unary(w.ListExternalDirs, &pb.ListExternalDirsRequest{Workspace: ws}) },
		"AddExternalDir": func() error {
			return unary(w.AddExternalDir, &pb.AddExternalDirRequest{Workspace: ws, Path: os.TempDir(), Mode: pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_ONLY})
		},
		"UpdateExternalDir": func() error {
			return unary(w.UpdateExternalDir, &pb.UpdateExternalDirRequest{Workspace: ws, Path: os.TempDir(), Mode: pb.ExternalDirMode_EXTERNAL_DIR_MODE_READ_WRITE})
		},
		"RemoveExternalDir": func() error {
			return unary(w.RemoveExternalDir, &pb.RemoveExternalDirRequest{Workspace: ws, Path: os.TempDir()})
		},
		"SetAgent":             func() error { return unary(w.SetAgent, &pb.SetAgentRequest{Workspace: ws}) },
		"GetModel":             func() error { return unary(w.GetModel, &pb.GetModelRequest{Workspace: ws}) },
		"SetModel":             func() error { return unary(w.SetModel, &pb.SetModelRequest{Workspace: ws}) },
		"PinModel":             func() error { return unary(w.PinModel, &pb.PinModelRequest{Workspace: ws}) },
		"UnpinModel":           func() error { return unary(w.UnpinModel, &pb.UnpinModelRequest{Workspace: ws}) },
		"GetModelSettings":     func() error { return unary(w.GetModelSettings, &pb.GetModelSettingsRequest{Workspace: ws}) },
		"UpdateModelSettings":  func() error { return unary(w.UpdateModelSettings, &pb.UpdateModelSettingsRequest{Workspace: ws}) },
		"GetSettings":          func() error { return unary(w.GetSettings, &pb.GetSettingsRequest{Workspace: ws}) },
		"ListCommands":         func() error { return unary(w.ListCommands, &pb.ListCommandsRequest{Workspace: ws}) },
		"ListPermissionRules":  func() error { return unary(w.ListPermissionRules, &pb.ListPermissionRulesRequest{Workspace: ws}) },
		"AddPermissionRule":    func() error { return unary(w.AddPermissionRule, &pb.AddPermissionRuleRequest{Workspace: ws}) },
		"RemovePermissionRule": func() error { return unary(w.RemovePermissionRule, &pb.RemovePermissionRuleRequest{Workspace: ws}) },
		"SetPermissionMode":    func() error { return unary(w.SetPermissionMode, &pb.SetPermissionModeRequest{Workspace: ws}) },
		"SetSetting":           func() error { return unary(w.SetSetting, &pb.SetSettingRequest{Workspace: ws}) },
		"ListSkills":           func() error { return unary(w.ListSkills, &pb.ListSkillsRequest{Workspace: ws}) },
		"GetSkill":             func() error { return unary(w.GetSkill, &pb.GetSkillRequest{Workspace: ws}) },
		"ListEnvs":             func() error { return unary(w.ListEnvs, &pb.ListEnvsRequest{Workspace: ws}) },
		"RemoveEnv":            func() error { return unary(w.RemoveEnv, &pb.RemoveEnvRequest{Workspace: ws}) },
		"PruneEnvs":            func() error { return unary(w.PruneEnvs, &pb.PruneEnvsRequest{Workspace: ws}) },
		"ListMCPServers":       func() error { return unary(w.ListMCPServers, &pb.ListMCPServersRequest{Workspace: ws}) },
		"ListTools":            func() error { return unary(w.ListTools, &pb.ListToolsRequest{Workspace: ws}) },
		"ReloadMemory":         func() error { return unary(w.ReloadMemory, &pb.ReloadMemoryRequest{Workspace: ws}) },
		"ReloadAgentFiles":     func() error { return unary(w.ReloadAgentFiles, &pb.ReloadAgentFilesRequest{Workspace: ws}) },
		"AddMemory":            func() error { return unary(w.AddMemory, &pb.AddMemoryRequest{Workspace: ws}) },
		"ListLocales":          func() error { return unary(w.ListLocales, &pb.ListLocalesRequest{Workspace: ws}) },
		"SetLocale":            func() error { return unary(w.SetLocale, &pb.SetLocaleRequest{Workspace: ws}) },
		"ListCheckpoints":      func() error { return unary(w.ListCheckpoints, &pb.ListCheckpointsRequest{Workspace: ws}) },
		"Undo":                 func() error { return unary(w.Undo, &pb.UndoRequest{Workspace: ws}) },
		"GetDiff":              func() error { return unary(w.GetDiff, &pb.GetDiffRequest{Workspace: ws}) },
		"ListApprovals":        func() error { return unary(w.ListApprovals, &pb.ListApprovalsRequest{Workspace: ws}) },
		"RevokeApprovals":      func() error { return unary(w.RevokeApprovals, &pb.RevokeApprovalsRequest{Workspace: ws}) },
		"ListProcesses":        func() error { return unary(w.ListProcesses, &pb.ListProcessesRequest{Workspace: ws}) },
		"GetProcessOutput":     func() error { return unary(w.GetProcessOutput, &pb.GetProcessOutputRequest{Workspace: ws}) },
		"KillProcess":          func() error { return unary(w.KillProcess, &pb.KillProcessRequest{Workspace: ws}) },
		"AuditShell":           func() error { return unary(w.AuditShell, &pb.AuditShellRequest{Workspace: ws}) },
		"RunShell": func() error {
			return streamErr(w.RunShell(ctx, connect.NewRequest(&pb.RunShellRequest{Workspace: ws, Command: "true"})))
		},
		"LoadImage":          func() error { return unary(w.LoadImage, &pb.LoadImageRequest{Workspace: ws}) },
		"AddImage":           func() error { return unary(w.AddImage, &pb.AddImageRequest{Workspace: ws}) },
		"GetSearchProvider":  func() error { return unary(w.GetSearchProvider, &pb.GetSearchProviderRequest{Workspace: ws}) },
		"SearchWeb":          func() error { return unary(w.SearchWeb, &pb.SearchWebRequest{Workspace: ws}) },
		"GetProjectSettings": func() error { return unary(w.GetProjectSettings, &pb.GetProjectSettingsRequest{Workspace: ws}) },
		"TrustProject":       func() error { return unary(w.TrustProject, &pb.TrustProjectRequest{Workspace: ws}) },
		"TakeProcessNotices": func() error { return unary(w.TakeProcessNotices, &pb.TakeProcessNoticesRequest{Workspace: ws}) },
		"ListStyles":         func() error { return unary(w.ListStyles, &pb.ListStylesRequest{Workspace: ws}) },
		"ListHooks":          func() error { return unary(w.ListHooks, &pb.ListHooksRequest{Workspace: ws}) },
		"ListNotes":          func() error { return unary(w.ListNotes, &pb.ListNotesRequest{Workspace: ws}) },
		"ForgetNote":         func() error { return unary(w.ForgetNote, &pb.ForgetNoteRequest{Workspace: ws}) },
		"GetReflection":      func() error { return unary(w.GetReflection, &pb.GetReflectionRequest{Workspace: ws}) },
		"ListTasks":          func() error { return unary(w.ListTasks, &pb.ListTasksRequest{Workspace: ws}) },
		"GetTask":            func() error { return unary(w.GetTask, &pb.GetTaskRequest{Workspace: ws}) },
		"StopTask":           func() error { return unary(w.StopTask, &pb.StopTaskRequest{Workspace: ws}) },
		"ListTaskRequests":   func() error { return unary(w.ListTaskRequests, &pb.ListTaskRequestsRequest{Workspace: ws}) },
		"GetGitStatus":       func() error { return unary(w.GetGitStatus, &pb.GetGitStatusRequest{Workspace: ws}) },
		"InitGitRepo":        func() error { return unary(w.InitGitRepo, &pb.InitGitRepoRequest{Workspace: ws}) },
		"InstallSecretHook":  func() error { return unary(w.InstallSecretHook, &pb.InstallSecretHookRequest{Workspace: ws}) },
		"CloseWorkspace":     func() error { return unary(w.CloseWorkspace, &pb.CloseWorkspaceRequest{Workspace: ws}) },
		"WatchTasks": func() error {
			return streamErr(w.WatchTasks(ctx, connect.NewRequest(&pb.WatchTasksRequest{Workspace: ws})))
		},
	}
}

func relativeWorkspaceExtendedCalls(w pb.WorkspaceServiceClient, wk pb.WorkerServiceClient, f pb.FileServiceClient, ws string) map[string]func() error {
	ctx := context.Background()
	return map[string]func() error{
		"ListWorkers":         func() error { return unary(wk.ListWorkers, &pb.ListWorkersRequest{Workspace: ws}) },
		"CreateWorker":        func() error { return unary(wk.CreateWorker, &pb.CreateWorkerRequest{Workspace: ws}) },
		"GetWorkerSpec":       func() error { return unary(wk.GetWorkerSpec, &pb.GetWorkerSpecRequest{Workspace: ws}) },
		"UpdateWorker":        func() error { return unary(wk.UpdateWorker, &pb.UpdateWorkerRequest{Workspace: ws}) },
		"EnableWorker":        func() error { return unary(wk.EnableWorker, &pb.EnableWorkerRequest{Workspace: ws}) },
		"DisableWorker":       func() error { return unary(wk.DisableWorker, &pb.DisableWorkerRequest{Workspace: ws}) },
		"DeleteWorker":        func() error { return unary(wk.DeleteWorker, &pb.DeleteWorkerRequest{Workspace: ws}) },
		"RunWorker":           func() error { return unary(wk.RunWorker, &pb.RunWorkerRequest{Workspace: ws}) },
		"ListWorkerRuns":      func() error { return unary(wk.ListWorkerRuns, &pb.ListWorkerRunsRequest{Workspace: ws}) },
		"UndoWorkerRun":       func() error { return unary(wk.UndoWorkerRun, &pb.UndoWorkerRunRequest{Workspace: ws}) },
		"MoveWorkerToService": func() error { return unary(wk.MoveWorkerToService, &pb.MoveWorkerToServiceRequest{Workspace: ws}) },

		"ListAgentFiles": func() error {
			return unary(w.ListAgentFiles, &pb.ListAgentFilesRequest{Workspace: ws, Scope: pb.AgentScope_AGENT_SCOPE_WORKSPACE})
		},
		"SaveAgentFile": func() error {
			return unary(w.SaveAgentFile, &pb.SaveAgentFileRequest{Workspace: ws, Scope: pb.AgentScope_AGENT_SCOPE_WORKSPACE})
		},
		"DeleteAgentFile": func() error {
			return unary(w.DeleteAgentFile, &pb.DeleteAgentFileRequest{Workspace: ws, Scope: pb.AgentScope_AGENT_SCOPE_WORKSPACE})
		},
		"ListDataConnections": func() error { return unary(w.ListDataConnections, &pb.ListDataConnectionsRequest{Workspace: ws}) },
		"AnswerCompose":       func() error { return unary(w.AnswerCompose, &pb.AnswerComposeRequest{Workspace: ws}) },
		"DropCompose":         func() error { return unary(w.DropCompose, &pb.DropComposeRequest{Workspace: ws}) },
		"RunBlitzCommand":     func() error { return unary(w.RunBlitzCommand, &pb.RunBlitzCommandRequest{Workspace: ws}) },
		"StopEvalRun":         func() error { return unary(w.StopEvalRun, &pb.StopEvalRunRequest{Workspace: ws}) },
		"StartHealthCheck":    func() error { return unary(w.StartHealthCheck, &pb.StartHealthCheckRequest{Workspace: ws}) },
		"RestartMCPServer":    func() error { return unary(w.RestartMCPServer, &pb.RestartMCPServerRequest{Workspace: ws}) },
		"DraftManifest":       func() error { return unary(w.DraftManifest, &pb.DraftManifestRequest{Workspace: ws}) },
		"ListSkillScenarios":  func() error { return unary(w.ListSkillScenarios, &pb.ListSkillScenariosRequest{Workspace: ws}) },
		"SaveSkillScenario":   func() error { return unary(w.SaveSkillScenario, &pb.SaveSkillScenarioRequest{Workspace: ws}) },
		"DeleteSkillScenario": func() error { return unary(w.DeleteSkillScenario, &pb.DeleteSkillScenarioRequest{Workspace: ws}) },
		"TrySkill":            func() error { return unary(w.TrySkill, &pb.TrySkillRequest{Workspace: ws}) },
		"ReadStoredFile":      func() error { return unary(w.ReadStoredFile, &pb.ReadStoredFileRequest{Workspace: ws}) },
		"ForgetProjectTrust":  func() error { return unary(w.ForgetProjectTrust, &pb.ForgetProjectTrustRequest{Workspace: ws}) },
		"SwitchBranch":        func() error { return unary(w.SwitchBranch, &pb.SwitchBranchRequest{Workspace: ws}) },
		"CreateBranch":        func() error { return unary(w.CreateBranch, &pb.CreateBranchRequest{Workspace: ws}) },
		"MergeBranch":         func() error { return unary(w.MergeBranch, &pb.MergeBranchRequest{Workspace: ws}) },
		"WatchEvalRun": func() error {
			return streamErr(w.WatchEvalRun(ctx, connect.NewRequest(&pb.WatchEvalRunRequest{Workspace: ws})))
		},
		"WatchWorkspaceHealth": func() error {
			return streamErr(w.WatchWorkspaceHealth(ctx, connect.NewRequest(&pb.WatchWorkspaceHealthRequest{Workspace: ws})))
		},
		"CheckWorkspaceHealth": func() error {
			return streamErr(w.CheckWorkspaceHealth(ctx, connect.NewRequest(&pb.CheckWorkspaceHealthRequest{Workspace: ws})))
		},

		"ListDir":         func() error { return unary(f.ListDir, &pb.ListDirRequest{Workspace: ws}) },
		"ReadFile":        func() error { return unary(f.ReadFile, &pb.ReadFileRequest{Workspace: ws}) },
		"ReadPreview":     func() error { return unary(f.ReadPreview, &pb.ReadPreviewRequest{Workspace: ws}) },
		"WriteFile":       func() error { return unary(f.WriteFile, &pb.WriteFileRequest{Workspace: ws}) },
		"WriteBinaryFile": func() error { return unary(f.WriteBinaryFile, &pb.WriteBinaryFileRequest{Workspace: ws}) },
		"CreateFolder":    func() error { return unary(f.CreateFolder, &pb.CreateFolderRequest{Workspace: ws}) },
		"RenameFile":      func() error { return unary(f.RenameFile, &pb.RenameFileRequest{Workspace: ws}) },
		"DeleteFile":      func() error { return unary(f.DeleteFile, &pb.DeleteFileRequest{Workspace: ws}) },
		"RestoreFile":     func() error { return unary(f.RestoreFile, &pb.RestoreFileRequest{Workspace: ws}) },
		"CopyFile":        func() error { return unary(f.CopyFile, &pb.CopyFileRequest{Workspace: ws}) },
		"GitFileAction": func() error {
			return unary(f.GitFileAction, &pb.GitFileActionRequest{Workspace: ws, Path: "x", Action: pb.GitAction_GIT_ACTION_STAGE})
		},
		"GetFileHistory":      func() error { return unary(f.GetFileHistory, &pb.GetFileHistoryRequest{Workspace: ws}) },
		"GetFileRevisionDiff": func() error { return unary(f.GetFileRevisionDiff, &pb.GetFileRevisionDiffRequest{Workspace: ws}) },
		"RestoreFileRevision": func() error { return unary(f.RestoreFileRevision, &pb.RestoreFileRevisionRequest{Workspace: ws}) },
		"RenderDocx":          func() error { return unary(f.RenderDocx, &pb.RenderDocxRequest{Workspace: ws}) },
		"FindFiles":           func() error { return unary(f.FindFiles, &pb.FindFilesRequest{Workspace: ws}) },
		"StatFiles":           func() error { return unary(f.StatFiles, &pb.StatFilesRequest{Workspace: ws}) },
		"WatchFiles": func() error {
			return streamErr(f.WatchFiles(ctx, connect.NewRequest(&pb.WatchFilesRequest{Workspace: ws})))
		},
	}
}

// Every handler that works in a workspace refuses one that isn't an
// absolute directory, as INVALID_WORKSPACE, before doing anything.
func TestEveryHandlerRefusesARelativeWorkspace(t *testing.T) {
	c, _ := serveEvery(t, nil)
	const ws = "relative/dir"
	assertInvalidWorkspaceCalls(t, ws, relativeWorkspaceSessionCalls(c.sessions, ws))
	assertInvalidWorkspaceCalls(t, ws, relativeWorkspaceCoreCalls(c.workspaces, ws))
	assertInvalidWorkspaceCalls(t, ws, relativeWorkspaceExtendedCalls(c.workspaces, c.workers, c.files, ws))
}

// The settings handlers refuse a workspace that isn't an absolute
// directory as an invalid argument.
func TestConfigHandlersRefuseARelativeWorkspace(t *testing.T) {
	c, _ := serveEvery(t, nil)
	const ws = "relative/dir"
	cf := c.config
	for name, call := range map[string]func() error{
		"DescribeConfig":      func() error { return unary(cf.DescribeConfig, &pb.DescribeConfigRequest{Workspace: ws}) },
		"SetApiKey":           func() error { return unary(cf.SetApiKey, &pb.SetApiKeyRequest{Workspace: ws}) },
		"RemoveApiKey":        func() error { return unary(cf.RemoveApiKey, &pb.RemoveApiKeyRequest{Workspace: ws}) },
		"SecureApiKey":        func() error { return unary(cf.SecureApiKey, &pb.SecureApiKeyRequest{Workspace: ws}) },
		"SetConfigValue":      func() error { return unary(cf.SetConfigValue, &pb.SetConfigValueRequest{Workspace: ws}) },
		"SetProvider":         func() error { return unary(cf.SetProvider, &pb.SetProviderRequest{Workspace: ws}) },
		"DescribePermissions": func() error { return unary(cf.DescribePermissions, &pb.DescribePermissionsRequest{Workspace: ws}) },
		"AddPermission":       func() error { return unary(cf.AddPermission, &pb.AddPermissionRequest{Workspace: ws}) },
		"RemovePermission":    func() error { return unary(cf.RemovePermission, &pb.RemovePermissionRequest{Workspace: ws}) },
		"SetReadOnlyDefaults": func() error { return unary(cf.SetReadOnlyDefaults, &pb.SetReadOnlyDefaultsRequest{Workspace: ws}) },
		"GetConfigFile":       func() error { return unary(cf.GetConfigFile, &pb.GetConfigFileRequest{Workspace: ws}) },
		"SaveConfigFile":      func() error { return unary(cf.SaveConfigFile, &pb.SaveConfigFileRequest{Workspace: ws}) },
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(call()))
		})
	}
}

// Without a scheduler, the worker handlers that need one refuse with
// NO_SCHEDULER.
func TestWorkerHandlersNeedAScheduler(t *testing.T) {
	_, s := serve(t, nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	wk := pb.NewWorkerServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()
	dir := t.TempDir()
	for name, call := range map[string]func() error{
		"ListWorkers":    func() error { return unary(wk.ListWorkers, &pb.ListWorkersRequest{Workspace: dir}) },
		"EnableWorker":   func() error { return unary(wk.EnableWorker, &pb.EnableWorkerRequest{Workspace: dir}) },
		"DisableWorker":  func() error { return unary(wk.DisableWorker, &pb.DisableWorkerRequest{Workspace: dir}) },
		"RunWorker":      func() error { return unary(wk.RunWorker, &pb.RunWorkerRequest{Workspace: dir}) },
		"ListWorkerRuns": func() error { return unary(wk.ListWorkerRuns, &pb.ListWorkerRunsRequest{Workspace: dir}) },
		"GetWorkerRun":   func() error { return unary(wk.GetWorkerRun, &pb.GetWorkerRunRequest{RunId: "x"}) },
		"ListAllWorkers": func() error { return unary(wk.ListAllWorkers, &pb.ListAllWorkersRequest{}) },
		"ForgetWorkspaceWorkers": func() error {
			return unary(wk.ForgetWorkspaceWorkers, &pb.ForgetWorkspaceWorkersRequest{Workspace: dir})
		},
		"WatchWorkerRun": func() error {
			return streamErr(wk.WatchWorkerRun(ctx, connect.NewRequest(&pb.WatchWorkerRunRequest{RunId: "x"})))
		},
	} {
		t.Run(name, func(t *testing.T) {
			code, info := errorReason(t, call())
			assert.Equal(t, connect.CodeFailedPrecondition, code)
			assert.Equal(t, "NO_SCHEDULER", info.Reason)
		})
	}
}

func assertSessionHandlersWithoutSession(t *testing.T, s pb.SessionServiceClient, dir string) {
	t.Helper()
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"GetUsage":      func() error { return unary(s.GetUsage, &pb.GetUsageRequest{Workspace: dir}) },
		"Compact":       func() error { return unary(s.Compact, &pb.CompactRequest{Workspace: dir}) },
		"SetGoal":       func() error { return unary(s.SetGoal, &pb.SetGoalRequest{Workspace: dir, Condition: "tests pass"}) },
		"GetGoal":       func() error { return unary(s.GetGoal, &pb.GetGoalRequest{Workspace: dir}) },
		"ClearGoal":     func() error { return unary(s.ClearGoal, &pb.ClearGoalRequest{Workspace: dir}) },
		"RenameSession": func() error { return unary(s.RenameSession, &pb.RenameSessionRequest{Workspace: dir, Title: "t"}) },
		"ForkSession":   func() error { return unary(s.ForkSession, &pb.ForkSessionRequest{Workspace: dir}) },
		"ExportSession": func() error { return unary(s.ExportSession, &pb.ExportSessionRequest{Workspace: dir}) },
		"Rewinds":       func() error { return unary(s.ListRewindPoints, &pb.ListRewindPointsRequest{Workspace: dir}) },
		"Rewind":        func() error { return unary(s.Rewind, &pb.RewindRequest{Workspace: dir, Mode: "conversation"}) },
	} {
		t.Run("no session/"+name, func(t *testing.T) {
			assert.Equal(t, "NO_ACTIVE_SESSION", reason(t, call()))
		})
	}
	active, err := s.GetActiveSession(ctx, connect.NewRequest(&pb.GetActiveSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Nil(t, active.Msg.Session, "a session before any was opened")
	assert.Equal(t, "SESSION_NOT_FOUND", reason(t, unary(s.LoadSession, &pb.LoadSessionRequest{Workspace: dir, Ref: "nope"})))
	assert.Equal(t, "RESUME_FAILED", reason(t, unary(s.OpenSession, &pb.OpenSessionRequest{Workspace: dir, Resume: "nope"})))
	assert.Equal(t, "INVALID_TURN", reason(t, streamErr(s.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{Workspace: dir})))))
}

func assertSessionModelOptimizerAndTiers(t *testing.T, s pb.SessionServiceClient, dir, id string) {
	t.Helper()
	ctx := context.Background()

	// The conversation's own model (spec_056 CA-100, CA-101, CA-130).
	preview, err := s.PreviewSessionModel(ctx, connect.NewRequest(&pb.PreviewSessionModelRequest{Workspace: dir, SessionId: id, Model: "other-model"}))
	require.NoError(t, err)
	assert.Equal(t, "other-model", preview.Msg.Preview.Model)
	onModel, err := s.SetSessionModel(ctx, connect.NewRequest(&pb.SetSessionModelRequest{Workspace: dir, SessionId: id, Model: "other-model"}))
	require.NoError(t, err)
	assert.Equal(t, "other-model", onModel.Msg.Preview.Model)
	reloaded, err := s.LoadSession(ctx, connect.NewRequest(&pb.LoadSessionRequest{Workspace: dir, Ref: id}))
	require.NoError(t, err)
	assert.Equal(t, "other-model", reloaded.Msg.Session.Model)
	assert.Equal(t, "SESSION_NOT_FOUND", reason(t, unary(s.SetSessionModel, &pb.SetSessionModelRequest{Workspace: dir, SessionId: "../nope", Model: "x"})))
	assert.Equal(t, "SESSION_NOT_FOUND", reason(t, unary(s.SetSessionModel, &pb.SetSessionModelRequest{Workspace: dir, SessionId: "session-20200101-000000-00000000", Model: "x"})))
	_, err = s.SetSessionModel(ctx, connect.NewRequest(&pb.SetSessionModelRequest{Workspace: dir, SessionId: id}))
	require.NoError(t, err, "back to the workspace's model")
	assert.Equal(t, "SESSION_NOT_FOUND", reason(t, unary(s.PreviewSessionModel, &pb.PreviewSessionModelRequest{Workspace: dir, SessionId: "../nope", Model: "x"})))
	assert.Equal(t, "INVALID_WORKSPACE", reason(t, unary(s.SetSessionModel, &pb.SetSessionModelRequest{Workspace: "relative", SessionId: id, Model: "x"})))
	assert.Equal(t, "INVALID_WORKSPACE", reason(t, unary(s.PreviewSessionModel, &pb.PreviewSessionModelRequest{Workspace: "relative", SessionId: id, Model: "x"})))

	// The conversation's optimizer (.agents/specs/008 OPT-09).
	opt, err := s.SetSessionOptimizer(ctx, connect.NewRequest(&pb.SetSessionOptimizerRequest{Workspace: dir, SessionId: id, Settings: &pb.OptimizerSettings{Enabled: true, Mode: "coding", StripFiller: true}}))
	require.NoError(t, err)
	assert.Equal(t, int32(2000), opt.Msg.Settings.MaxToolTokens, "returned resolved")
	gotOpt, err := s.GetSessionOptimizer(ctx, connect.NewRequest(&pb.GetSessionOptimizerRequest{Workspace: dir, SessionId: id}))
	require.NoError(t, err)
	assert.True(t, gotOpt.Msg.Settings.Enabled)
	assert.Equal(t, "coding", gotOpt.Msg.Settings.Mode)
	assert.Equal(t, "INVALID_SETTING", reason(t, unary(s.SetSessionOptimizer, &pb.SetSessionOptimizerRequest{Workspace: dir, SessionId: id, Settings: &pb.OptimizerSettings{Mode: "bogus"}})))
	assert.Equal(t, "SESSION_NOT_FOUND", reason(t, unary(s.GetSessionOptimizer, &pb.GetSessionOptimizerRequest{Workspace: dir, SessionId: "../nope"})))
	assert.Equal(t, "INVALID_WORKSPACE", reason(t, unary(s.GetSessionOptimizer, &pb.GetSessionOptimizerRequest{Workspace: "relative", SessionId: id})))
	assert.Equal(t, "INVALID_WORKSPACE", reason(t, unary(s.SetSessionOptimizer, &pb.SetSessionOptimizerRequest{Workspace: "relative", SessionId: id})))

	// The conversation's model tiering (.agents/specs/009 TIER-10, TIER-12).
	tr, err := s.SetSessionTiers(ctx, connect.NewRequest(&pb.SetSessionTiersRequest{
		Workspace: dir,
		SessionId: id,
		Settings: &pb.TierSettings{
			Enabled: true, Lightweight: "gpt-5-mini", Frontier: "gpt-5.4-pro",
			Escalate: true, EdgeCompress: true, VerifyDiff: true, DynamicEffort: true,
		},
	}))
	require.NoError(t, err)
	assert.Equal(t, int32(2), tr.Msg.Settings.EscalateAfterFailures, "returned resolved")
	assert.Equal(t, int32(60), tr.Msg.Settings.EscalateBudgetPct)
	assert.Equal(t, int32(16384), tr.Msg.Settings.EdgeCompressBytes)
	assert.True(t, tr.Msg.Settings.DynamicEffort)
	gotTiers, err := s.GetSessionTiers(ctx, connect.NewRequest(&pb.GetSessionTiersRequest{Workspace: dir, SessionId: id}))
	require.NoError(t, err)
	assert.True(t, gotTiers.Msg.Settings.Enabled)
	assert.Equal(t, "gpt-5-mini", gotTiers.Msg.Settings.Lightweight)
	assert.Equal(t, "gpt-5.4-pro", gotTiers.Msg.Settings.Frontier)
	assert.True(t, gotTiers.Msg.Settings.EdgeCompress)
	assert.True(t, gotTiers.Msg.Settings.VerifyDiff)
	assert.True(t, gotTiers.Msg.Settings.DynamicEffort)
	assert.Equal(t, "INVALID_SETTING", reason(t, unary(s.SetSessionTiers, &pb.SetSessionTiersRequest{Workspace: dir, SessionId: id, Settings: &pb.TierSettings{EscalateBudgetPct: 150}})))
	assert.Equal(t, "SESSION_NOT_FOUND", reason(t, unary(s.GetSessionTiers, &pb.GetSessionTiersRequest{Workspace: dir, SessionId: "../nope"})))
	assert.Equal(t, "INVALID_WORKSPACE", reason(t, unary(s.GetSessionTiers, &pb.GetSessionTiersRequest{Workspace: "relative", SessionId: id})))
	assert.Equal(t, "INVALID_WORKSPACE", reason(t, unary(s.SetSessionTiers, &pb.SetSessionTiersRequest{Workspace: "relative", SessionId: id})))
}

func assertSessionExportUsageAndGoal(t *testing.T, s pb.SessionServiceClient, dir, id string) {
	t.Helper()
	ctx := context.Background()

	exported, err := s.ExportSession(ctx, connect.NewRequest(&pb.ExportSessionRequest{Workspace: dir, SessionId: id}))
	require.NoError(t, err)
	assert.Contains(t, exported.Msg.Markdown, "first answer")
	assert.Contains(t, exported.Msg.Markdown, `<added-content kind="web_page" url="http://localhost:3000/" title="Home">`, "the added page, as the agent had it")

	usage, err := s.GetUsage(ctx, connect.NewRequest(&pb.GetUsageRequest{Workspace: dir, Parts: true}))
	require.NoError(t, err)
	assert.NotEmpty(t, usage.Msg.Parts, "context parts")
	require.NotEmpty(t, usage.Msg.ByModel)
	require.NotEmpty(t, usage.Msg.ByPurpose)
	assert.Equal(t, "turn", usage.Msg.ByPurpose[0].Name)
	assert.Empty(t, usage.Msg.Calls, "calls only when asked")

	ledger, err := s.GetUsage(ctx, connect.NewRequest(&pb.GetUsageRequest{Workspace: dir, Calls: true, SessionId: id}))
	require.NoError(t, err)
	require.Len(t, ledger.Msg.Calls, int(usage.Msg.Usage.Calls))
	assert.Equal(t, "turn", ledger.Msg.Calls[0].Purpose)
	assert.NotNil(t, ledger.Msg.Calls[0].Time)
	assert.Equal(t, usage.Msg.Usage.Calls, ledger.Msg.Usage.Calls)
	assert.Equal(t, "SESSION_NOT_FOUND", reason(t, unary(s.GetUsage, &pb.GetUsageRequest{Workspace: dir, SessionId: "no-such-session"})))

	found, err := s.SearchSession(ctx, connect.NewRequest(&pb.SearchSessionRequest{Workspace: dir, Terms: "second"}))
	require.NoError(t, err)
	assert.Positive(t, found.Msg.Found, "search: %v", found.Msg)

	goal, err := s.SetGoal(ctx, connect.NewRequest(&pb.SetGoalRequest{Workspace: dir, Condition: "tests pass"}))
	require.NoError(t, err)
	assert.Equal(t, "tests pass", goal.Msg.Goal.Condition)
	got, err := s.GetGoal(ctx, connect.NewRequest(&pb.GetGoalRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, "tests pass", got.Msg.Goal.Condition)
	require.NoError(t, unary(s.ClearGoal, &pb.ClearGoalRequest{Workspace: dir}))
	assert.Equal(t, "NO_GOAL", reason(t, unary(s.GetGoal, &pb.GetGoalRequest{Workspace: dir})))
}

func assertSessionRewindForkMoveAndDelete(t *testing.T, s pb.SessionServiceClient, dir, id string) {
	t.Helper()
	ctx := context.Background()

	assert.Equal(t, "STEER_TOO_LATE", reason(t, unary(s.Steer, &pb.SteerRequest{Workspace: dir, SessionId: id, Text: "also"})))
	points, err := s.ListRewindPoints(ctx, connect.NewRequest(&pb.ListRewindPointsRequest{Workspace: dir}))
	require.NoError(t, err)
	require.Len(t, points.Msg.Points, 2)
	assert.Equal(t, "UNKNOWN_REWIND_MODE", reason(t, unary(s.Rewind, &pb.RewindRequest{Workspace: dir, Index: points.Msg.Points[1].Index, Mode: "sideways"})))
	rewound, err := s.Rewind(ctx, connect.NewRequest(&pb.RewindRequest{Workspace: dir, Index: points.Msg.Points[1].Index, Mode: "conversation"}))
	require.NoError(t, err)
	assert.Equal(t, "two\n[added: Home]", rewound.Msg.Prompt, "noted as images are")
	assert.NotNil(t, rewound.Msg.Compacted)

	forked, err := s.ForkSession(ctx, connect.NewRequest(&pb.ForkSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.NotEqual(t, id, forked.Msg.Session.Id, "a fork is a new session")
	moved, err := s.MoveSession(ctx, connect.NewRequest(&pb.MoveSessionRequest{Workspace: t.TempDir(), SessionId: id}))
	require.NoError(t, err)
	assert.Equal(t, id, moved.Msg.Session.Id)
	assert.NotEmpty(t, reason(t, unary(s.MoveSession, &pb.MoveSessionRequest{Workspace: dir, SessionId: "nope"})))
	assert.Equal(t, "NOTHING_TO_COMPACT", reason(t, unary(s.Compact, &pb.CompactRequest{Workspace: dir})))
	opened, err := s.OpenSession(ctx, connect.NewRequest(&pb.OpenSessionRequest{Workspace: dir, ContinueLatest: true}))
	require.NoError(t, err)
	assert.True(t, opened.Msg.Resumed)

	assert.Equal(t, "SESSION_OPEN", reason(t, unary(s.DeleteSession, &pb.DeleteSessionRequest{Workspace: dir, SessionId: opened.Msg.Session.Id})))
	assert.Equal(t, "SESSION_OPEN", reason(t, unary(s.DeleteSession, &pb.DeleteSessionRequest{Workspace: dir, SessionId: id})))
	_, err = s.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	require.NoError(t, unary(s.DeleteSession, &pb.DeleteSessionRequest{Workspace: dir, SessionId: forked.Msg.Session.Id}))
	list, err := s.ListSessions(ctx, connect.NewRequest(&pb.ListSessionsRequest{Workspace: dir, All: true}))
	require.NoError(t, err)
	for _, l := range list.Msg.Sessions {
		assert.NotEqual(t, forked.Msg.Session.Id, l.Id, "the deleted session is still listed")
	}
	assert.Equal(t, "SESSION_NOT_FOUND", reason(t, unary(s.DeleteSession, &pb.DeleteSessionRequest{Workspace: dir, SessionId: forked.Msg.Session.Id})))

	assert.Equal(t, "INVALID_DECISION", reason(t, unary(s.Approve, &pb.ApproveRequest{Workspace: dir, RequestId: "r"})))
	for _, ws := range []string{dir, "", "relative/dir"} {
		t.Run("unknown request in "+ws, func(t *testing.T) {
			assert.Equal(t, "UNKNOWN_REQUEST", reason(t, unary(s.Approve, &pb.ApproveRequest{Workspace: ws, RequestId: "r", Decision: pb.Decision_DECISION_ONCE})))
			assert.Equal(t, "UNKNOWN_REQUEST", reason(t, unary(s.Answer, &pb.AnswerRequest{Workspace: ws, RequestId: "r", Answer: "yes"})))
		})
	}
}

// The session handlers over a workspace with no session yet, then with
// one: each answers, and each documented failure arrives as its reason.
func TestSessionHandlers(t *testing.T) {
	store := t.TempDir()
	c, _ := serveEvery(t, func(cfg *config.Config) { cfg.Session.StorageDir = store }, text("first answer"), text("second answer"))
	s := c.sessions
	ctx := context.Background()
	dir := t.TempDir()

	assertSessionHandlersWithoutSession(t, s, dir)

	made, err := s.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	id := made.Msg.Session.Id
	turns := []*pb.Turn{
		{Text: "one", Timeout: durationpb.New(time.Minute)},
		{
			Text:    "two",
			Timeout: durationpb.New(time.Minute),
			Context: []*pb.ContextBlock{{Kind: "web_page", Url: "http://localhost:3000/", Title: "Home", Html: "<p>Hello</p>"}},
		},
	}
	for _, turn := range turns {
		require.NoError(t, streamErr(s.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{Workspace: dir, SessionId: id, Turn: turn}))))
	}
	list, err := s.ListSessions(ctx, connect.NewRequest(&pb.ListSessionsRequest{Workspace: dir, All: true}))
	require.NoError(t, err)
	assert.Len(t, list.Msg.Sessions, 1)
	loaded, err := s.LoadSession(ctx, connect.NewRequest(&pb.LoadSessionRequest{Workspace: dir, Ref: id}))
	require.NoError(t, err)
	assert.Equal(t, id, loaded.Msg.Session.Id)
	renamed, err := s.RenameSession(ctx, connect.NewRequest(&pb.RenameSessionRequest{Workspace: dir, Title: "Renamed"}))
	require.NoError(t, err)
	assert.Equal(t, "Renamed", renamed.Msg.Session.Title)

	assertSessionModelOptimizerAndTiers(t, s, dir, id)
	assertSessionExportUsageAndGoal(t, s, dir, id)
	assertSessionRewindForkMoveAndDelete(t, s, dir, id)
}

func TestReasonsRecoversPanics(t *testing.T) {
	var r reasons
	u := r.WrapUnary(func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) {
		panic("boom unary")
	})
	_, err := u(context.Background(), connect.NewRequest(&pb.ListWorktreesRequest{}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeInternal, code)
	assert.Equal(t, "INTERNAL", info.Reason)
	assert.Contains(t, err.Error(), "boom unary")

	s := r.WrapStreamingHandler(func(context.Context, connect.StreamingHandlerConn) error {
		panic("boom stream")
	})
	err = s(context.Background(), nil)
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeInternal, code)
	assert.Equal(t, "INTERNAL", info.Reason)
	assert.Contains(t, err.Error(), "boom stream")
}

func TestGetUsageBySessionID(t *testing.T) {
	c, _ := serve(t, func(cfg *config.Config) {
		cfg.Context.Compaction = true
		cfg.Context.TokenThreshold = 50_000
		cfg.Context.RetainEvents = 8
	}, text("saved reply"))
	dir := t.TempDir()
	ctx := context.Background()
	s := c.sessions

	first, err := s.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	savedID := first.Msg.Session.Id
	require.NoError(t, streamErr(s.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{
		Workspace: dir,
		SessionId: savedID,
		Turn:      &pb.Turn{Text: "hello", Timeout: durationpb.New(time.Minute)},
	}))))

	second, err := s.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	unsavedID := second.Msg.Session.Id
	require.NotEqual(t, savedID, unsavedID)

	unsavedUsage, err := s.GetUsage(ctx, connect.NewRequest(&pb.GetUsageRequest{Workspace: dir, SessionId: unsavedID}))
	require.NoError(t, err)
	assert.Equal(t, int32(0), unsavedUsage.Msg.Usage.Calls)
	assert.Positive(t, unsavedUsage.Msg.Threshold)
	assert.True(t, unsavedUsage.Msg.AutoCompact)
	assert.Equal(t, int32(8), unsavedUsage.Msg.Keep)

	savedUsage, err := s.GetUsage(ctx, connect.NewRequest(&pb.GetUsageRequest{
		Workspace: dir,
		SessionId: savedID,
		Parts:     true,
		Calls:     true,
	}))
	require.NoError(t, err)
	assert.Equal(t, int32(1), savedUsage.Msg.Usage.Calls)
	assert.Equal(t, unsavedUsage.Msg.Threshold, savedUsage.Msg.Threshold)
	assert.True(t, savedUsage.Msg.AutoCompact)
	assert.Equal(t, int32(8), savedUsage.Msg.Keep)
	assert.NotEmpty(t, savedUsage.Msg.Parts)
	assert.NotEmpty(t, savedUsage.Msg.ByModel)
	assert.NotEmpty(t, savedUsage.Msg.ByPurpose)
	assert.Len(t, savedUsage.Msg.Calls, 1)

	active, err := s.GetActiveSession(ctx, connect.NewRequest(&pb.GetActiveSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	assert.Equal(t, unsavedID, active.Msg.Session.Id, "GetUsage(SessionId) must not mutate Active()")

	assert.Equal(t, "SESSION_NOT_FOUND", reason(t, unary(s.GetUsage, &pb.GetUsageRequest{Workspace: dir, SessionId: "no-such-session"})))
}
