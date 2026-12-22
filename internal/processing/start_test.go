package processing

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

// Jobs wait for Start, so the callbacks they call can rely on what the caller
// set up after Init.
func TestInitRunsNoJobUntilStart(t *testing.T) {
	cfg := vlconfig.ProcessingConfig{
		Logger: vlconfig.LoggerConfig{Mode: "off", Level: "error"},
		DBPath: filepath.Join(t.TempDir(), "processing.db"),
	}
	processed := make(chan struct{}, 1)
	s, err := Init(context.Background(), cfg, vlstate.NewStore(nil),
		func(context.Context, recording.Output) { processed <- struct{}{} }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	out := recording.Output{SessionID: "sess", Platform: "tiktok", Username: "alice", BaseOutDir: t.TempDir()}
	s.PendingRecordings <- recording.Job{Output: out, Kind: recording.JobFinalize}
	select {
	case <-processed:
		t.Fatal("a job ran before Start")
	case <-time.After(300 * time.Millisecond):
	}

	s.Start()
	select {
	case <-processed:
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not run after Start")
	}
}

// A service that never started closes without waiting for workers.
func TestCloseWithoutStart(t *testing.T) {
	cfg := vlconfig.ProcessingConfig{
		Logger: vlconfig.LoggerConfig{Mode: "off", Level: "error"},
		DBPath: filepath.Join(t.TempDir(), "processing.db"),
	}
	s, err := Init(context.Background(), cfg, vlstate.NewStore(nil), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close hung on workers that never started")
	}
}

// A recording sent after processing is cancelled, as when the daemon stops on
// a signal while sessions wrap up, is still queued for the next start.
func TestQueueKeepsRecordingsSentAfterCancel(t *testing.T) {
	cfg := vlconfig.ProcessingConfig{
		Logger: vlconfig.LoggerConfig{Mode: "off", Level: "error"},
		DBPath: filepath.Join(t.TempDir(), "processing.db"),
	}
	s, err := Init(context.Background(), cfg, vlstate.NewStore(nil), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Start()
	s.CancelProcessing()
	<-s.WorkerDone

	out := recording.Output{SessionID: "sess", Platform: "tiktok", Username: "alice", BaseOutDir: t.TempDir(), WriterName: "flvwriter"}
	out.CurrentPart.Path = filepath.Join(out.BaseOutDir, "pt1_best.ts")
	s.PendingRecordings <- recording.Job{Output: out, Kind: recording.JobPart}
	s.FinishQueue()
	select {
	case <-s.queueDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the queue did not finish")
	}

	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM postprocess_jobs WHERE status = 'pending' AND input_path = ?`,
		out.CurrentPart.Path).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("%d pending rows for the part, want 1", n)
	}
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close hung")
	}
}
