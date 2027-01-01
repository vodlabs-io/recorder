package instagram_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/instagram"
	"github.com/vodlabs-io/recorder/internal/writer/hlsingest"
)

const (
	firstSegment = 100
	// segmentMs is a segment's length, short so that the ingest polls fast.
	segmentMs = 80
)

// origin serves a broadcast as Instagram does: a manifest naming the newest
// segment, and every segment since the first by number, video and audio apart.
type origin struct {
	mu sync.Mutex
	// run names the encoder's run, which numbers its segments from the first.
	run string
	// query is the query its segments are named with.
	query string
	// hidden leaves a kind of rendition out of the manifest.
	hidden string
	// end is the newest segment. It moves on with each read of the manifest, up
	// to last: slowly at first, because the ingest sets its pace by the length of
	// the first playlist it reads.
	end, last int
	reads     int
	// ended closes the broadcast at last.
	ended bool
	srv   *httptest.Server
}

func newOrigin(t *testing.T, last int) *origin {
	t.Helper()
	instagram.ReadAtOnce()
	instagram.Restart()
	o := &origin{run: "run1", end: firstSegment, last: last}
	o.srv = httptest.NewServer(http.HandlerFunc(o.serve))
	t.Cleanup(o.srv.Close)
	return o
}

func (o *origin) set(fn func()) {
	o.mu.Lock()
	defer o.mu.Unlock()
	fn()
}

func (o *origin) url(broadcast string) string {
	return instagram.Scheme + "://" + broadcast + "?" + url.Values{"mpd": {o.srv.URL + "/live/a.mpd"}}.Encode()
}

var segmentPath = regexp.MustCompile(`^/ID/(video|audio)/(\w+)-(\d+)\.m4s$`)

func (o *origin) serve(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, ".mpd") {
		step := 1
		if o.reads++; o.reads > 5 {
			step = 10
		}
		o.end = min(o.end+step, o.last)
		fmt.Fprint(w, o.manifest())
		return
	}
	switch r.URL.Path {
	case "/live/video-init":
		w.Write(initSegment(1, "vide"))
		return
	case "/live/audio-init":
		w.Write(initSegment(1, "soun"))
		return
	}
	m := segmentPath.FindStringSubmatch(r.URL.Path)
	n := 0
	if m != nil {
		n, _ = strconv.Atoi(m[3])
	}
	if n < firstSegment || n > o.end || m[2] != o.run {
		http.NotFound(w, r)
		return
	}
	// The audio segments start a little after the video's, so each plays into
	// the video segment after its own.
	at := (n - firstSegment) * segmentMs
	if m[1] == "audio" {
		at += 10
	}
	w.Write(fragment(uint64(at), fmt.Sprintf("%s-%s-%d ", m[2], m[1], n)))
}

func (o *origin) manifest() string {
	var timeline strings.Builder
	for n := firstSegment; n <= o.end; n++ {
		fmt.Fprintf(&timeline, `<S t="%d" d="%d"/>`, (n-firstSegment)*segmentMs, segmentMs)
	}
	rep := func(kind, attrs string) string {
		if kind == o.hidden {
			return ""
		}
		return fmt.Sprintf(`<AdaptationSet><Representation id="%s" %s><SegmentTemplate initialization="%s-init" media="unused">
<SegmentTimeline FBPredictedMedia="../ID/%s/%s-$Number$.m4s?%s" FBPredictedMediaEndNumber="%d">%s</SegmentTimeline>
</SegmentTemplate></Representation></AdaptationSet>`, kind, attrs, kind, kind, o.run, o.query, o.end, timeline.String())
	}
	typ := "dynamic"
	if o.ended && o.end == o.last {
		typ = "static"
	}
	return fmt.Sprintf(`<MPD type="%s" firstAvTimeMs="1793832721577" publishFrameTime="0"><Period>%s%s</Period></MPD>`, typ,
		rep("video", `mimeType="video/mp4" codecs="avc1.4d401e" width="504" height="896" bandwidth="2000000"`),
		rep("audio", `mimeType="audio/mp4" codecs="mp4a.40.2" bandwidth="44000"`))
}

func box(typ string, payload ...[]byte) []byte {
	b := append(make([]byte, 4), typ...)
	for _, p := range payload {
		b = append(b, p...)
	}
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	return b
}

func u32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

// initSegment is an init segment of one track with a millisecond timescale.
func initSegment(id uint32, handler string) []byte {
	pad := func(n int) []byte { return make([]byte, n) }
	return slices.Concat(box("ftyp", []byte("iso6\x00\x00\x00\x00")), box("moov",
		box("mvhd", pad(96), u32(id+1)),
		box("trak",
			box("tkhd", pad(12), u32(id), pad(68)),
			box("mdia", box("mdhd", pad(12), u32(1000), pad(8)), box("hdlr", pad(8), []byte(handler), pad(13)))),
		box("mvex", box("trex", pad(4), u32(id), u32(1), pad(12)))))
}

// fragment is a segment starting at decode time at, whose media data is name.
func fragment(at uint64, name string) []byte {
	return slices.Concat(
		box("moof", box("mfhd", make([]byte, 4), u32(1)), box("traf",
			box("tfhd", make([]byte, 4), u32(1)),
			box("tfdt", []byte{1, 0, 0, 0}, binary.BigEndian.AppendUint64(nil, at)))),
		box("mdat", []byte(name)))
}

