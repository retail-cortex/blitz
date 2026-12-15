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

package tui

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComposerRendererFramedLayoutAndRedraw(t *testing.T) {
	withColor(t, true, nil)

	var out bytes.Buffer
	r := newComposerRenderer(&out, false, func() (int, int) { return 40, 24 })
	buf := newComposerBuffer()
	buf.SetText("hello\nworld")

	r.Render(composerRenderState{
		prompt: "blitz › ",
		buf:    buf,
		framed: true,
	})
	first := out.String()
	assert.Contains(t, first, strings.Repeat("─", 40))
	assert.Contains(t, first, "blitz › hello")
	assert.Contains(t, first, "        world")
	assert.Equal(t, 4, r.drawnRows) // top rule + 2 lines + bottom rule
	assert.Equal(t, 2, r.cursorRow) // second buffer line

	// Redrawing erases the previous frame cleanly by moving up cursorRow rows.
	out.Reset()
	buf.InsertRune('!')
	r.Render(composerRenderState{
		prompt: "blitz › ",
		buf:    buf,
		framed: true,
	})
	second := out.String()
	assert.True(t, strings.HasPrefix(second, "\x1b[2A\r\x1b[J"), "expected erase prefix, got %q", second)
	assert.Contains(t, second, "        world!")

	// Finish clears the temporary frame and writes clean transcript lines.
	out.Reset()
	r.Finish("blitz › ", "hello\nworld!", "")
	finished := out.String()
	assert.True(t, strings.HasPrefix(finished, "\x1b[2A\r\x1b[J"))
	assert.Contains(t, finished, "blitz › hello\n        world!\n")
	assert.Equal(t, 0, r.drawnRows)
}

func TestComposerRendererNoColorAndDumbFallback(t *testing.T) {
	t.Run("NO_COLOR uses ASCII rules and no color escapes", func(t *testing.T) {
		withColor(t, false, nil)
		var out bytes.Buffer
		r := newComposerRenderer(&out, false, func() (int, int) { return 40, 10 })
		buf := newComposerBuffer()
		buf.SetText("hi")
		buf.InsertPaste("a\nb\nc")

		r.Render(composerRenderState{
			prompt: "> ",
			buf:    buf,
			framed: true,
			ghost:  "ghost",
		})
		s := out.String()
		assert.Contains(t, s, strings.Repeat("-", 40))
		assert.NotContains(t, s, "─")
		assert.NotContains(t, s, "ghost")
		assert.Contains(t, s, "[Pasted text #1 +3 lines]")
	})

	t.Run("TERM=dumb emits zero ANSI escapes", func(t *testing.T) {
		withColor(t, false, nil)
		var out bytes.Buffer
		r := newComposerRenderer(&out, true, func() (int, int) { return 80, 24 })
		buf := newComposerBuffer()
		buf.SetText("plain")

		r.Render(composerRenderState{prompt: "> ", buf: buf, framed: true})
		r.Render(composerRenderState{prompt: "> ", buf: buf, framed: true})
		r.ClearScreen()
		r.Finish("> ", "plain", "")
		assert.NotContains(t, out.String(), "\x1b")
		assert.Equal(t, "> plain\n", out.String())

		out.Reset()
		r.Clear()
		r.Finish("> ", "fresh", "^C")
		assert.Equal(t, "> fresh^C\n", out.String())
	})

	t.Run("zero width omits horizontal rules cleanly", func(t *testing.T) {
		withColor(t, true, nil)
		var out bytes.Buffer
		r := newComposerRenderer(&out, false, nil)
		buf := newComposerBuffer()
		buf.SetText("ok")
		r.Render(composerRenderState{prompt: "> ", buf: buf, framed: true})
		assert.NotContains(t, out.String(), "─")
		assert.Equal(t, 1, r.drawnRows)
	})
}

func TestComposerRendererBelowBoxStates(t *testing.T) {
	withColor(t, true, nil)

	t.Run("reverse search found and not found", func(t *testing.T) {
		var out bytes.Buffer
		r := newComposerRenderer(&out, false, func() (int, int) { return 60, 24 })
		buf := newComposerBuffer()
		buf.SetText("git status")

		r.Render(composerRenderState{
			prompt:      "> ",
			buf:         buf,
			framed:      true,
			searching:   true,
			searchQuery: "git",
			searchMatch: "git status",
			searchFound: true,
		})
		assert.Contains(t, out.String(), "(reverse-i-search) 'git': git status")

		out.Reset()
		r.Render(composerRenderState{
			prompt:      "> ",
			buf:         buf,
			framed:      true,
			searching:   true,
			searchQuery: "zzz",
			searchFound: false,
		})
		assert.Contains(t, out.String(), "(failed reverse-i-search) 'zzz'")
	})

	t.Run("completion menu renders highlight and scroll counter", func(t *testing.T) {
		var out bytes.Buffer
		r := newComposerRenderer(&out, false, func() (int, int) { return 60, 24 })
		buf := newComposerBuffer()
		buf.SetText("/s")

		items := make([]string, 12)
		for i := range items {
			items[i] = fmt.Sprintf("/cmd-%02d", i)
		}
		r.Render(composerRenderState{
			prompt:    "> ",
			buf:       buf,
			framed:    true,
			menuItems: items,
			menuIdx:   9,
			menuTop:   0,
		})
		s := out.String()
		assert.Contains(t, s, "❯ ")
		assert.Contains(t, s, "/cmd-09")
		assert.Contains(t, s, "10/12")
		assert.LessOrEqual(t, r.drawnRows, 24)
	})

	t.Run("vim normal badge appears on bottom rule", func(t *testing.T) {
		var out bytes.Buffer
		r := newComposerRenderer(&out, false, func() (int, int) { return 40, 10 })
		buf := newComposerBuffer()
		buf.SetText("edit me")
		r.Render(composerRenderState{
			prompt:    "> ",
			buf:       buf,
			framed:    true,
			vimNormal: true,
		})
		assert.Contains(t, out.String(), "NORMAL")
	})

	t.Run("paste chips are styled in color mode", func(t *testing.T) {
		var out bytes.Buffer
		r := newComposerRenderer(&out, false, func() (int, int) { return 60, 10 })
		buf := newComposerBuffer()
		buf.InsertPaste("one\ntwo")
		r.Render(composerRenderState{prompt: "> ", buf: buf, framed: true})
		assert.Contains(t, out.String(), Cyan+"[Pasted text #1 +2 lines]"+Reset)
	})
}

