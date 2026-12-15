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
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// keyKind identifies a decoded terminal input event.
type keyKind int

const (
	keyRune keyKind = iota
	keyEnter
	keyNewline
	keyTab
	keyShiftTab
	keyBackspace
	keyDelete
	keyAltBackspace
	keyUp
	keyDown
	keyLeft
	keyRight
	keyHome
	keyEnd
	keyPgUp
	keyPgDown
	keyWordLeft
	keyWordRight
	keyCtrl
	keyEsc
	keyPaste
	keyEOF
)

// keyEvent is one decoded keystroke, escape sequence, or bracketed paste.
type keyEvent struct {
	kind keyKind
	// r holds the printable rune for keyRune, or the lowercase letter ('a'..'z'
	// or '_') for keyCtrl.
	r rune
	// text holds the normalized, sanitized content for keyPaste.
	text string
}

// ctrlRune returns the control byte rune (0x01..0x1a or 0x1f) for a keyCtrl
// event, or 0 for other event kinds.
func (e keyEvent) ctrlRune() rune {
	if e.kind != keyCtrl {
		return 0
	}
	if e.r >= 'a' && e.r <= 'z' {
		return e.r - 'a' + 1
	}
	if e.r == '_' {
		return 0x1f
	}
	return 0
}

const (
	defaultMaxPasteBytes = 4 << 20 // 4 MiB cap on bracketed paste payloads
	defaultEscTimeout    = 25 * time.Millisecond
	maxCSILen            = 64
	pasteEndMarker       = "\x1b[201~"
)

var pasteEndBytes = []byte(pasteEndMarker)

// keyDecoder incrementally decodes raw terminal bytes into keyEvents without
// spawning goroutines. When ready is non-nil, it uses ready(timeout) to
// distinguish a lone Esc keypress from an escape sequence arriving over a TTY.
type keyDecoder struct {
	in            io.Reader
	ready         func(timeout time.Duration) (bool, error)
	escTimeout    time.Duration
	maxPasteBytes int
	buf           []byte
	eof           bool
}

// newKeyDecoder creates a streaming decoder over in. ready may be nil when in
// is a pipe or buffer.
func newKeyDecoder(in io.Reader, ready func(time.Duration) (bool, error)) *keyDecoder {
	return &keyDecoder{
		in:            in,
		ready:         ready,
		escTimeout:    defaultEscTimeout,
		maxPasteBytes: defaultMaxPasteBytes,
	}
}

// Next reads and returns the next keyEvent. On end-of-stream it returns
// keyEvent{kind: keyEOF}, nil. Non-EOF I/O errors are returned directly.
func (d *keyDecoder) Next() (keyEvent, error) {
	for {
		if len(d.buf) == 0 {
			if d.eof {
				return keyEvent{kind: keyEOF}, nil
			}
			if err := d.fill(); err != nil {
				return keyEvent{}, err
			}
			if len(d.buf) == 0 {
				if d.eof {
					return keyEvent{kind: keyEOF}, nil
				}
				continue
			}
		}

		b := d.buf[0]
		switch {
		case b == '\r':
			d.consume(1)
			return keyEvent{kind: keyEnter}, nil
		case b == '\n':
			d.consume(1)
			return keyEvent{kind: keyNewline}, nil
		case b == '\t':
			d.consume(1)
			return keyEvent{kind: keyTab}, nil
		case b == 0x7f || b == 0x08:
			// Both DEL (0x7f) and BS/Ctrl+H (0x08) act as Backspace across terminals.
			d.consume(1)
			return keyEvent{kind: keyBackspace}, nil
		case b == 0x1b:
			ev, ok, err := d.decodeEscape()
			if err != nil {
				return keyEvent{}, err
			}
			if ok {
				return ev, nil
			}
		case b >= 0x01 && b <= 0x1a:
			d.consume(1)
			return keyEvent{kind: keyCtrl, r: rune('a' + b - 1)}, nil
		case b == 0x1f:
			d.consume(1)
			return keyEvent{kind: keyCtrl, r: '_'}, nil
		case b < 0x20:
			// Ignore other C0 control bytes (NUL, FS, GS, RS).
			d.consume(1)
		case b < 0x80:
			d.consume(1)
			return keyEvent{kind: keyRune, r: rune(b)}, nil
		default:
			ev, ok, err := d.decodeUTF8()
			if err != nil {
				return keyEvent{}, err
			}
			if ok {
				return ev, nil
			}
		}
	}
}

