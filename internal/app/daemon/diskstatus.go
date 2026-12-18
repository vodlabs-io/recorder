package daemon

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/vodlabs-io/recorder/internal/diskspace"
)

// diskStatusKey is the KV key holding the daemon's Storage roots and their free
// space. It rides the clients' existing "daemon.>" KV watch, so the desktop app,
// the Web UI and the Dashboard all receive it without any new subscription.
const diskStatusKey = "daemon.disk_status"

// Sampling cadence. The fast rate engages once a root is already low, since
// concurrent recordings can write past the whole stop floor between two slow
// samples.
const (
	diskSampleInterval    = 60 * time.Second
	diskSampleLowInterval = 5 * time.Second
)

// diskStatus is the published document: every Storage root the daemon writes to,
// with what the last sample found.
type diskStatus struct {
	Roots []diskspace.Root `json:"roots"`
	// WarnBytes is the level the states were classified against, so a client can
	// explain the warning it is showing without reading config separately.
	WarnBytes uint64    `json:"warn_bytes"`
	SampledAt time.Time `json:"sampled_at"`
}

// runDiskMonitor samples the Storage roots and publishes them until ctx ends.
// RecheckStorage asks it for a sample between ticks.
func (a *App) runDiskMonitor(ctx context.Context) {
	// Key for the set of roots the previous sample could not probe. Nil until
	// the first sample has landed: a daemon starting with an offline drive has
	// no transition to react to, and the index is doing its own first walk.
	var unreachable *string
	// Callers of RecheckStorage waiting on the next sample.
	var asked []chan []diskspace.Root
	for {
		roots := a.sampleAndPublishDisk(ctx)
		nowUnreachable := unreachableKey(roots)
		a.shareUnreachable(roots)

		switch {
		case len(asked) > 0:
			a.storageRechecked(ctx, roots)
		case unreachable != nil && *unreachable != nowUnreachable:
			// A root coming back (or dropping out) changes which VODs the VOD
			// Archive should list, and the index's processing hooks never see
			// it, so rescan on the transition rather than waiting for the TTL.
			if a.vodIndex != nil {
				a.log.Info("Storage root reachability changed; rescanning the VOD Archive")
				a.vodIndex.Rescan()
			}
			// Moves waiting out a backoff on a folder that is back retry now.
			if back := recoveredPaths(*unreachable, nowUnreachable); len(back) > 0 && a.procSvc != nil {
				a.procSvc.DestinationsRecovered(ctx, back)
			}
		}
		unreachable = &nowUnreachable
		for _, reply := range asked {
			reply <- roots
		}
		asked = nil

		// Unknown counts as a reason to re-sample quickly too, so a recovered
		// drive stops reading as unreachable promptly.
		interval := diskSampleInterval
		for _, r := range roots {
			if r.State != diskspace.StateOK {
				interval = diskSampleLowInterval
				break
			}
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case reply := <-a.diskRecheck:
			timer.Stop()
			asked = append(asked, reply)
		}
	}
}

