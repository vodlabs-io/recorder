package cloud

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/stream"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
	"github.com/vodlabs-io/recorder/internal/vlstate"
	"github.com/zalando/go-keyring"
)

// newSignInClient returns a client holding a login for platform, whose
// sessions are what recording reports.
func newSignInClient(t *testing.T, platform string, recording *bool) *Client {
	t.Helper()
	keyring.MockInit()
	cookies := platformauth.NewStore(platformauth.WithFilePath(filepath.Join(t.TempDir(), "cookies.json")))
	if err := cookies.Set(platformauth.Session{
		Platform: platform,
		Cookies:  []platformauth.Cookie{{Name: "yyuid", Value: "test"}},
		Healthy:  true,
	}); err != nil {
		t.Fatalf("seed cookie store: %v", err)
	}
	logger, err := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "off", Level: "error"}, "test")
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	old := restrictedRecheckDelays
	restrictedRecheckDelays = []time.Duration{time.Hour} // none fires during a test
	t.Cleanup(func() { restrictedRecheckDelays = old })

	nc, kv := newTestKV(t)
	c := &Client{
		cookies:         cookies,
		kv:              kv,
		store:           vlstate.NewStore(kv),
		logger:          logger,
		localNC:         nc,
		statusReqCh:     make(chan streamer.StreamerRef, 64),
		StatusReqPriCh:  make(chan streamer.StreamerRef, 64),
		authStatusReqCh: make(chan streamer.StreamerRef, 64),
		StreamerCh:      make(chan streamer.StreamerState, 64),
		sweep:           newLoginSweep(),
	}
	c.SetSessionActive(func(streamer.StreamerKey) bool { return *recording })
	return c
}

func room(platform string, status streamer.LiveStatus, streams int) streamer.StreamerState {
	str := streamer.StreamerState{
		StreamerRef: streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: platform, Username: "alice"}},
		Status:      status,
	}
	for range streams {
		str.Streams = append(str.Streams, stream.Stream{URL: "https://edge.example/list.m3u8", QualityID: "live"})
	}
	return str
}

func pending[T any](ch chan T) int { return len(ch) }

func TestLivePushForARoomBeingRecordedIsNotReFetched(t *testing.T) {
	ctx := context.Background()
	recording := true
	c := newSignInClient(t, "bigo", &recording)

	c.handleStatusUpdate(ctx, room("bigo", streamer.StatusLive, 0))
	if n := pending(c.StatusReqPriCh); n != 0 {
		t.Fatalf("queued %d re-fetches of a room being recorded", n)
	}
	select {
	case got := <-c.StreamerCh:
		if got.Status != streamer.StatusLive {
			t.Fatalf("dispatched %s, want the live update for its metadata", got.Status)
		}
	default:
		t.Fatal("the update did not reach the session")
	}

	// A platform whose lookups are not scarce is re-fetched as before.
	c.handleStatusUpdate(ctx, room("tiktok", streamer.StatusLive, 0))
	if n := pending(c.StatusReqPriCh); n != 1 {
		t.Fatalf("queued %d re-fetches on an ordinary platform, want 1", n)
	}
}

func TestRestrictedReadingOfARoomBeingRecordedIsDropped(t *testing.T) {
	ctx := context.Background()
	recording := true
	c := newSignInClient(t, "bigo", &recording)

	c.handleFetchResult(ctx, room("bigo", streamer.StatusRestricted, 0), kindStatus)
	if n := pending(c.authStatusReqCh) + pending(c.StreamerCh); n != 0 {
		t.Fatalf("a restricted status check of a room being recorded escalated or dispatched (%d)", n)
	}

	// A re-sign the session asked for is looked up signed in.
	c.handleFetchResult(ctx, room("bigo", streamer.StatusRestricted, 0), kindStream)
	if n := pending(c.authStatusReqCh); n != 1 {
		t.Fatalf("re-sign escalated %d times, want 1", n)
	}
	if n := pending(c.StreamerCh); n != 0 {
		t.Fatal("the restricted re-sign reached the session")
	}
}

func TestDeferredLookupReportsTheWall(t *testing.T) {
	ctx := context.Background()
	recording := false
	c := newSignInClient(t, "bigo", &recording)
	l := c.signInLedger()
	key := room("bigo", streamer.StatusRestricted, 0).StreamerKey
	l.ask(key, false, false, l.now())
	l.answered(key, streamer.StatusOffline, l.now())

	c.handleFetchResult(ctx, room("bigo", streamer.StatusRestricted, 0), kindStatus)
	if n := pending(c.authStatusReqCh); n != 0 {
		t.Fatal("escalated inside the wait")
	}
	select {
	case got := <-c.StreamerCh:
		if got.Status != streamer.StatusRestricted {
			t.Fatalf("dispatched %s, want restricted", got.Status)
		}
	default:
		t.Fatal("a deferred lookup left the wall unreported")
	}
}

