// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package secrets

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSecretTool emulates secret-tool over a directory, one file per
// account; FAKE_FAIL makes every command fail as if no service answered.
const fakeSecretTool = `#!/bin/bash
[ -n "$FAKE_FAIL" ] && { echo "no service" >&2; exit 2; }
case "$1" in
search) exit 1 ;;
lookup) [ -f "$FAKE_STORE/$5" ] || exit 1; cat "$FAKE_STORE/$5"; echo ;;
store) cat > "$FAKE_STORE/$6" ;;
clear) [ -f "$FAKE_STORE/$5" ] || exit 1; rm "$FAKE_STORE/$5" ;;
esac
`

// fakeSecurity emulates macOS's security tool the same way: exit 44 is
// errSecItemNotFound, -i reads add-generic-password with the value in hex,
// and find-generic-password -w prints a value with anything but printable
// ASCII in it (a new line) in hex, as the real one does.
const fakeSecurity = `#!/bin/bash
[ -n "$FAKE_FAIL" ] && { echo "security: error" >&2; exit 2; }
case "$1" in
find-generic-password)
  [ -f "$FAKE_STORE/$5" ] || exit 44
  if LC_ALL=C grep -q '[^ -~]' "$FAKE_STORE/$5"; then od -An -tx1 "$FAKE_STORE/$5" | tr -d ' \n'; else cat "$FAKE_STORE/$5"; fi
  echo ;;
delete-generic-password) [ -f "$FAKE_STORE/$5" ] || exit 44; rm "$FAKE_STORE/$5" ;;
-i)
  read -r line
  [[ $line =~ -a\ \"([^\"]*)\" ]] || { echo "error: bad command"; exit 0; }
  name=${BASH_REMATCH[1]}
  hex=${line##* }
  printf '%b' "$(sed 's/../\\x&/g' <<<"$hex")" > "$FAKE_STORE/$name" ;;
esac
`

// fakeTools puts the fake secret-tool on PATH and points security at the
// fake one, with an empty store; it returns the tools' directory.
func fakeTools(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "secret-tool"), []byte(fakeSecretTool), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "security"), []byte(fakeSecurity), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_STORE", t.TempDir())
	t.Setenv("FAKE_FAIL", "")
	old := security
	security = filepath.Join(bin, "security")
	t.Cleanup(func() { security = old })
	return bin
}

// TestKeychain runs the Keychain store against a fake security tool: the
// value goes in hex on stdin and comes back as written.
func TestKeychain(t *testing.T) {
	fakeTools(t)
	assert.Equal(t, "macOS Keychain", keychain{}.Kind())
	exercise(t, keychain{}, "a")

	// A value security prints in hex comes back as it was written; one
	// that only looks like hex is kept (N26 safety-enterprise#20).
	for _, v := range []string{"{\n  \"type\": \"service_account\"\n}", "-----BEGIN KEY-----\nMIIE\n-----END KEY-----", "naïve", "deadbeef00ff", "0a0b0c0d", "61626364", "plain"} {
		require.NoError(t, keychain{}.Set("multi", v))
		got, err := keychain{}.Get("multi")
		require.NoError(t, err)
		assert.Equal(t, v, got)
	}
	assert.Equal(t, "61626364", fromSecurity("61626364"))
}

// TestKeychainErrors checks failures other than a missing item are reported.
func TestKeychainErrors(t *testing.T) {
	fakeTools(t)
	t.Setenv("FAKE_FAIL", "1")
	_, err := keychain{}.Get("a")
	assert.ErrorContains(t, err, "reading a from the Keychain")
	assert.ErrorContains(t, keychain{}.Set("a", "v"), "saving a in the Keychain")
	assert.Error(t, keychain{}.Delete("a"))
}

// TestQuote checks quotes and backslashes are escaped for security -i.
func TestQuote(t *testing.T) {
	assert.Equal(t, `"a\"b\\c"`, quote(`a"b\c`))
}

// TestSecretService runs the Secret Service store against a fake secret-tool.
func TestSecretService(t *testing.T) {
	fakeTools(t)
	assert.Equal(t, "Secret Service", secretService{}.Kind())
	exercise(t, secretService{}, "a")
}

// TestSecretServiceErrors checks failures other than a missing item are
// reported, with secret-tool's message.
func TestSecretServiceErrors(t *testing.T) {
	fakeTools(t)
	t.Setenv("FAKE_FAIL", "1")
	_, err := secretService{}.Get("a")
	assert.ErrorContains(t, err, "reading a from the Secret Service")
	assert.ErrorContains(t, secretService{}.Set("a", "v"), "no service")
	assert.Error(t, secretService{}.Delete("a"))
}