// RecheckStorage samples the Storage roots now instead of at the next tick, for
// a user who has just reconnected a drive or fixed a folder, and returns what
// the sample found. A request made while a sample is under way waits for the
// next one, so the answer never predates the ask.
func (a *App) RecheckStorage(ctx context.Context) ([]diskspace.Root, error) {
	reply := make(chan []diskspace.Root, 1) // buffered: the monitor never waits on a caller that gave up
	select {
	case a.diskRecheck <- reply:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case roots := <-reply:
		return roots, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// storageRechecked acts on a sample a user asked for. The cause they fixed may
// never have shown as a transition — a permission repaired between two samples
// that both read the folder as reachable, or a Scan folder, which no sample
// covers — so it retries the pending moves into every folder reachable now and
// walks the VOD Archive even while it is busy.
func (a *App) storageRechecked(ctx context.Context, roots []diskspace.Root) {
	a.log.Info("Storage roots re-checked on request; rescanning the VOD Archive")
	if a.vodIndex != nil {
		a.vodIndex.ForceRescan()
	}
	if a.procSvc == nil {
		return
	}
	var reachable []string
	for _, r := range roots {
		if r.State != diskspace.StateUnknown {
			reachable = append(reachable, r.Paths...)
		}
	}
	a.procSvc.DestinationsRecovered(ctx, reachable)
}

// unreachableKey identifies the set of roots that could not be probed, so two
// samples can be compared for a root appearing or disappearing.
func unreachableKey(roots []diskspace.Root) string {
	var paths []string
	for _, r := range roots {
		if r.State == diskspace.StateUnknown {
			// An unprobeable folder is never grouped with another, so a root in
			// this state carries exactly the one path.
			paths = append(paths, r.Paths...)
		}
	}
	sort.Strings(paths)
	return strings.Join(paths, "\x00")
}

// recoveredPaths returns the paths in the before key that are absent from the
// after key: folders that could not be probed and now can.
func recoveredPaths(before, after string) []string {
	if before == "" {
		return nil
	}
	still := make(map[string]bool)
	if after != "" {
		for _, p := range strings.Split(after, "\x00") {
			still[p] = true
		}
	}
	var back []string
	for _, p := range strings.Split(before, "\x00") {
		if !still[p] {
			back = append(back, p)
		}
	}
	return back
}

// sampleAndPublishDisk probes every Storage root, acts on the download root if
// it has crossed the hard floor, publishes the result and returns it.
func (a *App) sampleAndPublishDisk(ctx context.Context) []diskspace.Root {
	roots := a.diskRoots(ctx)
	for _, r := range roots {
		// Only the download root can cost footage: it is the one being written
		// to while a Broadcast is live. An archive root filling up wedges moves,
		// which is recoverable and needs no intervention here.
		if r.Download && r.State != diskspace.StateUnknown {
			if diskspace.MustStop(r.Usage) {
				a.stopRecordingForSpace(r)
			} else if diskspace.CanStart(r.Usage) && a.procSvc != nil {
				// Space is back above the start floor: wake any post-processing
				// job that deferred itself, rather than making it wait for the
				// next recording to finish.
				a.procSvc.SignalSpaceAvailable()
			}
		}
	}

	if a.retentionReady() {
		a.ret.cleaner.DiskSampled(retentionDisks(roots))
	}

	if a.natsKV == nil {
		return roots
	}
	doc := diskStatus{Roots: roots, WarnBytes: a.lowSpaceWarnBytes(), SampledAt: time.Now()}
	b, err := json.Marshal(doc)
	if err != nil {
		a.log.Warn("Failed to encode disk status", "error", err)
		return roots
	}
	if _, err := a.natsKV.Put(ctx, diskStatusKey, b); err != nil {
		a.log.Warn("Failed to publish disk status", "error", err)
	}
	return roots
}

// diskRoots resolves the configured folders to Storage roots and probes each.
func (a *App) diskRoots(ctx context.Context) []diskspace.Root {
	a.cfgMu.RLock()
	downloadDir := a.appCfg.Session.DownloadDir
	a.cfgMu.RUnlock()

	return diskspace.Prober{
		Sampler:   diskspace.System(),
		WarnBytes: a.lowSpaceWarnBytes(),
	}.Group(ctx, downloadDir, a.vodArchiveRoots())
}

// lowSpaceWarnBytes returns the configured warning level in bytes.
func (a *App) lowSpaceWarnBytes() uint64 {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	gb := a.appCfg.Processing.LowSpaceWarnGB
	if gb <= 0 {
		return 0
	}
	return uint64(gb) << 30
}

// stopRecordingForSpace cancels active recordings once the download root has
// crossed the hard floor, so their Recordings finalize cleanly instead of being
// truncated mid-write when the filesystem refuses the next block.
//
// Sessions do not resume until free space clears the higher start floor. That
// gap is deliberate: restarting at the same level space was lost at would churn
// Sessions on and off while it hovered there.
func (a *App) stopRecordingForSpace(root diskspace.Root) {
	if a.sessionReg == nil {
		return
	}
	stopped := a.sessionReg.StopForSpace()
	if stopped > 0 {
		a.log.Warn("Stopped recordings: download folder is out of space",
			"sessions", stopped, "free_bytes", root.Usage.FreeBytes,
			"floor_bytes", uint64(diskspace.StopFloorBytes))
	}
}
