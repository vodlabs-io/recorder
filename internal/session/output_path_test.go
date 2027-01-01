package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

func TestRenderOutputDir(t *testing.T) {
	// Fixed instant: 2026-06-02 09:30:05 in a -0700 zone (== 16:30:05 UTC,
	// which is Unix epoch 1780417805). Using a non-UTC zone verifies that
	// calendar components use local time while {timestamp} is UTC.
	ts := time.Date(2026, 6, 2, 9, 30, 5, 0, time.FixedZone("-0700", -7*60*60))

	const (
		platform  = "tiktok"
		username  = "alice"
		sessionID = "V1StGXR8Z5"
	)

	tests := []struct {
		name string
		tmpl string
		want string
	}{
		{
			name: "empty falls back to default",
			tmpl: "",
			want: "tiktok/alice/2026-06-02_09-30-05-0700",
		},
		{
			name: "default template",
			tmpl: vlconfig.DefaultOutputTemplate,
			want: "tiktok/alice/2026-06-02_09-30-05-0700",
		},
		{
			name: "every placeholder",
			tmpl: "{platform}/{username}/{session_id}/{datetime}/{date}/{time}/" +
				"{year}/{month}/{day}/{hour}/{minute}/{second}/{utc_offset}/{timestamp}",
			want: "tiktok/alice/V1StGXR8Z5/2026-06-02_09-30-05-0700/2026-06-02/09-30-05/" +
				"2026/06/02/09/30/05/-0700/1780417805",
		},
		{
			name: "custom rearranged",
			tmpl: "{year}/{month}/{day}/{platform}-{username}",
			want: "2026/06/02/tiktok-alice",
		},
		{
			name: "unknown placeholder left literal",
			tmpl: "{platform}/{usrname}/{datetime}",
			want: "tiktok/{usrname}/2026-06-02_09-30-05-0700",
		},
		{
			name: "absolute Windows path falls back to default",
			tmpl: `D:\Media\Loop\Download\{username}`,
			want: "tiktok/alice/2026-06-02_09-30-05-0700",
		},
		{
			name: "absolute Unix path falls back to default",
			tmpl: "/mnt/recordings/{platform}/{username}",
			want: "tiktok/alice/2026-06-02_09-30-05-0700",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := renderOutputDir(tt.tmpl, platform, username, sessionID, ts); got != tt.want {
				t.Errorf("renderOutputDir() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Issue 144: a template that cannot tell sessions apart made every session of
// a Streamer record into one folder, and each overwrote the last one's videos.
func TestSessionDirGivesEverySessionItsOwnFolder(t *testing.T) {
	zone := time.FixedZone("-0800", -8*60*60)
	first := time.Date(2026, 11, 30, 20, 15, 0, 0, zone)
	later := first.Add(3 * time.Hour)

	tests := []struct {
		name  string
		tmpl  string
		want1 string // first session's folder, relative to the download folder
		want2 string // a later session of the same Streamer
	}{
		{
			name:  "default template is used as it is",
			tmpl:  "",
			want1: "tiktok/alice/2026-11-30_20-15-00-0800",
			want2: "tiktok/alice/2026-11-30_23-15-00-0800",
		},
		{
			name:  "a session ID is enough",
			tmpl:  "{platform}/{username}/{session_id}",
			want1: "tiktok/alice/S1",
			want2: "tiktok/alice/S2",
		},
		{
			name:  "date and time to the second is enough",
			tmpl:  "{year}/{month}/{day}/{username}-{hour}{minute}{second}",
			want1: "2026/11/30/alice-201500",
			want2: "2026/11/30/alice-231500",
		},
		{
			name:  "a folder per Streamer gets the start time in its name",
			tmpl:  "{platform}/{username}",
			want1: "tiktok/alice_2026-11-30_20-15-00-0800",
			want2: "tiktok/alice_2026-11-30_23-15-00-0800",
		},
		{
			name:  "a folder per day gets the start time in its name",
			tmpl:  "{platform}/{username}/{date}",
			want1: "tiktok/alice/2026-11-30_2026-11-30_20-15-00-0800",
			want2: "tiktok/alice/2026-11-30_2026-11-30_23-15-00-0800",
		},
		{
			name:  "the download folder itself",
			tmpl:  ".",
			want1: "2026-11-30_20-15-00-0800",
			want2: "2026-11-30_23-15-00-0800",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir1, err := sessionDir(root, tt.tmpl, "tiktok", "alice", "S1", first)
			if err != nil {
				t.Fatalf("first sessionDir: %v", err)
			}
			wantDir(t, root, dir1, tt.want1)
			// The first session records and produces its video.
			writeFile(t, filepath.Join(dir1, "vod.mp4"), "first")

			dir2, err := sessionDir(root, tt.tmpl, "tiktok", "alice", "S2", later)
			if err != nil {
				t.Fatalf("second sessionDir: %v", err)
			}
			wantDir(t, root, dir2, tt.want2)
			writeFile(t, filepath.Join(dir2, "vod.mp4"), "second")
			if got := readFile(t, filepath.Join(dir1, "vod.mp4")); got != "first" {
				t.Errorf("first session's vod.mp4 = %q, want it untouched", got)
			}
		})
	}
}

// A config holding a full path as its template still records, inside the
// download folder in the default layout. Joined under the download folder, a
// Windows drive's colon failed every recording.
func TestSessionDirRecordsAFullPathTemplateInsideTheDownloadFolder(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.FixedZone("+0100", 60*60))
	for _, tmpl := range []string{
		`D:\Media\Loop\Download\{platform}\{username}`,
		"/mnt/recordings/{platform}/{username}",
	} {
		t.Run(tmpl, func(t *testing.T) {
			root := t.TempDir()
			dir, err := sessionDir(root, tmpl, "tiktok", "alice", "S1", now)
			if err != nil {
				t.Fatalf("sessionDir: %v", err)
			}
			wantDir(t, root, dir, "tiktok/alice/2026-12-15_09-00-00+0100")
		})
	}
}

// Two Streamers starting in the same second under a template without the
// Streamer in it would have recorded into one folder at once.
func TestSessionDirNeverJoinsAnExistingFolder(t *testing.T) {
	now := time.Date(2026, 11, 30, 20, 15, 0, 0, time.FixedZone("-0800", -8*60*60))

	for tmpl, want := range map[string]string{
		"{platform}":            "tiktok_2026-11-30_20-15-00-0800",
		"{platform}/{datetime}": "tiktok/2026-11-30_20-15-00-0800",
	} {
		t.Run(tmpl, func(t *testing.T) {
			root := t.TempDir()
			alice, err := sessionDir(root, tmpl, "tiktok", "alice", "S1", now)
			if err != nil {
				t.Fatalf("alice: %v", err)
			}
			bob, err := sessionDir(root, tmpl, "tiktok", "bob", "S2", now)
			if err != nil {
				t.Fatalf("bob: %v", err)
			}
			wantDir(t, root, alice, want)
			wantDir(t, root, bob, want+"_S2")
		})
	}
}

// A folder per Streamer that a recorder before this fix recorded straight into
// is left alone, and the new session is not put inside it either: the VOD
// Archive would list and delete that folder as one VOD, the new one with it.
func TestSessionDirLeavesAnOlderSharedFolderAlone(t *testing.T) {
	root := t.TempDir()
	older := filepath.Join(root, "tiktok", "alice")
	writeFile(t, filepath.Join(older, "vod.mp4"), "older")

	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.FixedZone("-0800", -8*60*60))
	dir, err := sessionDir(root, "{platform}/{username}", "tiktok", "alice", "S1", now)
	if err != nil {
		t.Fatalf("sessionDir: %v", err)
	}
	wantDir(t, root, dir, "tiktok/alice_2026-12-01_09-00-00-0800")
	if got := readFile(t, filepath.Join(older, "vod.mp4")); got != "older" {
		t.Errorf("older vod.mp4 = %q, want it untouched", got)
	}
	if entries, _ := os.ReadDir(older); len(entries) != 1 {
		t.Errorf("older folder holds %d entries, want only its own vod.mp4", len(entries))
	}
}

// The folder a session reports is the one a listing of the download folder
// shows, on whatever system the test runs.
func TestSessionDirMatchesTheListing(t *testing.T) {
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.FixedZone("+0100", 60*60))
	for _, username := range []string{"luna", "luna.", "luna..", "luna ", ".luna.", "..."} {
		for _, tmpl := range []string{"", "{platform}/{username}", "{datetime}/{username}"} {
			root := t.TempDir()
			dir, err := sessionDir(root, tmpl, "tiktok", username, "S1", now)
			if err != nil {
				t.Errorf("sessionDir(%q, %q): %v", tmpl, username, err)
				continue
			}
			if listed := deepestDir(t, root); listed != dir {
				t.Errorf("sessionDir(%q, %q) = %q, listed as %q", tmpl, username, dir, listed)
			}
		}
	}
}

func TestSessionDirDropsWhatWindowsDrops(t *testing.T) {
	onWindows(t)
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.FixedZone("+0100", 60*60))
	const stamp = "2026-12-21_20-00-00+0100"
	for _, tt := range []struct{ tmpl, username, want string }{
		{"", "luna.", "tiktok/luna/" + stamp},
		{"", "luna. .", "tiktok/luna/" + stamp},
		{"", ".luna", "tiktok/.luna/" + stamp},
		{"", "...", "tiktok/" + stamp},
		{"{datetime}/{username}", "luna.", stamp + "/luna"},
		{"{username}./{session_id}", "luna", "luna/S1"},
		// The start time ends the name, so the dot stays.
		{"{platform}/{username}", "luna.", "tiktok/luna._" + stamp},
	} {
		root := t.TempDir()
		dir, err := sessionDir(root, tt.tmpl, "tiktok", tt.username, "S1", now)
		if err != nil {
			t.Errorf("sessionDir(%q, %q): %v", tt.tmpl, tt.username, err)
			continue
		}
		wantDir(t, root, dir, tt.want)
	}
}

