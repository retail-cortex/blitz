// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/toolchain"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// environmentService implements EnvironmentService over the workspace's
// toolchain manager (.agents/specs/021-environment-toolchain.md;
// Implements: ENV-01, ENV-02, ENV-03, ENV-04, ENV-05, ENV-06, ENV-07, ENV-08).
type environmentService struct{ s *Server }

var environmentToolKinds = map[toolchain.ToolKind]pb.ToolKind{
	toolchain.KindLSP:     pb.ToolKind_TOOL_KIND_LSP,
	toolchain.KindRuntime: pb.ToolKind_TOOL_KIND_RUNTIME,
}

var environmentToolStatuses = map[toolchain.ToolStatus]pb.ToolStatus{
	toolchain.StatusReady:           pb.ToolStatus_TOOL_STATUS_READY,
	toolchain.StatusMissing:         pb.ToolStatus_TOOL_STATUS_MISSING,
	toolchain.StatusVersionMismatch: pb.ToolStatus_TOOL_STATUS_VERSION_MISMATCH,
}

var environmentToolSources = map[toolchain.ToolSource]pb.ToolSource{
	toolchain.SourceBlitzSandbox: pb.ToolSource_TOOL_SOURCE_BLITZ_SANDBOX,
	toolchain.SourceSystemPath:   pb.ToolSource_TOOL_SOURCE_SYSTEM_PATH,
	toolchain.SourceNone:         pb.ToolSource_TOOL_SOURCE_NONE,
}

var environmentInstallPhases = map[toolchain.InstallPhase]pb.InstallPhase{
	toolchain.PhaseDownloading:   pb.InstallPhase_INSTALL_PHASE_DOWNLOADING,
	toolchain.PhaseVerifying:     pb.InstallPhase_INSTALL_PHASE_VERIFYING,
	toolchain.PhaseInstalling:    pb.InstallPhase_INSTALL_PHASE_INSTALLING,
	toolchain.PhaseRestartingLSP: pb.InstallPhase_INSTALL_PHASE_RESTARTING_LSP,
	toolchain.PhaseDone:          pb.InstallPhase_INSTALL_PHASE_DONE,
	toolchain.PhaseFailed:        pb.InstallPhase_INSTALL_PHASE_FAILED,
}

// versionPinAliases are supported language/runtime names accepted alongside
// catalog tool IDs in SetWorkspaceVersions (Implements: ENV-04).
var versionPinAliases = map[string]bool{
	"go":         true,
	"golang":     true,
	"node":       true,
	"nodejs":     true,
	"typescript": true,
	"ts":         true,
	"python":     true,
	"py":         true,
	"rust":       true,
	"r":          true,
	"starlark":   true,
}

func environmentToolToProto(st toolchain.ToolState) *pb.EnvironmentTool {
	return &pb.EnvironmentTool{
		Id:                  string(st.Spec.ID),
		DisplayName:         st.Spec.DisplayName,
		Kind:                environmentToolKinds[st.Spec.Kind],
		Language:            st.Spec.Language,
		DetectedInWorkspace: st.Detected,
		Status:              environmentToolStatuses[st.Status],
		Source:              environmentToolSources[st.Source],
		ResolvedPath:        st.BinaryPath,
		InstalledVersion:    st.ActiveVersion,
		PinnedVersion:       st.PinnedVersion,
		PinSource:           st.PinSource,
		SandboxInstallable:  st.Spec.SandboxInstallable,
		InstallCommand:      st.Spec.InstallHint(runtime.GOOS),
		MissingPrerequisite: st.PrerequisiteMissing,
		InstalledVersions:   slices.Clone(st.InstalledVersions),
	}
}

func installProgressPercent(ev toolchain.InstallEvent) int32 {
	if ev.Phase == toolchain.PhaseDone {
		return 100
	}
	if ev.TotalBytes <= 0 || ev.BytesDownloaded <= 0 {
		return 0
	}
	pct := (ev.BytesDownloaded * 100) / ev.TotalBytes
	if pct > 100 {
		return 100
	}
	return int32(pct)
}

func validateToolAndVersion(rawToolID, rawVersion string) (toolID, version string, err error) {
	toolID = strings.TrimSpace(rawToolID)
	if toolID == "" {
		return "", "", invalid(errors.New("tool_id is required"))
	}
	if _, ok := toolchain.LookupTool(toolID); !ok {
		return "", "", invalid(fmt.Errorf("unknown tool %q", toolID))
	}
	if rawVersion != "" {
		version = strings.TrimSpace(rawVersion)
		if err := toolchain.ValidateVersion(version); err != nil {
			return "", "", invalid(err)
		}
	}
	return toolID, version, nil
}

func validateWorkspaceVersionPins(versions map[string]string) error {
	for rawTool, rawVer := range versions {
		key := strings.ToLower(strings.TrimSpace(rawTool))
		if key == "" {
			return invalid(errors.New("toolchain version pin requires a non-empty tool name"))
		}
		if _, ok := toolchain.LookupTool(key); !ok && !versionPinAliases[key] {
			return invalid(fmt.Errorf("unknown tool %q", rawTool))
		}
		ver := strings.TrimSpace(rawVer)
		if ver == "" {
			continue // empty clears an existing workspace pin
		}
		if err := toolchain.ValidateVersion(ver); err != nil {
			return invalid(fmt.Errorf("invalid version for %s: %w", rawTool, err))
		}
	}
	return nil
}

