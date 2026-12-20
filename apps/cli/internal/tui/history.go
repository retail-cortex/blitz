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

package tui

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/atomicfile"
)

const (
	defaultHistoryLimit    = 1000
	maxHistoryLineBytes    = 8 << 20 // 8 MiB per history line when loading
	historyDirPermissions  = 0o700
	historyFilePermissions = 0o600
)

// historyStore manages persistent, multi-line-safe prompt history with draft
// preservation during navigation and incremental reverse search.
type historyStore struct {
	mu       sync.Mutex
	path     string
	limit    int
	entries  []string
	cursor   int
	browsing bool
	draft    string
}

// newHistoryStore opens (or creates owner-only) the history file at path and
// loads existing entries, keeping at most limit most recent entries. An empty
// path creates an in-memory-only store.
func newHistoryStore(path string, limit int) (*historyStore, error) {
	if limit <= 0 {
		limit = defaultHistoryLimit
	}
	h := &historyStore{
		path:  path,
		limit: limit,
	}
	if path != "" {
		if err := h.Load(); err != nil {
			return nil, err
		}
	}
	return h, nil
}

// Load reads entries from the configured history file, creating the parent
// directory (0700) and file (0600) if they do not exist yet. Multi-line
// JSON-escaped lines and legacy plain-text lines are both supported.
func (h *historyStore) Load() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(h.path), historyDirPermissions); err != nil {
		return fmt.Errorf("create history directory: %w", err)
	}
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_RDONLY, historyFilePermissions)
	if err != nil {
		return fmt.Errorf("open history file: %w", err)
	}
	defer f.Close()

	var loaded []string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), maxHistoryLineBytes)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		entry := decodeHistoryLine(line)
		if strings.TrimSpace(entry) == "" {
			continue
		}
		loaded = append(loaded, entry)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read history file: %w", err)
	}
	if len(loaded) > h.limit {
		loaded = loaded[len(loaded)-h.limit:]
	}
	h.entries = loaded
	h.resetNavLocked()
	return nil
}

// Save writes all entries atomically to the history file with 0600 permissions.
func (h *historyStore) Save() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.saveLocked()
}

func (h *historyStore) saveLocked() error {
	if h.path == "" {
		return nil
	}
	var buf bytes.Buffer
	for _, entry := range h.entries {
		encoded, _ := json.Marshal(entry)
		buf.Write(encoded)
		buf.WriteByte('\n')
	}
	return atomicfile.MkdirWrite(h.path, buf.Bytes(), historyDirPermissions, historyFilePermissions)
}

// Add appends entry to the history, skipping empty/whitespace-only entries and
// consecutive duplicates, enforcing the HistorySize cap, and saving to disk
// when a path is configured.
func (h *historyStore) Add(entry string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	norm := normalizeNewlines(entry)
	if strings.TrimSpace(norm) == "" {
		h.resetNavLocked()
		return nil
	}
	if len(h.entries) > 0 && h.entries[len(h.entries)-1] == norm {
		h.resetNavLocked()
		return nil
	}
	h.entries = append(h.entries, norm)
	if len(h.entries) > h.limit {
		h.entries = h.entries[len(h.entries)-h.limit:]
	}
	h.resetNavLocked()
	return h.saveLocked()
}

// Merge incorporates seeded session prompts while preserving locally recorded
// entries (such as /slash and !shell commands), then resets navigation state.
func (h *historyStore) Merge(seeded []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries = mergeHistoryEntries(h.entries, seeded, h.limit)
	h.resetNavLocked()
}

// ResetNav clears history browsing state so the next Prev captures a fresh draft.
func (h *historyStore) ResetNav() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.resetNavLocked()
}

func (h *historyStore) resetNavLocked() {
	h.cursor = len(h.entries)
	h.browsing = false
	h.draft = ""
}

// Browsing reports whether navigation is currently positioned on a recalled
// history entry (false once Next restores the saved draft or after ResetNav).
func (h *historyStore) Browsing() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.browsing
}

// Prev steps backward to an older history entry. On the first call after
// ResetNav, currentDraft is saved so stepping back down with Next restores it.
func (h *historyStore) Prev(currentDraft string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.entries) == 0 {
		return "", false
	}
	if !h.browsing {
		h.draft = currentDraft
		h.browsing = true
		h.cursor = len(h.entries) - 1
		return h.entries[h.cursor], true
	}
	if h.cursor <= 0 {
		return "", false
	}
	h.cursor--
	return h.entries[h.cursor], true
}

