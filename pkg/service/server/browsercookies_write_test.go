// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openTestSQLite(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestUpsertProfileCookiesErrors(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	sample := []localCookie{{
		Domain: ".example.com",
		Name:   "sid",
		Value:  "tok",
		Path:   "/",
		Secure: true,
	}}

	t.Run("closed db fails BeginTx", func(t *testing.T) {
		db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "closed.sqlite"))
		require.NoError(t, err)
		require.NoError(t, db.Close())
		_, _, err = upsertProfileCookies(ctx, db, sample, now)
		assert.Error(t, err)
	})

	t.Run("missing cookies table fails PrepareContext", func(t *testing.T) {
		db := openTestSQLite(t, filepath.Join(t.TempDir(), "empty.sqlite"))
		_, _, err := upsertProfileCookies(ctx, db, sample, now)
		assert.Error(t, err)
	})

	t.Run("trigger abort fails ExecContext", func(t *testing.T) {
		db := openTestSQLite(t, filepath.Join(t.TempDir(), "abort.sqlite"))
		_, err := db.ExecContext(ctx, profileCookieSchemaSQL)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `CREATE TRIGGER block_ins BEFORE INSERT ON cookies BEGIN SELECT RAISE(ABORT, 'blocked'); END;`)
		require.NoError(t, err)
		_, _, err = upsertProfileCookies(ctx, db, sample, now)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "write cookie")
	})
}

func TestWriteProfileCookiesErrors(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	sample := []localCookie{{Domain: "example.com", Name: "a", Value: "1", Path: "/"}}

	t.Run("incompatible cookies schema fails upsert", func(t *testing.T) {
		profileDir := t.TempDir()
		defaultDir := filepath.Join(profileDir, "Default")
		require.NoError(t, os.MkdirAll(defaultDir, 0o700))
		db := openTestSQLite(t, filepath.Join(defaultDir, "Cookies"))
		_, err := db.ExecContext(ctx, `CREATE TABLE cookies (id INTEGER)`)
		require.NoError(t, err)
		require.NoError(t, db.Close())

		_, err = writeProfileCookies(ctx, profileDir, "chrome", sample, now)
		assert.Error(t, err)
	})

	t.Run("unwritable manifest path fails WriteJSON", func(t *testing.T) {
		profileDir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(profileDir, "Default"), 0o700))
		require.NoError(t, os.Chmod(profileDir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(profileDir, 0o700) })

		_, err := writeProfileCookies(ctx, profileDir, "chrome", sample, now)
		assert.Error(t, err)
	})
}

func TestCookieSnapshotAndCopyErrors(t *testing.T) {
	t.Run("copySQLiteSnapshot fails when TMPDIR is missing", func(t *testing.T) {
		t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "does-not-exist"))
		_, _, err := copySQLiteSnapshot(filepath.Join(t.TempDir(), "src.sqlite"))
		assert.Error(t, err)
	})

	t.Run("openSQLiteSnapshot fails on missing source", func(t *testing.T) {
		_, _, err := openSQLiteSnapshot(filepath.Join(t.TempDir(), "missing.sqlite"))
		assert.Error(t, err)
	})

	t.Run("copyFileMode fails reading a directory", func(t *testing.T) {
		srcDir := t.TempDir()
		dst := filepath.Join(t.TempDir(), "out")
		err := copyFileMode(srcDir, dst, 0o600)
		assert.Error(t, err)
	})
}
