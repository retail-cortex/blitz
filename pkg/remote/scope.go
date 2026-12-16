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

// Package remote implements scoped remote-control authorization (REM-01),
// outbound-only Slack Socket Mode and direct mTLS / org-relay transports
// (REM-02), and connectivity- and sleep-aware exponential backoff with full
// jitter (REM-03).
package remote

import (
	"errors"
	"fmt"
	"strings"

	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// Scope names the capability granted to a remote-control token (Implements: REM-01).
type Scope string

const (
	// ScopeObserve allows read-only observation of workspaces, sessions, runs,
	// health, and live turn event streams.
	ScopeObserve Scope = "observe"
	// ScopeApprove allows answering approval requests and questions (and implies observe).
	ScopeApprove Scope = "approve"
	// ScopeRun allows starting, steering, and stopping turns and sessions (and implies observe).
	ScopeRun Scope = "run"
)

var (
	// ErrUnauthenticated indicates missing, invalid, expired, or revoked credentials (HTTP 401).
	ErrUnauthenticated = errors.New("unauthenticated")
	// ErrForbidden indicates authenticated credentials lacking the required scope or permission (HTTP 403).
	ErrForbidden = errors.New("forbidden")
	// ErrDecisionAlwaysForbidden rejects persistent DECISION_ALWAYS from remote clients by default (Implements: REM-01).
	ErrDecisionAlwaysForbidden = fmt.Errorf("%w: DECISION_ALWAYS is not allowed for remote clients by default", ErrForbidden)
	// ErrInvalidScope indicates an unknown or empty remote token scope.
	ErrInvalidScope = errors.New("invalid remote scope")
	// ErrInvalidDecision indicates an unspecified or unrecognized approval decision.
	ErrInvalidDecision = errors.New("invalid approval decision")
)

// ValidScope reports whether s is a supported remote-control scope (Implements: REM-01).
func ValidScope(s Scope) bool {
	switch s {
	case ScopeObserve, ScopeApprove, ScopeRun:
		return true
	default:
		return false
	}
}

// ParseScope normalizes and validates a remote-control scope string (Implements: REM-01).
func ParseScope(raw string) (Scope, error) {
	s := Scope(strings.ToLower(strings.TrimSpace(raw)))
	if !ValidScope(s) {
		return "", fmt.Errorf("%w: %q (want observe, approve, or run)", ErrInvalidScope, raw)
	}
	return s, nil
}

// procedureScopes maps Connect RPC procedures and /remote/v1/ routes to the
// minimum scope required to invoke them. Any unlisted path is denied fail-closed
// (Implements: REM-01).
var procedureScopes = map[string]Scope{
	// Observe: read-only status, workspace, session, and event stream calls.
	"/blitz.v1.WorkspaceService/GetServiceInfo":       ScopeObserve,
	"/blitz.v1.WorkspaceService/ListWorkspaces":       ScopeObserve,
	"/blitz.v1.WorkspaceService/ListAgents":           ScopeObserve,
	"/blitz.v1.WorkspaceService/GetModel":             ScopeObserve,
	"/blitz.v1.WorkspaceService/GetSettings":          ScopeObserve,
	"/blitz.v1.WorkspaceService/GetGitStatus":         ScopeObserve,
	"/blitz.v1.WorkspaceService/GetDiff":              ScopeObserve,
	"/blitz.v1.WorkspaceService/ListProcesses":        ScopeObserve,
	"/blitz.v1.WorkspaceService/WatchProcesses":       ScopeObserve,
	"/blitz.v1.WorkspaceService/GetProcessOutput":     ScopeObserve,
	"/blitz.v1.WorkspaceService/GetWorkspaceHealth":   ScopeObserve,
	"/blitz.v1.WorkspaceService/WatchWorkspaceHealth": ScopeObserve,
	"/blitz.v1.WorkspaceService/WatchWorkflowRuns":    ScopeObserve,
	"/blitz.v1.WorkspaceService/ListTasks":            ScopeObserve,
	"/blitz.v1.WorkspaceService/GetTask":              ScopeObserve,
	"/blitz.v1.WorkspaceService/WatchTasks":           ScopeObserve,
	"/blitz.v1.WorkspaceService/ListTaskRequests":     ScopeObserve,
	"/blitz.v1.SessionService/ListSessions":           ScopeObserve,
	"/blitz.v1.SessionService/GetActiveSession":       ScopeObserve,
	"/blitz.v1.SessionService/LoadSession":            ScopeObserve,
	"/blitz.v1.SessionService/GetUsage":               ScopeObserve,
	"/blitz.v1.SessionService/SearchSession":          ScopeObserve,
	"/remote/v1/status":                               ScopeObserve,
	"/remote/v1/stream":                               ScopeObserve,
	"/remote/v1/turns":                                ScopeObserve,

	// Approve: answer pending approvals and questions.
	"/blitz.v1.SessionService/Approve":         ScopeApprove,
	"/blitz.v1.SessionService/Answer":          ScopeApprove,
	"/blitz.v1.ConfigService/AnswerServiceRun": ScopeApprove,
	"/remote/v1/approve":                       ScopeApprove,
	"/remote/v1/answer":                        ScopeApprove,

	// Run: start, steer, or stop turns and sessions.
	"/blitz.v1.SessionService/RunTurn":     ScopeRun,
	"/blitz.v1.SessionService/StopTurn":    ScopeRun,
	"/blitz.v1.SessionService/Steer":       ScopeRun,
	"/blitz.v1.SessionService/NewSession":  ScopeRun,
	"/blitz.v1.SessionService/OpenSession": ScopeRun,
	"/remote/v1/run":                       ScopeRun,
	"/remote/v1/stop":                      ScopeRun,
}

// RequiredScope returns the remote scope required for procedure or HTTP path.
// Unlisted procedures return ok=false so authorization fails closed (Implements: REM-01).
func RequiredScope(procedure string) (Scope, bool) {
	s, ok := procedureScopes[strings.TrimSpace(procedure)]
	return s, ok
}

// ValidateApprovalDecision enforces remote approval rules, rejecting
// DECISION_ALWAYS unless allowAlways is explicitly true (Implements: REM-01).
func ValidateApprovalDecision(d pb.Decision, allowAlways bool) error {
	switch d {
	case pb.Decision_DECISION_DENY, pb.Decision_DECISION_ONCE, pb.Decision_DECISION_SESSION:
		return nil
	case pb.Decision_DECISION_ALWAYS:
		if !allowAlways {
			return ErrDecisionAlwaysForbidden
		}
		return nil
	default:
		return fmt.Errorf("%w: %v", ErrInvalidDecision, d)
	}
}

// ParseApprovalDecision parses a textual decision ("deny", "once", "session",
// "always", or the protobuf enum name) and validates it against remote policy
// (Implements: REM-01).
func ParseApprovalDecision(raw string, allowAlways bool) (pb.Decision, error) {
	var d pb.Decision
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "deny", "decision_deny":
		d = pb.Decision_DECISION_DENY
	case "once", "approve", "yes", "decision_once":
		d = pb.Decision_DECISION_ONCE
	case "session", "decision_session":
		d = pb.Decision_DECISION_SESSION
	case "always", "decision_always":
		d = pb.Decision_DECISION_ALWAYS
	default:
		return pb.Decision_DECISION_UNSPECIFIED, fmt.Errorf("%w: %q", ErrInvalidDecision, raw)
	}
	if err := ValidateApprovalDecision(d, allowAlways); err != nil {
		return pb.Decision_DECISION_UNSPECIFIED, err
	}
	return d, nil
}
