package vodhls

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Eyevinn/mp4ff/mp4"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
)

// fixture records a seconds-long H.264 + AAC MP4 with a keyframe every gop
// seconds. The embedded ffmpeg has no audio source or PCM input, so the
// audio is silent AAC frames written by hand.
func fixture(t *testing.T, seconds, gop int) string {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "vod1.mp4")
	// ADTS header (AAC-LC, 48 kHz, mono, 13-byte frame) and a silent frame.
	frame := []byte{0xFF, 0xF1, 0x4C, 0x40, 0x01, 0xBF, 0xFC, 0x00, 0xc8, 0x00, 0x80, 0x23, 0x80}
	aac := bytes.Repeat(frame, seconds*48000/1024+1)
	audio := filepath.Join(dir, "silence.aac")
	if err := os.WriteFile(audio, aac, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd, err := ffmpeg.Command(context.Background(), slog.Default(),
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=30:duration="+strconv.Itoa(seconds),
		"-f", "aac", "-i", audio,
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-bf", "2",
		"-g", strconv.Itoa(gop*30), "-keyint_min", strconv.Itoa(gop*30), "-sc_threshold", "0",
		"-c:a", "copy", "-shortest", out)
	if err != nil {
		t.Skip(err)
	}
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("no usable ffmpeg: %v %s", err, b)
	}
	return out
}

func TestPlanCutsAtKeyframesAndKeepsEverySample(t *testing.T) {
	path := fixture(t, 20, 2)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := NewPlan(f)
	if err != nil {
		t.Fatal(err)
	}
	// 2 s keyframes, 6 s target: 6+6+6+2.
	d := p.Durations()
	if len(d) != 4 || math.Abs(d[0]-6) > 0.01 || math.Abs(p.Duration()-20) > 0.1 {
		t.Fatalf("segments %v, duration %v", d, p.Duration())
	}

	var stream bytes.Buffer
	stream.Write(p.Init())
	for n := range d {
		var seg bytes.Buffer
		if err := p.WriteSegment(&seg, f, n); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(seg.Bytes(), []byte("moov")) {
			t.Fatalf("segment %d carries an init segment", n)
		}
		stream.Write(seg.Bytes())
	}
	out, err := mp4.DecodeFile(bytes.NewReader(stream.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint32]uint32{}
	for _, tr := range p.tracks {
		want[tr.id] = uint32(len(tr.durs))
	}
	got := map[uint32]uint32{}
	for i, seg := range out.Segments {
		for _, frag := range seg.Fragments {
			for _, traf := range frag.Moof.Trafs {
				if traf.Trun == nil {
					continue
				}
				got[traf.Tfhd.TrackID] += traf.Trun.SampleCount()
				if traf.Tfhd.TrackID == p.tracks[0].id && traf.Trun.Samples[0].Flags != mp4.SyncSampleFlags {
					t.Fatalf("segment %d starts on a non-keyframe", i)
				}
			}
		}
	}
	if len(want) != 2 || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("samples per track: got %v, want %v", got, want)
	}

	// The stream decodes start to end.
	joined := filepath.Join(t.TempDir(), "joined.mp4")
	if err := os.WriteFile(joined, stream.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd, err := ffmpeg.Command(context.Background(), slog.Default(), "-hide_banner", "-loglevel", "error", "-xerror", "-i", joined, "-c:v", "mjpeg", "-c:a", "aac", "-f", "null", "-")
	if err != nil {
		t.Skip(err)
	}
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("decode: %v %s", err, b)
	}
}

