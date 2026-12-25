// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package activity

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// server is Retail Cortex's /active: it answers with status and keeps
// what it was sent.
type server struct {
	srv    *httptest.Server
	status atomic.Int32
	mu     sync.Mutex
	got    []map[string]string
	header []http.Header
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{}
	s.status.Store(http.StatusNoContent)
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&m))
		s.mu.Lock()
		s.got = append(s.got, m)
		s.header = append(s.header, r.Header.Clone())
		s.mu.Unlock()
		w.WriteHeader(int(s.status.Load()))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *server) pings() []map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]string(nil), s.got...)
}

var start = time.Date(2026, 11, 4, 15, 0, 0, 0, time.UTC)

func newRecorder(t *testing.T, url string, now *time.Time) *Recorder {
	t.Helper()
	return &Recorder{Dir: filepath.Join(t.TempDir(), ".blitz"), Version: "1.3.1", URL: url, Now: func() time.Time { return *now }}
}

// A front end's use is a ping the first time each day, with exactly
// AI-10's fields; again the same day, nothing (AI-01, AI-04, AI-10).
func TestOncePerDayPerFront(t *testing.T) {
	s := newServer(t)
	now := start
	r := newRecorder(t, s.srv.URL, &now)
	ctx := context.Background()

	due, err := r.Mark(CLI)
	require.NoError(t, err)
	assert.True(t, due)
	require.NoError(t, r.Flush(ctx))
	for range 3 {
		due, err = r.Mark(CLI)
		require.NoError(t, err)
		assert.False(t, due, "again the same day")
		require.NoError(t, r.Flush(ctx))
	}
	due, err = r.Mark(Desktop)
	require.NoError(t, err)
	assert.True(t, due, "another front end the same day")
	require.NoError(t, r.Flush(ctx))
	now = start.AddDate(0, 0, 1)
	due, err = r.Mark(CLI)
	require.NoError(t, err)
	assert.True(t, due, "the next day")
	require.NoError(t, r.Flush(ctx))

	id, err := InstallID(r.Dir)
	require.NoError(t, err)
	got := s.pings()
	require.Len(t, got, 3)
	assert.Equal(t, map[string]string{"install": id, "day": "2026-11-04", "front": "cli", "version": "v1.3.1", "os": goruntime.GOOS, "arch": goruntime.GOARCH, "proxy": "N"}, got[0], "these fields, nothing else")
	assert.Regexp(t, serverVersion, got[0]["version"], "as the build stamps it (1.3.1), sent as the server takes it")
	assert.Equal(t, "desktop", got[1]["front"])
	assert.Equal(t, "2026-11-05", got[2]["day"])
	s.mu.Lock()
	assert.Empty(t, s.header[0].Get("Cookie"))
	s.mu.Unlock()

	info, err := os.Stat(filepath.Join(r.Dir, "activity.json"))
	require.NoError(t, err)
	if goruntime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	due, err = r.Mark("tray")
	require.NoError(t, err)
	assert.False(t, due, "not a front end")
}

// serverVersion is the versions the license server takes (license-server
// spec_server_001 LS-24, its internal/active pattern, without LS-24b's
// leniency): a ping's version must match it, or the ping is refused and
// lost (AI-10a). Keep it in step with the server's.
var serverVersion = regexp.MustCompile(`^(dev|v[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,6}(-[0-9A-Za-z.-]{1,32})?)$`)

// A ping's version is a release's with its "v", however the build
// stamped it (it drops the "v"), and any other build is "dev": the license
// server refuses anything else, and a refused ping is lost (AI-10a).
func TestPingVersion(t *testing.T) {
	for _, tc := range []struct{ name, stamped, want string }{
		{"a release, as stamped", "1.3.1", "v1.3.1"},
		{"a pre-release, as stamped", "1.4.0-rc.1", "v1.4.0-rc.1"},
		{"with its v already", "v0.9.0", "v0.9.0"},
		{"unstamped", "dev", "dev"},
		{"a commit's build", "45d292fc", "dev"},
		{"a commit with changes", "45d292fc-dirty.5f3e2a1", "dev"},
		{"nothing", "", "dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, pingVersion(tc.stamped))
			assert.Regexp(t, serverVersion, pingVersion(tc.stamped), "a version the license server takes")
		})
	}
}

