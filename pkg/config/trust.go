// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/atomicfile"
)

// What a person decided about a workspace's project settings, for the
// content they saw (Project.Hash).
const (
	TrustNone     = "none"     // nothing to trust: no tier B settings
	TrustNew      = "new"      // not asked yet
	TrustChanged  = "changed"  // trusted or declined, but the content has changed since
	TrustTrusted  = "trusted"  // trusted, as it is now
	TrustDeclined = "declined" // declined, as it is now
)

// TrustStore keeps the decisions in trust.json in the settings
// directory, by canonical workspace directory. Writes are atomic.
type TrustStore struct {
	path string
	mu   sync.Mutex
}

// trustEntry is one workspace's decision.
type trustEntry struct {
	Hash    string    `json:"hash"`
	Trusted bool      `json:"trusted"`
	At      time.Time `json:"at"`
}

// OpenTrustStore is the store in settings directory dir (as ConfigDir
// returns).
func OpenTrustStore(dir string) *TrustStore {
	return &TrustStore{path: filepath.Join(dir, "trust.json")}
}

// OpenCodeTrustStore opens the decisions about workspaces' own code that
// language servers would run (spec_037 VE-43a): code-trust.json in dir,
// apart from the project settings' trust.
func OpenCodeTrustStore(dir string) *TrustStore {
	return &TrustStore{path: filepath.Join(dir, "code-trust.json")}
}

// CanonicalWorkspace is the key a workspace's trust is kept under: its
// absolute path with symbolic links resolved, and nothing read from the
// workspace itself.
func CanonicalWorkspace(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// State is the decision for workspace dir's content hash ("" when there
// is nothing to trust).
func (s *TrustStore) State(dir, hash string) string {
	if hash == "" {
		return TrustNone
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.readLocked()[dir]
	switch {
	case !ok:
		return TrustNew
	case e.Hash != hash:
		return TrustChanged
	case e.Trusted:
		return TrustTrusted
	}
	return TrustDeclined
}

// Set records the decision for workspace dir's content hash.
func (s *TrustStore) Set(dir, hash string, trusted bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := s.readLocked()
	all[dir] = trustEntry{Hash: hash, Trusted: trusted, At: time.Now().UTC()}
	return s.writeLocked(all)
}

// Forget removes the decision for workspace dir, so it's asked again.
func (s *TrustStore) Forget(dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := s.readLocked()
	if _, ok := all[dir]; !ok {
		return nil
	}
	delete(all, dir)
	return s.writeLocked(all)
}

// readLocked reads the decisions; a missing or damaged file has none.
func (s *TrustStore) readLocked() map[string]trustEntry {
	var f struct {
		Workspaces map[string]trustEntry `json:"workspaces"`
	}
	if _, err := atomicfile.ReadJSONOrQuarantine(s.path, &f); err != nil {
		slog.Warn("trust store unreadable; using empty defaults", "path", s.path, "error", err)
	}
	if f.Workspaces == nil {
		f.Workspaces = map[string]trustEntry{}
	}
	return f.Workspaces
}

func (s *TrustStore) writeLocked(all map[string]trustEntry) error {
	if err := guardTestWrite(s.path); err != nil {
		return err
	}
	err := atomicfile.WriteJSON(s.path, struct {
		Version    int                   `json:"version"`
		Workspaces map[string]trustEntry `json:"workspaces"`
	}{1, all}, 0o600)
	if err != nil {
		return errors.Join(errors.New("saving the trust decision"), err)
	}
	return nil
}
