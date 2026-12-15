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
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chunkedReader delivers fixed byte chunks on each Read call to simulate split
// terminal writes and slow pipes.
type chunkedReader struct {
	chunks [][]byte
	idx    int
	err    error
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if c.idx >= len(c.chunks) {
		if c.err != nil {
			return 0, c.err
		}
		return 0, io.EOF
	}
	chunk := c.chunks[c.idx]
	n := copy(p, chunk)
	if n < len(chunk) {
		c.chunks[c.idx] = chunk[n:]
	} else {
		c.idx++
	}
	return n, nil
}

func decodeAll(t *testing.T, r io.Reader, ready func(time.Duration) (bool, error)) []keyEvent {
	t.Helper()
	dec := newKeyDecoder(r, ready)
	var events []keyEvent
	for {
		ev, err := dec.Next()
		require.NoError(t, err)
		if ev.kind == keyEOF {
			break
		}
		events = append(events, ev)
	}
	return events
}

func TestKeyDecoderSequences(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []keyEvent
	}{
		{
			name:  "printable ASCII and UTF-8",
			input: "aZ中🚀",
			want: []keyEvent{
				{kind: keyRune, r: 'a'},
				{kind: keyRune, r: 'Z'},
				{kind: keyRune, r: '中'},
				{kind: keyRune, r: '🚀'},
			},
		},
		{
			name:  "enter and newline variants",
			input: "\r\n\x1b[13;2u\x1b[13;3u\x1b[13;4u\x1b[13;2:1u\x1b[27;2;13~\x1b[27;3;13~\x1b[27;4;13~\x1b\r\x1b\n\x1b[13u\x1b[13;1u\x1b[27;1;13~",
			want: []keyEvent{
				{kind: keyEnter},
				{kind: keyNewline},
				{kind: keyNewline},
				{kind: keyNewline},
				{kind: keyNewline},
				{kind: keyNewline},
				{kind: keyNewline},
				{kind: keyNewline},
				{kind: keyNewline},
				{kind: keyNewline},
				{kind: keyNewline},
				{kind: keyEnter},
				{kind: keyEnter},
				{kind: keyEnter},
			},
		},
		{
			name:  "tab and shift+tab variants",
			input: "\t\x1b[Z\x1b[9u\x1b[9;1u\x1b[9;2u\x1b[27;2;9~",
			want: []keyEvent{
				{kind: keyTab},
				{kind: keyShiftTab},
				{kind: keyTab},
				{kind: keyTab},
				{kind: keyShiftTab},
				{kind: keyShiftTab},
			},
		},
		{
			name:  "backspace delete and alt+backspace",
			input: "\x7f\x08\x1b[3~\x1b[3;1~\x1b\x7f\x1b\x08\x1b[127u\x1b[127;3u\x1b[8;3u",
			want: []keyEvent{
				{kind: keyBackspace},
				{kind: keyBackspace},
				{kind: keyDelete},
				{kind: keyDelete},
				{kind: keyAltBackspace},
				{kind: keyAltBackspace},
				{kind: keyBackspace},
				{kind: keyAltBackspace},
				{kind: keyAltBackspace},
			},
		},
		{
			name:  "CSI arrows home end pgup pgdn word nav",
			input: "\x1b[A\x1b[B\x1b[C\x1b[D\x1b[H\x1b[F\x1b[1~\x1b[4~\x1b[7~\x1b[8~\x1b[5~\x1b[6~\x1b[1;5D\x1b[1;3D\x1bb\x1bB\x1b[1;5C\x1b[1;3C\x1bf\x1bF",
			want: []keyEvent{
				{kind: keyUp},
				{kind: keyDown},
				{kind: keyRight},
				{kind: keyLeft},
				{kind: keyHome},
				{kind: keyEnd},
				{kind: keyHome},
				{kind: keyEnd},
				{kind: keyHome},
				{kind: keyEnd},
				{kind: keyPgUp},
				{kind: keyPgDown},
				{kind: keyWordLeft},
				{kind: keyWordLeft},
				{kind: keyWordLeft},
				{kind: keyWordLeft},
				{kind: keyWordRight},
				{kind: keyWordRight},
				{kind: keyWordRight},
				{kind: keyWordRight},
			},
		},
		{
			name:  "SS3 navigation and keypad enter",
			input: "\x1bOA\x1bOB\x1bOC\x1bOD\x1bOH\x1bOF\x1bOM",
			want: []keyEvent{
				{kind: keyUp},
				{kind: keyDown},
				{kind: keyRight},
				{kind: keyLeft},
				{kind: keyHome},
				{kind: keyEnd},
				{kind: keyEnter},
			},
		},
		{
			name:  "ctrl keys excluding reserved cr lf tab bs",
			input: "\x01\x03\x04\x05\x07\x0b\x12\x15\x17\x1a\x1f",
			want: []keyEvent{
				{kind: keyCtrl, r: 'a'},
				{kind: keyCtrl, r: 'c'},
				{kind: keyCtrl, r: 'd'},
				{kind: keyCtrl, r: 'e'},
				{kind: keyCtrl, r: 'g'},
				{kind: keyCtrl, r: 'k'},
				{kind: keyCtrl, r: 'r'},
				{kind: keyCtrl, r: 'u'},
				{kind: keyCtrl, r: 'w'},
				{kind: keyCtrl, r: 'z'},
				{kind: keyCtrl, r: '_'},
			},
		},
		{
			name:  "lone esc double esc injected esc and csi-u esc",
			input: "\x1b\x1b" + string(rlKeyEsc) + "\x1b[27u\x1b",
			want: []keyEvent{
				{kind: keyEsc},
				{kind: keyEsc},
				{kind: keyEsc},
				{kind: keyEsc},
				{kind: keyEsc},
			},
		},
		{
			name:  "unknown sequences and release events skipped cleanly",
			input: "\x1b[13;2:3u\x1b[<0;10;20M\x1b[I\x1b[999~\x1bx\x1bOQ\x00\xffx",
			want: []keyEvent{
				{kind: keyRune, r: 'x'},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := decodeAll(t, strings.NewReader(tc.input), nil)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestKeyEventCtrlRune(t *testing.T) {
	tests := []struct {
		name string
		ev   keyEvent
		want rune
	}{
		{"ctrl+a", keyEvent{kind: keyCtrl, r: 'a'}, 0x01},
		{"ctrl+g", keyEvent{kind: keyCtrl, r: 'g'}, 0x07},
		{"ctrl+z", keyEvent{kind: keyCtrl, r: 'z'}, 0x1a},
		{"ctrl+_", keyEvent{kind: keyCtrl, r: '_'}, 0x1f},
		{"non-ctrl", keyEvent{kind: keyRune, r: 'a'}, 0},
		{"invalid ctrl", keyEvent{kind: keyCtrl, r: '!'}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.ev.ctrlRune())
		})
	}
}

func TestKeyDecoderSplitReadsByteByByte(t *testing.T) {
	raw := "hi\x1b[1;5D\x1b[13;2u\x1bOA\x1b[200~line1\r\nline2\r\tline3\x1b[201~!"
	chunks := make([][]byte, 0, len(raw))
	for i := range len(raw) {
		chunks = append(chunks, []byte{raw[i]})
	}
	got := decodeAll(t, &chunkedReader{chunks: chunks}, nil)
	want := []keyEvent{
		{kind: keyRune, r: 'h'},
		{kind: keyRune, r: 'i'},
		{kind: keyWordLeft},
		{kind: keyNewline},
		{kind: keyUp},
		{kind: keyPaste, text: "line1\nline2\n\tline3"},
		{kind: keyRune, r: '!'},
	}
	assert.Equal(t, want, got)
}

func TestKeyDecoderSplitUTF8(t *testing.T) {
	utf8Bytes := []byte("世界🚀")
	chunks := make([][]byte, 0, len(utf8Bytes))
	for _, b := range utf8Bytes {
		chunks = append(chunks, []byte{b})
	}
	got := decodeAll(t, &chunkedReader{chunks: chunks}, nil)
	assert.Equal(t, []keyEvent{
		{kind: keyRune, r: '世'},
		{kind: keyRune, r: '界'},
		{kind: keyRune, r: '🚀'},
	}, got)
}

func TestKeyDecoderLoneEscWithReadyPoll(t *testing.T) {
	t.Run("lone esc when ready times out", func(t *testing.T) {
		r := &chunkedReader{chunks: [][]byte{{0x1b}, {'a'}}}
		readyCalls := 0
		dec := newKeyDecoder(r, func(timeout time.Duration) (bool, error) {
			readyCalls++
			return false, nil
		})
		ev1, err := dec.Next()
		require.NoError(t, err)
		assert.Equal(t, keyEvent{kind: keyEsc}, ev1)
		assert.Equal(t, 1, readyCalls)

		ev2, err := dec.Next()
		require.NoError(t, err)
		assert.Equal(t, keyEvent{kind: keyRune, r: 'a'}, ev2)
	})

	t.Run("split escape sequence when ready returns true", func(t *testing.T) {
		r := &chunkedReader{chunks: [][]byte{{0x1b}, {'['}, {'A'}}}
		dec := newKeyDecoder(r, func(timeout time.Duration) (bool, error) {
			return true, nil
		})
		ev, err := dec.Next()
		require.NoError(t, err)
		assert.Equal(t, keyEvent{kind: keyUp}, ev)
	})
}

func TestKeyDecoderBracketedPaste(t *testing.T) {
	t.Run("sanitizes controls and normalizes newlines", func(t *testing.T) {
		payload := "\x1b[200~hello\r\nworld\r\tkeep\x00\x07\x1b[31m\x7f\u0085end\x1b[201~after"
		got := decodeAll(t, strings.NewReader(payload), nil)
		require.Len(t, got, 6)
		assert.Equal(t, keyEvent{kind: keyPaste, text: "hello\nworld\n\tkeep[31mend"}, got[0])
		assert.Equal(t, keyEvent{kind: keyRune, r: 'a'}, got[1])
		assert.Equal(t, keyEvent{kind: keyRune, r: 'r'}, got[5])
	})

	t.Run("bounded paste cap drains overflow until end marker", func(t *testing.T) {
		body := strings.Repeat("A", 100) + strings.Repeat("B", 100)
		stream := "\x1b[200~" + body + "\x1b[201~Z"
		dec := newKeyDecoder(strings.NewReader(stream), nil)
		dec.maxPasteBytes = 64

		ev1, err := dec.Next()
		require.NoError(t, err)
		assert.Equal(t, keyPaste, ev1.kind)
		assert.Equal(t, strings.Repeat("A", 64), ev1.text)

		ev2, err := dec.Next()
		require.NoError(t, err)
		assert.Equal(t, keyEvent{kind: keyRune, r: 'Z'}, ev2)

		ev3, err := dec.Next()
		require.NoError(t, err)
		assert.Equal(t, keyEvent{kind: keyEOF}, ev3)
	})

	t.Run("unterminated paste flushes on EOF", func(t *testing.T) {
		dec := newKeyDecoder(strings.NewReader("\x1b[200~partial\r\nline"), nil)
		ev1, err := dec.Next()
		require.NoError(t, err)
		assert.Equal(t, keyEvent{kind: keyPaste, text: "partial\nline"}, ev1)

		ev2, err := dec.Next()
		require.NoError(t, err)
		assert.Equal(t, keyEvent{kind: keyEOF}, ev2)
	})
}

func TestKeyDecoderErrors(t *testing.T) {
	boom := errors.New("read failed")

	t.Run("reader error propagates", func(t *testing.T) {
		dec := newKeyDecoder(&chunkedReader{err: boom}, nil)
		_, err := dec.Next()
		assert.ErrorIs(t, err, boom)
	})

	t.Run("ready error propagates", func(t *testing.T) {
		dec := newKeyDecoder(bytes.NewReader([]byte{0x1b}), func(time.Duration) (bool, error) {
			return false, boom
		})
		_, err := dec.Next()
		assert.ErrorIs(t, err, boom)
	})

	t.Run("truncated CSI and SS3 and malformed CSI-u", func(t *testing.T) {
		// CSI interrupted by new ESC, malformed CSI-u (parameter bytes 0x30..0x3f), non-printable C1 UTF-8, truncated SS3.
		stream := "\x1b[\x1bA\x1b[?u\x1b[13;?u\x1b[1;2;3;4u\u0085x\x1bO"
		got := decodeAll(t, strings.NewReader(stream), nil)
		assert.Equal(t, []keyEvent{{kind: keyRune, r: 'x'}}, got)

		// Overlong CSI exceeding maxCSILen terminates cleanly without hanging.
		overlong := "\x1b[" + strings.Repeat("1", maxCSILen)
		assert.Empty(t, decodeAll(t, strings.NewReader(overlong), nil))
	})

	t.Run("paste read error and UTF-8 read error propagate", func(t *testing.T) {
		dec := newKeyDecoder(&chunkedReader{chunks: [][]byte{[]byte("\x1b[200~abc")}, err: boom}, nil)
		_, err := dec.Next()
		assert.ErrorIs(t, err, boom)

		decUTF8 := newKeyDecoder(&chunkedReader{chunks: [][]byte{{0xe4}}, err: boom}, nil)
		_, err = decUTF8.Next()
		assert.ErrorIs(t, err, boom)

		decCSI := newKeyDecoder(&chunkedReader{chunks: [][]byte{[]byte("\x1b[")}, err: boom}, nil)
		_, err = decCSI.Next()
		assert.ErrorIs(t, err, boom)
	})
}
