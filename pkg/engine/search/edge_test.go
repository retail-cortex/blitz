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

package search

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dupListSource emits duplicate item references from List to verify deduplication.
type dupListSource struct {
	*memSource
	extra []Item
}

func (d *dupListSource) List(ctx context.Context) ([]Item, error) {
	items, err := d.memSource.List(ctx)
	return append(items, d.extra...), err
}

// skipCloseSource closes the index DB and returns ErrSkip for one trigger ref.
type skipCloseSource struct {
	name       string
	triggerRef string
	items      []Item
	x          **Index
}

func (s *skipCloseSource) Name() string { return s.name }

func (s *skipCloseSource) List(context.Context) ([]Item, error) { return s.items, nil }

func (s *skipCloseSource) Read(_ context.Context, ref string) (Doc, error) {
	if ref == s.triggerRef {
		_ = (*s.x).db.Close()
		return Doc{}, ErrSkip
	}
	return Doc{Title: ref, Text: "body"}, nil
}

// dimSwitchEmbedder returns vectors of a configurable dimension.
type dimSwitchEmbedder struct {
	model string
	dim   atomic.Int32
}

func (d *dimSwitchEmbedder) Model() string { return d.model }

func (d *dimSwitchEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	n := int(d.dim.Load())
	out := make([][]float32, len(texts))
	for i := range texts {
		v := make([]float32, n)
		v[0] = 1
		out[i] = v
	}
	return out, nil
}

func execAll(t *testing.T, x *Index, stmts ...string) {
	t.Helper()
	for _, stmt := range stmts {
		_, err := x.db.Exec(stmt)
		require.NoError(t, err)
	}
}

func openEnrichedDoc(t *testing.T) *Index {
	t.Helper()
	files := newSource("files")
	files.set("a.go", "package a", t0)
	x, err := Open(t.TempDir(), []Source{files}, nil, WithEnricher(&fakeEnricher{}, 10, nil))
	require.NoError(t, err)
	t.Cleanup(func() { _ = x.Close() })
	require.NoError(t, x.Scan(context.Background()))
	return x
}

func TestPostScanCallback(t *testing.T) {
	cases := []struct {
		name      string
		makeCtx   func() context.Context
		wantCalls int32
	}{
		{name: "runs after scan completes", makeCtx: context.Background, wantCalls: 1},
		{
			name: "skipped when context is cancelled",
			makeCtx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
			wantCalls: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := newSource("files")
			files.set("a.go", "package a", t0)
			var calls atomic.Int32
			x, err := Open(t.TempDir(), []Source{files}, nil, WithPostScan(func(context.Context) { calls.Add(1) }))
			require.NoError(t, err)
			t.Cleanup(func() { _ = x.Close() })
			require.NoError(t, x.Scan(tc.makeCtx()))
			assert.Equal(t, tc.wantCalls, calls.Load())
		})
	}
}

func TestNormalizeFolderAndDuplicateList(t *testing.T) {
	t.Run("normalizeFolder strips dot-slash prefix", func(t *testing.T) {
		x := openTest(t, nil)
		for _, tc := range []struct{ name, in, want string }{
			{name: "dot-slash child", in: "./sub", want: "sub"},
			{name: "dot-slash nested", in: "./a/b/", want: "a/b"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, x.normalizeFolder(tc.in))
			})
		}
	})

	t.Run("duplicate refs in List are read once", func(t *testing.T) {
		base := newSource("files")
		base.set("a.go", "package a", t0)
		src := &dupListSource{memSource: base, extra: []Item{{Ref: "a.go", Size: 9, Modified: t0}}}
		x := openTest(t, nil, src)
		require.NoError(t, x.Scan(context.Background()))
		assert.Equal(t, 1, base.readsOf("a.go"))
		assert.Equal(t, 1, x.Status().Items["files"])
	})
}

