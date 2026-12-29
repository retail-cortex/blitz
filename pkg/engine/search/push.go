// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	// DefaultMaxDocBytes is the default per-document text byte cap enforced by
	// UpsertDocs (256 KiB; Implements: PIDX-08).
	DefaultMaxDocBytes = 256 << 10

	// defaultPushSource is assigned when PushDoc.Source or DeleteDocs source is
	// omitted.
	defaultPushSource = "default"

	// maxRefBytes bounds document ref length in programmatic push APIs.
	maxRefBytes = 1024

	// maxTitleBytes bounds PushDoc.Title length in programmatic push APIs
	// (Implements: PIDX-08).
	maxTitleBytes = 1024

	// maxSectionsPerDoc bounds PushDoc.Sections count in programmatic push APIs
	// (Implements: PIDX-08).
	maxSectionsPerDoc = 2048

	// maxSectionLabelBytes bounds each PushDoc section label length
	// (Implements: PIDX-08).
	maxSectionLabelBytes = 256
)

// Sentinel errors returned by push-based search indexing APIs (Implements: PIDX-08).
var (
	// ErrInvalidRef reports a malformed, empty, or path-traversing document ref.
	ErrInvalidRef = errors.New("invalid document ref")
	// ErrDocTooLarge reports a PushDoc whose Text exceeds the configured byte cap.
	ErrDocTooLarge = errors.New("document exceeds maximum size")
	// ErrQuotaExceeded reports an UpsertDocs call that would exceed maxDocs.
	ErrQuotaExceeded = errors.New("search index document quota exceeded")
)

// PushDoc is a programmatically ingested document for push-based incremental
// indexing (Implements: PIDX-08).
type PushDoc struct {
	Source   string            `json:"source"`
	Ref      string            `json:"ref"`
	Title    string            `json:"title,omitempty"`
	Text     string            `json:"text"`
	Sections []Section         `json:"sections,omitempty"`
	Modified time.Time         `json:"modified,omitempty"`
	Hidden   bool              `json:"hidden,omitempty"`
	Meta     map[string]string `json:"meta,omitempty"`
}

// UpsertStats summarizes the outcome of an UpsertDocs operation
// (Implements: PIDX-08).
type UpsertStats struct {
	Upserted  int `json:"upserted"`
	Unchanged int `json:"unchanged"`
	Chunks    int `json:"chunks"`
}

