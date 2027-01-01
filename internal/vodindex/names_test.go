package vodindex

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/vodmeta"
)

const stamp = "2026-01-02_03-04-05-0700"

// writeVOD writes a finished session of username into root/rel.
func writeVOD(t *testing.T, root, rel, username string) string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(rel))
	writeFile(t, filepath.Join(dir, "session.log"), 5)
	writeFile(t, filepath.Join(dir, "vod.mp4"), 100)
	if err := recording.WriteManifest(dir, recording.Manifest{
		Platform: "tiktok", Username: username, SessionID: rel,
		Files: []recording.ManifestFile{{Name: "vod.mp4", Bytes: 100}},
	}); err != nil {
		t.Fatal(err)
	}
	return dir
}

// writeRaw writes what a crash leaves of a session of username that recorded
// HLS: a log, the metadata sidecar and one Part.
func writeRaw(t *testing.T, root, rel, username string) string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(rel))
	writeFile(t, filepath.Join(dir, "session.log"), 5)
	writeFile(t, filepath.Join(dir, "pt1_best", "index.m3u8"), 10)
	writeFile(t, filepath.Join(dir, "pt1_best", "000000.ts"), 1000)
	log := vodmeta.NewLog(dir, "tiktok", username, "raw")
	if err := log.SetAccess(recording.AccessSignedOut); err != nil {
		t.Fatal(err)
	}
	return dir
}

func dirs(res Result) (listed, unprocessed []string) {
	for _, s := range res.Sessions {
		listed = append(listed, s.Dir)
	}
	for _, u := range res.Unprocessed {
		unprocessed = append(unprocessed, u.Dir)
	}
	slices.Sort(listed)
	slices.Sort(unprocessed)
	return listed, unprocessed
}

func wantDirs(t *testing.T, what string, got, want []string) {
	t.Helper()
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

// Streamers whose names look like one of a session's own folders are listed,
// and so is everyone beside them, wherever the output template puts the name.
func TestScanStreamersNamedLikeSessionFolders(t *testing.T) {
	names := []string{"ptaylor", "pt", "pt1", "pt1_best", "pt12_1080p", "previews"}
	templates := map[string]func(name string) string{
		"{platform}/{username}/{datetime}":               func(n string) string { return "tiktok/" + n + "/" + stamp },
		"{username}/{datetime}":                          func(n string) string { return n + "/" + stamp },
		"{platform}/{username}_{datetime}":               func(n string) string { return "tiktok/" + n + "_" + stamp },
		"{username}_{datetime}":                          func(n string) string { return n + "_" + stamp },
		"{platform}/{year}/{username}/{month}/{session}": func(n string) string { return "tiktok/2026/" + n + "/01/s" },
	}
	for tmpl, rel := range templates {
		for _, name := range names {
			t.Run(tmpl+" "+name, func(t *testing.T) {
				root := t.TempDir()
				want := []string{writeVOD(t, root, rel("alice"), "alice"), writeVOD(t, root, rel(name), name)}
				raw := writeRaw(t, root, rel(name)+"-raw", name)
				listed, unprocessed := dirs(Scan(t.Context(), []string{root}, nil))
				wantDirs(t, "sessions", listed, want)
				wantDirs(t, "unprocessed", unprocessed, []string{raw})
			})
		}
	}
}

// A Recording that never became a VOD is reported by its Parts, whichever
// writer made them, and counts only its own files.
func TestScanRecognisesParts(t *testing.T) {
	for name, files := range map[string][]string{
		"flv":           {"pt1_best.ts"},
		"flv converted": {"pt1_best.mp4"},
		"webm":          {"pt2_720p.webm"},
		"hls":           {"pt1_best/index.m3u8"},
		"hls segments":  {"pt1_best/000012.m4s"},
		"hls init":      {"pt10_1080p60/init_00.mp4"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			raw := filepath.Join(root, "tiktok", "alice", stamp)
			for _, f := range files {
				writeFile(t, filepath.Join(raw, filepath.FromSlash(f)), 100)
			}
			writeFile(t, filepath.Join(raw, "session.log"), 7)
			vod := writeVOD(t, root, "tiktok/alice/"+stamp+"/nested", "alice")

			res := Scan(t.Context(), []string{root}, nil)
			listed, unprocessed := dirs(res)
			wantDirs(t, "sessions", listed, []string{vod})
			wantDirs(t, "unprocessed", unprocessed, []string{raw})
			if len(res.Unprocessed) == 1 && res.Unprocessed[0].Bytes != 107 {
				t.Errorf("unprocessed bytes = %d, want 107", res.Unprocessed[0].Bytes)
			}
		})
	}
}

