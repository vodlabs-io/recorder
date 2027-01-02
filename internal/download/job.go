package download

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/vodlabs-io/recorder/internal/diskspace"
	"github.com/vodlabs-io/recorder/internal/sharing"
)

// Why a Download is waiting.
const (
	WaitingSharer  = "sharer"  // nobody who shares it is online
	WaitingCache   = "cache"   // the cache is busy or switched off
	WaitingAccount = "account" // the backend won't serve this Recorder now
	WaitingNetwork = "network" // VodLabs or the cache can't be reached
)

const (
	// stagingDir is the hidden folder in the Download folder that unfinished
	// Downloads are written into; the VOD Archive skips hidden folders.
	stagingDir = ".vodlabs-downloads"
	// partSuffix marks a file that isn't checked yet.
	partSuffix = ".part"
	// fetchers is how many pieces one Download fetches at once.
	fetchers = 3
	// maxVerifyFailures: a Download whose files keep failing their check
	// after every bad piece was fetched again gives up.
	maxVerifyFailures = 3
	// Retry delays.
	retrySharer  = 2 * time.Minute
	retryCache   = 5 * time.Minute
	retryAccount = 10 * time.Minute
	retryNetwork = time.Minute
	retryDisk    = 5 * time.Minute
	// maxIdleGrants: grants that keep coming back empty while a Sharer is
	// online (about a minute of them) mean its Recorder isn't sending.
	maxIdleGrants = 30
)

// file is one file of a Download.
type file struct {
	Ord       int
	Name      string
	SHA256    string
	Size      int64
	PieceSize int64
	StartedAt time.Time
	EndedAt   time.Time
	Duration  float64
	Pieces    []byte // 32-byte SHA-256 per piece, from the manifest
	BTRoot    string
	Verified  bool

	mu   sync.Mutex
	have []byte // bitset of pieces written and checked
	fh   *os.File
	// landed is closed, and replaced, when a piece is written (play.go).
	landed chan struct{}
	// from is where a player waits: missing pieces are fetched from here.
	from atomic.Int64
}

func (f *file) count() int64 { return sharing.PieceCount(f.Size, f.PieceSize) }

func (f *file) pieceLen(i int64) int64 {
	return min(f.PieceSize, f.Size-i*f.PieceSize)
}

func (f *file) pieceHash(i int64) []byte { return f.Pieces[i*32 : (i+1)*32] }

func (f *file) has(i int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int(i/8) < len(f.have) && f.have[i/8]&(1<<(i%8)) != 0
}

func (f *file) mark(i int64, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if need := int((f.count() + 7) / 8); len(f.have) < need {
		f.have = append(f.have, make([]byte, need-len(f.have))...)
	}
	if on {
		f.have[i/8] |= 1 << (i % 8)
		if f.landed != nil {
			close(f.landed)
			f.landed = nil
		}
	} else {
		f.have[i/8] &^= 1 << (i % 8)
	}
}

// missing returns up to n pieces it doesn't have, in order from where a
// player waits (the start, when none does), then from the start.
func (f *file) missing(n int) []int64 {
	var out []int64
	from := min(max(f.from.Load(), 0), f.count())
	for _, r := range [][2]int64{{from, f.count()}, {0, from}} {
		for i := r[0]; i < r[1] && len(out) < n; i++ {
			if !f.has(i) {
				out = append(out, i)
			}
		}
	}
	return out
}

// firstMissing is the first piece not written yet; count() when none.
func (f *file) firstMissing() int64 {
	for i := int64(0); i < f.count(); i++ {
		if !f.has(i) {
			return i
		}
	}
	return f.count()
}

func (f *file) haveBytes() int64 {
	var n int64
	for i := int64(0); i < f.count(); i++ {
		if f.has(i) {
			n += f.pieceLen(i)
		}
	}
	return n
}

func (f *file) complete() bool { return f.haveBytes() == f.Size }

func (f *file) haveCopy() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.have...)
}

// job is a claimed Download with its files.
type job struct {
	Download
	access         string
	staging        string
	target         string
	verifyFailures int
	files          []*file
	// playing is the Ord+1 of the file a player waits on; 0 for none.
	playing atomic.Int32
	// ended is closed when the run stops (play.go).
	ended chan struct{}
	// moved is closed, and replaced, when a player jumps to a place the
	// fetch loop isn't asking for (play.go).
	moveMu sync.Mutex
	moved  chan struct{}
	// jumped: a player seeked since the fetch loop last asked for a grant.
	jumped bool
}

