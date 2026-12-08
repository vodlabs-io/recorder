package retention

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const gib = int64(1) << 30

var now = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// vod builds a Ready VOD recorded daysAgo days before now, first seen long ago.
func vod(name string, daysAgo float64, size int64) Candidate {
	start := now.Add(-time.Duration(daysAgo * float64(24*time.Hour)))
	return Candidate{
		Key: "s:" + name, Dir: "/rec/twitch/kai/" + name, Root: "/rec", Device: "disk1",
		Platform: "twitch", Username: "kai", Start: start, End: start.Add(time.Hour),
		Bytes: size, FirstSeen: now.Add(-90 * 24 * time.Hour), Ready: true,
	}
}

func keys(p Plan) []string {
	out := make([]string, 0, len(p.Items))
	for _, it := range p.Items {
		out = append(out, it.Key)
	}
	return out
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestPlanMaxAge(t *testing.T) {
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxAge: 30 * day},
		VODs: []Candidate{vod("a", 40, gib), vod("b", 31, gib), vod("c", 29, gib)}}
	p := Make(in)
	eq(t, keys(p), []string{"s:a", "s:b"})
	if p.Items[0].Reason != ReasonAge {
		t.Fatalf("reason = %s", p.Items[0].Reason)
	}
}

func TestPlanStorageLimitOldestFirst(t *testing.T) {
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxStorage: 10 * gib},
		VODs: []Candidate{vod("new", 2, 4*gib), vod("old", 9, 4*gib), vod("mid", 5, 4*gib), vod("older", 8, 2*gib)}}
	// 14 GiB, limit 10: the oldest goes first, then the next until under.
	eq(t, keys(Make(in)), []string{"s:old"})
	in.Policy.MaxStorage = 7 * gib
	eq(t, keys(Make(in)), []string{"s:old", "s:older", "s:mid"})
}

func TestPlanLiveBytesCount(t *testing.T) {
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxStorage: 10 * gib}, LiveBytes: 3 * gib,
		VODs: []Candidate{vod("a", 9, 4*gib), vod("b", 5, 4*gib)}}
	eq(t, keys(Make(in)), []string{"s:a"})
}

func TestPlanFreeFloorPerDisk(t *testing.T) {
	a, b := vod("a", 9, 4*gib), vod("b", 8, 4*gib)
	b.Device = "nas"
	c := vod("c", 7, 4*gib)
	c.Device = "nas"
	in := Input{Now: now, Policy: Policy{Enabled: true, MinFree: 50 * gib},
		VODs: []Candidate{a, b, c},
		Disks: []Disk{{ID: "disk1", Known: true, Free: 100 * gib, Total: 500 * gib},
			{ID: "nas", Known: true, Free: 45 * gib, Total: 4000 * gib}}}
	// Only the NAS is under its floor; its oldest VODs go, never disk1's.
	eq(t, keys(Make(in)), []string{"s:b", "s:c"})
}

func TestPlanQueuedMovesAddDemand(t *testing.T) {
	a := vod("a", 9, 4*gib)
	in := Input{Now: now, Policy: Policy{Enabled: true, MinFree: 10 * gib}, VODs: []Candidate{a},
		Disks: []Disk{{ID: "disk1", Known: true, Free: 12 * gib, Total: 500 * gib, Demand: 3 * gib}}}
	eq(t, keys(Make(in)), []string{"s:a"})
}

func TestPlanNeverTouches(t *testing.T) {
	ro := vod("ro", 90, gib)
	ro.ReadOnly = true
	prot := vod("prot", 90, gib)
	prot.Protected = []string{SourceStreamer}
	busy := vod("busy", 90, gib)
	busy.Busy = true
	notReady := vod("proc", 90, gib)
	notReady.Ready = false
	inUse := vod("playing", 90, gib)
	inUse.InUse = true
	off := vod("offline", 90, gib)
	off.Unreachable = true
	claimed := vod("claimed", 90, gib)
	claimed.Claimed = true
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxAge: day, MaxStorage: gib, MinFree: 10 * gib},
		VODs:  []Candidate{ro, prot, busy, notReady, inUse, off, claimed},
		Disks: []Disk{{ID: "disk1", Known: true, Free: gib, Total: 100 * gib}}}
	p := Make(in)
	eq(t, keys(p), []string{})
	if p.Skipped.Protected != 1 || p.Skipped.Busy != 2 || p.Skipped.InUse != 1 ||
		p.Skipped.Unreachable != 1 || p.Skipped.Claimed != 1 {
		t.Fatalf("skipped = %+v", p.Skipped)
	}
	if p.Managed != 6 {
		t.Fatalf("managed = %d, want 6 (the Scan folder VOD is not counted)", p.Managed)
	}
}