func TestEnrichFaults(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		setup func(t *testing.T, x *Index)
		run   func(x *Index) error
	}{
		{
			name:  "enrichPending scan error on non-integer size",
			setup: func(t *testing.T, x *Index) { execAll(t, x, `UPDATE docs SET size = 'bad', meta_hash = ''`) },
			run:   func(x *Index) error { return x.enrichPending(ctx) },
		},
		{
			name:  "enrichPending docText error when chunks table missing",
			setup: func(t *testing.T, x *Index) { execAll(t, x, `UPDATE docs SET meta_hash = ''`, `DROP TABLE chunks`) },
			run:   func(x *Index) error { return x.enrichPending(ctx) },
		},
		{
			name: "enrichPending setAbout error on skipped doc",
			setup: func(t *testing.T, x *Index) {
				_, err := x.db.Exec(`UPDATE docs SET meta_hash = '', hash = ?`, unreadableHash)
				require.NoError(t, err)
				trigger("BEFORE UPDATE OF meta_hash ON docs")(t, x, "")
			},
			run: func(x *Index) error { return x.enrichPending(ctx) },
		},
		{
			name: "docText scan error on NULL body",
			setup: func(t *testing.T, x *Index) {
				execAll(t, x, `DELETE FROM words`, `INSERT INTO words(rowid, title, body) SELECT id, 't', NULL FROM chunks`)
			},
			run: func(x *Index) error { _, err := x.docText(ctx, 1); return err },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := openEnrichedDoc(t)
			tc.setup(t, x)
			require.Error(t, tc.run(x))
		})
	}
}

func TestAboutAndMatchFaults(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		setup func(t *testing.T, x *Index)
		run   func(x *Index) error
	}{
		{
			name:  "setAbout delete error when about table dropped",
			setup: func(t *testing.T, x *Index) { execAll(t, x, `DROP TABLE about`) },
			run:   func(x *Index) error { return x.setAbout(1, "h1", Description{Summary: "s"}) },
		},
		{
			name: "setAbout insert error on about table trigger",
			setup: func(t *testing.T, x *Index) {
				execAll(t, x, `DROP TABLE about`, `CREATE TABLE about(rowid INTEGER PRIMARY KEY, summary TEXT, tags TEXT, columns TEXT)`)
				trigger("BEFORE INSERT ON about")(t, x, "")
			},
			run: func(x *Index) error { return x.setAbout(1, "h1", Description{Summary: "s"}) },
		},
		{
			name: "aboutMatch scan error on non-integer chunk id",
			setup: func(t *testing.T, x *Index) {
				execAll(t, x, `DROP TABLE chunks`, `CREATE TABLE chunks(id TEXT, doc INTEGER)`, `INSERT INTO chunks(id, doc) SELECT 'not-int', id FROM docs`)
			},
			run: func(x *Index) error { _, err := x.aboutMatch(ctx, `"described"`, []string{"files"}, "", 5); return err },
		},
		{
			name: "match scan error on NULL body with matching title",
			setup: func(t *testing.T, x *Index) {
				execAll(t, x, `DELETE FROM words`, `INSERT INTO words(rowid, title, body) SELECT id, 'findme', NULL FROM chunks`)
			},
			run: func(x *Index) error {
				_, err := x.match(ctx, "words", `"findme"*`, "bm25(words, 4.0, 1.0)", []string{"files"}, "", 5)
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := openEnrichedDoc(t)
			tc.setup(t, x)
			require.Error(t, tc.run(x))
		})
	}
}

func TestIndexMigrateAndCountsFaults(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, x *Index)
		run   func(x *Index) error
	}{
		{
			name: "migrate fails when schema index collides with table",
			setup: func(t *testing.T, x *Index) {
				execAll(t, x, `DELETE FROM meta WHERE key = 'version'`, `DROP INDEX chunks_doc`, `CREATE TABLE chunks_doc(x INTEGER)`)
			},
			run: func(x *Index) error { return x.migrate() },
		},
		{
			name:  "purgeRemovedExternalRoots fails when docs table dropped",
			setup: func(t *testing.T, x *Index) { execAll(t, x, `DROP TABLE docs`) },
			run:   func(x *Index) error { return x.purgeRemovedExternalRoots() },
		},
		{
			name: "purgeRemovedExternalRoots fails scanning NULL ref",
			setup: func(t *testing.T, x *Index) {
				execAll(t, x, `DROP TABLE docs`, `CREATE TABLE docs(id INTEGER, source TEXT, ref TEXT)`, `INSERT INTO docs VALUES(1, 'files', NULL)`)
			},
			run: func(x *Index) error { return x.purgeRemovedExternalRoots() },
		},
		{
			name: "counts fails scanning NULL source",
			setup: func(t *testing.T, x *Index) {
				execAll(t, x, `DROP TABLE docs`, `CREATE TABLE docs(source TEXT, hash TEXT)`, `INSERT INTO docs VALUES(NULL, 'h')`)
			},
			run: func(x *Index) error { _, err := x.counts(); return err },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := openTest(t, nil)
			tc.setup(t, x)
			require.Error(t, tc.run(x))
		})
	}
}

