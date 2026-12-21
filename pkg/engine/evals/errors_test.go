// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package evals

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Save fails with what went wrong; a table's columns it doesn't know are
// left out, and a case without a type or scope writes them empty.
func TestSaveErrorsAndTableEdges(t *testing.T) {
	dir := t.TempDir()
	e := Eval{Name: "shop", Cases: []Case{{ID: "c1", Prompt: "p", Output: "o"}}}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "shop.md"), []byte("---\n- a\n---\n"), 0o644))
	_, _, err := Save(dir, e, "shop")
	assert.ErrorContains(t, err, "the eval's")

	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, _, err = Save(filepath.Join(file, "sub"), e, "")
	assert.Error(t, err, "a folder that can't be made")

	ro := filepath.Join(dir, "ro")
	require.NoError(t, os.Mkdir(ro, 0o555))
	t.Cleanup(func() { os.Chmod(ro, 0o755) })
	if f, err := os.Create(filepath.Join(ro, "probe")); err == nil {
		f.Close()
	} else {
		_, _, err = Save(ro, e, "")
		assert.Error(t, err, "a folder that can't be written")
	}

	_, cases, _, err := ParseTable("| ID | Notes | Prompt | Output |\n| --- | --- | --- | --- |\n| c1 | ignored | p | o |\n")
	require.NoError(t, err)
	require.Len(t, cases, 1)
	assert.Equal(t, "p", cases[0].Prompt)
	assert.Contains(t, Table([]Case{{ID: "c1", Prompt: "p", Output: "o"}}), "| c1 |  | p | o |  |  |  |")
}
