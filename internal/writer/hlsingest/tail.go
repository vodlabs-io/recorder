package hlsingest

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

// tailSize is how many recent segments a Tail remembers: enough to cover the
// live-edge window a new ingest starts from, at the shortest segments in use.
const tailSize = 128

// Tail remembers the last segments a Session recorded, by content, so that an
// ingest starting at the live edge after a reconnect or a restart does not
// record again what the part before it already holds. The Session owns it and
// hands the same Tail to every part.
//
// A segment is named by a hash of the bytes handed to the Sink, which an
// archiving Sink writes to disk verbatim, so the Tail of a part cut off by a
// crash can be rebuilt from its files.
//
// On an Origin that keeps the whole Broadcast it also remembers the recording's
// place in it, for the next ingest to read on from.
type Tail struct {
	mu     sync.Mutex
	hashes []string
	set    map[string]bool
	place  string
	// onPlace, when set, receives each new place.
	onPlace func(place string)
}

// NewTail returns a Tail holding hashes, oldest first.
func NewTail(hashes []string) *Tail {
	t := &Tail{set: make(map[string]bool)}
	for _, h := range hashes {
		t.Add(h)
	}
	return t
}

// SegmentHash names a segment by its content.
func SegmentHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:16])
}

// Has reports whether a segment with hash h was recorded recently.
func (t *Tail) Has(h string) bool {
	if t == nil || h == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.set[h]
}

// Add records a segment, forgetting the oldest beyond tailSize.
func (t *Tail) Add(h string) {
	if t == nil || h == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.set[h] {
		return
	}
	t.hashes = append(t.hashes, h)
	t.set[h] = true
	if over := len(t.hashes) - tailSize; over > 0 {
		for _, old := range t.hashes[:over] {
			delete(t.set, old)
		}
		t.hashes = append([]string(nil), t.hashes[over:]...)
	}
}

// Hashes returns the remembered hashes, oldest first.
func (t *Tail) Hashes() []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.hashes...)
}

// Place is how far into the Broadcast the recording has got, on an Origin that
// keeps all of it. Empty on any other, and before the first segment. Its content
// means something only to the Origin's seat.
func (t *Tail) Place() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.place
}

// SetPlace restores the place an earlier run of the Session got to.
func (t *Tail) SetPlace(place string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.place = place
}

// OnPlace has save called with the recording's place after each segment that
// moves it, on the ingest goroutine, for a Session to keep across a restart. It
// must be set before the ingest starts.
func (t *Tail) OnPlace(save func(place string)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.onPlace = save
}

// reach moves the recording's place on.
func (t *Tail) reach(place string) {
	if place == "" {
		return
	}
	t.mu.Lock()
	t.place = place
	save := t.onPlace
	t.mu.Unlock()
	if save != nil {
		save(place)
	}
}

// placeSink keeps tail's place at the last segment the Sink took.
type placeSink struct {
	Sink
	place func(segment, audio string) string
	tail  *Tail
}

func (s placeSink) Segment(seg Segment, body []byte) error {
	if err := s.Sink.Segment(seg, body); err != nil {
		return err
	}
	s.tail.reach(s.place(seg.URI, seg.AudioURI))
	return nil
}
