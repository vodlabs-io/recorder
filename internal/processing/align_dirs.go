package processing

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/vodlabs-io/recorder/internal/recording"
)

// AlignQueuedDirs rewrites the session folders in the queue that are spelled
// another way than goos (a runtime.GOOS value) has them on disk, so work queued
// under such a path is found by the folder a scan lists (ActiveVODWork,
// SessionBusy). downloadDir is the download folder. Call before Start.
//
// Finished rows are rewritten too: a session's sweep takes its Archive layout
// from an earlier row (see EnqueueMoveSweep).
func (s *Service) AlignQueuedDirs(ctx context.Context, goos, downloadDir string) error {
	if s.db == nil || goos != "windows" {
		return nil
	}
	local := func(dir string) string { return recording.DirOnDisk(goos, downloadDir, dir) }
	rel := func(dir string) string { return recording.RelDirOnDisk(goos, dir) }

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("align queued folders: %w", err)
	}
	defer tx.Rollback()
	for _, c := range []struct {
		table, column string
		onDisk        func(string) string
	}{
		{"postprocess_jobs", "base_out_dir", local},
		{"postprocess_jobs", "move_rel", rel},
		{"move_jobs", "base_out_dir", local},
		{"move_jobs", "rel_dir", rel},
	} {
		if err := alignColumn(ctx, tx, c.table, c.column, c.onDisk); err != nil {
			return fmt.Errorf("align %s.%s: %w", c.table, c.column, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("align queued folders: %w", err)
	}
	return nil
}

// alignColumn replaces each folder in a column with its onDisk spelling.
func alignColumn(ctx context.Context, tx *sql.Tx, table, column string, onDisk func(string) string) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT DISTINCT `+column+` FROM `+table+` WHERE `+column+` <> ''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	renamed := make(map[string]string)
	for rows.Next() {
		var dir string
		if err := rows.Scan(&dir); err != nil {
			return err
		}
		if to := onDisk(dir); to != dir {
			renamed[dir] = to
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for from, to := range renamed {
		if _, err := tx.ExecContext(ctx,
			`UPDATE `+table+` SET `+column+` = ? WHERE `+column+` = ?`, to, from); err != nil {
			return err
		}
	}
	return nil
}
