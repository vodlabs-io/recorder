package retention

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

type fakeEnv struct {
	mu      sync.Mutex
	vods    []Candidate
	disks   []Disk
	saved   *vlconfig.RetentionConfig
	deleted []string
	status  Status
	free    func(Disk) int64
}

func (e *fakeEnv) Snapshot(context.Context) (Snapshot, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var live []Candidate
	for _, v := range e.vods {
		if exists(v.Dir) {
			live = append(live, v)
		}
	}
	return Snapshot{VODs: live, Disks: e.disks, Scanned: true}, nil
}
func (e *fakeEnv) Recheck(context.Context, Candidate) error { return nil }
func (e *fakeEnv) Deleted(dir string) {
	e.mu.Lock()
	e.deleted = append(e.deleted, dir)
	e.mu.Unlock()
}
func (e *fakeEnv) FreeBytes(_ context.Context, d Disk) (int64, bool) {
	if e.free != nil {
		return e.free(d), true
	}
	return d.Free, true
}
func (e *fakeEnv) SavePolicy(c vlconfig.RetentionConfig) error { e.saved = &c; return nil }
func (e *fakeEnv) Publish(_ context.Context, s Status) {
	e.mu.Lock()
	e.status = s
	e.mu.Unlock()
}

func newCleaner(t *testing.T, n int, daysFrom float64) (*Cleaner, *fakeEnv, *Store) {
	t.Helper()
	s := openStore(t)
	root := t.TempDir()
	env := &fakeEnv{}
	for i := 0; i < n; i++ {
		c := makeVOD(t, root, fmt.Sprintf("v%02d", i))
		c.Start = now.Add(-time.Duration((daysFrom + float64(i)) * float64(day)))
		c.End = c.Start.Add(time.Hour)
		env.vods = append(env.vods, c)
	}
	c := NewCleaner(env, s, &Deleter{Store: s}, Policy{KeepFavorites: true}, nil)
	c.SetClock(func() time.Time { return now })
	return c, env, s
}

func TestApplyNeedsTheConfirmedPreview(t *testing.T) {
	ctx := context.Background()
	c, env, _ := newCleaner(t, 3, 20) // ages 20, 21, 22 days
	cfg := configOf("21d", "", "")
	pv, err := c.Apply(ctx, cfg, "")
	if !errors.Is(err, ErrNeedsConfirmation) || pv == nil || pv.VODs != 1 {
		t.Fatalf("err=%v preview=%+v", err, pv)
	}
	if env.saved != nil {
		t.Fatal("saved without confirmation")
	}
	// A preview of a different policy doesn't confirm this one.
	other, err := c.Preview(ctx, ptr(configOf("20d", "", "")))
	must(t, err)
	if _, err := c.Apply(ctx, cfg, other.PlanID); !errors.Is(err, ErrNeedsConfirmation) {
		t.Fatalf("err = %v", err)
	}
	pv2, err := c.Preview(ctx, &cfg)
	must(t, err)
	if _, err := c.Apply(ctx, cfg, pv2.PlanID); err != nil {
		t.Fatal(err)
	}
	if env.saved == nil || !c.Policy().Active() {
		t.Fatal("policy not applied")
	}
	c.run(ctx, <-c.trig)
	if len(env.deleted) != 1 {
		t.Fatalf("deleted %v", env.deleted)
	}
}

func TestApplyWithoutImmediateDeletionsNeedsNoConfirmation(t *testing.T) {
	c, env, _ := newCleaner(t, 2, 1)
	if _, err := c.Apply(context.Background(), configOf("30d", "", ""), ""); err != nil {
		t.Fatal(err)
	}
	if env.saved == nil {
		t.Fatal("not saved")
	}
}

func TestSafetyStopPausesAndResumeDeletes(t *testing.T) {
	ctx := context.Background()
	c, env, s := newCleaner(t, 30, 5) // ages 5..34; 24 are past 10 days
	p, _ := ParsePolicy(configOf("10d", "", ""))
	c.policy = p
	c.run(ctx, trigger{kind: TriggerSchedule})
	if len(env.deleted) != 0 {
		t.Fatal("safety stop deleted")
	}
	pz := c.pause(ctx)
	if pz == nil || pz.Kind != PauseSafetyStop || pz.VODs != 24 {
		t.Fatalf("pause = %+v", pz)
	}
	// Scheduled runs stay paused while the condition holds.
	c.run(ctx, trigger{kind: TriggerSchedule})
	if len(env.deleted) != 0 {
		t.Fatal("deleted while paused")
	}
	pv, err := c.Preview(ctx, nil)
	must(t, err)
	must(t, c.RunNow(pv.PlanID, true))
	c.run(ctx, <-c.trig)
	if len(env.deleted) != 24 || c.pause(ctx) != nil {
		t.Fatalf("deleted %d, pause %+v", len(env.deleted), c.pause(ctx))
	}
	last, err := s.LastRun(ctx)
	must(t, err)
	if last == nil || last.Deleted != 24 || !last.Confirmed {
		t.Fatalf("last run = %+v", last)
	}
}

func TestStoreResetPausesUntilReviewed(t *testing.T) {
	ctx := context.Background()
	c, env, _ := newCleaner(t, 2, 40)
	p, _ := ParsePolicy(configOf("30d", "", ""))
	c.policy = p
	c.StoreReset(ctx)
	c.run(ctx, trigger{kind: TriggerSchedule})
	if len(env.deleted) != 0 {
		t.Fatal("deleted after a store reset")
	}
}

func TestFloorStopsWhenDeletingFreesNothing(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	root := t.TempDir()
	env := &fakeEnv{disks: []Disk{{ID: "disk1", Paths: []string{root}, Known: true, Free: 6 * gib, Total: 100 * gib}}}
	for i := 0; i < 6; i++ {
		v := makeVOD(t, root, fmt.Sprintf("v%d", i))
		// Pretend each is 1 GiB so the plan needs several to reach the floor.
		v.Bytes = gib
		v.Start = now.Add(-time.Duration(10+i) * day)
		env.vods = append(env.vods, v)
	}
	env.free = func(d Disk) int64 { return d.Free } // snapshots keep every block
	c := NewCleaner(env, s, &Deleter{Store: s}, Policy{}, nil)
	c.SetClock(func() time.Time { return now })
	c.settle = time.Millisecond
	p, _ := ParsePolicy(configOf("", "", "10GiB"))
	c.policy = p
	start := time.Now()
	c.run(ctx, trigger{kind: TriggerLowSpace})
	if time.Since(start) > 30*time.Second {
		t.Fatal("too slow")
	}
	// The gain check runs once 2 GiB should have come back, then stops.
	if n := len(env.deleted); n != 2 {
		t.Fatalf("deleted %d, want 2", n)
	}
	if _, ok := c.notGaining["disk1"]; !ok {
		t.Fatal("no attention for a disk that frees nothing")
	}
	// Oldest first: v5 and v4 went; the four younger ones stay.
	for _, v := range env.vods[:4] {
		if _, err := os.Stat(v.Dir); err != nil {
			t.Fatalf("%s deleted after the stop", v.Dir)
		}
	}
}

func ptr[T any](v T) *T { return &v }
