// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprise

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/retail-cortex/blitz/pkg/agentpkg"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
)

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(text), 0o644))
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	require.NoError(t, err)
	return string(b)
}

func seedPersonalFixtures(t *testing.T, root string) {
	t.Helper()
	write(t, root, "agents/a.md", "---\nname: a\n---\nA.\n")
	write(t, root, "agents/unreadable.md", "x")
	write(t, root, "skills/s/SKILL.md", "---\nname: s\n---\nS.\n")
	write(t, root, "skills/s/scripts/x.sh", "echo hi\n")
	write(t, root, "skills/s/.DS_Store", "junk")
	write(t, root, "skills/bin/SKILL.md", "---\nname: bin\n---\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, "skills", "bin", "logo.png"), []byte{0xff, 0xfe, 0x00}, 0o644))
	write(t, root, "skills/Big Notes/SKILL.md", "x")
	write(t, root, "workflows/w.flow.yaml", "nodes: []\n")
	write(t, root, "rules/r.md", "Be brief.\n")
	write(t, root, "skills/keyed/SKILL.md", "---\nname: keyed\n---\nUse AKIAIOSFODNN7EXAMPLE.\n") // blitz:allow-secret
	write(t, root, "skills/allowed/SKILL.md", "---\nname: allowed\n---\nAn example: AKIAIOSFODNN7EXAMPLE blitz:allow-secret\n")
	require.NoError(t, os.Symlink(filepath.Join(root, "skills", "s"), filepath.Join(root, "skills", "linked")))
}

func setupPersonalSync(t *testing.T) (*enterprisetest.Service, *Client, string, string) {
	t.Helper()
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	s.Mu.Lock()
	s.Personal = map[string]*enterprisetest.PersonalAsset{}
	s.PersonalAllowed = map[string]bool{"agent": true, "skill": true, "workflow": true}
	s.Mu.Unlock()
	root, state := t.TempDir(), filepath.Join(t.TempDir(), "personal.json")
	write(t, root, "agents/a.md", "---\nname: a\n---\nA.\n")
	write(t, root, "skills/s/SKILL.md", "---\nname: s\n---\nS.\n")
	write(t, root, "workflows/w.flow.yaml", "nodes: []\n")
	_, err := SyncPersonal(ctx, c, root, state)
	require.NoError(t, err)
	return s, c, root, state
}

// EN-93, EN-36a: initial personal sync sends valid allowed assets, skips
// secrets, disallowed kinds, binary files, invalid names, and symlinks.
func TestSyncPersonalInitial(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	root, state := t.TempDir(), filepath.Join(t.TempDir(), "personal.json")
	_, err := SyncPersonal(ctx, c, root, state)
	assert.Error(t, err, "a service before them")

	s.Mu.Lock()
	s.Personal, s.PersonalAllowed = map[string]*enterprisetest.PersonalAsset{}, map[string]bool{"agent": true, "skill": true, "workflow": true}
	s.Mu.Unlock()
	seedPersonalFixtures(t, root)

	rep, err := SyncPersonal(ctx, c, root, state)
	require.NoError(t, err)
	assert.Equal(t, []string{"agent/a", "skill/allowed", "skill/s", "workflow/w"}, rep.Sent, "a false alarm marked on its line goes")
	// What looks like a secret never leaves the computer (EN-36a).
	assert.Contains(t, rep.Skipped["skill/keyed"], "skills/keyed/SKILL.md:4 (AWS access key")
	assert.Contains(t, rep.Skipped["rule/r"], "doesn't keep")
	assert.Contains(t, rep.Skipped["skill/bin"], "isn't text")
	assert.Contains(t, rep.Skipped["skill/Big Notes"], "its name")
	assert.Equal(t, "It doesn't read.", rep.Skipped["agent/unreadable"])
	assert.NotContains(t, rep.Sent, "skill/linked", "a linked folder is someone else's")
	s.Mu.Lock()
	assert.NotContains(t, s.Personal["skill/s"].Files, "skills/s/.DS_Store")
	assert.NotContains(t, s.Personal, "skill/keyed")
	assert.Equal(t, "echo hi\n", s.Personal["skill/s"].Files["skills/s/scripts/x.sh"])
	s.Mu.Unlock()
}

func setPersonal(s *enterprisetest.Service, key string, rev int, files map[string]string) {
	s.Mu.Lock()
	s.Personal[key] = &enterprisetest.PersonalAsset{Revision: rev, Files: files}
	s.Mu.Unlock()
}

// EN-93: the person's own assets sync both ways: sent when changed here,
// brought here when changed elsewhere, removed on the other side when
// removed on one; changed on both, this computer's wins and the other's is
// kept under conflicts; invalid remote paths are rejected.
func TestSyncPersonal(t *testing.T) {
	s, c, root, state := setupPersonalSync(t)
	ctx := context.Background()

	steps := []struct {
		name   string
		change func()
		check  func(t *testing.T, r SyncReport, err error)
	}{
		{"nothing changed", func() {}, func(t *testing.T, r SyncReport, err error) {
			require.NoError(t, err)
			assert.Empty(t, append(append(r.Sent, r.Received...), r.Removed...))
		}},
		{"changed on another computer", func() {
			setPersonal(s, "agent/a", 2, map[string]string{"agents/a.md": "---\nname: a\n---\nA, there.\n"})
		}, func(t *testing.T, r SyncReport, err error) {
			require.NoError(t, err)
			assert.Equal(t, []string{"agent/a"}, r.Received)
			assert.Contains(t, read(t, root, "agents/a.md"), "A, there.")
		}},
		{"changed here", func() { write(t, root, "skills/s/SKILL.md", "---\nname: s\n---\nS, here.\n") }, func(t *testing.T, r SyncReport, err error) {
			require.NoError(t, err)
			assert.Equal(t, []string{"skill/s"}, r.Sent)
		}},
		{"changed on both", func() {
			write(t, root, "agents/a.md", "---\nname: a\n---\nMine.\n")
			setPersonal(s, "agent/a", 3, map[string]string{"agents/a.md": "---\nname: a\n---\nTheirs.\n"})
		}, func(t *testing.T, r SyncReport, err error) {
			require.NoError(t, err)
			assert.Equal(t, []string{"agent/a"}, r.Conflicts)
			assert.Contains(t, read(t, root, "conflicts/agents/a.md"), "Theirs.")
			assert.Contains(t, read(t, root, "agents/a.md"), "Mine.")
			s.Mu.Lock()
			assert.Contains(t, s.Personal["agent/a"].Files["agents/a.md"], "Mine.", "this computer's wins")
			s.Mu.Unlock()
		}},
		{"removed on another computer", func() {
			s.Mu.Lock()
			delete(s.Personal, "workflow/w")
			s.Mu.Unlock()
		}, func(t *testing.T, r SyncReport, err error) {
			require.NoError(t, err)
			assert.Equal(t, []string{"workflow/w"}, r.Removed)
			assert.NoFileExists(t, filepath.Join(root, "workflows", "w.flow.yaml"))
		}},
		{"removed here", func() { require.NoError(t, os.RemoveAll(filepath.Join(root, "skills", "s"))) }, func(t *testing.T, r SyncReport, err error) {
			require.NoError(t, err)
			assert.Equal(t, []string{"skill/s"}, r.Removed)
			s.Mu.Lock()
			assert.NotContains(t, s.Personal, "skill/s")
			s.Mu.Unlock()
		}},
		{"new on another computer", func() {
			setPersonal(s, "skill/t", 1, map[string]string{"skills/t/SKILL.md": "T", "skills/t/refs/a.md": "ref"})
		}, func(t *testing.T, r SyncReport, err error) {
			require.NoError(t, err)
			assert.Equal(t, []string{"skill/t"}, r.Received)
			assert.Equal(t, "ref", read(t, root, "skills/t/refs/a.md"))
		}},
		{"a file that isn't the asset's", func() {
			setPersonal(s, "agent/evil", 1, map[string]string{"agents/../../x.md": "x"})
		}, func(t *testing.T, _ SyncReport, err error) {
			assert.ErrorContains(t, err, "not one of evil's files")
			assert.NoFileExists(t, filepath.Join(filepath.Dir(root), "x.md"))
		}},
	}
	for _, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			st.change()
			rep, err := SyncPersonal(ctx, c, root, state)
			st.check(t, rep, err)
		})
	}
}

