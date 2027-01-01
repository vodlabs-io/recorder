package processing

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/mpegts"
)

// asCodec relabels an H.264 init segment, which the bundled ffmpeg can make, as
// one of another codec, which it cannot.
func asCodec(init []byte, entry string) []byte {
	return []byte(strings.Replace(string(init), "avc1", entry, 1))
}

// TestConcatGroupRefusesTwoVideoCodecs keeps the parts of a group whose video
// goes over to another codec. ffmpeg would join them without an error into a
// file that stops playing at the change.
func TestConcatGroupRefusesTwoVideoCodecs(t *testing.T) {
	ts := func(video byte) [][]byte {
		return [][]byte{tsTablesOf(mpegts.Stream{Type: video, PID: 0x100}, mpegts.Stream{Type: 0x0f, PID: 0x101})}
	}
	h264, hevc := ts(0x1b), ts(0x24)
	init := initWithVideoEntry("avc1")

	for _, tc := range []struct {
		name  string
		write func(t *testing.T, base string)
		parts []string
	}{
		{"MPEG-TS parts", func(t *testing.T, base string) {
			writeTSPart(t, filepath.Join(base, "pt1"), h264)
			writeTSPart(t, filepath.Join(base, "pt2"), hevc)
		}, []string{"pt1", "pt2"}},
		{"within an MPEG-TS part", func(t *testing.T, base string) {
			writeTSPart(t, filepath.Join(base, "pt1"), h264, h264, hevc)
		}, []string{"pt1"}},
		{"fragmented MP4 parts", func(t *testing.T, base string) {
			for name, in := range map[string][]byte{"pt1": init, "pt2": asCodec(init, "hvc1")} {
				writePart(t, filepath.Join(base, name), map[string][]byte{"init_00.mp4": in, "000000.m4s": box("mdat", nil)},
					`#EXT-X-MAP:URI="init_00.mp4"`, "#EXTINF:2.000,", "000000.m4s")
			}
		}, []string{"pt1", "pt2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			tc.write(t, base)
			j := &job{groupInputs: tc.parts, groupOutput: "vod.mp4"}
			j.vod.WriterName = "hlswriter"
			j.vod.BaseOutDir = base
			j.vod.Variant = "best"
			out := filepath.Join(base, "vod.mp4")
			err := j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), out)
			if err == nil || !strings.Contains(err.Error(), "changes video codec (h264, hevc)") {
				t.Fatalf("concatGroup = %v, want an error naming both codecs", err)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Errorf("an output was left behind: %v", err)
			}
			if left, _ := filepath.Glob(filepath.Join(base, "pt*", "*.run*")); len(left) != 0 {
				t.Errorf("intermediates left behind: %v", left)
			}
		})
	}
}

func TestVideoCodecs(t *testing.T) {
	init := initWithVideoEntry("avc1")
	runs := []initRun{
		{init: init}, {init: asCodec(init, "avc3")}, // the same codec
		{init: initWithTracks("soun")}, // none
		{init: asCodec(init, "hev1")}, {init: init},
	}
	if got := videoCodecs(runs[:3]); !slices.Equal(got, []string{"h264"}) {
		t.Errorf("one codec: got %v", got)
	}
	if got := videoCodecs(runs); !slices.Equal(got, []string{"h264", "hevc"}) {
		t.Errorf("two codecs: got %v", got)
	}
}

// initWithVideoEntry is an init segment whose one track is video described by
// the given sample entry.
func initWithVideoEntry(entry string) []byte {
	stsd := append(make([]byte, 8), box(entry, make([]byte, 78))...)
	return box("moov", box("trak", box("mdia", boxes(
		box("hdlr", append(append(make([]byte, 8), "vide"...), make([]byte, 13)...)),
		box("minf", box("stbl", box("stsd", stsd))),
	))))
}
