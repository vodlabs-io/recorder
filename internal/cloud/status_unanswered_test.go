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
)

func TestUnansweredChecks(t *testing.T) {
	id, other := resignRef("alice"), resignRef("bob")
	last := unansweredCheckDelays[len(unansweredCheckDelays)-1]

	t.Run("waitsLongerWhileTheFailuresGoOnAndStopsAtTheLastDelay", func(t *testing.T) {
		var u unansweredChecks
		want := append(append([]time.Duration{}, unansweredCheckDelays...), last, last)
		for i, w := range want {
			if got, ok := u.next(id); !ok || got != w {
				t.Fatalf("failure %d waits %v, %v; want %v", i+1, got, ok, w)
			}
			if !u.due(id) {
				t.Fatalf("check %d was not wanted once its wait was over", i+1)
			}
		}
	})

	t.Run("oneWaitsAtATime", func(t *testing.T) {
		var u unansweredChecks
		u.next(id)
		if _, ok := u.next(id); ok {
			t.Fatal("a second check was scheduled while one waits")
		}
		if _, ok := u.next(other); !ok {
			t.Fatal("another streamer's check was held back")
		}
	})

	t.Run("forgottenChecksAreNotAsked", func(t *testing.T) {
		var u unansweredChecks
		u.next(id)
		u.forget(id)
		if u.tracks(id) || u.due(id) {
			t.Fatal("a check is still wanted after forget")
		}
		if got, ok := u.next(id); !ok || got != unansweredCheckDelays[0] {
			t.Fatalf("after forget = %v, %v; want the backoff restarted", got, ok)
		}
	})

	// The cloud names a streamer by key; the subscription may add its page.
	t.Run("aStreamerIsTheSameWithItsURL", func(t *testing.T) {
		var u unansweredChecks
		withURL := id
		withURL.URL = "https://example.com/alice"
		u.next(withURL)
		u.forget(id)
		if u.tracks(withURL) {
			t.Fatal("the streamer is still tracked under its URL")
		}
	})
}

// failingCloud is a stand-in for the cloud whose status checks fail until it is
// told to answer.
type failingCloud struct {
	mu     sync.Mutex
	calls  int
	answer *streamer.StreamerState
}

func (f *failingCloud) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.answer == nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(streamersResponse{Streamers: streamer.List{*f.answer}, AsOf: time.Now().Unix()})
}

// fetched returns how many checks were made since it was last called.
func (f *failingCloud) fetched() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.calls
	f.calls = 0
	return n
}

func (f *failingCloud) recover(str streamer.StreamerState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = &str
}

// newUnansweredClient returns a client subscribed to id whose checks go to a
// failing cloud, and a limiter to serve them from.
func newUnansweredClient(t *testing.T, id streamer.StreamerRef) (*Client, *platformLimiter, *failingCloud) {
	t.Helper()
	cloud := &failingCloud{}
	srv := httptest.NewServer(cloud)
	t.Cleanup(srv.Close)

	origURL, origBackoff, origDelays := apiBaseURL, statusFetchRetryBackoff, unansweredCheckDelays
	apiBaseURL = srv.URL
	statusFetchRetryBackoff = time.Millisecond
	unansweredCheckDelays = []time.Duration{50 * time.Millisecond}
	t.Cleanup(func() {
		apiBaseURL, statusFetchRetryBackoff, unansweredCheckDelays = origURL, origBackoff, origDelays
	})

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
	c.authStatusReqCh = make(chan streamer.StreamerRef, 4)
	c.subscriptions.Store(streamer.StreamerRefs{id})
	t.Cleanup(c.waitFetches)

	l := &platformLimiter{
		platform: id.Platform,
		highPri:  make(chan streamer.StreamerRef, laneDepth),
		authPri:  make(chan streamer.StreamerRef, laneDepth),
		lowPri:   make(chan streamer.StreamerRef, laneDepth),
		stream:   make(chan streamer.StreamerRef, laneDepth),
		status:   newTokenBucket(t.Context(), vlconfig.RateLimit{Burst: 64, Interval: time.Hour}),
		streams:  newTokenBucket(t.Context(), vlconfig.RateLimit{Burst: 64, Interval: time.Hour}),
		resumed:  make(chan struct{}),
	}
	return c, l, cloud
}

