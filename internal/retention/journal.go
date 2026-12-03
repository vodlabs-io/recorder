package retention

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// TrashDirName is the per-root folder a VOD is renamed into before it is
// erased. Dot-prefixed, so the VOD Archive scan never descends into it.
const TrashDirName = ".vlrec-trash"

// ErrRefused wraps a re-check that kept a VOD from being deleted.
var ErrRefused = errors.New("not deleted")

// Deleter deletes VOD folders through the journal. The rename into the root's
// trash is the commit point: before it a failure leaves the VOD whole, after
// it the VOD is gone whatever the erase does, and recovery finishes the erase.
type Deleter struct {
	Store *Store
	Log   *slog.Logger
	// Suppress is told when a folder starts and stops being erased in place,
	// so the VOD Archive doesn't list it half-erased. Optional.
	Suppress func(dir string, on bool)

	// mu is held from the last re-check to the rename, and by mark writes, so
	// a VOD protected a moment before its deletion is skipped.
	mu sync.Mutex
}

// WithMarkLock runs fn while no deletion is between its re-check and its
// rename.
func (d *Deleter) WithMarkLock(fn func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return fn()
}

// Request is one deletion.
type Request struct {
	RunID   int64
	Cause   Reason
	Summary string
	Source  string
	VOD     Candidate
	// Recheck runs under the mark lock just before the rename. An error
	// refuses the deletion.
	Recheck func() error
	// KeepMarks leaves the VOD's own marks in place, for a VOD whose key is
	// shared by a copy that stays.
	KeepMarks bool
}

func (d *Deleter) logger() *slog.Logger {
	if d.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return d.Log
}

// Delete removes one VOD folder. A refused re-check returns an error wrapping
// ErrRefused; for a cleanup it is still journaled, as skipped.
func (d *Deleter) Delete(ctx context.Context, req Request) (Deletion, error) {
	v := req.VOD
	dir := filepath.Clean(v.Dir)
	root := filepath.Clean(v.Root)
	row := Deletion{
		RunID: req.RunID, Cause: req.Cause, Summary: req.Summary, Source: req.Source,
		Key: v.Key, Dir: dir, Root: root, Platform: v.Platform, Username: v.Username,
		DisplayName: v.DisplayName, Title: v.Title, Start: v.Recorded(), DurationSec: v.DurationSec,
		Bytes: v.Bytes,
	}
	if n, err := FolderBytes(dir); err == nil {
		row.Bytes = n
	}
	if dir == root || !within(dir, root) {
		return row, fmt.Errorf("%w: %s is not inside %s", ErrRefused, dir, root)
	}

	d.mu.Lock()
	if req.Recheck != nil {
		if err := req.Recheck(); err != nil {
			d.mu.Unlock()
			if req.RunID != 0 {
				row.State, row.Error = StateSkipped, err.Error()
				_ = d.Store.InsertDeletion(ctx, &row)
			}
			return row, fmt.Errorf("%w: %v", ErrRefused, err)
		}
	}
	trash := filepath.Join(root, TrashDirName)
	if err := os.MkdirAll(trash, 0o755); err != nil {
		d.mu.Unlock()
		return d.fail(ctx, row, err)
	}
	row.State = StateTrashing
	row.TrashPath = filepath.Join(trash, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(dir)))
	if err := d.Store.InsertDeletion(ctx, &row); err != nil {
		d.mu.Unlock()
		return row, fmt.Errorf("journal deletion: %w", err)
	}
	renameErr := os.Rename(dir, row.TrashPath)
	switch {
	case renameErr == nil:
		syncDir(trash)
		row.State = StateTrashed
	case errors.Is(renameErr, syscall.EXDEV):
		// No atomic rename across a mount point: erase in place, hidden from
		// the listing until it is done.
		row.State, row.TrashPath = StateErasing, dir
		if d.Suppress != nil {
			d.Suppress(dir, true)
		}
	default:
		d.mu.Unlock()
		_ = os.Remove(trash) // only if empty
		return d.fail(ctx, row, renameErr)
	}
	if err := d.Store.UpdateDeletion(ctx, &row); err != nil {
		d.logger().Warn("Failed to journal a committed deletion", "dir", dir, "error", err)
	}
	d.mu.Unlock()

	if !req.KeepMarks && v.Key != "" {
		if err := d.Store.Forget(ctx, v.Key); err != nil {
			d.logger().Warn("Failed to drop a deleted VOD's marks", "dir", dir, "error", err)
		}
	}
	d.erase(ctx, &row)
	return row, nil
}

