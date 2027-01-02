package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/knadh/koanf/parsers/toml"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
	"github.com/vodlabs-io/recorder/internal/diskspace"
	"github.com/vodlabs-io/recorder/internal/retention"
	"github.com/vodlabs-io/recorder/internal/vlapi"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vodindex"
	"github.com/vodlabs-io/recorder/internal/vodmove"
)

// retentionStatusKey is the KV key holding cleanup's status document. It
// rides the clients' existing "daemon.>" KV watch, like daemon.disk_status.
const retentionStatusKey = "daemon.retention"

// inUseFor is how long after its last read a VOD counts as playing.
const inUseFor = 15 * time.Minute

// Cached between snapshots: the claim on each Archive folder and what live
// Sessions have written, both of which cost filesystem work.
const (
	claimRecheck = 10 * time.Minute
	liveRecheck  = time.Minute
)

// retentionState is the daemon's share of cleanup: the store, the deleter,
// the cleaner and the bookkeeping that feeds them.
type retentionState struct {
	store   *retention.Store
	del     *retention.Deleter
	cleaner *retention.Cleaner
	err     error // why the store could not be opened; cleanup is off

	mu         sync.Mutex
	erasing    map[string]bool      // folders being erased in place, hidden from the listing
	accessed   map[string]time.Time // last media read per VOD folder
	claims     map[string]claimSeen
	live       int64
	liveAt     time.Time
	scanned    bool
	scannedAt  time.Time
	prev       map[string]vodindex.VOD // last full scan, by key, for external removals
	prevRoots  []string
	sizing     bool
	installID  string
	computer   string
	startedAt  time.Time
	publishErr bool
}

type claimSeen struct {
	ok    bool
	other string
	at    time.Time
}

// initRetention opens vods.db and settles what a crash left mid-way. Call
// before initVODIndex, so a folder being erased is never listed.
func (a *App) initRetention(ctx context.Context) {
	r := &retentionState{
		erasing:   map[string]bool{},
		accessed:  map[string]time.Time{},
		claims:    map[string]claimSeen{},
		startedAt: time.Now(),
	}
	a.ret = r
	path := vlconfig.DefaultFilePath("vods.db")
	if a.appCfg.Processing.DBPath != "" {
		path = filepath.Join(filepath.Dir(a.appCfg.Processing.DBPath), "vods.db")
	}
	store, created, err := retention.Open(ctx, path)
	if err != nil {
		r.err = err
		a.log.Error("Failed to open the favorites and cleanup database; cleanup is off", "path", path, "error", err)
		return
	}
	r.store = store
	r.installID, _ = store.InstallationID(ctx)
	r.computer, _ = os.Hostname()
	r.del = &retention.Deleter{Store: store, Log: a.log.With("component", "cleanup"), Suppress: a.suppressErasing}

	erase, err := r.del.Recover(ctx)
	if err != nil {
		a.log.Warn("Failed to settle interrupted deletions", "error", err)
	}
	go r.del.FinishErases(context.Background(), erase)
	go a.pruneHistory(ctx)

	a.cfgMu.RLock()
	cfg := a.appCfg.Retention
	a.cfgMu.RUnlock()
	policy, err := retention.ParsePolicy(cfg)
	if err != nil {
		a.log.Warn("Ignoring the [retention] settings; cleanup is off", "error", err)
		policy = retention.Policy{KeepFavorites: cfg.KeepFavorites, Notify: cfg.Notify}
	}
	r.cleaner = retention.NewCleaner(a, store, r.del, policy, a.log.With("component", "cleanup"))
	if created && policy.Enabled {
		a.log.Warn("The favorites and cleanup database was recreated while cleanup was on; pausing cleanup")
		r.cleaner.StoreReset(ctx)
	}
	store.SetOnChange(func() {
		if a.vodIndex != nil {
			a.vodIndex.Bump()
		}
		r.cleaner.Changed()
	})
}

// startRetention runs the cleaner once the API and the index are up.
func (a *App) startRetention(ctx context.Context) {
	if a.ret == nil || a.ret.cleaner == nil {
		return
	}
	a.ret.cleaner.Start(ctx)
	a.ret.cleaner.Changed()
}

