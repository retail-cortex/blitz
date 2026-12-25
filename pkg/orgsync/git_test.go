// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package orgsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSyncerHelpers(t *testing.T) {
	t.Run("upstream", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			upstream string
			want     string
		}{
			{"default origin", "", "origin"},
			{"custom remote", "org", "org"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s := &Syncer{Upstream: tc.upstream}
				assert.Equal(t, tc.want, s.upstream())
			})
		}
	})

	t.Run("or duration", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			d    time.Duration
			def  time.Duration
			want time.Duration
		}{
			{"positive", 2 * time.Second, 5 * time.Second, 2 * time.Second},
			{"zero uses default", 0, 5 * time.Second, 5 * time.Second},
			{"negative uses default", -time.Second, 5 * time.Second, 5 * time.Second},
		} {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, or(tc.d, tc.def))
			})
		}
	})

	t.Run("now custom and default", func(t *testing.T) {
		fixed := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
		s := &Syncer{Now: func() time.Time { return fixed }}
		assert.Equal(t, fixed, s.now())
		assert.WithinDuration(t, time.Now(), (&Syncer{}).now(), 2*time.Second)
	})

	t.Run("remote drops when buffer full", func(t *testing.T) {
		s := &Syncer{remote: make(chan struct{}, 1)}
		s.Remote()
		s.Remote() // hits default branch without blocking
		assert.Len(t, s.remote, 1)
	})
}

func TestPeriodicFetch(t *testing.T) {
	_, ana, bo := shared(t)
	s := &Syncer{
		Dir:   bo,
		Git:   gitAs("Bo", nil),
		Who:   "Bo",
		Quiet: time.Hour,
		Poll:  15 * time.Millisecond,
		Fetch: 30 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	eventually(t, func() bool { return s.State().State == Saved }, "started")

	require.NoError(t, os.WriteFile(filepath.Join(ana, "periodic.md"), []byte("from ana"), 0o644))
	run(t, ana, "add", "-A")
	run(t, ana, "commit", "-q", "-m", "periodic")
	run(t, ana, "push", "-q", "origin", "main")

	eventually(t, func() bool { return read(bo, "periodic.md") == "from ana" }, "periodic fetch took Ana's change")
}

func TestDueEdgeCases(t *testing.T) {
	t.Run("status error returns false", func(t *testing.T) {
		s := &Syncer{
			Dir: t.TempDir(),
			Git: func(context.Context, string, ...string) ([]byte, error) {
				return nil, errors.New("status failed")
			},
		}
		assert.False(t, s.due())
	})

	t.Run("custom clock triggers after quiet", func(t *testing.T) {
		now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
		s := &Syncer{
			Dir:   t.TempDir(),
			Quiet: 5 * time.Second,
			Now:   func() time.Time { return now },
			Git: func(context.Context, string, ...string) ([]byte, error) {
				return []byte(" M plan.md\n"), nil
			},
		}
		assert.False(t, s.due(), "first observation starts quiet timer")
		now = now.Add(6 * time.Second)
		assert.True(t, s.due(), "due once quiet window elapsed")
	})
}

func TestSaveNowCanceledWhileWaiting(t *testing.T) {
	_, ana, _ := shared(t)
	real := gitAs("Ana", nil)
	var fetches atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	s := &Syncer{
		Dir:   ana,
		Who:   "Ana",
		Quiet: time.Hour,
		Poll:  20 * time.Millisecond,
		Fetch: time.Hour,
		Git: func(ctx context.Context, dir string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "fetch" && fetches.Add(1) == 2 {
				close(started)
				<-release
			}
			return real(ctx, dir, args...)
		},
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(runCtx); close(done) }()
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		cancelRun()
		<-done
	})
	eventually(t, func() bool { return s.State().State == Saved }, "started")

	reqCtx, cancelReq := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := s.SaveNow(reqCtx)
		errCh <- err
	}()
	<-started
	cancelReq()
	require.ErrorIs(t, <-errCh, context.Canceled)
}

func TestSaveNowSettlesWhenSentMeanwhile(t *testing.T) {
	_, ana, _ := shared(t)
	require.NoError(t, os.WriteFile(filepath.Join(ana, "plan.md"), []byte("pushed elsewhere"), 0o644))
	run(t, ana, "commit", "-qam", "Elsewhere")

	var revLists atomic.Int32
	real := gitAs("Ana", nil)
	s := &Syncer{
		Dir: ana,
		Who: "Ana",
		Git: func(ctx context.Context, dir string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "rev-list" && revLists.Add(1) == 2 {
				run(t, ana, "push", "-q", "origin", "HEAD:main")
				run(t, ana, "fetch", "-q", "origin")
			}
			return real(ctx, dir, args...)
		},
	}

	st := s.saveNow(context.Background())
	assert.Equal(t, Saved, st.State)
}

func TestSaveCommitFailure(t *testing.T) {
	_, ana, _ := shared(t)
	s := &Syncer{Dir: ana, Git: failing("Ana", "add"), Who: "Ana"}
	s.save(context.Background())
	assert.Equal(t, Offline, s.State().State)
	assert.Contains(t, s.State().Err, "add failed")
}

