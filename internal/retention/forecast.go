package retention

import (
	"fmt"
	"sort"
	"time"
)

// RateWindow is how far back the recording rate is measured.
const RateWindow = 7 * 24 * time.Hour

// Forecast is when a VOD is expected to be deleted, and why.
type Forecast struct {
	Key string    `json:"key"`
	Dir string    `json:"dir"`
	At  time.Time `json:"at"`
	// Estimate marks a time projected from the recording rate rather than
	// known from the VOD's age.
	Estimate bool   `json:"estimate"`
	DueNow   bool   `json:"due_now"`
	Reason   Reason `json:"reason"`
	Summary  string `json:"summary"`
}

// RecordingRate is the average bytes a day of VODs that finished within the
// rate window, with live Sessions counted as part of the last day.
func RecordingRate(vods []Candidate, live int64, now time.Time) int64 {
	var n int64
	for _, c := range vods {
		if c.ReadOnly {
			continue
		}
		if f := c.finished(); !f.IsZero() && now.Sub(f) <= RateWindow && !f.After(now) {
			n += c.Bytes
		}
	}
	return (n + live) / int64(RateWindow/day)
}

// diskRates is RecordingRate per Storage root.
func diskRates(vods []Candidate, now time.Time) map[string]int64 {
	out := make(map[string]int64)
	for _, c := range vods {
		if c.ReadOnly {
			continue
		}
		if f := c.finished(); !f.IsZero() && now.Sub(f) <= RateWindow && !f.After(now) {
			out[c.Device] += c.Bytes
		}
	}
	for k, v := range out {
		out[k] = v / int64(RateWindow/day)
	}
	return out
}

// MakeForecast lists the VODs expected to be deleted within days: what the
// next run deletes, the exact age deletions, and the capacity deletions the
// recent recording rate implies.
func MakeForecast(in Input, plan Plan, nextRun time.Time, days int) []Forecast {
	if !in.Policy.Active() || days <= 0 {
		return nil
	}
	horizon := in.Now.Add(time.Duration(days) * day)
	var out []Forecast
	taken := make(map[string]bool)
	for _, it := range plan.Items {
		taken[it.Key] = true
		out = append(out, Forecast{Key: it.Key, Dir: it.Dir, At: nextRun, DueNow: true,
			Reason: it.Reason, Summary: it.Summary})
	}

	// VODs that can become deletable: eligible now, or held only until they
	// stop being new to the archive.
	var pool []Candidate
	for _, c := range in.VODs {
		if c.ReadOnly || taken[c.Key] {
			continue
		}
		if why := blockedBy(Input{Now: in.Now, Confirmed: map[string]bool{}}, c); why != "" {
			continue
		}
		pool = append(pool, c)
	}
	sort.SliceStable(pool, func(i, j int) bool { return older(pool[i], pool[j]) })

	ready := func(c Candidate) time.Time {
		at := in.Now
		if isNew(in, c) {
			seen := c.FirstSeen
			if seen.IsZero() {
				seen = in.Now
			}
			at = seen.Add(NewFor)
		}
		return at
	}
	atRun := func(t time.Time) time.Time {
		if !t.After(nextRun) {
			return nextRun
		}
		return t.Truncate(time.Hour).Add(time.Hour)
	}

	p := in.Policy
	ageAt := make(map[string]time.Time)
	if p.MaxAge > 0 {
		for _, c := range pool {
			w := c.When()
			if w.IsZero() {
				continue
			}
			at := w.Add(p.MaxAge)
			if r := ready(c); r.After(at) {
				at = r
			}
			if at.After(horizon) {
				continue
			}
			at = atRun(at)
			ageAt[c.Key] = at
			out = append(out, Forecast{Key: c.Key, Dir: c.Dir, At: at, Reason: ReasonAge,
				Summary: fmt.Sprintf("Older than %s", HumanAge(p.MaxAge))})
		}
	}

	if in.RatePerDay > 0 && p.MaxStorage > 0 {
		usage := plan.ArchiveAfter
		gone := make(map[string]bool)
		for d := 1; d <= days; d++ {
			t := in.Now.Add(time.Duration(d) * day)
			usage += in.RatePerDay
			for _, c := range pool {
				if at, ok := ageAt[c.Key]; ok && !at.After(t) && !gone[c.Key] {
					gone[c.Key] = true
					usage -= c.Bytes
				}
			}
			for _, c := range pool {
				if usage <= p.MaxStorage {
					break
				}
				if gone[c.Key] || ready(c).After(t) {
					continue
				}
				gone[c.Key] = true
				usage -= c.Bytes
				out = append(out, Forecast{Key: c.Key, Dir: c.Dir, At: atRun(t), Estimate: true,
					Reason: ReasonStorage, Summary: "Next to go when recordings reach the storage limit"})
			}
		}
	}

	if p.MinFree > 0 {
		rates := diskRates(in.VODs, in.Now)
		for _, o := range plan.Disks {
			rate := rates[o.ID]
			if !o.Known || rate <= 0 {
				continue
			}
			free := o.FreeAfter
			gone := make(map[string]bool)
			for d := 1; d <= days; d++ {
				t := in.Now.Add(time.Duration(d) * day)
				free -= rate
				for _, c := range pool {
					if c.Device != o.ID {
						continue
					}
					if at, ok := ageAt[c.Key]; ok && !at.After(t) && !gone[c.Key] {
						gone[c.Key] = true
						free += c.Bytes
					}
				}
				for _, c := range pool {
					if free >= p.MinFree {
						break
					}
					if c.Device != o.ID || gone[c.Key] || ready(c).After(t) {
						continue
					}
					if _, aged := ageAt[c.Key]; aged {
						continue
					}
					gone[c.Key] = true
					free += c.Bytes
					out = append(out, Forecast{Key: c.Key, Dir: c.Dir, At: atRun(t), Estimate: true,
						Reason: ReasonFree, Summary: fmt.Sprintf("Next to go when %s drops under %s free",
							diskLabel(o.Disk), HumanBytes(p.MinFree))})
				}
			}
		}
	}

	// One entry per VOD, the earliest.
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	seen := make(map[string]bool, len(out))
	uniq := out[:0]
	for _, f := range out {
		if seen[f.Key] {
			continue
		}
		seen[f.Key] = true
		uniq = append(uniq, f)
	}
	return uniq
}

// Runway estimates how many days until the storage limit is reached and until
// the first Storage root reaches the free-space floor, at the recent rate. Nil
// when the policy is off or nothing is being recorded.
func Runway(in Input, plan Plan) (limitDays, floorDays *float64) {
	p := in.Policy
	if in.RatePerDay > 0 && p.MaxStorage > 0 {
		v := float64(p.MaxStorage-plan.ArchiveAfter) / float64(in.RatePerDay)
		if v < 0 {
			v = 0
		}
		limitDays = &v
	}
	if p.MinFree > 0 {
		rates := diskRates(in.VODs, in.Now)
		for _, o := range plan.Disks {
			if r := rates[o.ID]; o.Known && r > 0 {
				v := float64(o.FreeAfter-p.MinFree) / float64(r)
				if v < 0 {
					v = 0
				}
				if floorDays == nil || v < *floorDays {
					floorDays = &v
				}
			}
		}
	}
	return limitDays, floorDays
}
