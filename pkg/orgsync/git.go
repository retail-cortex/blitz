// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package orgsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/retail-cortex/blitz/pkg/secretscan"
)

// save commits everything and pushes it, taking others' changes first.
func (s *Syncer) save(ctx context.Context) {
	s.set(State{State: Saving, Pairs: s.State().Pairs})
	if err := s.commit(ctx); err != nil {
		if errors.As(err, new(errSecrets)) {
			// Not tried again until something changes.
			out, _ := s.Git(ctx, s.Dir, "status", "--porcelain=v1", "--untracked-files=all")
			s.mu.Lock()
			s.held = string(out)
			s.mu.Unlock()
			s.set(State{State: Secrets, Pairs: s.State().Pairs, Err: err.Error()})
			return
		}
		s.failed(err)
		return
	}
	s.push(ctx)
}

// commit saves what's changed on this computer, saying who changed what.
func (s *Syncer) commit(ctx context.Context) error {
	if _, err := s.Git(ctx, s.Dir, "add", "-A"); err != nil {
		return err
	}
	files, _ := s.Git(ctx, s.Dir, "diff", "--cached", "--name-only")
	if err := s.scan(ctx); err != nil {
		return err
	}
	if names := lines(files); len(names) > 0 {
		if _, err := s.Git(ctx, s.Dir, "commit", "-q", "-m", message(s.Who, names)); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.status, s.held = "", ""
	s.mu.Unlock()
	return nil
}

// scan is errSecrets when a file about to be saved holds what looks like
// a secret (spec_053 EN-62): what sync sends goes to every member and
// the service's history.
func (s *Syncer) scan(ctx context.Context) error {
	added, _ := s.Git(ctx, s.Dir, "diff", "--cached", "--name-only", "--diff-filter=ACMR")
	var where []string
	for _, name := range lines(added) {
		data, err := s.Git(ctx, s.Dir, "show", ":"+name)
		if err != nil {
			continue
		}
		for _, f := range secretscan.Scan(name, data) {
			where = append(where, fmt.Sprintf("%s:%d (%s %s)", f.Path, f.Line, f.Kind, f.Masked))
		}
	}
	if len(where) == 0 {
		return nil
	}
	if len(where) > 5 {
		where = append(where[:5], fmt.Sprintf("and %d more", len(where)-5))
	}
	return errSecrets{strings.Join(where, "; ")}
}

// push sends the saves, taking others' first when the push is refused, up
// to three times.
func (s *Syncer) push(ctx context.Context) {
	var err error
	for range 3 {
		if _, err = s.Git(ctx, s.Dir, "push", "-q", s.upstream(), "HEAD:main"); err == nil {
			s.settle()
			return
		}
		if !s.take(ctx) {
			break
		}
	}
	s.failed(err)
}

// ahead reports whether this computer has saves the service hasn't.
func (s *Syncer) ahead(ctx context.Context) bool {
	if _, err := s.Git(ctx, s.Dir, "rev-parse", "--verify", "-q", s.upstream()+"/main"); err != nil {
		// Nothing shared yet: any commit here is ahead.
		_, err := s.Git(ctx, s.Dir, "rev-parse", "--verify", "-q", "HEAD")
		return err == nil
	}
	out, err := s.Git(ctx, s.Dir, "rev-list", "--count", s.upstream()+"/main..HEAD")
	return err == nil && strings.TrimSpace(string(out)) != "0"
}

// take fetches and merges others' changes, keeping both versions of a
// file both changed (EN-63); false when it couldn't fetch.
func (s *Syncer) take(ctx context.Context) bool {
	// This person's changes first, so nothing of theirs is in the way.
	if err := s.commit(ctx); err != nil {
		s.failed(err)
		return false
	}
	if _, err := s.Git(ctx, s.Dir, "fetch", "-q", s.upstream()); err != nil {
		s.failed(err)
		return false
	}
	upstream := s.upstream() + "/main"
	if _, err := s.Git(ctx, s.Dir, "rev-parse", "--verify", "-q", upstream); err != nil {
		// Nothing shared yet: what's here goes out (ahead says so), or
		// there's nothing to do; either way the sync has a state, not
		// none until the next fetch.
		if !s.ahead(ctx) {
			s.settle()
		}
		return true
	}
	if _, err := s.Git(ctx, s.Dir, "merge", "-q", "--no-edit", upstream); err == nil {
		if !s.ahead(ctx) {
			s.settle()
		}
		return true
	}
	if _, err := s.Git(ctx, s.Dir, "rev-parse", "-q", "--verify", "MERGE_HEAD"); err != nil {
		s.failed(errors.New("others' changes couldn't be taken"))
		return false
	}
	pairs, err := s.keepBoth(ctx)
	if err != nil {
		_, _ = s.Git(ctx, s.Dir, "merge", "--abort")
		s.failed(err)
		return false
	}
	st := s.State()
	st.Pairs = append(st.Pairs, pairs...)
	s.set(State{State: Conflicts, Pairs: st.Pairs})
	return true
}

// keepBoth ends a merge that stopped on conflicts: the shared version of
// each file under its name, this person's beside it, and a file one
// deleted and the other changed kept as changed.
func (s *Syncer) keepBoth(ctx context.Context) ([][2]string, error) {
	out, err := s.Git(ctx, s.Dir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, err
	}
	var pairs [][2]string
	for _, name := range lines(out) {
		pair, kept, err := s.resolveConflict(ctx, name)
		if err != nil {
			return nil, err
		}
		if kept {
			pairs = append(pairs, pair)
		}
	}
	if _, err := s.Git(ctx, s.Dir, "add", "-A"); err != nil {
		return nil, err
	}
	if _, err := s.Git(ctx, s.Dir, "commit", "-q", "--no-edit", "-m", fmt.Sprintf("%s: both versions kept", s.Who)); err != nil {
		return nil, err
	}
	return pairs, nil
}

// resolveConflict resolves a single unmerged file: keeping both versions
// when both sides changed it, or keeping the changed side when the other
// side deleted it.
func (s *Syncer) resolveConflict(ctx context.Context, name string) ([2]string, bool, error) {
	ours, oursErr := s.Git(ctx, s.Dir, "show", ":2:"+name)
	_, theirsErr := s.Git(ctx, s.Dir, "show", ":3:"+name)
	switch {
	case oursErr != nil && theirsErr != nil: // neither can be read: nothing to go on
		return [2]string{}, false, oursErr
	case theirsErr != nil: // they deleted it; this person changed it
		_, err := s.Git(ctx, s.Dir, "checkout", "--ours", "--", name)
		return [2]string{}, false, err
	case oursErr != nil: // this person deleted it; they changed it
		_, err := s.Git(ctx, s.Dir, "checkout", "--theirs", "--", name)
		return [2]string{}, false, err
	default:
		if _, err := s.Git(ctx, s.Dir, "checkout", "--theirs", "--", name); err != nil {
			return [2]string{}, false, err
		}
		copyName := conflictName(name, s.Who)
		if err := os.WriteFile(filepath.Join(s.Dir, copyName), ours, 0o644); err != nil {
			return [2]string{}, false, err
		}
		return [2]string{name, copyName}, true, nil
	}
}

// conflictName is this person's copy's name beside the shared one:
// "plan (conflict, Ana).md".
func conflictName(name, who string) string {
	ext := filepath.Ext(name)
	return strings.TrimSuffix(name, ext) + " (conflict, " + who + ")" + ext
}

// message says who changed what (EN-62): "Ana: edited plan.md", or "Ana:
// 4 files".
func message(who string, files []string) string {
	if len(files) == 1 {
		return fmt.Sprintf("%s: edited %s", who, files[0])
	}
	return fmt.Sprintf("%s: %d files", who, len(files))
}

func lines(b []byte) []string {
	var out []string
	for _, l := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		if len(l) > 0 {
			out = append(out, string(l))
		}
	}
	return out
}
