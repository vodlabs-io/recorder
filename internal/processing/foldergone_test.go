package processing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/vodlabs-io/recorder/internal/vlstate"
)

func TestConvertFolderGone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "alice_2026-12-13_10-46-34")
	j := &job{id: 1, stage: jobStageConvert, inputPath: filepath.Join(dir, "pt3_origin.ts")}
	j.vod.BaseOutDir = dir

	err := j.processFLVConvert(context.Background(), discardLogger())
	if !errors.Is(err, errFolderGone) {
		t.Fatalf("processFLVConvert = %v, want errFolderGone", err)
	}
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Fatalf("the folder was recreated: %v", statErr)
	}
}

func TestGroupFolderGone(t *testing.T) {
	s := newTestService(t)
	s.store = vlstate.NewStore(nil)
	dir := t.TempDir()
	j := newGroupJob(t, dir, "vod.mp4")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}

	err := j.processGroupJob(context.Background(), discardLogger(), s)
	if !errors.Is(err, errFolderGone) {
		t.Fatalf("processGroupJob = %v, want errFolderGone", err)
	}
}

// A folder that is still there but lost the group's inputs is not a gone
// folder.
func TestGroupInputsMissingFolderPresent(t *testing.T) {
	s := newTestService(t)
	s.store = vlstate.NewStore(nil)
	dir := t.TempDir()
	j := newGroupJob(t, dir, "vod.mp4")
	if err := os.Remove(filepath.Join(dir, "pt1_best.mp4")); err != nil {
		t.Fatal(err)
	}

	err := j.processGroupJob(context.Background(), discardLogger(), s)
	if err == nil || errors.Is(err, errFolderGone) {
		t.Fatalf("processGroupJob = %v, want the inputs-missing error", err)
	}
}

func TestFailureLevel(t *testing.T) {
	gone := folderGone(filepath.Join(t.TempDir(), "gone"))
	for _, tc := range []struct {
		name string
		err  error
		want slog.Level
	}{
		{"folder gone", fmt.Errorf("convert: %w", gone), slog.LevelWarn},
		{"a session's failed groups", fmt.Errorf("1 %w (vod.mp4)", errGroupsFailed), slog.LevelWarn},
		{"disk full", fmt.Errorf("ffmpeg failed: %w", errDiskFull), slog.LevelWarn},
		{"other", errors.New("ffmpeg failed: exit status 1"), slog.LevelError},
	} {
		if got := failureLevel(tc.err); got != tc.want {
			t.Errorf("%s: failureLevel = %v, want %v", tc.name, got, tc.want)
		}
	}
	if folderGone(t.TempDir()) != nil {
		t.Error("an existing folder reads as gone")
	}
}
