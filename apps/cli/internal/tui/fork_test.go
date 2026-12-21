// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExportName(t *testing.T) {
	for _, tt := range []struct{ title, id, want string }{
		{"Fix the build!", "s1", "fix-the-build.md"},
		{"", "s2", "session-s2.md"},
		{"A very long title that goes on and on past fifty characters for sure", "s3", "a-very-long-title-that-goes-on-and-on-past-fifty-c.md"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			assert.Equal(t, tt.want, exportName(tt.title, tt.id))
		})
	}
}

func TestForkAndExportCommands(t *testing.T) {
	app := newTestApp(t, nil)
	ctx := context.Background()
	out := captureStdout(t, func() { cmdFork(ctx, []string{"zero"}, app) })
	assert.Contains(t, out, "Usage: /fork")
	out = captureStdout(t, func() { cmdFork(ctx, nil, app) })
	assert.Contains(t, out, "✗", "no session yet")

	_, err := app.Workspace.NewSession()
	require.NoError(t, err)
	_, err = app.Workspace.RenameSession("Tidy up")
	require.NoError(t, err)
	out = captureStdout(t, func() { cmdExport(nil, app) })
	assert.Contains(t, out, "Wrote the session to")
	data, err := os.ReadFile(filepath.Join(app.Workspace.Dir(), "tidy-up.md"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "# Tidy up")
	out = captureStdout(t, func() { cmdExport([]string{"tidy.docx"}, app) })
	assert.Contains(t, out, "tidy.docx")
	data, err = os.ReadFile(filepath.Join(app.Workspace.Dir(), "tidy.docx"))
	require.NoError(t, err)
	assert.Equal(t, "PK", string(data[:2]), "a Word document is a zip")

	out = captureStdout(t, func() { cmdFork(ctx, nil, app) })
	assert.Contains(t, out, "Now in a copy of the session")
}