// Next steps forward to a newer history entry, restoring the saved draft once
// stepping past the newest entry.
func (h *historyStore) Next() (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.browsing {
		return "", false
	}
	h.cursor++
	if h.cursor >= len(h.entries) {
		h.cursor = len(h.entries)
		h.browsing = false
		draft := h.draft
		h.draft = ""
		return draft, true
	}
	return h.entries[h.cursor], true
}

// Search performs a case-insensitive reverse substring search starting at
// startIdx (inclusive) and walking backward toward 0. Values of startIdx >=
// Len() are clamped to Len()-1; values < 0 return (-1, "", false).
func (h *historyStore) Search(query string, startIdx int) (idx int, entry string, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.entries) == 0 || startIdx < 0 {
		return -1, "", false
	}
	if startIdx >= len(h.entries) {
		startIdx = len(h.entries) - 1
	}
	q := strings.ToLower(query)
	for i := startIdx; i >= 0; i-- {
		if q == "" || strings.Contains(strings.ToLower(h.entries[i]), q) {
			return i, h.entries[i], true
		}
	}
	return -1, "", false
}

// Len returns the number of stored entries.
func (h *historyStore) Len() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.entries)
}

// Entries returns a copy of all stored history entries, oldest first.
func (h *historyStore) Entries() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.entries)
}

// ExtractSessionPrompts extracts user-authored prompts and steer messages from
// a session transcript (Role == "user" and Kind == "" or "steer"), excluding
// system-injected messages such as "hook", "plan", and "task".
func ExtractSessionPrompts(messages []api.Message) []string {
	raw := make([]string, 0, len(messages))
	for _, m := range messages {
		if m.Role != "user" {
			continue
		}
		if m.Kind != "" && m.Kind != "steer" {
			continue
		}
		raw = append(raw, m.Text)
	}
	return sanitizeHistoryEntries(raw, 0)
}

// sanitizeHistoryEntries normalizes line endings, skips blank/whitespace-only
// entries and consecutive duplicates, and retains at most limit newest entries
// when limit > 0.
func sanitizeHistoryEntries(entries []string, limit int) []string {
	var out []string
	for _, raw := range entries {
		norm := normalizeNewlines(raw)
		if strings.TrimSpace(norm) == "" {
			continue
		}
		if len(out) > 0 && out[len(out)-1] == norm {
			continue
		}
		out = append(out, norm)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// mergeHistoryEntries combines locally recorded session entries (which may
// include /slash and !shell commands absent from LLM transcripts) with prompts
// extracted from the session transcript, preserving relative order and
// collapsing consecutive duplicates.
func mergeHistoryEntries(existing, seeded []string, limit int) []string {
	cleanExisting := sanitizeHistoryEntries(existing, limit)
	cleanSeeded := sanitizeHistoryEntries(seeded, limit)
	if len(cleanExisting) == 0 {
		return cleanSeeded
	}
	if len(cleanSeeded) == 0 {
		return cleanExisting
	}
	merged := make([]string, 0, len(cleanExisting)+len(cleanSeeded))
	eIdx := 0
	for _, prompt := range cleanSeeded {
		found := -1
		for i := eIdx; i < len(cleanExisting); i++ {
			if cleanExisting[i] == prompt {
				found = i
				break
			}
		}
		if found != -1 {
			merged = append(merged, cleanExisting[eIdx:found+1]...)
			eIdx = found + 1
		} else {
			merged = append(merged, prompt)
		}
	}
	merged = append(merged, cleanExisting[eIdx:]...)
	return sanitizeHistoryEntries(merged, limit)
}

// decodeHistoryLine decodes a JSON-encoded history line, falling back cleanly
// to legacy plain-text lines.
func decodeHistoryLine(line string) string {
	if len(line) >= 2 && line[0] == '"' && line[len(line)-1] == '"' {
		var s string
		if err := json.Unmarshal([]byte(line), &s); err == nil {
			return normalizeNewlines(s)
		}
	}
	return normalizeNewlines(line)
}
