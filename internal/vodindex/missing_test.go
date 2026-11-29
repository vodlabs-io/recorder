package vodindex

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/recording"
)

func TestScanFlagsFilesMissingFromDisk(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "kick", "bob", "s1")
	writeFile(t, filepath.Join(dir, "vod1.mp4"), 2048)
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := recording.WriteManifest(dir, recording.Manifest{
		Platform: "kick", Username: "bob", SessionID: "s1", Start: start, TotalBytes: 9999,
		Files: []recording.ManifestFile{{Name: "vod1.mp4", Bytes: 2048}, {Name: "vod2.mp4", Bytes: 7951}},
	}); err != nil {
		t.Fatal(err)
	}
	s := sessionByDir(t, Scan(context.Background(), []string{root}, nil), dir)
	if len(s.Files) != 2 || s.Files[0].Missing || !s.Files[1].Missing {
		t.Fatalf("files = %+v", s.Files)
	}
	if s.TotalBytes != 2048 {
		t.Fatalf("total = %d, want what is on disk", s.TotalBytes)
	}

	// Mid-move, the files are not missing: they are on their way.
	moving := []ActiveWork{{BaseOutDir: dir, State: StateMoving}}
	s = sessionByDir(t, Scan(context.Background(), []string{root}, moving), dir)
	if s.Files[1].Missing {
		t.Fatal("a moving VOD's files are flagged missing")
	}
}

func TestScanReportsUnprocessedRecordings(t *testing.T) {
	root := t.TempDir()
	raw := filepath.Join(root, "twitch", "kai", "crashed")
	writeFile(t, filepath.Join(raw, "pt0_1080p.ts"), 500)
	writeFile(t, filepath.Join(raw, "session.log"), 10)
	hls := filepath.Join(root, "twitch", "kai", "crashed-hls")
	writeFile(t, filepath.Join(hls, "pt0_best", "index.m3u8"), 20)
	busy := filepath.Join(root, "twitch", "kai", "processing")
	writeFile(t, filepath.Join(busy, "pt0_1080p.ts"), 500)

	res := Scan(context.Background(), []string{root},
		[]ActiveWork{{BaseOutDir: busy, State: StateProcessing}})
	got := map[string]int64{}
	for _, u := range res.Unprocessed {
		got[u.Dir] = u.Bytes
	}
	if got[raw] != 510 || got[hls] != 20 || len(got) != 2 {
		t.Fatalf("unprocessed = %+v", res.Unprocessed)
	}
	for _, s := range res.Sessions {
		if s.Dir == raw || s.Dir == hls {
			t.Fatalf("%s listed as a VOD", s.Dir)
		}
	}
}
