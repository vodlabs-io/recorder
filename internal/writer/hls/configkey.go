package hls

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/vodlabs-io/recorder/internal/mpegts"
	"github.com/vodlabs-io/recorder/internal/segcodec"
)

// audioOnlyKey marks the configuration key of a Part with no video. A merge
// that starts on such a Part stops where video begins, so it is grouped apart.
const audioOnlyKey = "audio-only"

// partTracks gathers a Part's configuration key from its segments.
type partTracks struct {
	// audioKey is read from the first MPEG-TS segment that carries AAC;
	// audioKnown stops the search there.
	audioKey   string
	audioKnown bool
	// noVideo is set when the first readable program table lists no video;
	// tracksKnown stops the search there.
	noVideo     bool
	tracksKnown bool
	// video is the codec of the first segment that tells: from its program
	// table, or from the init segment it plays under.
	video string
}

// readTS takes in the Part's next MPEG-TS segment.
func (t *partTracks) readTS(body []byte) {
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
	if t.video == "" {
		t.video = segcodec.OfTS(body)
	}
}

// readInit takes in the Part's next init segment.
func (t *partTracks) readInit(body []byte) {
	if t.video == "" {
		t.video = segcodec.OfInit(body)
	}
}

// configKey is the key the Session groups the Part by. H.264, which nearly
// every Part is, goes unmarked.
func (t *partTracks) configKey() string {
	switch {
	case t.noVideo:
		return t.audioKey + ":" + audioOnlyKey
	case t.video != "" && t.video != segcodec.H264:
		return t.audioKey + ":" + t.video
	}
	return t.audioKey
}

// ConfigKeyOf reads a Part's configuration key back from its segment files,
// given in recording order: the key its writer reports as the Part finishes.
// ok is false when neither its segments nor its init segments tell.
func ConfigKeyOf(segments []string) (key string, ok bool) {
	if len(segments) == 0 {
		return "", false
	}
	var t partTracks
	// ReadDir sorts by name, which is the order they were recorded in.
	dir := filepath.Dir(segments[0])
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), fmp4InitPrefix) {
			continue
		}
		if body, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
			t.readInit(body)
		}
	}
	if t.video != "" {
		return t.configKey(), true
	}
	for _, path := range segments {
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		t.readTS(body)
		if t.audioKnown && t.tracksKnown {
			break
		}
	}
	return t.configKey(), t.tracksKnown
}
