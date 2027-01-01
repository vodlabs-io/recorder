package cloud

import (
	"context"
	"time"

	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

// signInLedgerFile holds what each scarce platform's login has spent of its
// budget, so that a restart does not refill it.
const signInLedgerFile = "signed-in-lookups.json"

// signInLedger returns the client's ledger, starting an in-memory one for a
// client built without Init.
func (c *Client) signInLedger() *signInLedger {
	c.signInsOnce.Do(func() {
		if c.signIns == nil {
			c.signIns = newSignInLedger("")
		}
	})
	return c.signIns
}

// SetSessionActive tells the client how to ask whether a session is recording a
// streamer.
func (c *Client) SetSessionActive(active func(streamer.StreamerKey) bool) {
	c.sessionActive.Store(&active)
}

// recording reports whether a session is recording key.
func (c *Client) recording(key streamer.StreamerKey) bool {
	active := c.sessionActive.Load()
	return active != nil && (*active)(key)
}

// SetCanStart tells the client how to ask whether the download folder has room
// to start recording a streamer.
func (c *Client) SetCanStart(canStart func(context.Context, streamer.StreamerKey) bool) {
	c.canStart.Store(&canStart)
}

// standby is why no session would start for a room, whatever stream a check
// found for it.
type standby int

const (
	standbyNone      standby = iota // a session would start, or one is running
	standbyRecordOff                // the streamer is set not to record
	standbyNoSpace                  // the download folder is out of space
)

// standsBy reports why a stream found for id would go unused. Only platforms
// whose signed-in lookups are scarce are asked about: elsewhere a check costs
// nothing worth saving.
func (c *Client) standsBy(ctx context.Context, id streamer.StreamerRef) standby {
	if !signInScarce[id.Platform] || c.recording(id.StreamerKey) {
		return standbyNone
	}
	if c.recordOff(id) {
		return standbyRecordOff
	}
	canStart := c.canStart.Load()
	if canStart == nil || (*canStart)(ctx, id.StreamerKey) {
		return standbyNone
	}
	// A one-shot gets its one lookup: whoever asked for it waits on a row,
	// which appears only once a stream is found.
	if vlstate.IsOneShot(ctx, c.kv, id.StreamerKey) {
		return standbyNone
	}
	return standbyNoSpace
}

// recordOff reports whether the streamer is set not to record.
func (c *Client) recordOff(id streamer.StreamerRef) bool {
	return c.streamersFile != nil && !c.streamersFile.IsRecording(id)
}

// standBy shows str's status without looking for its stream. A room set not to
// record is left at that until recording is switched on, which asks again (see
// applyEnableDiff). One without space to record is asked about again once there
// is some.
func (c *Client) standBy(ctx context.Context, str streamer.StreamerState, why standby) {
	c.logger.With("func", "standBy").Debug("Not looking for a stream nothing would record",
		"id", str.StreamerRef, "status", str.Status, "record_off", why == standbyRecordOff)
	c.restricted.forget(str.StreamerRef)
	c.dispatchStreamer(ctx, str)
	if why == standbyNoSpace {
		if str.Status != streamer.StatusRestricted {
			c.store.SetBlockedNoSpace(ctx, str.StreamerKey, true)
		}
		c.awaitSpace(ctx, str.StreamerRef)
		return
	}
	c.awaitingSpace.forget(str.StreamerRef)
	c.store.SetBlockedNoSpace(ctx, str.StreamerKey, false)
}

// awaitSpace looks again later whether there is room to record id. The service
// announces only changes, so nothing else would ask before the broadcast ends.
func (c *Client) awaitSpace(ctx context.Context, id streamer.StreamerRef) {
	if delay, ok := c.awaitingSpace.next(id); ok {
		time.AfterFunc(delay, func() { c.recheckSpace(ctx, id) })
	}
}

// recheckSpace queues a check of id once it can be recorded, and waits on while
// the download folder is still full. Only this machine is asked until then.
func (c *Client) recheckSpace(ctx context.Context, id streamer.StreamerRef) {
	c.awaitingSpace.fired(id)
	doc, err := vlstate.GetStreamerDoc(ctx, c.kv, id.StreamerKey)
	if err != nil || !sweepEligible(doc) || doc.Status == streamer.StatusOffline || c.recordOff(id) {
		c.awaitingSpace.forget(id)
		c.store.SetBlockedNoSpace(ctx, id.StreamerKey, false)
		return
	}
	if c.standsBy(ctx, id) == standbyNoSpace {
		c.awaitSpace(ctx, id)
		return
	}
	c.awaitingSpace.forget(id)
	select {
	case c.StatusReqPriCh <- id:
	case <-ctx.Done():
	}
}

// holdsLookups reports whether a status check of key would be wasted: its
// platform's signed-in lookups are scarce, and a session or a recent lookup
// already covers the room. A re-fetch could only read the room restricted, and
// a restricted reading ends a session.
func (c *Client) holdsLookups(key streamer.StreamerKey) bool {
	if !signInScarce[key.Platform] {
		return false
	}
	l := c.signInLedger()
	return l.holding(key, c.recording(key), l.now())
}

// askSignedIn decides whether id gets a signed-in lookup now. Platforms outside
// signInScarce always do. A login the platform has turned away is not asked
// with again until the user signs in afresh.
func (c *Client) askSignedIn(id streamer.StreamerRef, resign bool) signInVerdict {
	if !signInScarce[id.Platform] {
		return signInAllowed
	}
	log := c.logger.With("func", "askSignedIn", "id", id, "resign", resign)
	if c.cookies == nil {
		return signInDeferred
	}
	if sess, ok := c.cookies.Get(id.Platform); ok && !sess.Healthy {
		log.Debug("Signed-in lookup skipped: the platform turned this login away")
		return signInDeferred
	}
	l := c.signInLedger()
	now := l.now()
	v := l.ask(id.StreamerKey, resign, c.recording(id.StreamerKey), now)
	if err := l.takeSaveErr(); err != nil {
		log.Warn("Failed to save the signed-in lookup budget", "error", err)
	}
	left := l.left(id.Platform, now)
	switch {
	case v == signInAllowed:
		log.Info("Signed-in lookup", "left_today", left)
	case left == 0 && l.warnEmpty(id.Platform, now):
		log.Warn("Signed-in lookups for this login are used up for now; rooms that need one wait",
			"budget", signInBudget, "window", signInBudgetWindow, "next_at", l.refills(id.Platform))
	default:
		log.Debug("Signed-in lookup not made", "verdict", v)
	}
	return v
}

// noteSignedIn records what a signed-in lookup found, for a scarce platform.
func (c *Client) noteSignedIn(key streamer.StreamerKey, status streamer.LiveStatus) {
	if signInScarce[key.Platform] {
		l := c.signInLedger()
		l.answered(key, status, l.now())
	}
}

// noteEnded records that the service or a plain check found key offline.
func (c *Client) noteEnded(key streamer.StreamerKey) {
	if signInScarce[key.Platform] {
		l := c.signInLedger()
		l.ended(key, l.now())
	}
}
