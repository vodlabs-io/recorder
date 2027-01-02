package sharing

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/cloud"
	"github.com/vodlabs-io/recorder/internal/processing"
	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vodindex"
	"github.com/vodlabs-io/recorder/internal/vodmeta"
)

// fakeBackend answers the share API the way the backend does, in memory.
type fakeBackend struct {
	mu         sync.Mutex
	signedIn   []string
	generation int64
	held       map[string]int64 // id → generation it was last reported in
	manifests  map[string]manifestBody
	media      map[string]string // id/kind → query
	refuse     map[string]string // id → reason
	bodies     []string          // every request body, to check what left
	calls      []string
	offCalls   int
	forbid     string // answer every call 403 with this code
	// The cloud connection upload jobs arrive on (upload.go).
	serving   int // Serve calls not stopped
	handle    func(cloud.Inbound)
	ready     func(uint64)
	published []outbound
	offline   bool // Publish fails
}

func (b *fakeBackend) Serve(subject string, handle func(cloud.Inbound), ready func(uint64)) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if subject != workSubject {
		panic("served " + subject)
	}
	b.serving++
	b.handle, b.ready = handle, ready
	var stopped bool
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if !stopped {
			stopped = true
			b.serving--
		}
	}
}

func (b *fakeBackend) Publish(subject string, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.offline {
		return cloud.ErrNotConnected
	}
	b.published = append(b.published, outbound{subject, data})
	return nil
}

func (b *fakeBackend) ClientID() string { return "REC1" }

func newFakeBackend() *fakeBackend {
	return &fakeBackend{held: map[string]int64{}, manifests: map[string]manifestBody{},
		media: map[string]string{}, refuse: map[string]string{}}
}

func (b *fakeBackend) DoSigned(_ context.Context, method, endpoint, _ string, body []byte, out any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, method+" "+strings.SplitN(endpoint, "?", 2)[0])
	b.bodies = append(b.bodies, endpoint+" "+string(body))
	if b.forbid != "" {
		return &cloud.APIError{Status: http.StatusForbidden, Code: b.forbid}
	}
	answer := func(v any) error {
		if out == nil {
			return nil
		}
		raw, _ := json.Marshal(v)
		return json.Unmarshal(raw, out)
	}
	switch {
	case endpoint == endpointRules:
		return answer(map[string]any{"platforms": []string{"twitch", "tiktok", "x"},
			"signed_in_platforms": b.signedIn, "max_upserts": 2, "max_removes": 1000, "max_files": 64,
			"max_image_bytes": 2 << 20})
	case endpoint == endpointSync:
		var req syncRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return err
		}
		if !req.Sharing {
			b.offCalls++
			n := len(b.held)
			b.held = map[string]int64{}
			return answer(map[string]any{"sharing": false, "withdrawn": n})
		}
		if req.Generation < b.generation {
			raw, _ := json.Marshal(map[string]any{"error": "stale_generation", "generation": b.generation})
			return &cloud.APIError{Status: http.StatusConflict, Code: "stale_generation", Body: raw}
		}
		b.generation = req.Generation
		for _, id := range req.Remove {
			delete(b.held, id)
		}
		var results []syncOutcome
		for _, v := range req.Upsert {
			refs := make([]FileRef, len(v.Files))
			for i, f := range v.Files {
				refs[i] = FileRef{f.Role, f.Size, f.SHA256}
			}
			if id, err := ContentID(refs); err != nil || id != v.ID {
				results = append(results, syncOutcome{ID: v.ID, Status: OutcomeRefused, Reason: "invalid"})
				continue
			}
			if r := b.refuse[v.ID]; r != "" {
				delete(b.held, v.ID)
				results = append(results, syncOutcome{ID: v.ID, Status: OutcomeRefused, Reason: r})
				continue
			}
			b.held[v.ID] = req.Generation
			o := syncOutcome{ID: v.ID, Status: OutcomePending}
			for _, f := range v.Files {
				if _, ok := b.manifests[f.SHA256]; !ok {
					o.Need = append(o.Need, needManifestPrefix+f.SHA256)
				}
			}
			if _, ok := b.media[v.ID+"/poster"]; !ok {
				o.Need = append(o.Need, needPoster)
			}
			if _, ok := b.media[v.ID+"/storyboard"]; !ok {
				o.Need = append(o.Need, needStoryboard)
			}
			if len(o.Need) == 0 {
				o.Status = OutcomeListed
			}
			results = append(results, o)
		}
		if req.Complete {
			for id, g := range b.held {
				if g < req.Generation {
					delete(b.held, id)
				}
			}
		}
		var ids []string
		for id := range b.held {
			ids = append(ids, id)
		}
		inSync := req.Digest != "" && req.Digest == Digest(ids)
		return answer(syncResponse{Sharing: true, Generation: req.Generation, Results: results,
			InSync: inSync, NeedFull: req.Digest != "" && !inSync})
	case strings.HasPrefix(endpoint, endpointManifests):
		var m manifestBody
		if err := json.Unmarshal(body, &m); err != nil {
			return err
		}
		pieces, err := base64.StdEncoding.DecodeString(m.Pieces)
		if err != nil || int64(len(pieces)) != PieceCount(m.Size, m.PieceSize)*32 || !ValidHash(m.BTRoot) {
			return &cloud.APIError{Status: http.StatusBadRequest, Code: "invalid_request"}
		}
		b.manifests[strings.TrimPrefix(endpoint, endpointManifests)] = m
		return nil
	case strings.HasPrefix(endpoint, endpointVODs):
		u, _ := url.Parse(endpoint)
		parts := strings.Split(strings.TrimPrefix(u.Path, endpointVODs), "/")
		if _, _, err := image.DecodeConfig(bytes.NewReader(body)); err != nil {
			return &cloud.APIError{Status: http.StatusBadRequest, Code: "invalid_image"}
		}
		b.media[parts[0]+"/"+parts[2]] = u.RawQuery
		return nil
	}
	return errors.New("unexpected " + endpoint)
}