func TestPlanFreshRecordingsKeptFromCapacityNotAge(t *testing.T) {
	fresh := vod("fresh", 0.2, 8*gib)
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxStorage: gib}, VODs: []Candidate{fresh}}
	p := Make(in)
	eq(t, keys(p), []string{})
	if p.Skipped.Fresh != 1 {
		t.Fatalf("skipped = %+v", p.Skipped)
	}
	// An age under a day is the user's explicit choice.
	in.Policy = Policy{Enabled: true, MaxAge: time.Hour}
	eq(t, keys(Make(in)), []string{"s:fresh"})
}

func TestPlanNewToArchiveWaitsUnlessConfirmed(t *testing.T) {
	imp := vod("import", 400, gib)
	imp.FirstSeen = now.Add(-time.Hour)
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxAge: 30 * day}, VODs: []Candidate{imp}}
	p := Make(in)
	eq(t, keys(p), []string{})
	if p.Skipped.NewToArchive != 1 {
		t.Fatalf("skipped = %+v", p.Skipped)
	}
	in.Confirmed = map[string]bool{"s:import": true}
	eq(t, keys(Make(in)), []string{"s:import"})
}

func TestPlanConfirmedRunDeletesOnlyConfirmed(t *testing.T) {
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxAge: 30 * day},
		VODs:      []Candidate{vod("a", 40, gib), vod("b", 41, gib)},
		Confirmed: map[string]bool{"s:a": true}}
	eq(t, keys(Make(in)), []string{"s:a"})
}

func TestPlanSafetyStop(t *testing.T) {
	var vods []Candidate
	for i := 0; i < 40; i++ {
		vods = append(vods, vod(fmt.Sprintf("v%02d", i), float64(10+i), gib))
	}
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxAge: 30 * day}, VODs: vods}
	// 20 of 40 are past the age: more than 10 and more than a quarter.
	if !Make(in).SafetyStop {
		t.Fatal("unattended mass deletion should stop")
	}
	in.Confirmed = map[string]bool{}
	for _, v := range vods {
		in.Confirmed[v.Key] = true
	}
	if Make(in).SafetyStop {
		t.Fatal("a confirmed run never stops")
	}
	in.Confirmed = nil
	in.Policy.MaxAge = 48 * day // 2 VODs: steady state
	if Make(in).SafetyStop {
		t.Fatal("a small run should not stop")
	}
}

func TestPlanUnreachableLimitStillDeletesTheRest(t *testing.T) {
	prot := vod("prot", 50, 20*gib)
	prot.Protected = []string{SourceVOD}
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxStorage: 10 * gib},
		VODs: []Candidate{prot, vod("a", 10, gib), vod("b", 9, gib)}}
	p := Make(in)
	eq(t, keys(p), []string{"s:a", "s:b"})
	if len(p.Warnings) != 1 || p.Warnings[0].Code != "limit_unreachable" {
		t.Fatalf("warnings = %+v", p.Warnings)
	}
	if p.Skipped.Protected != 1 {
		t.Fatalf("skipped = %+v", p.Skipped)
	}
}

func TestPlanFloorBiggerThanDisk(t *testing.T) {
	in := Input{Now: now, Policy: Policy{Enabled: true, MinFree: 600 * gib}, VODs: []Candidate{vod("a", 10, gib)},
		Disks: []Disk{{ID: "disk1", Known: true, Free: 10 * gib, Total: 500 * gib}}}
	p := Make(in)
	eq(t, keys(p), []string{})
	if len(p.Warnings) != 1 || p.Warnings[0].Code != "floor_too_big" {
		t.Fatalf("warnings = %+v", p.Warnings)
	}
}

func TestPlanUnknownTimesGoLastAndNeverByAge(t *testing.T) {
	u := vod("unknown", 0, 4*gib)
	u.Start, u.End = time.Time{}, time.Time{}
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxAge: day, MaxStorage: 5 * gib},
		VODs: []Candidate{u, vod("a", 3, 4*gib)}}
	// a goes by age; afterwards 4 GiB is under the 5 GiB limit.
	eq(t, keys(Make(in)), []string{"s:a"})
	in.Policy.MaxAge = 0
	in.Policy.MaxStorage = 3 * gib
	eq(t, keys(Make(in)), []string{"s:a", "s:unknown"})
}

