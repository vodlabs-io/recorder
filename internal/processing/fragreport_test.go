package processing

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
)

// movieFragment builds a moof with one traf holding one track run.
func movieFragment(track, samples uint32, dataOffset int32) []byte {
	tfhd := binary.BigEndian.AppendUint32(make([]byte, 4), track)
	trun := binary.BigEndian.AppendUint32([]byte{0, 0, 0, 1}, samples)
	trun = binary.BigEndian.AppendUint32(trun, uint32(dataOffset))
	return box("moof", box("traf", boxes(box("tfhd", tfhd), box("trun", trun))))
}

func TestDescribeBoxes(t *testing.T) {
	whole := boxes(box("styp", make([]byte, 4)), movieFragment(257, 50, -4096), box("mdat", make([]byte, 92)))
	for _, tc := range []struct {
		name string
		body []byte
		want string
	}{
		{"whole fragment", whole, "styp 12, moof 52 (track 257: 50 samples at -4096), mdat 100"},
		{"cut inside the media data", whole[:len(whole)-10],
			"styp 12, moof 52 (track 257: 50 samples at -4096), mdat 100 of 90 left"},
		{"junk after a box", append(box("styp", nil), 0, 0, 0, 9, 1, 2, 3, 4, 5), "styp 8, 9 bytes that are no box"},
		{"stray bytes", append(box("styp", nil), 1, 2, 3), "styp 8, 3 stray bytes"},
		{"many boxes", bytes.Repeat(box("free", nil), 20), strings.Repeat("free 8, ", reportedBoxes) + "…"},
		{"MPEG-TS", bytes.Repeat([]byte{0x47, 0x40, 0, 0x10}, 47), ""},
		{"empty", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "000000.m4s")
			if err := os.WriteFile(path, tc.body, 0o644); err != nil {
				t.Fatal(err)
			}
			if got := describeBoxes(path); got != tc.want {
				t.Errorf("describeBoxes = %q\nwant %q", got, tc.want)
			}
		})
	}
	if got := describeBoxes(filepath.Join(t.TempDir(), "missing.m4s")); got != "" {
		t.Errorf("a missing segment reads %q", got)
	}
}

