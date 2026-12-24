// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFullJitterDelayBounds verifies REM-03 exponential backoff with full jitter.
func TestFullJitterDelayBounds(t *testing.T) {
	cfg := BackoffConfig{
		Base: 1 * time.Second,
		Max:  16 * time.Second,
	}
	for _, tc := range []struct {
		name    string
		attempt int
		randVal float64
		want    time.Duration
	}{
		{"attempt 0 zero jitter", 0, 0.0, 0},
		{"attempt 0 half jitter", 0, 0.5, 500 * time.Millisecond},
		{"attempt 0 full cap", 0, 1.0, 1 * time.Second},
		{"attempt 3 half jitter", 3, 0.5, 4 * time.Second},
		{"attempt 10 capped at Max", 10, 1.0, 16 * time.Second},
		{"attempt 100 never overflows", 100, 0.5, 8 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := cfg
			c.RandFloat64 = func() float64 { return tc.randVal }
			assert.Equal(t, tc.want, c.FullJitterDelay(tc.attempt))
		})
	}
}

// TestIsPermanentError verifies REM-03 immediate stop classification on 401/403/revoked-cert.
func TestIsPermanentError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"transient network error", errors.New("connection reset by peer"), false},
		{"http 503 transient", &HTTPStatusError{StatusCode: http.StatusServiceUnavailable}, false},
		{"http 401 permanent", &HTTPStatusError{StatusCode: http.StatusUnauthorized}, true},
		{"http 403 permanent", &HTTPStatusError{StatusCode: http.StatusForbidden}, true},
		{"ErrUnauthenticated", ErrUnauthenticated, true},
		{"ErrForbidden", ErrForbidden, true},
		{"ErrAuthRejected", ErrAuthRejected, true},
		{"ErrCertRevoked", ErrCertRevoked, true},
		{"connect unauthenticated", connect.NewError(connect.CodeUnauthenticated, errors.New("bad")), true},
		{"connect permission denied", connect.NewError(connect.CodePermissionDenied, errors.New("no")), true},
		{"x509 unknown authority", x509.UnknownAuthorityError{}, true},
		{"x509 expired cert", x509.CertificateInvalidError{Reason: x509.Expired}, true},
		{"tls alert cert revoked (44)", tls.AlertError(44), true},
		{"tls alert non-permanent (0)", tls.AlertError(0), false},
		{"slack invalid_auth", errors.New("slack invalid_auth"), true},
		{"slack token_revoked", errors.New("slack token_revoked"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsPermanentError(tc.err))
		})
	}
}

// TestRunWithBackoffStopsImmediatelyOnPermanentErrors verifies REM-03:
// zero retry loops on 401, 403, or revoked-cert errors.
func TestRunWithBackoffStopsImmediatelyOnPermanentErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"401 unauthorized", &HTTPStatusError{StatusCode: http.StatusUnauthorized}},
		{"403 forbidden", &HTTPStatusError{StatusCode: http.StatusForbidden}},
		{"revoked cert", ErrCertRevoked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			sleeps := 0
			var states []StreamStatus
			err := RunWithBackoff(context.Background(), "relay", BackoffConfig{
				Base:   10 * time.Millisecond,
				Max:    100 * time.Millisecond,
				Online: func(context.Context) bool { return true },
				Sleep: func(context.Context, time.Duration) error {
					sleeps++
					return nil
				},
				OnState: func(st StreamStatus) { states = append(states, st) },
			}, func(context.Context, func()) error {
				calls++
				return tc.err
			})
			assert.ErrorIs(t, err, tc.err)
			assert.Equal(t, 1, calls, "must stop after first permanent error with zero retries")
			assert.Equal(t, 0, sleeps, "must not sleep or retry on permanent error")
			require.NotEmpty(t, states)
			last := states[len(states)-1]
			assert.Equal(t, StateStopped, last.State)
			assert.True(t, last.PermanentError)
		})
	}
}

