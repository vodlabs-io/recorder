package processing

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
)

// box returns an ISO BMFF box of type typ around payload.
func box(typ string, payload []byte) []byte {
	b := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint32(b, uint32(8+len(payload)))
	copy(b[4:], typ)
	return append(b, payload...)
}

func boxes(bs ...[]byte) []byte { return bytes.Join(bs, nil) }

func TestFragmentDamaged(t *testing.T) {
	moof, mdat := box("moof", make([]byte, 16)), box("mdat", make([]byte, 64))
	whole := boxes(box("styp", make([]byte, 4)), moof, mdat)
	toEOF := append(boxes(moof, []byte{0, 0, 0, 0, 'm', 'd', 'a', 't'}), make([]byte, 50)...)
	large := []byte{0, 0, 0, 1, 'm', 'd', 'a', 't', 0, 0, 0, 0, 0, 0, 0, 20, 1, 2, 3, 4}

	for _, tc := range []struct {
		name string
		body []byte
		want bool
	}{
		{"whole fragment", whole, false},
		{"two movie fragments", boxes(moof, mdat, moof, mdat), false},
		{"media data to the end of the file", toEOF, false},
		{"64-bit box size", boxes(moof, large), false},
		{"cut inside the media data", whole[:len(whole)-10], true},
		{"cut inside a box header", append(whole, 0, 0, 0, 9), true},
		{"movie fragment with no media data", boxes(box("styp", nil), moof), true},
		{"movie fragment after a movie fragment", boxes(moof, moof, mdat), true},
		{"box smaller than its header", []byte{0, 0, 0, 4, 'm', 'o', 'o', 'f'}, true},
		{"empty", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "000000.m4s")
			if err := os.WriteFile(path, tc.body, 0o644); err != nil {
				t.Fatal(err)
			}
			if got := fragmentDamaged(path); got != tc.want {
				t.Errorf("fragmentDamaged = %v, want %v", got, tc.want)
			}
		})
	}
	if !fragmentDamaged(filepath.Join(t.TempDir(), "missing.m4s")) {
		t.Error("a missing fragment reads as whole")
	}
}

// TestCleanPlaylistLeavesOutDamagedFragments pins that a cut-off fragment is
// left out of a copy of the playlist, with its duration and timestamp, while
// the init and discontinuity above it carry on to the fragments after it.
func TestCleanPlaylistLeavesOutDamagedFragments(t *testing.T) {
	frag := boxes(box("moof", make([]byte, 16)), box("mdat", make([]byte, 64)))
	dir := filepath.Join(t.TempDir(), "pt2_high")
	pl := writePart(t, dir, map[string][]byte{
		"init_00.mp4": []byte("init a"),
		"init_01.mp4": []byte("init b"),
		"000000.m4s":  frag,
		"000001.m4s":  frag[:len(frag)-8],
		"000002.m4s":  frag,
	},
		`#EXT-X-MAP:URI="init_00.mp4"`,
		"#EXT-X-PROGRAM-DATE-TIME:2026-01-01T00:00:00.000Z", "#EXTINF:2.000,", "000000.m4s",
		"#EXT-X-DISCONTINUITY", `#EXT-X-MAP:URI="init_01.mp4"`,
		"#EXT-X-PROGRAM-DATE-TIME:2026-01-01T00:00:02.000Z", "#EXTINF:2.000,", "000001.m4s",
		"#EXT-X-PROGRAM-DATE-TIME:2026-01-01T00:00:04.000Z", "#EXTINF:2.000,", "000002.m4s")
	before, err := os.ReadFile(pl)
	if err != nil {
		t.Fatal(err)
	}

	clean, dropped, first, err := cleanPlaylist(pl)
	if err != nil {
		t.Fatal(err)
	}
	if clean == pl || dropped != 1 || first != "000001.m4s" {
		t.Fatalf("cleanPlaylist = %q, %d, %q; want a copy leaving out 000001.m4s", clean, dropped, first)
	}
	got, err := os.ReadFile(clean)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	for _, gone := range []string{"000001.m4s", "00:00:02.000Z"} {
		if strings.Contains(s, gone) {
			t.Errorf("clean playlist still names %q:\n%s", gone, s)
		}
	}
	for _, kept := range []string{"000000.m4s", "000002.m4s", `URI="init_01.mp4"`, "#EXT-X-DISCONTINUITY", "#EXT-X-ENDLIST"} {
		if !strings.Contains(s, kept) {
			t.Errorf("clean playlist lost %q:\n%s", kept, s)
		}
	}
	if strings.Index(s, `URI="init_01.mp4"`) > strings.Index(s, "000002.m4s") {
		t.Errorf("init_01 no longer precedes the fragment it initialises:\n%s", s)
	}
	if d := playlistDuration(clean); d != 4 {
		t.Errorf("clean playlist lasts %gs, want 4s", d)
	}
	if after, _ := os.ReadFile(pl); !bytes.Equal(after, before) {
		t.Errorf("original playlist changed:\n%s", after)
	}
}

