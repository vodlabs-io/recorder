package retention

import (
	"fmt"
	"sort"
	"time"
)

// Grace periods. A VOD that finished recording within FreshFor is kept from the
// storage limit and the free-space floor, so a recording is never deleted
// before it could be watched. One the recorder first saw within NewFor (an
// import, a newly added Archive folder) is deleted only by a cleanup the user
// confirmed.
const (
	FreshFor = 24 * time.Hour
	NewFor   = 24 * time.Hour
)

// Safety stop: an unattended run that would delete more than stopMinItems VODs
// and more than stopFraction of the VODs in the Download and Archive folders
// pauses instead.
const (
	stopMinItems = 10
	stopFraction = 0.25
)

// Reason is the policy that chose a deletion. Manual and external deletions
// share the type for the history.
type Reason string

const (
	ReasonAge      Reason = "max_age"
	ReasonStorage  Reason = "max_storage"
	ReasonFree     Reason = "min_free_space"
	ReasonManual   Reason = "manual"
	ReasonExternal Reason = "external"
)

// Protection sources, in the order they are reported.
const (
	SourceVOD      = "vod"
	SourceStreamer = "streamer"
	SourcePlatform = "platform"
	SourceFavorite = "favorite"
)

// Candidate is one VOD as the planner sees it.
type Candidate struct {
	Key      string `json:"key"`
	Dir      string `json:"dir"`
	Root     string `json:"root"`
	Device   string `json:"-"` // Storage root it lives on; "" when unknown
	Platform string `json:"platform"`
	Username string `json:"username"`
	// Display fields carried into deletions and the history.
	DisplayName string    `json:"display_name,omitempty"`
	Title       string    `json:"title,omitempty"`
	DurationSec float64   `json:"duration_sec,omitempty"`
	Start       time.Time `json:"start,omitzero"`
	End         time.Time `json:"end,omitzero"`
	Bytes       int64     `json:"bytes"`
	// Imported is when a Download brought the VOD in; zero for one recorded
	// here. An imported VOD is aged from it, so a 2024 Broadcast downloaded
	// today isn't cleaned up tonight.
	Imported  time.Time `json:"imported,omitzero"`
	FirstSeen time.Time `json:"-"`

	ReadOnly    bool     `json:"-"` // in a Scan folder: never counted, never deleted
	Ready       bool     `json:"-"`
	Busy        bool     `json:"-"`
	InUse       bool     `json:"-"`
	Unreachable bool     `json:"-"`
	Claimed     bool     `json:"-"` // its Archive folder is cleaned by another recorder
	Protected   []string `json:"-"`
}

// When is the time the VOD is ordered and aged by: when it was imported,
// else its start, else its end.
func (c Candidate) When() time.Time {
	if !c.Imported.IsZero() {
		return c.Imported
	}
	return c.Recorded()
}

// Recorded is when the Broadcast was recorded: its start, else its end.
func (c Candidate) Recorded() time.Time {
	if !c.Start.IsZero() {
		return c.Start
	}
	return c.End
}

// finished is when the VOD arrived in the archive: when it was imported, else
// when its recording ended.
func (c Candidate) finished() time.Time {
	if !c.Imported.IsZero() {
		return c.Imported
	}
	if !c.End.IsZero() {
		return c.End
	}
	return c.Start
}

// Disk is one Storage root holding the Download folder or an Archive folder.
type Disk struct {
	ID    string   `json:"id"`
	Paths []string `json:"paths"`
	Known bool     `json:"known"` // false: could not be probed
	Free  int64    `json:"free_bytes"`
	Total int64    `json:"total_bytes"`
	// Demand is what queued moves still have to write here, beyond what
	// already fits.
	Demand int64 `json:"demand_bytes,omitempty"`
}

// Input is everything one plan needs.
type Input struct {
	Now    time.Time
	Policy Policy
	VODs   []Candidate
	Disks  []Disk
	// LiveBytes is what Sessions still recording have written so far.
	LiveBytes int64
	// Confirmed names the VODs the user confirmed in a preview. Nil makes the
	// run unattended; non-nil restricts it to those VODs.
	Confirmed map[string]bool
	// RatePerDay is the recent recording rate, for forecasts and runways.
	RatePerDay int64
}

// Item is one deletion a plan chose.
type Item struct {
	Candidate
	Reason  Reason `json:"reason"`
	Summary string `json:"summary"`
}

