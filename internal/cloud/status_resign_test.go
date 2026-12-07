package cloud

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nkeys"

	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
)

func resignRef(user string) streamer.StreamerRef {
	return streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: "chaturbate", Username: user}}
}

func TestResignBackoff(t *testing.T) {
	id, other := resignRef("alice"), resignRef("bob")
	start := time.Unix(1_800_000_000, 0)
	last := resignBackoffDelays[len(resignBackoffDelays)-1]

	t.Run("growsWhileTheFailuresGoOnAndStopsAtTheLastDelay", func(t *testing.T) {
		var b resignBackoff
		if wait, ok := b.admit(start, id); !ok || wait != 0 || b.failing(start, id) {
			t.Fatalf("a room that never failed: wait %v, ok %v, failing %v; want to run at once", wait, ok, b.failing(start, id))
		}
		want := append(append([]time.Duration{}, resignBackoffDelays...), last, last)
		now := start
		for i, w := range want {
			if got := b.failed(now, id); got != w {
				t.Fatalf("failure %d waits %v, want %v", i+1, got, w)
			}
			now = now.Add(w)
		}
		if !b.failing(now, id) {
			t.Fatal("a room failing at the longest delay was forgotten")
		}
	})

	t.Run("postponesOneAndCollapsesTheRestIntoIt", func(t *testing.T) {
		var b resignBackoff
		delay := b.failed(start, id)
		if wait, ok := b.admit(start.Add(time.Second), id); !ok || wait != delay-time.Second {
			t.Fatalf("first re-sign in the backoff: wait %v, ok %v; want postponed by %v", wait, ok, delay-time.Second)
		}
		if _, ok := b.admit(start.Add(2*time.Second), id); ok {
			t.Fatal("a second re-sign in the backoff was not collapsed into the postponed one")
		}
		if wait, ok := b.admit(start.Add(2*time.Second), other); !ok || wait != 0 {
			t.Fatalf("another room: wait %v, ok %v; want to run at once", wait, ok)
		}
		// The postponed one comes back when the delay ends, and runs.
		if wait, ok := b.admit(start.Add(delay), id); !ok || wait != 0 {
			t.Fatalf("after the delay: wait %v, ok %v; want to run at once", wait, ok)
		}
		// It failed again: the next delay is longer, and postpones afresh.
		next := b.failed(start.Add(delay), id)
		if next <= delay {
			t.Fatalf("second delay %v is no longer than the first %v", next, delay)
		}
		if wait, ok := b.admit(start.Add(delay+time.Second), id); !ok || wait != next-time.Second {
			t.Fatalf("after another failure: wait %v, ok %v; want postponed by %v", wait, ok, next-time.Second)
		}
	})

	t.Run("anAnswerEndsIt", func(t *testing.T) {
		var b resignBackoff
		b.failed(start, id)
		b.failed(start, id)
		b.succeeded(id)
		if b.failing(start, id) {
			t.Fatal("still failing after a re-sign succeeded")
		}
		if wait, ok := b.admit(start, id); !ok || wait != 0 {
			t.Fatalf("after a success: wait %v, ok %v; want to run at once", wait, ok)
		}
		if got := b.failed(start, id); got != resignBackoffDelays[0] {
			t.Fatalf("first failure after a success waits %v, want %v", got, resignBackoffDelays[0])
		}
	})

	t.Run("aQuietRoomStartsOver", func(t *testing.T) {
		var b resignBackoff
		b.failed(start, id)
		b.failed(start, id)
		later := start.Add(resignForgetAfter + time.Second)
		if b.failing(later, id) {
			t.Fatal("failures older than resignForgetAfter still count")
		}
		if wait, ok := b.admit(later, id); !ok || wait != 0 {
			t.Fatalf("a room back later: wait %v, ok %v; want to run at once", wait, ok)
		}
		if got := b.failed(later, id); got != resignBackoffDelays[0] {
			t.Fatalf("its first failure waits %v, want %v", got, resignBackoffDelays[0])
		}
	})
}