func TestOpenPurgeExternalRootsFaults(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
	}{
		{
			name: "Open fails when dropping removed external doc is blocked",
			setup: func(t *testing.T, dir string) {
				src := newSource("files")
				src.put("/ext/doc.md", memItem{doc: Doc{Title: "doc.md", Text: "hi"}, mod: t0, size: 2})
				x, err := Open(dir, []Source{src}, nil, WithExternalRoots([]string{"/ext"}))
				require.NoError(t, err)
				require.NoError(t, x.Scan(ctx))
				trigger("BEFORE DELETE ON docs")(t, x, dir)
				require.NoError(t, x.Close())
			},
		},
		{
			name: "Open fails when external_roots meta write is blocked",
			setup: func(t *testing.T, dir string) {
				x, err := Open(dir, nil, nil)
				require.NoError(t, err)
				trigger("BEFORE INSERT ON meta WHEN NEW.key = 'external_roots'")(t, x, dir)
				require.NoError(t, x.Close())
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.setup(t, dir)
			_, err := Open(dir, nil, nil, WithExternalRoots(nil))
			require.Error(t, err)
		})
	}
}

func TestScanHiddenAndDropTxFaults(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		nextItems []Item
	}{
		{
			name: "hidden update fails to begin tx after DB closed on ErrSkip",
			nextItems: []Item{
				{Ref: "0skip.md", Size: 1, Modified: t0},
				{Ref: "a.md", Size: 4, Modified: t0, Hidden: true},
			},
		},
		{
			name:      "drop loop fails to begin tx after DB closed on ErrSkip",
			nextItems: []Item{{Ref: "0skip.md", Size: 1, Modified: t0}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := newSource("files")
			files.set("a.md", "body", t0)
			x1, err := Open(dir, []Source{files}, nil)
			require.NoError(t, err)
			require.NoError(t, x1.Scan(ctx))
			require.NoError(t, x1.Close())

			var x2 *Index
			src := &skipCloseSource{name: "files", triggerRef: "0skip.md", items: tc.nextItems, x: &x2}
			x2, err = Open(dir, []Source{src}, nil)
			require.NoError(t, err)
			require.Error(t, x2.Scan(ctx))
		})
	}
}

func TestScanTableFaults(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		prepare func(t *testing.T, x *Index, files *memSource)
		run     func(x *Index) error
	}{
		{
			name: "hidden update fails on UPDATE docs trigger",
			prepare: func(t *testing.T, x *Index, files *memSource) {
				trigger("BEFORE UPDATE OF hidden ON docs")(t, x, "")
				files.put("a.md", memItem{doc: Doc{Title: "a.md", Text: "body"}, mod: t0, size: 4, hidden: true})
			},
			run: func(x *Index) error { return x.Scan(ctx) },
		},
		{
			name:    "known fails scanning non-integer size",
			prepare: func(t *testing.T, x *Index, _ *memSource) { execAll(t, x, `UPDATE docs SET size = 'bad'`) },
			run:     func(x *Index) error { _, err := x.known("files"); return err },
		},
		{
			name: "put fails when words table dropped",
			prepare: func(t *testing.T, x *Index, files *memSource) {
				execAll(t, x, `DROP TABLE words`)
				files.set("b.md", "body", t0)
			},
			run: func(x *Index) error { return x.Scan(ctx) },
		},
		{
			name: "put fails when grams table dropped",
			prepare: func(t *testing.T, x *Index, files *memSource) {
				execAll(t, x, `DROP TABLE grams`)
				files.set("b.md", "body", t0)
			},
			run: func(x *Index) error { return x.Scan(ctx) },
		},
		{
			name: "drop fails when about table dropped",
			prepare: func(t *testing.T, x *Index, files *memSource) {
				execAll(t, x, `DROP TABLE about`)
				files.remove("a.md")
			},
			run: func(x *Index) error { return x.Scan(ctx) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := newSource("files")
			files.set("a.md", "body", t0)
			x := openTest(t, nil, files)
			require.NoError(t, x.Scan(ctx))
			tc.prepare(t, x, files)
			require.Error(t, tc.run(x))
		})
	}
}