// Removed on both sides, per-asset service errors, and stale base revisions.
func TestSyncPersonalFailureEdges(t *testing.T) {
	s, c, root, state := setupPersonalSync(t)
	ctx := context.Background()

	// Removed on both sides: forgotten.
	require.NoError(t, os.RemoveAll(filepath.Join(root, "skills", "s")))
	s.Mu.Lock()
	delete(s.Personal, "skill/s")
	s.Personal["agent/evil"] = &enterprisetest.PersonalAsset{Revision: 1, Files: map[string]string{"agents/../../x.md": "x"}}
	s.Mu.Unlock()
	_, err := SyncPersonal(ctx, c, root, state)
	assert.Error(t, err, "agent/evil still doesn't write")

	// The service fails one: said, the rest synced.
	write(t, root, "agents/unwritable.md", "---\nname: unwritable\n---\nU.")
	_, err = SyncPersonal(ctx, c, root, state)
	assert.ErrorContains(t, err, "agent/unwritable")
	require.NoError(t, os.Remove(filepath.Join(root, "agents", "unwritable.md")))

	// From an old revision: changed elsewhere.
	s.Mu.Lock()
	s.Personal["agent/a"].Revision = 4
	s.Mu.Unlock()
	_, err = c.PutPersonal(ctx, "agent", "a", map[string]string{"agents/a.md": "x"}, 1)
	assert.ErrorIs(t, err, ErrChangedElsewhere)
	assert.ErrorIs(t, c.DeletePersonal(ctx, "agent", "a", 1), ErrChangedElsewhere)
}

