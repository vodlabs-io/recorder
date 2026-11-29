package retention

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// Scheduling.
const (
	RunEvery         = time.Hour
	firstRunDelay    = 5 * time.Minute
	lowSpaceDebounce = time.Minute
	lowSpaceCooldown = 10 * time.Minute
	grewDebounce     = 2 * time.Minute
	refreshDebounce  = 2 * time.Second
	planTTL          = 15 * time.Minute
	forecastDays     = 7
	previewItems     = 500
)

// Gain check: once gainCheckAfter should have been freed on a root, under
// gainMinShare of it showing up stops free-space deletions there.
const (
	gainCheckAfter = int64(2) << 30
	gainMinShare   = 0.25
	gainSettle     = 5 * time.Second
	maxFailures    = 3
)

// Triggers.
const (
	TriggerSchedule = "schedule"
	TriggerLowSpace = "low_space"
	TriggerGrew     = "archive_grew"
	TriggerPolicy   = "policy"
	TriggerManual   = "manual"
	TriggerResume   = "resume"
)

// Pause kinds.
const (
	PauseSafetyStop = "safety_stop"
	PauseStoreReset = "store_reset"
)

// ErrNeedsConfirmation is returned when a change would delete VODs right
// away and no preview confirming them was given.
var ErrNeedsConfirmation = errors.New("confirm the preview first")

// Snapshot is what the daemon knows when a plan is made.
type Snapshot struct {
	VODs      []Candidate
	Disks     []Disk
	LiveBytes int64
	// Scanned reports that the VOD Archive has finished a full scan since
	// the daemon started; cleanup never deletes from an older listing.
	Scanned     bool
	Scanning    bool
	Folders     []FolderTotal
	ScanVODs    int
	ScanBytes   int64
	Unprocessed []Unprocessed
	Moves       Moves
	Attention   []Attention
}

// FolderTotal is the VODs in one Download, Archive or Scan folder.
type FolderTotal struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only"`
	VODs     int    `json:"vods"`
	Bytes    int64  `json:"bytes"`
}

// Unprocessed is a raw Recording with no work queued.
type Unprocessed struct {
	Dir   string `json:"dir"`
	Bytes int64  `json:"bytes"`
}

// Moves summarizes VODs waiting to reach an Archive folder.
type Moves struct {
	VODs   int    `json:"vods"`
	Bytes  int64  `json:"bytes"`
	Stuck  int    `json:"stuck"`
	Reason string `json:"reason,omitempty"`
}

// Attention is something the user should look at, shown in yellow.
type Attention struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Path    string `json:"path,omitempty"`
}

// Env is what the cleaner needs from the daemon.
type Env interface {
	Snapshot(ctx context.Context) (Snapshot, error)
	// Recheck verifies, just before its rename, that a VOD may still go.
	Recheck(ctx context.Context, c Candidate) error
	// Deleted tells the VOD Archive a folder is gone.
	Deleted(dir string)
	// FreeBytes samples one Storage root's free space now.
	FreeBytes(ctx context.Context, disk Disk) (int64, bool)
	// SavePolicy persists the [retention] section.
	SavePolicy(c vlconfig.RetentionConfig) error
	// Publish announces the status to every client.
	Publish(ctx context.Context, s Status)
}

// Pause is a stopped cleanup waiting for the user.
type Pause struct {
	Kind    string    `json:"kind"`
	Since   time.Time `json:"since"`
	Message string    `json:"message"`
	VODs    int       `json:"vods,omitempty"`
	Bytes   int64     `json:"bytes,omitempty"`
}