// next is the file to fetch next: the one a player waits on, else the first
// not complete; nil once all are.
func (j *job) next() *file {
	if p := int(j.playing.Load()) - 1; p >= 0 {
		for _, f := range j.files {
			if f.Ord == p && !f.complete() {
				return f
			}
		}
	}
	for _, f := range j.files {
		if !f.complete() {
			return f
		}
	}
	return nil
}

func (j *job) complete() bool {
	for _, f := range j.files {
		if !f.complete() {
			return false
		}
	}
	return true
}

// path is where a file is in the staging folder: name.part until checked.
func (j *job) path(f *file) string {
	if f.Verified {
		return filepath.Join(j.staging, f.Name)
	}
	return filepath.Join(j.staging, f.Name+partSuffix)
}

func (s *Service) load(ctx context.Context, d Download) (*job, error) {
	j := &job{Download: d}
	if err := s.db.QueryRowContext(ctx, `SELECT access, staging, target, verify_failures FROM downloads WHERE id = ?`,
		d.ID).Scan(&j.access, &j.staging, &j.target, &j.verifyFailures); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ord, name, sha256, size, piece_size, started_at, ended_at, duration,
		pieces, bt_root, have, verified FROM download_files WHERE download_id = ? ORDER BY ord`, d.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		f := &file{}
		var started, ended int64
		if err := rows.Scan(&f.Ord, &f.Name, &f.SHA256, &f.Size, &f.PieceSize, &started, &ended, &f.Duration,
			&f.Pieces, &f.BTRoot, &f.have, &f.Verified); err != nil {
			return nil, err
		}
		f.StartedAt, f.EndedAt = fromUnix(started), fromUnix(ended)
		j.files = append(j.files, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(j.files) == 0 {
		return nil, fmt.Errorf("%w: the download has no files", ErrInvalid)
	}
	return j, nil
}

// runOne runs a claimed Download and records how it ended.
func (s *Service) runOne(ctx context.Context, d *Download) {
	s.mu.Lock()
	r := s.running[d.ID]
	s.mu.Unlock()
	log := s.log.With("download", d.ID)
	log.Info("Starting download", "vod", d.VOD, "size", d.Size)

	o, j := s.runJob(r.ctx, r, *d)
	s.endLive(d.ID)
	if j != nil {
		for _, f := range j.files {
			if f.fh != nil {
				f.fh.Close()
			}
		}
	}

	// Bookkeeping must outlive a stopped run.
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	s.mu.Lock()
	delete(s.running, d.ID)
	stop := r.stop
	s.mu.Unlock()
	stopped := r.ctx.Err() != nil
	r.cancel()

	if o.status != StatusDone && stopped {
		switch stop {
		case "pause":
			o = outcome{status: StatusPaused, reason: PausedUser}
		case "cancel":
			s.discard(bg, d.ID)
			o = outcome{status: StatusCancelled}
		default: // the whole queue was paused, or the daemon is stopping
			o = outcome{status: StatusQueued}
		}
	}
	if o.status == StatusFailed && o.reason != FailedImport {
		s.discard(bg, d.ID)
	}
	switch o.status {
	case StatusFailed:
		log.Warn("Download failed", "reason", o.reason, "error", o.err)
	case StatusDone:
		log.Info("Download finished", "dir", o.dir, "warning", o.warning)
	default:
		log.Info("Download stopped", "status", o.status, "reason", o.reason, "error", o.err)
	}
	if err := s.finish(bg, d.ID, o); err != nil {
		log.Error("Failed to record how a download ended", "error", err)
	}
}

// runJob fetches what is missing, checks it and imports the VOD.
func (s *Service) runJob(ctx context.Context, r *run, d Download) (outcome, *job) {
	j, err := s.load(ctx, d)
	if err != nil {
		if errors.Is(err, ErrInvalid) {
			return failed(FailedFiles, err), nil
		}
		return waiting(WaitingNetwork, "The download queue couldn't be read: "+err.Error(), s.now().Add(retryNetwork)), nil
	}
	if o, done := s.alreadyImported(ctx, j); done {
		return o, j
	}
	if !j.complete() {
		v, err := s.fetchVOD(ctx, d.VOD)
		if err != nil {
			return s.trouble(err), j
		}
		if !v.Fetchable {
			return failed(FailedWithdrawn, errors.New("this VOD is no longer shared")), j
		}
		j.access = v.Access
		if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET display_name=?, title=?, category=?, access=?
			WHERE id = ?`, v.DisplayName, v.Title, v.Category, v.Access, d.ID); err != nil {
			s.log.Warn("Failed to update a download", "id", d.ID, "error", err)
		}
		j.DisplayName, j.Title, j.Category = v.DisplayName, v.Title, v.Category
	}
	for _, f := range j.files {
		if f.Pieces != nil {
			continue
		}
		if err := s.fetchManifest(ctx, f); err != nil {
			return s.trouble(err), j
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE download_files SET pieces=?, bt_root=? WHERE download_id=? AND ord=?`,
			f.Pieces, f.BTRoot, d.ID, f.Ord); err != nil {
			return waiting(WaitingNetwork, err.Error(), s.now().Add(retryNetwork)), j
		}
	}
	if o, ok := s.prepare(ctx, r, j); !ok {
		return o, j
	}
	s.goLive(j)
	for {
		for f := j.next(); f != nil; f = j.next() {
			if o := s.fetchFile(ctx, r, j, f); o != nil {
				return *o, j
			}
			if ctx.Err() != nil {
				return outcome{status: StatusQueued}, j
			}
		}
		s.setStage(ctx, r, j, StatusVerifying, "verify")
		err := s.verify(ctx, r, j)
		if ctx.Err() != nil {
			return outcome{status: StatusQueued}, j
		}
		if err == nil {
			break
		}
		if errors.Is(err, errWrongPieces) {
			return failed(FailedVerify, errors.New("the shared files don't match their own description")), j
		}
		if errors.Is(err, errBadPieces) {
			j.verifyFailures++
			_, _ = s.db.ExecContext(ctx, `UPDATE downloads SET verify_failures=? WHERE id=?`, j.verifyFailures, j.ID)
			if j.verifyFailures >= maxVerifyFailures {
				return failed(FailedVerify, errors.New("the downloaded files kept failing their check")), j
			}
			s.log.Warn("Pieces failed the file check; fetching them again", "download", j.ID)
			s.setStage(ctx, r, j, StatusDownloading, "")
			continue
		}
		return waiting(WaitingNetwork, "The files couldn't be checked: "+err.Error(), s.now().Add(retryDisk)), j
	}
	return s.importVOD(ctx, r, j), j
}

func failed(reason string, err error) outcome {
	return outcome{status: StatusFailed, reason: reason, err: err.Error()}
}

func waiting(reason, msg string, at time.Time) outcome {
	return outcome{status: StatusWaiting, reason: reason, err: msg, resumeAt: at}
}

// trouble turns an error from the backend into how the Download carries on.
func (s *Service) trouble(err error) outcome {
	now := s.now()
	if errors.Is(err, ErrInvalid) {
		return failed(FailedFiles, err)
	}
	status, code := apiCode(err)
	switch {
	case code == "cache_off":
		return waiting(WaitingCache, refusal(code), now.Add(retryAccount))
	case refusal(code) != "":
		return waiting(WaitingAccount, refusal(code), now.Add(retryAccount))
	case status == 404:
		return failed(FailedNotFound, errors.New("VodLabs no longer has this VOD"))
	case status == 410:
		return failed(FailedWithdrawn, errors.New("this VOD is no longer shared"))
	case errors.Is(err, errBudget), status == 429:
		return waiting(WaitingNetwork, "Waiting a minute: too many requests to VodLabs", now.Add(retryNetwork))
	case status >= 500:
		return waiting(WaitingNetwork, "VodLabs is having trouble; trying again soon", now.Add(retryNetwork))
	}
	return waiting(WaitingNetwork, "Can't reach VodLabs: "+err.Error(), now.Add(retryNetwork))
}

// setStage records a running Download's status and stage.
func (s *Service) setStage(ctx context.Context, r *run, j *job, status, stage string) {
	_, _ = s.db.ExecContext(ctx, `UPDATE downloads SET status=?, stage=? WHERE id=?`, status, stage, j.ID)
	r.update(func(p *Progress) {
		p.Stage = stage
		if stage == "" {
			p.Stage = "download"
		}
	})
	s.publish(ctx)
}

// prepare opens the staging files, making them if need be. A file that is
// gone takes its pieces with it.
func (s *Service) prepare(ctx context.Context, r *run, j *job) (outcome, bool) {
	if j.staging == "" {
		downloadDir, _ := s.folders()
		if downloadDir == "" {
			return paused(PausedDisk, "No Download folder is set", s.now().Add(retryDisk)), false
		}
		j.staging = filepath.Join(downloadDir, stagingDir, strconv.FormatInt(j.ID, 10))
		if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET staging=? WHERE id=?`, j.staging, j.ID); err != nil {
			return waiting(WaitingNetwork, err.Error(), s.now().Add(retryNetwork)), false
		}
	}
	if err := os.MkdirAll(j.staging, 0o755); err != nil {
		return paused(PausedDisk, "The Download folder can't be written: "+err.Error(), s.now().Add(retryDisk)), false
	}
	var have int64
	for _, f := range j.files {
		p := j.path(f)
		info, err := os.Stat(p)
		if err != nil && f.Verified {
			// A checked file that went missing is fetched again.
			f.Verified = false
			p = j.path(f)
			info, err = os.Stat(p)
		}
		if err != nil || info.Size() != f.Size {
			f.mu.Lock()
			f.have = nil
			f.mu.Unlock()
			f.Verified = false
			p = j.path(f)
		}
		fh, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			return paused(PausedDisk, "The Download folder can't be written: "+err.Error(), s.now().Add(retryDisk)), false
		}
		// A sparse file of the right size: pieces are written where they go.
		if err := fh.Truncate(f.Size); err != nil {
			fh.Close()
			return paused(PausedDisk, "The Download folder can't be written: "+err.Error(), s.now().Add(retryDisk)), false
		}
		f.fh = fh
		have += f.haveBytes()
		s.saveFile(ctx, j, f)
	}
	j.Have = have
	r.update(func(p *Progress) { p.Have, p.Size = have, j.Size })
	_, _ = s.db.ExecContext(ctx, `UPDATE downloads SET have=? WHERE id=?`, have, j.ID)
	if ok, msg := s.roomFor(ctx, j.staging, j.Size-have); !ok {
		return paused(PausedDisk, msg, s.now().Add(retryDisk)), false
	}
	if ok, msg := s.underLimit(j); !ok {
		return paused(PausedDisk, msg, s.now().Add(retryDisk)), false
	}
	return outcome{}, true
}