func (b *fakeBackend) heldIDs() map[string]bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]bool{}
	for id := range b.held {
		out[id] = true
	}
	return out
}

func (b *fakeBackend) reset() {
	b.mu.Lock()
	b.calls, b.bodies = nil, nil
	b.mu.Unlock()
}

type linked bool

func (l linked) Linked() bool { return bool(l) }

// archive is a VOD Archive on disk.
type archive struct {
	t       *testing.T
	root    string
	offline []string
}

func (a *archive) List(ctx context.Context) vodindex.Result {
	res := vodindex.Scan(ctx, []string{a.root}, nil)
	res.UnavailableRoots = a.offline
	return res
}

type vodSpec struct {
	platform, username, session string
	start                       time.Time
	access                      string // "" leaves it out of vod.json
	adult                       bool
	sizes                       []int
	noManifest                  bool
}

func jpegBytes(t *testing.T, w, h int) []byte {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// add writes a finished session folder: its videos, vod.json, metadata.json
// and the first file's previews.
func (a *archive) add(spec vodSpec) string {
	t := a.t
	dir := filepath.Join(a.root, spec.platform, spec.username, spec.session)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(int64(len(spec.session)) + spec.start.Unix()))
	m := recording.Manifest{Platform: spec.platform, Username: spec.username, SessionID: spec.session,
		Writer: "fmp4", Start: spec.start, End: spec.start.Add(time.Hour), DurationSec: 3600, Access: spec.access}
	for i, size := range spec.sizes {
		name := "vod.mp4"
		if len(spec.sizes) > 1 {
			name = "vod" + string(rune('1'+i)) + ".mp4"
		}
		data := make([]byte, size)
		rng.Read(data)
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
		m.Files = append(m.Files, recording.ManifestFile{Name: name, Bytes: int64(size),
			Start: spec.start, End: spec.start.Add(time.Hour), DurationSec: 3600})
		m.TotalBytes += int64(size)
		if i > 0 {
			continue
		}
		pdir := filepath.Join(dir, processing.PartPreviewsDir(name))
		os.MkdirAll(pdir, 0o755)
		os.WriteFile(filepath.Join(dir, processing.ThumbnailName(name)), jpegBytes(t, 480, 270), 0o644)
		os.WriteFile(filepath.Join(dir, processing.ScrubStripName(name)), jpegBytes(t, 8*160, 6*90), 0o644)
		pm := processing.PreviewsManifest{Version: 1, Width: 1920, Height: 1080, Tile: [2]int{160, 90},
			Scrub: processing.Scrub{Cols: 8, Count: 48}, Codec: "h264", FrameRate: 30}
		for k := range 48 {
			pm.Scrub.TimesMs = append(pm.Scrub.TimesMs, int64(k*75000+1000))
		}
		raw, _ := json.Marshal(pm)
		os.WriteFile(filepath.Join(dir, processing.PreviewsManifestName(name)), raw, 0o644)
	}
	if !spec.noManifest {
		if err := recording.WriteManifest(dir, m); err != nil {
			t.Fatal(err)
		}
	}
	doc := vodmeta.Document{Platform: spec.platform, Username: spec.username, SessionID: spec.session,
		Observations: []vodmeta.Observation{{At: spec.start,
			LiveMetadata: streamer.LiveMetadata{Title: "a stream", Category: "Just Chatting", Adult: spec.adult}}}}
	if err := vodmeta.Write(dir, doc); err != nil {
		t.Fatal(err)
	}
	return dir
}

