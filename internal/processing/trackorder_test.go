package processing

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/vodlabs-io/recorder/internal/mpegts"
)

// TestConcatGroupJoinsPartsThatOrderTheirTracksDifferently joins MPEG-TS that
// lists video first with MPEG-TS that lists audio first, as an origin serves
// them from different CDN hosts. The concat demuxer pairs tracks by position,
// so joined as they are the video reaches the audio track and ffmpeg fails.
func TestConcatGroupJoinsPartsThatOrderTheirTracksDifferently(t *testing.T) {
	ffPath := needFFmpeg(t)
	sound := []string{"-f", "aac", "-i", silentADTS(t, 100), "-c:a", "copy"}
	videoFirst := tsSegmentsWith(t, ffPath, sound, "-map", "0:v", "-map", "1:a")
	audioFirst := tsSegmentsWith(t, ffPath, sound, "-map", "1:a", "-map", "0:v")

	for _, tc := range []struct {
		name  string
		parts [][][][]byte
	}{
		{"video first, then audio first", [][][][]byte{{videoFirst}, {audioFirst}}},
		{"audio first, then video first", [][][][]byte{{audioFirst}, {videoFirst}}},
		{"across a clock restart within a part", [][][][]byte{{videoFirst, audioFirst}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			j := &job{groupOutput: "vod.mp4"}
			for i, runs := range tc.parts {
				name := []string{"pt1_live", "pt2_live"}[i]
				writeTSPart(t, filepath.Join(base, name), runs...)
				j.groupInputs = append(j.groupInputs, name)
			}
			j.vod.WriterName = "hlswriter"
			j.vod.BaseOutDir = base
			j.vod.Variant = "best"
			out := filepath.Join(base, "vod.mp4")
			if err := j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), out); err != nil {
				t.Fatalf("concatGroup: %v", err)
			}
			if got := trackPackets(t, "v", out); got != 120 {
				t.Errorf("%d frames of video, want 120", got)
			}
			// Twelve seconds of AAC at 44.1 kHz, 1024 samples to a packet.
			if got := trackPackets(t, "a", out); got < 505 || got > 535 {
				t.Errorf("%d packets of audio, want ~520", got)
			}
			left, _ := filepath.Glob(filepath.Join(base, "pt*", "*.run*"))
			if len(left) != 0 {
				t.Errorf("intermediates left behind: %v", left)
			}
		})
	}
}

func TestTSTracksReordered(t *testing.T) {
	const h264, hevc, aac, metadata = 0x1b, 0x24, 0x0f, 0x15
	run := func(types ...byte) initRun {
		var streams []mpegts.Stream
		for i, typ := range types {
			streams = append(streams, mpegts.Stream{Type: typ, PID: 0x100 + i})
		}
		dir := filepath.Join(t.TempDir(), "pt")
		writeTSPart(t, dir, [][]byte{tsTablesOf(streams...)})
		return initRun{playlist: filepath.Join(dir, "index.m3u8")}
	}
	for _, tc := range []struct {
		name string
		runs []initRun
		want bool
	}{
		{"one run", []initRun{run(aac, h264)}, false},
		{"same order", []initRun{run(h264, aac), run(h264, aac)}, false},
		{"swapped", []initRun{run(h264, aac), run(aac, h264)}, true},
		{"swapped later on", []initRun{run(h264, aac), run(h264, aac), run(aac, h264)}, true},
		{"metadata ahead of them", []initRun{run(h264, aac), run(metadata, h264, aac)}, true},
		{"metadata behind them", []initRun{run(h264, aac), run(h264, aac, metadata)}, false},
		{"no audio in one", []initRun{run(h264), run(h264, aac)}, false},
		{"other video codec too", []initRun{run(h264, aac), run(aac, hevc)}, false},
	} {
		if got := tsTracksReordered(tc.runs); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
