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

package jsonl

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A record appended after a torn last line starts a line of its own
// (N26 engine-sub-2#8).
func TestAppend(t *testing.T) {
	tests := []struct {
		name, before, want string
	}{
		{"a new file", "", "{\"b\":2}\n"},
		{"after whole lines", "{\"a\":1}\n", "{\"a\":1}\n{\"b\":2}\n"},
		{"after a torn line", "{\"a\":1}\n{\"tor", "{\"a\":1}\n{\"tor\n{\"b\":2}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "log.jsonl")
			if tt.before != "" {
				require.NoError(t, os.WriteFile(path, []byte(tt.before), 0o600))
			}
			require.NoError(t, Append(path, 0o600, []byte(`{"b":2}`)))
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(data))
		})
	}
	t.Run("a folder it can't make the file in", func(t *testing.T) {
		assert.Error(t, Append(filepath.Join(t.TempDir(), "missing", "log.jsonl"), 0o600, []byte("{}")))
	})
}

type fakeFileInfo struct {
	size int64
}

func (f fakeFileInfo) Name() string       { return "log.jsonl" }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() fs.FileMode  { return 0o600 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

type fakeAppendFile struct {
	size     int64
	statErr  error
	readErr  error
	writeErr error
	closed   bool
}

func (f *fakeAppendFile) Stat() (fs.FileInfo, error) {
	return fakeFileInfo{size: f.size}, f.statErr
}

func (f *fakeAppendFile) ReadAt(p []byte, _ int64) (int, error) {
	if f.readErr != nil {
		return 0, f.readErr
	}
	p[0] = '\n'
	return 1, nil
}

func (f *fakeAppendFile) Write(p []byte) (int, error) { return len(p), f.writeErr }

func (f *fakeAppendFile) Close() error {
	f.closed = true
	return nil
}

func TestAppendFileErrors(t *testing.T) {
	tests := []struct {
		name    string
		file    func() *fakeAppendFile
		wantErr string
	}{
		{
			name:    "stat error",
			file:    func() *fakeAppendFile { return &fakeAppendFile{statErr: errors.New("stat failed")} },
			wantErr: "stat failed",
		},
		{
			name:    "readAt error",
			file:    func() *fakeAppendFile { return &fakeAppendFile{size: 8, readErr: errors.New("read failed")} },
			wantErr: "read failed",
		},
		{
			name:    "write error",
			file:    func() *fakeAppendFile { return &fakeAppendFile{size: 8, writeErr: errors.New("write failed")} },
			wantErr: "write failed",
		},
	}

	orig := openAppendFile
	t.Cleanup(func() { openAppendFile = orig })

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ff := tc.file()
			openAppendFile = func(string, fs.FileMode) (appendFile, error) { return ff, nil }

			err := Append("log.jsonl", 0o600, []byte(`{"a":1}`))
			require.ErrorContains(t, err, tc.wantErr)
			assert.True(t, ff.closed)
		})
	}
}
