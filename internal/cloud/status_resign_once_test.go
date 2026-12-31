package cloud

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// resignCloud is a stand-in cloud that counts the re-signs of each room, and
// how many of one room it held at once. Each request goes to answer, which
// decides how long it takes and what comes of it.
type resignCloud struct {
	mu     sync.Mutex
	asked  map[string]int
	open   map[string]int
	most   int
	answer func(user string, nth int) (status int)
}

func (r *resignCloud) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
	user := parts[len(parts)-1]
	r.mu.Lock()
	r.asked[user]++
	nth := r.asked[user]
	r.open[user]++
	r.most = max(r.most, r.open[user])
	r.mu.Unlock()
	code := r.answer(user, nth)
	r.mu.Lock()
	r.open[user]--
	r.mu.Unlock()
	if code != http.StatusOK {
		http.Error(w, "refused", code)
		return
	}
	_, _ = w.Write([]byte(`{"streamers":[{"platform":"` + parts[len(parts)-2] + `","username":"` + user + `","status":"live"}]}`))
}

func (r *resignCloud) count(user string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asked[user]
}

func (r *resignCloud) atOnce() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.most
}

func newResignTestClient(t *testing.T, answer func(user string, nth int) int) (*Client, *resignCloud) {
	t.Helper()
	fast := &vlconfig.RateLimit{Burst: 64, Interval: time.Millisecond}
	cloud := &resignCloud{asked: map[string]int{}, open: map[string]int{}, answer: answer}
	srv := httptest.NewServer(cloud)
	t.Cleanup(srv.Close)
	origBackoff, origDelays := statusFetchRetryBackoff, resignBackoffDelays
	statusFetchRetryBackoff = time.Millisecond
	resignBackoffDelays = []time.Duration{time.Hour}
	// Registered before the client's own cleanups, so its fetches end first.
	t.Cleanup(func() { statusFetchRetryBackoff, resignBackoffDelays = origBackoff, origDelays })
	c, _ := newLimiterTestClient(t, []vlconfig.Platform{{Name: "site", StatusLimit: fast, StreamLimit: fast}})
	apiBaseURL = srv.URL
	return c, cloud
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// waitRouted waits until the dispatcher has taken every re-sign asked for.
func waitRouted(t *testing.T, c *Client) {
	t.Helper()
	waitUntil(t, "the dispatcher", func() bool { return len(c.StreamReqCh) == 0 })
	time.Sleep(20 * time.Millisecond)
}

func (r *resignsUnderWay) has(id streamer.StreamerRef) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.ids[id]
	return ok
}

// A session asks again every few seconds while a slow re-sign and its retries
// are still under way: they are one re-sign, and another room's is its own.
func TestOneResignPerRoomAtATime(t *testing.T) {
	held := make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	c, cloud := newResignTestClient(t, func(user string, _ int) int {
		if user == "slow" {
			<-held
		}
		return http.StatusOK
	})
	t.Cleanup(release) // the cloud cannot close while it holds a request
	slow, other := ref("site", "slow"), ref("site", "other")

	c.StreamReqCh <- slow
	waitUntil(t, "the first re-sign", func() bool { return cloud.count("slow") == 1 })
	for range 10 {
		c.StreamReqCh <- slow
	}
	c.StreamReqCh <- other
	waitUntil(t, "the other room's re-sign", func() bool { return cloud.count("other") == 1 })
	waitRouted(t, c)
	if got := cloud.count("slow"); got != 1 {
		t.Fatalf("%d re-signs of one room while the first was under way, want 1", got)
	}

	release()
	waitUntil(t, "the first re-sign to settle", func() bool { return !c.resigning.has(slow) })
	c.StreamReqCh <- slow
	waitUntil(t, "a re-sign asked for after the answer", func() bool { return cloud.count("slow") == 2 })
}

// While the recorder is offline a session's asks pile up in the lane. They are
// one re-sign too when the connection is back.
func TestResignsAskedForWhileOfflineAreOne(t *testing.T) {
	c, cloud := newResignTestClient(t, func(string, int) int { return http.StatusOK })
	id := ref("site", "alice")
	c.setSubscribed(false)
	for range 10 {
		c.StreamReqCh <- id
	}
	waitRouted(t, c)
	c.setSubscribed(true)
	waitUntil(t, "the re-sign", func() bool { return cloud.count("alice") > 0 && !c.resigning.has(id) })
	if got := cloud.count("alice"); got != 1 {
		t.Fatalf("%d re-signs after coming back online, want 1", got)
	}
}

// Its retries belong to the same re-sign, so a session asking through all of
// them adds none.
func TestResignRetriesAreNotJoinedByMore(t *testing.T) {
	c, cloud := newResignTestClient(t, func(string, int) int {
		time.Sleep(20 * time.Millisecond)
		return http.StatusInternalServerError
	})
	id := ref("site", "alice")
	round := 1 + statusFetchRetries
	c.StreamReqCh <- id
	waitUntil(t, "the retries to run out", func() bool {
		if cloud.count("alice") < round {
			c.StreamReqCh <- id
		}
		return c.resigns.failing(time.Now(), id)
	})
	c.StreamReqCh <- id
	waitRouted(t, c)
	if got := cloud.count("alice"); got != round {
		t.Errorf("%d requests, want the first and its %d retries", got, statusFetchRetries)
	}
	if got := cloud.atOnce(); got != 1 {
		t.Errorf("%d requests for one room at once, want 1", got)
	}
}

// However a re-sign ends, the room's next one must run: one left marked as under
// way would keep a live recording on a dead address for good.
func TestEveryResignSettles(t *testing.T) {
	for name, code := range map[string]int{
		"answered":      http.StatusOK,
		"notSubscribed": http.StatusForbidden,
		"notFound":      http.StatusNotFound,
		"failed":        http.StatusInternalServerError,
	} {
		t.Run(name, func(t *testing.T) {
			c, cloud := newResignTestClient(t, func(string, int) int { return code })
			resignBackoffDelays = []time.Duration{time.Millisecond}
			id := ref("site", "alice")
			for round := 1; round <= 3; round++ {
				before := cloud.count("alice")
				c.StreamReqCh <- id
				waitUntil(t, "the re-sign to run and settle", func() bool {
					return cloud.count("alice") > before && !c.resigning.has(id)
				})
			}
		})
	}

	t.Run("afterAHold", func(t *testing.T) {
		c, cloud := newResignTestClient(t, func(_ string, nth int) int {
			if nth == 1 {
				return http.StatusInternalServerError
			}
			return http.StatusOK
		})
		id, others := ref("site", "alice"), ref("site", "bob")
		l := c.limiterFor(t.Context(), "site")
		for range laneFailureThreshold - 1 {
			l.noteFailure(time.Now(), others.StreamerKey)
		}
		c.StreamReqCh <- id
		waitUntil(t, "the hold", func() bool { wait, _ := l.hold(time.Now()); return wait > 0 })
		waitUntil(t, "the first request", func() bool { return cloud.count("alice") == 1 })
		if !c.resigning.has(id) {
			t.Fatal("a re-sign waiting out a hold was settled, so another would join it")
		}
		l.resume()
		waitUntil(t, "it to run after the hold", func() bool { return cloud.count("alice") == 2 && !c.resigning.has(id) })
	})
}