// A room the cloud can never re-sign used to cost a failed re-sign and three
// retries before every record attempt, for as long as it stayed live. After the
// first round fails, its re-signs wait out the backoff one at a time and are
// not retried, while its status checks carry on as before.
func TestServeBacksOffAFailingResign(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}))
	defer srv.Close()
	fetched := func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}

	origURL, origBackoff, origDelays := apiBaseURL, statusFetchRetryBackoff, resignBackoffDelays
	apiBaseURL = srv.URL
	statusFetchRetryBackoff = time.Millisecond
	resignBackoffDelays = []time.Duration{100 * time.Millisecond}
	t.Cleanup(func() { apiBaseURL, statusFetchRetryBackoff, resignBackoffDelays = origURL, origBackoff, origDelays })

	logger, err := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "off", Level: "error"}, "test")
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	key, err := nkeys.CreateUser()
	if err != nil {
		t.Fatalf("create user key: %v", err)
	}
	seed, err := key.Seed()
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	c := &Client{
		logger:     logger,
		nkeySeed:   string(seed),
		httpClient: srv.Client(),
		ceiling:    newTokenBucket(t.Context(), vlconfig.RateLimit{Burst: 64, Interval: time.Millisecond}),
	}
	log := logger.With("func", "test")
	l := &platformLimiter{
		platform: "chaturbate",
		highPri:  make(chan streamer.StreamerRef, laneDepth),
		authPri:  make(chan streamer.StreamerRef, laneDepth),
		lowPri:   make(chan streamer.StreamerRef, laneDepth),
		stream:   make(chan streamer.StreamerRef, laneDepth),
		status:   newTokenBucket(t.Context(), vlconfig.RateLimit{Burst: 64, Interval: time.Hour}),
		streams:  newTokenBucket(t.Context(), vlconfig.RateLimit{Burst: 64, Interval: time.Hour}),
		resumed:  make(chan struct{}),
	}
	id := resignRef("alice")

	// The first round is retried as before: one failure may be a blip.
	c.serve(t.Context(), log, l, id, kindStream)
	c.waitFetches()
	round := 1 + statusFetchRetries
	if got := fetched(); got != round {
		t.Fatalf("first re-sign made %d requests, want %d", got, round)
	}

	// The session asks again before its next attempts: those wait.
	c.serve(t.Context(), log, l, id, kindStream)
	c.serve(t.Context(), log, l, id, kindStream)
	c.waitFetches()
	if got := fetched(); got != round {
		t.Fatalf("re-signs during the backoff made %d more requests, want none", got-round)
	}

	// One of them comes back to the lane when the delay is over.
	select {
	case got := <-l.stream:
		if got != id {
			t.Fatalf("lane got %v, want %v", got, id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the postponed re-sign never came back: a session waiting on it would be stranded")
	}
	select {
	case got := <-l.stream:
		t.Fatalf("a second postponed re-sign of %v came back; they should have collapsed into one", got)
	case <-time.After(300 * time.Millisecond):
	}

	// It runs once, and failing again is not retried.
	c.serve(t.Context(), log, l, id, kindStream)
	c.waitFetches()
	if got := fetched(); got != round+1 {
		t.Fatalf("the re-sign after the delay made %d requests, want 1", got-round)
	}

	// A status check of the same room is not held back by its re-signs.
	c.serve(t.Context(), log, l, id, kindStatus)
	c.waitFetches()
	if got := fetched(); got != round+1+round {
		t.Fatalf("a status check made %d requests, want %d", got-round-1, round)
	}
}

// Any answer from the cloud ends a room's backoff, so its next re-sign runs at
// once.
func TestServeResignSuccessEndsBackoff(t *testing.T) {
	id := resignRef("alice")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(streamersResponse{
			Streamers: streamer.List{{StreamerRef: id, Status: streamer.StatusLive}},
			AsOf:      time.Now().Unix(),
		})
	}))
	defer srv.Close()

	origURL, origDelays := apiBaseURL, resignBackoffDelays
	apiBaseURL = srv.URL
	resignBackoffDelays = []time.Duration{time.Minute}
	t.Cleanup(func() { apiBaseURL, resignBackoffDelays = origURL, origDelays })

	c := newRecheckClient(t)
	key, err := nkeys.CreateUser()
	if err != nil {
		t.Fatalf("create user key: %v", err)
	}
	seed, err := key.Seed()
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	c.nkeySeed = string(seed)
	c.httpClient = srv.Client()
	c.ceiling = newTokenBucket(t.Context(), vlconfig.RateLimit{Burst: 64, Interval: time.Millisecond})
	l := &platformLimiter{
		platform: "chaturbate",
		stream:   make(chan streamer.StreamerRef, laneDepth),
		status:   newTokenBucket(t.Context(), vlconfig.RateLimit{Burst: 64, Interval: time.Hour}),
		streams:  newTokenBucket(t.Context(), vlconfig.RateLimit{Burst: 64, Interval: time.Hour}),
		resumed:  make(chan struct{}),
	}

	// Two failures, the latest of them old enough that this re-sign may run.
	c.resigns.failed(time.Now().Add(-3*time.Minute), id)
	c.resigns.failed(time.Now().Add(-2*time.Minute), id)

	c.serve(t.Context(), c.logger.With("func", "test"), l, id, kindStream)
	c.waitFetches()
	select {
	case got := <-c.StreamerCh:
		if got.Status != streamer.StatusLive {
			t.Fatalf("dispatched %v, want live", got.Status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the re-sign's answer was not dispatched")
	}
	if c.resigns.failing(time.Now(), id) {
		t.Fatal("the room is still backing off after a re-sign succeeded")
	}
}