func newTestService(t *testing.T, b *fakeBackend, a *archive, account Account) *Service {
	t.Helper()
	s, err := New(b, account, a, Options{Dir: t.TempDir(), HasLogin: func(p string) bool { return p == "tiktok" }})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var t0 = time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC)

func TestSharingOffSendsNothing(t *testing.T) {
	b, a := newFakeBackend(), &archive{t: t, root: t.TempDir()}
	a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out", sizes: []int{5000}})
	s := newTestService(t, b, a, linked(true))
	if err := s.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(b.calls) != 0 {
		t.Fatalf("sharing is off, yet calls went out: %v", b.calls)
	}
}

func TestShareSyncUploadAndWithdraw(t *testing.T) {
	ctx := context.Background()
	b, a := newFakeBackend(), &archive{t: t, root: t.TempDir()}
	shared := a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out",
		sizes: []int{70_000, 20_000}})
	a.add(vodSpec{platform: "twitch", username: "two", session: "s2", start: t0.Add(time.Hour), access: "signed_out", sizes: []int{9_000}})
	// Not shared, each for its own reason; nothing about them may leave.
	a.add(vodSpec{platform: "twitch", username: "adultstream", session: "s3", start: t0, access: "signed_out", adult: true, sizes: []int{1000}})
	a.add(vodSpec{platform: "chaturbate", username: "cam", session: "s4", start: t0, access: "signed_out", sizes: []int{1000}})
	a.add(vodSpec{platform: "x", username: "signedin", session: "s5", start: t0, access: "signed_in", sizes: []int{1000}})
	a.add(vodSpec{platform: "tiktok", username: "older", session: "s6", start: t0, sizes: []int{1000}}) // a login is configured
	a.add(vodSpec{platform: "twitch", username: "nomanifest", session: "s7", start: t0, sizes: []int{1000}, noManifest: true})
	a.add(vodSpec{platform: "twitch", username: "excluded", session: "s8", start: t0, access: "signed_out", sizes: []int{1000}})
	a.add(vodSpec{platform: "twitch", username: "paid", session: "s9", start: t0, access: "paid", sizes: []int{1000}})

	s := newTestService(t, b, a, linked(true))
	if err := s.Exclude(Exclusion{Kind: ExcludeStreamer, Platform: "twitch", Username: "@Excluded"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	held := b.heldIDs()
	if len(held) != 2 {
		t.Fatalf("backend holds %d VODs, want 2", len(held))
	}
	all := strings.Join(b.bodies, "\n")
	for _, secret := range []string{a.root, "adultstream", "chaturbate", "signedin", "older", "nomanifest", "excluded", "paid", "s1", "session.log"} {
		if strings.Contains(all, secret) {
			t.Errorf("%q left the Recorder", secret)
		}
	}
	if len(b.manifests) != 3 {
		t.Errorf("%d manifests uploaded, want one per file (3)", len(b.manifests))
	}
	for id := range held {
		if _, ok := b.media[id+"/poster"]; !ok {
			t.Errorf("no poster for %s", id)
		}
		q, ok := b.media[id+"/storyboard"]
		if !ok || !strings.Contains(q, "cols=8") || !strings.Contains(q, "rows=6") || !strings.Contains(q, "tile_w=160") {
			t.Errorf("storyboard for %s: %q", id, q)
		}
	}
	st, vods := s.Status(true)
	if !st.Linked || !st.Enabled || st.ConfirmedAt.IsZero() || st.Counts[OutcomePending] != 2 {
		t.Errorf("status %+v", st)
	}
	reasons := map[string]string{}
	for _, v := range vods {
		reasons[v.Username] = v.Reason
	}
	for user, want := range map[string]string{"adultstream": ReasonAdult, "cam": ReasonPlatform,
		"signedin": ReasonAccess, "older": ReasonAccess, "nomanifest": ReasonNoManifest,
		"excluded": ReasonExcluded, "paid": ReasonAccess} {
		if reasons[user] != want {
			t.Errorf("%s: reason %q, want %q", user, reasons[user], want)
		}
	}

	// A second pass has nothing to say.
	b.reset()
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.calls) != 0 {
		t.Fatalf("an unchanged archive made calls: %v", b.calls)
	}

	// Deleting a VOD withdraws it; the other stays.
	if err := os.RemoveAll(shared); err != nil {
		t.Fatal(err)
	}
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.heldIDs()) != 1 {
		t.Fatalf("backend holds %d after a delete, want 1", len(b.heldIDs()))
	}

	// Turning Sharing off withdraws the rest, once.
	if err := s.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if b.offCalls != 1 || len(b.heldIDs()) != 0 {
		t.Fatalf("off calls %d, held %d", b.offCalls, len(b.heldIDs()))
	}
}