// EN-94, EN-95: runs reported; a submission made, refused with the
// service's code, and listed.
func TestRunsAndShares(t *testing.T) {
	_, s, c, _, _ := setup(t)
	ctx := context.Background()
	require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
	end := time.Now()
	require.NoError(t, c.ReportRun(ctx, RunReport{Kind: "workflow", Name: "brief", Status: "succeeded", StartedAt: end.Add(-time.Minute), EndedAt: &end, CostUSD: 0.01}))
	s.Mu.Lock()
	require.Len(t, s.Reported, 1)
	assert.Equal(t, "brief", s.Reported[0]["name"])
	s.Mu.Unlock()

	sub, err := c.Share(ctx, "skill", "tone", map[string]string{"skills/tone/SKILL.md": "T"}, "for the team")
	require.NoError(t, err)
	assert.Equal(t, "judging", sub.State)
	list, err := c.Submissions(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "for the team", list[0].Note)
	s.Mu.Lock()
	s.ShareRefusal = "no_evaluator"
	s.Mu.Unlock()
	_, err = c.Share(ctx, "skill", "tone", nil, "")
	ref, ok := errorsAs(err)
	require.True(t, ok)
	assert.Equal(t, "no_evaluator", ref.Code)
}

func errorsAs(err error) (*Refusal, bool) { return errors.AsType[*Refusal](err) }