func (a *App) pruneHistory(ctx context.Context) {
	for {
		if a.ret.store != nil {
			if err := a.ret.store.Prune(ctx, time.Now().Add(-retention.HistoryKeep)); err != nil {
				a.log.Warn("Failed to prune the cleanup history", "error", err)
			}
		}
		t := time.NewTimer(24 * time.Hour)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (a *App) suppressErasing(dir string, on bool) {
	a.ret.mu.Lock()
	if on {
		a.ret.erasing[filepath.Clean(dir)] = true
	} else {
		delete(a.ret.erasing, filepath.Clean(dir))
	}
	a.ret.mu.Unlock()
}

// erasingDirs lists folders being erased in place, for the index overlay.
func (a *App) erasingDirs() []string {
	if a.ret == nil {
		return nil
	}
	a.ret.mu.Lock()
	defer a.ret.mu.Unlock()
	out := make([]string, 0, len(a.ret.erasing))
	for d := range a.ret.erasing {
		out = append(out, d)
	}
	return out
}

// stampAccess records that a VOD's media was read, so cleanup leaves a VOD
// that is playing alone.
func (a *App) stampAccess(dir string) {
	if a.ret == nil {
		return
	}
	a.ret.mu.Lock()
	a.ret.accessed[filepath.Clean(dir)] = time.Now()
	a.ret.mu.Unlock()
}

func (a *App) inUse(dir string) bool {
	if a.ret == nil {
		return false
	}
	a.ret.mu.Lock()
	defer a.ret.mu.Unlock()
	at, ok := a.ret.accessed[filepath.Clean(dir)]
	return ok && time.Since(at) < inUseFor
}

func (a *App) retentionReady() bool {
	return a.ret != nil && a.ret.store != nil && a.ret.cleaner != nil
}

func vodKey(v vodindex.VOD) string { return retention.Key(v.SessionID, v.Dir) }

// decorateVODs sets each VOD's favorite and protection on a copy of the
// listing.
func (a *App) decorateVODs(sessions []vodindex.VOD) []vodindex.VOD {
	if !a.retentionReady() || len(sessions) == 0 {
		return sessions
	}
	keep := a.ret.cleaner.Policy().KeepFavorites
	out := make([]vodindex.VOD, len(sessions))
	for i, v := range sessions {
		key := vodKey(v)
		if m, ok := a.ret.store.Mark(key); ok {
			v.Favorite = m.Favorite
		}
		v.ProtectedBy = a.ret.store.Sources(key, v.Platform, v.Username, keep)
		out[i] = v
	}
	return out
}

// onArchiveScanned reconciles the store with a listing: first-seen times,
// missing marks, VODs removed outside the recorder. Called whenever the
// listing changes; the full reconcile only after a full scan.
func (a *App) onArchiveScanned(ctx context.Context) {
	if !a.retentionReady() {
		return
	}
	res := a.vodIndex.List(ctx)
	now := time.Now()
	seen := make([]retention.Seen, 0, len(res.Sessions))
	for _, v := range res.Sessions {
		seen = append(seen, retention.Seen{Key: vodKey(v), Dir: v.Dir, Root: v.Root,
			Platform: v.Platform, Username: v.Username, Start: v.Start})
	}
	if err := a.ret.store.Observe(ctx, seen, now); err != nil {
		a.log.Warn("Failed to record the VOD Archive for cleanup", "error", err)
	}

	r := a.ret
	r.mu.Lock()
	full := !res.Scanning && res.ScannedAt.After(r.startedAt) && !res.ScannedAt.Equal(r.scannedAt)
	if full {
		r.scannedAt = res.ScannedAt
	}
	first := full && !r.scanned
	if full {
		r.scanned = true
	}
	prev, prevRoots := r.prev, r.prevRoots
	r.mu.Unlock()

	if full {
		a.reconcileMarks(ctx, res, now)
		a.noteExternalRemovals(ctx, prev, prevRoots, res)
		r.mu.Lock()
		r.prev, r.prevRoots = byKey(res.Sessions), a.vodScanRoots()
		r.mu.Unlock()
		go a.sizeFolders(context.Background(), res.Sessions)
	}
	if first {
		r.cleaner.Scanned()
	}
	r.cleaner.ArchiveGrew()
}

// rememberListing keeps the listing a daemon starts with (its snapshot), so
// the first full scan can tell what vanished while it was stopped.
func (a *App) rememberListing(res vodindex.Result) {
	if a.ret == nil {
		return
	}
	a.ret.mu.Lock()
	a.ret.prev, a.ret.prevRoots = byKey(res.Sessions), a.vodScanRoots()
	a.ret.mu.Unlock()
}

func byKey(sessions []vodindex.VOD) map[string]vodindex.VOD {
	m := make(map[string]vodindex.VOD, len(sessions))
	for _, v := range sessions {
		m[vodKey(v)] = v
	}
	return m
}

// rootReachable reports whether root was scanned: configured now and not
// reported unavailable.
func rootReachable(root string, roots, unavailable []string) bool {
	root = filepath.Clean(root)
	for _, u := range unavailable {
		if filepath.Clean(u) == root {
			return false
		}
	}
	for _, r := range roots {
		if filepath.Clean(r) == root {
			return true
		}
	}
	return false
}

func (a *App) reconcileMarks(ctx context.Context, res vodindex.Result, now time.Time) {
	listed := byKey(res.Sessions)
	roots := a.vodScanRoots()
	var missing []string
	for key, m := range a.ret.store.Marks() {
		if _, ok := listed[key]; ok {
			continue
		}
		if m.Root != "" && rootReachable(m.Root, roots, res.UnavailableRoots) {
			missing = append(missing, key)
		}
	}
	if err := a.ret.store.MarkMissing(ctx, missing, now); err != nil {
		a.log.Warn("Failed to note missing favorites", "error", err)
	}
	gone, err := a.ret.store.PruneMissing(ctx, now.Add(-retention.MissingKeep))
	if err != nil {
		a.log.Warn("Failed to prune missing favorites", "error", err)
	}
	for _, m := range gone {
		a.log.Info("Dropped the marks of a VOD missing for 30 days", "dir", m.Dir)
	}
}

// noteExternalRemovals records VODs that vanished between two full scans
// without the recorder deleting them, while their folder stayed reachable.
func (a *App) noteExternalRemovals(ctx context.Context, prev map[string]vodindex.VOD, prevRoots []string, res vodindex.Result) {
	if len(prev) == 0 {
		return
	}
	listed := byKey(res.Sessions)
	roots := a.vodScanRoots()
	for key, v := range prev {
		if _, ok := listed[key]; ok {
			continue
		}
		if !rootReachable(v.Root, prevRoots, nil) || !rootReachable(v.Root, roots, res.UnavailableRoots) {
			continue
		}
		if v.State != vodindex.StateReady {
			continue // a Recording becoming a VOD elsewhere, a move finishing
		}
		row := retention.Deletion{Cause: retention.ReasonExternal, Key: key, Dir: v.Dir, Root: v.Root,
			Platform: v.Platform, Username: v.Username, DisplayName: v.DisplayName, Title: firstTitle(v),
			Start: v.Start, DurationSec: v.DurationSec, Bytes: v.TotalBytes, State: retention.StateDeleted,
			Summary: "Removed outside the recorder (noticed " + time.Now().Format("Jan 2") + ")"}
		if err := a.ret.store.InsertDeletion(ctx, &row); err != nil {
			a.log.Warn("Failed to note a VOD removed outside the recorder", "dir", v.Dir, "error", err)
			continue
		}
		a.log.Info("A VOD was removed outside the recorder", "dir", v.Dir)
	}
}

func firstTitle(v vodindex.VOD) string {
	if len(v.Titles) > 0 {
		return v.Titles[0].Text
	}
	return ""
}

// forgetListed drops a VOD the recorder deleted from the remembered listing,
// so it isn't reported as removed outside the recorder.
func (a *App) forgetListed(key string) {
	if a.ret == nil {
		return
	}
	a.ret.mu.Lock()
	delete(a.ret.prev, key)
	a.ret.mu.Unlock()
}

// sizeFolders measures whole-folder sizes for VODs in the Download and
// Archive folders, in the background, caching each by its folder's
// modification time.
func (a *App) sizeFolders(ctx context.Context, sessions []vodindex.VOD) {
	r := a.ret
	r.mu.Lock()
	if r.sizing {
		r.mu.Unlock()
		return
	}
	r.sizing = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.sizing = false
		r.mu.Unlock()
	}()
	keep := make(map[string]bool, len(sessions))
	measured := 0
	for _, v := range sessions {
		if ctx.Err() != nil {
			return
		}
		keep[v.Dir] = true
		if v.State != vodindex.StateReady || v.DirMod.IsZero() || a.isReadOnlyVODRoot(v.Root) {
			continue
		}
		if _, ok := r.store.FolderSize(v.Dir, v.DirMod); ok {
			continue
		}
		n, err := retention.FolderBytes(v.Dir)
		if err != nil {
			continue
		}
		_ = r.store.SetFolderSize(ctx, v.Dir, v.DirMod, n)
		measured++
	}
	_ = r.store.DropFolderSizes(ctx, keep)
	if measured > 0 {
		r.cleaner.Changed()
	}
}

// Snapshot implements retention.Env.
func (a *App) Snapshot(ctx context.Context) (retention.Snapshot, error) {
	if a.vodIndex == nil {
		return retention.Snapshot{}, errors.New("the VOD Archive is not ready")
	}
	res := a.vodIndex.List(ctx)
	r := a.ret
	keep := r.cleaner.Policy().KeepFavorites
	active := r.cleaner.Policy().Active()

	roots := a.diskRoots(ctx)
	diskOf := map[string]string{}
	var disks []retention.Disk
	for _, root := range roots {
		id := root.Usage.Device
		if id == "" || root.State == diskspace.StateUnknown {
			id = "path:" + root.Paths[0]
		}
		for _, p := range root.Paths {
			diskOf[filepath.Clean(p)] = id
		}
		disks = append(disks, retention.Disk{ID: id, Paths: root.Paths, Known: root.State != diskspace.StateUnknown,
			Free: int64(root.Usage.FreeBytes), Total: int64(root.Usage.TotalBytes)})
	}

	// Archive folders another recorder cleans up.
	claimed := map[string]string{}
	var attention []retention.Attention
	if active {
		for _, dir := range a.vodArchiveRoots() {
			if ok, other := a.claim(dir); !ok {
				claimed[filepath.Clean(dir)] = other
				attention = append(attention, retention.Attention{Code: "claimed", Path: dir,
					Message: fmt.Sprintf("Cleanup skips %s: the recorder on %s cleans it up.", dir, other)})
			}
		}
	}

	// Queued moves that don't fit add to their destination's demand.
	demand := map[string]int64{}
	var moves retention.Moves
	bytesByDir := map[string]int64{}
	for _, v := range res.Sessions {
		bytesByDir[v.Dir] = v.TotalBytes
	}
	if a.procSvc != nil {
		for _, w := range a.procSvc.ActiveVODWork(ctx) {
			if w.State != vodindex.StateMoving {
				continue
			}
			moves.VODs++
			moves.Bytes += bytesByDir[filepath.Clean(w.BaseOutDir)]
			if w.Reason != "" {
				moves.Stuck++
				if moves.Reason == "" {
					moves.Reason = w.Reason
				}
			}
			if w.Reason == string(vodmove.ReasonNoSpace) {
				if id, ok := diskOf[filepath.Clean(w.Dest)]; ok {
					demand[id] += bytesByDir[filepath.Clean(w.BaseOutDir)]
				}
			}
		}
	}
	for i := range disks {
		disks[i].Demand = demand[disks[i].ID]
	}

	unavailable := map[string]bool{}
	for _, u := range res.UnavailableRoots {
		unavailable[filepath.Clean(u)] = true
	}
	knownDisk := map[string]bool{}
	for _, d := range disks {
		knownDisk[d.ID] = d.Known
	}
	folders := map[string]*retention.FolderTotal{}
	snap := retention.Snapshot{Scanning: res.Scanning, Moves: moves, Attention: attention}
	r.mu.Lock()
	snap.Scanned = r.scanned
	r.mu.Unlock()
	for _, v := range res.Sessions {
		root := filepath.Clean(v.Root)
		key := vodKey(v)
		c := retention.Candidate{
			Key: key, Dir: v.Dir, Root: root, Device: diskOf[root], Platform: v.Platform, Username: v.Username,
			DisplayName: v.DisplayName, Title: firstTitle(v), DurationSec: v.DurationSec,
			Start: v.Start, End: v.End, Imported: v.Imported, Bytes: v.TotalBytes,
			ReadOnly: a.isReadOnlyVODRoot(root), Ready: v.State == vodindex.StateReady,
			InUse: a.inUse(v.Dir),
		}
		if n, ok := r.store.FolderSize(v.Dir, v.DirMod); ok && n > c.Bytes {
			c.Bytes = n
		}
		if m, ok := r.store.Mark(key); ok {
			c.FirstSeen = m.FirstSeen
		}
		c.Protected = r.store.Sources(key, v.Platform, v.Username, keep)
		c.Unreachable = unavailable[root] || (c.Device != "" && !knownDisk[c.Device])
		_, c.Claimed = claimed[root]
		snap.VODs = append(snap.VODs, c)

		ft := folders[root]
		if ft == nil {
			ft = &retention.FolderTotal{Path: root, ReadOnly: c.ReadOnly}
			folders[root] = ft
		}
		ft.VODs++
		ft.Bytes += c.Bytes
		if c.ReadOnly {
			snap.ScanVODs++
			snap.ScanBytes += c.Bytes
		}
	}
	for _, ft := range folders {
		snap.Folders = append(snap.Folders, *ft)
	}
	sort.Slice(snap.Folders, func(i, j int) bool { return snap.Folders[i].Path < snap.Folders[j].Path })
	for _, u := range res.Unprocessed {
		snap.Unprocessed = append(snap.Unprocessed, retention.Unprocessed{Dir: u.Dir, Bytes: u.Bytes})
	}
	snap.Disks = disks
	snap.LiveBytes = a.liveBytes()
	return snap, nil
}

// claim takes this recorder's claim on an Archive folder, cached for a while.
func (a *App) claim(dir string) (bool, string) {
	r := a.ret
	dir = filepath.Clean(dir)
	r.mu.Lock()
	c, ok := r.claims[dir]
	r.mu.Unlock()
	if ok && time.Since(c.at) < claimRecheck {
		return c.ok, c.other
	}
	got, other := retention.Claim(dir, r.installID, r.computer, time.Now())
	r.mu.Lock()
	r.claims[dir] = claimSeen{ok: got, other: other, at: time.Now()}
	r.mu.Unlock()
	return got, other
}

// liveBytes totals what Sessions recording now have written, cached briefly.
func (a *App) liveBytes() int64 {
	r := a.ret
	r.mu.Lock()
	if time.Since(r.liveAt) < liveRecheck {
		n := r.live
		r.mu.Unlock()
		return n
	}
	r.mu.Unlock()
	var n int64
	if a.sessionReg != nil {
		for _, dir := range a.sessionReg.ActiveSessionDirs() {
			if b, err := retention.FolderBytes(dir); err == nil {
				n += b
			}
		}
	}
	r.mu.Lock()
	r.live, r.liveAt = n, time.Now()
	r.mu.Unlock()
	return n
}

// Recheck implements retention.Env: just before its rename, the VOD must
// still be listed, Ready, idle and not playing.
func (a *App) Recheck(ctx context.Context, c retention.Candidate) error {
	session, ok := a.vodIndex.Find(ctx, c.Dir)
	switch {
	case !ok:
		return errors.New("no longer listed")
	case session.State != vodindex.StateReady,
		a.procSvc != nil && a.procSvc.SessionBusy(ctx, session.Dir),
		a.encSvc != nil && a.encSvc.SessionBusy(ctx, session.Dir):
		return errors.New("being processed, moved or encoded")
	case a.inUse(session.Dir):
		return errors.New("playing")
	}
	return nil
}

// Deleted implements retention.Env.
func (a *App) Deleted(dir string) {
	a.afterDelete(dir, "")
}

func (a *App) afterDelete(dir, key string) {
	if session, ok := a.vodIndex.Find(context.Background(), dir); ok {
		if key == "" {
			key = vodKey(session)
		}
		for _, f := range session.Files {
			_ = a.thumbCache.Delete(thumbCacheKey(session), f.Name)
		}
	}
	a.vodIndex.Forget(dir)
	a.forgetListed(key)
}

// FreeBytes implements retention.Env.
func (a *App) FreeBytes(ctx context.Context, d retention.Disk) (int64, bool) {
	if len(d.Paths) == 0 {
		return 0, false
	}
	u, err := diskspace.ProbeNearest(ctx, diskspace.System(), d.Paths[0], diskspace.DefaultProbeTimeout)
	if err != nil {
		return 0, false
	}
	return int64(u.FreeBytes), true
}

// SavePolicy implements retention.Env: it persists [retention] and, when
// cleanup is turned off, gives up this recorder's claims.
func (a *App) SavePolicy(c vlconfig.RetentionConfig) error {
	a.cfgMu.Lock()
	a.appCfg.Retention = c
	path := a.appCfg.Daemon.ConfigFilePath
	a.cfgMu.Unlock()

	a.cfgFileMu.Lock()
	defer a.cfgFileMu.Unlock()
	if err := vlconfig.EnsureConfigFileExists(path); err != nil {
		return err
	}
	k := koanf.New(".")
	if err := k.Load(file.Provider(path), toml.Parser()); err != nil {
		return fmt.Errorf("failed to load config file: %w", err)
	}
	k.Set("retention.enabled", c.Enabled)
	k.Set("retention.max_age", c.MaxAge)
	k.Set("retention.max_storage", c.MaxStorage)
	k.Set("retention.min_free_space", c.MinFreeSpace)
	k.Set("retention.keep_favorites", c.KeepFavorites)
	k.Set("retention.notify", c.Notify)
	b, err := toml.Parser().Marshal(k.Raw())
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return fmt.Errorf("failed to write config file %s: %w", path, err)
	}
	if !c.Enabled && a.ret != nil {
		for _, dir := range a.vodArchiveRoots() {
			retention.Release(dir, a.ret.installID)
		}
		a.ret.mu.Lock()
		a.ret.claims = map[string]claimSeen{}
		a.ret.mu.Unlock()
	}
	return nil
}