func TestComposerRendererViewportClampingAndNarrowWidth(t *testing.T) {
	withColor(t, true, nil)

	t.Run("clamps multi-line buffer to terminal height and follows cursor", func(t *testing.T) {
		var out bytes.Buffer
		const termHeight = 6
		r := newComposerRenderer(&out, false, func() (int, int) { return 40, termHeight })
		buf := newComposerBuffer()
		lines := make([]string, 15)
		for i := range lines {
			lines[i] = fmt.Sprintf("line-%02d", i)
		}
		buf.SetText(strings.Join(lines, "\n"))

		r.Render(composerRenderState{prompt: "> ", buf: buf, framed: true})
		assert.LessOrEqual(t, r.drawnRows, termHeight)
		assert.Contains(t, out.String(), "line-14")
		assert.NotContains(t, out.String(), "line-00")

		// Move cursor back to top: viewport scrolls up.
		out.Reset()
		buf.SetCursor(0)
		r.Render(composerRenderState{prompt: "> ", buf: buf, framed: true})
		assert.LessOrEqual(t, r.drawnRows, termHeight)
		assert.Contains(t, out.String(), "line-00")
	})

	t.Run("tiny height drops rules so input remains visible", func(t *testing.T) {
		var out bytes.Buffer
		r := newComposerRenderer(&out, false, func() (int, int) { return 40, 2 })
		buf := newComposerBuffer()
		buf.SetText("a\nb\nc")
		r.Render(composerRenderState{prompt: "> ", buf: buf, framed: true})
		assert.LessOrEqual(t, r.drawnRows, 2)
		assert.NotContains(t, out.String(), "─")
	})

	t.Run("very narrow terminal places prompt on its own line", func(t *testing.T) {
		var out bytes.Buffer
		r := newComposerRenderer(&out, false, func() (int, int) { return 10, 10 })
		buf := newComposerBuffer()
		buf.SetText("hello world")
		r.Render(composerRenderState{prompt: "blitz [plan] › ", buf: buf, framed: true})
		assert.Contains(t, out.String(), "blitz [p…")
		assert.LessOrEqual(t, r.drawnRows, 10)
	})

	t.Run("ghost text omitted when it would exceed width", func(t *testing.T) {
		var out bytes.Buffer
		r := newComposerRenderer(&out, false, func() (int, int) { return 15, 10 })
		buf := newComposerBuffer()
		buf.SetText("/permi")
		r.Render(composerRenderState{
			prompt: "> ",
			buf:    buf,
			ghost:  "ssions",
			hint:   " — very long usage description",
		})
		assert.NotContains(t, out.String(), "very long")
	})
}

func TestComposerRenderHelpers(t *testing.T) {
	assert.Equal(t, "", clipColumns("abc", 0))
	assert.Equal(t, "…", clipColumns("abc", 1))
	assert.Equal(t, "abc", clipColumns("abc", 3))
	assert.Equal(t, "ab…", clipColumns("abcd", 3))
	assert.Equal(t, "中…", clipColumns("中文测试", 3))
	assert.Equal(t, 4, stringDisplayWidth(Bold+"中文"+Reset))
	assert.Equal(t, "› ", lastPromptLine("header\n› "))
	assert.Equal(t, "ab…", clipDisplayANSI(Bold+"abcd"+Reset, 3))
	assert.Equal(t, Bold+"ab"+Reset, clipDisplayANSI(Bold+"ab"+Reset, 3))

	// ClearScreen emits screen reset and resets row count.
	var out bytes.Buffer
	r := newComposerRenderer(&out, false, func() (int, int) { return 40, 10 })
	buf := newComposerBuffer()
	buf.SetText("x")
	r.Render(composerRenderState{prompt: "> ", buf: buf})
	require.Greater(t, r.drawnRows, 0)
	out.Reset()
	r.ClearScreen()
	assert.Equal(t, "\x1b[H\x1b[2J", out.String())
	assert.Equal(t, 0, r.drawnRows)

	// Nil-safe and boundary branches.
	var nilR composerRenderer
	nilR.Render(composerRenderState{prompt: "> ", buf: buf})
	nilR.Clear()
	nilR.ClearScreen()
	nilR.Finish("> ", "x", "")
	assert.Equal(t, "", horizontalRule(0, ""))
	assert.Nil(t, renderBelowBox(composerRenderState{searching: true}, 40, 0))

	// Tight menu budget reserves room for hint and scrolls up when menuIdx < menuTop.
	rows := renderBelowBox(composerRenderState{
		menuItems: []string{"a", "b", "c", "d"},
		menuIdx:   0,
		menuTop:   2,
	}, 40, 3)
	assert.Len(t, rows, 3)
}