// TestCleanPlaylistKeepsWhatItCannotJudge pins that only fMP4 fragments read
// in the clear are judged, and that a playlist with nothing to leave out is
// read as it is.
func TestCleanPlaylistKeepsWhatItCannotJudge(t *testing.T) {
	frag := boxes(box("moof", make([]byte, 16)), box("mdat", make([]byte, 64)))
	cut := frag[:len(frag)-8]
	for _, tc := range []struct {
		name  string
		files map[string][]byte
		lines []string
		want  int
	}{
		{"MPEG-TS", map[string][]byte{"000000.ts": nil},
			[]string{"#EXTINF:2.000,", "000000.ts"}, 0},
		{"still encrypted", map[string][]byte{"init_00.mp4": nil, "000000.m4s": cut},
			[]string{`#EXT-X-MAP:URI="init_00.mp4"`, `#EXT-X-KEY:METHOD=AES-128,URI="k"`, "#EXTINF:2.000,", "000000.m4s"}, 0},
		{"byte ranges", map[string][]byte{"init_00.mp4": nil, "000000.m4s": cut},
			[]string{`#EXT-X-MAP:URI="init_00.mp4"`, "#EXT-X-BYTERANGE:64@0", "#EXTINF:2.000,", "000000.m4s"}, 0},
		{"whole fragments", map[string][]byte{"init_00.mp4": nil, "000000.m4s": frag, "000001.m4s": frag},
			[]string{`#EXT-X-MAP:URI="init_00.mp4"`, "#EXTINF:2.000,", "000000.m4s", "#EXTINF:2.000,", "000001.m4s"}, 0},
		{"encryption ended", map[string][]byte{"init_00.mp4": nil, "000000.m4s": frag, "000001.m4s": cut},
			[]string{`#EXT-X-MAP:URI="init_00.mp4"`, `#EXT-X-KEY:METHOD=AES-128,URI="k"`, "#EXTINF:2.000,", "000000.m4s",
				"#EXT-X-KEY:METHOD=NONE", "#EXTINF:2.000,", "000001.m4s"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			pl := writePart(t, dir, tc.files, tc.lines...)
			clean, dropped, _, err := cleanPlaylist(pl)
			if err != nil {
				t.Fatal(err)
			}
			if dropped != tc.want {
				t.Errorf("left out %d fragments, want %d", dropped, tc.want)
			}
			if (clean != pl) != (tc.want > 0) {
				t.Errorf("cleanPlaylist read %q", filepath.Base(clean))
			}
			if left, _ := filepath.Glob(filepath.Join(dir, "*.clean.*")); tc.want == 0 && len(left) != 0 {
				t.Errorf("copy written with nothing left out: %v", left)
			}
		})
	}
}