// TestRunWithBackoffOfflineAndSleepAware verifies REM-03:
// pauses without dialing while offline, settles after sleep/wake, and
// transitions through offline -> reconnecting -> connected cleanly.
func TestRunWithBackoffOfflineAndSleepAware(t *testing.T) {
	online := false
	woke := false
	offlineChecks := 0
	dialAttempts := 0
	var sleeps []time.Duration
	var states []StreamState

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := RunWithBackoff(ctx, "slack", BackoffConfig{
		Base:         100 * time.Millisecond,
		Max:          1 * time.Second,
		WakeCooldown: 250 * time.Millisecond,
		RandFloat64:  func() float64 { return 0.5 },
		Online: func(context.Context) bool {
			offlineChecks++
			if offlineChecks >= 3 {
				online = true
			}
			return online
		},
		SleepCheck: func() bool {
			if woke {
				woke = false
				return true
			}
			return false
		},
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
		OnState: func(st StreamStatus) {
			states = append(states, st.State)
		},
	}, func(_ context.Context, markConnected func()) error {
		dialAttempts++
		if dialAttempts == 1 {
			markConnected()
			// Simulate laptop sleep causing drop on first connected session.
			woke = true
			return errors.New("read tcp: i/o timeout")
		}
		markConnected()
		return nil // clean exit after reconnect
	})

	require.NoError(t, err)
	assert.Equal(t, 2, dialAttempts, "must not dial while offline")
	assert.Contains(t, states, StateOffline)
	assert.Contains(t, states, StateReconnecting)
	assert.Contains(t, states, StateConnected)
	assert.Contains(t, sleeps, 250*time.Millisecond, "must apply wake cooldown after sleep")
}

// TestSleepDetectorAndStatusTracker verifies REM-03 wake detection and status aggregation.
func TestSleepDetectorAndStatusTracker(t *testing.T) {
	t0 := time.Now()
	d := NewSleepDetector(15*time.Second, t0)
	assert.False(t, d.Check(t0.Add(time.Second)))
	d.NotifyWake()
	assert.True(t, d.Check(t0.Add(2*time.Second)))
	assert.False(t, d.Check(t0.Add(3*time.Second)))

	tracker := NewStatusTracker()
	assert.Equal(t, StreamState(""), tracker.Snapshot().State)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		tracker.Update(StreamStatus{Transport: "slack", State: StateConnected})
	}()
	go func() {
		defer wg.Done()
		tracker.Update(StreamStatus{Transport: "relay", State: StateReconnecting, LastError: "dial timeout"})
	}()
	wg.Wait()

	snap := tracker.Snapshot()
	assert.Equal(t, StateReconnecting, snap.State)
	assert.Equal(t, "dial timeout", snap.Detail)
	assert.Len(t, snap.Transports, 2)

	tracker.Update(StreamStatus{Transport: "slack", State: StateOffline, LastError: "network offline"})
	assert.Equal(t, StateOffline, tracker.Snapshot().State)

	tracker.Update(StreamStatus{Transport: "relay", State: StateStopped, PermanentError: true, LastError: "http 401"})
	assert.Equal(t, StateStopped, tracker.Snapshot().State)
}

