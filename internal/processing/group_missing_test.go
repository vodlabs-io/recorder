package processing

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

// A part folder lost from the session costs the group only that part.
func TestGroupJoinsThePartsLeft(t *testing.T) {
	ffPath, err := ffmpeg.Path()
	if err != nil {
		t.Skipf("no bundled ffmpeg: %v", err)
	}
	if _, err := ffmpeg.ProbePath(); err != nil {
		t.Skipf("no bundled ffprobe: %v", err)
	}

	s := newTestService(t)
	s.store = vlstate.NewStore(nil)
	s.resolveDelete = func(context.Context, streamer.StreamerKey) bool { return true }
	base := t.TempDir()
	j := threeParts(t, ffPath, base, nil)
	j.groupOutput = "vod1.mp4"
	j.vod.SessionID = "sess"
	if err := os.RemoveAll(filepath.Join(base, "pt2_high")); err != nil {
		t.Fatal(err)
	}

	if err := j.processGroupJob(context.Background(), discardLogger(), s); err != nil {
		t.Fatalf("processGroupJob: %v", err)
	}
	probe, err := ffmpeg.Probe(context.Background(), discardLogger(), filepath.Join(base, "vod1.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if probe.Duration < 11 || probe.Duration > 13 {
		t.Errorf("output lasts %.1fs, want ~12s from parts 1 and 3", probe.Duration)
	}
	for _, stem := range []string{"pt1_high", "pt3_high"} {
		if _, err := os.Stat(filepath.Join(base, stem)); !os.IsNotExist(err) {
			t.Errorf("%s was not freed after the join: %v", stem, err)
		}
	}
}

// An FLV part whose conversion never produced an intermediate is left out of
// the join, and its raw file is kept even when part files are deleted.
func TestGroupKeepsTheRawFileOfAPartLeftOut(t *testing.T) {
	s := newTestService(t)
	s.store = vlstate.NewStore(nil)
	s.resolveDelete = func(context.Context, streamer.StreamerKey) bool { return true }
	dir := t.TempDir()
	j := newGroupJob(t, dir, "vod1.mp4")
	j.groupInputs = []string{"pt1_best", "pt2_best"}
	for _, name := range []string{"pt1_best.ts", "pt2_best.ts"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("raw"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := j.processGroupJob(context.Background(), discardLogger(), s); err != nil {
		t.Fatalf("processGroupJob: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "vod1.mp4")); err != nil {
		t.Errorf("no output from the part that was there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pt1_best.ts")); !os.IsNotExist(err) {
		t.Errorf("the joined part's raw file was kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pt2_best.ts")); err != nil {
		t.Errorf("the raw file of the part left out was deleted: %v", err)
	}
}

// A group none of whose parts is left still fails.
func TestGroupWithNoPartLeftFails(t *testing.T) {
	s := newTestService(t)
	s.store = vlstate.NewStore(nil)
	dir := t.TempDir()
	j := newGroupJob(t, dir, "vod1.mp4")
	j.groupInputs = []string{"pt1_best", "pt2_best"}
	if err := os.Remove(filepath.Join(dir, "pt1_best.mp4")); err != nil {
		t.Fatal(err)
	}

	err := j.processGroupJob(context.Background(), discardLogger(), s)
	if err == nil || errors.Is(err, errFolderGone) {
		t.Fatalf("processGroupJob = %v, want the inputs-missing error", err)
	}
}
