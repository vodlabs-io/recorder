package processing

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

// jobRetryDelay is how long the worker waits before it goes back to a queue it
// could not read or write.
var jobRetryDelay = time.Minute

// runWorker processes jobs from the queue until processCtx ends or no more can
// arrive. A queue that cannot be read or written, as on a full disk, is tried
// again after jobRetryDelay.
func (s *Service) runWorker(processCtx context.Context) {
	s.logger.Info("Started worker")
	defer s.logger.Info("Stopped worker")

	var retry <-chan time.Time
	for {
		// ok stays true for a space-recovery wake or a retry: only jobAvailable
		// closing means there will be no more work.
		ok := true
		select {
		case <-processCtx.Done():
			return
		case _, ok = <-s.jobAvailable:
		case <-s.spaceAvailable:
		case <-retry:
		}
		if processCtx.Err() != nil {
			return
		}
		var err error
		if retry != nil {
			// The job whose outcome could not be written is still marked as
			// running, and a finalize job run ahead of it would not see it fail.
			err = requeueStarted(processCtx, s.db)
		}
		if err == nil {
			err = s.processAllJobs(processCtx)
		}
		retry = nil
		if err != nil {
			// A job cut short by shutdown is back to pending, not failed.
			if processCtx.Err() != nil {
				return
			}
			s.logger.With().Log(processCtx, failureLevel(err), "processAllJobs failed",
				"error", err, "retry_in", jobRetryDelay)
			retry = time.After(jobRetryDelay)
		}
		if !ok {
			return
		}
	}
}

func (s *Service) processAllJobs(ctx context.Context) error {
	for {
		job, err := s.getNextPendingJob(ctx)
		if err != nil {
			return fmt.Errorf("failed to get next pending job: %w", err)
		}
		// No pending jobs
		if job == nil {
			break
		}
		jobLogger := s.logger.With("job_id", job.id, "session_id", job.vod.SessionID)
		jobLogger.Info("Found pending job")

		// Defer rather than run a job the disk cannot hold the output of. The
		// row stays pending and resumes on the next signal — including the one
		// the daemon sends when free space recovers.
		if !s.hasScratchSpace(ctx, filepath.Dir(job.vod.BaseOutDir)) {
			jobLogger.Warn("Deferring processing: not enough free space")
			return nil
		}

		// Resolve and snapshot the archive folder on a group/finalize job's first
		// attempt. It is persisted so retries reuse it: the one-shot KV overrides
		// it derives from are purged once the Recording finishes processing.
		if job.stage != jobStageConvert && !job.moveResolved && s.resolveMove != nil {
			dest, relDir := s.resolveMove(ctx, job.strKey(), job.vod.BaseOutDir)
			if err := s.persistArchiveDir(ctx, job.id, dest, relDir); err != nil {
				jobLogger.Error("Failed to persist archive folder", "error", err)
			}
			job.archiveDir = dest
			job.moveRel = relDir
			job.moveResolved = true
		}

		if err := job.process(ctx, jobLogger, s); err != nil {
			return fmt.Errorf("failed to process job: %w", err)
		}
	}
	return nil
}

func (s *Service) queuePendingJobs(ctx context.Context) {
	defer close(s.queueDone)
	defer close(s.jobAvailable)

	// Tell worker to process any jobs that were pending at startup
	select {
	case s.jobAvailable <- struct{}{}:
	case <-ctx.Done():
	}

	for vod := range s.PendingRecordings {
		// Written even once processing is cancelled, so the next start runs
		// it: a part's convert job lost here leaves its group without it.
		if err := s.enqueueJob(context.WithoutCancel(ctx), vod); err != nil {
			s.logger.Error("Failed to enqueue job", "error", err)
		}
		select {
		case s.jobAvailable <- struct{}{}:
		default:
		}
	}
}
