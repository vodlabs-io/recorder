package processing

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
	"github.com/vodlabs-io/recorder/internal/mpegts"
)

// tsTables returns the first program tables (PAT and PMT) of a segment muxed by
// ffmpeg, whose PMT is on PID 0x1000.
func tsTables(t *testing.T, seg []byte) []byte {
	t.Helper()
	var tables []byte
	for off := 0; off+mpegts.PacketSize <= len(seg) && len(tables) < 2*mpegts.PacketSize; off += mpegts.PacketSize {
		pkt := seg[off : off+mpegts.PacketSize]
		if pid := int(pkt[1]&0x1f)<<8 | int(pkt[2]); pid == 0 || pid == 0x1000 {
			tables = append(tables, pkt...)
		}
	}
	if len(tables) != 2*mpegts.PacketSize {
		t.Fatal("no program tables in the test segment")
	}
	return tables
}

// TestConcatGroupKeepsTracksNumberedAnew pins a part whose tracks get other
// PIDs partway. ffmpeg took those for new tracks, copied none of them and
// exited 0 without an error, so everything from there on was missing.
func TestConcatGroupKeepsTracksNumberedAnew(t *testing.T) {
	ffPath := needFFmpeg(t)
	segs := tsSegments(t, ffPath)
	other := tsSegments(t, ffPath, "-mpegts_start_pid", "0x300")
	stale := bytes.Join([][]byte{tsTables(t, segs[0]), other[0]}, nil)

	for _, tc := range []struct {
		name string
		part [][]byte
	}{
		{"after the first segment", [][]byte{segs[0], other[1], other[2]}},
		{"behind tables whose tracks carry nothing", [][]byte{stale, other[1], other[2]}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			writeTSPart(t, filepath.Join(base, "pt1_live"), segs)
			writeTSPart(t, filepath.Join(base, "pt2_live"), tc.part)

			j := &job{groupInputs: []string{"pt1_live", "pt2_live"}, groupOutput: "vod.mp4"}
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
			if probe.Duration < 11.5 || probe.Duration > 13 {
				t.Errorf("output %.1fs, want ~12s", probe.Duration)
			}
			if j.newTracks {
				t.Error("the second join passed over tracks too")
			}
			left, _ := filepath.Glob(filepath.Join(base, "pt*", "*.run*"))
			if len(left) != 0 {
				t.Errorf("intermediates left behind: %v", left)
			}
		})
	}
}

// withoutPID drops a PID's packets from a segment, leaving the tables that name
// it.
func withoutPID(seg []byte, pid int) []byte {
	var out []byte
	for off := 0; off+mpegts.PacketSize <= len(seg); off += mpegts.PacketSize {
		pkt := seg[off : off+mpegts.PacketSize]
		if int(pkt[1]&0x1f)<<8|int(pkt[2]) != pid {
			out = append(out, pkt...)
		}
	}
	return out
}

// TestConcatGroupKeepsVideoBehindASilentAudioTrack pins a part whose tables
// list an audio track that carries nothing ahead of its video. After a part
// with video alone, ffmpeg took that video for a new track and copied none of
// it. Where such a track starts to carry sound partway, the sound is kept.
func TestConcatGroupKeepsVideoBehindASilentAudioTrack(t *testing.T) {
	ffPath := needFFmpeg(t)
	sound := []string{"-f", "aac", "-i", silentADTS(t, 100), "-c:a", "copy"}
	video := tsSegments(t, ffPath)
	both := tsSegmentsWith(t, ffPath, sound, "-map", "0:v", "-map", "1:a")
	behind := tsSegmentsWith(t, ffPath, sound, "-map", "1:a", "-map", "0:v")
	other := tsSegmentsWith(t, ffPath, sound, "-map", "0:v", "-map", "1:a", "-mpegts_start_pid", "0x300")
	for i := range behind {
		behind[i] = withoutPID(behind[i], 0x100)
	}

	for _, tc := range []struct {
		name      string
		first     [][]byte
		second    [][]byte
		wantAudio bool
	}{
		{"silent throughout", video, behind, false},
		{"silent at first on its new PID", both, [][]byte{both[0], withoutPID(other[1], 0x301), other[2]}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			writeTSPart(t, filepath.Join(base, "pt1_live"), tc.first)
			writeTSPart(t, filepath.Join(base, "pt2_live"), tc.second)

			j := &job{groupInputs: []string{"pt1_live", "pt2_live"}, groupOutput: "vod.mp4"}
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
			// Ten seconds of AAC at 44.1 kHz, 1024 samples to a packet.
			if got := trackPackets(t, "a", out); tc.wantAudio && (got < 420 || got > 445) {
				t.Errorf("%d packets of audio, want ~430", got)
			}
		})
	}
}