func TestBackoffConfigAndHelpers(t *testing.T) {
	assert.Equal(t, "http 401", (&HTTPStatusError{StatusCode: 401}).Error())
	assert.Equal(t, "http 403: denied", (&HTTPStatusError{StatusCode: 403, Body: "denied"}).Error())

	norm := (BackoffConfig{Base: 5 * time.Second, Max: 1 * time.Second, WakeCooldown: -time.Second}).Normalized()
	assert.Equal(t, 5*time.Second, norm.Max)
	assert.Equal(t, time.Duration(0), norm.WakeCooldown)

	// Clamp RandFloat64 and negative attempts.
	cLow := BackoffConfig{Base: time.Second, Max: 10 * time.Second, RandFloat64: func() float64 { return -0.5 }}
	assert.Equal(t, time.Duration(0), cLow.FullJitterDelay(-3))
	cHigh := BackoffConfig{Base: time.Second, Max: 10 * time.Second, RandFloat64: func() float64 { return 2.5 }}
	assert.Equal(t, time.Second, cHigh.FullJitterDelay(0))

	// sleepContext zero, normal, and cancelled.
	assert.NoError(t, sleepContext(context.Background(), 0))
	assert.NoError(t, sleepContext(context.Background(), time.Millisecond))
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	assert.ErrorIs(t, sleepContext(cctx, time.Second), context.Canceled)

	// DefaultOnlineCheck executes cleanly without panicking.
	_ = DefaultOnlineCheck(context.Background())

	// SleepDetector with zero threshold & initial zero time.
	sd := NewSleepDetector(0, time.Time{})
	assert.False(t, sd.Check(time.Now()))

	// StatusTracker nil safety, empty transport ignored, and precedence.
	var nilTracker *StatusTracker
	nilTracker.Update(StreamStatus{Transport: "slack", State: StateConnected})
	assert.Equal(t, BridgeStatus{}, nilTracker.Snapshot())

	tr := NewStatusTracker()
	tr.Update(StreamStatus{Transport: "", State: StateConnected})
	assert.Empty(t, tr.Snapshot().Transports)
	tr.Update(StreamStatus{Transport: "a", State: StateConnecting})
	tr.Update(StreamStatus{Transport: "b", State: StateStopped})
	tr.Update(StreamStatus{Transport: "c", State: StateDisabled})
	assert.Equal(t, StateConnecting, tr.Snapshot().State)
}

func TestRunWithBackoffCancellation(t *testing.T) {
	t.Run("cancelled before start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := RunWithBackoff(ctx, "slack", BackoffConfig{}, func(context.Context, func()) error { return nil })
		assert.ErrorIs(t, err, context.Canceled)
	})
	t.Run("cancelled during wake cooldown", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var gotCooldown time.Duration
		err := RunWithBackoff(ctx, "slack", BackoffConfig{
			SleepCheck: func() bool { return true },
			Sleep: func(_ context.Context, d time.Duration) error {
				gotCooldown = d
				cancel()
				return context.Canceled
			},
		}, func(context.Context, func()) error { return nil })
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, DefaultWakeCooldown, gotCooldown)
	})
	t.Run("pre-dial wake settles then connects cleanly", func(t *testing.T) {
		woke := true
		err := RunWithBackoff(context.Background(), "slack", BackoffConfig{
			Online: func(context.Context) bool { return true },
			SleepCheck: func() bool {
				res := woke
				woke = false
				return res
			},
			Sleep: func(context.Context, time.Duration) error { return nil },
		}, func(context.Context, func()) error { return nil })
		assert.NoError(t, err)
	})
	t.Run("cancelled during offline wait", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		err := RunWithBackoff(ctx, "slack", BackoffConfig{
			Online: func(context.Context) bool { return false },
			Sleep: func(context.Context, time.Duration) error {
				cancel()
				return context.Canceled
			},
		}, func(context.Context, func()) error { return nil })
		assert.ErrorIs(t, err, context.Canceled)
	})
	t.Run("transient failure then cancel during reconnect sleep", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		onlineCalls := 0
		err := RunWithBackoff(ctx, "slack", BackoffConfig{
			Base: 10 * time.Millisecond,
			Online: func(context.Context) bool {
				onlineCalls++
				return onlineCalls == 1 // goes offline after disconnect
			},
			Sleep: func(context.Context, time.Duration) error {
				cancel()
				return context.Canceled
			},
		}, func(context.Context, func()) error {
			return errors.New("temporary drop")
		})
		assert.ErrorIs(t, err, context.Canceled)
	})
	t.Run("transient error with cancelled ctx returns ctx.Err", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		err := RunWithBackoff(ctx, "slack", BackoffConfig{
			Online: func(context.Context) bool { return true },
		}, func(context.Context, func()) error {
			cancel()
			return errors.New("closed")
		})
		assert.ErrorIs(t, err, context.Canceled)
	})
}

