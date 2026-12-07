package download

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/vodlabs-io/recorder/internal/diskspace"
	"github.com/vodlabs-io/recorder/internal/sharing"
)

// KV keys. A top-level prefix outside streamer.>/daemon.>, like encode.*, so
// the Dashboard bridge never mirrors them; the apps subscribe to download.>
// (shared/daemon/session.ts DEFAULT_KV_FILTERS).
const (
	kvQueueRev = "download.queue_rev"
	kvPending  = "download.pending"
	kvProgress = "download.progress"
)

// DefaultWorkers is how many Downloads run at once. They wait on the
// network, not the CPU, so more than one.
const DefaultWorkers = 2

// Options configure a Service.
type Options struct {
	// DBPath is downloads.db.
	DBPath string
	Cloud  Cloud
	// KV is where the queue announces changes and progress; nil announces
	// nothing.
	KV     jetstream.KeyValue
	Logger *slog.Logger
	// Folders returns the Download folder and the output template as they
	// are configured now.
	Folders func() (downloadDir, template string)
	// Archive returns the Archive folder a VOD at localDir (in the Download
	// folder) moves to, and its path there, by the Streamer's usual rule; ""
	// when it stays in the Download folder. Nil keeps every VOD there.
	Archive func(ctx context.Context, platform, username, localDir string) (dest, relDir string)
	// Floor is the free space a Download must leave on the volume that holds
	// dir. Nil leaves the recording start floor.
	Floor func(dir string) uint64
	// Limit is Cleanup's storage limit and what recordings use of it now;
	// limit 0 is none. A Download starts only once it fits under the limit,
	// so that it never makes Cleanup delete older recordings. Nil is none.
	Limit func() (limit, used int64)
	// Changed is told the folders a finished Download added to the VOD
	// Archive.
	Changed func(dirs ...string)
	// Imported is told each imported file's path and piece hashes, so Sharing
	// doesn't hash it again.
	Imported func(path string, h sharing.FileHash)
	// Previews makes a file's thumbnail and previews; nil makes none.
	Previews func(ctx context.Context, dir, file string, hdr PreviewHeader)
	// Workers is how many Downloads run at once; 0 is DefaultWorkers.
	Workers int
	// Disk probes free space; nil is the system's.
	Disk diskspace.Sampler
	// Transfer fetches pieces from the cache; nil is sharing.TransferClient.
	Transfer *http.Client
}

// PreviewHeader names the VOD a preview is made for.
type PreviewHeader struct {
	Platform, Username string
	Start              time.Time
}

// Service runs the Download queue.
type Service struct {
	opts Options
	db   *sql.DB
	log  *slog.Logger
	now  func() time.Time

	limit    *sharing.Limiter
	transfer *http.Client
	claimMu  sync.Mutex

	mu        sync.Mutex
	wake      chan struct{} // closed and replaced to wake every worker
	running   map[int64]*run
	live      map[int64]*job // running Downloads' files, for playback
	calls     []time.Time
	backoff   time.Time
	allowance *Allowance
	busy      map[string]int // Archive folders being written
}

// run is a Download in progress.
type run struct {
	ctx    context.Context
	cancel context.CancelFunc
	// stop is why the user stopped it: "pause", "cancel" or "queue" (the
	// whole queue was paused); "" while it runs or at shutdown.
	stop string

	mu       sync.Mutex
	progress Progress
	moved    int64     // bytes since the last speed sample
	sampled  time.Time // when speed was last sampled
}

// New opens downloads.db. Run starts the workers.
func New(ctx context.Context, opts Options) (*Service, error) {
	db, err := openDB(ctx, opts.DBPath)
	if err != nil {
		return nil, err
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if opts.Workers <= 0 {
		opts.Workers = DefaultWorkers
	}
	if opts.Disk == nil {
		opts.Disk = diskspace.System()
	}
	transfer := opts.Transfer
	if transfer == nil {
		transfer = sharing.TransferClient()
	}
	s := &Service{opts: opts, db: db, log: log, now: time.Now, transfer: transfer,
		wake: make(chan struct{}), running: map[int64]*run{}, live: map[int64]*job{}, busy: map[string]int{}}
	s.limit = sharing.NewLimiter(s.rate(ctx))
	if a, ok := s.loadAllowance(ctx); ok {
		s.allowance = &a
	}
	return s, nil
}

// Run runs the workers until ctx ends, then waits for them to stop. A
// Download stopped by shutdown stays in the queue and resumes next start.
func (s *Service) Run(ctx context.Context) {
	s.publish(ctx)
	var wg sync.WaitGroup
	for i := 0; i < s.opts.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.worker(ctx)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.runNotices(ctx)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.reportProgress(ctx)
	}()
	s.signal()
	wg.Wait()
}