// TestFilterWriterKeepsWhatLedToAStop pins that the messages and the segment
// kept are the ones ahead of a demux error, on Windows as elsewhere.
func TestFilterWriterKeepsWhatLedToAStop(t *testing.T) {
	var log bytes.Buffer
	fw := &filterWriter{w: &log}
	for _, s := range []string{
		"[hls @ 0000023a37b26680] Opening 'C:\\Users\\Some One\\a\\pt2_1080p\\000001.m4s' for reading\n",
		"[hls @ 0000023a37b26680] Auto-inserting h264_mp4toannexb bitstream filter\n",
		"frame=1 time=00:00:01\r[hls @ 0000023a37b26680] Opening 'C:\\Users\\Some One\\a\\pt2_1080p/000002.m4s' for reading\n",
		"[mov,mp4 @ 0000023a37b26690] trun track id unknown, no tfhd was found\n",
		"[in#0/concat @ 0000023a37b26680] Error during demuxing: Invalid data found when processing input\n",
		"[hls @ 0000023a37b26680] Opening '/a/pt3_1080p/000009.m4s' for reading\n",
		"[mp4 @ 0000023a37b26690] something said later\n",
	} {
		if _, err := fw.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if !fw.stopped || fw.segment != "pt2_1080p/000002.m4s" {
		t.Errorf("stopped %v in %q, want in pt2_1080p/000002.m4s", fw.stopped, fw.segment)
	}
	want := "[mov,mp4] trun track id unknown, no tfhd was found | " +
		"[in#0/concat] Error during demuxing: Invalid data found when processing input"
	if got := strings.Join(fw.notes, " | "); got != want {
		t.Errorf("notes %q\nwant  %q", got, want)
	}

	quoted := &filterWriter{w: &log}
	fmt.Fprintln(quoted, "[hls @ 0x1] Opening '/home/o'brien/a/pt1_hd/000003.ts' for reading")
	if quoted.segment != "pt1_hd/000003.ts" {
		t.Errorf("segment under a folder with an apostrophe: %q", quoted.segment)
	}

	long := &filterWriter{w: &log}
	for i := range 10 {
		fmt.Fprintf(long, "[mov @ 0x1] message %d\n", i)
	}
	if len(long.notes) != notesKept || long.notes[notesKept-1] != "[mov] message 9" || long.stopped {
		t.Errorf("kept %q, stopped %v; want the last %d messages", long.notes, long.stopped, notesKept)
	}
}

// retrack returns a fragment with its tracks 1 and 2 numbered 257 and 258.
func retrack(frag []byte) []byte {
	out := bytes.Clone(frag)
	for i := 0; i+12 <= len(out); i++ {
		if string(out[i:i+4]) == "tfhd" {
			id := binary.BigEndian.Uint32(out[i+8:])
			binary.BigEndian.PutUint32(out[i+8:], id+256)
		}
	}
	return out
}

// writeStrayPart writes a part of 2 s fragments whose tracks, from fragment
// from on, are numbered as its init does not number them. Every fragment is
// whole, so all of them reach ffmpeg.
func writeStrayPart(t *testing.T, dir string, init []byte, frags [][]byte, from int) {
	t.Helper()
	files := map[string][]byte{"init_00.mp4": init}
	lines := []string{`#EXT-X-MAP:URI="init_00.mp4"`}
	for i, f := range frags {
		if i >= from {
			f = retrack(f)
		}
		name := fmt.Sprintf("%06d.m4s", i)
		files[name] = f
		lines = append(lines, "#EXTINF:2.000,", name)
	}
	writePart(t, dir, files, lines...)
}

// needFFmpeg returns the bundled ffmpeg's path, skipping without it or ffprobe.
func needFFmpeg(t *testing.T) string {
	t.Helper()
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	if _, err := ffmpeg.ProbePath(); err != nil {
		t.Skipf("no bundled ffprobe: %v", err)
	}
	return ffPath
}

// minuteOfFragments encodes a minute of media as 30 fragments of 2 s.
func minuteOfFragments(t *testing.T, ffPath, size string) (init []byte, frags [][]byte) {
	t.Helper()
	init, frags = fragmentedMP4(t, ffPath, size, "-map", "0:v", "-map", "1:a", "-t", "60")
	if len(frags) != 30 {
		t.Fatalf("got %d fragments, want 30", len(frags))
	}
	return init, frags
}

// TestConcatGroupFailsWhereAStopLosesMedia joins two one-minute parts, the
// second unreadable from one of its fragments on. ffmpeg stops there with a
// zero exit status, and not always with an error, so a loss well under a
// quarter of the group must still fail it and keep the parts. A stop that
// costs only the last seconds does not.
func TestConcatGroupFailsWhereAStopLosesMedia(t *testing.T) {
	ffPath := needFFmpeg(t)
	init, frags := minuteOfFragments(t, ffPath, "320x240")
	otherInit, otherFrags := minuteOfFragments(t, ffPath, "640x360")

	for _, tc := range []struct {
		name   string
		init   []byte
		frags  [][]byte
		from   int
		unread float64
		fails  bool
	}{
		{"nothing unreadable", init, frags, 30, 0, false},
		{"while ffmpeg probes the part, with no error logged", init, frags, 1, 58, true},
		{"late in the part", init, frags, 20, 20, true},
		{"late in a run remuxed on its own", otherInit, otherFrags, 20, 20, true},
		{"at the last fragment", init, frags, 29, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			writeStrayPart(t, filepath.Join(base, "pt1_1080p"), init, frags, 30)
			writeStrayPart(t, filepath.Join(base, "pt2_1080p"), tc.init, tc.frags, tc.from)
			j := &job{groupInputs: []string{"pt1_1080p", "pt2_1080p"}, groupOutput: "vod.mp4"}
			j.vod.WriterName = "hlswriter"
			j.vod.BaseOutDir = base
			j.vod.Variant = "best"
			out := filepath.Join(base, "vod.mp4")
			err := j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), out)
			if j.unreadSec != tc.unread {
				t.Errorf("unread %gs, want %gs", j.unreadSec, tc.unread)
			}
			_, statErr := os.Stat(out)
			if tc.fails {
				if err == nil || !strings.Contains(err.Error(), "its parts are kept") {
					t.Errorf("concatGroup error = %v, want the group failed with its parts kept", err)
				}
				if !os.IsNotExist(statErr) {
					t.Errorf("short output still on disk (stat err %v)", statErr)
				}
				return
			}
			if err != nil || statErr != nil {
				t.Errorf("concatGroup: %v, output: %v; want the group joined", err, statErr)
			}
		})
	}
}