// EN-93: a damaged personal-sync state file is quarantined aside and
// recovered atomically; unreadable or unwritable state files fail clearly.
func TestSyncPersonalStateRecoveryAndErrors(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, state string)
		wantErr string
		check   func(t *testing.T, state string, rep SyncReport)
	}{
		{
			name: "corrupt JSON is quarantined and recovered atomically",
			setup: func(t *testing.T, state string) {
				require.NoError(t, os.WriteFile(state, []byte("{damaged"), 0o600))
			},
			check: func(t *testing.T, state string, rep SyncReport) {
				assert.Equal(t, []string{"agent/a"}, rep.Sent)
				assert.FileExists(t, state+".damaged")
				damaged, err := os.ReadFile(state + ".damaged")
				require.NoError(t, err)
				assert.Equal(t, "{damaged", string(damaged))

				raw, err := os.ReadFile(state)
				require.NoError(t, err)
				var st syncState
				require.NoError(t, json.Unmarshal(raw, &st))
				assert.Contains(t, st.Items, "agent/a")
				if goruntime.GOOS != "windows" {
					info, err := os.Stat(state)
					require.NoError(t, err)
					assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
				}
			},
		},
		{
			name: "unreadable state file fails clearly",
			setup: func(t *testing.T, state string) {
				require.NoError(t, os.Mkdir(state, 0o700))
			},
			wantErr: "reading sync state",
		},
		{
			name: "unwritable state directory fails clearly",
			setup: func(t *testing.T, state string) {
				if os.Geteuid() == 0 {
					t.Skip("root writes to read-only directories")
				}
				parent := filepath.Dir(state)
				require.NoError(t, os.Chmod(parent, 0o500))
				t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
			},
			wantErr: "saving sync state",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, s, c, _, _ := setup(t)
			ctx := context.Background()
			require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
			s.Mu.Lock()
			s.Personal = map[string]*enterprisetest.PersonalAsset{}
			s.PersonalAllowed = map[string]bool{"agent": true}
			s.Mu.Unlock()

			root := t.TempDir()
			write(t, root, "agents/a.md", "---\nname: a\n---\nA.\n")
			state := filepath.Join(t.TempDir(), "nested", "personal.json")
			require.NoError(t, os.MkdirAll(filepath.Dir(state), 0o700))
			tc.setup(t, state)

			rep, err := SyncPersonal(ctx, c, root, state)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			if tc.check != nil {
				tc.check(t, state, rep)
			}
		})
	}
}

// A sync never takes what's here for removed elsewhere when the last sync
// was another person's, or when the service lists none of what it
// remembers (a reset): the local assets stay and are sent (EN-93b;
// security review enterprise#3).
func TestSyncPersonalKeepsLocalAfterAccountChangeOrReset(t *testing.T) {
	for _, tc := range []struct {
		name   string
		person string // the last sync's
		remote map[string]*enterprisetest.PersonalAsset
	}{
		{name: "another person's state", person: "someone-else", remote: map[string]*enterprisetest.PersonalAsset{"skill/other": {Revision: 1, Files: map[string]string{"skills/other/SKILL.md": "---\nname: other\n---\nO.\n"}}}},
		{name: "the service lists nothing", person: "", remote: map[string]*enterprisetest.PersonalAsset{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s, c, _, _ := setup(t)
			ctx := context.Background()
			require.NoError(t, c.SignInBrowser(ctx, browse(t), nil))
			root, state := t.TempDir(), filepath.Join(t.TempDir(), "personal.json")
			write(t, root, "agents/a.md", "---\nname: a\n---\nA.\n")
			files, _ := PersonalFiles(root)
			person := tc.person
			if person == "" {
				person = c.Status().Person.ID
			}
			st := syncState{Person: person, Items: map[string]syncedItem{"agent/a": {Revision: 3, SHA256: agentpkg.Digest(files["agent/a"])}}}
			raw, err := json.Marshal(st)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(state, raw, 0o600))
			s.Mu.Lock()
			s.Personal, s.PersonalAllowed = tc.remote, map[string]bool{"agent": true, "skill": true}
			s.Mu.Unlock()

			rep, err := SyncPersonal(ctx, c, root, state)
			require.NoError(t, err)
			assert.Empty(t, rep.Removed, "nothing removed")
			assert.FileExists(t, filepath.Join(root, "agents", "a.md"))
			assert.Contains(t, rep.Sent, "agent/a", "sent again")
		})
	}
}
