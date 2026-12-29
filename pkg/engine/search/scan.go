// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package search

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/indexer"
)

// Chunks are about this many lines or bytes, so a hit lands near its line
// and a long file ranks by its best part.
const (
	chunkLines = 60
	chunkBytes = 2048
	// maxLine cuts a very long line (minified code) in the index.
	maxLine = 4096
)

// batchSize is how many changed items go in one transaction (Implements: PIDX-07).
const batchSize = 40

// unreadableHash marks an item its source couldn't read: kept, without
// text, so it isn't read again until it changes (a PDF that takes the
// whole extraction timeout would otherwise cost that on every scan).
const unreadableHash = "!unreadable"

// known is what the index holds of an item.
type known struct {
	id     int64
	size   int64
	mtime  int64
	hash   string
	hidden bool
}

// Scan brings the index up to date with every source: changed items are
// read again, new ones added, gone or no longer allowed ones dropped.
// Unchanged items (same size and time) aren't read. One scan runs at a
// time; ctx stops it between items.
func (x *Index) Scan(ctx context.Context) error {
	x.scanMu.Lock()
	defer x.scanMu.Unlock()
	if x.pacer != nil {
		x.pacer.Reset()
	}
	x.setStatus(func(s *Status) {
		s.Scanning = true
		s.Phase = indexer.PhaseIndexingSearch.String()
		s.ProgressDone = 0
		s.ProgressTotal = 0
	})
	var errs []error
	pausedOut := false
	for _, src := range x.sources {
		paused, err := x.scanSource(ctx, src)
		if err != nil {
			errs = append(errs, err)
		}
		if paused {
			pausedOut = true
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	var embedErr, enrichErr error
	if x.embedder != nil && ctx.Err() == nil && !pausedOut {
		embedErr = x.embedPending(ctx)
	}
	if x.enricher != nil && ctx.Err() == nil && !pausedOut {
		enrichErr = x.enrichPending(ctx)
	}
	if x.postScan != nil && ctx.Err() == nil && !pausedOut {
		x.postScan(ctx)
	}
	err := errors.Join(errs...)
	finished := time.Now()
	complete := ctx.Err() == nil && !pausedOut
	if complete { // kept, so the next process knows how fresh the index is
		_, _ = x.db.Exec(`INSERT INTO meta(key, value) VALUES('last_scan', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, strconv.FormatInt(finished.UnixNano(), 10))
	}
	counts, _ := x.counts()
	unreadable, _ := x.unreadable()
	embedded, _ := x.embedded()
	enriched, _ := x.enriched()
	x.setStatus(func(s *Status) {
		s.Enriched = enriched
		s.EnrichErr = ""
		if enrichErr != nil {
			s.EnrichErr = enrichErr.Error()
		}
		s.Scanning = false
		s.Phase = indexer.PhaseIdle.String()
		s.ProgressDone = 0
		s.ProgressTotal = 0
		s.Items = counts
		s.Unreadable = unreadable
		s.Embedded = embedded
		s.EmbedErr = ""
		if embedErr != nil {
			s.EmbedErr = embedErr.Error()
		}
		s.Err = ""
		if err != nil {
			s.Err = err.Error()
		}
		if complete {
			s.LastScan = finished
		}
	})
	return err
}

func (x *Index) setStatus(f func(*Status)) {
	x.mu.Lock()
	defer x.mu.Unlock()
	f(&x.status)
}

// scanSource scans one source in paced batches, pausing cleanly without
// losing already-committed progress (Implements: PIDX-07).
func (x *Index) scanSource(ctx context.Context, src Source) (bool, error) {
	name := src.Name()
	items, err := src.List(ctx)
	if err != nil {
		return false, err
	}
	have, err := x.known(name)
	if err != nil {
		return false, err
	}
	x.ReportProgress(indexer.Progress{
		Phase:     indexer.PhaseIndexingSearch,
		Processed: 0,
		Total:     len(items),
	})
	b := &batch{x: x}
	defer b.rollback()
	seen := make(map[string]bool, len(items))
	for idx, it := range items {
		if ctx.Err() != nil {
			return false, b.commit()
		}
		if x.paused != nil && x.paused() {
			err := b.commit()
			x.ReportProgress(indexer.Progress{
				Phase:     indexer.PhaseIndexingSearch,
				Processed: idx,
				Total:     len(items),
				Paused:    true,
			})
			return true, err
		}
		if x.allowed != nil && !x.allowed(name, it.Ref) {
			continue // dropped below, if it was indexed
		}
		if seen[it.Ref] {
			continue
		}
		seen[it.Ref] = true
		k, ok := have[it.Ref]
		committed := false
		if ok && k.size == it.Size && k.mtime == it.Modified.UnixNano() {
			if k.hidden != it.Hidden { // a .gitignore changed, not the file
				tx, err := b.tx()
				if err != nil {
					return false, err
				}
				if _, err := tx.Exec(`UPDATE docs SET hidden = ? WHERE id = ?`, it.Hidden, k.id); err != nil {
					return false, err
				}
				committed, err = b.done()
				if err != nil {
					return false, err
				}
			}
			if committed || (idx+1)%batchSize == 0 {
				x.ReportProgress(indexer.Progress{
					Phase:     indexer.PhaseIndexingSearch,
					Processed: idx + 1,
					Total:     len(items),
				})
				if x.pacer != nil {
					if err := x.pacer.Yield(ctx, nil); err != nil {
						return false, b.commit()
					}
				}
			}
			continue
		}
		doc, err := src.Read(ctx, it.Ref)
		if errors.Is(err, ErrSkip) {
			delete(seen, it.Ref)
			continue
		}
		if err != nil && ctx.Err() != nil {
			// Stopped part way through its read, not unreadable: left as
			// it was, read at the next scan (N26 engine-sub-2#19).
			return false, b.commit()
		}
		hash := digest(doc)
		if err != nil { // remembered, so it isn't read again until it changes
			doc, hash = Doc{Title: it.Ref}, unreadableHash
		}
		tx, err := b.tx()
		if err != nil {
			return false, err
		}
		if ok && k.hash == hash { // touched, not changed
			if _, err := tx.Exec(`UPDATE docs SET size = ?, mtime = ?, hidden = ? WHERE id = ?`, it.Size, it.Modified.UnixNano(), it.Hidden, k.id); err != nil {
				return false, err
			}
		} else if err := put(tx, name, it, doc, hash, k.id); err != nil {
			return false, err
		}
		committed, err = b.done()
		if err != nil {
			return false, err
		}
		if committed || (idx+1)%batchSize == 0 {
			x.ReportProgress(indexer.Progress{
				Phase:     indexer.PhaseIndexingSearch,
				Processed: idx + 1,
				Total:     len(items),
			})
			if x.pacer != nil {
				if err := x.pacer.Yield(ctx, nil); err != nil {
					return false, b.commit()
				}
			}
		}
	}
	for ref, k := range have {
		if seen[ref] {
			continue
		}
		if ctx.Err() != nil {
			return false, b.commit()
		}
		if x.paused != nil && x.paused() {
			return true, b.commit()
		}
		tx, err := b.tx()
		if err != nil {
			return false, err
		}
		if err := drop(tx, k.id); err != nil {
			return false, err
		}
		committed, err := b.done()
		if err != nil {
			return false, err
		}
		if committed && x.pacer != nil {
			if err := x.pacer.Yield(ctx, nil); err != nil {
				return false, nil
			}
		}
	}
	return false, b.commit()
}

// known is what the index holds of source's items, by reference.
func (x *Index) known(source string) (map[string]known, error) {
	rows, err := x.db.Query(`SELECT id, ref, size, mtime, hash, hidden FROM docs WHERE source = ?`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]known{}
	for rows.Next() {
		var ref string
		var k known
		if err := rows.Scan(&k.id, &ref, &k.size, &k.mtime, &k.hash, &k.hidden); err != nil {
			return nil, err
		}
		out[ref] = k
	}
	return out, rows.Err()
}

// batch groups changes into transactions of batchSize.
type batch struct {
	x *Index
	t *sql.Tx
	n int
}

func (b *batch) tx() (*sql.Tx, error) {
	if b.t == nil {
		t, err := b.x.db.Begin()
		if err != nil {
			return nil, err
		}
		b.t, b.n = t, 0
	}
	return b.t, nil
}

// done counts a change, committing every batchSize. It reports whether a
// commit occurred.
func (b *batch) done() (bool, error) {
	if b.n++; b.n >= batchSize {
		return true, b.commit()
	}
	return false, nil
}

func (b *batch) commit() error {
	if b.t == nil {
		return nil
	}
	err := b.t.Commit()
	b.t = nil
	return err
}

func (b *batch) rollback() {
	if b.t != nil {
		b.t.Rollback()
		b.t = nil
	}
}

// put stores an item's document in place of what id held (0: new).
func put(tx *sql.Tx, source string, it Item, doc Doc, hash string, id int64) error {
	_, err := putDoc(tx, source, it, doc, hash, id)
	return err
}

// putDoc stores an item's document in place of what id held (0: new) and
// returns the number of FTS5 chunks inserted (Implements: PIDX-08).
func putDoc(tx *sql.Tx, source string, it Item, doc Doc, hash string, id int64) (int, error) {
	now := time.Now().UnixNano()
	if id != 0 {
		if err := dropChunks(tx, id); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`UPDATE docs SET title = ?, size = ?, mtime = ?, hash = ?, indexed = ?, hidden = ? WHERE id = ?`,
			doc.Title, it.Size, it.Modified.UnixNano(), hash, now, it.Hidden, id); err != nil {
			return 0, err
		}
	} else {
		res, err := tx.Exec(`INSERT INTO docs(source, ref, title, size, mtime, hash, indexed, hidden) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			source, it.Ref, doc.Title, it.Size, it.Modified.UnixNano(), hash, now, it.Hidden)
		if err != nil {
			return 0, err
		}
		if id, err = res.LastInsertId(); err != nil {
			return 0, err
		}
	}
	pieces := chunk(doc)
	for _, c := range pieces {
		res, err := tx.Exec(`INSERT INTO chunks(doc, start_line, section) VALUES(?, ?, ?)`, id, c.line, c.section)
		if err != nil {
			return 0, err
		}
		cid, err := res.LastInsertId()
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO words(rowid, title, body) VALUES(?, ?, ?)`, cid, doc.Title, c.text); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO grams(rowid, body) VALUES(?, ?)`, cid, c.text); err != nil {
			return 0, err
		}
	}
	return len(pieces), nil
}

// drop removes a document and its chunks.
func drop(tx *sql.Tx, id int64) error {
	if err := dropChunks(tx, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM about WHERE rowid = ?`, id); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM docs WHERE id = ?`, id)
	return err
}

func dropChunks(tx *sql.Tx, id int64) error {
	for _, q := range []string{
		// Their vectors go at the next embedding pass.
		`INSERT OR IGNORE INTO stale(chunk, source) SELECT v.chunk, v.source FROM vectors v JOIN chunks c ON c.id = v.chunk WHERE c.doc = ?`,
		`DELETE FROM vectors WHERE chunk IN (SELECT id FROM chunks WHERE doc = ?)`,
		`DELETE FROM words WHERE rowid IN (SELECT id FROM chunks WHERE doc = ?)`,
		`DELETE FROM grams WHERE rowid IN (SELECT id FROM chunks WHERE doc = ?)`,
		`DELETE FROM chunks WHERE doc = ?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}

// digest identifies a document's content, so a file touched but not
// changed isn't indexed again (Implements: PIDX-08).
func digest(doc Doc) string {
	h := sha256.New()
	h.Write([]byte(doc.Title))
	h.Write([]byte{0})
	h.Write([]byte(doc.Text))
	for _, sec := range doc.Sections {
		h.Write([]byte{0})
		h.Write([]byte(strconv.Itoa(sec.Line)))
		h.Write([]byte{0})
		h.Write([]byte(sec.Label))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// piece is one chunk of a document: its text, first line and section.
type piece struct {
	text    string
	line    int
	section string
}

// chunk splits a document into pieces of about chunkLines lines or
// chunkBytes bytes, never across a section's start, in O(lines + sections log sections)
// time by sorting a copy of doc.Sections once and advancing cursors (Implements: PIDX-08).
func chunk(doc Doc) []piece {
	lines := strings.Split(doc.Text, "\n")
	var secs []Section
	if len(doc.Sections) > 0 {
		secs = make([]Section, len(doc.Sections))
		copy(secs, doc.Sections)
		slices.SortStableFunc(secs, func(a, b Section) int {
			return cmp.Compare(a.Line, b.Line)
		})
	}
	secIdx := 0
	curLabel := ""
	label := func(line int) string { // the section line falls in
		for secIdx < len(secs) && secs[secIdx].Line <= line {
			curLabel = secs[secIdx].Label
			secIdx++
		}
		return curLabel
	}
	startIdx := 0
	var out []piece
	var b strings.Builder
	first, n := 1, 0
	flush := func(next int) {
		if n > 0 && strings.TrimSpace(b.String()) != "" {
			out = append(out, piece{text: b.String(), line: first, section: label(first)})
		}
		b.Reset()
		first, n = next, 0
	}
	for i, l := range lines {
		line := i + 1
		for startIdx < len(secs) && secs[startIdx].Line < line {
			startIdx++
		}
		isStart := startIdx < len(secs) && secs[startIdx].Line == line
		if n > 0 && (isStart || n >= chunkLines || b.Len() >= chunkBytes) {
			flush(line)
		}
		if len(l) > maxLine {
			l = l[:maxLine]
		}
		if n > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(l)
		n++
	}
	flush(0)
	return out
}
