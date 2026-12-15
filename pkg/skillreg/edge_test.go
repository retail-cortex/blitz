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

package skillreg

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckURLValid(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{name: "https URL", raw: "https://registry.example.com/index.json"},
		{name: "http loopback ipv4", raw: "http://127.0.0.1:8080/index.json"},
		{name: "http loopback ipv6", raw: "http://[::1]:8080/index.json"},
		{name: "local unix path", raw: "/tmp/registry/index.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, checkURL(tc.raw))
		})
	}
}

func TestSearchTieBreakByRegistry(t *testing.T) {
	ctx := context.Background()
	regB := newRegistry(t)
	regB.index = Index{Version: 1, Name: "beta"}
	regB.offer("shared", "1.0.0", archive(t, map[string]string{"SKILL.md": skillMD("shared")}))

	regA := newRegistry(t)
	regA.index = Index{Version: 1, Name: "alpha"}
	regA.offer("shared", "1.0.0", archive(t, map[string]string{"SKILL.md": skillMD("shared")}))

	s := newStore(t)
	_, err := s.Add(ctx, "beta", regB.URL+"/index.json", "")
	require.NoError(t, err)
	_, err = s.Add(ctx, "alpha", regA.URL+"/index.json", "")
	require.NoError(t, err)

	cases := []struct {
		name           string
		query          string
		wantRegistries []string
	}{
		{name: "same skill sorted by registry name", query: "shared", wantRegistries: []string{"alpha", "beta"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			found, err := s.Search(ctx, tc.query)
			require.NoError(t, err)
			got := make([]string, len(found))
			for i, f := range found {
				got[i] = f.Registry
			}
			assert.Equal(t, tc.wantRegistries, got)
		})
	}
}

func TestCorruptStateErrors(t *testing.T) {
	ctx := context.Background()
	data := archive(t, map[string]string{"SKILL.md": skillMD("alpha")})
	reg := newRegistry(t)
	reg.index = Index{Version: 1, Name: "r"}
	reg.offer("alpha", "1.0.0", data)

	cases := []struct {
		name string
		run  func(t *testing.T, s *Store) error
	}{
		{
			name: "Add fails when existing state file is corrupt",
			run: func(_ *testing.T, s *Store) error {
				_, err := s.Add(ctx, "r", reg.URL+"/index.json", "")
				return err
			},
		},
		{
			name: "registry lookup fails when state file is corrupt",
			run: func(_ *testing.T, s *Store) error {
				_, err := s.registry("r")
				return err
			},
		},
		{
			name: "install fails when state file is corrupt",
			run: func(_ *testing.T, s *Store) error {
				r := Registry{Name: "r", URL: reg.URL + "/index.json"}
				e := Entry{Name: "alpha", Version: "1.0.0", ArchiveURL: "alpha-1.0.0.zip", SHA256: sum(data)}
				_, err := s.install(ctx, r, e, "")
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			require.NoError(t, os.WriteFile(s.File, []byte("[[registries"), 0o600))
			require.Error(t, tc.run(t, s))
		})
	}
}

func TestGetAndInstallRejectBadArchiveURLs(t *testing.T) {
	ctx := context.Background()
	data := archive(t, map[string]string{"SKILL.md": skillMD("alpha")})
	cases := []struct {
		name    string
		wantErr string
		run     func(s *Store) error
	}{
		{
			name:    "get rejects non-localhost http URL",
			wantErr: "needs https",
			run: func(s *Store) error {
				_, err := s.get(ctx, "http://example.com/alpha.zip", "https://example.com/index.json", "", maxArchive)
				return err
			},
		},
		{
			name:    "install fails on unparseable archive URL",
			wantErr: "invalid URL escape",
			run: func(s *Store) error {
				r := Registry{Name: "r", URL: "https://example.com/index.json"}
				e := Entry{Name: "alpha", Version: "1.0.0", ArchiveURL: "%zz", SHA256: sum(data)}
				_, err := s.install(ctx, r, e, "")
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			err := tc.run(s)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func unsupportedMethodZip(t *testing.T) []byte {
	t.Helper()
	b := bytes.Clone(archive(t, map[string]string{"SKILL.md": skillMD("bad")}))
	local := bytes.Index(b, []byte("PK\x03\x04"))
	require.GreaterOrEqual(t, local, 0)
	b[local+8], b[local+9] = 99, 0
	central := bytes.Index(b, []byte("PK\x01\x02"))
	require.GreaterOrEqual(t, central, 0)
	b[central+10], b[central+11] = 99, 0
	return b
}

func TestUnpackExtractionErrors(t *testing.T) {
	good := archive(t, map[string]string{"SKILL.md": skillMD("ok")})
	badMethod := unsupportedMethodZip(t)

	cases := []struct {
		name  string
		data  []byte
		skill string
		setup func(t *testing.T, root string) string
	}{
		{
			name:  "mkdir fails when target parent is a regular file",
			data:  good,
			skill: "ok",
			setup: func(t *testing.T, root string) string {
				blocker := filepath.Join(root, "blocker")
				require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))
				return filepath.Join(blocker, "dest")
			},
		},
		{
			name:  "open target fails when destination path is a directory",
			data:  good,
			skill: "ok",
			setup: func(t *testing.T, root string) string {
				dst := filepath.Join(root, "dest")
				require.NoError(t, os.MkdirAll(filepath.Join(dst, "SKILL.md"), 0o755))
				return dst
			},
		},
		{
			name:  "zip entry open fails on unsupported compression method",
			data:  badMethod,
			skill: "bad",
			setup: func(_ *testing.T, root string) string {
				return filepath.Join(root, "dest")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dst := tc.setup(t, t.TempDir())
			require.Error(t, unpack(tc.data, dst, tc.skill))
		})
	}
}

func TestPermissionBlockedOps(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores filesystem permissions")
	}
	ctx := context.Background()
	v1 := archive(t, map[string]string{"SKILL.md": skillMD("alpha")})
	v2 := archive(t, map[string]string{"SKILL.md": skillMD("alpha") + "v2"})

	cases := []struct {
		name string
		run  func(t *testing.T, s *Store, reg *registry, installed Installed) error
	}{
		{
			name: "reinstall fails when backup path is non-empty and read-only",
			run: func(t *testing.T, s *Store, reg *registry, _ Installed) error {
				old := filepath.Join(s.UserSkills, ".alpha.old")
				require.NoError(t, os.MkdirAll(old, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(old, "keep"), []byte("x"), 0o600))
				require.NoError(t, os.Chmod(old, 0o500))
				t.Cleanup(func() { _ = os.Chmod(old, 0o700) })

				reg.offer("alpha", "2.0.0", v2)
				_, err := s.Install(ctx, "alpha", "")
				return err
			},
		},
		{
			name: "uninstall fails when installed directory cannot be removed",
			run: func(t *testing.T, s *Store, _ *registry, installed Installed) error {
				require.NoError(t, os.Chmod(installed.Dir, 0o500))
				t.Cleanup(func() { _ = os.Chmod(installed.Dir, 0o700) })

				_, err := s.Uninstall("alpha", "")
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := newRegistry(t)
			reg.index = Index{Version: 1, Name: "r"}
			reg.offer("alpha", "1.0.0", v1)

			s := newStore(t)
			_, err := s.Add(ctx, "r", reg.URL+"/index.json", "")
			require.NoError(t, err)
			inst, err := s.Install(ctx, "alpha", "")
			require.NoError(t, err)

			require.Error(t, tc.run(t, s, reg, inst))
		})
	}
}