func TestScanEdgeCases(t *testing.T) {
	t.Run("skips unreadable staged blob", func(t *testing.T) {
		s := &Syncer{
			Dir: t.TempDir(),
			Git: func(_ context.Context, _ string, args ...string) ([]byte, error) {
				if args[0] == "diff" {
					return []byte("missing.txt\nok.txt\n"), nil
				}
				if args[0] == "show" && args[1] == ":missing.txt" {
					return nil, errors.New("not a blob")
				}
				return []byte("plain text\n"), nil
			},
		}
		assert.NoError(t, s.scan(context.Background()))
	})

	t.Run("truncates more than five findings", func(t *testing.T) {
		var lines []string
		for i := 1; i <= 7; i++ {
			lines = append(lines, fmt.Sprintf("KEY_%d=AKIAQ3EXAMPLEZ7Y4WX%d", i, i))
		}
		payload := []byte(strings.Join(lines, "\n") + "\n")
		s := &Syncer{
			Dir: t.TempDir(),
			Git: func(_ context.Context, _ string, args ...string) ([]byte, error) {
				if args[0] == "diff" {
					return []byte(".env\n"), nil
				}
				return payload, nil
			},
		}
		err := s.scan(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "and 2 more")
	})
}

func TestSettleKeepsExistingConflicts(t *testing.T) {
	dir := t.TempDir()
	conflictFile := "plan (conflict, Ana).md"
	require.NoError(t, os.WriteFile(filepath.Join(dir, conflictFile), []byte("mine"), 0o644))

	s := &Syncer{Dir: dir}
	pair := [2]string{"plan.md", conflictFile}
	s.set(State{State: Saving, Pairs: [][2]string{pair}})

	s.settle()
	assert.Equal(t, Conflicts, s.State().State)
	assert.Equal(t, [][2]string{pair}, s.State().Pairs)

	require.NoError(t, os.Remove(filepath.Join(dir, conflictFile)))
	s.settle()
	assert.Equal(t, Saved, s.State().State)
	assert.Empty(t, s.State().Pairs)
}

func stubConflictGit(t *testing.T, handlers map[string]func(args []string) ([]byte, error)) Git {
	t.Helper()
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if fn, ok := handlers[args[0]]; ok {
			return fn(args)
		}
		return nil, nil
	}
}

func TestKeepBothErrors(t *testing.T) {
	cases := []struct {
		name    string
		makeGit func(t *testing.T) Git
		wantErr string
	}{
		{
			name: "diff fails",
			makeGit: func(t *testing.T) Git {
				return stubConflictGit(t, map[string]func([]string) ([]byte, error){
					"diff": func([]string) ([]byte, error) { return nil, errors.New("diff boom") },
				})
			},
			wantErr: "diff boom",
		},
		{
			name: "add fails after resolving",
			makeGit: func(t *testing.T) Git {
				return stubConflictGit(t, map[string]func([]string) ([]byte, error){
					"diff": func([]string) ([]byte, error) { return []byte("plan.md\n"), nil },
					"show": func([]string) ([]byte, error) { return []byte("content"), nil },
					"add":  func([]string) ([]byte, error) { return nil, errors.New("add boom") },
				})
			},
			wantErr: "add boom",
		},
		{
			name: "commit fails after add",
			makeGit: func(t *testing.T) Git {
				return stubConflictGit(t, map[string]func([]string) ([]byte, error){
					"diff":   func([]string) ([]byte, error) { return []byte("plan.md\n"), nil },
					"show":   func([]string) ([]byte, error) { return []byte("content"), nil },
					"commit": func([]string) ([]byte, error) { return nil, errors.New("commit boom") },
				})
			},
			wantErr: "commit boom",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Syncer{Dir: t.TempDir(), Who: "Ana", Git: tc.makeGit(t)}
			_, err := s.keepBoth(context.Background())
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestResolveConflictErrors(t *testing.T) {
	cases := []struct {
		name    string
		makeGit func(t *testing.T, dir string) Git
		wantErr string
	}{
		{
			name: "both show stages fail",
			makeGit: func(t *testing.T, _ string) Git {
				return stubConflictGit(t, map[string]func([]string) ([]byte, error){
					"show": func([]string) ([]byte, error) { return nil, errors.New("show boom") },
				})
			},
			wantErr: "show boom",
		},
		{
			name: "checkout ours fails when theirs deleted",
			makeGit: func(t *testing.T, _ string) Git {
				return stubConflictGit(t, map[string]func([]string) ([]byte, error){
					"show": func(args []string) ([]byte, error) {
						if strings.HasPrefix(args[1], ":3:") {
							return nil, errors.New("no theirs")
						}
						return []byte("ours"), nil
					},
					"checkout": func([]string) ([]byte, error) { return nil, errors.New("checkout ours boom") },
				})
			},
			wantErr: "checkout ours boom",
		},
		{
			name: "checkout theirs fails when ours deleted",
			makeGit: func(t *testing.T, _ string) Git {
				return stubConflictGit(t, map[string]func([]string) ([]byte, error){
					"show": func(args []string) ([]byte, error) {
						if strings.HasPrefix(args[1], ":2:") {
							return nil, errors.New("no ours")
						}
						return []byte("theirs"), nil
					},
					"checkout": func([]string) ([]byte, error) { return nil, errors.New("checkout theirs boom") },
				})
			},
			wantErr: "checkout theirs boom",
		},
		{
			name: "write conflict copy fails",
			makeGit: func(t *testing.T, dir string) Git {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, conflictName("plan.md", "Ana")), 0o755))
				return stubConflictGit(t, map[string]func([]string) ([]byte, error){
					"show": func([]string) ([]byte, error) { return []byte("content"), nil },
				})
			},
			wantErr: "is a directory",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := &Syncer{Dir: dir, Who: "Ana", Git: tc.makeGit(t, dir)}
			_, _, err := s.resolveConflict(context.Background(), "plan.md")
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}
