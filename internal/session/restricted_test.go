package session

import (
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/stream"
	"github.com/vodlabs-io/recorder/internal/streamer"
)

// A TikTok room read restricted mid-broadcast is still live, and the stream the
// session holds goes on playing, so the session records on rather than ending
// and leaving the rest of the broadcast to a new one. Elsewhere restricted is
// the room's own state, a paid show for one, and still ends the session.
func TestRecordsThroughRestricted(t *testing.T) {
	held := &stream.Stream{URL: "https://cdn.example/stream.flv"}
	for _, tc := range []struct {
		name     string
		platform string
		held     *stream.Stream
		want     bool
	}{
		{"tiktok holding a stream", "tiktok", held, true},
		{"tiktok with no stream yet", "tiktok", nil, false},
		{"paid show on a cam platform", "chaturbate", held, false},
		{"other platform", "twitch", held, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordsThroughRestricted(tc.platform, tc.held); got != tc.want {
				t.Errorf("recordsThroughRestricted(%q) = %v, want %v", tc.platform, got, tc.want)
			}
		})
	}
}

// A session recording through a restricted reading asks for no fresh URLs: a
// check of a restricted room has none to give, so asking would spend a check
// on every attempt for as long as the room reads restricted.
func TestAsksFreshURL(t *testing.T) {
	long := 2 * stallTimeout
	for _, tc := range []struct {
		name             string
		status           streamer.LiveStatus
		refreshAfterPart bool
		lastWasEmpty     bool
		gap              time.Duration
		want             bool
	}{
		{"live, part refused a reconnect", streamer.StatusLive, true, false, 0, true},
		{"live, last attempt recorded nothing", streamer.StatusLive, false, true, 0, true},
		{"live, long hole", streamer.StatusLive, false, false, long, true},
		{"live, part rotated", streamer.StatusLive, false, false, time.Second, false},
		{"restricted, part refused a reconnect", streamer.StatusRestricted, true, false, 0, false},
		{"restricted, last attempt recorded nothing", streamer.StatusRestricted, false, true, 0, false},
		{"restricted, long hole", streamer.StatusRestricted, false, false, long, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := asksFreshURL(tc.status, tc.refreshAfterPart, tc.lastWasEmpty, tc.gap)
			if got != tc.want {
				t.Errorf("asksFreshURL = %v, want %v", got, tc.want)
			}
		})
	}
}
