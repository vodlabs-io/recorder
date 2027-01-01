package processing

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
	"github.com/vodlabs-io/recorder/internal/mpegts"
)

// audioTimes lists the timestamps of a file's first audio track, in seconds.
func audioTimes(t *testing.T, path string) []float64 {
	t.Helper()
	probe, err := ffmpeg.ProbePath()
	if err != nil {
		t.Skip("no ffprobe")
	}
	b, err := exec.CommandContext(t.Context(), probe, "-v", "error", "-select_streams", "a:0",
		"-show_entries", "packet=pts_time", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var times []float64
	for _, f := range strings.Fields(string(b)) {
		sec, err := strconv.ParseFloat(strings.Trim(f, ","), 64)
		if err != nil {
			t.Fatal(err)
		}
		times = append(times, sec)
	}
	return times
}

// joinParts lays out one part directory per writer and joins them as a group.
func joinParts(t *testing.T, write ...func(dir string)) (out string) {
	t.Helper()
	base := t.TempDir()
	j := &job{groupOutput: "vod.mp4"}
	for i, w := range write {
		name := fmt.Sprintf("pt%d_live", i+1)
		w(filepath.Join(base, name))
		j.groupInputs = append(j.groupInputs, name)
	}
	j.vod.WriterName = "hlswriter"
	j.vod.BaseOutDir = base
	j.vod.Variant = "best"
	out = filepath.Join(base, "vod.mp4")
	if err := j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), out); err != nil {
		t.Fatalf("concatGroup: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(base, "pt*", "*.run*")); len(left) != 0 {
		t.Errorf("intermediates left behind: %v", left)
	}
	return out
}

// TestConcatGroupKeepsSoundThatStartsLate joins MPEG-TS whose sound starts
// after its video, behind parts that list no audio or list it and carry none.
// The sound must be there, and at the time it was recorded.
func TestConcatGroupKeepsSoundThatStartsLate(t *testing.T) {
	ffPath := needFFmpeg(t)
	const audioFirstPID, audioSecondPID = 0x100, 0x101
	sound := []string{"-f", "aac", "-i", silentADTS(t, 100), "-c:a", "copy"}
	video := tsSegments(t, ffPath)
	av := tsSegmentsWith(t, ffPath, sound, "-map", "1:a", "-map", "0:v")
	va := tsSegmentsWith(t, ffPath, sound, "-map", "0:v", "-map", "1:a")
	mute := func(segs [][]byte, pid int) (out [][]byte) {
		for _, s := range segs {
			out = append(out, withoutPID(s, pid))
		}
		return out
	}
	muteAV, muteVA := mute(av, audioFirstPID), mute(va, audioSecondPID)
	// Null packets make a silent stretch outgrow what ffmpeg reads of an input
	// before it settles on the tracks.
	null := append([]byte{mpegts.SyncByte, 0x1f, 0xff, 0x10}, make([]byte, mpegts.PacketSize-4)...)
	long := func(segs [][]byte) (out [][]byte) {
		for _, s := range segs {
			out = append(out, slices.Concat(s, bytes.Repeat(null, 3<<20/len(null))))
		}
		return out
	}

	for _, tc := range []struct {
		name  string
		parts [][][]byte
		// from is when the sound starts, in seconds, and secs how much there is.
		from, secs float64
	}{
		{"no audio, then sound", [][][]byte{video, av}, 6, 6},
		{"no audio, then sound in the other order", [][][]byte{video, va}, 6, 6},
		{"silent audio, no audio, then sound", [][][]byte{muteAV, video, av}, 12, 6},
		{"silent audio, then sound in the other order", [][][]byte{muteAV, va}, 6, 6},
		{"silent audio second, then sound first", [][][]byte{muteVA, av}, 6, 6},
		{"no audio, then sound in one part", [][][]byte{slices.Concat(video, av)}, 6, 6},
		{"long silence, sound, then the other order", [][][]byte{slices.Concat(long(muteAV), av), va}, 6, 12},
		{"long silence, sound, then no audio", [][][]byte{slices.Concat(long(muteAV), av), video}, 6, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var write []func(string)
			frames := 0
			for _, p := range tc.parts {
				write = append(write, func(dir string) { writeTSPart(t, dir, p) })
				frames += 20 * len(p)
			}
			out := joinParts(t, write...)
			if got := trackPackets(t, "v", out); got != frames {
				t.Errorf("%d frames of video, want %d", got, frames)
			}
			checkLateSound(t, out, tc.from, tc.secs)
		})
	}
}

// checkLateSound checks that a file's sound starts at from and that it has secs
// of it, passing over one packet at the very start.
func checkLateSound(t *testing.T, path string, from, secs float64) {
	t.Helper()
	times := audioTimes(t, path)
	if len(times) > 0 && times[0] < 0.1 {
		times = times[1:]
	}
	const packetsPerSec = 44100.0 / 1024
	if want := secs * packetsPerSec; float64(len(times)) < want-10 || float64(len(times)) > want+10 {
		t.Fatalf("%d packets of sound, want ~%.0f", len(times), want)
	}
	if times[0] < from-0.2 || times[0] > from+0.2 {
		t.Errorf("sound starts at %.2fs, want ~%.0fs", times[0], from)
	}
}

// TestConcatGroupKeepsSoundAnInitAdds joins fragmented MP4 whose init declares
// video alone with some whose init declares sound too.
func TestConcatGroupKeepsSoundAnInitAdds(t *testing.T) {
	ffPath := needFFmpeg(t)
	videoInit, videoFrags := fragmentedMP4(t, ffPath, "320x240", "-map", "0:v")
	bothInit, bothFrags := fragmentedMP4(t, ffPath, "320x240", "-map", "0:v", "-map", "1:a")
	part := func(init []byte, frags [][]byte) func(string) {
		return func(dir string) {
			files := map[string][]byte{"init_00.mp4": init}
			lines := []string{`#EXT-X-MAP:URI="init_00.mp4"`}
			for i, f := range frags {
				name := fmt.Sprintf("%06d.m4s", i)
				files[name] = f
				lines = append(lines, "#EXTINF:2.000,", name)
			}
			writePart(t, dir, files, lines...)
		}
	}
	out := joinParts(t, part(videoInit, videoFrags), part(bothInit, bothFrags))
	if got := trackPackets(t, "v", out); got != 120 {
		t.Errorf("%d frames of video, want 120", got)
	}
	checkLateSound(t, out, 6, 6)
}

// TestVerifyGroupSoundFailsAGroupThatLostIt pins that a joined file with no
// sound, from runs that had some, is removed and its group fails.
func TestVerifyGroupSoundFailsAGroupThatLostIt(t *testing.T) {
	ffPath := needFFmpeg(t)
	dir := t.TempDir()
	mute := filepath.Join(dir, "vod.mp4")
	if b, err := exec.CommandContext(t.Context(), ffPath, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=10",
		"-t", "1", "-c:v", "libx264", "-pix_fmt", "yuv420p", mute).CombinedOutput(); err != nil {
		t.Skipf("bundled ffmpeg cannot synthesise test media: %v: %s", err, b)
	}
	if err := (&job{}).verifyGroupSound(t.Context(), discardLogger(), mute, nil); err != nil {
		t.Errorf("runs with no sound: %v", err)
	}
	if err := (&job{sound: true}).verifyGroupSound(t.Context(), discardLogger(), mute, nil); err == nil {
		t.Error("a group that lost its sound passed")
	}
	if left, _ := filepath.Glob(mute); len(left) != 0 {
		t.Error("the output without sound was left in place")
	}
}