// Property: re-planning after applying a plan deletes nothing more, and no
// capacity deletion is surplus.
func TestPlanIsMinimalAndIdempotent(t *testing.T) {
	var vods []Candidate
	for i := 0; i < 30; i++ {
		v := vod(fmt.Sprintf("v%02d", i), float64(2+i), int64(1+i%4)*gib)
		if i%7 == 0 {
			v.Protected = []string{SourceFavorite}
		}
		if i%5 == 0 {
			v.Device = "nas"
		}
		vods = append(vods, v)
	}
	disks := []Disk{{ID: "disk1", Known: true, Free: 20 * gib, Total: 200 * gib},
		{ID: "nas", Known: true, Free: 5 * gib, Total: 1000 * gib}}
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxStorage: 30 * gib, MinFree: 12 * gib},
		VODs: vods, Disks: disks, Confirmed: map[string]bool{}}
	for _, v := range vods {
		in.Confirmed[v.Key] = true
	}
	p := Make(in)
	gone := map[string]bool{}
	freed := map[string]int64{}
	for _, it := range p.Items {
		gone[it.Key] = true
		freed[it.Device] += it.Bytes
		if len(it.Protected) > 0 {
			t.Fatalf("deleted protected %s", it.Key)
		}
	}
	var rest []Candidate
	for _, v := range vods {
		if !gone[v.Key] {
			rest = append(rest, v)
		}
	}
	next := in
	next.VODs = rest
	next.Disks = []Disk{{ID: "disk1", Known: true, Free: 20*gib + freed["disk1"], Total: 200 * gib},
		{ID: "nas", Known: true, Free: 5*gib + freed["nas"], Total: 1000 * gib}}
	if again := Make(next); len(again.Items) != 0 {
		t.Fatalf("re-plan deleted %v", keys(again))
	}
	// Dropping the last storage-limit deletion must leave the archive over
	// the limit.
	var last *Item
	for i := range p.Items {
		if p.Items[i].Reason == ReasonStorage {
			last = &p.Items[i]
		}
	}
	if last != nil && p.ArchiveAfter+last.Bytes <= in.Policy.MaxStorage {
		t.Fatalf("surplus deletion %s", last.Key)
	}
}

func TestForecastAgeIsExact(t *testing.T) {
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxAge: 30 * day},
		VODs: []Candidate{vod("a", 27, gib), vod("b", 10, gib)}}
	p := Make(in)
	fc := MakeForecast(in, p, now.Add(time.Hour), 7)
	if len(fc) != 1 || fc[0].Key != "s:a" || fc[0].Estimate {
		t.Fatalf("forecast = %+v", fc)
	}
	want := vod("a", 27, gib).Start.Add(30 * day).Truncate(time.Hour).Add(time.Hour)
	if !fc[0].At.Equal(want) {
		t.Fatalf("at = %v, want %v", fc[0].At, want)
	}
}

func TestForecastCapacityEstimates(t *testing.T) {
	vods := []Candidate{vod("a", 6, 4*gib), vod("b", 5, 4*gib), vod("c", 1.5, 4*gib)}
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxStorage: 13 * gib}, VODs: vods}
	in.RatePerDay = RecordingRate(vods, 0, now)
	p := Make(in)
	fc := MakeForecast(in, p, now.Add(time.Hour), 7)
	if len(fc) == 0 || fc[0].Key != "s:a" || !fc[0].Estimate {
		t.Fatalf("forecast = %+v", fc)
	}
}

func TestParsePolicy(t *testing.T) {
	for _, tc := range []struct {
		age, size, free string
		ok              bool
	}{
		{"30d", "500GiB", "50GiB", true},
		{"2w", "", "", true},
		{"36h", "1TB", "", true},
		{"30m", "", "", false},
		{"", "100MB", "", false},
		{"", "", "1GiB", false},
		{"thirty", "", "", false},
	} {
		_, err := ParsePolicy(configOf(tc.age, tc.size, tc.free))
		if (err == nil) != tc.ok {
			t.Errorf("%q %q %q: err = %v", tc.age, tc.size, tc.free, err)
		}
	}
	p, _ := ParsePolicy(configOf("30d", "500GiB", "50GiB"))
	c := p.Config()
	if c.MaxAge != "30d" || c.MaxStorage != "500GiB" || c.MinFreeSpace != "50GiB" {
		t.Fatalf("round trip = %+v", c)
	}
}

func TestPlanAgesImportsFromTheirDownload(t *testing.T) {
	old := vod("imported", 600, gib)
	old.Imported = now.Add(-2 * 24 * time.Hour)
	in := Input{Now: now, Policy: Policy{Enabled: true, MaxAge: 30 * day},
		VODs: []Candidate{old, vod("recorded", 40, gib)}}
	eq(t, keys(Make(in)), []string{"s:recorded"})

	// By capacity too, an import goes in its turn by when it arrived.
	in = Input{Now: now, Policy: Policy{Enabled: true, MaxStorage: gib},
		VODs: []Candidate{old, vod("recorded", 9, gib)}}
	eq(t, keys(Make(in)), []string{"s:recorded"})

	old.Imported = now.Add(-45 * 24 * time.Hour)
	in = Input{Now: now, Policy: Policy{Enabled: true, MaxAge: 30 * day}, VODs: []Candidate{old}}
	p := Make(in)
	if len(p.Items) != 1 || !strings.Contains(p.Items[0].Summary, "downloaded") {
		t.Fatalf("plan %+v", p.Items)
	}
}