// recording keeps the names of the source segments it is handed, in order, and
// stops the ingest once it holds stopAt segments.
type recording struct {
	names  []string
	taken  int
	stopAt int
	stop   context.CancelFunc
}

var sourceName = regexp.MustCompile(`run\d-(?:video|audio)-\d+`)

func (r *recording) Init(hlsingest.Map, []byte) error { return nil }
func (r *recording) Finish(error) error               { return nil }
func (r *recording) Segment(_ hlsingest.Segment, body []byte) error {
	r.names = append(r.names, sourceName.FindAllString(string(body), -1)...)
	if r.taken++; r.taken == r.stopAt {
		r.stop()
	}
	return nil
}

// record runs one part of a recording, stopping it after stopAt segments, or
// at the broadcast's end when stopAt is zero.
func record(t *testing.T, u string, tail *hlsingest.Tail, stopAt int) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stopped, stop := context.WithCancel(ctx)
	defer stop()
	r := &recording{stopAt: stopAt, stop: stop}
	err := hlsingest.Run(stopped, hlsingest.Config{
		URL:          u,
		PollInterval: time.Millisecond,
		Retries:      1,
		Tail:         tail,
	}, http.DefaultClient, slog.New(slog.DiscardHandler), r)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatalf("the recording did not finish; it holds %d segments", r.taken)
	}
	return r.names
}

// restart is what the recorder has of tail once it has restarted.
func restart(tail *hlsingest.Tail) *hlsingest.Tail {
	instagram.Restart()
	restarted := hlsingest.NewTail(tail.Hashes())
	restarted.SetPlace(tail.Place())
	return restarted
}

// whole names each segment of a run up to end, each video segment followed by
// its audio.
func whole(run string, end int) []string {
	var names []string
	for n := firstSegment; n <= end; n++ {
		names = append(names, fmt.Sprintf("%s-video-%d", run, n), fmt.Sprintf("%s-audio-%d", run, n))
	}
	return names
}

func assertWhole(t *testing.T, names, want []string) {
	t.Helper()
	for i := range max(len(names), len(want)) {
		if i >= len(names) || i >= len(want) || names[i] != want[i] {
			t.Fatalf("holds %d segments, want %d; from the first difference:\n got %v\nwant %v",
				len(names), len(want), names[min(i, len(names)):min(i+6, len(names))], want[min(i, len(want)):min(i+6, len(want))])
		}
	}
}

// A recording the recorder restarts under goes on where it stopped, however long
// it had run.
func TestRecordingGoesOnWhereItStoppedAfterARestart(t *testing.T) {
	o := newOrigin(t, 300)
	u := o.url("1001")
	tail := hlsingest.NewTail(nil)
	names := record(t, u, tail, 150)

	o.set(func() { o.last, o.ended, o.query = 310, true, "ms=other" })
	names = append(names, record(t, u, restart(tail), 0)...)
	assertWhole(t, names, whole("run1", 310))
}

// A part that starts without a restart goes on from the same place.
func TestNextPartGoesOnWhereTheLastStopped(t *testing.T) {
	o := newOrigin(t, 140)
	u := o.url("1002")
	tail := hlsingest.NewTail(nil)
	names := record(t, u, tail, 30)

	o.set(func() { o.last, o.ended = 150, true })
	names = append(names, record(t, u, tail, 0)...)
	assertWhole(t, names, whole("run1", 150))
}

// An encoder that started a new run while the recorder was down numbers its
// segments afresh, so all of the new run is still to record.
func TestNewEncoderRunIsRecordedFromItsBeginning(t *testing.T) {
	o := newOrigin(t, 140)
	u := o.url("1003")
	tail := hlsingest.NewTail(nil)
	record(t, u, tail, 30)

	o.set(func() { o.run, o.end, o.reads, o.last, o.ended = "run2", firstSegment, 0, 120, true })
	assertWhole(t, record(t, u, restart(tail), 0), whole("run2", 120))
}

// A place in one broadcast says nothing of another.
func TestAnotherBroadcastIsRecordedFromItsBeginning(t *testing.T) {
	o := newOrigin(t, 140)
	tail := hlsingest.NewTail(nil)
	record(t, o.url("1004"), tail, 30)

	o.set(func() { o.end, o.reads, o.last, o.ended = firstSegment, 0, 120, true })
	assertWhole(t, record(t, o.url("1005"), restart(tail), 0), whole("run1", 120))
}

// A broadcast of one rendition goes on after a restart as well.
func TestRecordingOfOneRenditionGoesOnAfterARestart(t *testing.T) {
	for _, tt := range []struct{ id, hidden, kept string }{
		{"1006", "audio", "video"},
		{"1007", "video", "audio"},
	} {
		t.Run(tt.kept, func(t *testing.T) {
			o := newOrigin(t, 140)
			o.hidden = tt.hidden
			u := o.url(tt.id)
			tail := hlsingest.NewTail(nil)
			names := record(t, u, tail, 30)

			o.set(func() { o.last, o.ended = 150, true })
			names = append(names, record(t, u, restart(tail), 0)...)
			var want []string
			for n := firstSegment; n <= 150; n++ {
				want = append(want, fmt.Sprintf("run1-%s-%d", tt.kept, n))
			}
			assertWhole(t, names, want)
		})
	}
}
