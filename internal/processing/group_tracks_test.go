package processing

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
)

// hlsPart encodes seconds of test media as an hls writer part holding one
// MPEG-TS segment, with video only when video is set.
func hlsPart(t *testing.T, ffPath, partDir string, seconds int, video bool) {
	t.Helper()
	args := []string{"-hide_banner", "-v", "error"}
	if video {
		args = append(args, "-f", "lavfi", "-i", "testsrc=size=320x240:rate=10")
	}
	args = append(args, "-f", "aac", "-i", silentADTS(t, 50*seconds), "-t", strconv.Itoa(seconds))
	if video {
		args = append(args, "-c:v", "libx264", "-g", "20", "-pix_fmt", "yuv420p")
	}
	if err := os.MkdirAll(partDir, 0o755); err != nil {
		t.Fatal(err)
	}
	args = append(args, "-c:a", "copy", "-f", "mpegts", "-y", filepath.Join(partDir, "000000.ts"))
	if b, err := exec.CommandContext(t.Context(), ffPath, args...).CombinedOutput(); err != nil {
		t.Skipf("bundled ffmpeg cannot synthesise test media: %v: %s", err, b)
	}
	writePart(t, partDir, nil, fmt.Sprintf("#EXTINF:%d.000,", seconds), "000000.ts")
}

// initWithTracks builds an init segment declaring one track per handler type,
// numbered from 1.
func initWithTracks(handlers ...string) []byte {
	var traks []byte
	for i, h := range handlers {
		tkhd := make([]byte, 24)
		tkhd[15] = byte(i + 1)
		traks = append(traks, box("trak", boxes(
			box("tkhd", tkhd),
			box("mdia", box("hdlr", append(append(make([]byte, 8), h...), make([]byte, 13)...))),
		))...)
	}
	return boxes(box("ftyp", make([]byte, 8)), box("moov", traks))
}

func TestPartTracks(t *testing.T) {
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	base := t.TempDir()
	hlsPart(t, ffPath, filepath.Join(base, "pt1_live"), 4, false)
	hlsPart(t, ffPath, filepath.Join(base, "pt2_live"), 4, true)
	writePart(t, filepath.Join(base, "pt3_live"), map[string][]byte{
		"init_00.mp4": []byte("init"), "000000.m4s": []byte("frag"),
	}, `#EXT-X-MAP:URI="init_00.mp4"`, "#EXTINF:2.000,", "000000.m4s")
	soundOnly, both := initWithTracks("soun"), initWithTracks("soun", "vide")
	writePart(t, filepath.Join(base, "pt5_live"), map[string][]byte{"init_00.mp4": soundOnly},
		`#EXT-X-MAP:URI="init_00.mp4"`, "#EXTINF:2.000,", "000000.m4s")
	writePart(t, filepath.Join(base, "pt6_live"), map[string][]byte{"init_00.mp4": soundOnly, "init_01.mp4": both},
		`#EXT-X-MAP:URI="init_00.mp4"`, "#EXTINF:2.000,", "000000.m4s",
		`#EXT-X-MAP:URI="init_01.mp4"`, "#EXTINF:2.000,", "000001.m4s")

	for part, want := range map[string]string{
		"pt1_live": tracksAudioOnly,
		"pt2_live": tracksVideo,
		"pt3_live": "", // its init cannot be read
		"pt4_live": "", // no such part
		"pt5_live": tracksInitAudioOnly,
		"pt6_live": tracksInitVideo,
	} {
		if got := partTracks(filepath.Join(base, part, "index.m3u8")); got != want {
			t.Errorf("partTracks(%s) = %q, want %q", part, got, want)
		}
	}

	report := describeParts([]partInfo{
		{name: "pt1_live", sec: 214, tracks: tracksAudioOnly},
		{name: "pt2_live", sec: 300, tracks: tracksVideo},
		{name: "pt3_live"},
	})
	if want := "pt1_live 214s audio-only; pt2_live 300s video; pt3_live 0s tracks unknown"; report != want {
		t.Errorf("describeParts = %q, want %q", report, want)
	}
}