func (d *keyDecoder) consume(n int) {
	if n >= len(d.buf) {
		d.buf = d.buf[:0]
		return
	}
	copy(d.buf, d.buf[n:])
	d.buf = d.buf[:len(d.buf)-n]
}

// hasBuffered reports whether unread bytes or EOF are already queued inside d.
func (d *keyDecoder) hasBuffered() bool {
	return len(d.buf) > 0 || d.eof
}

func (d *keyDecoder) fill() error {
	var tmp [256]byte
	n, err := d.in.Read(tmp[:])
	if n > 0 {
		d.buf = append(d.buf, tmp[:n]...)
	}
	if err == io.EOF {
		d.eof = true
		return nil
	}
	return err
}

// waitMore attempts to read additional bytes into d.buf. When d.ready is set,
// it waits up to timeout for bytes to become readable before calling fill.
func (d *keyDecoder) waitMore(timeout time.Duration) (bool, error) {
	if d.eof {
		return false, nil
	}
	if d.ready != nil {
		ok, err := d.ready(timeout)
		if err != nil || !ok {
			return false, err
		}
	}
	before := len(d.buf)
	if err := d.fill(); err != nil {
		return false, err
	}
	return len(d.buf) > before, nil
}

func (d *keyDecoder) decodeUTF8() (keyEvent, bool, error) {
	for !utf8.FullRune(d.buf) && len(d.buf) < utf8.UTFMax && !d.eof {
		if err := d.fill(); err != nil {
			return keyEvent{}, false, err
		}
	}
	r, size := utf8.DecodeRune(d.buf)
	d.consume(size)
	if r == rlKeyEsc {
		return keyEvent{kind: keyEsc}, true, nil
	}
	if r == utf8.RuneError && size == 1 {
		return keyEvent{}, false, nil
	}
	if unicode.IsPrint(r) {
		return keyEvent{kind: keyRune, r: r}, true, nil
	}
	return keyEvent{}, false, nil
}

func (d *keyDecoder) decodeEscape() (keyEvent, bool, error) {
	if len(d.buf) == 1 {
		got, err := d.waitMore(d.escTimeout)
		if err != nil {
			return keyEvent{}, false, err
		}
		if !got {
			d.consume(1)
			return keyEvent{kind: keyEsc}, true, nil
		}
	}

	next := d.buf[1]
	if next >= 0x80 {
		// Non-ASCII byte (UTF-8 rune or injected rlKeyEsc) after Esc: emit lone Esc.
		d.consume(1)
		return keyEvent{kind: keyEsc}, true, nil
	}
	switch next {
	case 0x1b:
		// Two consecutive ESC bytes: emit the first as lone Esc and keep the second.
		d.consume(1)
		return keyEvent{kind: keyEsc}, true, nil
	case '\r', '\n':
		d.consume(2)
		return keyEvent{kind: keyNewline}, true, nil
	case 0x7f, 0x08:
		d.consume(2)
		return keyEvent{kind: keyAltBackspace}, true, nil
	case 'b', 'B':
		d.consume(2)
		return keyEvent{kind: keyWordLeft}, true, nil
	case 'f', 'F':
		d.consume(2)
		return keyEvent{kind: keyWordRight}, true, nil
	case '[':
		d.consume(2)
		return d.decodeCSI()
	case 'O':
		d.consume(2)
		return d.decodeSS3()
	default:
		// Consume unrecognized Alt+key sequence rather than leaking text.
		d.consume(2)
		return keyEvent{}, false, nil
	}
}