// switchFixture records an H.264 + AAC MP4 whose video switches resolution
// at 4 s and back at 8 s, keeping the new parameter sets in band, as a
// stream's MPEG-TS parts joined into one file do.
func switchFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	frame := []byte{0xFF, 0xF1, 0x4C, 0x40, 0x01, 0xBF, 0xFC, 0x00, 0xc8, 0x00, 0x80, 0x23, 0x80}
	audio := filepath.Join(dir, "silence.aac")
	if err := os.WriteFile(audio, bytes.Repeat(frame, 4*48000/1024+1), 0o644); err != nil {
		t.Fatal(err)
	}
	var list strings.Builder
	for i, size := range []string{"320x240", "160x128", "320x240"} {
		part := filepath.Join(dir, "part"+strconv.Itoa(i)+".ts")
		cmd, err := ffmpeg.Command(context.Background(), slog.Default(),
			"-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", "testsrc=size="+size+":rate=30:duration=4",
			"-f", "aac", "-i", audio,
			"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-bf", "2",
			"-g", "30", "-keyint_min", "30", "-sc_threshold", "0",
			"-c:a", "copy", "-shortest", "-output_ts_offset", strconv.Itoa(4*i), part)
		if err != nil {
			t.Skip(err)
		}
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("no usable ffmpeg: %v %s", err, b)
		}
		fmt.Fprintf(&list, "file '%s'\n", part)
	}
	listPath := filepath.Join(dir, "list.txt")
	if err := os.WriteFile(listPath, []byte(list.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "vod.mp4")
	cmd, err := ffmpeg.Command(context.Background(), slog.Default(),
		"-hide_banner", "-loglevel", "error", "-f", "concat", "-safe", "0", "-i", listPath, "-c", "copy", out)
	if err != nil {
		t.Skip(err)
	}
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("join: %v %s", err, b)
	}
	return out
}

func TestSegmentsCarryInitsForInBandParameterSets(t *testing.T) {
	f, err := os.Open(switchFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := NewPlan(f)
	if err != nil {
		t.Fatal(err)
	}
	if p.params == nil || p.params.width != 320 {
		t.Fatalf("init parameter sets %+v", p.params)
	}
	got := map[uint32]uint32{}
	switched := false
	for n := range p.Durations() {
		var seg bytes.Buffer
		if err := p.WriteSegment(&seg, f, n); err != nil {
			t.Fatal(err)
		}
		// Each segment starts under Init and ends under it.
		cur := p.params
		data := seg.Bytes()
		r := bytes.NewReader(data)
		var pos uint64
		for r.Len() > 0 {
			box, err := mp4.DecodeBox(pos, r)
			if err != nil {
				t.Fatalf("segment %d: %v", n, err)
			}
			switch b := box.(type) {
			case *mp4.MoovBox:
				avcC := b.Trak.Mdia.Minf.Stbl.Stsd.AvcX.AvcC
				if cur, err = newParamSets(avcC.SPSnalus, avcC.PPSnalus); err != nil {
					t.Fatal(err)
				}
				if cur.key != p.params.key {
					switched = true
					if w := b.Trak.Tkhd.Width >> 16; int(w) != cur.width {
						t.Fatalf("segment %d: tkhd width %d for %dx%d", n, w, cur.width, cur.height)
					}
				}
			case *mp4.MoofBox:
				for _, traf := range b.Trafs {
					got[traf.Tfhd.TrackID] += traf.Trun.SampleCount()
					if traf.Tfhd.TrackID != p.tracks[0].id {
						continue
					}
					first := b.StartPos + uint64(traf.Trun.DataOffset)
					sample := data[first : first+uint64(traf.Trun.Samples[0].Size)]
					if in := cur.inBand(sample); in.key != cur.key {
						t.Fatalf("segment %d: %dx%d keyframe under %dx%d parameter sets", n, in.width, in.height, cur.width, cur.height)
					}
				}
			}
			pos += box.Size()
		}
		if cur.key != p.params.key {
			t.Fatalf("segment %d ends under %dx%d", n, cur.width, cur.height)
		}
	}
	if !switched {
		t.Fatal("no segment switched parameter sets")
	}
	for _, tr := range p.tracks {
		if got[tr.id] != uint32(len(tr.durs)) {
			t.Fatalf("track %d: %d of %d samples", tr.id, got[tr.id], len(tr.durs))
		}
	}
}

func TestPlanRejectsNonMP4(t *testing.T) {
	if _, err := NewPlan(bytes.NewReader([]byte("\x1aE\xdf\xa3 not an mp4"))); err == nil {
		t.Fatal("planned a non-MP4")
	}
}

func TestCacheEvictsByWeight(t *testing.T) {
	path := fixture(t, 4, 2)
	c := NewCache(1)
	for _, key := range []string{"a", "b"} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Plan(key, f); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	if _, ok := c.plans["a"]; ok || len(c.plans) != 1 {
		t.Fatalf("cache holds %d plans", len(c.plans))
	}
}