func installDeferredCommitFault(t *testing.T, x *Index, when string) {
	t.Helper()
	x.db.SetMaxOpenConns(1)
	execAll(t, x,
		`PRAGMA foreign_keys = ON`,
		`CREATE TABLE fk_parent(id INTEGER PRIMARY KEY)`,
		`CREATE TABLE fk_child(p INTEGER REFERENCES fk_parent(id) DEFERRABLE INITIALLY DEFERRED)`,
		fmt.Sprintf(`CREATE TRIGGER fail_commit %s BEGIN INSERT INTO fk_child(p) VALUES(999); END`, when),
	)
}

func populateBatch(src *memSource, count int, hidden bool) {
	for i := range count {
		ref := fmt.Sprintf("f%03d.md", i)
		src.put(ref, memItem{doc: Doc{Title: ref, Text: "body"}, mod: t0, size: 4, hidden: hidden})
	}
}

func TestScanBatchCommitFaults(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		prepare func(t *testing.T, x *Index, files *memSource)
	}{
		{
			name: "batch commit fails on hidden flag updates",
			prepare: func(t *testing.T, x *Index, files *memSource) {
				populateBatch(files, batchSize, false)
				require.NoError(t, x.Scan(ctx))
				installDeferredCommitFault(t, x, "AFTER UPDATE OF hidden ON docs")
				populateBatch(files, batchSize, true)
			},
		},
		{
			name: "batch commit fails on document inserts",
			prepare: func(t *testing.T, x *Index, files *memSource) {
				installDeferredCommitFault(t, x, "AFTER INSERT ON docs")
				populateBatch(files, batchSize, false)
			},
		},
		{
			name: "batch commit fails on document drops",
			prepare: func(t *testing.T, x *Index, files *memSource) {
				populateBatch(files, batchSize, false)
				require.NoError(t, x.Scan(ctx))
				installDeferredCommitFault(t, x, "AFTER DELETE ON docs")
				for i := range batchSize {
					files.remove(fmt.Sprintf("f%03d.md", i))
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := newSource("files")
			x := openTest(t, nil, files)
			tc.prepare(t, x, files)
			require.Error(t, x.Scan(ctx))
		})
	}
}

func TestVectorOpenAndEmbedFaults(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		run  func(t *testing.T) error
	}{
		{
			name: "openVectors fails when vectors path is a file",
			run: func(t *testing.T) error {
				dir := t.TempDir()
				x, err := Open(dir, nil, nil)
				require.NoError(t, err)
				execAll(t, x, `INSERT INTO meta(key, value) VALUES('embedding_model', 'fake/one')`)
				require.NoError(t, x.Close())
				require.NoError(t, os.WriteFile(filepath.Join(dir, "vectors"), []byte("x"), 0o600))
				_, err = Open(dir, nil, nil, WithEmbedder(&fakeEmbedder{model: "fake/one"}))
				return err
			},
		},
		{
			name: "embedPending query fails when chunks table dropped",
			run: func(t *testing.T) error {
				x, err := Open(t.TempDir(), nil, nil, WithEmbedder(&fakeEmbedder{model: "fake/one"}))
				require.NoError(t, err)
				t.Cleanup(func() { _ = x.Close() })
				execAll(t, x, `DROP TABLE chunks`)
				return x.embedPending(ctx)
			},
		},
		{
			name: "embedPending scan fails on NULL body",
			run: func(t *testing.T) error {
				files := newSource("files")
				files.set("a.md", "car", t0)
				x := openTest(t, nil, files)
				require.NoError(t, x.Scan(ctx))
				x.embedder = &fakeEmbedder{model: "fake/one"}
				execAll(t, x, `DELETE FROM words`, `INSERT INTO words(rowid, title, body) SELECT id, 't', NULL FROM chunks`)
				return x.embedPending(ctx)
			},
		},
		{
			name: "embedPending returns ctx.Err when cancelled and vectors nil",
			run: func(t *testing.T) error {
				x := openTest(t, nil)
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				return x.embedPending(cancelled)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, tc.run(t))
		})
	}
}