func TestOfflineFolderWithdrawsItsVODs(t *testing.T) {
	ctx := context.Background()
	b := newFakeBackend()
	a := &archive{t: t, root: t.TempDir()}
	a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out", sizes: []int{3000}})
	s := newTestService(t, b, a, linked(true))
	s.SetEnabled(true)
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	shared := b.heldIDs()
	if len(shared) != 1 {
		t.Fatalf("backend holds %d, want 1", len(shared))
	}
	// The disk goes away: its VOD is withdrawn, through a full sync too.
	root := a.root
	a.root = t.TempDir()
	a.offline = []string{root}
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.heldIDs()) != 0 {
		t.Fatal("a VOD in a folder out of reach is still shared")
	}
	s.mu.Lock()
	s.st.NeedFull = true
	s.mu.Unlock()
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.heldIDs()) != 0 {
		t.Fatal("a full sync shared a VOD in a folder out of reach")
	}
	// Back again, it is shared again without hashing it anew.
	a.root, a.offline = root, nil
	before := len(s.st.Files)
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	for id := range shared {
		if !b.heldIDs()[id] {
			t.Fatal("the VOD wasn't shared again")
		}
	}
	if len(s.st.Files) != before {
		t.Errorf("hashed %d files again", len(s.st.Files)-before)
	}
}

func TestUnreachableFolderWithdrawsBeforeTheArchiveRescans(t *testing.T) {
	ctx := context.Background()
	b := newFakeBackend()
	a := &archive{t: t, root: t.TempDir()}
	a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out", sizes: []int{3000}})
	s := newTestService(t, b, a, linked(true))
	s.SetEnabled(true)
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	<-s.poke
	// The disk monitor can't reach the folder; the archive still lists it.
	s.SetUnreachable([]string{a.root + string(filepath.Separator)})
	select {
	case <-s.poke:
	default:
		t.Fatal("a folder going out of reach didn't ask for a pass")
	}
	b.reset()
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.heldIDs()) != 0 {
		t.Fatal("a VOD in an unreachable folder is still shared")
	}
	if strings.Contains(strings.Join(b.bodies, "\n"), `"upsert"`) {
		t.Errorf("a VOD in an unreachable folder was sent: %v", b.bodies)
	}
	// The same folders again ask for nothing; the folder back, it is shared.
	s.SetUnreachable([]string{a.root})
	select {
	case <-s.poke:
		t.Fatal("an unchanged sample asked for a pass")
	default:
	}
	s.SetUnreachable(nil)
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.heldIDs()) != 1 {
		t.Fatal("the VOD wasn't shared again")
	}
}

func TestLostFolderStopsHashing(t *testing.T) {
	ctx := context.Background()
	b := newFakeBackend()
	a := &archive{t: t, root: t.TempDir()}
	a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out", sizes: []int{3000}})
	s := newTestService(t, b, a, linked(true))
	s.SetEnabled(true)
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	// A new VOD that would take minutes to hash.
	a.add(vodSpec{platform: "twitch", username: "two", session: "s2", start: t0.Add(time.Hour), access: "signed_out", sizes: []int{200_000}})
	if err := s.SetHashRate(1000); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { s.SetUnreachable([]string{a.root}) })
	started := time.Now()
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("the pass took %s", took)
	}
	// The pass it asked for withdraws the folder's VODs without hashing.
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.heldIDs()) != 0 {
		t.Fatal("a VOD in a lost folder is still shared")
	}
}