func TestPlaylistHasSegments(t *testing.T) {
	dir := t.TempDir()
	if playlistHasSegments(filepath.Join(dir, "index.m3u8")) {
		t.Error("a missing playlist has segments")
	}
	if playlistHasSegments(writePart(t, dir, nil, `#EXT-X-MAP:URI="init_00.mp4"`)) {
		t.Error("a playlist naming only its init has segments")
	}
	if !playlistHasSegments(writePart(t, dir, nil, "#EXTINF:2.000,", "000000.m4s")) {
		t.Error("a playlist naming a fragment has none")
	}
}

func TestPartLeftOut(t *testing.T) {
	base := t.TempDir()
	listed := writePart(t, filepath.Join(base, "listed"), map[string][]byte{"000000.m4s": []byte("f")}, "#EXTINF:2.000,", "000000.m4s")
	emptied := filepath.Join(base, "emptied")
	writePart(t, emptied, map[string][]byte{"init_00.mp4": nil, "000000.m4s": []byte("f")})
	if err := os.WriteFile(filepath.Join(emptied, "index.m3u8"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	unlisted := filepath.Join(base, "unlisted")
	writePart(t, unlisted, map[string][]byte{"000000.ts": []byte("f")})
	if err := os.Remove(filepath.Join(unlisted, "index.m3u8")); err != nil {
		t.Fatal(err)
	}
	nothing := filepath.Join(base, "nothing")
	writePart(t, nothing, map[string][]byte{"init_00.mp4": nil})

	for dir, want := range map[string]bool{
		filepath.Dir(listed): false, emptied: true, unlisted: true, nothing: false,
		filepath.Join(base, "missing"): false,
	} {
		if got := partLeftOut(dir); got != want {
			t.Errorf("partLeftOut(%s) = %v, want %v", filepath.Base(dir), got, want)
		}
	}
}

func TestComplaint(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"[mov,mp4,m4a,3gp,3g2,mj2 @ 0x5581c0a3c2c0] Invalid NAL unit size (1835 > 1020).",
			"[mov,mp4,m4a,3gp,3g2,mj2] Invalid NAL unit size (1835 > 1020)."},
		{"[in#0/concat @ 0x55d0e1f2a3b4] Error during demuxing: Invalid data found when processing input",
			"[in#0/concat] Error during demuxing: Invalid data found when processing input"},
		{"[in#0/concat @ 0000023a37b26680] Error during demuxing: Invalid data found when processing input",
			"[in#0/concat] Error during demuxing: Invalid data found when processing input"},
		{"[concat @ 0x55d0e1f2a3b4] Impossible to open '/media/someone/Recordings/a/pt3_high/index.m3u8'",
			"[concat] Impossible to open 'index.m3u8'"},
		{`C:\Users\Some One\Videos\a\pt1_high\000012.m4s: Invalid data found when processing input`,
			"000012.m4s: Invalid data found when processing input"},
		{"Error opening input file /home/someone/a/pt1_high/index.m3u8.",
			"Error opening input file index.m3u8."},
		{"frame=  120 fps=0.0 q=-1.0 size=    1024KiB time=00:00:04.00 bitrate=N/A speed=8x", ""},
		{"  configuration: --enable-gpl --extra-cflags=-Werror=format-security", ""},
		{"Stream mapping:", ""},
		{"", ""},
	} {
		if got := complaint(tc.line); got != tc.want {
			t.Errorf("complaint(%q)\n got %q\nwant %q", tc.line, got, tc.want)
		}
	}
}

