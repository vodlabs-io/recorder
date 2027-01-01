package cloud

import (
	"context"
	"sync"
	"time"

	"github.com/vodlabs-io/recorder/internal/streamer"
)

// The cloud announces a streamer only when something about it changes, and each
// announcement asks for one status check. Once that check and its retries have
// all failed, nothing else would ask before the next change: a room that goes
// live while the platform is turning this machine's requests away would go
// unrecorded for the rest of the broadcast, however soon the platform relents.
// So a check that was given up on is asked for again, after a delay that grows
// while the failures go on. The last delay repeats until there is an answer or
// nothing left to ask about.
var unansweredCheckDelays = []time.Duration{
	time.Minute,
	2 * time.Minute,
	5 * time.Minute,
	10 * time.Minute,
}

// unansweredChecks tracks the streamers whose last status check was given up
// on. The zero value is ready to use.
type unansweredChecks struct {
	mu      sync.Mutex
	entries map[string]*unansweredCheck // by StreamerRef.String()
}

type unansweredCheck struct {
	failures int  // checks given up on, in a row
	waiting  bool // one is already due to be asked for again
}

// next records that a check of id was given up on and returns how long to wait
// before asking again, or false when a later one is already due.
func (u *unansweredChecks) next(id streamer.StreamerRef) (time.Duration, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.entries == nil {
		u.entries = make(map[string]*unansweredCheck)
	}
	e := u.entries[id.String()]
	if e == nil {
		e = &unansweredCheck{}
		u.entries[id.String()] = e
	}
	if e.waiting {
		return 0, false
	}
	e.waiting = true
	delay := unansweredCheckDelays[min(e.failures, len(unansweredCheckDelays)-1)]
	e.failures++
	return delay, true
}

// due marks id's wait as over, reporting whether the check is still wanted: it
// is not once forget has been called.
func (u *unansweredChecks) due(id streamer.StreamerRef) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	e := u.entries[id.String()]
	if e == nil || !e.waiting {
		return false
	}
	e.waiting = false
	return true
}

// tracks reports whether a check of id has been given up on with no answer
// since.
func (u *unansweredChecks) tracks(id streamer.StreamerRef) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.entries[id.String()] != nil
}

// forget ends id's further checks, and with them its backoff.
func (u *unansweredChecks) forget(id streamer.StreamerRef) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.entries, id.String())
}

// askAgainLater schedules another check of id, whose last one was given up on.
// It returns how long that waits, zero when one is already due.
func (c *Client) askAgainLater(ctx context.Context, id streamer.StreamerRef, kind requestKind) time.Duration {
	delay, ok := c.unanswered.next(id)
	if !ok {
		return 0
	}
	time.AfterFunc(delay, func() { c.askAgain(ctx, id, kind) })
	return delay
}

// askAgain queues the check askAgainLater scheduled, unless it is no longer
// needed: it has been answered, the cloud has announced the streamer since, the
// streamer is no longer tracked, or a session is recording it, which asks for
// what it needs itself.
func (c *Client) askAgain(ctx context.Context, id streamer.StreamerRef, kind requestKind) {
	if !c.unanswered.due(id) {
		return
	}
	if !c.IsSubscribed(id) || c.isDropped(id) || c.recording(id.StreamerKey) {
		c.unanswered.forget(id)
		return
	}
	queue := c.StatusReqPriCh
	if kind == kindAuthed {
		queue = c.authStatusReqCh
	}
	select {
	case queue <- id:
	case <-ctx.Done():
	}
}
