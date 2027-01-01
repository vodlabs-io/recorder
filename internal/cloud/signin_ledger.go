package cloud

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/vodlabs-io/recorder/internal/streamer"
)

// signInScarce names the platforms that stop showing a web login any room once
// it has made too many signed-in lookups. How many is not known: logins were
// turned away after under a hundred lookups made in quick succession, and after
// a week of a few dozen a day. The account is the user's own, so a lookup is
// made only when a recording needs it: one to start each broadcast, and one for
// each fresh stream URL the recording asks for.
var signInScarce = map[string]bool{
	"bigo": true,
}

const (
	// signInHold is how long after a signed-in lookup found a room live that no
	// other is made for it: the session it started is still coming up, and the
	// announcements the lookup set off arrive meanwhile.
	signInHold = 2 * time.Minute
	// signInPending is how long a queued signed-in lookup holds off another
	// for the same room while its answer is awaited.
	signInPending = time.Minute
	// signInEcho is how soon after a signed-in lookup an offline announcement is
	// read as that lookup's own answer coming back, rather than as the broadcast
	// ending.
	signInEcho = time.Minute
	// signInBudget is how many signed-in lookups one platform's login may make in
	// any signInBudgetWindow. It slows a login's spending and bounds every
	// shorter stretch, but does not keep the platform from turning the account
	// away.
	signInBudget       = 24
	signInBudgetWindow = 24 * time.Hour
)

// signInWaits spaces the signed-in lookups of a room that the last one did not
// find live. The last wait repeats until the room is found live or offline.
var signInWaits = []time.Duration{
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	time.Hour,
	2 * time.Hour,
	6 * time.Hour,
}

// signInVerdict is the ledger's answer to a request for a signed-in lookup.
type signInVerdict int

const (
	signInAllowed  signInVerdict = iota // make the lookup
	signInHeld                          // a session or a recent lookup already covers the room; report nothing
	signInDeferred                      // not now; report what the plain check found
)

func (v signInVerdict) String() string {
	switch v {
	case signInAllowed:
		return "allowed"
	case signInHeld:
		return "held"
	default:
		return "deferred"
	}
}

// signInLedger keeps the signed-in lookups of the platforms in signInScarce:
// when each room was last looked up and what that found, and what each
// platform's login has spent in the budget window. The spend is written to a
// file when the ledger has one, so a restart does not refill the budget.
type signInLedger struct {
	mu      sync.Mutex
	rooms   map[streamer.StreamerKey]*signInRoom
	spent   map[string][]time.Time // per platform, oldest first
	path    string                 // "" keeps the spend in memory only
	warned  map[string]time.Time   // when an empty budget was last reported, per platform
	saveErr error                  // the last failure to write the spend, for the caller to log
	now     func() time.Time
}

type signInRoom struct {
	last    time.Time // the last signed-in lookup
	pending bool      // its answer has not arrived
	live    bool      // it found the room live
	misses  int       // lookups in a row that did not find the room live
}

func newSignInLedger(path string) *signInLedger {
	l := &signInLedger{
		rooms:  make(map[streamer.StreamerKey]*signInRoom),
		spent:  make(map[string][]time.Time),
		warned: make(map[string]time.Time),
		path:   path,
		now:    time.Now,
	}
	l.load()
	return l
}