func TestFilterWriterKeepsTheFirstComplaint(t *testing.T) {
	var log bytes.Buffer
	fw := &filterWriter{w: &log}
	for _, s := range []string{
		"Input #0, concat, from 'concat_list.txt':\n",
		"frame=1 time=00:00:01\rframe=2 time=00:00:02\r[mov @ 0xabc] Invalid NAL unit ",
		"size (5 > 3).\n[mp4 @ 0x1] Non-monotonic DTS; previous: 1, current: 0; changing to 2.\n",
		"[in#0/concat @ 0xdef] Error during demuxing: Invalid data found when processing input\n",
	} {
		if _, err := fw.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if err := fw.flush(); err != nil {
		t.Fatal(err)
	}
	if want := "[mov] Invalid NAL unit size (5 > 3)."; fw.said != want {
		t.Errorf("said %q, want %q", fw.said, want)
	}
	if strings.Count(log.String(), "Non-monotonic") != 1 || !strings.Contains(log.String(), "[mov @ 0xabc]") {
		t.Errorf("log file got:\n%s", log.String())
	}

	tail := &filterWriter{w: &log}
	if _, err := tail.Write([]byte("Conversion failed!")); err != nil {
		t.Fatal(err)
	}
	if err := tail.flush(); err != nil {
		t.Fatal(err)
	}
	if tail.said != "Conversion failed!" {
		t.Errorf("unterminated last line: said %q", tail.said)
	}
}

// threeParts writes three HLS parts of the same fMP4 media under base and
// returns the job joining them. damage changes a part's files before its
// playlist is written.
func threeParts(t *testing.T, ffPath, base string, damage func(part int, files map[string][]byte, lines []string) []string) *job {
	t.Helper()
	init, frags := fragmentedMP4(t, ffPath, "320x240", "-map", "0:v", "-map", "1:a")
	if len(frags) < 3 {
		t.Fatalf("want at least 3 fragments, got %d", len(frags))
	}
	var stems []string
	for p := 1; p <= 3; p++ {
		files := map[string][]byte{"init_00.mp4": init}
		lines := []string{`#EXT-X-MAP:URI="init_00.mp4"`}
		for i, f := range frags {
			name := fmt.Sprintf("%06d.m4s", i)
			files[name] = f
			lines = append(lines, "#EXTINF:2.000,", name)
		}
		if damage != nil {
			lines = damage(p, files, lines)
		}
		stem := fmt.Sprintf("pt%d_high", p)
		writePart(t, filepath.Join(base, stem), files, lines...)
		stems = append(stems, stem)
	}
	j := &job{groupInputs: stems, groupOutput: "vod.mp4"}
	j.vod.WriterName = "hlswriter"
	j.vod.BaseOutDir = base
	j.vod.Variant = "best"
	return j
}

// TestConcatGroupJoinsPastADamagedFragment pins that a fragment cut short in a
// middle part costs only that fragment: ffmpeg alone ends the join there,
// dropping the rest of the part and every part after it, with a zero exit
// status.
func TestConcatGroupJoinsPastADamagedFragment(t *testing.T) {
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	if _, err := ffmpeg.ProbePath(); err != nil {
		t.Skipf("no bundled ffprobe: %v", err)
	}

	base := t.TempDir()
	j := threeParts(t, ffPath, base, func(part int, files map[string][]byte, lines []string) []string {
		if part == 2 {
			files["000001.m4s"] = files["000001.m4s"][:len(files["000001.m4s"])/2]
		}
		return lines
	})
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
	if probe.Duration < 15 || probe.Duration > 17 {
		t.Errorf("output lasts %.1fs, want ~16s: all of parts 1 and 3, part 2 less one fragment", probe.Duration)
	}
	if left, _ := filepath.Glob(filepath.Join(base, "pt2_high", "*.clean*")); len(left) != 0 {
		t.Errorf("clean playlist left behind: %v", left)
	}
}

// TestConcatGroupSkipsAPartWithNoSegments pins that a middle part whose
// playlist names no fragment, as a crash leaves it while it is rewritten, is
// passed over: listed, it ends the join.
func TestConcatGroupSkipsAPartWithNoSegments(t *testing.T) {
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	if _, err := ffmpeg.ProbePath(); err != nil {
		t.Skipf("no bundled ffprobe: %v", err)
	}

	base := t.TempDir()
	j := threeParts(t, ffPath, base, nil)
	if err := os.WriteFile(filepath.Join(base, "pt2_high", "index.m3u8"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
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
	if probe.Duration < 11 || probe.Duration > 13 {
		t.Errorf("output lasts %.1fs, want ~12s from parts 1 and 3", probe.Duration)
	}
}

// TestConcatGroupWithNothingToJoinFails pins a clear error, before ffmpeg
// runs, for a group none of whose parts has a fragment listed.
func TestConcatGroupWithNothingToJoinFails(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "pt1_high"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "pt1_high", "000000.m4s"), []byte("frag"), 0o644); err != nil {
		t.Fatal(err)
	}
	writePart(t, filepath.Join(base, "pt2_high"), nil)

	j := &job{groupInputs: []string{"pt1_high", "pt2_high"}, groupOutput: "vod.mp4"}
	j.vod.WriterName = "hlswriter"
	j.vod.BaseOutDir = base
	out := filepath.Join(base, "vod.mp4")
	err := j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), out)
	if err == nil || !strings.Contains(err.Error(), "none of its 2 part(s) has anything to join") {
		t.Fatalf("concatGroup error = %v, want that nothing is left to join", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("output on disk (stat err %v)", err)
	}
	if _, err := os.Stat(filepath.Join(base, "pt1_high", "000000.m4s")); err != nil {
		t.Errorf("part fragment gone: %v", err)
	}
}