// TestConcatGroupFailsAtAnUnreadableFilePart pins the same for parts that are
// one file each, whose length no playlist gives: a middle part that cannot be
// opened costs every part after it.
func TestConcatGroupFailsAtAnUnreadableFilePart(t *testing.T) {
	ffPath := needFFmpeg(t)
	join := func(t *testing.T, spoil bool) (*job, error) {
		t.Helper()
		base := t.TempDir()
		j := &job{groupInputs: []string{"pt1_hd", "pt2_hd", "pt3_hd"}, groupOutput: "vod.mp4"}
		j.vod.WriterName = "flvwriter"
		j.vod.BaseOutDir = base
		j.vod.Variant = "best"
		for i, path := range j.groupInputPaths() {
			// The unreadable part and the one after it are a sixth of the group.
			sec := map[int]string{0: "100", 1: "10", 2: "10"}[i]
			if b, err := exec.CommandContext(t.Context(), ffPath, "-hide_banner", "-v", "error",
				"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10", "-t", sec,
				"-c:v", "libx264", "-g", "20", "-pix_fmt", "yuv420p", "-y", path).CombinedOutput(); err != nil {
				t.Skipf("bundled ffmpeg cannot synthesise test media: %v: %s", err, b)
			}
			if spoil && i == 1 {
				if err := os.WriteFile(path, make([]byte, pathSize(path)), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		return j, j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), filepath.Join(base, "vod.mp4"))
	}

	if _, err := join(t, false); err != nil {
		t.Errorf("readable parts: %v", err)
	}
	j, err := join(t, true)
	if err == nil || !strings.Contains(err.Error(), "its parts are kept") {
		t.Errorf("unreadable middle part: err = %v, want the group failed with its parts kept", err)
	}
	if !j.lastRun.stopped {
		t.Errorf("run not marked as stopped: %+v", j.lastRun)
	}
}

func TestUnreadSec(t *testing.T) {
	base := t.TempDir()
	pt1 := writePart(t, filepath.Join(base, "pt1_hd"), nil, "#EXTINF:2.000,", "000000.ts", "#EXTINF:3.000,", "000001.ts")
	pt2 := writePart(t, filepath.Join(base, "pt2_hd"), nil, "#EXTINF:4.000,", "000000.ts", "#EXTINF:5.000,", "000001.ts")
	for _, tc := range []struct {
		name string
		run  ffmpegRun
		want float64
	}{
		{"read to the end", ffmpegRun{segment: "pt2_hd/000001.ts"}, 0},
		{"stopped in the last segment", ffmpegRun{segment: "pt2_hd/000001.ts", stopped: true}, 5},
		{"stopped in the first part", ffmpegRun{segment: "pt1_hd/000001.ts", stopped: true}, 12},
		{"ended early with no error", ffmpegRun{segment: "pt2_hd/000000.ts"}, 9},
		{"segment not listed", ffmpegRun{segment: "pt3_hd/000000.ts", stopped: true}, 0},
		{"no segment known", ffmpegRun{stopped: true}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := unreadSec([]string{pt1, pt2}, tc.run); got != tc.want {
				t.Errorf("unreadSec = %g, want %g", got, tc.want)
			}
		})
	}
}

func TestStopLostSec(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		in, out                    int64
		wantSec, gotSec, unreadSec float64
		min, max                   float64
	}{
		{"gaps hide the loss", 100, 90, 3600, 3620, 60, 60, 60},
		{"tags run long, little unread", 100, 99, 36000, 35900, 2, 2, 2},
		{"unread unknown", 100, 90, 3600, 3500, 0, 100, 100},
		{"file parts by bytes", 120_000, 100_000, 0, 100, 0, 18, 20},
		{"file parts, container overhead only", 100_500, 100_000, 0, 36000, 0, -400, 0},
		{"nothing known", 100, 0, 0, 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := stopLostSec(tc.in, tc.out, tc.wantSec, tc.gotSec, tc.unreadSec)
			if got < tc.min || got > tc.max {
				t.Errorf("stopLostSec = %g, want %g to %g", got, tc.min, tc.max)
			}
		})
	}
}

// TestConcatGroupReportNamesTheFault pins that the report of a join ffmpeg
// stopped in says which fragment stopped it and why.
func TestConcatGroupReportNamesTheFault(t *testing.T) {
	init, frags := minuteOfFragments(t, needFFmpeg(t), "320x240")
	base := t.TempDir()
	writeStrayPart(t, filepath.Join(base, "pt1_1080p"), init, frags, 30)
	writeStrayPart(t, filepath.Join(base, "pt2_1080p"), init, frags, 5)

	j := &job{groupInputs: []string{"pt1_1080p", "pt2_1080p"}, groupOutput: "vod1.mp4"}
	j.vod.WriterName = "hlswriter"
	j.vod.BaseOutDir = base
	j.vod.Variant = "best"
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelError}))
	if err := j.concatGroup(context.Background(), logger, j.groupInputPaths(), filepath.Join(base, "vod1.mp4")); err == nil {
		t.Fatal("concatGroup accepted a short output")
	}
	for _, want := range []string{
		`parts="pt1_1080p 60s video by its init; pt2_1080p 60s video by its init"`,
		"pt2_1080p 30 fragments, 1 init(s) with tracks [[1 2]], 25 on other tracks from 000005.m4s [257",
		"trun track id unknown, no tfhd was found | [in#0/concat] Error during demuxing",
		"last_segment=pt2_1080p/000005.m4s",
		"(track 257: 20 samples at ",
		"unread_sec=50",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, log.String())
		}
	}
	if _, err := os.Stat(filepath.Join(base, "pt2_1080p", "000029.m4s")); err != nil {
		t.Errorf("part fragment gone: %v", err)
	}
}
