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
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
)

const (
	// DefaultBackoffBase is the initial backoff cap before full jitter.
	DefaultBackoffBase = 1 * time.Second
	// DefaultBackoffMax is the maximum backoff cap.
	DefaultBackoffMax = 60 * time.Second
	// DefaultDialTimeout bounds remote TCP/TLS/WebSocket handshakes (Implements: REM-03).
	DefaultDialTimeout = 10 * time.Second
	// DefaultReadTimeout bounds remote stream reads and heartbeats (Implements: REM-03).
	DefaultReadTimeout = 30 * time.Second
	// DefaultSleepJumpThreshold is the wall-vs-monotonic drift above which
	// laptop sleep/wake is inferred (Implements: REM-03).
	DefaultSleepJumpThreshold = 15 * time.Second
	// DefaultWakeCooldown pauses briefly after laptop wake before dialing (Implements: REM-03).
	DefaultWakeCooldown = 3 * time.Second
)

var (
	// ErrAuthRejected marks a permanent authentication/authorization failure
	// (401/403/invalid Slack token) that must stop retries immediately (Implements: REM-03).
	ErrAuthRejected = errors.New("remote authentication rejected")
	// ErrCertRevoked marks a revoked client or server TLS certificate that must
	// stop retries immediately (Implements: REM-03).
	ErrCertRevoked = errors.New("remote certificate revoked")
)

// HTTPStatusError records an HTTP failure status for permanent-error detection.
type HTTPStatusError struct {
	StatusCode int
	Body       string
}

// Error formats the HTTP status code and optional body summary.
func (e *HTTPStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("http %d: %s", e.StatusCode, e.Body)
	}
	return fmt.Sprintf("http %d", e.StatusCode)
}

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