func resetDefaultForTest(store Store, init bool, goos string) {
	defaultMu.Lock()
	defaultStore = store
	defaultInit = init
	currentGOOS = goos
	defaultMu.Unlock()
}

// TestDefault checks the store chosen for this machine: the Keychain on
// macOS; on Linux the Secret Service when one answers, else the file.
func TestDefault(t *testing.T) {
	defaultMu.Lock()
	oldStore, oldInit, oldGOOS := defaultStore, defaultInit, currentGOOS
	defaultMu.Unlock()
	t.Cleanup(func() { resetDefaultForTest(oldStore, oldInit, oldGOOS) })
	dir := t.TempDir()

	// Without BLITZ_KEYCHAIN_TESTS, tests always get an isolated Memory store.
	t.Setenv("BLITZ_KEYCHAIN_TESTS", "")
	for _, goos := range []string{"darwin", "linux", "windows"} {
		resetDefaultForTest(nil, false, goos)
		got := Default(dir)
		assert.IsType(t, &Memory{}, got, "goos=%s should default to Memory in tests", goos)
	}

	t.Setenv("BLITZ_KEYCHAIN_TESTS", "1")
	fakeTools(t)

	cases := map[string]struct {
		goos string
		fail string
		path bool
		want Store
	}{
		"darwin":          {goos: "darwin", path: true, want: keychain{}},
		"linux answers":   {goos: "linux", path: true, want: secretService{}},
		"linux fails":     {goos: "linux", path: true, fail: "1", want: &FileStore{Path: filepath.Join(dir, "secrets.toml")}},
		"no secret-tool":  {goos: "linux", want: &FileStore{Path: filepath.Join(dir, "secrets.toml")}},
		"windows osStore": {goos: "windows", path: true, want: osStore(dir)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FAKE_FAIL", tc.fail)
			if !tc.path {
				t.Setenv("PATH", t.TempDir())
			}
			resetDefaultForTest(nil, false, tc.goos)
			got := Default(dir)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, got, Default("elsewhere"), "chosen once")
		})
	}

	m := &Memory{}
	SetDefault(m)
	assert.Same(t, m, Default(dir))
}

func TestDefaultConcurrentSetDefault(t *testing.T) {
	defaultMu.Lock()
	oldStore, oldInit, oldGOOS := defaultStore, defaultInit, currentGOOS
	defaultMu.Unlock()
	t.Cleanup(func() { resetDefaultForTest(oldStore, oldInit, oldGOOS) })

	resetDefaultForTest(nil, false, currentGOOS)
	dir := t.TempDir()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(2)
		replacement := &Memory{}
		go func() {
			defer wg.Done()
			<-start
			for range 50 {
				assert.NotNil(t, Default(dir))
			}
		}()
		go func(s Store) {
			defer wg.Done()
			<-start
			for range 50 {
				SetDefault(s)
			}
		}(replacement)
	}
	close(start)
	wg.Wait()
	assert.NotNil(t, Default(dir))
}

// TestFileStoreErrors checks a file that isn't TOML is reported by every
// operation, and a directory Set can't make or write.
func TestFileStoreErrors(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "secrets.toml")
	require.NoError(t, os.WriteFile(bad, []byte("not = = toml"), 0o600))
	s := &FileStore{Path: bad}
	assert.Equal(t, "file ("+bad+")", s.Kind())
	_, err := s.Get("a")
	assert.Error(t, err, "get")
	assert.Error(t, s.Set("a", "v"), "set")
	assert.Error(t, s.Delete("a"), "delete")

	if os.Geteuid() != 0 { // root writes anywhere
		ro := filepath.Join(dir, "ro")
		require.NoError(t, os.Mkdir(ro, 0o500))
		assert.Error(t, (&FileStore{Path: filepath.Join(ro, "secrets.toml")}).Set("a", "v"), "a directory it can't write")
		assert.Error(t, (&FileStore{Path: filepath.Join(ro, "sub", "secrets.toml")}).Set("a", "v"), "a directory it can't make")
	}
}

// TestMemoryKind checks the in-memory store's name.
func TestMemoryKind(t *testing.T) {
	assert.Equal(t, "memory", (&Memory{}).Kind())
}