// TestConcatGroupKeepsAnAudioOnlyGroup pins the group a broadcast's audio-only
// stretch becomes: it has no video because its parts have none, which is not
// the lost-video failure the check guards against.
func TestConcatGroupKeepsAnAudioOnlyGroup(t *testing.T) {
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	if _, err := ffmpeg.ProbePath(); err != nil {
		t.Skipf("no bundled ffprobe: %v", err)
	}
	base := t.TempDir()
	hlsPart(t, ffPath, filepath.Join(base, "pt1_live"), 6, false)
	hlsPart(t, ffPath, filepath.Join(base, "pt2_live"), 6, false)

	j := &job{groupInputs: []string{"pt1_live", "pt2_live"}, groupOutput: "vod1.mp4"}
	j.vod.WriterName = "hlswriter"
	j.vod.BaseOutDir = base
	j.vod.Variant = "best"
	out := filepath.Join(base, "vod1.mp4")
	if err := j.concatGroup(context.Background(), discardLogger(), j.groupInputPaths(), out); err != nil {
		t.Fatalf("concatGroup: %v", err)
	}
	probe, err := ffmpeg.Probe(context.Background(), discardLogger(), out)
	if !errors.Is(err, ffmpeg.ErrNoVideo) {
		t.Fatalf("probe: %v, want ErrNoVideo", err)
	}
	if probe.AudioCodec != "aac" || probe.Duration < 11 {
		t.Errorf("output %.1fs audio %q, want ~12s of aac", probe.Duration, probe.AudioCodec)
	}
}

// TestVerifyGroupVideoFailsWhenVideoPartsLoseIt pins the guard itself: parts
// that carry video joined into a file without it fail the group.
func TestVerifyGroupVideoFailsWhenVideoPartsLoseIt(t *testing.T) {
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	if _, err := ffmpeg.ProbePath(); err != nil {
		t.Skipf("no bundled ffprobe: %v", err)
	}
	base := t.TempDir()
	hlsPart(t, ffPath, filepath.Join(base, "pt1_live"), 4, false)
	hlsPart(t, ffPath, filepath.Join(base, "pt2_live"), 4, true)
	audio := filepath.Join(base, "pt1_live", "000000.ts")
	parts := func(names ...string) []partInfo {
		var ps []partInfo
		for _, n := range names {
			ps = append(ps, partInfo{name: n, tracks: partTracks(filepath.Join(base, n, "index.m3u8"))})
		}
		return ps
	}

	j := &job{groupOutput: "vod1.mp4"}
	j.vod.Variant = "best"
	err = j.verifyGroupVideo(context.Background(), discardLogger(), audio, parts("pt2_live"))
	if err == nil || !strings.Contains(err.Error(), "no video track") {
		t.Errorf("video parts, output without video: err = %v, want a no-video-track failure", err)
	}
	if err := j.verifyGroupVideo(context.Background(), discardLogger(), audio, parts("pt1_live")); err != nil {
		t.Errorf("audio-only parts: err = %v, want nil", err)
	}
	if err := j.verifyGroupVideo(context.Background(), discardLogger(), audio, []partInfo{{name: "pt1_best"}}); err != nil {
		t.Errorf("parts of unknown tracks: err = %v, want nil", err)
	}
	declared := []partInfo{{name: "pt1_best", tracks: tracksInitVideo}}
	if err := j.verifyGroupVideo(context.Background(), discardLogger(), audio, declared); err != nil {
		t.Errorf("parts with video only declared: err = %v, want nil", err)
	}
	j.vod.Variant = "audio_only"
	if err := j.verifyGroupVideo(context.Background(), discardLogger(), audio, parts("pt2_live")); err != nil {
		t.Errorf("audio-only variant: err = %v, want nil", err)
	}
}
