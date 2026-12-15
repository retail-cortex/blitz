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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHistoryStorePersistenceAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "history")

	h, err := newHistoryStore(path, 10)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	require.NoError(t, h.Add("first prompt"))
	require.NoError(t, h.Add("line1\r\nline2\nline3"))
	require.NoError(t, h.Add(`say "hello" \ world`))

	// File stays 0600 after atomic save.
	info, err = os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// Reload in a fresh store and confirm exact round-trip of multi-line & quoted entries.
	reloaded, err := newHistoryStore(path, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"first prompt",
		"line1\nline2\nline3",
		`say "hello" \ world`,
	}, reloaded.Entries())
}

func TestHistoryStoreLegacyPlainTextAndCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history")
	raw := "/help\n" +
		"explain \"foo\" and \"bar\"\n" +
		"\"multi\\nline\"\n" +
		"   \n" +
		"fourth entry\n"
	require.NoError(t, os.WriteFile(path, []byte(raw), 0o600))

	h, err := newHistoryStore(path, 3)
	require.NoError(t, err)
	assert.Equal(t, []string{
		`explain "foo" and "bar"`,
		"multi\nline",
		"fourth entry",
	}, h.Entries())

	// Adding another entry evicts the oldest to respect cap=3.
	require.NoError(t, h.Add("fifth entry"))
	assert.Equal(t, []string{
		"multi\nline",
		"fourth entry",
		"fifth entry",
	}, h.Entries())
}

func TestHistoryStoreErrors(t *testing.T) {
	dir := t.TempDir()
	notDir := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(notDir, nil, 0o600))

	_, err := newHistoryStore(filepath.Join(notDir, "history"), 10)
	assert.Error(t, err)

	// Opening a directory path as history file fails on Load.
	_, err = newHistoryStore(dir, 10)
	assert.Error(t, err)

	// In-memory store with limit <= 0 uses defaultHistoryLimit and no-ops Load/Save.
	mem, err := newHistoryStore("", 0)
	require.NoError(t, err)
	assert.Equal(t, defaultHistoryLimit, mem.limit)
	require.NoError(t, mem.Load())
	require.NoError(t, mem.Save())
}

func TestHistoryStoreAddFiltersAndDuplicates(t *testing.T) {
	h, err := newHistoryStore("", 5)
	require.NoError(t, err)

	require.NoError(t, h.Add(""))
	require.NoError(t, h.Add("   \t\n  "))
	assert.Equal(t, 0, h.Len())

	require.NoError(t, h.Add("one"))
	require.NoError(t, h.Add("one")) // consecutive duplicate skipped
	require.NoError(t, h.Add("two"))
	require.NoError(t, h.Add("one")) // non-consecutive duplicate kept

	assert.Equal(t, []string{"one", "two", "one"}, h.Entries())
}

func TestHistoryStoreNavigationPreservesDraft(t *testing.T) {
	h, err := newHistoryStore("", 10)
	require.NoError(t, err)

	// Empty history returns false.
	_, ok := h.Prev("draft")
	assert.False(t, ok)
	_, ok = h.Next()
	assert.False(t, ok)

	require.NoError(t, h.Add("first"))
	require.NoError(t, h.Add("second"))

	got, ok := h.Prev("unsent draft")
	require.True(t, ok)
	assert.Equal(t, "second", got)

	got, ok = h.Prev("ignored while browsing")
	require.True(t, ok)
	assert.Equal(t, "first", got)

	// Already at oldest.
	_, ok = h.Prev("ignored")
	assert.False(t, ok)

	got, ok = h.Next()
	require.True(t, ok)
	assert.Equal(t, "second", got)

	// Stepping past newest restores the unsent draft.
	got, ok = h.Next()
	require.True(t, ok)
	assert.Equal(t, "unsent draft", got)

	// No longer browsing.
	_, ok = h.Next()
	assert.False(t, ok)
}

func TestHistoryStoreReverseSearch(t *testing.T) {
	h, err := newHistoryStore("", 10)
	require.NoError(t, err)
	require.NoError(t, h.Add("git status"))
	require.NoError(t, h.Add("fix bug in\nParser"))
	require.NoError(t, h.Add("git commit -m 'parser'"))
	require.NoError(t, h.Add("run tests"))

	tests := []struct {
		name      string
		query     string
		startIdx  int
		wantIdx   int
		wantEntry string
		wantOK    bool
	}{
		{"case-insensitive match from end", "PARSER", 10, 2, "git commit -m 'parser'", true},
		{"next older match across multiline", "parser", 1, 1, "fix bug in\nParser", true},
		{"no older match", "parser", 0, -1, "", false},
		{"negative startIdx exhausted", "git", -1, -1, "", false},
		{"empty query returns startIdx entry", "", 3, 3, "run tests", true},
		{"missing query returns false", "nonexistent", 3, -1, "", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			idx, entry, ok := h.Search(tc.query, tc.startIdx)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantIdx, idx)
			assert.Equal(t, tc.wantEntry, entry)
		})
	}
}
