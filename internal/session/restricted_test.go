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
// auth_required is about the platform login: the broadcast is live, so the
// session records on wherever it holds a stream.
func TestRecordsThrough(t *testing.T) {
	held := &stream.Stream{URL: "https://cdn.example/stream.flv"}
	for _, tc := range []struct {
		name     string
		status   streamer.LiveStatus
		platform string
		held     *stream.Stream
		want     bool
	}{
		{"tiktok restricted, holding a stream", streamer.StatusRestricted, "tiktok", held, true},
		{"tiktok restricted, no stream yet", streamer.StatusRestricted, "tiktok", nil, false},
		{"paid show on a cam platform", streamer.StatusRestricted, "chaturbate", held, false},
		{"other platform restricted", streamer.StatusRestricted, "twitch", held, false},
		{"login turned away, holding a stream", streamer.StatusAuthRequired, "chzzk", held, true},
		{"login turned away, no stream yet", streamer.StatusAuthRequired, "chzzk", nil, false},
		{"account gone", streamer.StatusUnavailable, "chzzk", held, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordsThrough(tc.status, tc.platform, tc.held); got != tc.want {
				t.Errorf("recordsThrough(%s, %q) = %v, want %v", tc.status, tc.platform, got, tc.want)
			}
		})
	}
}

// A session recording through a restricted or auth_required reading asks for no
// fresh URLs: a check of such a room has none to give, so asking would spend a
// check on every attempt for as long as the room reads so.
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
		{"login turned away, part refused a reconnect", streamer.StatusAuthRequired, true, false, 0, false},
		{"login turned away, long hole", streamer.StatusAuthRequired, false, false, long, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := asksFreshURL(tc.status, tc.refreshAfterPart, tc.lastWasEmpty, tc.gap)
			if got != tc.want {
				t.Errorf("asksFreshURL = %v, want %v", got, tc.want)
			}
		})
	}
}
