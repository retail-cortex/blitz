// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package orgsync saves and shares an organization workspace with sync on
// (spec_053_enterprise EN-62 to EN-64): Blitz's service, not the window,
// runs it, so it goes on with the window closed. A change on disk starts
// a timer; a few seconds after the last one, and never while a turn runs
// in the workspace, everything is committed and pushed. Others' changes
// are fetched when it starts, when the watch stream names a commit, now
// and then, and before each push, and merged between turns. A file both
// changed keeps both versions: the other person's under its name, this
// person's beside it as "name (conflict, Ana).ext". Its state is said in
// words, never in Git's.
package orgsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/secretscan"
)

// States of a workspace's sync (EN-64).
const (
	Saved     = "saved"
	Saving    = "saving"
	Offline   = "offline"    // its saves wait on this computer
	SignedOut = "signed_out" // sign in to sync
	Conflicts = "conflicts"  // both versions kept
	// Refused is the service turning this person's saves down: it was
	// reached, so it isn't Offline; Err says why, in Git's words.
	Refused = "refused"
	// Secrets is a save held back on this computer: what it would send
	// holds what looks like an API key or another secret (Err names
	// where), and nothing goes until it's taken out.
	Secrets = "secrets"
)

// Failed is whether a sync's state means the service hasn't got this
// computer's saves: Offline, SignedOut, Refused or Secrets. The service
// says so with the state (GetOrgSync's failed), so the clients needn't
// keep their own list.
func Failed(state string) bool {
	switch state {
	case Offline, SignedOut, Refused, Secrets:
		return true
	}
	return false
}

// refusals are what Git says when the remote was reached and turned a
// push down (beside a push behind others', which sync takes first).
var refusals = []string{"remote unpack failed", "remote rejected", "remote failure", "pre-receive hook declined", "protected branch"}

// State is a workspace's sync now.
type State struct {
	State string
	// Pairs are the files with both versions kept: each the shared one and
	// this person's copy beside it.
	Pairs [][2]string
	// Err is the last failure, in Git's words, for the log.
	Err string
}

// Git runs git with args in dir, with the organization's credential
// helper, and gives its output; a failure's error carries its output.
type Git func(ctx context.Context, dir string, args ...string) ([]byte, error)

// ErrSignedOut is what Git's failure means when Blitz isn't signed in to
// the organization: no credential for its host.
var ErrSignedOut = errors.New("signed out of the organization")

// Syncer keeps one workspace in step.
type Syncer struct {
	Dir string
	Git Git
	// Upstream is the Git remote that's the organization's ("origin"): a
	// folder shared with it keeps its own origin.
	Upstream string
	// Who names the person in the saves' messages ("Ana").
	Who string
	// Busy reports whether a turn is running in the workspace now.
	Busy func() bool
	// SignedIn reports whether Blitz is signed in to the organization.
	SignedIn func() bool
	// Quiet is how long after the last change it saves (5 s); Poll how
	// often it looks for changes (2 s); Fetch how often it fetches with no
	// news from the watch stream (1 min).
	Quiet, Poll, Fetch time.Duration
	// Now is the clock (time.Now).
	Now func() time.Time
	// OnState hears each change of state.
	OnState func(State)

	mu      sync.Mutex
	state   State
	remote  chan struct{}
	asked   chan chan State // SaveNow's, answered with the state after
	status  string          // git status as last seen
	held    string          // git status when a save was held back for secrets
	changed time.Time       // when it last changed
}

func (s *Syncer) upstream() string {
	if s.Upstream != "" {
		return s.Upstream
	}
	return "origin"
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// State is the sync's state now.
func (s *Syncer) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *Syncer) set(st State) {
	s.mu.Lock()
	same := s.state.State == st.State && fmt.Sprint(s.state.Pairs) == fmt.Sprint(st.Pairs)
	s.state = st
	s.mu.Unlock()
	if !same && s.OnState != nil {
		s.OnState(st)
	}
}

