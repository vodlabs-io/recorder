package download

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/vodlabs-io/recorder/internal/cloud"
	"github.com/vodlabs-io/recorder/internal/sharing"
)

// Notices from VodLabs for waiting Downloads.
//
// While a Download waits for a Sharer or for the download cache, the queue
// serves noticeSubject over the cloud connection. When a piece of a file it
// waits for is cached, or a Recorder sharing the file comes online, VodLabs
// sends {"files":[<file sha256>...]}, and the Downloads waiting for those
// files are due at once instead of at their next retry. Nothing is
// answered, and a missed notice only means that retry.

const (
	noticeSubject = "download.ready"
	// noticeCheckEvery is how often the queue looks again at whether
	// anything waits, besides when the queue changes.
	noticeCheckEvery = 15 * time.Second
	// maxNoticeFiles bounds the files one notice may name.
	maxNoticeFiles = 64
)

// Server serves a subject over the cloud connection, keeping it open while
// served (cloud.Client).
type Server interface {
	Serve(subject string, handle func(cloud.Inbound), ready func(conn uint64)) (stop func())
}

type notice struct {
	Files []string `json:"files"`
}

// runNotices serves noticeSubject while any Download waits for a Sharer or
// the cache, until ctx ends.
func (s *Service) runNotices(ctx context.Context) {
	srv, ok := s.opts.Cloud.(Server)
	if !ok {
		return
	}
	var stop func()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	for {
		woken := s.woken()
		wanted := s.waitingForPieces(ctx)
		switch {
		case wanted && stop == nil:
			stop = srv.Serve(noticeSubject, func(in cloud.Inbound) { s.onNotice(ctx, in.Data) }, func(uint64) {})
		case !wanted && stop != nil:
			stop()
			stop = nil
		}
		t := time.NewTimer(noticeCheckEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-woken:
		case <-t.C:
		}
		t.Stop()
	}
}

// waitingForPieces says whether a Download waits for a Sharer or the cache.
func (s *Service) waitingForPieces(ctx context.Context) bool {
	if s.paused(ctx) {
		return false
	}
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM downloads
		WHERE status = 'waiting' AND reason IN (?, ?)`, WaitingSharer, WaitingCache).Scan(&n)
	return err == nil && n > 0
}

// onNotice makes the Downloads waiting for the named files due now.
func (s *Service) onNotice(ctx context.Context, data []byte) {
	var n notice
	if json.Unmarshal(data, &n) != nil || len(n.Files) == 0 {
		return
	}
	var files []any
	for _, f := range n.Files[:min(len(n.Files), maxNoticeFiles)] {
		if sharing.ValidHash(f) {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return
	}
	args := append([]any{WaitingSharer, WaitingCache}, files...)
	res, err := s.db.ExecContext(ctx, `UPDATE downloads SET resume_at = 1
		WHERE status = 'waiting' AND reason IN (?, ?) AND id IN (
			SELECT download_id FROM download_files WHERE sha256 IN (?`+strings.Repeat(",?", len(files)-1)+`))`, args...)
	if err != nil {
		s.log.Warn("Failed to wake Downloads for a notice", "error", err)
		return
	}
	if k, _ := res.RowsAffected(); k > 0 {
		s.log.Debug("Pieces moved for waiting Downloads", "downloads", k)
		s.signal()
	}
}