// Switched off, nothing is marked or sent, and no ID is made (AI-30).
func TestOff(t *testing.T) {
	s := newServer(t)
	now := start
	r := newRecorder(t, s.srv.URL, &now)
	r.On = func() bool { return false }
	due, err := r.Mark(Desktop)
	require.NoError(t, err)
	assert.False(t, due)
	require.NoError(t, r.Flush(context.Background()))
	<-r.Use(CLI)
	assert.Empty(t, s.pings())
	_, err = os.Stat(r.Dir)
	assert.ErrorIs(t, err, os.ErrNotExist, "no activity.json, no install-id")
}

// A ping that fails is kept and sent at a later flush, for up to Keep
// days; one Retail Cortex refuses isn't sent again (AI-12).
func TestRetries(t *testing.T) {
	s := newServer(t)
	now := start
	r := newRecorder(t, s.srv.URL, &now)
	ctx := context.Background()

	s.status.Store(http.StatusServiceUnavailable)
	_, err := r.Mark(CLI)
	require.NoError(t, err)
	assert.Error(t, r.Flush(ctx), "the server is down")
	now = start.Add(time.Hour)
	assert.Error(t, r.Flush(ctx), "still down: kept")
	s.status.Store(http.StatusNoContent)
	now = start.AddDate(0, 0, 2)
	require.NoError(t, r.Flush(ctx), "two days late: sent for its day")
	got := s.pings()
	require.Len(t, got, 3)
	assert.Equal(t, "2026-11-04", got[2]["day"])
	require.NoError(t, r.Flush(ctx))
	assert.Len(t, s.pings(), 3, "sent once")

	s.status.Store(http.StatusServiceUnavailable)
	now = start.AddDate(0, 0, 3)
	_, err = r.Mark(Desktop)
	require.NoError(t, err)
	assert.Error(t, r.Flush(ctx))
	s.status.Store(http.StatusNoContent)
	now = now.AddDate(0, 0, Keep+1)
	require.NoError(t, r.Flush(ctx))
	assert.Len(t, s.pings(), 4, "more than Keep days late: dropped, not sent")

	s.status.Store(http.StatusBadRequest)
	_, err = r.Mark(VSCode)
	require.NoError(t, err)
	require.NoError(t, r.Flush(ctx), "refused: dropped")
	s.status.Store(http.StatusNoContent)
	require.NoError(t, r.Flush(ctx))
	assert.Len(t, s.pings(), 5, "a refused ping isn't sent again")
}

// Use never makes the caller wait: it returns at once, and the ping goes
// in the background (AI-11).
func TestUseDoesntWait(t *testing.T) {
	saved := Wait
	Wait = 300 * time.Millisecond
	t.Cleanup(func() { Wait = saved })
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(release) })
	now := start
	r := newRecorder(t, slow.URL, &now)
	began := time.Now()
	done := r.Use(CLI)
	assert.Less(t, time.Since(began), 100*time.Millisecond, "returned at once")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the ping didn't give up after Wait")
	}
	due, err := r.Mark(CLI)
	require.NoError(t, err)
	assert.False(t, due, "kept to try again, not marked twice")
}