// Close closes downloads.db. Call it after Run has returned.
func (s *Service) Close() error { return s.db.Close() }

// signal wakes every idle worker to look at the queue again.
func (s *Service) signal() {
	s.mu.Lock()
	close(s.wake)
	s.wake = make(chan struct{})
	s.mu.Unlock()
}

func (s *Service) woken() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wake
}

// worker runs one Download at a time, in queue order, and sleeps until the
// queue changes or a waiting Download is due.
func (s *Service) worker(ctx context.Context) {
	for ctx.Err() == nil {
		// Taken before claiming, so a change made meanwhile still wakes it.
		woken := s.woken()
		d, err := s.claim(ctx)
		if err != nil {
			s.log.Error("Failed to claim a download", "error", err)
		}
		if d != nil {
			s.runOne(ctx, d)
			continue
		}
		wait := time.Hour
		if at, ok := s.nextDue(ctx); ok {
			wait = max(at.Sub(s.now()), time.Second)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-woken:
		case <-t.C:
		}
		t.Stop()
	}
}

// reportProgress samples speed and publishes the running Downloads'
// progress about once a second.
func (s *Service) reportProgress(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	shown := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var list []Progress
		s.mu.Lock()
		for _, r := range s.running {
			list = append(list, r.sample(s.now()))
		}
		s.mu.Unlock()
		if len(list) == 0 {
			if shown {
				s.kvDelete(ctx, kvProgress)
				shown = false
			}
			continue
		}
		data, err := json.Marshal(list)
		if err == nil && s.opts.KV != nil {
			_, _ = s.opts.KV.Put(ctx, kvProgress, data)
			shown = true
		}
	}
}

// sample works out the speed since the last sample.
func (r *run) sample(now time.Time) Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.sampled.IsZero() {
		if dt := now.Sub(r.sampled).Seconds(); dt > 0 {
			cur := float64(r.moved) / dt
			if r.progress.Speed == 0 {
				r.progress.Speed = int64(cur)
			} else {
				r.progress.Speed = int64(0.7*float64(r.progress.Speed) + 0.3*cur)
			}
		}
	}
	r.moved, r.sampled = 0, now
	p := r.progress
	p.EtaSec = 0
	if p.Stage == "download" && p.Speed > 0 && p.Size > p.Have {
		p.EtaSec = (p.Size - p.Have) / p.Speed
	}
	return p
}

func (r *run) update(fn func(p *Progress)) {
	r.mu.Lock()
	fn(&r.progress)
	r.mu.Unlock()
}

func (r *run) add(n int64) {
	r.mu.Lock()
	r.progress.Have += n
	r.moved += n
	r.mu.Unlock()
}

// publish announces that the queue changed: a new revision, and how many
// Downloads are not finished, for the apps' badge.
func (s *Service) publish(ctx context.Context) {
	if s.opts.KV == nil {
		return
	}
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM downloads WHERE status NOT IN `+terminalStatuses).Scan(&n)
	_, _ = s.opts.KV.PutString(ctx, kvPending, strconv.Itoa(n))
	_, _ = s.opts.KV.PutString(ctx, kvQueueRev, strconv.FormatInt(s.now().UnixNano(), 10))
}

func (s *Service) kvDelete(ctx context.Context, key string) {
	if s.opts.KV != nil {
		_ = s.opts.KV.Delete(ctx, key)
	}
}

// noteAllowance keeps the Allowance the backend last reported.
func (s *Service) noteAllowance(a Allowance) {
	s.mu.Lock()
	changed := s.allowance == nil || *s.allowance != a
	s.allowance = &a
	s.mu.Unlock()
	if changed {
		if data, err := json.Marshal(a); err == nil {
			s.setMeta(context.Background(), "allowance", string(data))
		}
	}
}

func (s *Service) loadAllowance(ctx context.Context) (Allowance, bool) {
	var a Allowance
	v, ok := s.meta(ctx, "allowance")
	if !ok || json.Unmarshal([]byte(v), &a) != nil {
		return a, false
	}
	return a, true
}

// BusyDirs are the Archive folders finished Downloads are being copied to,
// which the VOD Archive shouldn't list until they are complete.
func (s *Service) BusyDirs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.busy))
	for d := range s.busy {
		out = append(out, d)
	}
	return out
}

func (s *Service) setBusy(dir string, on bool) {
	s.mu.Lock()
	if on {
		s.busy[dir]++
	} else if s.busy[dir]--; s.busy[dir] <= 0 {
		delete(s.busy, dir)
	}
	s.mu.Unlock()
}
