// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExportPptx(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string
		args    map[string]any
		wantOut string
		wantErr string
		slides  int
	}{
		{
			name:    "beside the file",
			files:   map[string]string{"deck.md": "# Title\n\n---\n\n# Slide 2\n- Bullet"},
			args:    map[string]any{"path": "deck.md"},
			wantOut: "deck.pptx",
			slides:  2,
		},
		{
			name:    "markdown given with output",
			args:    map[string]any{"markdown": "# Title Slide\n## Subhead\n---\n# Next Slide\n- Point", "output": "out/deck.pptx"},
			wantOut: "out/deck.pptx",
			slides:  2,
		},
		{
			name:    "output not a pptx file",
			files:   map[string]string{"a.md": "# Slide"},
			args:    map[string]any{"path": "a.md", "output": "a.pdf"},
			wantErr: "must end in .pptx",
		},
		{
			name:    "markdown without output",
			args:    map[string]any{"markdown": "# Slide"},
			wantErr: "where to write the PowerPoint presentation",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tc.files {
				p := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
			}

			ws, err := OpenWorkspace(WorkspaceOptions{Dir: dir})
			require.NoError(t, err)
			t.Cleanup(func() { ws.Close() })

			out := runTool(t, toolOf(t)(NewExportPptxTool(ws, allowAll())), tc.args)
			if tc.wantErr != "" {
				assert.Contains(t, errOf(out), tc.wantErr)
				return
			}
			require.Empty(t, errOf(out))
			assert.Equal(t, tc.wantOut, out["output"])
			assert.EqualValues(t, tc.slides, out["pages"])

			data, err := os.ReadFile(filepath.Join(dir, tc.wantOut))
			require.NoError(t, err)
			assert.EqualValues(t, len(data), out["bytes"])

			z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			require.NoError(t, err, "a .pptx is a zip archive")
			assert.NotEmpty(t, z.File)
		})
	}
}

func TestExportHTMLSlides(t *testing.T) {
	dir := t.TempDir()
	deckPath := filepath.Join(dir, "presentation.md")
	content := "# Executive Summary\n## Q4 Results\n---\n# Metrics\n### $10M\n- ARR\n"
	require.NoError(t, os.WriteFile(deckPath, []byte(content), 0o644))

	ws, err := OpenWorkspace(WorkspaceOptions{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { ws.Close() })

	out := runTool(t, toolOf(t)(NewExportHTMLSlidesTool(ws, allowAll())), map[string]any{
		"path": "presentation.md",
	})
	require.Empty(t, errOf(out))
	assert.Equal(t, "presentation.html", out["output"])
	assert.EqualValues(t, 2, out["pages"])

	htmlData, err := os.ReadFile(filepath.Join(dir, "presentation.html"))
	require.NoError(t, err)
	assert.Contains(t, string(htmlData), "Executive Summary")
	assert.Contains(t, string(htmlData), "Presenter View")
}

func TestExportPptxApproval(t *testing.T) {
	ws, dir := newTestWorkspace(t)
	writeFile(t, filepath.Join(dir, "pitch.md"), "# Pitch Deck\n---\n# Features\n- Speed")
	h, reqs := approverHooks(false)
	out := runTool(t, toolOf(t)(NewExportPptxTool(ws, h)), map[string]any{"path": "pitch.md"})
	assert.NotEmpty(t, errOf(out))
	require.Len(t, *reqs, 1)
	assert.Equal(t, "export_pptx", (*reqs)[0].Tool)
	assert.Equal(t, api.ActionWrite, (*reqs)[0].Kind)
	assert.Contains(t, (*reqs)[0].Detail, "Create pitch.pptx from pitch.md (")
	assert.NoFileExists(t, filepath.Join(dir, "pitch.pptx"))
	assert.Equal(t, "a/b.pptx", ExportPptxOutputPath("a/b.md", ""))
}
