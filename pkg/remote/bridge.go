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

package remote

import (
	"context"
	"sync"

	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// BridgeEvent represents a live daemon event forwarded to remote observers
// (Slack Socket Mode or org-relay mobile/web clients; Implements: REM-02).
type BridgeEvent struct {
	Kind      string `json:"kind"` // "approval_request", "turn_text", "turn_finished", "status"
	Workspace string `json:"workspace,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Text      string `json:"text,omitempty"`
	Error     string `json:"error,omitempty"`
}

// BridgeBackend decouples remote bridges from pkg/engine and pkg/service/server
// so pkg/remote maintains strict monorepo dependency boundaries (Implements: REM-02).
type BridgeBackend interface {
	ListWorkspaces(ctx context.Context) ([]string, error)
	Approve(ctx context.Context, workspace, requestID string, decision pb.Decision) error
	Answer(ctx context.Context, workspace, requestID, text string) error
	StartTurn(ctx context.Context, workspace, sessionID, prompt string) (turnID string, err error)
	StopTurn(ctx context.Context, workspace, turnID string) error
}

// BridgeManager runs configured outbound remote transports (Slack Socket Mode
// and/or org-relay) and aggregates their live status in StatusTracker
// (Implements: REM-02, REM-03).
type BridgeManager struct {
	tracker *StatusTracker
	slack   *SlackBridge
	relay   *RelayClient

	mu      sync.Mutex
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	started bool
}

// NewBridgeManager builds a manager for optional Slack and org-relay bridges.
func NewBridgeManager(tracker *StatusTracker, slack *SlackBridge, relay *RelayClient) *BridgeManager {
	if tracker == nil {
		tracker = NewStatusTracker()
	}
	return &BridgeManager{
		tracker: tracker,
		slack:   slack,
		relay:   relay,
	}
}

// Tracker returns the shared StatusTracker updated by all managed transports.
func (m *BridgeManager) Tracker() *StatusTracker { return m.tracker }

// Status returns the current aggregate BridgeStatus (Implements: REM-03).
func (m *BridgeManager) Status() BridgeStatus { return m.tracker.Snapshot() }

// Start launches all configured outbound bridges in tracked goroutines.
func (m *BridgeManager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.mu.Unlock()

	if m.slack != nil {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			_ = m.slack.Run(runCtx)
		}()
	}
	if m.relay != nil {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			_ = m.relay.Run(runCtx)
		}()
	}
}

// Stop cancels all running bridges and waits for their goroutines to exit.
func (m *BridgeManager) Stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
}