func TestStaleGenerationStartsAFullSync(t *testing.T) {
	ctx := context.Background()
	b := newFakeBackend()
	a := &archive{t: t, root: t.TempDir()}
	a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out", sizes: []int{3000}})
	s := newTestService(t, b, a, linked(true))
	s.SetEnabled(true)
	// The backend is ahead: this Recorder's state was restored from an old
	// copy, say, and it still holds a VOD that copy reported.
	b.generation = 40
	b.held["gone-since"] = 40
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if b.generation != 41 || len(b.heldIDs()) != 1 || b.heldIDs()["gone-since"] {
		t.Fatalf("generation %d, held %v", b.generation, b.heldIDs())
	}
}

// A Recorder that lost its index but not its identity starts again at
// generation 1, which the backend may already have: what it held then must
// not outlast the first pass.
func TestLostIndexDropsWhatItHeld(t *testing.T) {
	ctx := context.Background()
	b := newFakeBackend()
	a := &archive{t: t, root: t.TempDir()}
	a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out", sizes: []int{3000}})
	s := newTestService(t, b, a, linked(true))
	s.SetEnabled(true)
	b.generation = 1
	b.held["gone-since"] = 1
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.heldIDs()) != 1 || b.heldIDs()["gone-since"] {
		t.Fatalf("held %v", b.heldIDs())
	}
	s.mu.Lock()
	need := s.st.NeedFull
	s.mu.Unlock()
	if need {
		t.Fatal("still out of step with the backend")
	}
}

func TestRefusedVODsStayOutOfTheDigest(t *testing.T) {
	ctx := context.Background()
	b := newFakeBackend()
	a := &archive{t: t, root: t.TempDir()}
	a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out", sizes: []int{3000}})
	a.add(vodSpec{platform: "twitch", username: "gone", session: "s2", start: t0, access: "signed_out", sizes: []int{4000}})
	s := newTestService(t, b, a, linked(true))
	s.SetEnabled(true)
	// Learn the second VOD's id, then have the backend refuse it.
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	var refused string
	_, vods := s.Status(true)
	for _, v := range vods {
		if v.Username == "gone" {
			refused = v.ID
		}
	}
	b.refuse[refused] = "removed"
	s.mu.Lock()
	s.st.NeedFull = true
	s.mu.Unlock()
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	st, vods := s.Status(true)
	if st.ConfirmedAt.IsZero() {
		t.Fatal("the digest didn't match")
	}
	s.mu.Lock()
	needFull := s.st.NeedFull
	s.mu.Unlock()
	if needFull {
		t.Fatal("a refusal made the digests disagree")
	}
	for _, v := range vods {
		if v.Username == "gone" && (v.State != OutcomeRefused || v.Reason != "removed") {
			t.Fatalf("refused VOD reads %+v", v)
		}
	}
}

func TestUnlinkedOrBlockedSendsNoShares(t *testing.T) {
	ctx := context.Background()
	b := newFakeBackend()
	a := &archive{t: t, root: t.TempDir()}
	a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out", sizes: []int{3000}})
	s := newTestService(t, b, a, linked(false))
	s.SetEnabled(true)
	if err := s.Pass(ctx); err != nil || len(b.calls) != 0 {
		t.Fatalf("unlinked: %v, calls %v", err, b.calls)
	}

	s2 := newTestService(t, b, a, linked(true))
	s2.SetEnabled(true)
	b.forbid = BlockedNotEnabled
	if err := s2.Pass(ctx); err == nil {
		t.Fatal("a refused recorder passed")
	}
	if st, _ := s2.Status(false); st.Blocked != BlockedNotEnabled {
		t.Fatalf("blocked = %q", st.Blocked)
	}
	for _, c := range b.calls {
		if c != "GET "+endpointRules {
			t.Fatalf("refused, yet sent %s", c)
		}
	}
}

func TestHashesAreKeptAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	b := newFakeBackend()
	a := &archive{t: t, root: t.TempDir()}
	a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out", sizes: []int{3000}})
	dir := t.TempDir()
	s, _ := New(b, linked(true), a, Options{Dir: dir})
	s.SetEnabled(true)
	if err := s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	s2, err := New(b, linked(true), a, Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !s2.Settings().Enabled {
		t.Fatal("the switch didn't persist")
	}
	s2.setHashing(hashProgress{})
	if err := s2.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := s2.Status(false); st.Preparing.DoneBytes != 0 || st.Preparing.Files != 0 {
		t.Fatalf("hashed again after a restart: %+v", st.Preparing)
	}
}

