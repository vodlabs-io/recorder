package session

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/stream"
	"github.com/vodlabs-io/recorder/internal/streamer"
)

// avcConfig is an AVCDecoderConfigurationRecord with one SPS and one PPS.
var avcConfig = []byte{
	1, 0x64, 0, 0x1f, 0xff,
	0xe1, 0, 4, 0x67, 0x64, 0, 0x1f,
	1, 0, 4, 0x68, 0xee, 0x3c, 0x80,
}

// flvVideoTag frames data as an FLV video tag at ts milliseconds.
func flvVideoTag(ts uint32, data []byte) []byte {
	n := len(data)
	tag := []byte{
		9, byte(n >> 16), byte(n >> 8), byte(n),
		byte(ts >> 16), byte(ts >> 8), byte(ts), byte(ts >> 24), 0, 0, 0,
	}
	return binary.BigEndian.AppendUint32(append(tag, data...), uint32(n+11))
}

// TestLagWaitOutlastsUpdates pins that status updates arriving faster than the
// lag delay do not put off the next attempt. The stream sends no keyframe to
// split at, so the split closes a connection whose URL has expired since: the
// next part is refused and the session has to come round to asking for a fresh
// URL.
func TestLagWaitOutlastsUpdates(t *testing.T) {
	delay, jitter, grace := shortLagDelay, lagDelayJitter, splitGrace
	shortLagDelay, lagDelayJitter, splitGrace = 500*time.Millisecond, time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { shortLagDelay, lagDelayJitter, splitGrace = delay, jitter, grace })

	var mu sync.Mutex
	opened := map[string]int{}
	resumed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		mu.Lock()
		opened[req.URL.Path]++
		n := opened[req.URL.Path]
		mu.Unlock()
		if req.URL.Path == "/old.flv" && n > 1 {
			http.Error(rw, "expired", http.StatusForbidden)
			return
		}
		if req.URL.Path == "/new.flv" && n == 1 {
			close(resumed)
		}
		_, _ = rw.Write([]byte("FLV\x01\x01\x00\x00\x00\x09\x00\x00\x00\x00"))
		_, _ = rw.Write(flvVideoTag(0, append([]byte{0x17, 0, 0, 0, 0}, avcConfig...)))
		frame := append([]byte{0x17, 1, 0, 0, 0}, make([]byte, 32<<10)...)
		inter := append([]byte{0x27}, frame[1:]...)
		for ts := uint32(0); req.Context().Err() == nil; ts += 50 {
			if _, err := rw.Write(flvVideoTag(ts, frame)); err != nil {
				return
			}
			frame = inter
			rw.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)

	live := func(path string) streamer.StreamerState {
		return streamer.StreamerState{
			StreamerRef: streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: "bilibili", Username: "1"}},
			Status:      streamer.StatusLive,
			Streams:     stream.List{{URL: srv.URL + path, QualityID: "source"}},
		}
	}

	r, _ := resumeRegistry(t)
	r.flvHTTPClient = srv.Client()
	r.lagReportCh = make(chan streamer.StreamerKey, 8)
	resigns := make(chan streamer.StreamerRef, 8)
	r.streamReqCh = resigns
	w := r.newSessionWorker(r.sessionCfg())
	w.splitDuration = time.Second
	state := live("/old.flv")
	if err := w.initSession(state); err != nil {
		t.Fatal(err)
	}
	w.str.Store(&state)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = w.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	update := func(path string) {
		s := live(path)
		w.str.Store(&s)
		select {
		case w.notifyCh <- struct{}{}:
		default:
		}
	}
	path := "/old.flv"
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(20 * time.Second)
	for {
		select {
		case <-resumed:
			return
		case <-resigns:
			path = "/new.flv"
			update(path)
		case <-tick.C:
			update(path)
		case <-timeout:
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("the recording never resumed; connections opened: %v", opened)
		}
	}
}