func (d *keyDecoder) decodeSS3() (keyEvent, bool, error) {
	if len(d.buf) == 0 {
		got, err := d.waitMore(d.escTimeout)
		if err != nil || !got {
			return keyEvent{}, false, err
		}
	}
	b := d.buf[0]
	d.consume(1)
	switch b {
	case 'A':
		return keyEvent{kind: keyUp}, true, nil
	case 'B':
		return keyEvent{kind: keyDown}, true, nil
	case 'C':
		return keyEvent{kind: keyRight}, true, nil
	case 'D':
		return keyEvent{kind: keyLeft}, true, nil
	case 'H':
		return keyEvent{kind: keyHome}, true, nil
	case 'F':
		return keyEvent{kind: keyEnd}, true, nil
	case 'M':
		return keyEvent{kind: keyEnter}, true, nil
	default:
		return keyEvent{}, false, nil
	}
}

func (d *keyDecoder) decodeCSI() (keyEvent, bool, error) {
	var seq [maxCSILen]byte
	n := 0
	var final byte

	for n < maxCSILen {
		if len(d.buf) == 0 {
			got, err := d.waitMore(d.escTimeout)
			if err != nil {
				return keyEvent{}, false, err
			}
			if !got {
				return keyEvent{}, false, nil
			}
		}
		b := d.buf[0]
		if b == 0x1b {
			// Interrupted by a new escape sequence; leave 0x1b unread.
			return keyEvent{}, false, nil
		}
		d.consume(1)
		if b >= 0x40 && b <= 0x7e {
			final = b
			break
		}
		seq[n] = b
		n++
	}
	if final == 0 {
		return keyEvent{}, false, nil
	}

	params := string(seq[:n])
	switch final {
	case 'A':
		return keyEvent{kind: keyUp}, true, nil
	case 'B':
		return keyEvent{kind: keyDown}, true, nil
	case 'C':
		if isWordModifier(params) {
			return keyEvent{kind: keyWordRight}, true, nil
		}
		return keyEvent{kind: keyRight}, true, nil
	case 'D':
		if isWordModifier(params) {
			return keyEvent{kind: keyWordLeft}, true, nil
		}
		return keyEvent{kind: keyLeft}, true, nil
	case 'H':
		return keyEvent{kind: keyHome}, true, nil
	case 'F':
		return keyEvent{kind: keyEnd}, true, nil
	case 'Z':
		return keyEvent{kind: keyShiftTab}, true, nil
	case '~':
		return d.decodeCSITilde(params)
	case 'u':
		ev, ok := decodeCSIu(params)
		return ev, ok, nil
	default:
		return keyEvent{}, false, nil
	}
}

// isWordModifier reports whether CSI arrow params encode Ctrl (5) or Alt (3),
// e.g. "1;5" or "1;3".
func isWordModifier(params string) bool {
	return params == "1;5" || params == "1;3"
}

func (d *keyDecoder) decodeCSITilde(params string) (keyEvent, bool, error) {
	switch params {
	case "1", "7":
		return keyEvent{kind: keyHome}, true, nil
	case "3", "3;1":
		return keyEvent{kind: keyDelete}, true, nil
	case "4", "8":
		return keyEvent{kind: keyEnd}, true, nil
	case "5":
		return keyEvent{kind: keyPgUp}, true, nil
	case "6":
		return keyEvent{kind: keyPgDown}, true, nil
	case "200":
		return d.readPaste()
	case "27;2;13", "27;3;13", "27;4;13":
		// xterm modifyOtherKeys: Shift+Enter, Alt+Enter, Shift+Alt+Enter.
		return keyEvent{kind: keyNewline}, true, nil
	case "27;1;13":
		return keyEvent{kind: keyEnter}, true, nil
	case "27;2;9":
		return keyEvent{kind: keyShiftTab}, true, nil
	default:
		return keyEvent{}, false, nil
	}
}

