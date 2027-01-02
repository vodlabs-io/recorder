package download

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

const columns = `SELECT id, vod, platform, username, display_name, title, category, started_at, ended_at,
	duration, size, have, position, status, stage, reason, error, warning, resume_at, dir, created_at, completed_at`

func scanDownload(row interface{ Scan(...any) error }) (Download, error) {
	var d Download
	var started, ended, resume, created, completed int64
	err := row.Scan(&d.ID, &d.VOD, &d.Platform, &d.Username, &d.DisplayName, &d.Title, &d.Category,
		&started, &ended, &d.Duration, &d.Size, &d.Have, &d.Position, &d.Status, &d.Stage, &d.Reason,
		&d.Error, &d.Warning, &resume, &d.Dir, &created, &completed)
	d.StartedAt, d.EndedAt, d.ResumeAt = fromUnix(started), fromUnix(ended), fromUnix(resume)
	d.CreatedAt, d.CompletedAt = fromUnix(created), fromUnix(completed)
	return d, err
}

func fromUnix(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// Enqueue adds a Shared VOD to the end of the queue. It asks the backend for
// the VOD first, so a link that can't be downloaded is refused at once.
func (s *Service) Enqueue(ctx context.Context, link string) (Download, error) {
	id, err := ParseLink(link)
	if err != nil {
		return Download{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var active int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM downloads WHERE vod = ? AND status NOT IN `+terminalStatuses,
		id).Scan(&active); err != nil {
		return Download{}, err
	}
	if active > 0 {
		return Download{}, fmt.Errorf("%w: this VOD is already in the Download queue", ErrConflict)
	}
	v, err := s.fetchVOD(ctx, id)
	if err != nil {
		return Download{}, enqueueError(err)
	}
	if !v.Fetchable {
		return Download{}, fmt.Errorf("%w: this VOD is no longer shared", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Download{}, err
	}
	defer tx.Rollback()
	var size int64
	for _, f := range v.Files {
		size += f.Size
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO downloads (vod, platform, username, display_name, title, category,
		access, started_at, ended_at, duration, size, position, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM downloads), 'queued', ?)`,
		v.ID, v.Platform, v.Username, v.DisplayName, v.Title, v.Category, v.Access, unix(v.StartedAt),
		unix(v.EndedAt), v.Duration, size, s.now().Unix())
	if err != nil {
		return Download{}, err
	}
	rowID, _ := res.LastInsertId()
	for i, f := range v.Files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO download_files (download_id, ord, name, sha256, size, piece_size,
			started_at, ended_at, duration) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			rowID, i, f.Name, f.SHA256, f.Size, f.PieceSize, unix(f.StartedAt), unix(f.EndedAt), f.Duration); err != nil {
			return Download{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Download{}, err
	}
	s.publish(ctx)
	s.signal()
	return s.Get(ctx, rowID)
}

// enqueueError words the backend's refusals for the person adding a link.
func enqueueError(err error) error {
	if errors.Is(err, ErrInvalid) {
		return err
	}
	status, code := apiCode(err)
	switch {
	case refusal(code) != "":
		return fmt.Errorf("%w: %s", ErrRefused, refusal(code))
	case status == 404:
		return fmt.Errorf("%w: no Shared VOD has that link", ErrInvalid)
	case status == 410:
		return fmt.Errorf("%w: this VOD is no longer shared", ErrInvalid)
	}
	return err
}

// Get returns one Download.
func (s *Service) Get(ctx context.Context, id int64) (Download, error) {
	d, err := scanDownload(s.db.QueryRowContext(ctx, columns+` FROM downloads WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Download{}, ErrNotFound
	}
	return d, err
}

// List returns the queue: running and waiting Downloads in queue order, then
// the finished ones, newest first.
func (s *Service) List(ctx context.Context) (Queue, error) {
	// The pool has one connection: read the meta before the rows are open.
	paused := s.paused(ctx)
	rate := s.rate(ctx)
	rows, err := s.db.QueryContext(ctx, columns+` FROM downloads
		ORDER BY CASE WHEN status IN `+terminalStatuses+` THEN 1 ELSE 0 END,
		CASE WHEN status IN `+terminalStatuses+` THEN -completed_at ELSE position END, id`)
	if err != nil {
		return Queue{}, err
	}
	defer rows.Close()
	q := Queue{Downloads: []Download{}, Paused: paused, Rate: rate}
	for rows.Next() {
		d, err := scanDownload(rows)
		if err != nil {
			return Queue{}, err
		}
		q.Downloads = append(q.Downloads, d)
	}
	if err := rows.Err(); err != nil {
		return Queue{}, err
	}
	s.mu.Lock()
	if s.allowance != nil {
		a := *s.allowance
		if !a.ResetsAt.IsZero() && !s.now().Before(a.ResetsAt) {
			// A new day: what's left is the whole Allowance again, and the
			// backend hasn't said yet when this one resets.
			a.RemainingBytes = a.AllowanceBytes
			a.ResetsAt = time.Time{}
		}
		q.Allowance = &a
	}
	for i, d := range q.Downloads {
		if r := s.running[d.ID]; r != nil {
			r.mu.Lock()
			if r.progress.Stage == "download" {
				q.Downloads[i].Have = r.progress.Have
			}
			r.mu.Unlock()
		}
	}
	s.mu.Unlock()
	return q, nil
}

// Pause stops one Download until it is resumed.
func (s *Service) Pause(ctx context.Context, id int64) error {
	d, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	switch d.Status {
	case StatusDone, StatusFailed, StatusCancelled:
		return fmt.Errorf("%w: the download has finished", ErrConflict)
	case StatusVerifying:
		return fmt.Errorf("%w: the download is being checked and imported", ErrConflict)
	}
	if s.stopRunning(id, "pause") {
		return nil
	}
	return s.setState(ctx, id, StatusPaused, PausedUser, "", time.Time{})
}

// Resume puts a paused Download back in the queue at its place.
func (s *Service) Resume(ctx context.Context, id int64) error {
	d, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if d.Status != StatusPaused && d.Status != StatusWaiting {
		return fmt.Errorf("%w: the download isn't paused", ErrConflict)
	}
	return s.setState(ctx, id, StatusQueued, "", "", time.Time{})
}

// SetPaused pauses or resumes the whole queue. Pausing stops the running
// Downloads too; they carry on from their pieces once it is resumed.
func (s *Service) SetPaused(ctx context.Context, paused bool) error {
	v := "0"
	if paused {
		v = "1"
	}
	if err := s.setMeta(ctx, "paused", v); err != nil {
		return err
	}
	if paused {
		s.mu.Lock()
		for _, r := range s.running {
			if r.stop == "" {
				r.stop = "queue"
				r.cancel()
			}
		}
		s.mu.Unlock()
	}
	s.publish(ctx)
	s.signal()
	return nil
}

// SetRate sets the download speed limit in bytes a second; 0 is no limit.
func (s *Service) SetRate(ctx context.Context, bytesPerSecond int64) error {
	if bytesPerSecond < 0 {
		return fmt.Errorf("%w: the speed limit can't be negative", ErrInvalid)
	}
	if err := s.setMeta(ctx, "rate", strconv.FormatInt(bytesPerSecond, 10)); err != nil {
		return err
	}
	s.limit.SetRate(bytesPerSecond)
	s.publish(ctx)
	return nil
}

// Cancel stops a Download for good and deletes what it fetched.
func (s *Service) Cancel(ctx context.Context, id int64) error {
	d, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	switch d.Status {
	case StatusDone, StatusFailed, StatusCancelled:
		return fmt.Errorf("%w: the download has finished", ErrConflict)
	}
	if s.stopRunning(id, "cancel") {
		return nil
	}
	s.discard(ctx, id)
	return s.finish(ctx, id, outcome{status: StatusCancelled})
}

// Retry puts a failed or cancelled Download back at the end of the queue.
func (s *Service) Retry(ctx context.Context, id int64) error {
	d, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if d.Status != StatusFailed && d.Status != StatusCancelled {
		return fmt.Errorf("%w: only a failed or cancelled download can be tried again", ErrConflict)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET status='queued', stage='', reason='', error='',
		warning='', resume_at=0, verify_failures=0, completed_at=0,
		position=(SELECT COALESCE(MAX(position), 0) + 1 FROM downloads) WHERE id = ?`, id); err != nil {
		return err
	}
	s.publish(ctx)
	s.signal()
	return nil
}

// Remove deletes a Download that isn't running from the queue, with what it
// fetched. A finished Download's VOD stays in the Archive.
func (s *Service) Remove(ctx context.Context, id int64) error {
	d, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if s.isRunning(id) {
		return fmt.Errorf("%w: cancel the download first", ErrConflict)
	}
	if d.Status != StatusDone {
		s.discard(ctx, id)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM downloads WHERE id = ?`, id); err != nil {
		return err
	}
	s.prune(ctx)
	s.publish(ctx)
	return nil
}

// Reorder moves a waiting Download "up", "down" or to the "top".
func (s *Service) Reorder(ctx context.Context, id int64, direction string) error {
	d, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	switch d.Status {
	case StatusDone, StatusFailed, StatusCancelled:
		return fmt.Errorf("%w: the download has finished", ErrConflict)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	switch direction {
	case "top":
		if _, err := tx.ExecContext(ctx, `UPDATE downloads SET position =
			(SELECT COALESCE(MIN(position), 0) - 1 FROM downloads) WHERE id = ?`, id); err != nil {
			return err
		}
	case "up", "down":
		q := `SELECT id, position FROM downloads WHERE status NOT IN ` + terminalStatuses +
			` AND position < ? ORDER BY position DESC LIMIT 1`
		if direction == "down" {
			q = `SELECT id, position FROM downloads WHERE status NOT IN ` + terminalStatuses +
				` AND position > ? ORDER BY position ASC LIMIT 1`
		}
		var other int64
		var pos int
		err := tx.QueryRowContext(ctx, q, d.Position).Scan(&other, &pos)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // already at that end
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE downloads SET position = ? WHERE id = ?`, pos, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE downloads SET position = ? WHERE id = ?`, d.Position, other); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: direction is up, down or top", ErrInvalid)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx)
	s.signal()
	return nil
}

// claim takes the first Download that is due, in queue order.
func (s *Service) claim(ctx context.Context) (*Download, error) {
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	if s.paused(ctx) {
		return nil, nil
	}
	now := s.now().Unix()
	d, err := scanDownload(s.db.QueryRowContext(ctx, columns+` FROM downloads
		WHERE status = 'queued' OR (status IN ('waiting', 'paused') AND reason != 'user' AND resume_at <= ?)
		ORDER BY position, id LIMIT 1`, now))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET status='downloading', stage='', error='',
		resume_at=0 WHERE id = ?`, d.ID); err != nil {
		return nil, err
	}
	d.Status = StatusDownloading
	r := &run{progress: Progress{ID: d.ID, Stage: "download", Have: d.Have, Size: d.Size}}
	r.ctx, r.cancel = context.WithCancel(ctx)
	s.mu.Lock()
	s.running[d.ID] = r
	s.mu.Unlock()
	s.publish(ctx)
	return &d, nil
}

// nextDue is when the soonest waiting or paused Download tries again.
func (s *Service) nextDue(ctx context.Context) (time.Time, bool) {
	var at sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MIN(resume_at) FROM downloads
		WHERE status IN ('waiting', 'paused') AND reason != 'user' AND resume_at > 0`).Scan(&at)
	if err != nil || !at.Valid {
		return time.Time{}, false
	}
	return time.Unix(at.Int64, 0), true
}

func (s *Service) isRunning(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[id] != nil
}

// stopRunning stops a running Download for why; false when it isn't running.
func (s *Service) stopRunning(id int64, why string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.running[id]
	if r == nil {
		return false
	}
	r.stop = why
	r.cancel()
	return true
}

// setState moves a Download that isn't running to status.
func (s *Service) setState(ctx context.Context, id int64, status, reason, msg string, resume time.Time) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET status=?, stage='', reason=?, error=?, resume_at=?
		WHERE id = ?`, status, reason, msg, unix(resume), id); err != nil {
		return err
	}
	s.publish(ctx)
	s.signal()
	return nil
}

// outcome is how a run ended.
type outcome struct {
	status   string
	reason   string
	err      string
	warning  string
	resumeAt time.Time
	dir      string
}

// finish records how a Download's run ended.
func (s *Service) finish(ctx context.Context, id int64, o outcome) error {
	completed := int64(0)
	switch o.status {
	case StatusDone, StatusFailed, StatusCancelled:
		completed = s.now().Unix()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET status=?, stage='', reason=?, error=?, warning=?,
		resume_at=?, dir=CASE WHEN ? != '' THEN ? ELSE dir END, completed_at=? WHERE id = ?`,
		o.status, o.reason, o.err, o.warning, unix(o.resumeAt), o.dir, o.dir, completed, id)
	if completed > 0 {
		s.prune(ctx)
	}
	s.publish(ctx)
	s.signal()
	return err
}

// discard deletes what a Download fetched and forgets its pieces.
func (s *Service) discard(ctx context.Context, id int64) {
	var staging string
	_ = s.db.QueryRowContext(ctx, `SELECT staging FROM downloads WHERE id = ?`, id).Scan(&staging)
	if staging != "" {
		if err := os.RemoveAll(staging); err != nil {
			s.log.Warn("Failed to delete a download's files", "path", staging, "error", err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET staging='', have=0 WHERE id = ?`, id); err != nil {
		s.log.Warn("Failed to reset a download", "id", id, "error", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE download_files SET have=NULL, verified=0 WHERE download_id = ?`, id); err != nil {
		s.log.Warn("Failed to reset a download's pieces", "id", id, "error", err)
	}
}

func (s *Service) meta(ctx context.Context, key string) (string, bool) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM download_meta WHERE key = ?`, key).Scan(&v)
	return v, err == nil
}

func (s *Service) setMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO download_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Service) paused(ctx context.Context) bool {
	v, _ := s.meta(ctx, "paused")
	return v == "1"
}

// rate is the configured speed limit; 0 is none.
func (s *Service) rate(ctx context.Context) int64 {
	v, _ := s.meta(ctx, "rate")
	n, _ := strconv.ParseInt(v, 10, 64)
	return max(n, 0)
}