// "luna" and "luna." are two Streamers with one folder on Windows, and may
// start recording in the same second.
func TestSessionDirKeepsStreamersSharingAFolderApart(t *testing.T) {
	onWindows(t)
	root := t.TempDir()
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.FixedZone("+0100", 60*60))
	luna, err := sessionDir(root, "", "tiktok", "luna", "S1", now)
	if err != nil {
		t.Fatalf("luna: %v", err)
	}
	lunaDot, err := sessionDir(root, "", "tiktok", "luna.", "S2", now)
	if err != nil {
		t.Fatalf("luna.: %v", err)
	}
	wantDir(t, root, luna, "tiktok/luna/2026-12-21_20-00-00+0100")
	wantDir(t, root, lunaDot, "tiktok/luna/2026-12-21_20-00-00+0100_S2")
}

// onWindows makes session folders follow Windows' naming rules for one test.
func onWindows(t *testing.T) {
	t.Helper()
	was := hostOS
	hostOS = "windows"
	t.Cleanup(func() { hostOS = was })
}

// deepestDir follows the only folder in each folder down from root, by the
// names the listings give.
func deepestDir(t *testing.T, root string) string {
	t.Helper()
	for {
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			return root
		}
		root = filepath.Join(root, entries[0].Name())
	}
}

func TestNamesSessionsApart(t *testing.T) {
	for tmpl, want := range map[string]bool{
		vlconfig.DefaultOutputTemplate:                true,
		"{session_id}":                                true,
		"{platform}/{timestamp}":                      true,
		"{date}/{username}_{time}":                    true,
		"{year}-{month}-{day}_{hour}{minute}{second}": true,
		"{platform}/{username}":                       false,
		"{platform}":                                  false,
		"{username}/{date}":                           false,
		"{year}/{month}/{day}/{username}":             false,
		"{username}/{time}":                           false,
		"{date}_{hour}-{minute}":                      false,
		"":                                            false,
	} {
		if got := namesSessionsApart(tmpl); got != want {
			t.Errorf("namesSessionsApart(%q) = %v, want %v", tmpl, got, want)
		}
	}
}

func wantDir(t *testing.T, root, got, wantRel string) {
	t.Helper()
	if want := filepath.Join(root, filepath.FromSlash(wantRel)); got != want {
		t.Errorf("session folder = %q, want %q", got, want)
	}
	if info, err := os.Stat(got); err != nil || !info.IsDir() {
		t.Errorf("session folder %q was not created: %v", got, err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
