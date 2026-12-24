// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package remote

import (
	"slices"
	"strings"
	"sync"
	"time"
)

// StreamState describes the live connectivity state of a remote transport (Implements: REM-03).
type StreamState string

const (
	// StateDisabled indicates remote control is not enabled.
	StateDisabled StreamState = "disabled"
	// StateConnecting indicates an outbound dial or handshake is in progress.
	StateConnecting StreamState = "connecting"
	// StateConnected indicates the remote transport is live.
	StateConnected StreamState = "connected"
	// StateReconnecting indicates the transport is waiting on exponential backoff.
	StateReconnecting StreamState = "reconnecting"
	// StateOffline indicates the host appears offline and dialing is paused.
	StateOffline StreamState = "offline"
	// StateStopped indicates the transport stopped (clean shutdown or permanent error).
	StateStopped StreamState = "stopped"
)

// StreamStatus captures a snapshot of one transport's connection health (Implements: REM-03).
type StreamStatus struct {
	Transport       string      `json:"transport"`
	State           StreamState `json:"state"`
	Attempt         int         `json:"attempt"`
	NextRetryAt     time.Time   `json:"next_retry_at,omitempty"`
	LastConnectedAt time.Time   `json:"last_connected_at,omitempty"`
	LastError       string      `json:"last_error,omitempty"`
	PermanentError  bool        `json:"permanent_error,omitempty"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

// BridgeStatus summarizes all active remote-control transports for blitzd,
// blitz-tray, and Desktop Studio (Implements: REM-03).
type BridgeStatus struct {
	State      StreamState    `json:"state"`
	Detail     string         `json:"detail,omitempty"`
	Transports []StreamStatus `json:"transports,omitempty"`
}

// StatusTracker collects per-transport StreamStatus snapshots and produces an
// aggregate BridgeStatus for blitzd, blitz-tray, and Desktop Studio (Implements: REM-03).
type StatusTracker struct {
	mu         sync.RWMutex
	transports map[string]StreamStatus
}

// NewStatusTracker creates an empty StatusTracker.
func NewStatusTracker() *StatusTracker {
	return &StatusTracker{transports: map[string]StreamStatus{}}
}

// Update records the latest status for a transport.
func (t *StatusTracker) Update(st StreamStatus) {
	if t == nil || st.Transport == "" {
		return
	}
	t.mu.Lock()
	t.transports[st.Transport] = st
	t.mu.Unlock()
}

// Snapshot returns the aggregate BridgeStatus across all registered transports.
// Severity precedence: stopped (with permanent error) > offline > reconnecting > connecting > connected.
func (t *StatusTracker) Snapshot() BridgeStatus {
	if t == nil {
		return BridgeStatus{}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if len(t.transports) == 0 {
		return BridgeStatus{}
	}
	list := make([]StreamStatus, 0, len(t.transports))
	for _, st := range t.transports {
		list = append(list, st)
	}
	slices.SortFunc(list, func(a, b StreamStatus) int { return strings.Compare(a.Transport, b.Transport) })

	agg := StateConnected
	detail := ""
	best := -1
	for _, st := range list {
		if r := streamStateRank(st); r > best {
			best = r
			agg = st.State
			detail = st.LastError
		}
	}
	return BridgeStatus{
		State:      agg,
		Detail:     detail,
		Transports: list,
	}
}

func streamStateRank(st StreamStatus) int {
	switch st.State {
	case StateStopped:
		if st.PermanentError {
			return 5
		}
		return 0
	case StateOffline:
		return 4
	case StateReconnecting:
		return 3
	case StateConnecting:
		return 2
	case StateConnected:
		return 1
	default:
		return 0
	}
}
