package session

import (
	"context"
	"testing"

	"github.com/vodlabs-io/recorder/internal/stream"
	"github.com/vodlabs-io/recorder/internal/streamer"
)

func TestLiveUpdateWithoutStreamsKeepsTheSessionsStream(t *testing.T) {
	key := streamer.StreamerKey{Platform: "bigo", Username: "alice"}
	recording := streamer.StreamerState{
		StreamerRef: streamer.StreamerRef{StreamerKey: key},
		Status:      streamer.StatusLive,
		Streams:     stream.List{{URL: "https://edge.example/list.m3u8", QualityID: "live"}},
		Headers:     map[string]string{"Referer": "https://platform.example/"},
	}
	w := &worker{notifyCh: make(chan struct{}, 1), metaCh: make(chan struct{}, 1)}
	w.str.Store(&recording)
	r := testRegistry(t, fixedSampler{})
	r.workers = map[streamer.StreamerKey]*worker{key: w}
	if !r.IsRecording(key) || r.IsRecording(streamer.StreamerKey{Platform: "bigo", Username: "bob"}) {
		t.Fatal("IsRecording does not report the running sessions")
	}

	update := streamer.StreamerState{StreamerRef: recording.StreamerRef, Status: streamer.StatusLive}
	update.LiveMetadata.Title = "new title"
	if err := r.dispatch(context.Background(), update); err != nil {
		t.Fatal(err)
	}
	got := w.str.Load()
	if len(got.Streams) != 1 || got.Headers["Referer"] == "" {
		t.Fatalf("the session lost its stream: %+v", got)
	}
	if got.LiveMetadata.Title != "new title" {
		t.Fatalf("title = %q, want the update's", got.LiveMetadata.Title)
	}
	if len(w.metaCh) != 1 || len(w.notifyCh) != 0 {
		t.Fatalf("metaCh %d notifyCh %d: want only the metadata log woken", len(w.metaCh), len(w.notifyCh))
	}

	// An update that carries streams replaces the state as before.
	fresh := recording
	fresh.Streams = stream.List{{URL: "https://edge.example/fresh.m3u8", QualityID: "live"}}
	if err := r.dispatch(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}
	if w.str.Load().Streams[0].URL != fresh.Streams[0].URL || len(w.notifyCh) != 1 {
		t.Fatal("an update with streams did not reach the session")
	}
}