// Publish implements retention.Env.
func (a *App) Publish(ctx context.Context, s retention.Status) {
	if a.natsKV == nil {
		return
	}
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	if _, err := a.natsKV.Put(ctx, retentionStatusKey, b); err != nil {
		a.ret.mu.Lock()
		first := !a.ret.publishErr
		a.ret.publishErr = true
		a.ret.mu.Unlock()
		if first {
			a.log.Warn("Failed to publish the cleanup status", "error", err)
		}
	}
}

// retentionDisks converts a disk sample for the low-space trigger.
func retentionDisks(roots []diskspace.Root) []retention.Disk {
	out := make([]retention.Disk, 0, len(roots))
	for _, root := range roots {
		id := root.Usage.Device
		if id == "" || root.State == diskspace.StateUnknown {
			id = "path:" + root.Paths[0]
		}
		out = append(out, retention.Disk{ID: id, Paths: root.Paths, Known: root.State != diskspace.StateUnknown,
			Free: int64(root.Usage.FreeBytes), Total: int64(root.Usage.TotalBytes)})
	}
	return out
}

var errCleanupUnavailable = errors.New("favorites and cleanup are unavailable: their database could not be opened")

func (a *App) retentionErr() error {
	if a.retentionReady() {
		return nil
	}
	if a.ret != nil && a.ret.err != nil {
		return fmt.Errorf("%w (%v)", errCleanupUnavailable, a.ret.err)
	}
	return errCleanupUnavailable
}