// TestDeleteGroupInputsKeepsAPartLeftOut pins that a joined group's parts are
// deleted, when deletion is on, except one whose segments the join left out.
func TestDeleteGroupInputsKeepsAPartLeftOut(t *testing.T) {
	base := t.TempDir()
	writePart(t, filepath.Join(base, "pt1_high"), map[string][]byte{"000000.m4s": []byte("f")}, "#EXTINF:2.000,", "000000.m4s")
	writePart(t, filepath.Join(base, "pt2_high"), map[string][]byte{"000000.m4s": []byte("f")})
	if err := os.WriteFile(filepath.Join(base, "pt2_high", "index.m3u8"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	writePart(t, filepath.Join(base, "pt3_high"), nil)

	j := &job{groupInputs: []string{"pt1_high", "pt2_high", "pt3_high"}, groupOutput: "vod.mp4"}
	j.vod.WriterName = "hlswriter"
	j.vod.BaseOutDir = base
	j.deleteGroupInputs(discardLogger(), true, nil)
	for stem, kept := range map[string]bool{"pt1_high": false, "pt2_high": true, "pt3_high": false} {
		_, err := os.Stat(filepath.Join(base, stem))
		if (err == nil) != kept {
			t.Errorf("%s: on disk %v, want %v", stem, err == nil, kept)
		}
	}
}

// TestRunFFmpegReportsWhatFFmpegSaid pins that a failed run's error carries
// ffmpeg's complaint, with the folders of any path left out.
func TestRunFFmpegReportsWhatFFmpegSaid(t *testing.T) {
	if _, err := ffmpeg.Path(); err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	base := t.TempDir()
	j := &job{}
	j.vod.BaseOutDir = base
	missing := filepath.Join(base, "secret-folder", "pt1_high", "index.m3u8")
	out := filepath.Join(base, "out.mp4")
	err := j.runFFmpeg(context.Background(), []string{"-i", missing, "-c", "copy", "-y", out}, out, discardLogger())
	if err == nil {
		t.Fatal("ffmpeg read a missing input")
	}
	if !strings.Contains(err.Error(), "ffmpeg said:") || !strings.Contains(err.Error(), "No such file") {
		t.Errorf("error %q does not say what ffmpeg said", err)
	}
	if strings.Contains(err.Error(), "secret-folder") || j.ffmpegSaid == "" {
		t.Errorf("error %q, ffmpegSaid %q", err, j.ffmpegSaid)
	}
}