// underLimit says whether j fits under Cleanup's storage limit, with the
// other Downloads running now, which aren't in the Archive yet.
func (s *Service) underLimit(j *job) (bool, string) {
	if s.opts.Limit == nil {
		return true, ""
	}
	limit, used := s.opts.Limit()
	if limit <= 0 {
		return true, ""
	}
	s.mu.Lock()
	for id, r := range s.running {
		if id != j.ID {
			r.mu.Lock()
			used += r.progress.Size
			r.mu.Unlock()
		}
	}
	s.mu.Unlock()
	if used+j.Size <= limit {
		return true, ""
	}
	return false, fmt.Sprintf("Needs %s more room under Cleanup's %s storage limit",
		humanize.Bytes(uint64(used+j.Size-limit)), humanize.Bytes(uint64(limit)))
}

func paused(reason, msg string, at time.Time) outcome {
	return outcome{status: StatusPaused, reason: reason, err: msg, resumeAt: at}
}

func (s *Service) folders() (string, string) {
	if s.opts.Folders == nil {
		return "", ""
	}
	return s.opts.Folders()
}

// roomFor says whether need more bytes fit on dir's volume above the floor.
func (s *Service) roomFor(ctx context.Context, dir string, need int64) (bool, string) {
	u, err := diskspace.ProbeNearest(ctx, s.opts.Disk, dir, diskspace.DefaultProbeTimeout)
	if err != nil {
		return false, "The Download folder's free space can't be read"
	}
	floor := uint64(diskspace.StartFloorBytes)
	if s.opts.Floor != nil {
		floor = max(floor, s.opts.Floor(dir))
	}
	want := floor + uint64(max(need, 0))
	if u.FreeBytes >= want {
		return true, ""
	}
	return false, fmt.Sprintf("Needs %s more free space in the Download folder", humanize.Bytes(want-u.FreeBytes))
}