// Skipped counts VODs a policy would have deleted but a rule kept.
type Skipped struct {
	Protected      int   `json:"protected"`
	ProtectedBytes int64 `json:"protected_bytes"`
	Fresh          int   `json:"fresh"`
	NewToArchive   int   `json:"new_to_archive"`
	Busy           int   `json:"busy"`
	InUse          int   `json:"in_use"`
	Unreachable    int   `json:"unreachable"`
	Claimed        int   `json:"claimed"`
}

// Warning is something about the policy the user should know.
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Disk    string `json:"disk,omitempty"`
}

// DiskOutcome is one Storage root before and after the plan.
type DiskOutcome struct {
	Disk
	FreeAfter int64 `json:"free_after_bytes"`
}

// Plan is what one cleanup would do.
type Plan struct {
	Items    []Item    `json:"items"`
	Skipped  Skipped   `json:"skipped"`
	Warnings []Warning `json:"warnings"`
	// Managed counts the VODs in the Download and Archive folders.
	Managed      int           `json:"managed"`
	ArchiveBytes int64         `json:"archive_bytes"`
	ArchiveAfter int64         `json:"archive_after_bytes"`
	Disks        []DiskOutcome `json:"disks"`
	// SafetyStop is set when an unattended run would delete an unusual share
	// of the archive and must ask first.
	SafetyStop bool `json:"safety_stop"`
}

// Bytes is the total size of the plan's deletions.
func (p Plan) Bytes() int64 {
	var n int64
	for _, it := range p.Items {
		n += it.Bytes
	}
	return n
}

// rules controls which grace and protection rules a planning pass applies, so
// the shadow pass can count what each rule kept.
type rules struct {
	honour bool
}

// Make plans a cleanup. It is pure: the same Input always gives the same Plan.
func Make(in Input) Plan {
	plan := planPass(in, rules{honour: true})
	shadow := planPass(in, rules{honour: false})
	chosen := make(map[string]bool, len(plan.Items))
	for _, it := range plan.Items {
		chosen[it.Key] = true
	}
	for _, it := range shadow.Items {
		if chosen[it.Key] {
			continue
		}
		c := it.Candidate
		why := blockedBy(in, c)
		if why == "" && it.Reason != ReasonAge && isFresh(in, c) {
			why = "fresh"
		}
		switch why {
		case "busy":
			plan.Skipped.Busy++
		case "in_use":
			plan.Skipped.InUse++
		case "unreachable":
			plan.Skipped.Unreachable++
		case "claimed":
			plan.Skipped.Claimed++
		case "protected":
			plan.Skipped.Protected++
			plan.Skipped.ProtectedBytes += c.Bytes
		case "new":
			plan.Skipped.NewToArchive++
		case "fresh":
			plan.Skipped.Fresh++
		}
	}
	if in.Confirmed == nil && len(plan.Items) > stopMinItems &&
		float64(len(plan.Items)) > stopFraction*float64(plan.Managed) {
		plan.SafetyStop = true
	}
	return plan
}

// blockedBy names the first rule that keeps a VOD from any deletion, or ""
// when none does. Freshness only blocks capacity deletions, so it is checked
// separately.
func blockedBy(in Input, c Candidate) string {
	switch {
	case !c.Ready || c.Busy:
		return "busy"
	case c.InUse:
		return "in_use"
	case c.Unreachable:
		return "unreachable"
	case c.Claimed:
		return "claimed"
	case len(c.Protected) > 0:
		return "protected"
	case in.Confirmed == nil && isNew(in, c):
		return "new"
	}
	return ""
}

func isNew(in Input, c Candidate) bool {
	return c.FirstSeen.IsZero() || in.Now.Sub(c.FirstSeen) < NewFor
}

func isFresh(in Input, c Candidate) bool {
	f := c.finished()
	return !f.IsZero() && in.Now.Sub(f) < FreshFor
}