type retryEvent struct {
	attempt int
	delay   time.Duration
	err     error
}

func TestRunWithBackoffHooksOnRetry(t *testing.T) {
	errDial1 := errors.New("dial timeout 1")
	errDial2 := errors.New("dial timeout 2")
	errDrop := errors.New("stream reset")
	errWake := errors.New("wake disconnect")

	var retries []retryEvent
	var permErr error
	woke := false
	step := 0

	err := RunWithBackoff(context.Background(), "relay", BackoffConfig{
		Base:         100 * time.Millisecond,
		Max:          1 * time.Second,
		WakeCooldown: 250 * time.Millisecond,
		RandFloat64:  func() float64 { return 0.5 },
		Online:       func(context.Context) bool { return true },
		Sleep:        func(context.Context, time.Duration) error { return nil },
		SleepCheck: func() bool {
			if !woke {
				return false
			}
			woke = false
			return true
		},
		Hooks: BackoffHooks{
			OnRetry: func(attempt int, delay time.Duration, err error) {
				retries = append(retries, retryEvent{attempt: attempt, delay: delay, err: err})
			},
			OnPermanentError: func(err error) { permErr = err },
		},
	}, func(_ context.Context, markConnected func()) error {
		step++
		switch step {
		case 1:
			return errDial1
		case 2:
			return errDial2
		case 3:
			markConnected()
			return errDrop
		case 4:
			woke = true
			return errWake
		default:
			markConnected()
			return nil
		}
	})

	require.NoError(t, err)
	assert.NoError(t, permErr)
	assert.Equal(t, []retryEvent{
		{attempt: 1, delay: 50 * time.Millisecond, err: errDial1},
		{attempt: 2, delay: 100 * time.Millisecond, err: errDial2},
		{attempt: 1, delay: 50 * time.Millisecond, err: errDrop},
		{attempt: 0, delay: 250 * time.Millisecond, err: errWake},
	}, retries)
}

func TestRunWithBackoffHooksOnPermanentError(t *testing.T) {
	errEOF := errors.New("eof")
	cases := []struct {
		name        string
		errs        []error
		wantPerm    error
		wantRetries []retryEvent
	}{
		{
			name:     "immediate 401",
			errs:     []error{&HTTPStatusError{StatusCode: http.StatusUnauthorized}},
			wantPerm: &HTTPStatusError{StatusCode: http.StatusUnauthorized},
		},
		{
			name:     "immediate 403",
			errs:     []error{&HTTPStatusError{StatusCode: http.StatusForbidden}},
			wantPerm: &HTTPStatusError{StatusCode: http.StatusForbidden},
		},
		{
			name:     "immediate revoked cert",
			errs:     []error{ErrCertRevoked},
			wantPerm: ErrCertRevoked,
		},
		{
			name:        "transient then auth rejected",
			errs:        []error{errEOF, ErrAuthRejected},
			wantPerm:    ErrAuthRejected,
			wantRetries: []retryEvent{{attempt: 1, delay: 10 * time.Millisecond, err: errEOF}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var retries []retryEvent
			var permErrs []error
			idx := 0

			err := RunWithBackoff(context.Background(), "relay", BackoffConfig{
				Base:        10 * time.Millisecond,
				Max:         100 * time.Millisecond,
				RandFloat64: func() float64 { return 1.0 },
				Online:      func(context.Context) bool { return true },
				Sleep:       func(context.Context, time.Duration) error { return nil },
				Hooks: BackoffHooks{
					OnRetry: func(attempt int, delay time.Duration, err error) {
						retries = append(retries, retryEvent{attempt: attempt, delay: delay, err: err})
					},
					OnPermanentError: func(err error) {
						permErrs = append(permErrs, err)
					},
				},
			}, func(context.Context, func()) error {
				e := tc.errs[idx]
				idx++
				return e
			})

			assert.Equal(t, tc.wantPerm, err)
			assert.Equal(t, []error{tc.wantPerm}, permErrs)
			assert.Equal(t, tc.wantRetries, retries)
		})
	}
}