// decodeCSIu decodes Kitty / CSI-u keyboard sequences (\x1b[<codepoint>;<mod>u).
func decodeCSIu(params string) (keyEvent, bool) {
	parts := strings.Split(params, ";")
	if len(parts) == 0 || len(parts) > 3 {
		return keyEvent{}, false
	}
	codeStr, _, _ := strings.Cut(parts[0], ":")
	code, err := strconv.Atoi(codeStr)
	if err != nil {
		return keyEvent{}, false
	}
	mod := 1
	if len(parts) >= 2 && parts[1] != "" {
		modStr, evType, hasEvType := strings.Cut(parts[1], ":")
		if hasEvType && evType == "3" {
			// Ignore Kitty key-release events.
			return keyEvent{}, false
		}
		m, err := strconv.Atoi(modStr)
		if err != nil {
			return keyEvent{}, false
		}
		mod = m
	}

	switch code {
	case 13:
		switch mod {
		case 1:
			return keyEvent{kind: keyEnter}, true
		case 2, 3, 4:
			return keyEvent{kind: keyNewline}, true
		}
	case 9:
		switch mod {
		case 1:
			return keyEvent{kind: keyTab}, true
		case 2:
			return keyEvent{kind: keyShiftTab}, true
		}
	case 27:
		if mod == 1 {
			return keyEvent{kind: keyEsc}, true
		}
	case 127, 8:
		switch mod {
		case 1:
			return keyEvent{kind: keyBackspace}, true
		case 3:
			return keyEvent{kind: keyAltBackspace}, true
		}
	}
	return keyEvent{}, false
}

// readPaste collects bytes until the bracketed paste end marker (\x1b[201~) or
// EOF. Payloads exceeding maxPasteBytes are truncated cleanly while still
// draining until the end marker so overflow bytes never leak as keystrokes.
func (d *keyDecoder) readPaste() (keyEvent, bool, error) {
	limit := d.maxPasteBytes
	if limit <= 0 {
		limit = defaultMaxPasteBytes
	}
	var collected []byte
	appendCapped := func(p []byte) {
		if len(collected) >= limit || len(p) == 0 {
			return
		}
		rem := limit - len(collected)
		if len(p) > rem {
			p = p[:rem]
		}
		collected = append(collected, p...)
	}

	tailKeep := len(pasteEndBytes) - 1
	for {
		if idx := bytes.Index(d.buf, pasteEndBytes); idx >= 0 {
			appendCapped(d.buf[:idx])
			d.consume(idx + len(pasteEndBytes))
			return keyEvent{kind: keyPaste, text: sanitizePaste(collected)}, true, nil
		}
		if d.eof {
			appendCapped(d.buf)
			d.buf = d.buf[:0]
			return keyEvent{kind: keyPaste, text: sanitizePaste(collected)}, true, nil
		}
		if len(d.buf) > tailKeep {
			flush := len(d.buf) - tailKeep
			appendCapped(d.buf[:flush])
			d.consume(flush)
		}
		if err := d.fill(); err != nil {
			return keyEvent{}, false, err
		}
	}
}

// sanitizePaste normalizes CRLF and CR to LF and strips unsafe control
// characters while preserving newlines and tabs.
func sanitizePaste(raw []byte) string {
	var sb strings.Builder
	sb.Grow(len(raw))
	for len(raw) > 0 {
		if raw[0] == '\r' {
			sb.WriteByte('\n')
			if len(raw) > 1 && raw[1] == '\n' {
				raw = raw[2:]
			} else {
				raw = raw[1:]
			}
			continue
		}
		r, size := utf8.DecodeRune(raw)
		raw = raw[size:]
		if r == utf8.RuneError && size == 1 {
			continue
		}
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}
