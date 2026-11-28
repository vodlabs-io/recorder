package cloud

import (
	"github.com/vodlabs-io/recorder/internal/streamer"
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