func planPass(in Input, r rules) Plan {
	p := in.Policy
	var out Plan
	var managed []Candidate
	for _, c := range in.VODs {
		if c.ReadOnly {
			continue
		}
		managed = append(managed, c)
		out.ArchiveBytes += c.Bytes
	}
	out.Managed = len(managed)
	out.ArchiveBytes += in.LiveBytes

	// eligible decides whether a VOD may be deleted at all; fresh VODs pass
	// for age only. The shadow pass (honour false) applies none of the rules,
	// so Make can count what each one kept.
	eligible := func(c Candidate) bool {
		if in.Confirmed != nil && !in.Confirmed[c.Key] {
			return false
		}
		if !r.honour {
			return true
		}
		return blockedBy(in, c) == ""
	}

	chosen := make(map[string]bool)
	add := func(c Candidate, reason Reason, summary string) {
		chosen[c.Key] = true
		out.Items = append(out.Items, Item{Candidate: c, Reason: reason, Summary: summary})
	}

	var pool []Candidate // eligible VODs, oldest first
	for _, c := range managed {
		if eligible(c) {
			pool = append(pool, c)
		}
	}
	sort.SliceStable(pool, func(i, j int) bool { return older(pool[i], pool[j]) })

	// Age first: there is no choice to make.
	if p.MaxAge > 0 {
		for _, c := range pool {
			w := c.When()
			if w.IsZero() || in.Now.Sub(w) <= p.MaxAge {
				continue
			}
			how := "recorded"
			if !c.Imported.IsZero() {
				how = "downloaded"
			}
			add(c, ReasonAge, fmt.Sprintf("Older than %s (%s %s)",
				HumanAge(p.MaxAge), how, w.Local().Format("Jan 2, 2006")))
		}
	}

	capacity := func(c Candidate) bool {
		if chosen[c.Key] {
			return false
		}
		return !r.honour || !isFresh(in, c)
	}

	usage := out.ArchiveBytes
	for _, it := range out.Items {
		usage -= it.Bytes
	}
	if p.MaxStorage > 0 && usage > p.MaxStorage {
		before := usage
		for _, c := range pool {
			if usage <= p.MaxStorage {
				break
			}
			if !capacity(c) {
				continue
			}
			add(c, ReasonStorage, fmt.Sprintf("Recordings used %s of the %s limit",
				HumanBytes(before), HumanBytes(p.MaxStorage)))
			usage -= c.Bytes
		}
		if usage > p.MaxStorage && r.honour {
			out.Warnings = append(out.Warnings, Warning{
				Code: "limit_unreachable",
				Message: fmt.Sprintf("Cleanup can't get recordings under %s: protected and new recordings alone use %s.",
					HumanBytes(p.MaxStorage), HumanBytes(usage)),
			})
		}
	}
	out.ArchiveAfter = usage

	freed := make(map[string]int64)
	for _, it := range out.Items {
		freed[it.Device] += it.Bytes
	}
	for _, d := range in.Disks {
		o := DiskOutcome{Disk: d, FreeAfter: d.Free + freed[d.ID]}
		label := diskLabel(d)
		target := p.MinFree
		if target > 0 && d.Demand > 0 {
			target += d.Demand
		}
		if p.MinFree > 0 && d.Known {
			switch {
			case d.Total > 0 && p.MinFree >= d.Total:
				if r.honour {
					out.Warnings = append(out.Warnings, Warning{Code: "floor_too_big", Disk: d.ID,
						Message: fmt.Sprintf("%s holds %s in all, so it can't keep %s free.",
							label, HumanBytes(d.Total), HumanBytes(p.MinFree))})
				}
			case o.FreeAfter < target:
				before := d.Free
				for _, c := range pool {
					if o.FreeAfter >= target {
						break
					}
					if c.Device != d.ID || !capacity(c) {
						continue
					}
					add(c, ReasonFree, fmt.Sprintf("%s free on %s, keeping %s",
						HumanBytes(before), label, HumanBytes(p.MinFree)))
					o.FreeAfter += c.Bytes
				}
				if o.FreeAfter < target && r.honour {
					out.Warnings = append(out.Warnings, Warning{Code: "floor_unreachable", Disk: d.ID,
						Message: fmt.Sprintf("Deleting every recording cleanup may delete still leaves %s with %s free, under %s.",
							label, HumanBytes(o.FreeAfter), HumanBytes(p.MinFree))})
				}
			}
		}
		out.Disks = append(out.Disks, o)
	}
	return out
}

// older orders VODs oldest first, unknown times last, ties by folder.
func older(a, b Candidate) bool {
	wa, wb := a.When(), b.When()
	switch {
	case wa.IsZero() != wb.IsZero():
		return !wa.IsZero()
	case !wa.Equal(wb):
		return wa.Before(wb)
	}
	return a.Dir < b.Dir
}

func diskLabel(d Disk) string {
	if len(d.Paths) > 0 {
		return d.Paths[0]
	}
	return "the disk"
}