// validatePushRef checks that ref is non-empty, bounded, free of control
// characters, and free of path traversal segments.
func validatePushRef(ref string) error {
	if strings.TrimSpace(ref) == "" || len(ref) > maxRefBytes {
		return fmt.Errorf("%w: %q", ErrInvalidRef, ref)
	}
	for _, r := range ref {
		if r == 0 || unicode.IsControl(r) {
			return fmt.Errorf("%w: control character in %q", ErrInvalidRef, ref)
		}
	}
	norm := strings.ReplaceAll(ref, `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return fmt.Errorf("%w: path traversal in %q", ErrInvalidRef, ref)
		}
	}
	return nil
}

func normalizePushSource(source string) (string, error) {
	s := strings.TrimSpace(source)
	if s == "" {
		return defaultPushSource, nil
	}
	if len(s) > 128 {
		return "", fmt.Errorf("%w: source too long", ErrInvalidRef)
	}
	for _, r := range s {
		if r == 0 || unicode.IsControl(r) || r == '/' || r == '\\' {
			return "", fmt.Errorf("%w: invalid source %q", ErrInvalidRef, source)
		}
	}
	return s, nil
}

type preparedPushDoc struct {
	source string
	item   Item
	doc    Doc
	hash   string
}

func (x *Index) preparePushDocs(docs []PushDoc) ([]preparedPushDoc, error) {
	maxBytes := x.maxDocBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxDocBytes
	}
	prepared := make([]preparedPushDoc, 0, len(docs))
	for _, d := range docs {
		pd, err := preparePushDoc(d, maxBytes)
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, pd)
	}
	return prepared, nil
}

func preparePushDoc(d PushDoc, maxBytes int) (preparedPushDoc, error) {
	src, err := normalizePushSource(d.Source)
	if err != nil {
		return preparedPushDoc{}, err
	}
	if err := validatePushRef(d.Ref); err != nil {
		return preparedPushDoc{}, err
	}
	// Bound Title, Sections count/labels, and total payload size (Implements: PIDX-08).
	if len(d.Title) > maxTitleBytes {
		return preparedPushDoc{}, fmt.Errorf("%w: %s title (%d bytes > %d)", ErrDocTooLarge, d.Ref, len(d.Title), maxTitleBytes)
	}
	if len(d.Sections) > maxSectionsPerDoc {
		return preparedPushDoc{}, fmt.Errorf("%w: %s sections (%d > %d)", ErrDocTooLarge, d.Ref, len(d.Sections), maxSectionsPerDoc)
	}
	totalSectionBytes := 0
	for _, sec := range d.Sections {
		if len(sec.Label) > maxSectionLabelBytes {
			return preparedPushDoc{}, fmt.Errorf("%w: %s section label (%d bytes > %d)", ErrDocTooLarge, d.Ref, len(sec.Label), maxSectionLabelBytes)
		}
		totalSectionBytes += len(sec.Label)
	}
	totalBytes := len(d.Title) + len(d.Text) + totalSectionBytes
	if totalBytes > maxBytes {
		return preparedPushDoc{}, fmt.Errorf("%w: %s (%d bytes > %d)", ErrDocTooLarge, d.Ref, totalBytes, maxBytes)
	}
	title := d.Title
	if title == "" {
		title = d.Ref
	}
	mod := d.Modified
	if mod.IsZero() {
		mod = time.Now()
	}
	doc := Doc{Title: title, Text: d.Text, Sections: d.Sections}
	return preparedPushDoc{
		source: src,
		item: Item{
			Ref:      d.Ref,
			Size:     int64(totalBytes),
			Modified: mod,
			Hidden:   d.Hidden,
		},
		doc:  doc,
		hash: digest(doc),
	}, nil
}

func (x *Index) upsertOneDoc(ctx context.Context, tx *sql.Tx, pd preparedPushDoc, totalDocs *int, stats *UpsertStats) error {
	var existingID int64
	var existingHash string
	err := tx.QueryRowContext(ctx, `SELECT id, hash FROM docs WHERE source = ? AND ref = ?`, pd.source, pd.item.Ref).Scan(&existingID, &existingHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if existingID != 0 && existingHash == pd.hash {
		if _, err := tx.ExecContext(ctx, `UPDATE docs SET size = ?, mtime = ?, hidden = ? WHERE id = ?`,
			pd.item.Size, pd.item.Modified.UnixNano(), pd.item.Hidden, existingID); err != nil {
			return err
		}
		stats.Unchanged++
		return nil
	}
	if existingID == 0 && x.maxDocs > 0 && *totalDocs >= x.maxDocs {
		return fmt.Errorf("%w: limit %d", ErrQuotaExceeded, x.maxDocs)
	}
	nChunks, err := putDoc(tx, pd.source, pd.item, pd.doc, pd.hash, existingID)
	if err != nil {
		return err
	}
	if existingID == 0 {
		*totalDocs++
	}
	stats.Upserted++
	stats.Chunks += nChunks
	return nil
}

func (x *Index) finishBatchStep(ctx context.Context, b *batch) error {
	committed, err := b.done()
	if err != nil {
		return err
	}
	if committed && x.pacer != nil {
		return x.pacer.Yield(ctx, x.paused)
	}
	return nil
}

func (x *Index) upsertPreparedLocked(ctx context.Context, prepared []preparedPushDoc, totalDocs int) (UpsertStats, error) {
	var stats UpsertStats
	b := &batch{x: x}
	defer b.rollback()

	for _, pd := range prepared {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		if x.allowed != nil && !x.allowed(pd.source, pd.item.Ref) {
			continue
		}
		tx, err := b.tx()
		if err != nil {
			return stats, err
		}
		if err := x.upsertOneDoc(ctx, tx, pd, &totalDocs, &stats); err != nil {
			return stats, err
		}
		if err := x.finishBatchStep(ctx, b); err != nil {
			return stats, err
		}
	}
	return stats, b.commit()
}

// UpsertDocs incrementally upserts programmatic documents into the index in
// paced transactions guarded by scanMu. It validates refs, enforces the
// per-document byte cap and optional maxDocs quota, chunks text into FTS5
// words/grams tables, updates metadata, and processes queued vector updates
// when embeddings are enabled (Implements: PIDX-08).
func (x *Index) UpsertDocs(ctx context.Context, docs []PushDoc) (UpsertStats, error) {
	if err := ctx.Err(); err != nil {
		return UpsertStats{}, err
	}
	if len(docs) == 0 {
		return UpsertStats{}, nil
	}
	prepared, err := x.preparePushDocs(docs)
	if err != nil {
		return UpsertStats{}, err
	}

	x.scanMu.Lock()
	defer x.scanMu.Unlock()

	if x.pacer != nil {
		x.pacer.Reset()
	}

	var totalDocs int
	if x.maxDocs > 0 {
		if totalDocs, err = x.DocCount(); err != nil {
			return UpsertStats{}, err
		}
	}

	stats, err := x.upsertPreparedLocked(ctx, prepared, totalDocs)
	if err != nil {
		return stats, err
	}

	var embedErr error
	if x.embedder != nil && ctx.Err() == nil && stats.Upserted > 0 {
		embedErr = x.embedPending(ctx)
	}

	now := time.Now()
	_, _ = x.db.Exec(`INSERT INTO meta(key, value) VALUES('last_scan', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		strconv.FormatInt(now.UnixNano(), 10))
	x.refreshStatus(now, embedErr)
	return stats, nil
}

func deleteOneDoc(ctx context.Context, tx *sql.Tx, src, ref string) (bool, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM docs WHERE source = ? AND ref = ?`, src, ref).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, drop(tx, id)
}

func (x *Index) deleteRefsLocked(ctx context.Context, src string, refs []string) error {
	b := &batch{x: x}
	defer b.rollback()

	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return err
		}
		tx, err := b.tx()
		if err != nil {
			return err
		}
		deleted, err := deleteOneDoc(ctx, tx, src, ref)
		if err != nil {
			return err
		}
		if deleted {
			if err := x.finishBatchStep(ctx, b); err != nil {
				return err
			}
		}
	}
	return b.commit()
}

// DeleteDocs removes the specified document refs under source from the index
// in paced batches guarded by scanMu (Implements: PIDX-08).
func (x *Index) DeleteDocs(ctx context.Context, source string, refs []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(refs) == 0 {
		return nil
	}
	src, err := normalizePushSource(source)
	if err != nil {
		return err
	}

	x.scanMu.Lock()
	defer x.scanMu.Unlock()

	if x.pacer != nil {
		x.pacer.Reset()
	}

	if err := x.deleteRefsLocked(ctx, src, refs); err != nil {
		return err
	}
	var embedErr error
	if x.embedder != nil && ctx.Err() == nil {
		embedErr = x.dropStale(ctx)
	}
	x.refreshStatus(time.Time{}, embedErr)
	return nil
}

// PurgeNamespace clears all indexed documents, chunks, FTS5 tables, and
// vectors stored in this index while keeping schema metadata intact
// (Implements: PIDX-08).
func (x *Index) PurgeNamespace(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	x.scanMu.Lock()
	defer x.scanMu.Unlock()

	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, q := range []string{
		`DELETE FROM words`,
		`DELETE FROM grams`,
		`DELETE FROM about`,
		`DELETE FROM chunks`,
		`DELETE FROM vectors`,
		`DELETE FROM stale`,
		`DELETE FROM docs`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	if x.vectors != nil {
		for name := range x.vectors.ListCollections() {
			if err := x.vectors.DeleteCollection(name); err != nil {
				return err
			}
		}
	}
	if x.vecDir != "" && x.vectors == nil {
		_ = os.RemoveAll(x.vecDir)
	}

	x.setStatus(func(s *Status) {
		s.Items = map[string]int{}
		s.Unreadable = 0
		s.Embedded = 0
		s.Enriched = 0
		s.EmbedErr = ""
		s.EnrichErr = ""
		s.Err = ""
	})
	return nil
}

func (x *Index) refreshStatus(lastScan time.Time, embedErr error) {
	counts, _ := x.counts()
	unreadable, _ := x.unreadable()
	embedded, _ := x.embedded()
	enriched, _ := x.enriched()
	x.setStatus(func(s *Status) {
		s.Items = counts
		s.Unreadable = unreadable
		s.Embedded = embedded
		s.Enriched = enriched
		s.EmbedErr = ""
		if embedErr != nil {
			s.EmbedErr = embedErr.Error()
		}
		if !lastScan.IsZero() {
			s.LastScan = lastScan
		}
	})
}
