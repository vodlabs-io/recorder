package processing

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

// A queue whose disk is full holds its jobs until it can be written again: the
// worker carries on, and a session is reported processed once, with its result.
func TestWorkerOutlivesAFullQueueDisk(t *testing.T) {
	defer func(d time.Duration) { jobRetryDelay = d }(jobRetryDelay)
	jobRetryDelay = 50 * time.Millisecond

	cfg := vlconfig.ProcessingConfig{
		Logger: vlconfig.LoggerConfig{Mode: "off", Level: "error"},
		DBPath: filepath.Join(t.TempDir(), "processing.db"),
	}
	processed := make(chan recording.ProcessState, 10)
	s, err := Init(context.Background(), cfg, vlstate.NewStore(nil),
		func(_ context.Context, o recording.Output) { processed <- o.ProcessState }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	exec := func(stmt string) error {
		t.Helper()
		_, err := s.db.ExecContext(t.Context(), stmt)
		return err
	}
	// No streamer, so nothing is written to the store this service lacks.
	out := recording.Output{SessionID: "sess", BaseOutDir: t.TempDir(), WriterName: "flvwriter"}
	out.Stats.TotalBytes = recording.MinPartBytes
	if err := s.enqueueJob(t.Context(), recording.Job{Output: out, Kind: recording.JobFinalize}); err != nil {
		t.Fatal(err)
	}
	// A started job left behind, as when its outcome could not be written.
	group := recording.Job{Output: out, Kind: recording.JobGroup, GroupInputs: []string{"pt1_best"}, GroupOutput: "vod.mp4"}
	if err := s.enqueueJob(t.Context(), group); err != nil {
		t.Fatal(err)
	}
	if err := exec(`UPDATE postprocess_jobs SET status = 'processing', created_at = 0 WHERE job_stage = 'group'`); err != nil {
		t.Fatal(err)
	}
	// SQLite gives a database at its page limit the error of a full disk.
	if err := exec(`CREATE TRIGGER fill BEFORE UPDATE ON postprocess_jobs BEGIN INSERT INTO filler VALUES (randomblob(1000000)); END`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`CREATE TABLE filler (b BLOB)`); err != nil {
		t.Fatal(err)
	}
	if err := exec(`PRAGMA max_page_count = 1`); err != nil { // no lower than it is now
		t.Fatal(err)
	}
	full := exec(`UPDATE postprocess_jobs SET status = status`)
	if !queueNoSpace(full) || failureLevel(full) != slog.LevelWarn {
		t.Fatalf("update on a full disk: %v, want it read as one", full)
	}

	s.Start()
	select {
	case state := <-processed:
		t.Fatalf("reported processed (%q) while the queue could not be written", state)
	case <-s.WorkerDone:
		t.Fatal("the worker stopped")
	case <-time.After(500 * time.Millisecond):
	}

	if err := exec(`DROP TRIGGER fill`); err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-processed:
		// The group ran first, and failed for want of inputs.
		if state != recording.ProcessFailed {
			t.Errorf("the session finished %q, want %q", state, recording.ProcessFailed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not run once the queue could be written")
	}
}