// A flush stuck on the network holds no one up: a mark made meanwhile,
// in this process or another sharing the file, answers at once and is
// still there, to send, when the flush saves what it sent (AI-11, AI-04).
func TestMarkDuringFlush(t *testing.T) {
	// Every wait is bounded, so a regression fails in seconds rather than
	// hanging to Bazel's timeout; release lets the flush go on any exit.
	const bound = 2 * time.Second
	arrived := make(chan struct{}, 4)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived <- struct{}{}
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(unblock) // runs before slow.Close, which waits for the handler
	now := start
	r := newRecorder(t, slow.URL, &now)
	other := &Recorder{Dir: r.Dir, Version: r.Version, URL: slow.URL, Now: r.Now} // another process
	due, err := r.Mark(Desktop)
	require.NoError(t, err)
	require.True(t, due)
	flushed := make(chan error, 1)
	go func() { flushed <- r.Flush(context.Background()) }()
	select {
	case <-arrived: // the desktop's ping is on the wire
	case <-time.After(bound):
		t.Fatal("the flush sent no ping")
	}

	cases := []struct {
		name string
		rec  *Recorder
		fr   string
	}{
		{"this process", r, CLI},
		{"another process", other, VSCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			type marked struct {
				due bool
				err error
			}
			got := make(chan marked, 1)
			go func() {
				due, err := tc.rec.Mark(tc.fr)
				got <- marked{due, err}
			}()
			select {
			case m := <-got:
				require.NoError(t, m.err)
				assert.True(t, m.due)
			case <-time.After(bound):
				t.Fatal("the mark waited for the flush")
			}
		})
	}
	unblock()
	select {
	case err := <-flushed:
		require.NoError(t, err)
	case <-time.After(bound):
		t.Fatal("the flush didn't finish")
	}
	s := r.load()
	day := start.Format(time.DateOnly)
	assert.Equal(t, []entry{{day, Desktop}}, s.Sent)
	assert.ElementsMatch(t, []entry{{day, CLI}, {day, VSCode}}, s.Pending, "the marks made meanwhile are kept")
}

// BLITZ_ACTIVITY_URL replaces the address (AI-13).
func TestActivityURL(t *testing.T) {
	s := newServer(t)
	t.Setenv("BLITZ_ACTIVITY_URL", s.srv.URL)
	now := start
	r := &Recorder{Dir: t.TempDir(), Version: "dev", Now: func() time.Time { return now }}
	<-r.Use(Desktop)
	assert.Len(t, s.pings(), 1)
	t.Setenv("BLITZ_ACTIVITY_URL", "")
	assert.Equal(t, URL, r.url())
}

// The ID is made once, private, and kept; a file that isn't one is
// replaced; with nowhere to keep it, no ping is sent (AI-20).
func TestInstallID(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".blitz")
	id, err := InstallID(dir)
	require.NoError(t, err)
	assert.Regexp(t, `^[0-9a-f]{32}$`, id)
	info, err := os.Stat(filepath.Join(dir, "install-id"))
	require.NoError(t, err)
	if goruntime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	again, err := InstallID(dir)
	require.NoError(t, err)
	assert.Equal(t, id, again)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "install-id"), []byte("not an id"), 0o600))
	other, err := InstallID(dir)
	require.NoError(t, err)
	assert.NotEqual(t, id, other)

	blocked := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(blocked, "install-id"), 0o700))
	_, err = InstallID(blocked)
	assert.Error(t, err, "install-id is a folder")
	s := newServer(t)
	now := start
	r := &Recorder{Dir: blocked, Version: "dev", URL: s.srv.URL, Now: func() time.Time { return now }}
	_, err = r.Mark(CLI)
	require.NoError(t, err)
	assert.Error(t, r.Flush(context.Background()))
	assert.Empty(t, s.pings())

	_, err = InstallID(filepath.Join(dir, "install-id", "below a file"))
	assert.Error(t, err)
}

// Where activity.json can't be kept, nothing is marked; an address that
// isn't one fails the flush, and the ping is kept (AI-04, AI-12).
func TestFailures(t *testing.T) {
	now := start
	blocked := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocked, nil, 0o600))
	r := &Recorder{Dir: filepath.Join(blocked, ".blitz"), Version: "dev", URL: "http://127.0.0.1:1", Now: func() time.Time { return now }}
	_, err := r.Mark(CLI)
	assert.Error(t, err, "its folder is under a file")
	<-r.Use(CLI)

	bad := newRecorder(t, "http://bad\x7f.example", &now)
	_, err = bad.Mark(CLI)
	require.NoError(t, err)
	assert.Error(t, bad.Flush(context.Background()))
	due, err := bad.Mark(CLI)
	require.NoError(t, err)
	assert.False(t, due, "kept, not marked again")
}