// saveFile records a file's pieces, even as the run stops.
func (s *Service) saveFile(ctx context.Context, j *job, f *file) {
	if _, err := s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE download_files SET have=?, verified=? WHERE download_id=? AND ord=?`,
		f.haveCopy(), f.Verified, j.ID, f.Ord); err != nil {
		s.log.Warn("Failed to save a download's pieces", "download", j.ID, "error", err)
	}
}

// fetchFile fetches a file's missing pieces, batch by batch. It returns nil
// once the file is complete or the run is stopped, and otherwise why the
// Download has to wait.
func (s *Service) fetchFile(ctx context.Context, r *run, j *job, f *file) *outcome {
	var report []int64 // pieces a grant covered that the cache didn't have
	idle, callErrs, fetchErrs := 0, 0, 0
	seek := false // the next grant request follows a player's jump
	for ctx.Err() == nil {
		// Watching starts before the player's place is read, so a jump at any
		// point from here on ends the request below.
		gctx, stop := j.untilMoved(ctx)
		if j.next() != f {
			stop()
			return nil // a player waits on another file
		}
		// The jump is taken before the pieces are picked: a request marked as a
		// seek asks for the place the player jumped to.
		seek = j.takeJump() || seek
		want := f.missing(maxGrantPieces)
		if len(want) == 0 {
			stop()
			return nil
		}
		var batch int64
		for _, i := range want {
			batch += f.pieceLen(i)
		}
		if ok, msg := s.roomFor(ctx, j.staging, batch); !ok {
			stop()
			o := paused(PausedDisk, msg, s.now().Add(retryDisk))
			return &o
		}
		resp, err := s.grants(gctx, grantRequest{VOD: j.VOD, File: f.SHA256, Pieces: want, Missing: report,
			Wait: grantWait, Seek: seek})
		moved := gctx.Err() != nil
		stop()
		if ctx.Err() != nil {
			return nil
		}
		if moved {
			continue // a player jumped: ask from there at once
		}
		if err != nil {
			if status, _ := apiCode(err); status == 0 && !errors.Is(err, errBudget) && callErrs < 3 {
				callErrs++
				sleep(ctx, time.Duration(callErrs)*5*time.Second)
				continue
			}
			o := s.trouble(err)
			return &o
		}
		report, callErrs, seek = nil, 0, false
		r.update(func(p *Progress) { p.Sources = resp.HoldersOnline })
		switch resp.Status {
		case grantExhausted:
			at := s.now().Add(time.Hour)
			if resp.Allowance != nil && resp.Allowance.ResetsAt.After(s.now()) {
				at = resp.Allowance.ResetsAt
			}
			o := paused(PausedAllowance, "Today's download allowance is used up", at)
			return &o
		case grantWaiting:
			o := waiting(WaitingSharer, "Nobody sharing this VOD is online", s.now().Add(retrySharer))
			return &o
		case grantQueued:
			o := waiting(WaitingCache, "Downloads are busy right now", s.now().Add(retryCache))
			return &o
		}
		if len(resp.Granted) == 0 {
			// A Sharer is online and sending; ask again.
			if idle++; idle >= maxIdleGrants {
				o := waiting(WaitingSharer, "The Sharer's Recorder isn't sending this VOD right now", s.now().Add(retrySharer))
				return &o
			}
			sctx, stop := j.untilMoved(ctx)
			sleep(sctx, 2*time.Second)
			stop()
			continue
		}
		idle = 0
		if err := sharing.CheckCacheURL(resp.BaseURL); err != nil {
			s.log.Warn("Refused the download cache's address", "error", err)
			o := waiting(WaitingCache, "The download cache's address was refused", s.now().Add(retryAccount))
			return &o
		}
		got, notCached, lastErr := s.fetchRuns(ctx, r, j, f, resp.BaseURL, resp.Granted)
		if f.fh != nil {
			_ = f.fh.Sync()
		}
		s.saveFile(ctx, j, f)
		_, _ = s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE downloads SET have=? WHERE id=?`, j.haveBytes(), j.ID)
		if ctx.Err() != nil {
			return nil
		}
		if len(notCached) > maxGrantPieces {
			notCached = notCached[:maxGrantPieces]
		}
		report = notCached
		if got == 0 && len(notCached) == 0 {
			if fetchErrs++; fetchErrs >= 5 {
				msg := "Pieces couldn't be fetched from the download cache"
				if lastErr != nil {
					msg += ": " + lastErr.Error()
				}
				o := waiting(WaitingNetwork, msg, s.now().Add(retryNetwork))
				return &o
			}
			sleep(ctx, time.Duration(fetchErrs)*2*time.Second)
		} else {
			fetchErrs = 0
		}
	}
	return nil
}