// RetentionStatus implements vlapi.RetentionController.
func (a *App) RetentionStatus(ctx context.Context) (retention.Status, error) {
	if err := a.retentionErr(); err != nil {
		return retention.Status{}, err
	}
	st := a.ret.cleaner.Status()
	if st.UpdatedAt.IsZero() {
		a.ret.cleaner.Refresh(ctx)
		st = a.ret.cleaner.Status()
	}
	return st, nil
}

// RetentionPreview implements vlapi.RetentionController.
func (a *App) RetentionPreview(ctx context.Context, cfg *vlconfig.RetentionConfig) (retention.Preview, error) {
	if err := a.retentionErr(); err != nil {
		return retention.Preview{}, err
	}
	return a.ret.cleaner.Preview(ctx, cfg)
}

// RetentionApply implements vlapi.RetentionController.
func (a *App) RetentionApply(ctx context.Context, cfg vlconfig.RetentionConfig, planID string) (*retention.Preview, error) {
	if err := a.retentionErr(); err != nil {
		return nil, err
	}
	pv, err := a.ret.cleaner.Apply(ctx, cfg, planID)
	if err == nil {
		// So the status the caller reads next holds the policy just saved.
		a.ret.cleaner.Refresh(ctx)
	}
	return pv, err
}

// RetentionRun implements vlapi.RetentionController.
func (a *App) RetentionRun(ctx context.Context, planID string, resume bool) error {
	if err := a.retentionErr(); err != nil {
		return err
	}
	return a.ret.cleaner.RunNow(planID, resume)
}