func TestExclusionsAreSeparateRules(t *testing.T) {
	b := newFakeBackend()
	s := newTestService(t, b, &archive{t: t, root: t.TempDir()}, linked(true))
	p := Exclusion{Kind: ExcludePlatform, Platform: "TikTok"}
	v := Exclusion{Kind: ExcludeVOD, SessionID: "s1"}
	for _, e := range []Exclusion{p, v, p} {
		if err := s.Exclude(e); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Settings().Exclusions; len(got) != 2 || got[0].Platform != "tiktok" {
		t.Fatalf("exclusions %+v", got)
	}
	if err := s.Include(p); err != nil {
		t.Fatal(err)
	}
	if got := s.Settings().Exclusions; len(got) != 1 || got[0].Kind != ExcludeVOD {
		t.Fatalf("removing one touched another: %+v", got)
	}
	if err := s.Include(p); err == nil {
		t.Fatal("removed an exclusion that wasn't there")
	}
	if err := s.Exclude(Exclusion{Kind: ExcludeStreamer, Platform: "twitch"}); err == nil {
		t.Fatal("a streamer exclusion without a username")
	}
}

func TestExclusionsChangeTogether(t *testing.T) {
	s := newTestService(t, newFakeBackend(), &archive{t: t, root: t.TempDir()}, linked(true))
	a := Exclusion{Kind: ExcludeVOD, SessionID: "a"}
	b := Exclusion{Kind: ExcludeVOD, SessionID: "b"}
	c := Exclusion{Kind: ExcludeVOD, SessionID: "c"}

	if err := s.Exclude(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Exclude(a, b, b, c); err != nil {
		t.Fatal(err)
	}
	if got := s.Settings().Exclusions; !slices.Equal(got, []Exclusion{a, b, c}) {
		t.Fatalf("exclusions %+v", got)
	}
	if err := s.Exclude(Exclusion{Kind: ExcludeVOD, SessionID: "d"}, Exclusion{Kind: ExcludeVOD}); err == nil {
		t.Fatal("took a VOD exclusion without a session")
	}
	if got := s.Settings().Exclusions; len(got) != 3 {
		t.Fatalf("a refused change was half made: %+v", got)
	}
	if err := s.Include(a, c, Exclusion{Kind: ExcludeVOD, SessionID: "never"}); err != nil {
		t.Fatal(err)
	}
	if got := s.Settings().Exclusions; !slices.Equal(got, []Exclusion{b}) {
		t.Fatalf("exclusions %+v", got)
	}
	if err := s.Exclude(); err == nil {
		t.Fatal("took no exclusion at all")
	}
}

func TestSeedKeepsADownloadsHashes(t *testing.T) {
	b, a := newFakeBackend(), &archive{t: t, root: t.TempDir()}
	dir := a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out",
		sizes: []int{5000}})
	s := newTestService(t, b, a, linked(true))
	path := filepath.Join(dir, "vod.mp4")
	h, err := HashFile(context.Background(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	short := h
	short.Size--
	if err := s.Seed(path, short); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Seed took hashes of another size: %v", err)
	}
	if err := s.Seed(path, h); err != nil {
		t.Fatal(err)
	}
	fe, ok := s.cachedFile(path)
	if !ok || fe.SHA256 != h.SHA256 || fe.BTRoot != h.BTRoot {
		t.Fatalf("cached %+v, %v", fe, ok)
	}
}

// A burst of share calls goes out callGap apart, and a cancelled wait
// gives up.
func TestSpendSpacesCalls(t *testing.T) {
	defer func(g time.Duration) { callGap = g }(callGap)
	callGap = 50 * time.Millisecond
	s := &Service{now: time.Now}
	ctx := context.Background()
	start := time.Now()
	for range 4 {
		if err := s.spend(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < 3*callGap {
		t.Errorf("4 calls took %v, want at least %v", took, 3*callGap)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.spend(cancelled); !errors.Is(err, context.Canceled) {
		t.Errorf("spend with a cancelled context = %v", err)
	}
}

func TestMain(m *testing.M) {
	// Calls needn't be spaced out against a fake backend.
	callGap = time.Millisecond
	os.Exit(m.Run())
}
