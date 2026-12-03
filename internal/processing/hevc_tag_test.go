package processing

import (
	"slices"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/recording"
)

// hvc1Tagged reports whether args label the output's video hvc1.
func hvc1Tagged(args []string) bool {
	i := slices.Index(args, "-tag:v")
	return i >= 0 && i+1 < len(args) && args[i+1] == "hvc1"
}

func TestFLVConvertLabelsHEVCForApplePlayers(t *testing.T) {
	if !hvc1Tagged(flvConvertArgs("/in.ts", "/out.mp4", "", true)) {
		t.Error("HEVC part not labelled hvc1")
	}
	if hvc1Tagged(flvConvertArgs("/in.ts", "/out.mp4", "", false)) {
		t.Error("non-HEVC part labelled hvc1, which ffmpeg refuses")
	}
}

func TestConcatLabelsHEVCForApplePlayers(t *testing.T) {
	for _, tc := range []struct {
		writer string
		want   bool
	}{
		{"flvwriter", true},
		{"hlswriter", true},
		// WebM carries VP8; the label is an MP4 one.
		{"webmwriter", false},
	} {
		t.Run(tc.writer, func(t *testing.T) {
			j := &job{vod: recording.Output{WriterName: tc.writer, SessionID: "s"}}
			args := j.concatArgs("/list.txt", "/out.mp4", true)
			if got := hvc1Tagged(args); got != tc.want {
				t.Errorf("hvc1 label = %v, want %v: %s", got, tc.want, strings.Join(args, " "))
			}
			if hvc1Tagged(j.concatArgs("/list.txt", "/out.mp4", false)) {
				t.Error("labelled hvc1 without HEVC video")
			}
		})
	}
}