// IsPermanentError reports whether err must immediately stop reconnection loops
// with zero retries: 401, 403, revoked-cert, or permanent auth errors (Implements: REM-03).
func IsPermanentError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrUnauthenticated) ||
		errors.Is(err, ErrForbidden) ||
		errors.Is(err, ErrAuthRejected) ||
		errors.Is(err, ErrCertRevoked) {
		return true
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) && (httpErr.StatusCode == http.StatusUnauthorized || httpErr.StatusCode == http.StatusForbidden) {
		return true
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated, connect.CodePermissionDenied:
		return true
	}
	var unknownAuth x509.UnknownAuthorityError
	var certInvalid x509.CertificateInvalidError
	var alertErr tls.AlertError
	if errors.As(err, &unknownAuth) || errors.As(err, &certInvalid) {
		return true
	}
	if errors.As(err, &alertErr) {
		// TLS alerts: bad certificate (42), certificate revoked (44),
		// certificate expired (45), unknown CA (48), access denied (49).
		switch uint8(alertErr) {
		case 42, 44, 45, 48, 49:
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"certificate revoked",
		"cert revoked",
		"bad certificate",
		"unknown certificate authority",
		"invalid_auth",
		"token_revoked",
		"account_inactive",
		"not_authed",
		"missing_scope",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// BackoffConfig configures connectivity- and sleep-aware exponential backoff
// with full jitter and strict dial/read timeouts (Implements: REM-03).
type BackoffConfig struct {
	Base               time.Duration
	Max                time.Duration
	DialTimeout        time.Duration
	ReadTimeout        time.Duration
	SleepJumpThreshold time.Duration
	WakeCooldown       time.Duration

	// Injectable hooks for deterministic unit tests.
	RandFloat64 func() float64
	Now         func() time.Time
	Sleep       func(ctx context.Context, d time.Duration) error
	Online      func(ctx context.Context) bool
	SleepCheck  func() bool // optional explicit wake-from-sleep probe
	OnState     func(StreamStatus)
}

// Normalized returns a copy of c with defaults applied for unset fields.
func (c BackoffConfig) Normalized() BackoffConfig {
	if c.Base <= 0 {
		c.Base = DefaultBackoffBase
	}
	if c.Max <= 0 {
		c.Max = DefaultBackoffMax
	}
	if c.Max < c.Base {
		c.Max = c.Base
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = DefaultDialTimeout
	}
	if c.ReadTimeout <= 0 {
		c.ReadTimeout = DefaultReadTimeout
	}
	if c.SleepJumpThreshold <= 0 {
		c.SleepJumpThreshold = DefaultSleepJumpThreshold
	}
	if c.WakeCooldown < 0 {
		c.WakeCooldown = 0
	}
	if c.RandFloat64 == nil {
		c.RandFloat64 = rand.Float64
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Sleep == nil {
		c.Sleep = sleepContext
	}
	if c.Online == nil {
		c.Online = DefaultOnlineCheck
	}
	return c
}

// FullJitterDelay computes an exponential backoff duration with full jitter
// in [0, min(Max, Base * 2^attempt)] (Implements: REM-03).
func (c BackoffConfig) FullJitterDelay(attempt int) time.Duration {
	c = c.Normalized()
	if attempt < 0 {
		attempt = 0
	}
	// Cap exponent to avoid float64/int64 overflow.
	exp := min(attempt, 30)
	mult := math.Pow(2, float64(exp))
	capNs := float64(c.Base) * mult
	if capNs > float64(c.Max) || math.IsInf(capNs, 0) || math.IsNaN(capNs) {
		capNs = float64(c.Max)
	}
	r := c.RandFloat64()
	if r < 0 {
		r = 0
	} else if r > 1 {
		r = 1
	}
	return time.Duration(r * capNs)
}

// SleepDetector detects laptop suspend/resume by comparing wall-clock jump
// against Go's monotonic clock elapsed time (Implements: REM-03).
type SleepDetector struct {
	mu        sync.Mutex
	threshold time.Duration
	last      time.Time
	woke      bool
}

// NewSleepDetector constructs a SleepDetector with the given jump threshold.
func NewSleepDetector(threshold time.Duration, now time.Time) *SleepDetector {
	if threshold <= 0 {
		threshold = DefaultSleepJumpThreshold
	}
	return &SleepDetector{threshold: threshold, last: now}
}

// NotifyWake explicitly records an OS sleep/wake notification.
func (d *SleepDetector) NotifyWake() {
	d.mu.Lock()
	d.woke = true
	d.mu.Unlock()
}

// Check returns true if the host appears to have slept and woken since the
// previous Check (or if NotifyWake was called).
func (d *SleepDetector) Check(now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.woke {
		d.woke = false
		d.last = now
		return true
	}
	if d.last.IsZero() {
		d.last = now
		return false
	}
	// Go's time.Time.Sub uses monotonic clocks when both readings carry one,
	// whereas Round(0) strips the monotonic reading to compare wall clocks.
	monoDelta := now.Sub(d.last)
	wallDelta := now.Round(0).Sub(d.last.Round(0))
	d.last = now
	return wallDelta-monoDelta >= d.threshold
}

// DefaultOnlineCheck reports whether the machine has at least one active
// non-loopback network interface with a unicast address (Implements: REM-03).
func DefaultOnlineCheck(_ context.Context) bool {
	ifaces, err := net.Interfaces()
	if err != nil {
		return true // fail open if OS blocks interface enumeration
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && !ipNet.IP.IsLoopback() && !ipNet.IP.IsUnspecified() {
				return true
			}
		}
	}
	return false
}

// sleepContext waits for d or until ctx is cancelled.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// RunWithBackoff runs a remote connection/stream function in a connectivity-
// and sleep-aware exponential backoff loop with full jitter (Implements: REM-03).
//
// Contract for connectFn:
//   - Call markConnected() once the connection/stream is established so the
//     attempt counter resets to 0 and state becomes StateConnected.
//   - Return nil to exit cleanly without reconnecting.
//   - Return an error matching IsPermanentError to stop immediately with zero
//     retries (StateStopped, PermanentError=true).
//   - Return any transient error to reconnect with full-jitter backoff.
func RunWithBackoff(
	ctx context.Context,
	transport string,
	cfg BackoffConfig,
	connectFn func(ctx context.Context, markConnected func()) error,
) error {
	cfg = cfg.Normalized()
	detector := NewSleepDetector(cfg.SleepJumpThreshold, cfg.Now())
	var status StreamStatus
	status.Transport = transport
	emit := func(st StreamStatus) {
		st.Transport = transport
		st.UpdatedAt = cfg.Now()
		status = st
		if cfg.OnState != nil {
			cfg.OnState(st)
		}
	}

	attempt := 0
	for {
		if err := ctx.Err(); err != nil {
			emit(StreamStatus{State: StateStopped, LastConnectedAt: status.LastConnectedAt})
			return err
		}

		// Detect laptop sleep/wake and settle before dialing (REM-03).
		woke := detector.Check(cfg.Now()) || (cfg.SleepCheck != nil && cfg.SleepCheck())
		if woke {
			attempt = 0
			cooldown := cfg.WakeCooldown
			if cooldown == 0 {
				cooldown = DefaultWakeCooldown
			}
			emit(StreamStatus{
				State:           StateReconnecting,
				Attempt:         0,
				NextRetryAt:     cfg.Now().Add(cooldown),
				LastConnectedAt: status.LastConnectedAt,
				LastError:       "system woke from sleep",
			})
			if err := cfg.Sleep(ctx, cooldown); err != nil {
				emit(StreamStatus{State: StateStopped, LastConnectedAt: status.LastConnectedAt})
				return err
			}
			continue
		}

		// Pause when offline instead of causing dial storms (REM-03).
		if !cfg.Online(ctx) {
			delay := cfg.FullJitterDelay(attempt)
			if delay < cfg.Base {
				delay = cfg.Base
			}
			emit(StreamStatus{
				State:           StateOffline,
				Attempt:         attempt,
				NextRetryAt:     cfg.Now().Add(delay),
				LastConnectedAt: status.LastConnectedAt,
				LastError:       "network offline",
			})
			attempt++
			if err := cfg.Sleep(ctx, delay); err != nil {
				emit(StreamStatus{State: StateStopped, LastConnectedAt: status.LastConnectedAt})
				return err
			}
			continue
		}

		emit(StreamStatus{
			State:           StateConnecting,
			Attempt:         attempt,
			LastConnectedAt: status.LastConnectedAt,
		})

		connectedThisRun := false
		err := connectFn(ctx, func() {
			connectedThisRun = true
			attempt = 0
			now := cfg.Now()
			emit(StreamStatus{
				State:           StateConnected,
				Attempt:         0,
				LastConnectedAt: now,
			})
		})
		if err == nil {
			emit(StreamStatus{State: StateStopped, LastConnectedAt: status.LastConnectedAt})
			return nil
		}
		if ctx.Err() != nil {
			emit(StreamStatus{State: StateStopped, LastConnectedAt: status.LastConnectedAt})
			return ctx.Err()
		}

		// Stop immediately with zero retries on 401/403/revoked-cert (REM-03).
		if IsPermanentError(err) {
			emit(StreamStatus{
				State:           StateStopped,
				Attempt:         attempt,
				LastConnectedAt: status.LastConnectedAt,
				LastError:       err.Error(),
				PermanentError:  true,
			})
			return err
		}

		if connectedThisRun {
			attempt = 0
		}

		// Re-check sleep/offline right after disconnect so a laptop lid-close
		// immediately surfaces offline/reconnecting rather than hammering.
		if detector.Check(cfg.Now()) || (cfg.SleepCheck != nil && cfg.SleepCheck()) {
			attempt = 0
			cooldown := cfg.WakeCooldown
			if cooldown == 0 {
				cooldown = DefaultWakeCooldown
			}
			emit(StreamStatus{
				State:           StateReconnecting,
				Attempt:         0,
				NextRetryAt:     cfg.Now().Add(cooldown),
				LastConnectedAt: status.LastConnectedAt,
				LastError:       "system woke from sleep",
			})
			if serr := cfg.Sleep(ctx, cooldown); serr != nil {
				return serr
			}
			continue
		}

		delay := cfg.FullJitterDelay(attempt)
		nextState := StateReconnecting
		if !cfg.Online(ctx) {
			nextState = StateOffline
			if delay < cfg.Base {
				delay = cfg.Base
			}
		}
		attempt++
		emit(StreamStatus{
			State:           nextState,
			Attempt:         attempt,
			NextRetryAt:     cfg.Now().Add(delay),
			LastConnectedAt: status.LastConnectedAt,
			LastError:       err.Error(),
		})
		if serr := cfg.Sleep(ctx, delay); serr != nil {
			emit(StreamStatus{State: StateStopped, LastConnectedAt: status.LastConnectedAt})
			return serr
		}
	}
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
	rank := func(st StreamStatus) int {
		switch {
		case st.State == StateStopped && st.PermanentError:
			return 5
		case st.State == StateOffline:
			return 4
		case st.State == StateReconnecting:
			return 3
		case st.State == StateConnecting:
			return 2
		case st.State == StateConnected:
			return 1
		default:
			return 0
		}
	}
	best := -1
	for _, st := range list {
		if r := rank(st); r > best {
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
