package session

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/stream"
	"github.com/vodlabs-io/recorder/internal/streamer"
)

// TestSplitKeepsTheConnection checks that splitting a recording neither reopens
// the stream nor leaves a part behind: the stream's URL is refused after the
// first connection, and every split closes the file it was asked for, the
// session's first one included.
func TestSplitKeepsTheConnection(t *testing.T) {
	var opened atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if opened.Add(1) > 1 {
			http.Error(rw, "expired", http.StatusForbidden)
			return
		}
		_, _ = rw.Write([]byte("FLV\x01\x01\x00\x00\x00\x09\x00\x00\x00\x00"))
		_, _ = rw.Write(flvVideoTag(0, append([]byte{0x17, 0, 0, 0, 0}, avcConfig...)))
		for ts := uint32(0); req.Context().Err() == nil; ts += 50 {
			frame := append([]byte{0x27, 1, 0, 0, 0}, make([]byte, 32<<10)...)
			if ts%500 == 0 {
				frame[0] = 0x17
			}
			if _, err := rw.Write(flvVideoTag(ts, frame)); err != nil {
				return
			}
			rw.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)

	r, jobs := resumeRegistry(t)
	r.flvHTTPClient = srv.Client()
	r.lagReportCh = make(chan streamer.StreamerKey, 8)
	r.streamReqCh = make(chan streamer.StreamerRef, 8)
	w := r.newSessionWorker(r.sessionCfg())
	w.splitDuration = time.Second
	state := streamer.StreamerState{
		StreamerRef: streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: "bilibili", Username: "1"}},
		Status:      streamer.StatusLive,
		Streams:     stream.List{{URL: srv.URL + "/live.flv", QualityID: "source"}},
	}
	if err := w.initSession(state); err != nil {
		t.Fatal(err)
	}
	w.str.Store(&state)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = w.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	timeout := time.After(20 * time.Second)
	for groups := 0; groups < 3; {
		select {
		case job := <-jobs:
			if job.Kind != recording.JobGroup {
				continue
			}
			groups++
			if len(job.GroupInputs) != 1 {
				t.Errorf("%s joins %v, want one part", job.GroupOutput, job.GroupInputs)
			}
		case <-timeout:
			t.Fatalf("only %d files closed; the stream was opened %d times", groups, opened.Load())
		}
	}
	if n := opened.Load(); n != 1 {
		t.Errorf("the stream was opened %d times, want once", n)
	}
}
