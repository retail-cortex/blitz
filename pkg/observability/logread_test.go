// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package observability

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeLog(t *testing.T, dir, day, text string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "blitz-"+day+".jsonl"), []byte(text), 0o600))
}

func TestLogDays(t *testing.T) {
	dir := t.TempDir()
	days, err := LogDays(filepath.Join(dir, "none"))
	require.NoError(t, err)
	assert.Empty(t, days)
	writeLog(t, dir, "2026-09-27", "")
	writeLog(t, dir, "2026-09-28", "")
	writeLog(t, dir, "not-a-day", "")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "audit-2026-09-28.jsonl"), nil, 0o600))
	days, err = LogDays(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"2026-09-28", "2026-09-27"}, days)
}

func TestReadLog(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "2026-09-27", `{"time":"2026-09-27T10:00:00Z","level":"INFO","msg":"older day"}`+"\n")
	writeLog(t, dir, "2026-09-28", `{"time":"2026-09-28T10:00:00.5Z","level":"DEBUG","msg":"tick","n":1}
{"time":"2026-09-28T10:00:01Z","level":"INFO","msg":"workspace opened","workspace":"/home/me/proj"}
{"time":"2026-09-28T10:00:02Z","level":"WARN","msg":"model unavailable","workspace":"/home/me/proj","error":"quota exceeded"}
{"time":"2026-09-28T10:00:03Z","level":"ERROR","msg":"turn failed","error":"boom","attempt":2,"ok":false}
{"time":"2026-09-28T10:00:04Z","level":"INF`)
	cases := []struct {
		name    string
		q       LogQuery
		msgs    []string
		matched int
	}{
		{"newest day, all, newest first", LogQuery{}, []string{"turn failed", "model unavailable", "workspace opened", "tick"}, 4},
		{"a day", LogQuery{Day: "2026-09-27"}, []string{"older day"}, 1},
		{"warnings and errors", LogQuery{MinLevel: "warn"}, []string{"turn failed", "model unavailable"}, 2},
		{"errors", LogQuery{MinLevel: "ERROR"}, []string{"turn failed"}, 1},
		{"text in any field", LogQuery{Text: "PROJ quota"}, []string{"model unavailable"}, 1},
		{"limit keeps the newest", LogQuery{Limit: 2}, []string{"turn failed", "model unavailable"}, 4},
		{"a day with no log", LogQuery{Day: "2026-01-01"}, nil, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			page, err := ReadLog(dir, c.q)
			require.NoError(t, err)
			var msgs []string
			for _, e := range page.Entries {
				msgs = append(msgs, e.Msg)
			}
			assert.Equal(t, c.msgs, msgs)
			assert.Equal(t, c.matched, page.Matched)
		})
	}
	page, err := ReadLog(dir, LogQuery{MinLevel: "error"})
	require.NoError(t, err)
	e := page.Entries[0]
	assert.Equal(t, "2026-09-28", page.Day)
	assert.Equal(t, filepath.Join(dir, "blitz-2026-09-28.jsonl"), page.Path)
	assert.Equal(t, "ERROR", e.Level)
	assert.Equal(t, 3, e.Time.Second())
	assert.Equal(t, []LogAttr{{"error", "boom"}, {"attempt", "2"}, {"ok", "false"}}, e.Attrs, "fields in order, values as text")

	for _, bad := range []LogQuery{{Day: "../x"}, {MinLevel: "loud"}} {
		_, err := ReadLog(dir, bad)
		assert.Error(t, err, "%+v", bad)
	}
	empty, err := ReadLog(filepath.Join(dir, "none"), LogQuery{})
	require.NoError(t, err)
	assert.Empty(t, empty.Entries)
}