// A stray file named like a Part never hides the streamers beside it.
func TestScanStrayPartFileHidesNothing(t *testing.T) {
	root := t.TempDir()
	want := []string{writeVOD(t, root, "tiktok/alice/"+stamp, "alice")}
	writeFile(t, filepath.Join(root, "tiktok", "pt1_copy.mp4"), 10)
	listed, _ := dirs(Scan(t.Context(), []string{root}, nil))
	wantDirs(t, "sessions", listed, want)
}

// A streamer whose name starts with a dot is listed: the sessions in the
// folder name them.
func TestScanListsDotNamedStreamers(t *testing.T) {
	for tmpl, rel := range map[string]string{
		"{platform}/{username}/{datetime}":                "tiktok/.luna./" + stamp,
		"{username}/{datetime}":                           ".luna./" + stamp,
		"{username}_{datetime}":                           ".luna._" + stamp,
		"{platform}/{username}/{year}/{month}/{datetime}": "tiktok/.luna./2026/01/" + stamp,
		// Windows drops a folder name's last dot, and macOS and Windows keep
		// the case a folder was first created with.
		"trailing dot dropped": "tiktok/.luna/" + stamp,
		"other case":           "tiktok/.Luna./" + stamp,
	} {
		t.Run(tmpl, func(t *testing.T) {
			root := t.TempDir()
			vod := writeVOD(t, root, rel, ".luna.")
			raw := writeRaw(t, root, rel+"-raw", ".luna.")
			// Emptied by hand, and first in the folder.
			if err := os.MkdirAll(filepath.Join(filepath.Dir(vod), "2025-emptied"), 0o755); err != nil {
				t.Fatal(err)
			}
			listed, unprocessed := dirs(Scan(t.Context(), []string{root}, nil))
			wantDirs(t, "sessions", listed, []string{vod})
			wantDirs(t, "unprocessed", unprocessed, []string{raw})
		})
	}
}

// A dot-named streamer with only a raw Recording is reported too.
func TestScanReportsDotNamedRawRecording(t *testing.T) {
	root := t.TempDir()
	raw := writeRaw(t, root, "tiktok/.quiet_fox/"+stamp, ".quiet_fox")
	_, unprocessed := dirs(Scan(t.Context(), []string{root}, nil))
	wantDirs(t, "unprocessed", unprocessed, []string{raw})
}

// Hidden folders stay hidden, whatever sessions they hold: trash, snapshots
// and version stores repeat the archive's own layout.
func TestScanSkipsHiddenFolders(t *testing.T) {
	root := t.TempDir()
	want := []string{writeVOD(t, root, "tiktok/alice/"+stamp, "alice")}
	for _, hidden := range []string{
		".vlrec-trash/1767352000-" + stamp,
		".Trashes/501/" + stamp,
		".Trash/" + stamp,
		".Trash-1000/files/" + stamp,
		".Spotlight-V100/Store-V2/x",
		".git/objects/aa",
		".snapshots/1/snapshot/tiktok/alice/" + stamp,
		".recycle/tiktok/alice/" + stamp,
		"tiktok/.stversions/alice/" + stamp,
	} {
		writeVOD(t, root, hidden, "alice")
		writeRaw(t, root, hidden+"-raw", "alice")
	}
	// A dot-named streamer's own sessions don't make a trash theirs.
	writeVOD(t, root, ".Trash-501/files/tiktok/.luna./"+stamp, ".luna.")
	writeVOD(t, root, ".vlrec-trash/1767352000-.luna._"+stamp, ".luna.")
	// Nothing in it says whose it is.
	writeFile(t, filepath.Join(root, ".private", stamp, "vod.mp4"), 10)

	listed, unprocessed := dirs(Scan(t.Context(), []string{root}, nil))
	wantDirs(t, "sessions", listed, want)
	wantDirs(t, "unprocessed", unprocessed, nil)
}

// A root the user configured is scanned even when its own path is hidden.
func TestScanHiddenRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".vods")
	want := []string{writeVOD(t, root, "tiktok/alice/"+stamp, "alice")}
	listed, _ := dirs(Scan(t.Context(), []string{root}, nil))
	wantDirs(t, "sessions", listed, want)
}

// A later walk that reuses the listing keeps a dot-named streamer's VODs.
func TestScanReusingKeepsDotNamedStreamers(t *testing.T) {
	root := t.TempDir()
	vod := writeVOD(t, root, "tiktok/.luna./"+stamp, ".luna.")
	first := Scan(t.Context(), []string{root}, nil)
	again := ScanReusing(t.Context(), []string{root}, nil, byDir(first.Sessions))
	listed, _ := dirs(again)
	wantDirs(t, "sessions", listed, []string{vod})
}
