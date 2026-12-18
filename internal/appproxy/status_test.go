package appproxy

import (
	"context"
	"testing"
	"time"
)

// resetStatus puts the status back to off after a test.
func resetStatus(t *testing.T) {
	t.Helper()
	lastSuspect.Store(0)
	t.Cleanup(func() {
		statusMu.Lock()
		status = Status{State: "off"}
		statusMu.Unlock()
		lastSuspect.Store(0)
		select {
		case <-recheck:
		default:
		}
	})
}

func waitState(t *testing.T, want string, within time.Duration) Status {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		st := GetStatus()
		if st.State == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("state %q after %v, want %q (%+v)", st.State, within, want, st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMonitorTestsAgainWhenAConnectionToTheProxyFails(t *testing.T) {
	off(t)
	resetStatus(t)
	proxy := newSOCKSServer(t, "alice", "secret")
	tgt := tlsTarget(t, proxy)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { Monitor(ctx, tgt); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	Apply(proxy.settings(), nil)
	waitState(t, "ok", 5*time.Second)

	proxy.ln.Close()
	if _, err := Dial(context.Background(), "tcp", proxy.addr()); err == nil {
		t.Fatal("a connection to the stopped proxy worked")
	}
	// Well before the next scheduled test, healthyEvery away.
	if st := waitState(t, "failing", 5*time.Second); st.Step != StepServer {
		t.Fatalf("failing at step %q, want %q", st.Step, StepServer)
	}
}

func TestSettingRevOutlivesTheProxyTurningOff(t *testing.T) {
	off(t)
	resetStatus(t)
	proxy := newSOCKSServer(t, "alice", "secret")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { Monitor(ctx, tlsTarget(t, proxy)); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	Apply(proxy.settings(), nil)
	SettingSaved()
	waitState(t, "ok", 5*time.Second)
	SettingSaved()
	Apply(Settings{}, nil)
	if st := waitState(t, "off", 5*time.Second); st.SettingRev != 2 {
		t.Fatalf("setting_rev %d once off, want 2", st.SettingRev)
	}
	SettingSaved()
	if st := GetStatus(); st.SettingRev != 3 {
		t.Fatalf("setting_rev %d after a save while off, want 3", st.SettingRev)
	}
}

func TestSuspectAsksOnlyWhileTheProxyWorks(t *testing.T) {
	resetStatus(t)
	pending := func() bool {
		select {
		case <-recheck:
			return true
		default:
			return false
		}
	}

	updateStatus(func(s *Status) { s.State = "failing" })
	Suspect()
	if pending() {
		t.Fatal("asked for a test while the proxy is already failing")
	}

	updateStatus(func(s *Status) { s.State = "ok" })
	Suspect()
	if !pending() {
		t.Fatal("no test asked for while the proxy works")
	}
	Suspect()
	if pending() {
		t.Fatalf("asked again within %v", suspectEvery)
	}
}