// A ping says whether a proxy carried it, never which (AI-10).
func TestProxyField(t *testing.T) {
	s := newServer(t)
	now := start
	r := newRecorder(t, "http://ping.example/v1/blitz/active", &now)
	proxy, err := url.Parse(s.srv.URL)
	require.NoError(t, err)
	r.HTTP = &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	_, err = r.Mark(Desktop)
	require.NoError(t, err)
	require.NoError(t, r.Flush(context.Background()))
	got := s.pings()
	require.Len(t, got, 1)
	assert.Equal(t, "Y", got[0]["proxy"])
	for _, v := range got[0] {
		assert.NotContains(t, v, proxy.Host, "not which proxy")
	}
}

// [network] ca_file's certificate authorities are trusted besides the
// system's: a company's TLS-inspecting proxy (AI-14).
func TestCAFile(t *testing.T) {
	var got int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		got++
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	now := start
	r := newRecorder(t, srv.URL, &now)
	_, err := r.Mark(Desktop)
	require.NoError(t, err)
	assert.ErrorContains(t, r.Flush(context.Background()), "certificate", "its authority isn't the system's")

	ca := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600))
	r.CAFile = func() string { return ca }
	c1, err := r.client()
	require.NoError(t, err)
	c2, err := r.client()
	require.NoError(t, err)
	assert.Same(t, c1, c2, "cached client reused when CAFile is unchanged")
	require.NoError(t, r.Flush(context.Background()), "kept, and sent once it's trusted")
	assert.Equal(t, 1, got)

	r.CAFile = func() string { return filepath.Join(t.TempDir(), "missing.pem") }
	_, err = r.Mark(CLI)
	require.NoError(t, err)
	assert.ErrorContains(t, r.Flush(context.Background()), "[network] ca_file", "a ca_file it can't read is said, and the ping kept")
	require.NoError(t, os.WriteFile(ca, []byte("not a certificate"), 0o600))
	r.CAFile = func() string { return ca }
	_, err = r.client()
	assert.ErrorContains(t, err, "no PEM certificates")
}

// Send sends the pings another way (the desktop app's network): what it
// takes is kept sent, what it refuses isn't sent again, what fails is
// tried again (AI-12, AI-14).
func TestSend(t *testing.T) {
	now := start
	r := newRecorder(t, "https://ping.example/active", &now)
	var sent []map[string]string
	status, fail := http.StatusNoContent, error(nil)
	r.Send = func(_ context.Context, url string, ping map[string]string) (int, error) {
		assert.Equal(t, "https://ping.example/active", url)
		sent = append(sent, ping)
		return status, fail
	}
	ctx := context.Background()
	_, err := r.Mark(Desktop)
	require.NoError(t, err)
	require.NoError(t, r.Flush(ctx))
	require.Len(t, sent, 1)
	assert.Equal(t, "desktop", sent[0]["front"])
	assert.NotContains(t, sent[0], "proxy", "the sender says")

	fail = errors.New("offline")
	_, err = r.Mark(CLI)
	require.NoError(t, err)
	assert.ErrorContains(t, r.Flush(ctx), "offline")
	fail, status = nil, http.StatusBadRequest
	require.NoError(t, r.Flush(ctx), "refused: not sent again")
	require.NoError(t, r.Flush(ctx))
	assert.Len(t, sent, 3)
}

