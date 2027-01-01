package cloud

import (
	"sync"

	"github.com/vodlabs-io/recorder/internal/streamer"
)

// resignsUnderWay tracks the rooms with a re-sign asked for and not yet settled:
// waiting in a lane, being fetched, or between two of its retries. A session asks
// again before each record attempt, sooner than a slow re-sign and its retries
// finish, and goes on asking while the recorder is offline. The answer reaches
// every session of the room whoever asked, so one at a time serves them all. The
// zero value is ready to use.
type resignsUnderWay struct {
	mu  sync.Mutex
	ids map[streamer.StreamerRef]struct{}
}

// begin records a re-sign of id, or reports false when one is already under way.
func (r *resignsUnderWay) begin(id streamer.StreamerRef) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.ids[id]; ok {
		return false
	}
	if r.ids == nil {
		r.ids = make(map[streamer.StreamerRef]struct{})
	}
	r.ids[id] = struct{}{}
	return true
}

// end settles id's re-sign, so that the next one asked for runs.
func (r *resignsUnderWay) end(id streamer.StreamerRef) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.ids, id)
}

// settler returns the function that settles a request once, however often it is
// called: a second call could end a re-sign asked for since. It does nothing for
// a request that is not a re-sign.
func (r *resignsUnderWay) settler(id streamer.StreamerRef, kind requestKind) func() {
	if kind != kindStream {
		return func() {}
	}
	return sync.OnceFunc(func() { r.end(id) })
}
