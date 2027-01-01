package processing

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/vodindex"
)

// Work queued under "luna." belongs to the folder Windows lists as "luna".
func TestAlignQueuedDirs(t *testing.T) {
	ctx := context.Background()
	root, dest := t.TempDir(), t.TempDir()
	stored := filepath.Join(root, "tiktok", "luna.", "S1")
	onDisk := filepath.Join(root, "tiktok", "luna", "S1")
	other := filepath.Join(root, "tiktok", "bob", "S2")

	queue := func(t *testing.T) *Service {
		s := newTestService(t)
		insertPendingMoveFor(t, s, "tiktok", "luna.", "S1", stored, dest)
		insertPendingMoveFor(t, s, "tiktok", "bob", "S2", other, dest)
		if err := s.enqueueJob(ctx, recording.Job{Kind: recording.JobFinalize, Output: recording.Output{
			BaseOutDir: stored, Platform: "tiktok", Username: "luna.", SessionID: "S1",
			SessionState: recording.SessionFinished,
		}}); err != nil {
			t.Fatalf("enqueueJob: %v", err)
		}
		if err := s.persistArchiveDir(ctx, 1, dest, filepath.Join("tiktok", "luna.", "S1")); err != nil {
			t.Fatalf("persistArchiveDir: %v", err)
		}
		return s
	}

	t.Run("windows", func(t *testing.T) {
		s := queue(t)
		if s.SessionBusy(ctx, onDisk) {
			t.Fatal("the folder on disk is busy before the queue is aligned")
		}
		for range 2 { // every start runs it again
			if err := s.AlignQueuedDirs(ctx, "windows", root); err != nil {
				t.Fatalf("AlignQueuedDirs: %v", err)
			}
		}
		if !s.SessionBusy(ctx, onDisk) {
			t.Error("the folder on disk is not busy")
		}
		if !s.SessionBusy(ctx, other) {
			t.Error("another streamer's folder is no longer busy")
		}
		job, err := s.getNextPendingJob(ctx)
		if err != nil || job == nil {
			t.Fatalf("getNextPendingJob = %v, %v", job, err)
		}
		if want := filepath.Join("tiktok", "luna", "S1"); job.vod.BaseOutDir != onDisk || job.moveRel != want {
			t.Errorf("job runs in %q and moves to %q, want %q and %q", job.vod.BaseOutDir, job.moveRel, onDisk, want)
		}
		if job.vod.Username != "luna." {
			t.Errorf("username = %q, want it untouched", job.vod.Username)
		}
		if _, err := s.db.Exec(`DELETE FROM postprocess_jobs`); err != nil {
			t.Fatal(err)
		}
		for _, w := range s.ActiveVODWork(ctx) {
			if w.State != vodindex.StateMoving {
				t.Errorf("state = %q, want moving", w.State)
			}
			if w.SessionID == "S1" && w.RelDir != filepath.Join("tiktok", "luna", "S1") {
				t.Errorf("move goes to %q", w.RelDir)
			}
		}
	})

	t.Run("elsewhere", func(t *testing.T) {
		s := queue(t)
		if err := s.AlignQueuedDirs(ctx, "linux", root); err != nil {
			t.Fatalf("AlignQueuedDirs: %v", err)
		}
		if !s.SessionBusy(ctx, stored) || s.SessionBusy(ctx, onDisk) {
			t.Error("the queue was rewritten on a system that keeps the name")
		}
	})
}