// A room goes live while its platform turns this machine's requests away. The
// cloud announced it once and has nothing more to say, so the recorder has to
// keep asking to record it when the platform relents.
func TestServeAsksAgainAfterGivingUp(t *testing.T) {
	id := resignRef("alice")
	c, l, cloud := newUnansweredClient(t, id)
	log := c.logger.With("func", "test")

	// The first check is retried as before: one failure may be a blip.
	c.serve(t.Context(), log, l, id, kindStatus)
	c.waitFetches()
	if got, want := cloud.fetched(), 1+statusFetchRetries; got != want {
		t.Fatalf("first check made %d requests, want %d", got, want)
	}

	// It comes back, and gets one attempt each time while it keeps failing.
	for range 2 {
		expectRecheck(t, c, id)
		c.serve(t.Context(), log, l, id, kindStatus)
		c.waitFetches()
		if got := cloud.fetched(); got != 1 {
			t.Fatalf("a later check made %d requests, want 1", got)
		}
	}

	// The platform relents: the room is dispatched, and not asked about again.
	expectRecheck(t, c, id)
	cloud.recover(streamer.StreamerState{StreamerRef: id, Status: streamer.StatusLive})
	c.serve(t.Context(), log, l, id, kindStatus)
	c.waitFetches()
	select {
	case got := <-c.StreamerCh:
		if got.StreamerRef != id || got.Status != streamer.StatusLive {
			t.Fatalf("dispatched %v as %v, want %v live", got.StreamerRef, got.Status, id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the room was not dispatched once its check was answered")
	}
	expectNoRecheck(t, c)
}

// A signed-in check is asked for again as one: a plain check of the same room
// would only meet the wall that called for it.
func TestAskAgainKeepsTheCheckSignedIn(t *testing.T) {
	id := resignRef("alice")
	c, l, _ := newUnansweredClient(t, id)

	c.serve(t.Context(), c.logger.With("func", "test"), l, id, kindAuthed)
	c.waitFetches()
	select {
	case got := <-c.authStatusReqCh:
		if got != id {
			t.Fatalf("asked again about %v, want %v", got, id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the signed-in check was not asked for again")
	}
	expectNoRecheck(t, c)
}

// Checks stop once there is nothing left to find out.
func TestAskAgainStops(t *testing.T) {
	id := resignRef("alice")
	for name, end := range map[string]func(*testing.T, *Client){
		"the cloud announces the room offline": func(t *testing.T, c *Client) {
			c.handleStatusUpdate(t.Context(), streamer.StreamerState{StreamerRef: id, Status: streamer.StatusOffline})
		},
		"the streamer is removed": func(_ *testing.T, c *Client) {
			c.subscriptions.Store(streamer.StreamerRefs{})
		},
		"the streamer has left the config": func(_ *testing.T, c *Client) {
			c.droppedIDs.Store(streamer.StreamerRefs{id})
		},
		"a session is recording it": func(_ *testing.T, c *Client) {
			active := func(streamer.StreamerKey) bool { return true }
			c.sessionActive.Store(&active)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, l, _ := newUnansweredClient(t, id)
			c.serve(t.Context(), c.logger.With("func", "test"), l, id, kindStatus)
			c.waitFetches()
			end(t, c)
			expectNoRecheck(t, c)
			if c.unanswered.tracks(id) {
				t.Fatal("the streamer is still tracked")
			}
		})
	}
}

// A new announcement asks afresh, with the retries a first check gets.
func TestAnAnnouncementRestartsAnUnansweredCheck(t *testing.T) {
	id := resignRef("alice")
	c, l, cloud := newUnansweredClient(t, id)
	log := c.logger.With("func", "test")

	c.serve(t.Context(), log, l, id, kindStatus)
	c.waitFetches()
	cloud.fetched()

	c.handleStatusUpdate(t.Context(), streamer.StreamerState{StreamerRef: id, Status: streamer.StatusLive})
	expectRecheck(t, c, id)
	c.serve(t.Context(), log, l, id, kindStatus)
	c.waitFetches()
	if got, want := cloud.fetched(), 1+statusFetchRetries; got != want {
		t.Fatalf("the announced check made %d requests, want %d", got, want)
	}
}