func (d *Deleter) fail(ctx context.Context, row Deletion, err error) (Deletion, error) {
	row.State, row.Error = StateFailed, err.Error()
	if row.ID != 0 {
		_ = d.Store.UpdateDeletion(ctx, &row)
	} else {
		_ = d.Store.InsertDeletion(ctx, &row)
	}
	return row, err
}

// erase removes a committed deletion's files and prunes the folders it
// emptied. A failure leaves the row for recovery to retry.
func (d *Deleter) erase(ctx context.Context, row *Deletion) {
	if err := os.RemoveAll(row.TrashPath); err != nil {
		d.logger().Warn("Deleted a VOD but could not erase its files; they will be retried on the next start",
			"dir", row.Dir, "pending", row.TrashPath, "error", err)
		return
	}
	if row.State == StateErasing && d.Suppress != nil {
		d.Suppress(row.Dir, false)
	}
	row.State = StateDeleted
	if err := d.Store.UpdateDeletion(ctx, row); err != nil {
		d.logger().Warn("Failed to journal a finished deletion", "dir", row.Dir, "error", err)
	}
	for parent := filepath.Dir(row.Dir); len(parent) > len(row.Root) && within(parent, row.Root); parent = filepath.Dir(parent) {
		if err := os.Remove(parent); err != nil {
			break
		}
	}
	_ = os.Remove(filepath.Join(row.Root, TrashDirName))
}

// Recover settles what a crash left mid-way, before the VOD Archive is
// scanned. It decides every row now and returns the erases still to do, which
// FinishErases runs in the background. Folders being erased in place are
// suppressed until then.
func (d *Deleter) Recover(ctx context.Context) ([]Deletion, error) {
	rows, err := d.Store.Unsettled(ctx)
	if err != nil {
		return nil, err
	}
	var erase []Deletion
	for _, row := range rows {
		switch row.State {
		case StatePlanned:
			row.State = StateAbandoned
		case StateTrashing:
			switch {
			case exists(row.TrashPath):
				row.State = StateTrashed
				erase = append(erase, row)
			case exists(row.Dir):
				row.State = StateReverted
			default:
				row.State = StateDeleted
			}
		case StateTrashed:
			erase = append(erase, row)
		case StateErasing:
			if d.Suppress != nil {
				d.Suppress(row.Dir, true)
			}
			erase = append(erase, row)
		}
		if err := d.Store.UpdateDeletion(ctx, &row); err != nil {
			return nil, err
		}
	}
	runs, err := d.Store.RunsInState(ctx, RunRunning)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if err := d.Store.RunCounts(ctx, &r); err != nil {
			return nil, err
		}
		r.State = RunInterrupted
		r.Note = "Cleanup was interrupted when the recorder stopped. VODs already moved to the trash were deleted at the next start; the rest were not."
		if err := d.Store.FinishRun(ctx, &r); err != nil {
			return nil, err
		}
	}
	if len(rows) > 0 || len(runs) > 0 {
		d.logger().Info("Settled interrupted deletions", "rows", len(rows), "runs", len(runs), "to_erase", len(erase))
	}
	return erase, nil
}

// FinishErases erases what Recover found committed but not yet erased.
func (d *Deleter) FinishErases(ctx context.Context, rows []Deletion) {
	for i := range rows {
		if ctx.Err() != nil {
			return
		}
		d.erase(ctx, &rows[i])
	}
}

// FolderBytes totals the sizes of every file under dir.
func FolderBytes(dir string) (int64, error) {
	var n int64
	err := filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			if info, err := e.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n, err
}

// within reports whether path lies strictly inside root.
func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func exists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Lstat(path)
	return err == nil
}

func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}