// holding reports whether a room needs no signed-in lookup at all right now: a
// session is recording it, or a lookup found it live moments ago or is still
// awaiting its answer.
func (l *signInLedger) holding(key streamer.StreamerKey, recording bool, now time.Time) bool {
	if recording {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.heldLocked(l.rooms[key], now)
}

func (l *signInLedger) heldLocked(r *signInRoom, now time.Time) bool {
	if r == nil {
		return false
	}
	since := now.Sub(r.last)
	return (r.pending && since < signInPending) || (r.live && since < signInHold)
}

// ask decides on a signed-in lookup of key, spending from the budget when it
// allows one. A re-sign comes from a recording that needs a fresh stream URL,
// so the waits between lookups of a room that was not found live do not apply
// to it; it is held to one per signInHold, and the budget applies.
func (l *signInLedger) ask(key streamer.StreamerKey, resign, recording bool, now time.Time) signInVerdict {
	l.mu.Lock()
	defer l.mu.Unlock()

	r := l.rooms[key]
	if l.heldLocked(r, now) || (recording && !resign) || (resign && r != nil && now.Sub(r.last) < signInHold) {
		return signInHeld
	}
	if r != nil && !resign && r.misses > 0 {
		wait := signInWaits[min(r.misses, len(signInWaits))-1]
		if now.Sub(r.last) < wait {
			return signInDeferred
		}
	}
	if l.leftLocked(key.Platform, now) == 0 {
		return signInDeferred
	}

	l.spent[key.Platform] = append(l.spent[key.Platform], now)
	l.saveLocked()
	if r == nil {
		r = &signInRoom{}
		l.rooms[key] = r
	}
	r.last, r.pending, r.live = now, true, false
	return signInAllowed
}

// answered records what a signed-in lookup of key found.
func (l *signInLedger) answered(key streamer.StreamerKey, status streamer.LiveStatus, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.rooms[key]
	if r == nil {
		r = &signInRoom{last: now}
		l.rooms[key] = r
	}
	r.pending = false
	if status == streamer.StatusLive || status == streamer.StatusPaused {
		r.live, r.misses = true, 0
		return
	}
	r.live = false
	r.misses++
}

// ended forgets key's lookups once the service reports the room offline, so the
// next broadcast starts without a wait. An offline that follows a signed-in
// lookup within signInEcho is that lookup's answer, and changes nothing.
func (l *signInLedger) ended(key streamer.StreamerKey, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.rooms[key]; r != nil && now.Sub(r.last) >= signInEcho {
		delete(l.rooms, key)
	}
}

// left reports how many signed-in lookups the platform's login has left in the
// budget window.
func (l *signInLedger) left(platform string, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.leftLocked(platform, now)
}

func (l *signInLedger) leftLocked(platform string, now time.Time) int {
	spent := l.spent[platform]
	cut := 0
	for cut < len(spent) && now.Sub(spent[cut]) >= signInBudgetWindow {
		cut++
	}
	if cut > 0 {
		l.spent[platform] = slices.Clone(spent[cut:])
	}
	return max(signInBudget-len(l.spent[platform]), 0)
}

// refills reports when the platform's next budgeted lookup frees up.
func (l *signInLedger) refills(platform string) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if spent := l.spent[platform]; len(spent) > 0 {
		return spent[0].Add(signInBudgetWindow)
	}
	return time.Time{}
}

// warnEmpty reports whether an empty budget for platform should be logged now:
// once an hour at most.
func (l *signInLedger) warnEmpty(platform string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.warned[platform]) < time.Hour {
		return false
	}
	l.warned[platform] = now
	return true
}

// takeSaveErr returns and clears the last failure to write the spend.
func (l *signInLedger) takeSaveErr() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.saveErr
	l.saveErr = nil
	return err
}

// signInSpend is the file form of the spend: unix seconds per platform.
type signInSpend map[string][]int64

func (l *signInLedger) load() {
	if l.path == "" {
		return
	}
	data, err := os.ReadFile(l.path)
	if err != nil {
		return
	}
	var spend signInSpend
	if json.Unmarshal(data, &spend) != nil {
		return
	}
	for platform, stamps := range spend {
		for _, s := range stamps {
			l.spent[platform] = append(l.spent[platform], time.Unix(s, 0))
		}
		slices.SortFunc(l.spent[platform], func(a, b time.Time) int { return a.Compare(b) })
	}
}

func (l *signInLedger) saveLocked() {
	if l.path == "" {
		return
	}
	spend := make(signInSpend, len(l.spent))
	for platform, stamps := range l.spent {
		for _, t := range stamps {
			spend[platform] = append(spend[platform], t.Unix())
		}
	}
	data, err := json.Marshal(spend)
	if err == nil {
		err = writeFileAtomic(l.path, data)
	}
	l.saveErr = err
}

// writeFileAtomic replaces path with data, so a crash mid-write leaves the old
// file rather than a torn one.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
