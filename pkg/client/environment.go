// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/socket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// EnvironmentClient wraps blitz.v1.EnvironmentService over a Connect HTTP
// client for workspace toolchain inspection, isolated ~/.blitz sandbox
// installations, and per-workspace version management
// (.agents/specs/021-environment-toolchain.md; Implements: ENV-01..ENV-08).
type EnvironmentClient struct {
	c pb.EnvironmentServiceClient
}

// AttachEnvironment reaches the service's EnvironmentService listening on sock
// (Implements: ENV-01, ENV-02, ENV-08).
func AttachEnvironment(sock string) *EnvironmentClient {
	return AttachEnvironmentHTTP(socket.Client(sock), socket.BaseURL)
}

// AttachEnvironmentHTTP is AttachEnvironment over any HTTP client, e.g. in tests
// (Implements: ENV-01, ENV-02, ENV-08).
func AttachEnvironmentHTTP(hc connect.HTTPClient, baseURL string) *EnvironmentClient {
	return &EnvironmentClient{c: pb.NewEnvironmentServiceClient(hc, baseURL)}
}

// CheckEnvironment inspects detected languages, version pins, ~/.blitz sandbox
// installations, and system PATH availability for workspaceDir
// (Implements: ENV-01, ENV-02, ENV-03, ENV-04, ENV-08).
func (e *EnvironmentClient) CheckEnvironment(ctx context.Context, workspaceDir string) (*pb.CheckEnvironmentResponse, error) {
	res, err := e.c.CheckEnvironment(ctx, connect.NewRequest(&pb.CheckEnvironmentRequest{
		WorkspaceDir: workspaceDir,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return res.Msg, nil
}

// InstallTool installs toolID at version (or catalog default when empty) into
// the ~/.blitz sandbox for workspaceDir, invoking onEvent for each streamed
// progress update and returning the final EnvironmentTool state when complete
// (Implements: ENV-02, ENV-03, ENV-04, ENV-08).
func (e *EnvironmentClient) InstallTool(ctx context.Context, workspaceDir, toolID, version string, onEvent func(*pb.InstallToolEvent)) (*pb.EnvironmentTool, error) {
	stream, err := e.c.InstallTool(ctx, connect.NewRequest(&pb.InstallToolRequest{
		WorkspaceDir: workspaceDir,
		ToolId:       toolID,
		Version:      version,
	}))
	if err != nil {
		return nil, fromAPI(err)
	}
	defer stream.Close()

	var finalTool *pb.EnvironmentTool
	for stream.Receive() {
		ev := stream.Msg()
		if onEvent != nil {
			onEvent(ev)
		}
		if ev.GetTool() != nil {
			finalTool = ev.GetTool()
		}
	}
	if err := stream.Err(); err != nil {
		return finalTool, fromAPI(err)
	}
	return finalTool, nil
}

// UninstallTool removes a sandbox-installed version of toolID (or all sandbox
// versions when version is empty) for workspaceDir and refreshes affected
// language servers (Implements: ENV-02, ENV-04, ENV-08).
func (e *EnvironmentClient) UninstallTool(ctx context.Context, workspaceDir, toolID, version string) error {
	_, err := e.c.UninstallTool(ctx, connect.NewRequest(&pb.UninstallToolRequest{
		WorkspaceDir: workspaceDir,
		ToolId:       toolID,
		Version:      version,
	}))
	return fromAPI(err)
}

// SetWorkspaceVersions persists per-workspace prefer_sandbox and tool version
// pin overrides for workspaceDir and restarts affected language servers
// (Implements: ENV-02, ENV-04, ENV-08).
func (e *EnvironmentClient) SetWorkspaceVersions(ctx context.Context, workspaceDir string, preferSandbox *bool, versions map[string]string) error {
	_, err := e.c.SetWorkspaceVersions(ctx, connect.NewRequest(&pb.SetWorkspaceVersionsRequest{
		WorkspaceDir:  workspaceDir,
		PreferSandbox: preferSandbox,
		Versions:      versions,
	}))
	return fromAPI(err)
}

// Environment returns an EnvironmentClient backed by this Remote's connection
// (Implements: ENV-01, ENV-02, ENV-08).
func (r *Remote) Environment() *EnvironmentClient {
	return &EnvironmentClient{c: r.environment}
}

// CheckEnvironment inspects detected languages, version pins, ~/.blitz sandbox
// installations, and system PATH availability for this workspace
// (Implements: ENV-01, ENV-02, ENV-03, ENV-04, ENV-08).
func (r *Remote) CheckEnvironment(ctx context.Context) (*pb.CheckEnvironmentResponse, error) {
	return r.Environment().CheckEnvironment(ctx, r.dir)
}

// InstallTool installs toolID at version (or catalog default when empty) into
// the ~/.blitz sandbox for this workspace, invoking onEvent for each streamed
// progress update (Implements: ENV-02, ENV-03, ENV-04, ENV-08).
func (r *Remote) InstallTool(ctx context.Context, toolID, version string, onEvent func(*pb.InstallToolEvent)) (*pb.EnvironmentTool, error) {
	return r.Environment().InstallTool(ctx, r.dir, toolID, version, onEvent)
}

// UninstallTool removes a sandbox-installed version of toolID (or all sandbox
// versions when version is empty) for this workspace
// (Implements: ENV-02, ENV-04, ENV-08).
func (r *Remote) UninstallTool(ctx context.Context, toolID, version string) error {
	return r.Environment().UninstallTool(ctx, r.dir, toolID, version)
}

// SetWorkspaceVersions persists per-workspace prefer_sandbox and tool version
// pin overrides for this workspace (Implements: ENV-02, ENV-04, ENV-08).
func (r *Remote) SetWorkspaceVersions(ctx context.Context, preferSandbox *bool, versions map[string]string) error {
	return r.Environment().SetWorkspaceVersions(ctx, r.dir, preferSandbox, versions)
}