// UseAndSend sends what another process marked and couldn't send (the
// service's desktop ping, behind a proxy it doesn't know), even when its
// own mark isn't due (AI-14).
func TestUseAndSend(t *testing.T) {
	s := newServer(t)
	now := start
	r := newRecorder(t, s.srv.URL, &now)
	s.status.Store(http.StatusServiceUnavailable)
	_, err := r.Mark(Desktop)
	require.NoError(t, err)
	assert.Error(t, r.Flush(context.Background()), "the service's try")
	s.status.Store(http.StatusNoContent)

	<-r.UseAndSend(Desktop)
	got := s.pings()
	require.Len(t, got, 2)
	assert.Equal(t, "desktop", got[1]["front"], "sent, though this mark wasn't due")
	<-r.UseAndSend(Desktop)
	assert.Len(t, s.pings(), 2, "once")

	r.On = func() bool { return false }
	<-r.UseAndSend(CLI)
	assert.Len(t, s.pings(), 2, "off")
}

// A damaged activity.json is quarantined aside (activity.json.damaged) and
// subsequent Mark and Flush recover cleanly (AI-04).
func TestDamagedActivityState(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "invalid JSON", raw: "{damaged"},
		{name: "wrong type", raw: `{"pending": "bad"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t)
			now := start
			r := newRecorder(t, s.srv.URL, &now)
			require.NoError(t, os.MkdirAll(r.Dir, 0o700))
			p := filepath.Join(r.Dir, "activity.json")
			require.NoError(t, os.WriteFile(p, []byte(tc.raw), 0o600))

			due, err := r.Mark(CLI)
			require.NoError(t, err)
			assert.True(t, due)
			assert.FileExists(t, p+".damaged")
			damaged, err := os.ReadFile(p + ".damaged")
			require.NoError(t, err)
			assert.Equal(t, tc.raw, string(damaged))

			require.NoError(t, r.Flush(context.Background()))
			assert.Len(t, s.pings(), 1)
		})
	}
}

func TestRecorderDefaultNow(t *testing.T) {
	before := time.Now()
	r := &Recorder{Dir: t.TempDir(), Version: "dev"}
	got := r.now()
	after := time.Now()
	assert.False(t, got.Before(before))
	assert.False(t, got.After(after))
}

func TestFlushSaveError(t *testing.T) {
	now := start
	r := newRecorder(t, "https://ping.example/active", &now)
	due, err := r.Mark(CLI)
	require.NoError(t, err)
	require.True(t, due)

	r.Send = func(_ context.Context, _ string, _ map[string]string) (int, error) {
		p := filepath.Join(r.Dir, "activity.json")
		require.NoError(t, os.Remove(p))
		require.NoError(t, os.Mkdir(p, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(p, "blocker"), []byte("x"), 0o600))
		return http.StatusNoContent, nil
	}

	err = r.Flush(context.Background())
	require.Error(t, err)
}

func TestCAFileInvalidClearsCachedClient(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	validCA := filepath.Join(t.TempDir(), "valid.pem")
	require.NoError(t, os.WriteFile(validCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600))
	invalidCA := filepath.Join(t.TempDir(), "invalid.pem")
	require.NoError(t, os.WriteFile(invalidCA, []byte("not pem data"), 0o600))

	now := start
	r := newRecorder(t, srv.URL, &now)
	caPath := validCA
	r.CAFile = func() string { return caPath }

	c1, err := r.client()
	require.NoError(t, err)
	require.NotNil(t, c1)

	caPath = invalidCA
	_, err = r.client()
	require.ErrorContains(t, err, "no PEM certificates")
	assert.Nil(t, r.cachedClient)
}

func TestUseAndSendFlushError(t *testing.T) {
	now := start
	r := newRecorder(t, "https://ping.example/active", &now)
	r.Send = func(_ context.Context, _ string, _ map[string]string) (int, error) {
		return 0, errors.New("network down")
	}

	<-r.UseAndSend(Desktop)
	s := r.load()
	require.Len(t, s.Pending, 1)
	assert.Equal(t, Desktop, s.Pending[0].Front)
}
