package retention

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

func configOf(age, size, free string) vlconfig.RetentionConfig {
	return vlconfig.RetentionConfig{Enabled: true, MaxAge: age, MaxStorage: size, MinFreeSpace: free, KeepFavorites: true}
}

func openStore(t *testing.T) *Store {
	t.Helper()
	s, created, err := Open(context.Background(), filepath.Join(t.TempDir(), "vods.db"))
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("a new store should report created")
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestInheritance(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	on, off := true, false
	a := Seen{Key: "s:a", Dir: "/rec/a", Platform: "twitch", Username: "kai"}
	if err := s.SetMarks(ctx, []Seen{a}, nil, &on, now); err != nil {
		t.Fatal(err)
	}
	streamer := Rule{Scope: ScopeStreamer, Platform: "twitch", Username: "kai"}
	platform := Rule{Scope: ScopePlatform, Platform: "twitch"}
	must(t, s.SetRule(ctx, streamer, true, now))
	must(t, s.SetRule(ctx, platform, true, now))

	eq(t, s.Sources("s:a", "twitch", "kai", true), []string{SourceVOD, SourceStreamer, SourcePlatform})
	eq(t, s.Sources("s:b", "twitch", "kai", true), []string{SourceStreamer, SourcePlatform})

	// Removing the Streamer's rule leaves the VOD's own and the platform's.
	must(t, s.SetRule(ctx, streamer, false, now))
	eq(t, s.Sources("s:a", "twitch", "kai", true), []string{SourceVOD, SourcePlatform})
	must(t, s.SetRule(ctx, platform, false, now))
	eq(t, s.Sources("s:a", "twitch", "kai", true), []string{SourceVOD})
	eq(t, s.Sources("s:b", "twitch", "kai", true), []string{})

	// Removing the VOD's own rule while a parent protects it keeps the parent.
	must(t, s.SetRule(ctx, streamer, true, now))
	must(t, s.SetMarks(ctx, []Seen{a}, nil, &off, now))
	eq(t, s.Sources("s:a", "twitch", "kai", true), []string{SourceStreamer})

	// A favorite protects only while Keep favorites is on.
	must(t, s.SetMarks(ctx, []Seen{{Key: "s:c", Platform: "kick", Username: "x"}}, &on, nil, now))
	eq(t, s.Sources("s:c", "kick", "x", true), []string{SourceFavorite})
	eq(t, s.Sources("s:c", "kick", "x", false), []string{})
}

func TestMarksSurviveReopenAndMoves(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "vods.db")
	s, _, err := Open(ctx, path)
	must(t, err)
	on := true
	must(t, s.SetMarks(ctx, []Seen{{Key: "s:a", Dir: "/dl/a", Root: "/dl"}}, &on, nil, now))
	// Moved to the Archive folder: same key, new place.
	must(t, s.Observe(ctx, []Seen{{Key: "s:a", Dir: "/nas/a", Root: "/nas"}}, now.Add(time.Hour)))
	s.Close()

	s, created, err := Open(ctx, path)
	must(t, err)
	defer s.Close()
	if created {
		t.Fatal("reopened store reported created")
	}
	m, ok := s.Mark("s:a")
	if !ok || !m.Favorite || m.Dir != "/nas/a" || !m.FirstSeen.Equal(now.Truncate(time.Second)) {
		t.Fatalf("mark = %+v", m)
	}
}

func TestMissingMarksArePrunedLater(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	on := true
	must(t, s.SetMarks(ctx, []Seen{{Key: "s:a"}}, &on, nil, now))
	must(t, s.Observe(ctx, []Seen{{Key: "s:b"}}, now))
	must(t, s.MarkMissing(ctx, []string{"s:a", "s:b"}, now))
	if _, ok := s.Mark("s:b"); ok {
		t.Fatal("an unmarked missing VOD should be dropped")
	}
	if m, _ := s.Mark("s:a"); m.MissingSince.IsZero() {
		t.Fatal("a marked missing VOD should be stamped")
	}
	gone, err := s.PruneMissing(ctx, now.Add(-time.Hour))
	must(t, err)
	if len(gone) != 0 {
		t.Fatal("pruned too early")
	}
	gone, err = s.PruneMissing(ctx, now.Add(time.Hour))
	must(t, err)
	if len(gone) != 1 {
		t.Fatalf("pruned %d", len(gone))
	}
}

func makeVOD(t *testing.T, root, name string) Candidate {
	t.Helper()
	dir := filepath.Join(root, "twitch", "kai", name)
	must(t, os.MkdirAll(filepath.Join(dir, "previews"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "vod.mp4"), make([]byte, 1000), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "previews", "x.jpg"), make([]byte, 24), 0o644))
	c := vod(name, 40, 1000)
	c.Dir, c.Root = dir, root
	return c
}