// TestConcatGroupKeepsAPauseInARemuxedPart pins that a pause in the broadcast
// lasts as long in a part that had to be remuxed as in one joined as it is.
func TestConcatGroupKeepsAPauseInARemuxedPart(t *testing.T) {
	ffPath := needFFmpeg(t)
	sound := []string{"-f", "aac", "-i", silentADTS(t, 100), "-c:a", "copy"}
	behind := tsSegmentsWith(t, ffPath, sound, "-map", "1:a", "-map", "0:v")
	late := tsSegmentsWith(t, ffPath, sound, "-map", "1:a", "-map", "0:v", "-output_ts_offset", "60")

	base := t.TempDir()
	writeTSPart(t, filepath.Join(base, "pt1_live"), tsSegments(t, ffPath))
	writePart(t, filepath.Join(base, "pt2_live"), map[string][]byte{
		"000000.ts": withoutPID(behind[0], 0x100),
		"000001.ts": withoutPID(late[0], 0x100),
	}, "#EXTINF:60.000,", "000000.ts", "#EXTINF:2.000,", "000001.ts")

	j := &job{groupInputs: []string{"pt1_live", "pt2_live"}, groupOutput: "vod.mp4"}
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
	if probe.Duration < 67.5 || probe.Duration > 69 {
		t.Errorf("output %.1fs, want ~68s", probe.Duration)
	}
}

// trackPackets counts the packets of a file's first video ("v") or audio ("a")
// track.
func trackPackets(t *testing.T, kind, path string) int {
	t.Helper()
	probe, err := ffmpeg.ProbePath()
	if err != nil {
		t.Skip("no ffprobe")
	}
	b, err := exec.CommandContext(t.Context(), probe, "-v", "error", "-select_streams", kind+":0",
		"-show_entries", "packet=size", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Fields(string(b)))
}

// tsTablesOf is a segment holding only program tables, which list streams.
func tsTablesOf(streams ...mpegts.Stream) []byte {
	table := func(pid int, section []byte) []byte {
		pkt := append([]byte{mpegts.SyncByte, 0x40 | byte(pid>>8), byte(pid), 0x10, 0}, section...)
		return append(pkt, bytes.Repeat([]byte{0xff}, mpegts.PacketSize-len(pkt))...)
	}
	pat := []byte{0x00, 0xb0, 13, 0, 1, 0xc1, 0, 0, 0, 1, 0xf0, 0x00, 0, 0, 0, 0}
	pmt := []byte{0x02, 0xb0, byte(13 + 5*len(streams)), 0, 1, 0xc1, 0, 0, 0xff, 0xff, 0xf0, 0}
	for _, s := range streams {
		pmt = append(pmt, s.Type, 0xe0|byte(s.PID>>8), byte(s.PID), 0xf0, 0)
	}
	return append(table(0, pat), table(0x1000, append(pmt, 0, 0, 0, 0))...)
}