// RetentionForecast implements vlapi.RetentionController.
func (a *App) RetentionForecast(ctx context.Context, days int) ([]retention.Forecast, error) {
	if err := a.retentionErr(); err != nil {
		return nil, err
	}
	return a.ret.cleaner.Forecast(days), nil
}

// RetentionHistory implements vlapi.RetentionController.
func (a *App) RetentionHistory(ctx context.Context, q retention.HistoryQuery) (retention.HistoryPage, error) {
	if err := a.retentionErr(); err != nil {
		return retention.HistoryPage{}, err
	}
	return a.ret.store.History(ctx, q)
}

// RetentionRules implements vlapi.RetentionController.
func (a *App) RetentionRules(ctx context.Context) ([]vlapi.RuleInfo, error) {
	if err := a.retentionErr(); err != nil {
		return nil, err
	}
	rules := a.ret.store.Rules()
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].Scope != rules[j].Scope {
			return rules[i].Scope < rules[j].Scope
		}
		if rules[i].Platform != rules[j].Platform {
			return rules[i].Platform < rules[j].Platform
		}
		return strings.ToLower(rules[i].Username) < strings.ToLower(rules[j].Username)
	})
	out := make([]vlapi.RuleInfo, len(rules))
	sessions := a.vodIndex.List(ctx).Sessions
	for i, r := range rules {
		out[i].Rule = r
		for _, v := range sessions {
			if v.Platform == r.Platform && (r.Scope == retention.ScopePlatform || v.Username == r.Username) {
				out[i].VODs++
				out[i].Bytes += v.TotalBytes
			}
		}
	}
	return out, nil
}