func TestDeleteCommitsAndRecordsHistory(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	root := t.TempDir()
	c := makeVOD(t, root, "a")
	on := true
	must(t, s.SetMarks(ctx, []Seen{{Key: c.Key, Dir: c.Dir}}, &on, nil, now))
	d := &Deleter{Store: s}
	row, err := d.Delete(ctx, Request{Cause: ReasonManual, Summary: "Deleted by you in the app", Source: "app", VOD: c})
	must(t, err)
	if row.State != StateDeleted || row.Bytes != 1024 {
		t.Fatalf("row = %+v", row)
	}
	if exists(c.Dir) || exists(filepath.Join(root, "twitch")) || exists(filepath.Join(root, TrashDirName)) {
		t.Fatal("folders left behind")
	}
	if !exists(root) {
		t.Fatal("removed the root")
	}
	if _, ok := s.Mark(c.Key); ok {
		t.Fatal("marks of a deleted VOD should go")
	}
	page, err := s.History(ctx, HistoryQuery{})
	must(t, err)
	if page.Total != 1 || page.Deletions[0].Source != "app" {
		t.Fatalf("history = %+v", page)
	}
}

func TestDeleteRefusedByRecheck(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	c := makeVOD(t, t.TempDir(), "a")
	d := &Deleter{Store: s}
	_, err := d.Delete(ctx, Request{RunID: 7, Cause: ReasonAge, VOD: c,
		Recheck: func() error { return errors.New("protected") }})
	if !errors.Is(err, ErrRefused) || !exists(c.Dir) {
		t.Fatalf("err = %v, exists = %v", err, exists(c.Dir))
	}
}

func TestDeleteRefusesTheRootItself(t *testing.T) {
	s := openStore(t)
	root := t.TempDir()
	c := vod("root", 40, 1)
	c.Dir, c.Root = root, root
	if _, err := (&Deleter{Store: s}).Delete(context.Background(), Request{VOD: c}); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v", err)
	}
}

// Recovery from a crash between every pair of steps converges: the VOD is
// either whole and listed, or gone with a history entry.
func TestRecoverAfterCrash(t *testing.T) {
	ctx := context.Background()
	for _, step := range []string{"planned", "before_rename", "after_rename", "erasing"} {
		t.Run(step, func(t *testing.T) {
			s := openStore(t)
			root := t.TempDir()
			c := makeVOD(t, root, "a")
			trash := filepath.Join(root, TrashDirName, "1-a")
			row := Deletion{RunID: 1, Cause: ReasonAge, Key: c.Key, Dir: c.Dir, Root: root, TrashPath: trash}
			run := Run{Trigger: TriggerSchedule, State: RunRunning, StartedAt: now}
			must(t, s.BeginRun(ctx, &run))
			row.RunID = run.ID
			switch step {
			case "planned":
				row.State = StatePlanned
			case "before_rename":
				row.State = StateTrashing
			case "after_rename":
				row.State = StateTrashing
				must(t, os.MkdirAll(filepath.Dir(trash), 0o755))
				must(t, os.Rename(c.Dir, trash))
			case "erasing":
				row.State, row.TrashPath = StateErasing, c.Dir
				must(t, os.Remove(filepath.Join(c.Dir, "vod.mp4")))
			}
			must(t, s.InsertDeletion(ctx, &row))

			var mu sync.Mutex
			suppressed := map[string]bool{}
			d := &Deleter{Store: s, Suppress: func(dir string, on bool) {
				mu.Lock()
				suppressed[dir] = on
				mu.Unlock()
			}}
			erase, err := d.Recover(ctx)
			must(t, err)
			d.FinishErases(ctx, erase)

			rows, err := s.Unsettled(ctx)
			must(t, err)
			if len(rows) != 0 {
				t.Fatalf("unsettled after recovery: %+v", rows)
			}
			switch step {
			case "planned", "before_rename":
				if !exists(filepath.Join(c.Dir, "vod.mp4")) {
					t.Fatal("an uncommitted deletion must leave the VOD whole")
				}
			default:
				if exists(c.Dir) || exists(trash) {
					t.Fatal("a committed deletion must be erased")
				}
			}
			if step == "erasing" && suppressed[c.Dir] {
				t.Fatal("suppression not lifted after the erase")
			}
			runs, err := s.RunsInState(ctx, RunInterrupted)
			must(t, err)
			if len(runs) != 1 {
				t.Fatalf("interrupted runs = %d", len(runs))
			}
		})
	}
}

func TestClaim(t *testing.T) {
	dir := t.TempDir()
	if ok, _ := Claim(dir, "me", "MacBook", now); !ok {
		t.Fatal("first claim refused")
	}
	if ok, other := Claim(dir, "them", "Desktop", now.Add(time.Hour)); ok || other != "MacBook" {
		t.Fatalf("ok=%v other=%q", ok, other)
	}
	if ok, _ := Claim(dir, "them", "Desktop", now.Add(8*24*time.Hour)); !ok {
		t.Fatal("a stale claim should be taken over")
	}
	Release(dir, "them")
	if exists(filepath.Join(dir, ClaimFileName)) {
		t.Fatal("release left the claim")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