// Progress is a run in flight.
type Progress struct {
	RunID   int64  `json:"run_id"`
	Trigger string `json:"trigger"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
}

// Count is a number of VODs and their size.
type Count struct {
	VODs  int   `json:"vods"`
	Bytes int64 `json:"bytes"`
}

// ProtectedTotals counts protected VODs in the Download and Archive folders.
type ProtectedTotals struct {
	VODs       int   `json:"vods"`
	Bytes      int64 `json:"bytes"`
	ByVOD      int   `json:"by_vod"`
	ByStreamer int   `json:"by_streamer"`
	ByPlatform int   `json:"by_platform"`
	ByFavorite int   `json:"by_favorite"`
}

// Status is the document every client shows: policy, statistics, last and
// next run, and what needs attention.
type Status struct {
	Policy          vlconfig.RetentionConfig `json:"policy"`
	Active          bool                     `json:"active"`
	Paused          *Pause                   `json:"paused,omitempty"`
	Running         *Progress                `json:"running,omitempty"`
	VODs            int                      `json:"vods"`
	Bytes           int64                    `json:"bytes"`
	Folders         []FolderTotal            `json:"folders"`
	ScanVODs        int                      `json:"scan_vods"`
	ScanBytes       int64                    `json:"scan_bytes"`
	Disks           []DiskOutcome            `json:"disks"`
	Protected       ProtectedTotals          `json:"protected"`
	Favorites       int                      `json:"favorites"`
	DueNext         Count                    `json:"due_next"`
	DueWeek         Count                    `json:"due_week"`
	LastRun         *Run                     `json:"last_run,omitempty"`
	LastCheckedAt   time.Time                `json:"last_checked_at,omitzero"`
	Freed30d        int64                    `json:"freed_30d"`
	NextRunAt       time.Time                `json:"next_run_at,omitzero"`
	RatePerDay      int64                    `json:"rate_per_day"`
	RunwayLimitDays *float64                 `json:"runway_limit_days,omitempty"`
	RunwayFloorDays *float64                 `json:"runway_floor_days,omitempty"`
	Unprocessed     []Unprocessed            `json:"unprocessed"`
	Moves           Moves                    `json:"moves"`
	MissingMarks    int                      `json:"missing_marks"`
	Attention       []Attention              `json:"attention"`
	ForecastRev     string                   `json:"forecast_rev"`
	Scanning        bool                     `json:"scanning"`
	UpdatedAt       time.Time                `json:"updated_at"`
}

// ReasonCount is one policy's share of a preview.
type ReasonCount struct {
	Reason Reason `json:"reason"`
	VODs   int    `json:"vods"`
	Bytes  int64  `json:"bytes"`
}

// Preview is what a policy would do now, and in the long run.
type Preview struct {
	PlanID       string                   `json:"plan_id,omitempty"`
	Policy       vlconfig.RetentionConfig `json:"policy"`
	Active       bool                     `json:"active"`
	VODs         int                      `json:"vods"`
	Bytes        int64                    `json:"bytes"`
	ByReason     []ReasonCount            `json:"by_reason"`
	Oldest       time.Time                `json:"oldest,omitzero"`
	Newest       time.Time                `json:"newest,omitzero"`
	Items        []Item                   `json:"items"`
	Truncated    bool                     `json:"truncated"`
	Skipped      Skipped                  `json:"skipped"`
	Warnings     []Warning                `json:"warnings"`
	Managed      int                      `json:"managed"`
	ArchiveBytes int64                    `json:"archive_bytes"`
	ArchiveAfter int64                    `json:"archive_after_bytes"`
	Disks        []DiskOutcome            `json:"disks"`
	RatePerDay   int64                    `json:"rate_per_day"`
	// KeepsDays is how many days of recordings the policy keeps at the
	// recent rate; nil when it can't be told.
	KeepsDays *float64 `json:"keeps_days,omitempty"`
	Scanning  bool     `json:"scanning"`
}

type savedPlan struct {
	keys    map[string]bool
	policy  Policy
	expires time.Time
}

type trigger struct {
	kind      string
	confirmed map[string]bool
	resume    bool
}

// Cleaner runs cleanups: on schedule, after low space or a growing archive,
// and when asked; one at a time.
type Cleaner struct {
	env   Env
	store *Store
	del   *Deleter
	log   *slog.Logger
	now   func() time.Time

	trig    chan trigger
	refresh chan struct{}
	settle  time.Duration

	mu          sync.Mutex
	policy      Policy
	plans       map[string]savedPlan
	status      Status
	forecast    []Forecast
	running     *Progress
	firstScan   time.Time
	lowUntil    map[string]time.Time
	notGaining  map[string]Attention
	failing     map[string]Attention
	grewTimer   *time.Timer
	refreshTime *time.Timer
}

// NewCleaner builds a cleaner. Call Start to run it.
func NewCleaner(env Env, store *Store, del *Deleter, policy Policy, log *slog.Logger) *Cleaner {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Cleaner{
		env: env, store: store, del: del, log: log, now: time.Now,
		trig:       make(chan trigger, 4),
		settle:     gainSettle,
		refresh:    make(chan struct{}, 1),
		policy:     policy,
		plans:      map[string]savedPlan{},
		lowUntil:   map[string]time.Time{},
		notGaining: map[string]Attention{},
		failing:    map[string]Attention{},
	}
}

// SetClock replaces the clock, for tests.
func (c *Cleaner) SetClock(now func() time.Time) { c.now = now }

// Policy returns the policy in force.
func (c *Cleaner) Policy() Policy {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.policy
}

// Start runs the scheduler until ctx ends.
func (c *Cleaner) Start(ctx context.Context) {
	go c.loop(ctx)
}

// StoreReset pauses cleanup because the protection store was recreated while
// cleanup was on.
func (c *Cleaner) StoreReset(ctx context.Context) {
	c.setPause(ctx, &Pause{Kind: PauseStoreReset, Since: c.now(),
		Message: "Your favorites and protection were reset. Review what cleanup would delete before it resumes."})
}

// Scanned tells the cleaner the VOD Archive finished a full scan.
func (c *Cleaner) Scanned() {
	c.mu.Lock()
	if c.firstScan.IsZero() {
		c.firstScan = c.now()
	}
	c.mu.Unlock()
	c.Changed()
}

// Changed asks for the status to be recomputed soon: the listing, marks or
// disks changed.
func (c *Cleaner) Changed() {
	select {
	case c.refresh <- struct{}{}:
	default:
	}
}

// ArchiveGrew is called when a VOD was produced or moved; with a storage
// limit set, a cleanup follows shortly.
func (c *Cleaner) ArchiveGrew() {
	c.Changed()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.policy.Active() || c.policy.MaxStorage == 0 || c.grewTimer != nil {
		return
	}
	c.grewTimer = time.AfterFunc(grewDebounce, func() {
		c.mu.Lock()
		c.grewTimer = nil
		c.mu.Unlock()
		c.enqueue(trigger{kind: TriggerGrew})
	})
}

// DiskSampled checks the disks against the free-space floor and starts a
// cleanup for one that is under it.
func (c *Cleaner) DiskSampled(disks []Disk) {
	c.mu.Lock()
	p := c.policy
	if !p.Active() || p.MinFree == 0 {
		c.mu.Unlock()
		return
	}
	now := c.now()
	fire := false
	for _, d := range disks {
		if !d.Known || d.Free >= p.MinFree+d.Demand {
			continue
		}
		if until, ok := c.lowUntil[d.ID]; ok && now.Before(until) {
			continue
		}
		c.lowUntil[d.ID] = now.Add(lowSpaceDebounce)
		fire = true
	}
	c.mu.Unlock()
	if fire {
		c.enqueue(trigger{kind: TriggerLowSpace})
	}
}

func (c *Cleaner) enqueue(t trigger) {
	select {
	case c.trig <- t:
	default:
		c.log.Debug("Cleanup already queued", "trigger", t.kind)
	}
}

func (c *Cleaner) loop(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-c.trig:
			c.run(ctx, t)
		case <-c.refresh:
			c.debouncedRefresh(ctx)
		case <-tick.C:
			if next := c.nextRun(ctx); !next.IsZero() && !c.now().Before(next) {
				c.run(ctx, trigger{kind: TriggerSchedule})
			}
		}
	}
}

func (c *Cleaner) debouncedRefresh(ctx context.Context) {
	c.mu.Lock()
	if c.refreshTime != nil {
		c.mu.Unlock()
		return
	}
	c.refreshTime = time.AfterFunc(refreshDebounce, func() {
		c.mu.Lock()
		c.refreshTime = nil
		c.mu.Unlock()
		c.Refresh(ctx)
	})
	c.mu.Unlock()
}

// nextRun is when the next scheduled cleanup is due: an hour after the last
// one, and never before the first scan has settled.
func (c *Cleaner) nextRun(ctx context.Context) time.Time {
	c.mu.Lock()
	active, first := c.policy.Active(), c.firstScan
	c.mu.Unlock()
	if !active || first.IsZero() {
		return time.Time{}
	}
	next := first.Add(firstRunDelay)
	if v, _ := c.store.Meta(ctx, "last_check_at"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			if t := time.Unix(n, 0).Add(RunEvery); t.After(next) {
				next = t
			}
		}
	}
	return next
}

func (c *Cleaner) pause(ctx context.Context) *Pause {
	v, _ := c.store.Meta(ctx, "pause")
	if v == "" {
		return nil
	}
	var p Pause
	if json.Unmarshal([]byte(v), &p) != nil {
		return nil
	}
	return &p
}

func (c *Cleaner) setPause(ctx context.Context, p *Pause) {
	v := ""
	if p != nil {
		b, _ := json.Marshal(p)
		v = string(b)
	}
	if err := c.store.SetMeta(ctx, "pause", v); err != nil {
		c.log.Warn("Failed to save the cleanup pause", "error", err)
	}
}

func (c *Cleaner) input(snap Snapshot, p Policy, confirmed map[string]bool) Input {
	now := c.now()
	return Input{
		Now: now, Policy: p, VODs: snap.VODs, Disks: snap.Disks, LiveBytes: snap.LiveBytes,
		Confirmed: confirmed, RatePerDay: RecordingRate(snap.VODs, snap.LiveBytes, now),
	}
}

// Preview plans a policy, or the current one when cfg is nil, as the user
// would confirm it: VODs new to the archive included.
func (c *Cleaner) Preview(ctx context.Context, cfg *vlconfig.RetentionConfig) (Preview, error) {
	p := c.Policy()
	if cfg != nil {
		var err error
		if p, err = ParsePolicy(*cfg); err != nil {
			return Preview{}, err
		}
	}
	snap, err := c.env.Snapshot(ctx)
	if err != nil {
		return Preview{}, err
	}
	all := make(map[string]bool, len(snap.VODs))
	for _, v := range snap.VODs {
		all[v.Key] = true
	}
	// Planned as if enabled: the preview is what turning it on would do.
	planned := p
	planned.Enabled = true
	in := c.input(snap, planned, all)
	plan := Make(in)
	pv := Preview{
		Policy: p.Config(), Active: p.Active(), VODs: len(plan.Items), Bytes: plan.Bytes(),
		Skipped: plan.Skipped, Warnings: plan.Warnings, Managed: plan.Managed,
		ArchiveBytes: plan.ArchiveBytes, ArchiveAfter: plan.ArchiveAfter, Disks: plan.Disks,
		RatePerDay: in.RatePerDay, Scanning: snap.Scanning || !snap.Scanned,
	}
	by := map[Reason]*ReasonCount{}
	keys := make(map[string]bool, len(plan.Items))
	for _, it := range plan.Items {
		keys[it.Key] = true
		rc := by[it.Reason]
		if rc == nil {
			rc = &ReasonCount{Reason: it.Reason}
			by[it.Reason] = rc
		}
		rc.VODs++
		rc.Bytes += it.Bytes
		if w := it.When(); !w.IsZero() {
			if pv.Oldest.IsZero() || w.Before(pv.Oldest) {
				pv.Oldest = w
			}
			if w.After(pv.Newest) {
				pv.Newest = w
			}
		}
	}
	for _, r := range []Reason{ReasonAge, ReasonStorage, ReasonFree} {
		if rc := by[r]; rc != nil {
			pv.ByReason = append(pv.ByReason, *rc)
		}
	}
	pv.Items = plan.Items
	if len(pv.Items) > previewItems {
		pv.Items, pv.Truncated = pv.Items[:previewItems], true
	}
	if pv.Items == nil {
		pv.Items = []Item{}
	}
	if pv.Warnings == nil {
		pv.Warnings = []Warning{}
	}
	if pv.ByReason == nil {
		pv.ByReason = []ReasonCount{}
	}
	switch {
	case p.MaxStorage > 0 && in.RatePerDay > 0:
		v := float64(p.MaxStorage) / float64(in.RatePerDay)
		if p.MaxAge > 0 && p.MaxAge.Hours()/24 < v {
			v = p.MaxAge.Hours() / 24
		}
		pv.KeepsDays = &v
	case p.MaxAge > 0:
		v := p.MaxAge.Hours() / 24
		pv.KeepsDays = &v
	}
	if len(plan.Items) > 0 {
		pv.PlanID = c.savePlan(keys, p)
	}
	return pv, nil
}

func (c *Cleaner) savePlan(keys map[string]bool, p Policy) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, v := range c.plans {
		if now.After(v.expires) {
			delete(c.plans, k)
		}
	}
	c.plans[id] = savedPlan{keys: keys, policy: p, expires: now.Add(planTTL)}
	return id
}

func (c *Cleaner) takePlan(id string) (savedPlan, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sp, ok := c.plans[id]
	if !ok || c.now().After(sp.expires) {
		return savedPlan{}, false
	}
	delete(c.plans, id)
	return sp, true
}

// Apply saves a policy. When it deletes VODs right away, planID must name a
// preview of the same policy; the run that follows deletes only the VODs that
// preview listed. Without one it returns the fresh preview and
// ErrNeedsConfirmation.
func (c *Cleaner) Apply(ctx context.Context, cfg vlconfig.RetentionConfig, planID string) (*Preview, error) {
	p, err := ParsePolicy(cfg)
	if err != nil {
		return nil, err
	}
	var confirmed map[string]bool
	if p.Active() {
		pv, err := c.Preview(ctx, &cfg)
		if err != nil {
			return nil, err
		}
		if pv.VODs > 0 {
			sp, ok := c.takePlan(planID)
			if !ok || sp.policy != p {
				return &pv, ErrNeedsConfirmation
			}
			confirmed = sp.keys
		}
	}
	if err := c.env.SavePolicy(p.Config()); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.policy = p
	c.mu.Unlock()
	if pz := c.pause(ctx); pz != nil && (confirmed != nil || !p.Active()) {
		c.setPause(ctx, nil)
	}
	c.log.Info("Cleanup policy changed", "enabled", p.Enabled, "max_age", FormatAge(p.MaxAge),
		"max_storage", FormatSize(p.MaxStorage), "min_free_space", FormatSize(p.MinFree))
	if confirmed != nil {
		c.enqueue(trigger{kind: TriggerPolicy, confirmed: confirmed, resume: true})
	}
	c.Changed()
	return nil, nil
}

// RunNow starts a cleanup. With a plan ID it deletes what that preview listed,
// as the user confirmed it; without one it runs like a scheduled cleanup.
func (c *Cleaner) RunNow(planID string, resume bool) error {
	t := trigger{kind: TriggerManual, resume: resume}
	if resume {
		t.kind = TriggerResume
	}
	if planID != "" {
		sp, ok := c.takePlan(planID)
		if !ok {
			return fmt.Errorf("%w: the preview has expired", ErrNeedsConfirmation)
		}
		t.confirmed = sp.keys
	} else if resume {
		return ErrNeedsConfirmation
	}
	if !c.Policy().Enabled && t.confirmed == nil {
		return fmt.Errorf("cleanup is off")
	}
	c.enqueue(t)
	return nil
}

func (c *Cleaner) run(ctx context.Context, t trigger) {
	p := c.Policy()
	if !p.Active() && t.confirmed == nil {
		c.Refresh(ctx)
		return
	}
	snap, err := c.env.Snapshot(ctx)
	if err != nil {
		c.log.Warn("Cleanup could not read the archive", "trigger", t.kind, "error", err)
		return
	}
	if !snap.Scanned {
		c.log.Info("Cleanup waits for the first scan of the VOD Archive", "trigger", t.kind)
		return
	}
	plan := Make(c.input(snap, p, t.confirmed))
	now := c.now()
	_ = c.store.SetMeta(ctx, "last_check_at", strconv.FormatInt(now.Unix(), 10))

	if pz := c.pause(ctx); pz != nil && t.confirmed == nil {
		if pz.Kind == PauseSafetyStop && !plan.SafetyStop {
			c.setPause(ctx, nil)
		} else {
			c.log.Info("Cleanup is paused; nothing deleted", "pause", pz.Kind, "trigger", t.kind)
			c.Refresh(ctx)
			return
		}
	}
	if t.resume && t.confirmed != nil {
		c.setPause(ctx, nil)
	}
	if plan.SafetyStop {
		pz := &Pause{Kind: PauseSafetyStop, Since: now, VODs: len(plan.Items), Bytes: plan.Bytes(),
			Message: fmt.Sprintf("Cleanup stopped before deleting %d recordings (%s), %d%% of the archive. Review and resume, or change the policy.",
				len(plan.Items), HumanBytes(plan.Bytes()), percent(len(plan.Items), plan.Managed))}
		c.setPause(ctx, pz)
		r := Run{Trigger: t.kind, State: RunPaused, StartedAt: now, Planned: len(plan.Items),
			PlannedBytes: plan.Bytes(), Note: pz.Message, Policy: policyJSON(p)}
		if err := c.store.BeginRun(ctx, &r); err == nil {
			_ = c.store.FinishRun(ctx, &r)
		}
		c.log.Warn("Cleanup paused by the safety stop", "vods", len(plan.Items), "managed", plan.Managed)
		c.Refresh(ctx)
		return
	}
	if len(plan.Items) == 0 {
		c.Refresh(ctx)
		return
	}
	c.execute(ctx, t, p, plan, snap)
	c.Refresh(ctx)
}

func percent(n, of int) int {
	if of == 0 {
		return 100
	}
	return n * 100 / of
}

func policyJSON(p Policy) string {
	b, _ := json.Marshal(p.Config())
	return string(b)
}

func (c *Cleaner) execute(ctx context.Context, t trigger, p Policy, plan Plan, snap Snapshot) {
	run := Run{Trigger: t.kind, Confirmed: t.confirmed != nil, State: RunRunning, StartedAt: c.now(),
		Planned: len(plan.Items), PlannedBytes: plan.Bytes(), Policy: policyJSON(p)}
	if err := c.store.BeginRun(ctx, &run); err != nil {
		c.log.Warn("Cleanup could not start its journal", "error", err)
		return
	}
	c.log.Info("Cleanup started", "run", run.ID, "trigger", t.kind, "vods", len(plan.Items),
		"bytes", plan.Bytes())

	disks := make(map[string]Disk, len(snap.Disks))
	for _, d := range snap.Disks {
		disks[d.ID] = d
	}
	type gain struct {
		expected, checkedAt int64
		stopped             bool
	}
	gains := map[string]*gain{}
	failures := map[string]int{}
	stoppedRoot := map[string]bool{}
	c.mu.Lock()
	c.running = &Progress{RunID: run.ID, Trigger: t.kind, Total: len(plan.Items)}
	c.notGaining = map[string]Attention{}
	c.failing = map[string]Attention{}
	c.mu.Unlock()
	c.publishProgress(ctx)

	for i, it := range plan.Items {
		if ctx.Err() != nil {
			break
		}
		g := gains[it.Device]
		if it.Reason == ReasonFree && g != nil && g.stopped || stoppedRoot[it.Root] {
			row := Deletion{RunID: run.ID, Cause: it.Reason, Summary: it.Summary, Key: it.Key, Dir: it.Dir,
				Root: it.Root, Platform: it.Platform, Username: it.Username, Bytes: it.Bytes,
				State: StateSkipped, Error: "stopped on this disk"}
			_ = c.store.InsertDeletion(ctx, &row)
			continue
		}
		item := it
		_, err := c.del.Delete(ctx, Request{
			RunID: run.ID, Cause: it.Reason, Summary: it.Summary, Source: "cleanup", VOD: it.Candidate,
			Recheck: func() error {
				if src := c.store.Sources(item.Key, item.Platform, item.Username, c.Policy().KeepFavorites); len(src) > 0 {
					return fmt.Errorf("protected")
				}
				return c.env.Recheck(ctx, item.Candidate)
			},
			KeepMarks: sharedKey(snap.VODs, it),
		})
		switch {
		case err == nil:
			failures[it.Root] = 0
			c.env.Deleted(it.Dir)
			c.log.Info("Cleanup deleted a VOD", "run", run.ID, "dir", it.Dir, "reason", it.Reason,
				"bytes", it.Bytes)
			if it.Reason == ReasonFree {
				if g == nil {
					g = &gain{}
					gains[it.Device] = g
				}
				g.expected += it.Bytes
				if g.expected-g.checkedAt >= gainCheckAfter {
					g.checkedAt = g.expected
					d := disks[it.Device]
					if !sleepCtx(ctx, c.settle) {
						break
					}
					if free, ok := c.env.FreeBytes(ctx, d); ok && float64(free-d.Free) < gainMinShare*float64(g.expected) {
						g.stopped = true
						c.mu.Lock()
						c.notGaining[d.ID] = Attention{Code: "not_freeing", Path: diskLabel(d),
							Message: fmt.Sprintf("Deleting recordings isn't freeing space on %s: snapshots or a recycle bin may be keeping it. Cleanup stopped deleting there for free space.", diskLabel(d))}
						c.mu.Unlock()
						c.log.Warn("Cleanup stopped on a disk where deleting frees no space",
							"disk", diskLabel(d), "expected", g.expected, "gained", free-d.Free)
					}
				}
			}
		case errors.Is(err, ErrRefused):
			c.log.Info("Cleanup skipped a VOD", "dir", it.Dir, "why", err)
		default:
			failures[it.Root]++
			c.log.Warn("Cleanup could not delete a VOD", "dir", it.Dir, "error", err)
			if failures[it.Root] >= maxFailures {
				stoppedRoot[it.Root] = true
				c.mu.Lock()
				c.failing[it.Root] = Attention{Code: "delete_failing", Path: it.Root,
					Message: fmt.Sprintf("Cleanup can't delete recordings in %s: %v", it.Root, err)}
				c.mu.Unlock()
			}
		}
		c.mu.Lock()
		if c.running != nil {
			c.running.Done = i + 1
		}
		c.mu.Unlock()
		c.publishProgress(ctx)
	}

	if err := c.store.RunCounts(ctx, &run); err != nil {
		c.log.Warn("Cleanup could not count its run", "error", err)
	}
	run.State = RunDone
	if ctx.Err() != nil {
		run.State = RunInterrupted
		run.Note = "Cleanup stopped when the recorder shut down."
	}
	if err := c.store.FinishRun(ctx, &run); err != nil {
		c.log.Warn("Cleanup could not finish its journal", "error", err)
	}
	for _, d := range plan.Disks {
		if g := gains[d.ID]; d.FreeAfter < p.MinFree || g != nil && g.stopped {
			c.mu.Lock()
			c.lowUntil[d.ID] = c.now().Add(lowSpaceCooldown)
			c.mu.Unlock()
		}
	}
	c.mu.Lock()
	c.running = nil
	c.mu.Unlock()
	c.log.Info("Cleanup finished", "run", run.ID, "deleted", run.Deleted, "failed", run.Failed,
		"skipped", run.Skipped, "freed", run.FreedBytes)
}

// sharedKey reports whether another listed folder carries the same key, so a
// deletion keeps the marks that copy still uses.
func sharedKey(vods []Candidate, it Item) bool {
	for _, v := range vods {
		if v.Key == it.Key && v.Dir != it.Dir {
			return true
		}
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (c *Cleaner) publishProgress(ctx context.Context) {
	c.mu.Lock()
	st := c.status
	if c.running != nil {
		pr := *c.running
		st.Running = &pr
	}
	c.mu.Unlock()
	c.env.Publish(ctx, st)
}

// Status returns the last computed status.
func (c *Cleaner) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// Forecast returns VODs due for deletion within days.
func (c *Cleaner) Forecast(days int) []Forecast {
	c.mu.Lock()
	defer c.mu.Unlock()
	horizon := c.now().Add(time.Duration(days) * day)
	out := []Forecast{}
	for _, f := range c.forecast {
		if !f.At.After(horizon) {
			out = append(out, f)
		}
	}
	return out
}

// Refresh recomputes and publishes the status.
func (c *Cleaner) Refresh(ctx context.Context) {
	snap, err := c.env.Snapshot(ctx)
	if err != nil {
		c.log.Warn("Cleanup could not read the archive for its status", "error", err)
		return
	}
	p := c.Policy()
	in := c.input(snap, p, nil)
	plan := Make(in)
	next := c.nextRun(ctx)
	fc := MakeForecast(in, plan, next, forecastDays)

	st := Status{
		Policy: p.Config(), Active: p.Active(), Paused: c.pause(ctx), Folders: snap.Folders,
		ScanVODs: snap.ScanVODs, ScanBytes: snap.ScanBytes, Disks: plan.Disks, NextRunAt: next,
		RatePerDay: in.RatePerDay, Unprocessed: snap.Unprocessed, Moves: snap.Moves,
		Scanning: snap.Scanning || !snap.Scanned, UpdatedAt: c.now(),
	}
	if st.Folders == nil {
		st.Folders = []FolderTotal{}
	}
	if st.Unprocessed == nil {
		st.Unprocessed = []Unprocessed{}
	}
	for _, v := range snap.VODs {
		if v.ReadOnly {
			continue
		}
		st.VODs++
		st.Bytes += v.Bytes
		if len(v.Protected) > 0 {
			st.Protected.VODs++
			st.Protected.Bytes += v.Bytes
			for _, s := range v.Protected {
				switch s {
				case SourceVOD:
					st.Protected.ByVOD++
				case SourceStreamer:
					st.Protected.ByStreamer++
				case SourcePlatform:
					st.Protected.ByPlatform++
				case SourceFavorite:
					st.Protected.ByFavorite++
				}
			}
		}
	}
	marks := c.store.Marks()
	for _, m := range marks {
		if m.Favorite {
			st.Favorites++
		}
		if !m.MissingSince.IsZero() && (m.Favorite || m.Protected) {
			st.MissingMarks++
		}
	}
	if p.Active() {
		st.RunwayLimitDays, st.RunwayFloorDays = Runway(in, plan)
		weekEnd := c.now().Add(forecastDays * day)
		sizes := make(map[string]int64, len(snap.VODs))
		for _, v := range snap.VODs {
			sizes[v.Key] = v.Bytes
		}
		for _, f := range fc {
			if f.DueNow {
				st.DueNext.VODs++
				st.DueNext.Bytes += sizes[f.Key]
			}
			if !f.At.After(weekEnd) {
				st.DueWeek.VODs++
				st.DueWeek.Bytes += sizes[f.Key]
			}
		}
	}
	if r, err := c.store.LastRun(ctx); err == nil {
		st.LastRun = r
	}
	if v, _ := c.store.Meta(ctx, "last_check_at"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			st.LastCheckedAt = time.Unix(n, 0)
		}
	}
	st.Freed30d, _ = c.store.FreedSince(ctx, c.now().Add(-30*day))

	att := append([]Attention{}, snap.Attention...)
	if st.Paused != nil {
		att = append(att, Attention{Code: st.Paused.Kind, Message: st.Paused.Message})
	}
	if p.Active() {
		for _, w := range plan.Warnings {
			att = append(att, Attention{Code: w.Code, Message: w.Message, Path: w.Disk})
		}
	}
	c.mu.Lock()
	for _, a := range c.notGaining {
		att = append(att, a)
	}
	for _, a := range c.failing {
		att = append(att, a)
	}
	c.mu.Unlock()
	if st.MissingMarks > 0 {
		att = append(att, Attention{Code: "missing_marks",
			Message: fmt.Sprintf("%d favorite or protected recordings can't be found. Their marks are removed after 30 days.", st.MissingMarks)})
	}
	sort.SliceStable(att, func(i, j int) bool { return att[i].Code < att[j].Code })
	st.Attention = att

	h := sha256.New()
	_ = json.NewEncoder(h).Encode(fc)
	st.ForecastRev = hex.EncodeToString(h.Sum(nil))[:16]

	c.mu.Lock()
	c.status = st
	c.forecast = fc
	if c.running != nil {
		pr := *c.running
		st.Running = &pr
	}
	c.mu.Unlock()
	c.env.Publish(ctx, st)
}
