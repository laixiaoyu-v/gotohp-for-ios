package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type photoFingerprint struct {
	sha1 []byte
	size int64
}

type photoSyncRecord struct {
	id         int64
	generation int64
	revision   []byte
	original   photoFingerprint
	video      photoFingerprint
	confirmed  photoSyncParts
}

type photoSyncIndex struct {
	db        *sql.DB
	lookup    *sql.Stmt
	accountID int64
}

func openPhotoSyncIndex(ctx context.Context, path, account string) (_ *photoSyncIndex, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = db.Close()
		}
	}()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, `
		PRAGMA journal_mode = WAL;
		PRAGMA synchronous = NORMAL;
		CREATE TABLE IF NOT EXISTS photo_assets (
			id INTEGER PRIMARY KEY,
			local_id TEXT NOT NULL UNIQUE,
			revision BLOB NOT NULL,
			generation INTEGER NOT NULL DEFAULT 1,
			original_sha1 BLOB,
			original_size INTEGER NOT NULL,
			video_sha1 BLOB,
			video_size INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS photo_sync_accounts (
			id INTEGER PRIMARY KEY,
			account_key BLOB NOT NULL UNIQUE
		);
		CREATE TABLE IF NOT EXISTS photo_sync_results (
			account_id INTEGER NOT NULL,
			asset_id INTEGER NOT NULL,
			generation INTEGER NOT NULL,
			parts INTEGER NOT NULL,
			PRIMARY KEY (account_id, asset_id)
		) WITHOUT ROWID;
	`); err != nil {
		return nil, err
	}
	accountKey := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(account))))
	if _, err = db.ExecContext(ctx, `INSERT OR IGNORE INTO photo_sync_accounts (account_key) VALUES (?)`, accountKey[:]); err != nil {
		return nil, err
	}
	index := &photoSyncIndex{db: db}
	if err = db.QueryRowContext(ctx, `SELECT id FROM photo_sync_accounts WHERE account_key = ?`, accountKey[:]).Scan(&index.accountID); err != nil {
		return nil, err
	}
	index.lookup, err = db.PrepareContext(ctx, `
		SELECT a.id, a.generation, a.revision, a.original_sha1, a.original_size,
		       a.video_sha1, a.video_size, COALESCE(r.parts, 0)
		FROM photo_assets a
		LEFT JOIN photo_sync_results r ON r.asset_id = a.id AND r.account_id = ? AND r.generation = a.generation
		WHERE a.local_id = ?
	`)
	if err != nil {
		return nil, err
	}
	return index, nil
}

func (index *photoSyncIndex) close() {
	_ = index.lookup.Close()
	_ = index.db.Close()
}

func (index *photoSyncIndex) resetConfirmations(ctx context.Context) error {
	_, err := index.db.ExecContext(ctx, `DELETE FROM photo_sync_results WHERE account_id = ?`, index.accountID)
	return err
}

func (index *photoSyncIndex) record(ctx context.Context, localID string) (record photoSyncRecord, err error) {
	err = index.lookup.QueryRowContext(ctx, index.accountID, localID).Scan(
		&record.id, &record.generation, &record.revision,
		&record.original.sha1, &record.original.size, &record.video.sha1, &record.video.size, &record.confirmed,
	)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return record, err
}

func (index *photoSyncIndex) saveFingerprints(ctx context.Context, entry PhotoLibraryEntry, record *photoSyncRecord) error {
	return index.db.QueryRowContext(ctx, `
		INSERT INTO photo_assets (local_id, revision, original_sha1, original_size, video_sha1, video_size)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (local_id) DO UPDATE SET
			generation = photo_assets.generation + (photo_assets.revision <> excluded.revision),
			revision = excluded.revision, original_sha1 = excluded.original_sha1, original_size = excluded.original_size,
			video_sha1 = excluded.video_sha1, video_size = excluded.video_size
		RETURNING id, generation
	`, entry.ID, entry.Revision[:], record.original.sha1, record.original.size, record.video.sha1, record.video.size).
		Scan(&record.id, &record.generation)
}

func (index *photoSyncIndex) invalidate(ctx context.Context, record photoSyncRecord) error {
	_, err := index.db.ExecContext(ctx, `
		UPDATE photo_assets SET generation = generation + 1,
			original_sha1 = NULL, original_size = 0, video_sha1 = NULL, video_size = 0
		WHERE id = ? AND generation = ?
	`, record.id, record.generation)
	return err
}

func (index *photoSyncIndex) confirm(ctx context.Context, record photoSyncRecord, parts photoSyncParts) error {
	_, err := index.db.ExecContext(ctx, `
		INSERT INTO photo_sync_results (account_id, asset_id, generation, parts) VALUES (?, ?, ?, ?)
		ON CONFLICT (account_id, asset_id) DO UPDATE SET generation = excluded.generation, parts = excluded.parts
	`, index.accountID, record.id, record.generation, parts)
	return err
}
