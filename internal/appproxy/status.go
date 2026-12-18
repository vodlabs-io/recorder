package appproxy

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// Status is the proxy's state for the app: whether it is on, whether it works,
// and where the relay listens. It never holds the username or password.
type Status struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server,omitempty"`
	Auth    bool   `json:"auth,omitempty"`
	// State is "off", "checking", "ok" or "failing".
	State     string `json:"state"`
	Step      string `json:"step,omitempty"`
	Error     string `json:"error,omitempty"`
	CheckedAt int64  `json:"checked_at,omitempty"`
	// Relay is the loopback address the app's own connections go through.
	Relay      string `json:"relay,omitempty"`
	RelayError string `json:"relay_error,omitempty"`
	// WebRTCRefusedAt is when a recording was last refused because its
	// platform streams over WebRTC (Unix time), since the proxy came on.
	WebRTCRefusedAt int64 `json:"webrtc_refused_at,omitempty"`
	// SettingRev changes each time the saved setting does, on or off.
	SettingRev uint64 `json:"setting_rev,omitempty"`
}

// The health check's pace: while the proxy works, and after a failure, rising
// to the slowest.
const (
	healthyEvery   = 2 * time.Minute
	failingFirst   = 10 * time.Second
	failingSlowest = time.Minute
)

// suspectEvery is the shortest time between two tests that failed connections
// ask for.
var suspectEvery = 10 * time.Second

var (
	statusMu      sync.Mutex
	status        = Status{State: "off"}
	publishStatus func(Status)
	webrtcRefused atomic.Int64

	recheck     = make(chan struct{}, 1)
	lastSuspect atomic.Int64
)

// Suspect asks Monitor to test the proxy now: a connection to it, or a test of
// the saved setting, failed while the status says it works.
func Suspect() {
	if GetStatus().State != "ok" {
		return
	}
	now := time.Now().UnixNano()
	last := lastSuspect.Load()
	if now-last < int64(suspectEvery) || !lastSuspect.CompareAndSwap(last, now) {
		return
	}
	select {
	case recheck <- struct{}{}:
	default:
	}
}

// GetStatus returns the current status.
func GetStatus() Status {
	statusMu.Lock()
	defer statusMu.Unlock()
	return status
}

func updateStatus(fn func(*Status)) {
	statusMu.Lock()
	prev := status
	fn(&status)
	next := status
	publish := publishStatus
	statusMu.Unlock()
	if next != prev && publish != nil {
		publish(next)
	}
}

// SettingSaved notes that the saved setting changed, so the app reads it
// again.
func SettingSaved() {
	updateStatus(func(s *Status) { s.SettingRev++ })
}

// NoteWebRTCRefused notes a recording refused because it needs WebRTC.
func NoteWebRTCRefused() {
	now := time.Now().Unix()
	webrtcRefused.Store(now)
	updateStatus(func(s *Status) {
		if s.Enabled {
			s.WebRTCRefusedAt = now
		}
	})
}

// SetPublisher passes the status to publish now and each time it changes.
func SetPublisher(publish func(Status)) {
	statusMu.Lock()
	publishStatus = publish
	st := status
	statusMu.Unlock()
	publish(st)
}

// Monitor keeps the status current: it tests the proxy each time the setting
// changes, every few minutes while it works, more often while it fails, and
// as soon as a connection to it fails.
// target is a host:port serving TLS that the test connects to. Monitor returns
// when ctx ends.
func Monitor(ctx context.Context, target string) {
	changed := make(chan struct{}, 1)
	OnChange(func(bool) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})

	wait := failingFirst
	for {
		var next time.Duration
		r := current.Load()
		full, _, ferr := r.full()
		switch {
		case !r.on:
			webrtcRefused.Store(0)
			updateStatus(func(s *Status) {
				*s = Status{State: "off", Relay: s.Relay, RelayError: s.RelayError, SettingRev: s.SettingRev}
			})
		case ferr != nil:
			updateStatus(func(s *Status) {
				s.setProxy(r)
				s.State, s.Step, s.Error = "failing", StepCredentials, errorText(ferr)
				s.CheckedAt = time.Now().Unix()
			})
			next = failingSlowest
		default:
			updateStatus(func(s *Status) {
				if !s.Enabled || s.Server != r.settings.Address() || s.Auth != r.hasLogin() {
					s.setProxy(r)
					s.State, s.Step, s.Error = "checking", "", ""
				}
			})
			res := Check(ctx, full, target)
			if ctx.Err() != nil {
				return
			}
			if current.Load() != r {
				continue // the setting changed during the test
			}
			updateStatus(func(s *Status) {
				s.setProxy(r)
				s.CheckedAt = time.Now().Unix()
				if res.OK {
					s.State, s.Step, s.Error = "ok", "", ""
				} else {
					s.State, s.Step, s.Error = "failing", res.Step, res.Error
				}
			})
			if res.OK {
				wait, next = failingFirst, healthyEvery
			} else {
				next, wait = wait, min(wait*2, failingSlowest)
			}
		}

		woke, ok := sleep(ctx, changed, recheck, next)
		if !ok {
			return
		}
		if woke {
			wait = failingFirst
		}
	}
}

// sleep waits d, or for ever when d is 0, until changed or recheck fires
// (woke) or ctx ends (!ok). A nil recheck never fires.
func sleep(ctx context.Context, changed, recheck <-chan struct{}, d time.Duration) (woke, ok bool) {
	var tick <-chan time.Time
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		tick = t.C
	}
	select {
	case <-ctx.Done():
		return false, false
	case <-changed:
		return true, true
	case <-recheck:
		return true, true
	case <-tick:
		return false, true
	}
}

func (s *Status) setProxy(r *route) {
	s.Enabled = true
	s.Server = r.settings.Address()
	s.Auth = r.hasLogin()
	s.WebRTCRefusedAt = webrtcRefused.Load()
}

// errorText is the reason behind an Unusable error.
func errorText(err error) string {
	var u *Unusable
	if errors.As(err, &u) {
		return u.Reason.Error()
	}
	return err.Error()
}