// RetentionProtect implements vlapi.RetentionController.
func (a *App) RetentionProtect(ctx context.Context, rule retention.Rule, on bool) error {
	if err := a.retentionErr(); err != nil {
		return err
	}
	if err := a.ret.del.WithMarkLock(func() error {
		return a.ret.store.SetRule(ctx, rule, on, time.Now())
	}); err != nil {
		return err
	}
	a.log.Info("Protection changed", "scope", rule.Scope, "platform", rule.Platform,
		"username", rule.Username, "protected", on)
	return nil
}

// MarkVODs implements vlapi.RetentionController.
func (a *App) MarkVODs(ctx context.Context, dirs []string, favorite, protected *bool) ([]vlapi.MarkResult, error) {
	if err := a.retentionErr(); err != nil {
		return nil, err
	}
	results := make([]vlapi.MarkResult, 0, len(dirs))
	var seen []retention.Seen
	for _, dir := range dirs {
		v, ok := a.vodIndex.Find(ctx, dir)
		if !ok {
			results = append(results, vlapi.MarkResult{Dir: dir, Error: "not an archived VOD"})
			continue
		}
		seen = append(seen, retention.Seen{Key: vodKey(v), Dir: v.Dir, Root: v.Root,
			Platform: v.Platform, Username: v.Username, Start: v.Start})
		results = append(results, vlapi.MarkResult{Dir: dir, OK: true})
	}
	err := a.ret.del.WithMarkLock(func() error {
		return a.ret.store.SetMarks(ctx, seen, favorite, protected, time.Now())
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

var _ vlapi.RetentionController = (*App)(nil)
var _ retention.Env = (*App)(nil)
