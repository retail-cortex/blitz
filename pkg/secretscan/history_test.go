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

package secretscan

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A key committed once and removed since is still in the history that
// would be shared; a large binary isn't read.
func TestHistory(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=Ana", "-c", "user.email=ana@acme.com", "-c", "init.defaultBranch=main"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	git("init", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.py"), []byte("KEY = 'AKIA"+"IOSFODNN7EXAMPLE'\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# plans\n"), 0o600))
	git("add", "-A")
	git("commit", "-q", "-m", "first")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.py"), []byte("KEY = os.environ['KEY']\n"), 0o600))
	git("commit", "-q", "-am", "no key")

	found, complete, err := History(context.Background(), dir, "HEAD", 100)
	require.NoError(t, err)
	assert.True(t, complete)
	require.Len(t, found, 1)
	assert.Equal(t, "config.py", found[0].Path)
	assert.Equal(t, "AWS access key", found[0].Kind)

	// Two versions of config.py and README.md: three files, in folders
	// that don't count (N26 safety-enterprise#9).
	_, complete, err = History(context.Background(), dir, "HEAD", 3)
	require.NoError(t, err)
	assert.True(t, complete, "the files, not the folders, are counted")
	_, complete, err = History(context.Background(), dir, "HEAD", 2)
	require.NoError(t, err)
	assert.False(t, complete, "more files than it reads")

	// A value first seen as env.txt, then committed as .env, is read as
	// a settings file.
	value := "Zq8" + "rT4vL2mN7pX1wK9s"
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a", "env.txt"), []byte("DB_PASSWORD="+value+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_PASSWORD="+value+"\n"), 0o600))
	git("add", "-A")
	git("commit", "-q", "-m", "env")
	found, _, err = History(context.Background(), dir, "HEAD", 100)
	require.NoError(t, err)
	assert.Contains(t, found, Finding{Path: ".env", Line: 1, Kind: "secret value", Masked: mask(value)})
	_, _, err = History(context.Background(), dir, "nope", 10)
	assert.Error(t, err)
}

func TestHistoryMissingObjectLine(t *testing.T) {
	binDir := t.TempDir()
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"rev-list\" ]; then\n" +
		"  printf '0000000000000000000000000000000000000001 a.txt\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"printf '0000000000000000000000000000000000000001 missing\\n'\n"
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "git"), []byte(script), 0o755))
	t.Setenv("PATH", binDir)

	found, complete, err := History(context.Background(), t.TempDir(), "HEAD", 10)
	require.NoError(t, err)
	assert.True(t, complete)
	assert.Empty(t, found)
}

func TestHistoryCatFileErrors(t *testing.T) {
	tests := []struct {
		name   string
		script string
	}{
		{
			name: "cat-file binary missing after rev-list",
			script: "#!/bin/sh\n" +
				"/bin/rm -f \"$0\"\n" +
				"printf '0000000000000000000000000000000000000001 a.txt\\n'\n",
		},
		{
			name: "cat-file truncated object body",
			script: "#!/bin/sh\n" +
				"if [ \"$1\" = \"rev-list\" ]; then\n" +
				"  printf '0000000000000000000000000000000000000001 a.txt\\n'\n" +
				"  exit 0\n" +
				"fi\n" +
				"printf '0000000000000000000000000000000000000001 blob 500\\nshort'\n",
		},
		{
			name: "cat-file exits non-zero with large input",
			script: "#!/bin/sh\n" +
				"if [ \"$1\" = \"rev-list\" ]; then\n" +
				"  i=0\n" +
				"  while [ \"$i\" -lt 4000 ]; do\n" +
				"    printf '%040d a.txt\\n' \"$i\"\n" +
				"    i=$((i+1))\n" +
				"  done\n" +
				"  exit 0\n" +
				"fi\n" +
				"exit 1\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			binDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(binDir, "git"), []byte(tc.script), 0o755))
			t.Setenv("PATH", binDir)

			_, complete, err := History(context.Background(), t.TempDir(), "HEAD", 10)
			require.Error(t, err)
			assert.False(t, complete)
		})
	}
}
