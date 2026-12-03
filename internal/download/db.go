package download

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// terminalStatuses is the SQL set of statuses a Download leaves only by a
// retry.
const terminalStatuses = `('done', 'failed', 'cancelled')`

// maxTerminal caps the finished history kept for the queue screen.
const maxTerminal = 50

// openDB opens downloads.db at path with the same SQLite settings as the
// encode queue: one connection, WAL.
func openDB(ctx context.Context, path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create database folder: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, q := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA temp_store=memory;",
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			db.Close()
			return nil, fmt.Errorf("database settings: %w", err)
		}
	}
	schema := `
	CREATE TABLE IF NOT EXISTS downloads (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		vod TEXT NOT NULL,
		platform TEXT NOT NULL DEFAULT '',
		username TEXT NOT NULL DEFAULT '',
		display_name TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		category TEXT NOT NULL DEFAULT '',
		access TEXT NOT NULL DEFAULT '',
		started_at INTEGER NOT NULL DEFAULT 0,
		ended_at INTEGER NOT NULL DEFAULT 0,
		duration REAL NOT NULL DEFAULT 0,
		size INTEGER NOT NULL DEFAULT 0,
		have INTEGER NOT NULL DEFAULT 0,
		position INTEGER NOT NULL,
		status TEXT NOT NULL DEFAULT 'queued',
		stage TEXT NOT NULL DEFAULT '',
		reason TEXT NOT NULL DEFAULT '',
		error TEXT NOT NULL DEFAULT '',
		warning TEXT NOT NULL DEFAULT '',
		resume_at INTEGER NOT NULL DEFAULT 0,
		-- staging is the hidden folder the files are written into; target the
		-- Archive folder a finished Download is being copied to; dir where it
		-- ended up.
		staging TEXT NOT NULL DEFAULT '',
		target TEXT NOT NULL DEFAULT '',
		dir TEXT NOT NULL DEFAULT '',
		verify_failures INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		completed_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_downloads_status_pos ON downloads(status, position);

	CREATE TABLE IF NOT EXISTS download_files (
		download_id INTEGER NOT NULL,
		ord INTEGER NOT NULL,
		name TEXT NOT NULL,
		sha256 TEXT NOT NULL,
		size INTEGER NOT NULL,
		piece_size INTEGER NOT NULL DEFAULT 0,
		started_at INTEGER NOT NULL DEFAULT 0,
		ended_at INTEGER NOT NULL DEFAULT 0,
		duration REAL NOT NULL DEFAULT 0,
		-- pieces holds every piece's SHA-256 from the manifest, 32 bytes each;
		-- have is a bitset of the pieces written and checked.
		pieces BLOB,
		bt_root TEXT NOT NULL DEFAULT '',
		have BLOB,
		verified INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (download_id, ord)
	);

	CREATE TABLE IF NOT EXISTS download_meta (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	`
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	// A daemon stopped mid-Download leaves a row the workers would never pick
	// up again; it goes back in the queue and resumes from its pieces.
	for _, stmt := range []string{
		`UPDATE downloads SET status='queued', stage='' WHERE status IN ('downloading', 'verifying')`,
		pruneSQL,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("startup recovery: %w", err)
		}
	}
	return db, nil
}

var pruneSQL = `DELETE FROM downloads WHERE status IN ` + terminalStatuses + `
	AND id NOT IN (SELECT id FROM downloads WHERE status IN ` + terminalStatuses + `
		ORDER BY completed_at DESC, id DESC LIMIT ` + fmt.Sprint(maxTerminal) + `)`

// prune trims the finished history, and the file rows of Downloads that are
// gone.
func (s *Service) prune(ctx context.Context) {
	if _, err := s.db.ExecContext(ctx, pruneSQL); err != nil {
		s.log.Warn("Failed to prune finished downloads", "error", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM download_files WHERE download_id NOT IN (SELECT id FROM downloads)`); err != nil {
		s.log.Warn("Failed to prune download files", "error", err)
	}
}