// A line too long to read is skipped, and the rest of the day still read.
func TestReadLogSkipsOverlongLine(t *testing.T) {
	dir := t.TempDir()
	huge := `{"time":"2026-09-28T10:00:00Z","level":"INFO","msg":"huge","x":"` + strings.Repeat("a", maxLogLine) + `"}`
	writeLog(t, dir, "2026-09-28", huge+"\n"+`{"time":"2026-09-28T10:00:01Z","level":"INFO","msg":"after"}`+"\n")
	page, err := ReadLog(dir, LogQuery{})
	require.NoError(t, err)
	require.Len(t, page.Entries, 1)
	assert.Equal(t, "after", page.Entries[0].Msg)
}

// eachLine gives each line without its ending, skipping the overlong.
func TestEachLine(t *testing.T) {
	cases := map[string]struct {
		in   string
		want []string
	}{
		"lines":               {"a\nbb\r\n", []string{"a", "bb"}},
		"no final newline":    {"a\nbb", []string{"a", "bb"}},
		"overlong skipped":    {"a\n" + strings.Repeat("x", 40) + "\nb\n", []string{"a", "b"}},
		"overlong at the end": {"a\n" + strings.Repeat("x", 40), []string{"a"}},
		"empty":               {"", nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var got []string
			err := eachLine(bufio.NewReaderSize(strings.NewReader(c.in), 16), 20, func(l string) { got = append(got, l) })
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

// A directory that can't be listed, and a log that can't be read, are
// reported; lines that aren't JSON objects are skipped.
func TestReadLogErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	_, err := LogDays(file)
	assert.Error(t, err)
	_, err = ReadLog(file, LogQuery{})
	assert.Error(t, err)

	require.NoError(t, os.Mkdir(filepath.Join(dir, "blitz-2026-09-28.jsonl"), 0o700))
	_, err = ReadLog(dir, LogQuery{Day: "2026-09-28"})
	assert.Error(t, err, "the log is a directory")

	writeLog(t, dir, "2026-09-29", "[1]\n{1:2}\n"+`{"time":"2026-09-29T10:00:00Z","level":"INFO","msg":"ok"}`+"\n")
	page, err := ReadLog(dir, LogQuery{Day: "2026-09-29"})
	require.NoError(t, err)
	require.Len(t, page.Entries, 1)
	assert.Equal(t, "ok", page.Entries[0].Msg)

	if os.Geteuid() != 0 { // root reads anything
		p := filepath.Join(dir, "blitz-2026-09-30.jsonl")
		require.NoError(t, os.WriteFile(p, nil, 0))
		_, err = ReadLog(dir, LogQuery{Day: "2026-09-30"})
		assert.Error(t, err, "a log it can't open")
	}
}

func TestDeleteLogDay(t *testing.T) {
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.Local)
	errIs := func(want error) func(*testing.T, error) {
		return func(t *testing.T, err error) {
			t.Helper()
			assert.ErrorIs(t, err, want)
		}
	}
	noErr := func(t *testing.T, err error) {
		t.Helper()
		assert.NoError(t, err)
	}
	cases := []struct {
		name     string
		day      string
		checkErr func(*testing.T, error)
		wantDays []string
	}{
		{"a past day", "2026-09-27", noErr, []string{"2026-09-29", "2026-09-28"}},
		{"today's is being written", "2026-09-28", errIs(ErrLogInUse), []string{"2026-09-29", "2026-09-28", "2026-09-27"}},
		{"a later day", "2026-09-29", errIs(ErrLogInUse), []string{"2026-09-29", "2026-09-28", "2026-09-27"}},
		{"a day with no log", "2026-01-01", errIs(ErrNoLogDay), []string{"2026-09-29", "2026-09-28", "2026-09-27"}},
		{"not a day", "../x", errIs(ErrBadLogDay), []string{"2026-09-29", "2026-09-28", "2026-09-27"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, d := range []string{"2026-09-27", "2026-09-28", "2026-09-29"} {
				writeLog(t, dir, d, "")
			}
			c.checkErr(t, DeleteLogDay(dir, c.day, now))
			days, err := LogDays(dir)
			require.NoError(t, err)
			assert.Equal(t, c.wantDays, days)
		})
	}
}