func TestNoSignedInLookupWithALoginThePlatformTurnedAway(t *testing.T) {
	ctx := context.Background()
	recording := false
	c := newSignInClient(t, "bigo", &recording)
	if err := c.cookies.SetHealth("bigo", false, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	c.handleStatusUpdate(ctx, room("bigo", streamer.StatusRestricted, 0))
	if n := pending(c.authStatusReqCh); n != 0 {
		t.Fatal("looked up with a login the platform turned away")
	}
	if n := pending(c.StatusReqPriCh); n != 1 {
		t.Fatal("the room was not re-checked plainly")
	}
}

// bigoSim plays the service and the platform for one room, as a user's logs
// showed them: the service announces the room live without a stream, and again
// on its next poll after a signed-in check; a plain check from the recorder reads
// it restricted; a signed-in check finds the stream and the service announces
// the room once more; and a signed-in check soon after another gets the first
// one's answer without a stream.
type bigoSim struct {
	t           *testing.T
	c           *Client
	platform    string
	now         time.Time
	lookups     int                 // signed-in lookups the platform saw
	plain       streamer.LiveStatus // what a plain check from the recorder reads
	live        bool                // the login reads the room live; else offline
	lastAuthed  time.Time
	authedWrote bool // the next poll announces the room again
	recording   bool
	starting    bool // a session was handed a stream and is coming up
	diskFull    bool // no session starts, whatever stream it is handed
	plainChecks int  // plain checks the recorder made
	echoes      []streamer.StreamerState
}

func newBigoSim(t *testing.T, platform string) *bigoSim {
	s := &bigoSim{t: t, platform: platform, now: time.Unix(1_800_000_000, 0), plain: streamer.StatusOffline}
	s.c = newSignInClient(t, platform, &s.recording)
	s.c.signInLedger().now = func() time.Time { return s.now }
	s.c.SetCanStart(func(context.Context, streamer.StreamerKey) bool { return !s.diskFull })
	return s
}

func (s *bigoSim) push(status streamer.LiveStatus) {
	s.c.handleStatusUpdate(context.Background(), room(s.platform, status, 0))
	s.drain()
}

func (s *bigoSim) reSign() {
	s.c.handleFetchResult(context.Background(), room(s.platform, streamer.StatusRestricted, 0), kindStream)
	s.drain()
}

// drain answers everything the client queued until it is quiet. A session handed
// a stream registers only after the service's announcement of the same lookup
// has been handled, the order the logs show.
func (s *bigoSim) drain() {
	ctx := context.Background()
	for {
		select {
		case id := <-s.c.StatusReqPriCh:
			s.plainChecks++
			s.c.handleFetchResult(ctx, room(id.Platform, s.plain, 0), kindStatus)
		case id := <-s.c.authStatusReqCh:
			s.c.handleFetchResult(ctx, s.signedIn(id), kindAuthed)
		case str := <-s.c.StreamerCh:
			if str.Status == streamer.StatusLive && len(str.Streams) > 0 && !s.recording && !s.diskFull && !s.c.recordOff(str.StreamerRef) {
				s.starting = true
			}
		case <-s.c.statusReqCh:
		default:
			if len(s.echoes) > 0 {
				echo := s.echoes[0]
				s.echoes = s.echoes[1:]
				s.c.handleStatusUpdate(ctx, echo)
				continue
			}
			if s.starting {
				s.starting, s.recording = false, true
			}
			return
		}
	}
}

func (s *bigoSim) signedIn(id streamer.StreamerRef) streamer.StreamerState {
	if s.now.Sub(s.lastAuthed) < 90*time.Second {
		return room(id.Platform, streamer.StatusLive, 0) // the recent answer, without its stream
	}
	s.lookups++
	s.lastAuthed = s.now
	s.authedWrote = true
	if !s.live {
		s.echoes = append(s.echoes, room(id.Platform, streamer.StatusOffline, 0))
		return room(id.Platform, streamer.StatusOffline, 0)
	}
	s.echoes = append(s.echoes, room(id.Platform, streamer.StatusLive, 0))
	return room(id.Platform, streamer.StatusLive, 1)
}

// broadcast runs a three-hour broadcast polled every four minutes, whose
// recording asks for a fresh stream URL once an hour, and returns the signed-in
// lookups it cost.
func (s *bigoSim) broadcast() int {
	s.live, s.plain = true, streamer.StatusRestricted
	s.push(streamer.StatusLive)
	for minute := 1; minute < 180; minute++ {
		s.now = s.now.Add(time.Minute)
		if minute%4 == 0 && s.authedWrote {
			s.authedWrote = false
			s.push(streamer.StatusLive)
		}
		if minute%60 == 30 && s.recording {
			s.reSign()
		}
	}
	s.now = s.now.Add(time.Minute)
	s.live, s.plain, s.recording = false, streamer.StatusOffline, false
	s.push(streamer.StatusOffline)
	return s.lookups
}

// unseenRoom runs a day of a room the service and plain checks read
// restricted, announced every half hour, that the login reads offline, and
// returns the signed-in lookups it cost.
func (s *bigoSim) unseenRoom() int {
	s.plain = streamer.StatusRestricted
	for range 48 {
		s.push(streamer.StatusRestricted)
		s.now = s.now.Add(30 * time.Minute)
	}
	return s.lookups
}

// liveDay runs a day of a live room that no session records, announced every
// five minutes, and returns the signed-in lookups it cost.
func (s *bigoSim) liveDay() int {
	s.live, s.plain = true, streamer.StatusRestricted
	for range 24 * 12 {
		s.push(streamer.StatusLive)
		s.now = s.now.Add(5 * time.Minute)
	}
	return s.lookups
}

// withStreamersFile gives c a streamers.toml with this content.
func withStreamersFile(t *testing.T, c *Client, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "streamers.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	sf, err := vlconfig.NewStreamersFile(path)
	if err != nil {
		t.Fatal(err)
	}
	c.streamersFile = sf
}

// recordOffTOML tracks the test room with recording switched off.
const recordOffTOML = `
[streamers]
bigo = ["alice"]

[[rules]]
record = false
bigo = ["alice"]
`

func docStatus(t *testing.T, c *Client) vlstate.StreamerDoc {
	t.Helper()
	doc, err := vlstate.GetStreamerDoc(context.Background(), c.kv, room("bigo", streamer.StatusLive, 0).StreamerKey)
	if err != nil {
		t.Fatalf("read the room's doc: %v", err)
	}
	return doc
}

// withoutLedger runs f for a platform whose lookups the ledger does not keep.
func withoutLedger(t *testing.T, f func() int) int {
	delete(signInScarce, "bigo")
	defer func() { signInScarce["bigo"] = true }()
	return f()
}

func TestSignedInLookupsPerBroadcast(t *testing.T) {
	before := withoutLedger(t, newBigoSim(t, "bigo").broadcast)
	after := newBigoSim(t, "bigo").broadcast()
	t.Logf("signed-in lookups for a 3 h broadcast: %d without the ledger, %d with it", before, after)
	if after != 4 {
		t.Fatalf("a 3 h broadcast with three re-signs cost %d signed-in lookups, want 1 to start it and 1 per re-sign", after)
	}

	before = withoutLedger(t, newBigoSim(t, "bigo").unseenRoom)
	after = newBigoSim(t, "bigo").unseenRoom()
	t.Logf("signed-in lookups for a day of a room the login reads offline: %d without the ledger, %d with it", before, after)
	if after > 10 {
		t.Fatalf("a day of a room the login reads offline cost %d signed-in lookups, want at most 10", after)
	}
}

func TestNoLookupForARoomSetNotToRecord(t *testing.T) {
	ctx := context.Background()
	s := newBigoSim(t, "bigo")
	withStreamersFile(t, s.c, recordOffTOML)

	if got := s.liveDay(); got != 0 {
		t.Errorf("a day of a live room with recording off cost %d signed-in lookups, want 0", got)
	}
	if s.plainChecks != 0 {
		t.Errorf("a day of a live room with recording off cost %d plain checks, want 0", s.plainChecks)
	}
	if got := docStatus(t, s.c).Status; got != streamer.StatusLive {
		t.Errorf("the room shows %s, want the announced live", got)
	}

	// A plain check that something else asked for changes neither.
	s.c.handleFetchResult(ctx, room("bigo", streamer.StatusRestricted, 0), kindStatus)
	s.drain()
	if s.lookups != 0 {
		t.Errorf("a restricted plain check cost %d signed-in lookups, want 0", s.lookups)
	}
	if got := docStatus(t, s.c).Status; got != streamer.StatusLive {
		t.Errorf("the room shows %s after a restricted plain check, want the announced live", got)
	}
	if _, ok := s.c.restricted.next(room("bigo", streamer.StatusLive, 0).StreamerRef); !ok {
		t.Error("a plain re-check of a room set not to record is waiting")
	}

	// What the service announces is what the room shows.
	s.push(streamer.StatusRestricted)
	if got := docStatus(t, s.c).Status; got != streamer.StatusRestricted {
		t.Errorf("the room shows %s, want the announced restricted", got)
	}
	s.push(streamer.StatusOffline)
	if got := docStatus(t, s.c).Status; got != streamer.StatusOffline {
		t.Errorf("the room shows %s, want the announced offline", got)
	}
	if s.lookups+s.plainChecks != 0 {
		t.Errorf("announcements cost %d signed-in lookups and %d plain checks, want none", s.lookups, s.plainChecks)
	}
}

func TestRecordingSwitchedOnMidBroadcastGetsItsLookup(t *testing.T) {
	s := newBigoSim(t, "bigo")
	withStreamersFile(t, s.c, recordOffTOML)
	s.liveDay()

	withStreamersFile(t, s.c, "[streamers]\nbigo = [\"alice\"]\n")
	s.push(streamer.StatusLive)
	if s.lookups != 1 || !s.recording {
		t.Fatalf("the next announcement cost %d signed-in lookups (recording %v), want 1 and a recording", s.lookups, s.recording)
	}
}

func TestOneShotGetsItsLookup(t *testing.T) {
	s := newBigoSim(t, "bigo")
	withStreamersFile(t, s.c, "")
	key := room("bigo", streamer.StatusLive, 0).StreamerKey
	if _, err := s.c.kv.PutString(context.Background(), key.KVKey()+".monitor", "false"); err != nil {
		t.Fatal(err)
	}
	if !vlstate.IsOneShot(context.Background(), s.c.kv, key) {
		t.Fatal("the room is not a one-shot")
	}
	s.live, s.plain = true, streamer.StatusRestricted
	s.diskFull = true
	s.push(streamer.StatusLive)
	if s.lookups != 1 {
		t.Fatalf("a one-shot with no space to record cost %d signed-in lookups, want the 1 that shows its row", s.lookups)
	}
	s.diskFull = false
	s.lookups, s.now = 0, s.now.Add(5*time.Minute)
	s.push(streamer.StatusLive)
	if s.lookups != 1 || !s.recording {
		t.Fatalf("a one-shot cost %d signed-in lookups (recording %v), want 1 and a recording", s.lookups, s.recording)
	}
}

func TestReSignOfARunningRecordingGetsItsLookup(t *testing.T) {
	s := newBigoSim(t, "bigo")
	withStreamersFile(t, s.c, recordOffTOML)
	s.live, s.recording = true, true
	s.diskFull = true
	s.reSign()
	if s.lookups != 1 {
		t.Fatalf("a running recording's re-sign cost %d signed-in lookups, want 1", s.lookups)
	}
}

func TestNoLookupWhileTheDiskIsFull(t *testing.T) {
	ctx := context.Background()
	s := newBigoSim(t, "bigo")
	withStreamersFile(t, s.c, "[streamers]\nbigo = [\"alice\"]\n")
	s.c.store.SetStatus(ctx, room("bigo", streamer.StatusOffline, 0), true)
	id := room("bigo", streamer.StatusLive, 0).StreamerRef
	s.diskFull = true

	if got := s.liveDay(); got != 0 {
		t.Errorf("a day of a live room with no space to record cost %d signed-in lookups, want 0", got)
	}
	if doc := docStatus(t, s.c); doc.Status != streamer.StatusLive || doc.Activity != "blocked_no_space" {
		t.Errorf("the room shows %s, %s; want live, blocked_no_space", doc.Status, doc.Activity)
	}

	// The wait for space asks nobody while the disk is full, and once there is
	// room the recording starts without a further announcement.
	s.c.recheckSpace(ctx, id)
	s.drain()
	if s.lookups+s.plainChecks != 0 {
		t.Errorf("waiting for space cost %d signed-in lookups and %d plain checks, want none", s.lookups, s.plainChecks)
	}
	s.diskFull = false
	s.c.recheckSpace(ctx, id)
	s.drain()
	if s.lookups != 1 || !s.recording {
		t.Errorf("space for the recording cost %d signed-in lookups (recording %v), want 1 and a recording", s.lookups, s.recording)
	}
}

func TestWaitForSpaceEndsWithTheBroadcast(t *testing.T) {
	ctx := context.Background()
	s := newBigoSim(t, "bigo")
	s.c.store.SetStatus(ctx, room("bigo", streamer.StatusOffline, 0), true)
	s.diskFull = true
	s.push(streamer.StatusLive)
	s.push(streamer.StatusOffline)

	s.diskFull = false
	s.c.recheckSpace(ctx, room("bigo", streamer.StatusLive, 0).StreamerRef)
	s.drain()
	if s.lookups+s.plainChecks != 0 {
		t.Errorf("a room that went offline cost %d signed-in lookups and %d plain checks, want none", s.lookups, s.plainChecks)
	}
	if doc := docStatus(t, s.c); doc.Activity == "blocked_no_space" {
		t.Error("the offline room still shows as blocked for want of space")
	}
}
