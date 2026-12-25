package processing

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
)

// TestConcatGroupKeepsAWholePartWithOverlongTags pins a part whose EXTINF tags
// run far past its media: every segment is in the output, so the group is whole
// though it is much shorter than its playlist says.
func TestConcatGroupKeepsAWholePartWithOverlongTags(t *testing.T) {
	ffPath := needFFmpeg(t)
	base := t.TempDir()
	part := filepath.Join(base, "pt1_live")
	writePart(t, part, nil, "#EXTINF:18.000,", "000000.ts")
	// At a low bitrate the segment would be mostly packet overhead, which the
	// output does without.
	if b, err := exec.CommandContext(t.Context(), ffPath, "-hide_banner", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10", "-t", "6",
		"-c:v", "libx264", "-g", "20", "-bf", "0", "-pix_fmt", "yuv420p",
		"-b:v", "4M", "-minrate", "4M", "-maxrate", "4M", "-bufsize", "1M", "-x264-params", "nal-hrd=cbr",
		"-f", "mpegts", "-y", filepath.Join(part, "000000.ts")).CombinedOutput(); err != nil {
		t.Fatalf("bundled ffmpeg cannot synthesise test media: %v: %s", err, b)
	}

	j := &job{groupInputs: []string{"pt1_live"}, groupOutput: "vod.mp4"}
	j.vod.WriterName = "hlswriter"
	j.vod.BaseOutDir = base
	j.vod.Variant = "best"
	out := filepath.Join(base, "vod.mp4")
	if err := j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), out); err != nil {
		t.Fatalf("concatGroup: %v", err)
	}
	probe, err := ffmpeg.Probe(context.Background(), discardLogger(), out)
	if err != nil {
		t.Fatal(err)
	}
	if probe.Duration < 5.5 || probe.Duration > 6.5 {
		t.Errorf("output %.1fs, want ~6s", probe.Duration)
	}
}

// TestWholeByClock pins what overrules a playlist: an output is whole only with
// nearly all its bytes, the length of the media's timestamps and no timestamp
// moved.
func TestWholeByClock(t *testing.T) {
	for _, tc := range []struct {
		name     string
		clock    float64
		moved    int
		outBytes int64
		gotSec   float64
		want     bool
	}{
		{"all there", 1453, 0, 972, 1453, true},
		{"timestamps unread", 0, 0, 972, 1453, false},
		{"shorter than the timestamps", 2291, 0, 972, 1453, false},
		{"bytes missing", 1453, 0, 700, 1453, false},
		{"squeezed at a clock restart", 1453, 1, 972, 1453, false},
	} {
		j := &job{clockSec: tc.clock, ffmpegNonMonotonic: tc.moved}
		if got := j.wholeByClock(1000, tc.outBytes, tc.gotSec); got != tc.want {
			t.Errorf("%s: whole = %v, want %v", tc.name, got, tc.want)
		}
	}
}
