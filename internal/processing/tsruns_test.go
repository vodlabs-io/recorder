package processing

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
)

// tsSegments encodes six seconds of test video as three 2s MPEG-TS segments,
// each opening on a key frame, with a clock that runs on from one to the next.
// muxArgs are added for the muxer.
func tsSegments(t *testing.T, ffPath string, muxArgs ...string) [][]byte {
	t.Helper()
	return tsSegmentsWith(t, ffPath, nil, muxArgs...)
}

// tsSegmentsWith is tsSegments with a second input, given by its arguments.
func tsSegmentsWith(t *testing.T, ffPath string, input []string, muxArgs ...string) [][]byte {
	t.Helper()
	dir := t.TempDir()
	var segs [][]byte
	for i := range 3 {
		name := filepath.Join(dir, fmt.Sprintf("s%03d.ts", i))
		args := []string{"-hide_banner", "-v", "error",
			"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10"}
		args = append(append(args, input...), "-t", "2",
			"-c:v", "libx264", "-g", "20", "-bf", "0", "-pix_fmt", "yuv420p",
			"-output_ts_offset", strconv.Itoa(2*i))
		args = append(append(args, muxArgs...), "-f", "mpegts", "-y", name)
		if b, err := exec.CommandContext(t.Context(), ffPath, args...).CombinedOutput(); err != nil {
			t.Fatalf("bundled ffmpeg cannot synthesise test media: %v: %s", err, b)
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		segs = append(segs, b)
	}
	return segs
}

// writeTSPart lays the segments out as one hls writer part, in order, with no
// discontinuity tag: the origin restarted its encoder without saying so.
func writeTSPart(t *testing.T, partDir string, runs ...[][]byte) {
	t.Helper()
	writeTSPartTagged(t, partDir, "2.000", runs...)
}

// writeTSPartTagged is writeTSPart with every segment's EXTINF set to extinf.
func writeTSPartTagged(t *testing.T, partDir, extinf string, runs ...[][]byte) {
	t.Helper()
	files := map[string][]byte{}
	var lines []string
	seq := 0
	for _, run := range runs {
		for _, s := range run {
			name := fmt.Sprintf("%06d.ts", seq)
			seq++
			files[name] = s
			lines = append(lines, "#EXTINF:"+extinf+",", name)
		}
	}
	writePart(t, partDir, files, lines...)
}

func TestTSResetRunsSplitsWhereTheClockRestarts(t *testing.T) {
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	segs := tsSegments(t, ffPath)
	partDir := filepath.Join(t.TempDir(), "pt1_720p")
	writeTSPart(t, partDir, segs, segs)

	runs, err := tsResetRuns(filepath.Join(partDir, "index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("got %d stretches, want 2", len(runs))
	}
	for i, r := range runs {
		if n := strings.Count(mustRead(t, r.playlist), "#EXTINF"); n != len(segs) {
			t.Errorf("stretch %d lists %d segments, want %d", i, n, len(segs))
		}
	}

	// A clock that only moves forward stays one playlist.
	steady := filepath.Join(t.TempDir(), "pt1_720p")
	writeTSPart(t, steady, segs)
	runs, err = tsResetRuns(filepath.Join(steady, "index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].playlist != filepath.Join(steady, "index.m3u8") {
		t.Errorf("steady part split into %v", runs)
	}
}

// TestConcatGroupKeepsTheLengthAcrossAClockRestart pins the Tango case: a part
// whose timestamps start over mid-way used to come out at half its length and
// be rejected as short, leaving only the raw part folder.
func TestConcatGroupKeepsTheLengthAcrossAClockRestart(t *testing.T) {
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	if _, err := ffmpeg.ProbePath(); err != nil {
		t.Skipf("no bundled ffprobe: %v", err)
	}
	segs := tsSegments(t, ffPath)
	base := t.TempDir()
	partDir := filepath.Join(base, "pt1_720p")
	writeTSPart(t, partDir, segs, segs, segs)

	j := &job{groupInputs: []string{"pt1_720p"}, groupOutput: "vod.mp4"}
	j.vod.WriterName = "hlswriter"
	j.vod.BaseOutDir = base
	j.vod.Variant = "best"
	out := filepath.Join(base, "vod.mp4")
	if err := j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), out); err != nil {
		t.Fatalf("concatGroup: %v", err)
	}
	if j.unreadSec != 0 || j.lastRun.stopped {
		t.Errorf("unread %gs, stopped %v; want every listed segment read", j.unreadSec, j.lastRun.stopped)
	}
	probe, err := ffmpeg.Probe(context.Background(), discardLogger(), out)
	if err != nil {
		t.Fatal(err)
	}
	if probe.Duration < 17 || probe.Duration > 19 {
		t.Errorf("output %.1fs, want ~18s", probe.Duration)
	}
	left, _ := filepath.Glob(filepath.Join(partDir, "*.run*"))
	if len(left) != 0 {
		t.Errorf("intermediates left behind: %v", left)
	}
}

// TestConcatGroupLaysPartsEndToEndByTheirTimestamps pins the Bigo case: a part
// whose EXTINF tags fall short of its timestamps had the next part laid over its
// tail, and the muxer squeezed the overlap into a burst lasting milliseconds.
func TestConcatGroupLaysPartsEndToEndByTheirTimestamps(t *testing.T) {
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	ffprobe, err := ffmpeg.ProbePath()
	if err != nil {
		t.Skipf("no bundled ffprobe: %v", err)
	}
	segs := tsSegments(t, ffPath)
	base := t.TempDir()
	// 6s of media per part, tagged as 3s.
	writeTSPartTagged(t, filepath.Join(base, "pt1_720p"), "1.000", segs)
	writeTSPartTagged(t, filepath.Join(base, "pt2_720p"), "1.000", segs)

	j := &job{groupInputs: []string{"pt1_720p", "pt2_720p"}, groupOutput: "vod.mp4"}
	j.vod.WriterName = "hlswriter"
	j.vod.BaseOutDir = base
	j.vod.Variant = "best"
	out := filepath.Join(base, "vod.mp4")
	if err := j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), out); err != nil {
		t.Fatalf("concatGroup: %v", err)
	}
	if j.unreadSec != 0 || j.lastRun.stopped {
		t.Errorf("unread %gs, stopped %v; want every listed segment read", j.unreadSec, j.lastRun.stopped)
	}
	probe, err := ffmpeg.Probe(context.Background(), discardLogger(), out)
	if err != nil {
		t.Fatal(err)
	}
	if probe.Duration < 11.5 || probe.Duration > 13 {
		t.Errorf("output %.1fs, want ~12s", probe.Duration)
	}

	// At 10 fps every frame is 100ms after the one before it.
	b, err := exec.CommandContext(t.Context(), ffprobe, "-v", "error", "-select_streams", "v",
		"-show_entries", "packet=dts_time", "-of", "csv=p=0", out).Output()
	if err != nil {
		t.Fatal(err)
	}
	var prev float64
	for i, f := range strings.Fields(string(b)) {
		var dts float64
		if _, err := fmt.Sscanf(f, "%g", &dts); err != nil {
			t.Fatalf("packet %d: dts %q", i, f)
		}
		if i > 0 && dts-prev < 0.05 {
			t.Fatalf("frame %d at %.3fs follows the one before by %.0fms", i, dts, (dts-prev)*1000)
		}
		prev = dts
	}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
