package hls

import (
	"os"

	"github.com/vodlabs-io/recorder/internal/mpegts"
)

// audioOnlyKey marks the configuration key of a Part with no video. A merge
// that starts on such a Part stops where video begins, so it is grouped apart.
const audioOnlyKey = "audio-only"

// tsTracks gathers a Part's configuration key from its MPEG-TS segments.
type tsTracks struct {
	// audioKey is read from the first segment that carries AAC; audioKnown
	// stops the search there.
	audioKey   string
	audioKnown bool
	// noVideo is set when the first readable program table lists no video;
	// tracksKnown stops the search there.
	noVideo     bool
	tracksKnown bool
}

// read takes in the Part's next segment.
func (t *tsTracks) read(body []byte) {
	if !t.audioKnown {
		if cfg, ok := tsAudioConfig(body); ok {
			t.audioKey, t.audioKnown = audioConfigKey(cfg), true
		}
	}
	if !t.tracksKnown {
		if streams, ok := mpegts.Streams(body); ok {
			t.noVideo, t.tracksKnown = !mpegts.HasVideo(streams), true
		}
	}
}

// configKey is the key the Session groups the Part by.
func (t *tsTracks) configKey() string {
	if t.noVideo {
		return t.audioKey + ":" + audioOnlyKey
	}
	return t.audioKey
}

// ConfigKeyOf reads a Part's configuration key back from its segment files,
// given in recording order: the key its writer reports as the Part finishes.
// ok is false when no segment is readable MPEG-TS, as in a fragmented-MP4 Part.
func ConfigKeyOf(segments []string) (key string, ok bool) {
	var t tsTracks
	for _, path := range segments {
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		t.read(body)
		if t.audioKnown && t.tracksKnown {
			break
		}
	}
	return t.configKey(), t.tracksKnown
}
