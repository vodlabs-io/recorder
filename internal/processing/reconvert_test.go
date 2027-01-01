package processing

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
)

// TestJoinGroupConvertsADamagedPartAgain pins a group with a conversion whose
// last writes a power cut lost: zeros stand in for its media. The raw part is
// whole, so the group comes out whole too, and without it the group fails.
func TestJoinGroupConvertsADamagedPartAgain(t *testing.T) {
	ffPath := needFFmpeg(t)
	for _, rawKept := range []bool{true, false} {
		base := t.TempDir()
		j := &job{groupInputs: []string{"pt1_source", "pt2_source"}, groupOutput: "vod.mp4"}
		j.vod.WriterName = "flvwriter"
		j.vod.BaseOutDir = base
		for _, stem := range j.groupInputs {
			raw := filepath.Join(base, stem+".ts")
			if b, err := exec.CommandContext(t.Context(), ffPath, "-hide_banner", "-v", "error",
				"-f", "lavfi", "-i", "testsrc=size=320x240:rate=10", "-t", "30",
				"-c:v", "libx264", "-g", "20", "-pix_fmt", "yuv420p", "-f", "mpegts", "-y", raw).CombinedOutput(); err != nil {
				t.Fatalf("bundled ffmpeg cannot synthesise test media: %v: %s", err, b)
			}
			if err := j.convertFLVPart(context.Background(), discardLogger(), raw); err != nil {
				t.Fatal(err)
			}
			if !rawKept {
				os.Remove(raw)
			}
		}
		// The index stays at the front of the file; the media goes from a third
		// of the way in.
		damaged := filepath.Join(base, "pt2_source.mp4")
		body, err := os.ReadFile(damaged)
		if err != nil {
			t.Fatal(err)
		}
		clear(body[len(body)/3:])
		if err := os.WriteFile(damaged, body, 0o644); err != nil {
			t.Fatal(err)
		}

		out := filepath.Join(base, "vod.mp4")
		err = j.joinGroup(context.Background(), discardLogger(), j.groupInputPaths(), out)
		if !rawKept {
			if err == nil {
				t.Error("a damaged part with no raw file joined without an error")
			}
			continue
		}
		if err != nil {
			t.Fatalf("joinGroup: %v", err)
		}
		probe, err := ffmpeg.Probe(context.Background(), discardLogger(), out)
		if err != nil {
			t.Fatal(err)
		}
		if probe.Duration < 59 || probe.Duration > 61 {
			t.Errorf("output %.1fs, want ~60s", probe.Duration)
		}
	}
}
