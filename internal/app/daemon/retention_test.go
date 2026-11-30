package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/retention"
	"github.com/vodlabs-io/recorder/internal/vlapi"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// writeManifestAt writes a vod.json with a start time and session ID.
func writeManifestAt(t *testing.T, dir, sessionID string, start time.Time) {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"version": 1, "platform": "kick", "username": "someone",
		"session_id": sessionID, "total_bytes": 7, "start": start, "end": start.Add(time.Hour),
		"files": []map[string]any{{"name": "vod.mp4", "bytes": 7}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vod.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRetentionTestApp(t *testing.T, root string) *App {
	t.Helper()
	a := newVODTestApp(t, root)
	cfgDir := t.TempDir()
	a.appCfg.Processing.DBPath = filepath.Join(cfgDir, "processing.db")
	a.appCfg.Daemon.ConfigFilePath = filepath.Join(cfgDir, "config.toml")
	a.appCfg.Retention = vlconfig.DefaultRetentionConfig()
	a.initRetention(context.Background())
	if !a.retentionReady() {
		t.Fatalf("retention not ready: %v", a.ret.err)
	}
	t.Cleanup(func() { a.ret.store.Close() })
	return a
}

func TestMarksDecorateTheListingAndGuardDeletes(t *testing.T) {
	root := t.TempDir()
	dir := newSession(t, root, "kick/someone/2026-08-30_12-00-00-0700")
	writeManifestAt(t, dir, "S1", time.Now().Add(-48*time.Hour))
	a := newRetentionTestApp(t, root)
	ctx := context.Background()
	waitIndexed(t, a)

	on := true
	if _, err := a.MarkVODs(ctx, []string{dir}, &on, &on); err != nil {
		t.Fatal(err)
	}
	s := a.ListVODs(ctx).Sessions[0]
	if !s.Favorite || strings.Join(s.ProtectedBy, ",") != "vod,favorite" {
		t.Fatalf("decorated = %+v / %v", s.Favorite, s.ProtectedBy)
	}
	if cached := a.vodIndex.List(ctx).Sessions[0]; cached.Favorite || cached.ProtectedBy != nil {
		t.Fatal("marks leaked into the index's cache")
	}

	if err := a.DeleteVOD(ctx, dir, vlapi.DeleteOptions{Source: "web"}); !errors.Is(err, vlapi.ErrConflict) {
		t.Fatalf("deleting a protected VOD: err = %v, want a conflict", err)
	}
	if err := a.DeleteVOD(ctx, dir, vlapi.DeleteOptions{Source: "web", IncludeProtected: true}); err != nil {
		t.Fatal(err)
	}
	page, err := a.RetentionHistory(ctx, retention.HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Deletions[0].Source != "web" || page.Deletions[0].Cause != retention.ReasonManual {
		t.Fatalf("history = %+v", page.Deletions)
	}
	if _, ok := a.ret.store.Mark("s:S1"); ok {
		t.Fatal("a deleted VOD kept its marks")
	}
}

func TestApplyConfirmsThenCleanupDeletes(t *testing.T) {
	root := t.TempDir()
	old := newSession(t, root, "kick/someone/old")
	writeManifestAt(t, old, "OLD", time.Now().Add(-40*24*time.Hour))
	keep := newSession(t, root, "kick/someone/keep")
	writeManifestAt(t, keep, "KEEP", time.Now().Add(-50*24*time.Hour))
	recent := newSession(t, root, "kick/someone/recent")
	writeManifestAt(t, recent, "NEW", time.Now().Add(-2*24*time.Hour))
	a := newRetentionTestApp(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitIndexed(t, a)
	a.onArchiveScanned(ctx)
	a.startRetention(ctx)

	on := true
	if _, err := a.MarkVODs(ctx, []string{keep}, nil, &on); err != nil {
		t.Fatal(err)
	}
	cfg := vlconfig.RetentionConfig{Enabled: true, MaxAge: "30d", KeepFavorites: true}
	pv, err := a.RetentionApply(ctx, cfg, "")
	if !errors.Is(err, retention.ErrNeedsConfirmation) || pv == nil || pv.VODs != 1 || pv.Items[0].Dir != old {
		t.Fatalf("err = %v, preview = %+v", err, pv)
	}
	if pv.Skipped.Protected != 1 {
		t.Fatalf("skipped = %+v", pv.Skipped)
	}
	if _, err := a.RetentionApply(ctx, cfg, pv.PlanID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(old); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cleanup never deleted the old VOD")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, d := range []string{keep, recent} {
		if _, err := os.Stat(d); err != nil {
			t.Fatalf("%s deleted: %v", d, err)
		}
	}
	b, err := os.ReadFile(a.appCfg.Daemon.ConfigFilePath)
	if err != nil || !strings.Contains(string(b), "max_age = '30d'") && !strings.Contains(string(b), `max_age = "30d"`) {
		t.Fatalf("config not written: %v\n%s", err, b)
	}
	// The folder vanishes when it moves to the trash; the history lists the
	// deletion only once the trash copy is erased, a moment later.
	var page retention.HistoryPage
	for deadline := time.Now().Add(10 * time.Second); ; {
		page, err = a.RetentionHistory(ctx, retention.HistoryQuery{})
		if err != nil || page.Total != 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || page.Total != 1 || page.Deletions[0].Cause != retention.ReasonAge {
		t.Fatalf("history = %+v, %v", page, err)
	}
}

// Put accepts the cleanup status the test app publishes.
func (emptyKV) Put(context.Context, string, []byte) (uint64, error) { return 0, nil }
