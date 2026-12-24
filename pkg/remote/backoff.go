// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package remote

import (
	"context"
	"math"
	"math/rand/v2"
	"net"
	"sync"
	"time"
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

// BackoffHooks provides optional lifecycle callbacks for RunWithBackoff.
// Any nil callback is ignored.
type BackoffHooks struct {
	// OnRetry is invoked after a transient failure, immediately before
	// sleeping for delay ahead of the next reconnection attempt.
	OnRetry func(attempt int, delay time.Duration, err error)
	// OnPermanentError is invoked when RunWithBackoff stops immediately due to
	// an error classified as permanent by IsPermanentError.
	OnPermanentError func(err error)
}

func (h BackoffHooks) notifyRetry(attempt int, delay time.Duration, err error) {
	if h.OnRetry != nil {
		h.OnRetry(attempt, delay, err)
	}
}

func (h BackoffHooks) notifyPermanentError(err error) {
	if h.OnPermanentError != nil {
		h.OnPermanentError(err)
	}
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

	// Hooks provides optional lifecycle callbacks for retries and permanent errors.
	Hooks BackoffHooks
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
	norm := cfg.Normalized()
	loop := &backoffLoop{
		transport: transport,
		cfg:       norm,
		detector:  NewSleepDetector(norm.SleepJumpThreshold, norm.Now()),
		status:    StreamStatus{Transport: transport},
	}
	for {
		done, err := loop.step(ctx, connectFn)
		if done {
			return err
		}
	}
}

type backoffLoop struct {
	transport string
	cfg       BackoffConfig
	detector  *SleepDetector
	status    StreamStatus
	attempt   int
}

func (l *backoffLoop) emit(st StreamStatus) {
	st.Transport = l.transport
	st.UpdatedAt = l.cfg.Now()
	l.status = st
	if l.cfg.OnState != nil {
		l.cfg.OnState(st)
	}
}

func (l *backoffLoop) emitStopped() {
	l.emit(StreamStatus{State: StateStopped, LastConnectedAt: l.status.LastConnectedAt})
}

func (l *backoffLoop) wokeFromSleep() bool {
	return l.detector.Check(l.cfg.Now()) || (l.cfg.SleepCheck != nil && l.cfg.SleepCheck())
}

func (l *backoffLoop) wakeCooldown() time.Duration {
	if l.cfg.WakeCooldown > 0 {
		return l.cfg.WakeCooldown
	}
	return DefaultWakeCooldown
}

func (l *backoffLoop) waitWakeCooldown(ctx context.Context, disconnectErr error) (bool, error) {
	l.attempt = 0
	cooldown := l.wakeCooldown()
	l.emit(StreamStatus{
		State:           StateReconnecting,
		Attempt:         0,
		NextRetryAt:     l.cfg.Now().Add(cooldown),
		LastConnectedAt: l.status.LastConnectedAt,
		LastError:       "system woke from sleep",
	})
	if disconnectErr != nil {
		l.cfg.Hooks.notifyRetry(0, cooldown, disconnectErr)
	}
	if err := l.cfg.Sleep(ctx, cooldown); err != nil {
		l.emitStopped()
		return true, err
	}
	return false, nil
}

func (l *backoffLoop) waitOffline(ctx context.Context) (bool, error) {
	delay := max(l.cfg.FullJitterDelay(l.attempt), l.cfg.Base)
	l.emit(StreamStatus{
		State:           StateOffline,
		Attempt:         l.attempt,
		NextRetryAt:     l.cfg.Now().Add(delay),
		LastConnectedAt: l.status.LastConnectedAt,
		LastError:       "network offline",
	})
	l.attempt++
	if err := l.cfg.Sleep(ctx, delay); err != nil {
		l.emitStopped()
		return true, err
	}
	return false, nil
}

func (l *backoffLoop) step(ctx context.Context, connectFn func(context.Context, func()) error) (bool, error) {
	if err := ctx.Err(); err != nil {
		l.emitStopped()
		return true, err
	}
	// Detect laptop sleep/wake and settle before dialing (REM-03).
	if l.wokeFromSleep() {
		return l.waitWakeCooldown(ctx, nil)
	}
	// Pause when offline instead of causing dial storms (REM-03).
	if !l.cfg.Online(ctx) {
		return l.waitOffline(ctx)
	}
	return l.attemptConnect(ctx, connectFn)
}

func (l *backoffLoop) attemptConnect(ctx context.Context, connectFn func(context.Context, func()) error) (bool, error) {
	l.emit(StreamStatus{
		State:           StateConnecting,
		Attempt:         l.attempt,
		LastConnectedAt: l.status.LastConnectedAt,
	})
	connectedThisRun := false
	err := connectFn(ctx, func() {
		connectedThisRun = true
		l.attempt = 0
		l.emit(StreamStatus{
			State:           StateConnected,
			Attempt:         0,
			LastConnectedAt: l.cfg.Now(),
		})
	})
	if err == nil {
		l.emitStopped()
		return true, nil
	}
	if ctx.Err() != nil {
		l.emitStopped()
		return true, ctx.Err()
	}
	return l.handleConnectError(ctx, err, connectedThisRun)
}

func (l *backoffLoop) handleConnectError(ctx context.Context, err error, connectedThisRun bool) (bool, error) {
	// Stop immediately with zero retries on 401/403/revoked-cert (REM-03).
	if IsPermanentError(err) {
		l.emit(StreamStatus{
			State:           StateStopped,
			Attempt:         l.attempt,
			LastConnectedAt: l.status.LastConnectedAt,
			LastError:       err.Error(),
			PermanentError:  true,
		})
		l.cfg.Hooks.notifyPermanentError(err)
		return true, err
	}
	if connectedThisRun {
		l.attempt = 0
	}
	// Re-check sleep/offline right after disconnect so a laptop lid-close
	// immediately surfaces offline/reconnecting rather than hammering.
	if l.wokeFromSleep() {
		return l.waitWakeCooldown(ctx, err)
	}
	delay := l.cfg.FullJitterDelay(l.attempt)
	nextState := StateReconnecting
	if !l.cfg.Online(ctx) {
		nextState = StateOffline
		delay = max(delay, l.cfg.Base)
	}
	l.attempt++
	l.emit(StreamStatus{
		State:           nextState,
		Attempt:         l.attempt,
		NextRetryAt:     l.cfg.Now().Add(delay),
		LastConnectedAt: l.status.LastConnectedAt,
		LastError:       err.Error(),
	})
	l.cfg.Hooks.notifyRetry(l.attempt, delay, err)
	if serr := l.cfg.Sleep(ctx, delay); serr != nil {
		l.emitStopped()
		return true, serr
	}
	return false, nil
}