// TestTSTrackRunsSplitsOnlyAtNewTracks pins that a track dropping out, or
// coming back under the PID it had, leaves the part in one piece: ffmpeg
// follows those. An audio track listed but silent opens a stretch as it starts.
func TestTSTrackRunsSplitsOnlyAtNewTracks(t *testing.T) {
	const h264, aac, metadata = 0x1b, 0x0f, 0x15
	video, audio := mpegts.Stream{Type: h264, PID: 0x100}, mpegts.Stream{Type: aac, PID: 0x101}
	video2, audio2 := mpegts.Stream{Type: h264, PID: 0x300}, mpegts.Stream{Type: aac, PID: 0x301}
	both := tsTablesOf(video, audio)
	carrying := func(pids ...int) []byte {
		s := both
		for _, pid := range pids {
			pes := []byte{mpegts.SyncByte, 0x40 | byte(pid>>8), byte(pid), 0x10, 0, 0, 1, 0xc0}
			s = append(bytes.Clone(s), append(pes, make([]byte, mpegts.PacketSize-len(pes))...)...)
		}
		return s
	}
	silent, heard := carrying(video.PID), carrying(video.PID, audio.PID)

	for _, tc := range []struct {
		name string
		segs [][]byte
		want []int // segments per stretch
	}{
		{"same tracks", [][]byte{both, both, both}, []int{3}},
		{"video drops out and returns", [][]byte{both, tsTablesOf(audio), both}, []int{3}},
		{"other tracks", [][]byte{both, tsTablesOf(video2, audio2), tsTablesOf(video2, audio2)}, []int{1, 2}},
		{"other audio only", [][]byte{both, both, tsTablesOf(video, audio2)}, []int{2, 1}},
		{"back and forth", [][]byte{both, tsTablesOf(video2, audio2), both}, []int{1, 1, 1}},
		{"a metadata track joins", [][]byte{both, tsTablesOf(mpegts.Stream{Type: metadata, PID: 0x102}, video, audio)}, []int{2}},
		{"sound starts partway", [][]byte{silent, silent, heard, silent, heard}, []int{2, 3}},
		{"unreadable segment", [][]byte{both, []byte("not MPEG-TS"), both}, []int{3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "pt1_live")
			writeTSPart(t, dir, tc.segs)
			runs, err := tsTrackRuns(filepath.Join(dir, "index.m3u8"))
			if err != nil {
				t.Fatal(err)
			}
			var got []int
			for _, r := range runs {
				got = append(got, len(playlistSegments(r.playlist)))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("segments per stretch = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestVerifyGroupLengthCountsAPassedOverTrack pins that a group ffmpeg passed
// over tracks in fails for a loss under a quarter of it, and keeps its parts.
func TestVerifyGroupLengthCountsAPassedOverTrack(t *testing.T) {
	ffPath := needFFmpeg(t)
	out := filepath.Join(t.TempDir(), "vod.mp4")
	if b, err := exec.CommandContext(t.Context(), ffPath, "-hide_banner", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10", "-t", "50",
		"-c:v", "libx264", "-g", "20", "-pix_fmt", "yuv420p", "-y", out).CombinedOutput(); err != nil {
		t.Skipf("bundled ffmpeg cannot synthesise test media: %v: %s", err, b)
	}
	for _, passedOver := range []bool{false, true} {
		j := &job{newTracks: passedOver}
		err := j.verifyGroupLength(context.Background(), discardLogger(), 0, 62, out, nil)
		_, statErr := os.Stat(out)
		if !passedOver {
			if err != nil || statErr != nil {
				t.Fatalf("12s short of the playlists' total alone: %v (output: %v), want it accepted", err, statErr)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "its parts are kept") {
			t.Errorf("12s lost with a track passed over: err = %v, want the group failed", err)
		}
		if !os.IsNotExist(statErr) {
			t.Errorf("short output still on disk (stat err %v)", statErr)
		}
	}
}

func TestFilterWriterSeesATrackPassedOver(t *testing.T) {
	for line, want := range map[string]bool{
		"[in#0/concat @ 0000023a37b26680] New video stream with index 2 at pos:940 and DTS:20.0399s": true,
		"[in#0/concat @ 0x55ef5b88a680] New audio stream with index 3 at pos:113364 and DTS:20.1s":   true,
		"[in#0/concat @ 0x55ef5b88a680] New data stream with index 2 at pos:564 and DTS:20.1s":       false,
		"[hls @ 0x55ef5b88a680] Opening '/a/New video stream with index/000001.ts' for reading":      false,
	} {
		var log bytes.Buffer
		fw := &filterWriter{w: &log}
		fmt.Fprintln(fw, line)
		if fw.newTracks != want {
			t.Errorf("newTracks = %v after %q, want %v", fw.newTracks, line, want)
		}
	}
}