func TestVectorQueryAndStaleFaults(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		run  func(t *testing.T) error
	}{
		{
			name: "pruneStaleVectors fails when vectors path is a file",
			run: func(t *testing.T) error {
				x := openTest(t, nil)
				execAll(t, x, `INSERT INTO stale(chunk, source) VALUES(1, 'files')`)
				vecFile := filepath.Join(t.TempDir(), "vectors")
				require.NoError(t, os.WriteFile(vecFile, []byte("x"), 0o600))
				return x.pruneStaleVectors(ctx, vecFile)
			},
		},
		{
			name: "dropStaleFrom scan fails on NULL source",
			run: func(t *testing.T) error {
				x, err := Open(t.TempDir(), nil, nil, WithEmbedder(&fakeEmbedder{model: "fake/one"}))
				require.NoError(t, err)
				t.Cleanup(func() { _ = x.Close() })
				execAll(t, x, `DROP TABLE stale`, `CREATE TABLE stale(chunk INTEGER, source TEXT)`, `INSERT INTO stale VALUES(1, NULL)`)
				return x.dropStale(ctx)
			},
		},
		{
			name: "similar fails on vector dimension mismatch",
			run: func(t *testing.T) error {
				emb := &dimSwitchEmbedder{model: "dim/v1"}
				emb.dim.Store(4)
				files := newSource("files")
				files.set("a.md", "car", t0)
				x, err := Open(t.TempDir(), []Source{files}, nil, WithEmbedder(emb))
				require.NoError(t, err)
				t.Cleanup(func() { _ = x.Close() })
				require.NoError(t, x.Scan(ctx))
				emb.dim.Store(2)
				_, err = x.similar(ctx, "car", []string{"files"}, 5)
				return err
			},
		},
		{
			name: "candidates scan fails on NULL body",
			run: func(t *testing.T) error {
				files := newSource("files")
				files.set("a.md", "car", t0)
				x := openTest(t, nil, files)
				require.NoError(t, x.Scan(ctx))
				execAll(t, x, `DELETE FROM words`, `INSERT INTO words(rowid, title, body) SELECT id, 't', NULL FROM chunks`)
				_, err := x.candidates(ctx, []int64{1})
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, tc.run(t))
		})
	}
}

func TestVectorNoOpPaths(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		run  func(t *testing.T) error
	}{
		{
			name: "pruneStaleVectors returns nil with zero stale rows",
			run: func(t *testing.T) error {
				x := openTest(t, nil)
				return x.pruneStaleVectors(ctx, filepath.Join(t.TempDir(), "vectors"))
			},
		},
		{
			name: "pruneStaleVectors returns nil when vectors dir is absent",
			run: func(t *testing.T) error {
				x := openTest(t, nil)
				execAll(t, x, `INSERT INTO stale(chunk, source) VALUES(1, 'files')`)
				return x.pruneStaleVectors(ctx, filepath.Join(t.TempDir(), "missing-vectors"))
			},
		},
		{
			name: "similar skips sources without a vector collection",
			run: func(t *testing.T) error {
				files, notes := newSource("files"), newSource("notes")
				files.set("a.md", "car", t0)
				x, err := Open(t.TempDir(), []Source{files, notes}, nil, WithEmbedder(&fakeEmbedder{model: "fake/one"}))
				require.NoError(t, err)
				t.Cleanup(func() { _ = x.Close() })
				require.NoError(t, x.Scan(ctx))
				cands, err := x.similar(ctx, "car", []string{"notes", "files"}, 5)
				require.Len(t, cands, 1)
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, tc.run(t))
		})
	}
}
