package session

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/stream"
	"github.com/vodlabs-io/recorder/internal/streamer"
)

// ladderWorker is a session over a TikTok-like ladder whose best variant turns
// out to be AV1.
func ladderWorker(variant string) *worker {
	w := &worker{logger: slog.New(slog.DiscardHandler)}
	w.config.Variant = variant
	w.str.Store(&streamer.StreamerState{Status: streamer.StatusLive, Streams: stream.List{
		{URL: "https://cdn.example/hd.flv", QualityID: "hd", ResWidth: 720, ResHeight: 1280},
		{URL: "https://cdn.example/uhd_60.flv", QualityID: "uhd_60", ResWidth: 1080, ResHeight: 1920},
		{URL: "https://cdn.example/origin.flv", QualityID: "origin", ResWidth: 1080, ResHeight: 1920},
	}})
	return w
}

func TestSkipVariantRecordsTheNextOneDown(t *testing.T) {
	w := ladderWorker("best")
	if err := w.initStream(*w.str.Load()); err != nil {
		t.Fatal(err)
	}
	if w.selectedStream.QualityID != "origin" {
		t.Fatalf("selected %s, want origin", w.selectedStream.QualityID)
	}
	if !w.skipVariant("av1") {
		t.Fatal("no variant after origin")
	}
	if w.selectedStream.QualityID != "uhd_60" {
		t.Fatalf("selected %s after the skip, want uhd_60", w.selectedStream.QualityID)
	}

	// Later status updates do not bring the skipped variant back.
	if err := w.initStream(*w.str.Load()); err != nil {
		t.Fatal(err)
	}
	if w.selectedStream.QualityID != "uhd_60" {
		t.Fatalf("selected %s after an update, want uhd_60", w.selectedStream.QualityID)
	}
}

func TestSkipVariantReportsWhenNoneIsLeft(t *testing.T) {
	w := ladderWorker("best")
	if err := w.initStream(*w.str.Load()); err != nil {
		t.Fatal(err)
	}
	if !w.skipVariant("av1") || !w.skipVariant("av1") {
		t.Fatal("ran out of variants early")
	}
	if w.skipVariant("av1") {
		t.Fatalf("skipped to %s with every variant skipped", w.selectedStream.QualityID)
	}
}

func TestRefreshStreamURLPassesOverSkippedVariants(t *testing.T) {
	reqs := make(chan streamer.StreamerRef, 1)
	w := ladderWorker("best")
	w.notifyCh = make(chan struct{}, 1)
	w.streamReqCh = reqs
	w.skippedVariants = map[string]bool{"origin": true}

	go func() {
		<-reqs
		w.str.Store(ladderWorker("best").str.Load())
		w.notifyCh <- struct{}{}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := w.refreshStreamURL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://cdn.example/uhd_60.flv" {
		t.Errorf("URL = %q, want uhd_60's", got)
	}
}
