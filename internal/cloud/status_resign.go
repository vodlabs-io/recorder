package cloud

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/vodlabs-io/recorder/internal/streamer"
)

// A session asks for freshly signed stream URLs before each record attempt that
// follows a hole, and an attempt on URLs it could not refresh fails at once, so
// it asks again within the minute. A room the cloud cannot re-sign at all (the
// platform turns this machine away from it, say) would then cost a failed
// re-sign and its retries every round, for as long as the room stays live:
// hundreds of failed checks an hour for one room. So once a room's re-sign has
// failed for good, its next one waits out a delay that grows while the failures
// go on. Re-signs asked for meanwhile collapse into the one that runs when the
// delay ends, so one a session or a restart is waiting on is postponed, never
// dropped.
var resignBackoffDelays = []time.Duration{
	time.Minute,
	2 * time.Minute,
	5 * time.Minute,
	10 * time.Minute,
}

// resignForgetAfter is how long a room's backoff outlives its last failure. A
// room still failing fails more often than this, since the longest delay is
// shorter, so only one that has stopped failing, or comes back for another
// broadcast, starts over with a prompt re-sign.
const resignForgetAfter = 30 * time.Minute

// resignBackoff tracks the live recordings whose re-signs keep failing. The
// zero value is ready to use.
type resignBackoff struct {
	mu      sync.Mutex
	entries map[streamer.StreamerRef]*resignEntry
}

type resignEntry struct {
	failures int       // re-signs that failed for good, in a row
	lastFail time.Time // when the latest of them failed
	until    time.Time // the next re-sign waits until this
	waiting  bool      // one is already postponed until then
}

// entry returns id's entry, forgetting one whose failures are too old to count.
// The caller holds mu.
func (b *resignBackoff) entry(now time.Time, id streamer.StreamerRef) *resignEntry {
	e := b.entries[id]
	if e != nil && now.Sub(e.lastFail) > resignForgetAfter {
		delete(b.entries, id)
		return nil
	}
	return e
}

// admit decides what becomes of a re-sign of id asked for at now: it runs at
// once (wait 0, ok), runs after wait (ok), or is dropped because one already
// postponed will answer for it (not ok).
func (b *resignBackoff) admit(now time.Time, id streamer.StreamerRef) (wait time.Duration, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entry(now, id)
	switch {
	case e == nil:
		return 0, true
	case !now.Before(e.until):
		e.waiting = false
		return 0, true
	case e.waiting:
		return 0, false
	}
	e.waiting = true
	return e.until.Sub(now), true
}

// failing reports whether id's re-signs are already failing, so that another
// failure continues a run rather than starting one.
func (b *resignBackoff) failing(now time.Time, id streamer.StreamerRef) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.entry(now, id) != nil
}

// failed records a re-sign of id that failed for good at now, and returns how
// long the next one waits.
func (b *resignBackoff) failed(now time.Time, id streamer.StreamerRef) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entry(now, id)
	if e == nil {
		if b.entries == nil {
			b.entries = make(map[streamer.StreamerRef]*resignEntry)
		}
		e = &resignEntry{}
		b.entries[id] = e
	}
	delay := resignBackoffDelays[min(e.failures, len(resignBackoffDelays)-1)]
	e.failures++
	e.lastFail = now
	e.until = now.Add(delay)
	return delay
}

// succeeded ends id's backoff: the cloud answered, whatever it said.
func (b *resignBackoff) succeeded(id streamer.StreamerRef) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.entries, id)
}

// admitResign applies id's backoff to a re-sign about to be served, reporting
// whether to serve it now. One it postpones goes back into the platform's
// stream lane once the wait is over.
func (c *Client) admitResign(ctx context.Context, log *slog.Logger, l *platformLimiter, id streamer.StreamerRef) bool {
	wait, ok := c.resigns.admit(time.Now(), id)
	switch {
	case !ok:
		log.Debug("Re-sign already postponed; this request waits with it", "id", id)
		return false
	case wait > 0:
		log.Debug("Re-sign postponed while this room's re-signs keep failing", "id", id, "wait", wait)
		time.AfterFunc(wait, func() {
			select {
			case l.stream <- id:
			case <-ctx.Done():
			}
		})
		return false
	}
	return true
}
