package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/diskspace"
	"github.com/vodlabs-io/recorder/internal/vodindex"
)

func TestRecoveredPaths(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		want                []string
	}{
		{"none were down", "", "/a", nil},
		{"all back", "/a\x00/b", "", []string{"/a", "/b"}},
		{"one back", "/a\x00/b", "/b", []string{"/a"}},
		{"still down", "/a", "/a", nil},
	} {
		if got := recoveredPaths(tc.before, tc.after); !slices.Equal(got, tc.want) {
			t.Errorf("%s: recoveredPaths = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// diskKV accepts the disk monitor's publishes.
type diskKV struct{ emptyKV }

func (diskKV) Put(context.Context, string, []byte) (uint64, error) { return 1, nil }

// A folder that comes back between ticks is seen at once when the user asks,
// and the VOD Archive drops it from its unavailable list even while a move
// keeps the archive busy.
func TestRecheckStorageSeesAFolderComeBack(t *testing.T) {
	download := t.TempDir()
	archive := filepath.Join(t.TempDir(), "drive", "VODs")

	a := newVODTestApp(t, download)
	a.natsKV = diskKV{}
	a.diskRecheck = make(chan chan []diskspace.Root)
	a.appCfg.Processing.ArchiveDir = archive
	a.vodIndex = vodindex.New(a.vodScanRoots, nil, time.Hour)
	a.vodIndex.SetBusyCheck(func(context.Context) bool { return true })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go a.runDiskMonitor(ctx)

	roots, err := a.RecheckStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !hasUnknown(roots, archive) {
		t.Fatalf("archive folder reads as reachable before it exists: %+v", roots)
	}
	if got := waitVODScan(t, a).UnavailableRoots; !slices.Contains(got, archive) {
		t.Fatalf("unavailable roots = %v, want %s among them", got, archive)
	}

	if err := os.MkdirAll(archive, 0o755); err != nil {
		t.Fatal(err)
	}
	roots, err = a.RecheckStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if hasUnknown(roots, archive) {
		t.Fatalf("archive folder still unknown after it came back: %+v", roots)
	}
	if got := waitVODScan(t, a).UnavailableRoots; len(got) != 0 {
		t.Errorf("unavailable roots after the re-check = %v, want none", got)
	}
}

// RecheckStorage gives up with its caller rather than waiting on a monitor that
// is not running.
func TestRecheckStorageHonoursContext(t *testing.T) {
	a := &App{diskRecheck: make(chan chan []diskspace.Root)}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := a.RecheckStorage(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
}

func hasUnknown(roots []diskspace.Root, path string) bool {
	for _, r := range roots {
		if r.State == diskspace.StateUnknown && slices.Contains(r.Paths, path) {
			return true
		}
	}
	return false
}

// waitVODScan lists the VOD Archive until no walk is in flight.
func waitVODScan(t *testing.T, a *App) vodindex.Result {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		res := a.vodIndex.List(t.Context())
		if !res.Scanning && !res.ScannedAt.IsZero() {
			return res
		}
		if time.Now().After(deadline) {
			t.Fatal("the VOD Archive scan did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