// Remote says the watch stream named a commit: it's fetched and merged
// between turns.
func (s *Syncer) Remote() {
	s.mu.Lock()
	ch := s.remote
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// ErrNotRunning is SaveNow before Run, or after it ended.
var ErrNotRunning = errors.New("this workspace's sync isn't running")

// ErrBusy is SaveNow while a turn runs: what the agent is changing saves
// when it ends.
var ErrBusy = errors.New("a turn is running in the workspace: its changes save when it ends")

// SaveNow saves what's changed and sends what's waiting at once, rather
// than after the quiet spell or the next minute's try, taking others'
// changes first, and is the state after.
func (s *Syncer) SaveNow(ctx context.Context) (State, error) {
	s.mu.Lock()
	asked := s.asked
	s.mu.Unlock()
	if asked == nil {
		return State{}, ErrNotRunning
	}
	if s.busy() {
		return s.State(), ErrBusy
	}
	done := make(chan State, 1)
	select {
	case asked <- done:
	case <-ctx.Done():
		return State{}, ctx.Err()
	}
	select {
	case st := <-done:
		return st, nil
	case <-ctx.Done():
		return State{}, ctx.Err()
	}
}

// saveNow is SaveNow's save, in Run.
func (s *Syncer) saveNow(ctx context.Context) State {
	s.set(State{State: Saving, Pairs: s.State().Pairs})
	if !s.take(ctx) {
		return s.State()
	}
	_, shared := s.Git(ctx, s.Dir, "rev-parse", "--verify", "-q", s.upstream()+"/main")
	if shared != nil || s.ahead(ctx) {
		s.push(ctx)
	} else if s.State().State == Saving {
		s.settle()
	}
	return s.State()
}

// Run keeps the workspace in step until ctx ends.
func (s *Syncer) Run(ctx context.Context) {
	s.mu.Lock()
	s.remote = make(chan struct{}, 1)
	remote := s.remote
	s.asked = make(chan chan State)
	asked := s.asked
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.asked = nil
		s.mu.Unlock()
	}()
	poll := time.NewTicker(or(s.Poll, 2*time.Second))
	defer poll.Stop()
	fetch := time.NewTicker(or(s.Fetch, time.Minute))
	defer fetch.Stop()
	want := true // others' changes to take, once no turn runs
	for {
		s.step(ctx, &want)
		select {
		case <-ctx.Done():
			return
		case <-remote:
			want = true
		case done := <-asked:
			done <- s.saveNow(ctx)
		case <-fetch.C:
			want = true
		case <-poll.C:
		}
	}
}

// step runs one sync pass between turns: taking pending remote changes
// and saving local changes once the quiet window has elapsed.
func (s *Syncer) step(ctx context.Context, want *bool) {
	if *want && !s.busy() {
		s.syncPending(ctx)
		*want = false
	}
	if s.due() && !s.busy() {
		s.save(ctx)
	}
}

// syncPending takes others' changes, then pushes local saves or settles
// when nothing remains to send.
func (s *Syncer) syncPending(ctx context.Context) {
	// Others' changes in, then this person's saves out. Asked
	// again, ahead can have changed since take asked (Changes
	// pushed meanwhile): nothing left to send is in step, not
	// stateless until the next fetch.
	if !s.take(ctx) {
		return
	}
	if s.ahead(ctx) {
		s.push(ctx)
	} else {
		s.settle()
	}
}

func (s *Syncer) busy() bool { return s.Busy != nil && s.Busy() }

// due reports whether there are changes to save, quiet long enough.
func (s *Syncer) due() bool {
	out, err := s.Git(context.Background(), s.Dir, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return false
	}
	st := string(out)
	s.mu.Lock()
	defer s.mu.Unlock()
	if st != s.status {
		s.status, s.changed = st, s.now()
	}
	return st != "" && st != s.held && s.now().Sub(s.changed) >= or(s.Quiet, 5*time.Second)
}

// failed sets the state for err: signed out, refused by the service, else
// offline (its saves wait on this computer).
func (s *Syncer) failed(err error) {
	st := Offline
	switch {
	case (s.SignedIn != nil && !s.SignedIn()) || errors.Is(err, ErrSignedOut):
		st = SignedOut
	case slices.ContainsFunc(refusals, func(r string) bool { return strings.Contains(err.Error(), r) }):
		st = Refused
	}
	s.set(State{State: st, Pairs: s.State().Pairs, Err: err.Error()})
}

// errSecrets is a save held back for the secrets in it.
type errSecrets struct{ where string }

func (e errSecrets) Error() string {
	return "not saved: these look like secrets: " + e.where + ". Take them out (keep them in the keychain or an ignored file), or mark a false alarm with " + secretscan.AllowMarker + " on its line"
}

// settle is Saved, or Conflicts while both versions of a file are kept.
func (s *Syncer) settle() {
	st := State{State: Saved}
	for _, p := range s.State().Pairs {
		if _, err := os.Stat(filepath.Join(s.Dir, p[1])); err == nil {
			st.Pairs = append(st.Pairs, p)
		}
	}
	if len(st.Pairs) > 0 {
		st.State = Conflicts
	}
	s.set(st)
}