func (j *job) haveBytes() int64 {
	var n int64
	for _, f := range j.files {
		n += f.haveBytes()
	}
	return n
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

var (
	// errBadPieces: the whole-file check failed and the bad pieces were found.
	errBadPieces = errors.New("pieces failed the file check")
	// errWrongPieces: every piece checks out but the file doesn't.
	errWrongPieces = errors.New("the file's pieces don't add up to the file")
)

// verify hashes each file that isn't checked yet. A file whose hash matches
// is renamed to its own name; one that doesn't has its bad pieces forgotten,
// to be fetched again. The BitTorrent root Sharing keeps is the one worked
// out here, not the one the Sharer reported.
func (s *Service) verify(ctx context.Context, r *run, j *job) error {
	var total, done int64
	for _, f := range j.files {
		if !f.Verified {
			total += f.Size
		}
	}
	r.update(func(p *Progress) { p.Have, p.Size = 0, total })
	pace := &progressPacer{r: r, done: &done}
	bad := false
	for _, f := range j.files {
		if f.Verified {
			continue
		}
		h, err := sharing.HashFile(ctx, j.path(f), pace)
		if err != nil {
			return err
		}
		if h.SHA256 == f.SHA256 && h.Size == f.Size && bytes.Equal(h.Pieces, f.Pieces) {
			f.BTRoot = h.BTRoot
			if err := s.markVerified(ctx, j, f); err != nil {
				return err
			}
			continue
		}
		dropped := 0
		for i := int64(0); i < f.count(); i++ {
			got := h.Pieces[i*32 : min((i+1)*32, int64(len(h.Pieces)))]
			if !bytes.Equal(got, f.pieceHash(i)) {
				f.mark(i, false)
				dropped++
			}
		}
		if dropped == 0 {
			// Every piece matches its hash, yet the file doesn't: the piece
			// hashes describe some other file, and fetching again won't help.
			return errWrongPieces
		}
		bad = true
		s.saveFile(ctx, j, f)
	}
	if bad {
		r.update(func(p *Progress) { p.Have, p.Size = j.haveBytes(), j.Size })
		return errBadPieces
	}
	return nil
}

// progressPacer reports how far the file check has got.
type progressPacer struct {
	r    *run
	done *int64
}

func (p *progressPacer) Wait(ctx context.Context, n int) error {
	*p.done += int64(n)
	have := *p.done
	p.r.update(func(pr *Progress) { pr.Have = have })
	return ctx.Err()
}

// markVerified renames a checked file to its own name.
func (s *Service) markVerified(ctx context.Context, j *job, f *file) error {
	from := j.path(f)
	f.Verified = true
	to := j.path(f)
	if err := os.Rename(from, to); err != nil {
		f.Verified = false
		return err
	}
	s.saveFile(ctx, j, f)
	if _, err := s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE download_files SET bt_root=?
		WHERE download_id=? AND ord=?`, f.BTRoot, j.ID, f.Ord); err != nil {
		s.log.Warn("Failed to save a file's BitTorrent root", "download", j.ID, "error", err)
	}
	return nil
}

// alreadyImported finishes a Download that was imported before the daemon
// stopped, and before it could say so.
func (s *Service) alreadyImported(ctx context.Context, j *job) (outcome, bool) {
	if j.target == "" {
		return outcome{}, false
	}
	if _, err := os.Stat(filepath.Join(j.target, manifestName)); err != nil {
		return outcome{}, false
	}
	if j.staging != "" {
		if _, err := os.Stat(j.staging); err == nil {
			return outcome{}, false // not all of it was copied
		}
	}
	return outcome{status: StatusDone, dir: j.target}, true
}