// CheckEnvironment inspects detected workspace languages, version pins,
// ~/.blitz sandbox installations, and system PATH availability for every
// Blitz-supported tool (Implements: ENV-01, ENV-02, ENV-03, ENV-04, ENV-05, ENV-06, ENV-07, ENV-08).
func (h environmentService) CheckEnvironment(ctx context.Context, r req[pb.CheckEnvironmentRequest]) (*connect.Response[pb.CheckEnvironmentResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.WorkspaceDir)
	if err != nil {
		return nil, err
	}
	states, err := w.CheckEnvironment(ctx)
	if err != nil {
		return nil, toAPI(err)
	}
	preferSandbox, toolsDir, binDir := w.EnvironmentPaths()
	tools := make([]*pb.EnvironmentTool, len(states))
	for i, st := range states {
		tools[i] = environmentToolToProto(st)
	}
	return ok(&pb.CheckEnvironmentResponse{
		Tools:         tools,
		PreferSandbox: preferSandbox,
		ToolsDir:      toolsDir,
		BinDir:        binDir,
	})
}

type installStream struct {
	sendFn     func(*pb.InstallToolEvent) error
	ctx        context.Context
	cancel     context.CancelFunc
	sendErr    error
	doneMsg    string
	sentFailed bool
}

func (s *installStream) send(ev *pb.InstallToolEvent) {
	if s.sendErr != nil || s.ctx.Err() != nil {
		return
	}
	if err := s.sendFn(ev); err != nil {
		s.sendErr = err
		s.cancel()
	}
}

func (s *installStream) onEvent(ev toolchain.InstallEvent) {
	if ev.Phase == toolchain.PhaseDone {
		s.doneMsg = ev.Message
		return
	}
	if ev.Phase == toolchain.PhaseFailed {
		if s.ctx.Err() != nil {
			return
		}
		s.sentFailed = true
	}
	s.send(&pb.InstallToolEvent{
		Phase:           environmentInstallPhases[ev.Phase],
		Message:         ev.Message,
		ProgressPercent: installProgressPercent(ev),
	})
}

func (s *installStream) finish(toolID string, state toolchain.ToolState, err error) error {
	if s.sendErr != nil {
		return toAPI(s.sendErr)
	}
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) && !s.sentFailed {
			s.send(&pb.InstallToolEvent{
				Phase:   pb.InstallPhase_INSTALL_PHASE_FAILED,
				Message: err.Error(),
			})
		}
		return toAPI(err)
	}
	msg := s.doneMsg
	if msg == "" {
		msg = fmt.Sprintf("Installed %s", toolID)
	}
	return s.sendFn(&pb.InstallToolEvent{
		Phase:           pb.InstallPhase_INSTALL_PHASE_DONE,
		Message:         msg,
		ProgressPercent: 100,
		Tool:            environmentToolToProto(state),
	})
}

// InstallTool installs a Blitz-supported tool into the isolated ~/.blitz
// sandbox, streaming progress phases and automatically restarting affected
// language servers (Implements: ENV-02, ENV-03, ENV-04, ENV-05, ENV-06, ENV-07, ENV-08).
func (h environmentService) InstallTool(ctx context.Context, r req[pb.InstallToolRequest], stream *connect.ServerStream[pb.InstallToolEvent]) error {
	w, err := h.s.workspace(ctx, r.Msg.WorkspaceDir)
	if err != nil {
		return err
	}
	toolID, version, err := validateToolAndVersion(r.Msg.ToolId, r.Msg.Version)
	if err != nil {
		return err
	}

	installCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	relay := &installStream{sendFn: stream.Send, ctx: installCtx, cancel: cancel}
	state, err := w.InstallTool(installCtx, toolID, version, relay.onEvent)
	return relay.finish(toolID, state, err)
}

// UninstallTool removes an installed tool version (or all sandbox versions when
// version is empty) from ~/.blitz/tools and refreshes affected language servers
// (Implements: ENV-02, ENV-04, ENV-07, ENV-08).
func (h environmentService) UninstallTool(ctx context.Context, r req[pb.UninstallToolRequest]) (*connect.Response[pb.UninstallToolResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.WorkspaceDir)
	if err != nil {
		return nil, err
	}
	toolID, version, err := validateToolAndVersion(r.Msg.ToolId, r.Msg.Version)
	if err != nil {
		return nil, err
	}
	if err := w.UninstallTool(ctx, toolID, version); err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.UninstallToolResponse{})
}

// SetWorkspaceVersions persists per-workspace prefer_sandbox and version pin
// overrides, reloads settings, and restarts affected language servers
// (Implements: ENV-02, ENV-04, ENV-07, ENV-08).
func (h environmentService) SetWorkspaceVersions(ctx context.Context, r req[pb.SetWorkspaceVersionsRequest]) (*connect.Response[pb.SetWorkspaceVersionsResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.WorkspaceDir)
	if err != nil {
		return nil, err
	}
	if err := validateWorkspaceVersionPins(r.Msg.Versions); err != nil {
		return nil, err
	}
	if err := w.SetWorkspaceVersions(ctx, r.Msg.PreferSandbox, r.Msg.Versions); err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.SetWorkspaceVersionsResponse{})
}
