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

// Package client is a workspace held by the Blitz service, reached
// over its socket: an api.Backend, so front ends drive it exactly as they
// drive a local *engine.Workspace.
package client

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/socket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// Remote is one workspace in the service.
type Remote struct {
	dir        string
	sessions   pb.SessionServiceClient
	workspaces pb.WorkspaceServiceClient
	config     pb.ConfigServiceClient
	languages  pb.LanguageServiceClient
	// warn reports calls that failed where Backend has no error to return
	// (a listing comes back empty instead).
	warn     func(string)
	modelErr error

	mu      sync.Mutex
	approve api.Approver
	ask     api.UserPromptFunc
	// ran are the sessions this client ran turns in: their background
	// processes are the ones it accounts for when it exits.
	ran []string
}

var _ api.Backend = (*Remote)(nil)

// Attach opens dir (made absolute) in the service listening on sock.
func Attach(ctx context.Context, sock, dir string, warn func(string)) (*Remote, error) {
	return AttachHTTP(ctx, socket.Client(sock), socket.BaseURL, dir, warn)
}

// AttachHTTP is Attach over any HTTP client, e.g. in tests.
func AttachHTTP(ctx context.Context, hc connect.HTTPClient, baseURL, dir string, warn func(string)) (*Remote, error) {
	abs, err := filepath.Abs(config.ExpandHome(dir))
	if err != nil {
		return nil, err
	}
	if warn == nil {
		warn = func(string) {}
	}
	r := &Remote{
		dir:        abs,
		sessions:   pb.NewSessionServiceClient(hc, baseURL),
		workspaces: pb.NewWorkspaceServiceClient(hc, baseURL),
		config:     pb.NewConfigServiceClient(hc, baseURL),
		languages:  pb.NewLanguageServiceClient(hc, baseURL),
		warn:       warn,
	}
	// Opens the workspace in the service, and says whether its model works.
	m, err := r.workspaces.GetModel(ctx, connect.NewRequest(&pb.GetModelRequest{Workspace: abs}))
	if err != nil {
		return nil, fromAPI(err)
	}
	if m.Msg.Unavailable != "" {
		r.modelErr = errors.New(m.Msg.Unavailable)
	}
	return r, nil
}

// Release asks the service on sock to close dir's workspace, so another
// process can open it: refused (an error) while a turn runs there; nothing
// to do when it isn't open (WorkspaceService.CloseWorkspace).
func Release(ctx context.Context, sock, dir string) error {
	abs, err := filepath.Abs(config.ExpandHome(dir))
	if err != nil {
		return err
	}
	c := pb.NewWorkspaceServiceClient(socket.Client(sock), socket.BaseURL)
	_, err = c.CloseWorkspace(ctx, connect.NewRequest(&pb.CloseWorkspaceRequest{Workspace: abs}))
	return fromAPI(err)
}

// failed reports a call Backend can't return an error from.
func (r *Remote) failed(what string, err error) {
	r.warn(fmt.Sprintf("%s: %v", what, fromAPI(err)))
}

// Dir is the workspace's directory.
func (r *Remote) Dir() string { return r.dir }

// ModelErr is why the workspace's model was unavailable when attaching
// (nil if it worked).
func (r *Remote) ModelErr() error { return r.modelErr }

// Close leaves the workspace open in the service, for other clients.
func (r *Remote) Close() error { return nil }

// SetUI sets how Run asks the user: approve for approval requests, ask for
// the agent's questions.
func (r *Remote) SetUI(approve api.Approver, ask api.UserPromptFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.approve, r.ask = approve, ask
}

// ImagesEnabled reports whether the workspace accepts images (its
// [images] settings, from GetSettings).
func (r *Remote) ImagesEnabled() bool { return r.getSettings().ImagesEnabled }
