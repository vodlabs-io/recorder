package cloud

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/streamer"
)

var bigoRoom = streamer.StreamerKey{Platform: "bigo", Username: "alice"}

func expectVerdict(t *testing.T, got, want signInVerdict, what string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: verdict %v, want %v", what, got, want)
	}
}

func TestSignInLedgerHoldsWhileALookupIsAnsweredAndAfterItFindsTheRoomLive(t *testing.T) {
	l := newSignInLedger("")
	t0 := time.Unix(1_800_000_000, 0)

	expectVerdict(t, l.ask(bigoRoom, false, false, t0), signInAllowed, "first lookup")
	expectVerdict(t, l.ask(bigoRoom, false, false, t0.Add(time.Second)), signInHeld, "while the first is awaited")

	l.answered(bigoRoom, streamer.StatusLive, t0.Add(2*time.Second))
	if !l.holding(bigoRoom, false, t0.Add(time.Minute)) {
		t.Fatal("a room just found live is not held")
	}
	expectVerdict(t, l.ask(bigoRoom, true, false, t0.Add(time.Minute)), signInHeld, "re-sign inside the hold")
	expectVerdict(t, l.ask(bigoRoom, false, false, t0.Add(signInHold+time.Second)), signInAllowed, "after the hold")
}

func TestSignInLedgerNeverLooksUpARoomBeingRecordedButLetsItsReSignsThrough(t *testing.T) {
	l := newSignInLedger("")
	t0 := time.Unix(1_800_000_000, 0)

	if !l.holding(bigoRoom, true, t0) {
		t.Fatal("a room being recorded is not held")
	}
	expectVerdict(t, l.ask(bigoRoom, false, true, t0), signInHeld, "status check while recording")
	expectVerdict(t, l.ask(bigoRoom, true, true, t0), signInAllowed, "re-sign while recording")
}

func TestSignInLedgerSpacesLookupsOfARoomThatIsNotFoundLive(t *testing.T) {
	l := newSignInLedger("")
	now := time.Unix(1_800_000_000, 0)

	// The last wait repeats.
	waits := append(slices.Clone(signInWaits), signInWaits[len(signInWaits)-1])
	for _, wait := range waits {
		expectVerdict(t, l.ask(bigoRoom, false, false, now), signInAllowed, "lookup after the wait")
		l.answered(bigoRoom, streamer.StatusOffline, now)
		expectVerdict(t, l.ask(bigoRoom, false, false, now.Add(wait-time.Second)), signInDeferred, "inside the wait")
		now = now.Add(wait)
	}

	// Finding the room live clears the misses.
	expectVerdict(t, l.ask(bigoRoom, false, false, now), signInAllowed, "after the last wait")
	l.answered(bigoRoom, streamer.StatusLive, now)
	expectVerdict(t, l.ask(bigoRoom, false, false, now.Add(signInHold)), signInAllowed, "after a live answer")
}

func TestSignInLedgerLetsAReSignSkipTheWait(t *testing.T) {
	l := newSignInLedger("")
	t0 := time.Unix(1_800_000_000, 0)

	l.ask(bigoRoom, false, false, t0)
	l.answered(bigoRoom, streamer.StatusRestricted, t0)
	expectVerdict(t, l.ask(bigoRoom, false, false, t0.Add(signInHold)), signInDeferred, "status check")
	expectVerdict(t, l.ask(bigoRoom, true, true, t0.Add(signInHold-time.Second)), signInHeld, "re-sign inside the hold")
	expectVerdict(t, l.ask(bigoRoom, true, true, t0.Add(signInHold)), signInAllowed, "re-sign")
}

func TestSignInLedgerStartsAfreshWhenTheBroadcastEnds(t *testing.T) {
	l := newSignInLedger("")
	t0 := time.Unix(1_800_000_000, 0)

	l.ask(bigoRoom, false, false, t0)
	l.answered(bigoRoom, streamer.StatusOffline, t0)

	// The service echoing the lookup's own offline answer is not an end.
	l.ended(bigoRoom, t0.Add(signInEcho-time.Second))
	expectVerdict(t, l.ask(bigoRoom, false, false, t0.Add(signInEcho)), signInDeferred, "after the echo")

	l.ended(bigoRoom, t0.Add(2*signInEcho))
	expectVerdict(t, l.ask(bigoRoom, false, false, t0.Add(2*signInEcho)), signInAllowed, "after the broadcast ended")
}

func TestSignInBudgetBoundsEveryWindowAndSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), signInLedgerFile)
	l := newSignInLedger(path)
	t0 := time.Unix(1_800_000_000, 0)

	for i := range signInBudget {
		key := streamer.StreamerKey{Platform: "bigo", Username: string(rune('a'+i%26)) + string(rune('a'+i/26))}
		expectVerdict(t, l.ask(key, false, false, t0.Add(time.Duration(i)*time.Minute)), signInAllowed, "inside the budget")
	}
	if err := l.takeSaveErr(); err != nil {
		t.Fatalf("save: %v", err)
	}
	other := streamer.StreamerKey{Platform: "bigo", Username: "zed"}
	expectVerdict(t, l.ask(other, false, false, t0.Add(time.Hour)), signInDeferred, "with the budget spent")
	if l.left("tiktok", t0) != signInBudget {
		t.Fatal("one platform's spend counted against another")
	}

	restarted := newSignInLedger(path)
	expectVerdict(t, restarted.ask(other, false, false, t0.Add(time.Hour)), signInDeferred, "after a restart")
	if got, want := restarted.refills("bigo"), t0.Add(signInBudgetWindow); !got.Equal(want) {
		t.Fatalf("refills at %v, want %v", got, want)
	}
	expectVerdict(t, restarted.ask(other, false, false, t0.Add(signInBudgetWindow)), signInAllowed, "once the first spend ages out")
}
