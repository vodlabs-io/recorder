package sharing

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vodlabs-io/recorder/internal/cloud"
	"github.com/vodlabs-io/recorder/internal/vodindex"
)

// Cloud is what Sharing needs of the cloud client: signed requests, and the
// cloud connection upload jobs arrive on (upload.go).
type Cloud interface {
	DoSigned(ctx context.Context, method, endpoint, contentType string, body []byte, out any) error
	Serve(subject string, handle func(cloud.Inbound), ready func(conn uint64)) (stop func())
	Publish(subject string, data []byte) error
	ClientID() string
}

// Account says whether this Recorder is linked to an account.
type Account interface {
	Linked() bool
}

// VODSource lists the VOD Archive.
type VODSource interface {
	List(ctx context.Context) vodindex.Result
}

// Options configure a Service.
type Options struct {
	// Dir holds sharing.json, share-index.json and the piece hashes.
	Dir string
	// HasLogin says whether a PlatformLogin is configured for a Platform.
	HasLogin func(platform string) bool
	Logger   *slog.Logger
}

const (
	// passEvery is how often the Recorder looks for VODs to share or stop
	// sharing; Poke runs a pass sooner.
	passEvery = 5 * time.Minute
	// hashBudget bounds the hashing one pass does before it syncs what it has.
	hashBudget = 10 * time.Minute
	// fullEvery: a full sync now and then catches anything the two sides
	// disagree on that the digest missed.
	fullEvery = 7 * 24 * time.Hour
	// confirmEvery: the backend withdraws a Recorder's VODs once it hasn't
	// confirmed its index for 30 days.
	confirmEvery = 24 * time.Hour
	// callsPerHour keeps under the backend's hourly limit for share calls.
	callsPerHour = 500
	// rulesEvery is how long the backend's rules are kept.
	rulesEvery = time.Hour
)

// Service shares this Recorder's eligible VODs.
type Service struct {
	cloud   Cloud
	account Account
	vods    VODSource
	opts    Options
	log     *slog.Logger
	now     func() time.Time

	runMu sync.Mutex // one pass at a time

	mu       sync.Mutex
	settings Settings
	st       *state
	rules    *Rules
	rulesAt  time.Time
	blocked  string // the backend's refusal: not_linked, not_enabled, sharing_suspended
	lastErr  string
	lastPass time.Time
	report   []VODShare // what the last pass found, for Status
	hashing  hashProgress
	calls    []time.Time // share calls in the last hour
	backoff  time.Time   // no calls before this, after a 429
	poke     chan struct{}

	// Uploads to the share cache (upload.go).
	up         uploads
	upLimit    *Limiter
	burstLimit *Limiter
	prio       prioGate
	upSlots    chan struct{} // a value per piece going up
	transfer   *http.Client
	uploadPoke chan struct{}

	unreachable []string           // Storage folders the last disk sample couldn't reach
	lostFolder  bool               // a folder went out of reach during this pass
	stopHashing context.CancelFunc // ends this pass's hashing early
}

// New loads Sharing's settings and index from opts.Dir.
func New(c Cloud, account Account, vods VODSource, opts Options) (*Service, error) {
	settings, err := loadSettings(filepath.Join(opts.Dir, "sharing.json"))
	if err != nil {
		return nil, err
	}
	st, err := loadState(filepath.Join(opts.Dir, "share-index.json"))
	if err != nil {
		return nil, err
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{cloud: c, account: account, vods: vods, opts: opts, log: log, now: time.Now,
		settings: settings, st: st, poke: make(chan struct{}, 1),
		upLimit: NewLimiter(settings.uploadRate()), burstLimit: NewLimiter(BurstUploadRate), upSlots: make(chan struct{}, uploadSlots), transfer: TransferClient(),
		uploadPoke: make(chan struct{}, 1)}, nil
}

// Run passes every few minutes, and on Poke, until ctx ends. Uploads to the
// share cache run beside the passes.
func (s *Service) Run(ctx context.Context) {
	go s.runUploads(ctx)
	t := time.NewTimer(30 * time.Second) // let the archive's first scan finish
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.poke:
		}
		if err := s.Pass(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("Sharing pass failed", "error", err)
		}
		// What the backend holds may have changed.
		s.pokeUploads()
		t.Reset(passEvery)
	}
}

// Poke asks for a pass soon: Sharing was switched, the link changed, or a VOD
// became Ready.
func (s *Service) Poke() {
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

// SetUnreachable says which Storage folders can't be reached now. Their VODs
// stop being shared: a folder newly out of reach ends the hashing under way,
// and the next pass, which runs at once, withdraws its VODs first.
func (s *Service) SetUnreachable(folders []string) {
	clean := diskFolders(folders)
	s.mu.Lock()
	lost := false
	for _, f := range clean {
		if !slices.Contains(s.unreachable, f) {
			lost = true
		}
	}
	changed := !slices.Equal(clean, s.unreachable)
	s.unreachable = clean
	if lost {
		s.lostFolder = true
		if s.stopHashing != nil {
			s.stopHashing()
		}
	}
	s.mu.Unlock()
	if changed {
		s.Poke()
	}
}

func diskFolders(folders []string) []string {
	out := make([]string, 0, len(folders))
	for _, f := range folders {
		out = append(out, filepath.Clean(f))
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// Settings returns the user's choices.
func (s *Service) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

// SetEnabled flips the switch.
func (s *Service) SetEnabled(on bool) error {
	return s.updateSettings(func(st *Settings) error { st.Enabled = on; return nil })
}

// SetHashRate sets how fast files are read for hashing; 0 is the default.
func (s *Service) SetHashRate(bytesPerSecond int64) error {
	if bytesPerSecond < 0 {
		return errors.New("the rate can't be negative")
	}
	return s.updateSettings(func(st *Settings) error { st.HashRate = bytesPerSecond; return nil })
}

// Exclude keeps what the exclusions match out of Sharing, in one change. One
// that is there already stays as it is.
func (s *Service) Exclude(es ...Exclusion) error {
	es, err := normalizeAll(es)
	if err != nil {
		return err
	}
	return s.updateSettings(func(st *Settings) error {
		have := make(map[Exclusion]bool, len(st.Exclusions)+len(es))
		for _, e := range st.Exclusions {
			have[e] = true
		}
		for _, e := range es {
			if !have[e] {
				have[e] = true
				st.Exclusions = append(st.Exclusions, e)
			}
		}
		return nil
	})
}

// Include removes those exclusions, and only those. It fails when none of
// them is there.
func (s *Service) Include(es ...Exclusion) error {
	es, err := normalizeAll(es)
	if err != nil {
		return err
	}
	drop := make(map[Exclusion]bool, len(es))
	for _, e := range es {
		drop[e] = true
	}
	return s.updateSettings(func(st *Settings) error {
		kept := slices.DeleteFunc(st.Exclusions, func(e Exclusion) bool { return drop[e] })
		if len(kept) == len(st.Exclusions) {
			return errors.New("no such exclusion")
		}
		st.Exclusions = kept
		return nil
	})
}

func normalizeAll(es []Exclusion) ([]Exclusion, error) {
	if len(es) == 0 {
		return nil, errors.New("no exclusion given")
	}
	out := make([]Exclusion, len(es))
	for i, e := range es {
		n, err := e.Normalize()
		if err != nil {
			return nil, err
		}
		out[i] = n
	}
	return out, nil
}

func (s *Service) updateSettings(change func(*Settings) error) error {
	s.mu.Lock()
	next := s.settings
	next.Exclusions = append([]Exclusion(nil), s.settings.Exclusions...)
	if err := change(&next); err != nil {
		s.mu.Unlock()
		return err
	}
	if err := writeJSONFile(filepath.Join(s.opts.Dir, "sharing.json"), next); err != nil {
		s.mu.Unlock()
		return err
	}
	s.settings = next
	s.mu.Unlock()
	s.Poke()
	return nil
}

// Pass does one round: withdraw everything if Sharing was turned off,
// otherwise hash what is eligible, sync the index and upload what the backend
// asks for.
func (s *Service) Pass(ctx context.Context) error {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	defer func() {
		s.mu.Lock()
		s.lastPass = s.now()
		s.mu.Unlock()
	}()

	settings := s.Settings()
	linked := s.account != nil && s.account.Linked()
	if !linked {
		// Unlinking withdrew everything on the backend's side already.
		return s.forget()
	}
	if !settings.Enabled {
		return s.turnOff(ctx)
	}
	rules, err := s.loadRules(ctx)
	if err != nil {
		return s.noteErr(err)
	}
	res := s.vods.List(ctx)
	if res.Scanning && len(res.Sessions) == 0 {
		return nil // the archive's first scan hasn't finished
	}
	s.mu.Lock()
	offline := append(append([]string(nil), res.UnavailableRoots...), s.unreachable...)
	s.lostFolder = false
	s.mu.Unlock()

	// VODs in a folder out of reach are withdrawn before anything else: they
	// can't be watched, and hashing may take minutes.
	if err := s.withdrawOffline(ctx, offline, rules); err != nil {
		return s.noteErr(err)
	}

	var cands []candidate
	var report []VODShare
	for _, v := range res.Sessions {
		if onOffline(v.Dir, offline) {
			continue
		}
		c, reason := evaluate(v, settings, rules, s.opts.HasLogin)
		if reason != "" {
			if reason != ReasonNotReady {
				report = append(report, shareOf(v, "", StateNotShared, reason))
			}
			continue
		}
		cands = append(cands, c)
	}
	sort.SliceStable(cands, func(i, j int) bool { return vodTime(cands[i].vod).After(vodTime(cands[j].vod)) })

	hashCtx, stop := context.WithCancel(ctx)
	s.mu.Lock()
	s.stopHashing = stop
	if s.lostFolder {
		stop()
	}
	s.mu.Unlock()
	ready := s.hashAll(hashCtx, cands, settings)
	s.mu.Lock()
	s.stopHashing = nil
	lost := s.lostFolder
	s.mu.Unlock()
	stop()
	if lost {
		return nil // the pass SetUnreachable asked for withdraws that folder's VODs
	}
	entries := map[string]candidate{}
	copies := map[string]bool{}
	for _, c := range ready {
		if _, dup := entries[c.entry.ID]; dup {
			// The same files in two folders are one Shared VOD; the newest
			// folder is the one reported.
			copies[c.vod.Dir] = true
			report = append(report, shareOf(c.vod, c.entry.ID, StateNotShared, ReasonCopy))
			continue
		}
		entries[c.entry.ID] = c
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err = s.sync(ctx, entries, rules)
	s.mu.Lock()
	hashed := map[string]bool{}
	for _, c := range entries {
		hashed[c.vod.Dir] = true
		r := s.st.Reported[c.entry.ID]
		state := StateSharing
		if r.Status != "" {
			state = r.Status
		}
		report = append(report, shareOf(c.vod, c.entry.ID, state, r.Reason))
	}
	for _, c := range cands {
		if !hashed[c.vod.Dir] && !copies[c.vod.Dir] {
			report = append(report, shareOf(c.vod, "", StatePreparing, ""))
		}
	}
	s.report = report
	s.mu.Unlock()
	if err != nil {
		return s.noteErr(err)
	}
	s.noteErr(nil)
	return s.uploads(ctx, entries, rules)
}

// hashAll hashes the candidates' files, newest VOD first, within the pass's
// budget, and returns those whose files are all hashed, with ids.
func (s *Service) hashAll(ctx context.Context, cands []candidate, settings Settings) []candidate {
	deadline := s.now().Add(hashBudget)
	pacer := &RatePacer{BytesPerSecond: settings.hashRate()}
	var ready []candidate
	var todo hashProgress
	for _, c := range cands {
		for _, p := range c.paths {
			if _, ok := s.cachedFile(p); !ok {
				if info, err := os.Stat(p); err == nil {
					todo.Files++
					todo.Bytes += info.Size()
				}
			}
		}
	}
	s.setHashing(todo)
	for _, c := range cands {
		complete := true
		refs := make([]FileRef, 0, len(c.paths))
		for i, p := range c.paths {
			fe, ok := s.cachedFile(p)
			if !ok {
				if ctx.Err() != nil || s.now().After(deadline) {
					complete = false
					break
				}
				h, err := HashFile(ctx, p, pacer)
				if err != nil {
					if ctx.Err() == nil {
						s.log.Warn("Could not hash a VOD file for sharing", "file", filepath.Base(p), "error", err)
					}
					complete = false
					break
				}
				if fe, err = s.storeHash(p, h); err != nil {
					s.log.Warn("Could not keep a VOD file's piece hashes", "error", err)
					complete = false
					break
				}
				s.hashed(h.Size)
			}
			c.entry.Files[i].SHA256 = fe.SHA256
			c.entry.Files[i].Size = fe.Size
			refs = append(refs, FileRef{Role: RoleVideo, Size: fe.Size, SHA256: fe.SHA256})
		}
		if !complete {
			continue
		}
		id, err := ContentID(refs)
		if err != nil {
			continue
		}
		c.entry.ID = id
		ready = append(ready, c)
	}
	return ready
}

// cachedFile is a file's hash when the file hasn't changed since and its
// piece hashes are still on disk.
func (s *Service) cachedFile(path string) (fileEntry, bool) {
	s.mu.Lock()
	fe, ok := s.st.Files[path]
	s.mu.Unlock()
	if !ok {
		return fileEntry{}, false
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() != fe.Size || !info.ModTime().Equal(fe.ModTime) {
		return fileEntry{}, false
	}
	if _, err := os.Stat(piecesPath(s.opts.Dir, fe.SHA256)); err != nil {
		return fileEntry{}, false
	}
	return fe, true
}

// Seed keeps the hashes of a file whose bytes were checked against them, as a
// finished Download's are, so Sharing doesn't read the file again.
func (s *Service) Seed(path string, h FileHash) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Size() != h.Size || h.PieceSize != PieceSize(h.Size) || !ValidHash(h.SHA256) ||
		int64(len(h.Pieces)) != PieceCount(h.Size, h.PieceSize)*sha256.Size || !ValidHash(h.BTRoot) {
		return fmt.Errorf("%w: hashes that don't fit %s", ErrInvalid, filepath.Base(path))
	}
	if _, err := s.storeHash(path, h); err != nil {
		return err
	}
	s.Poke()
	return nil
}

func (s *Service) storeHash(path string, h FileHash) (fileEntry, error) {
	info, err := os.Stat(path)
	if err != nil {
		return fileEntry{}, err
	}
	pp := piecesPath(s.opts.Dir, h.SHA256)
	if err := os.MkdirAll(filepath.Dir(pp), 0o700); err != nil {
		return fileEntry{}, err
	}
	if err := os.WriteFile(pp, h.Pieces, 0o600); err != nil {
		return fileEntry{}, err
	}
	fe := fileEntry{Size: h.Size, ModTime: info.ModTime(), SHA256: h.SHA256, PieceSize: h.PieceSize, BTRoot: h.BTRoot}
	s.mu.Lock()
	s.st.Files[path] = fe
	err = s.saveLocked()
	s.mu.Unlock()
	return fe, err
}

// sync brings the backend's copy of the index in line with entries: a full
// sync when one is due, otherwise what changed, then the digest.
func (s *Service) sync(ctx context.Context, entries map[string]candidate, rules Rules) error {
	s.mu.Lock()
	full := s.st.Generation == 0 || s.st.NeedFull || s.now().Sub(s.st.FullAt) > fullEvery
	s.mu.Unlock()
	if !full {
		return s.incrementalSync(ctx, entries, rules)
	}
	err := s.fullSync(ctx, entries, rules)
	if s.behind(err) {
		// The backend still holds VODs from an earlier copy of this index, of
		// the same generation or a later one: a full sync past it drops them.
		err = s.fullSync(ctx, entries, rules)
	}
	s.mu.Lock()
	need := s.st.NeedFull
	s.mu.Unlock()
	if err == nil && need {
		s.log.Warn("The backend disagrees with this Recorder's share index after a full sync")
	}
	return err
}

// behind says whether a full sync ended with the backend holding more than
// this Recorder reported, or ahead of its generation.
func (s *Service) behind(err error) bool {
	var apiErr *cloud.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status == http.StatusConflict && apiErr.Code == "stale_generation"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return err == nil && s.st.NeedFull
}

// withdrawOffline withdraws the shared VODs in folders that can't be reached
// now. They are shared again once their folder is back.
func (s *Service) withdrawOffline(ctx context.Context, offline []string, rules Rules) error {
	if len(offline) == 0 {
		return nil
	}
	s.mu.Lock()
	gen := s.st.Generation
	var gone []string
	for id, r := range s.st.Reported {
		if r.Dir != "" && onOffline(r.Dir, offline) {
			gone = append(gone, id)
		}
	}
	s.mu.Unlock()
	if gen == 0 || len(gone) == 0 {
		return nil
	}
	sort.Strings(gone)
	for _, batch := range batches(gone, rules.maxRemoves()) {
		if _, err := s.call(ctx, syncRequest{Sharing: true, Generation: gen, Remove: batch}); err != nil {
			return err
		}
		s.mu.Lock()
		for _, id := range batch {
			delete(s.st.Reported, id)
		}
		_ = s.saveLocked()
		s.mu.Unlock()
	}
	s.log.Info("Stopped sharing VODs in a folder that can't be reached", "vods", len(gone))
	return nil
}

// onOffline says whether dir is in one of the offline folders.
func onOffline(dir string, offline []string) bool {
	for _, root := range offline {
		root = filepath.Clean(root)
		if dir == root || strings.HasPrefix(dir, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func batches[T any](items []T, n int) [][]T {
	if n < 1 {
		n = 1
	}
	var out [][]T
	for len(items) > n {
		out = append(out, items[:n])
		items = items[n:]
	}
	return append(out, items)
}

func (s *Service) fullSync(ctx context.Context, entries map[string]candidate, rules Rules) error {
	s.mu.Lock()
	gen := s.st.Generation + 1
	s.mu.Unlock()

	var upserts []shareVOD
	for _, id := range sortedKeys(entries) {
		upserts = append(upserts, entries[id].entry)
	}
	next := map[string]reported{}
	for _, batch := range batches(upserts, rules.maxUpserts()) {
		if len(batch) == 0 {
			continue
		}
		resp, err := s.call(ctx, syncRequest{Sharing: true, Generation: gen, Upsert: batch})
		if err != nil {
			return err
		}
		s.record(next, batch, resp, entries)
	}
	resp, err := s.call(ctx, syncRequest{Sharing: true, Generation: gen, Complete: true, Digest: Digest(heldOf(next))})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.st.Generation, s.st.Reported, s.st.Active = gen, next, true
	s.st.FullAt = s.now()
	s.st.NeedFull = resp.NeedFull
	if resp.InSync {
		s.st.ConfirmedAt = s.now()
	}
	err = s.saveLocked()
	s.mu.Unlock()
	return err
}

func (s *Service) incrementalSync(ctx context.Context, entries map[string]candidate, rules Rules) error {
	s.mu.Lock()
	gen := s.st.Generation
	var upserts []shareVOD
	for _, id := range sortedKeys(entries) {
		c := entries[id]
		if r, ok := s.st.Reported[id]; ok && r.Fingerprint == c.entry.fingerprint() && r.Dir == c.vod.Dir {
			continue
		}
		upserts = append(upserts, c.entry)
	}
	var removes []string
	for id := range s.st.Reported {
		if _, ok := entries[id]; ok {
			continue
		}
		removes = append(removes, id)
	}
	sort.Strings(removes)
	next := make(map[string]reported, len(s.st.Reported))
	for id, r := range s.st.Reported {
		next[id] = r
	}
	confirmDue := s.now().Sub(s.st.ConfirmedAt) > confirmEvery
	s.mu.Unlock()

	if len(upserts) == 0 && len(removes) == 0 && !confirmDue {
		return nil
	}
	for _, batch := range batches(removes, rules.maxRemoves()) {
		if len(batch) == 0 {
			continue
		}
		if _, err := s.call(ctx, syncRequest{Sharing: true, Generation: gen, Remove: batch}); err != nil {
			return err
		}
		s.mu.Lock()
		for _, id := range batch {
			delete(next, id)
			delete(s.st.Reported, id)
		}
		_ = s.saveLocked()
		s.mu.Unlock()
	}
	for _, batch := range batches(upserts, rules.maxUpserts()) {
		if len(batch) == 0 {
			continue
		}
		resp, err := s.call(ctx, syncRequest{Sharing: true, Generation: gen, Upsert: batch})
		if err != nil {
			return err
		}
		s.record(next, batch, resp, entries)
		s.mu.Lock()
		for _, v := range batch {
			if r, ok := next[v.ID]; ok {
				s.st.Reported[v.ID] = r
			}
		}
		_ = s.saveLocked()
		s.mu.Unlock()
	}
	resp, err := s.call(ctx, syncRequest{Sharing: true, Generation: gen, Digest: Digest(heldOf(next))})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.st.Reported, s.st.Active = next, true
	if resp.InSync {
		s.st.ConfirmedAt = s.now()
	}
	if resp.NeedFull {
		s.st.NeedFull = true
		s.log.Info("The backend asked for a full share index sync")
	}
	err = s.saveLocked()
	s.mu.Unlock()
	return err
}

// record notes what the backend said about a batch.
func (s *Service) record(next map[string]reported, batch []shareVOD, resp syncResponse, entries map[string]candidate) {
	byID := map[string]syncOutcome{}
	for _, o := range resp.Results {
		byID[o.ID] = o
	}
	s.mu.Lock()
	prev := s.st.Reported
	s.mu.Unlock()
	for _, v := range batch {
		o, ok := byID[v.ID]
		if !ok {
			continue
		}
		r := reported{Platform: v.Platform, Username: v.Username, Fingerprint: v.fingerprint(),
			Status: o.Status, Reason: o.Reason, Need: o.Need}
		for _, f := range v.Files {
			r.Size += f.Size
		}
		if c, ok := entries[v.ID]; ok {
			r.Dir, r.SessionID = c.vod.Dir, c.vod.SessionID
		} else if p, ok := prev[v.ID]; ok {
			r.Dir, r.SessionID = p.Dir, p.SessionID
		}
		next[v.ID] = r
	}
}

func heldOf(m map[string]reported) []string {
	var ids []string
	for id, r := range m {
		if r.held() {
			ids = append(ids, id)
		}
	}
	return ids
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// turnOff withdraws everything this Recorder shares, once.
func (s *Service) turnOff(ctx context.Context) error {
	s.mu.Lock()
	active := s.st.Active
	s.mu.Unlock()
	if !active {
		return nil
	}
	resp, err := s.call(ctx, syncRequest{Sharing: false})
	if err != nil {
		return s.noteErr(err)
	}
	s.log.Info("Sharing turned off; the backend withdrew this Recorder's VODs", "withdrawn", resp.Withdrawn)
	return s.forget()
}

// forget drops what the backend was told, when it no longer holds anything
// of ours.
func (s *Service) forget() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.report = nil
	if !s.st.Active && len(s.st.Reported) == 0 {
		return nil
	}
	s.st.Active = false
	s.st.Reported = map[string]reported{}
	s.st.NeedFull = true
	return s.saveLocked()
}

// call sends one sync call, within the hourly budget.
func (s *Service) call(ctx context.Context, req syncRequest) (syncResponse, error) {
	var resp syncResponse
	body, err := json.Marshal(req)
	if err != nil {
		return resp, err
	}
	if err := s.spend(ctx); err != nil {
		return resp, err
	}
	err = s.cloud.DoSigned(ctx, http.MethodPost, endpointSync, "application/json", body, &resp)
	var apiErr *cloud.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict && apiErr.Code == "stale_generation" {
		var cur struct {
			Generation int64 `json:"generation"`
		}
		_ = json.Unmarshal(apiErr.Body, &cur)
		s.mu.Lock()
		if cur.Generation > s.st.Generation {
			s.st.Generation = cur.Generation
		}
		s.st.NeedFull = true
		_ = s.saveLocked()
		s.mu.Unlock()
	}
	return resp, s.classify(err)
}

// errRateLimited: the hourly budget is spent, or the backend said to slow
// down; the pass stops and the next one carries on.
var errRateLimited = errors.New("sharing: too many calls for now")

// callGap spaces share calls out, so a burst (the manifests of a VOD of many
// files) stays under the backend's per-second limit.
var callGap = 200 * time.Millisecond

// spend takes a call from the hourly budget, and waits for its turn.
func (s *Service) spend(ctx context.Context) error {
	s.mu.Lock()
	now := s.now()
	if now.Before(s.backoff) {
		s.mu.Unlock()
		return errRateLimited
	}
	cut := 0
	for cut < len(s.calls) && now.Sub(s.calls[cut]) > time.Hour {
		cut++
	}
	s.calls = s.calls[cut:]
	if len(s.calls) >= callsPerHour {
		s.mu.Unlock()
		return errRateLimited
	}
	at := now
	if n := len(s.calls); n > 0 && s.calls[n-1].Add(callGap).After(at) {
		at = s.calls[n-1].Add(callGap)
	}
	s.calls = append(s.calls, at)
	s.mu.Unlock()
	if wait := at.Sub(now); wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

// classify notes the backend's refusals that stop Sharing until something
// changes (sign-in, the alpha, strikes), and a request to slow down.
func (s *Service) classify(err error) error {
	var apiErr *cloud.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch {
	case apiErr.Status == http.StatusTooManyRequests:
		s.mu.Lock()
		s.backoff = s.now().Add(15 * time.Minute)
		s.mu.Unlock()
		return errRateLimited
	case apiErr.Status == http.StatusForbidden &&
		(apiErr.Code == BlockedNotLinked || apiErr.Code == BlockedNotEnabled || apiErr.Code == BlockedSuspended):
		s.mu.Lock()
		s.blocked = apiErr.Code
		s.mu.Unlock()
	}
	return err
}

// The backend's reasons for not taking shares from this Recorder at all.
const (
	BlockedNotLinked  = "not_linked"
	BlockedNotEnabled = "not_enabled"       // Sharing is in a private alpha
	BlockedSuspended  = "sharing_suspended" // too many strikes
)

func (s *Service) loadRules(ctx context.Context) (Rules, error) {
	s.mu.Lock()
	if s.rules != nil && s.now().Sub(s.rulesAt) < rulesEvery {
		r := *s.rules
		s.mu.Unlock()
		return r, nil
	}
	s.mu.Unlock()
	if err := s.spend(ctx); err != nil {
		return Rules{}, err
	}
	var r Rules
	if err := s.classify(s.cloud.DoSigned(ctx, http.MethodGet, endpointRules, "", nil, &r)); err != nil {
		return Rules{}, err
	}
	s.mu.Lock()
	s.rules, s.rulesAt, s.blocked = &r, s.now(), ""
	s.mu.Unlock()
	return r, nil
}

func (r Rules) maxUpserts() int {
	if r.MaxUpserts > 0 {
		return r.MaxUpserts
	}
	return 200
}

func (r Rules) maxRemoves() int {
	if r.MaxRemoves > 0 {
		return r.MaxRemoves
	}
	return 1000
}

// uploads sends what the backend asked for: each file's piece hashes, and the
// poster and storyboard of each VOD, re-encoded on the backend's side.
func (s *Service) uploads(ctx context.Context, entries map[string]candidate, rules Rules) error {
	s.mu.Lock()
	type job struct {
		id   string
		need []string
	}
	var jobs []job
	for _, id := range sortedKeys(s.st.Reported) {
		if r := s.st.Reported[id]; r.held() && len(r.Need) > 0 {
			if _, ok := entries[id]; ok {
				jobs = append(jobs, job{id, append([]string(nil), r.Need...)})
			}
		}
	}
	s.mu.Unlock()
	for _, j := range jobs {
		c := entries[j.id]
		var left []string
		for _, need := range j.need {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			err := s.upload(ctx, c, need, rules)
			switch {
			case errors.Is(err, errRateLimited):
				return nil
			case errors.Is(err, errNoPreview):
				// Nothing to send; the backend shows the VOD without it.
			case err != nil:
				s.log.Warn("Sharing upload failed", "need", strings.SplitN(need, ":", 2)[0], "error", err)
				left = append(left, need)
			}
		}
		s.mu.Lock()
		if r, ok := s.st.Reported[j.id]; ok {
			r.Need = left
			s.st.Reported[j.id] = r
			_ = s.saveLocked()
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *Service) upload(ctx context.Context, c candidate, need string, rules Rules) error {
	first := c.vod.Files[0].Name
	switch {
	case strings.HasPrefix(need, needManifestPrefix):
		sha := strings.TrimPrefix(need, needManifestPrefix)
		if !ValidHash(sha) {
			return nil
		}
		var fe fileEntry
		found := false
		for _, p := range c.paths {
			if e, ok := s.cachedFile(p); ok && e.SHA256 == sha {
				fe, found = e, true
				break
			}
		}
		if !found {
			return errNoPreview // not one of this VOD's files any more
		}
		pieces, err := os.ReadFile(piecesPath(s.opts.Dir, sha))
		if err != nil {
			return err
		}
		body, _ := json.Marshal(manifestBody{Size: fe.Size, PieceSize: fe.PieceSize,
			Pieces: base64.StdEncoding.EncodeToString(pieces), BTRoot: fe.BTRoot})
		if err := s.spend(ctx); err != nil {
			return err
		}
		return s.classify(s.cloud.DoSigned(ctx, http.MethodPut, endpointManifests+sha, "application/json", body, nil))
	case need == needPoster:
		p, err := posterPath(c.vod.Dir, first)
		if err != nil {
			return err
		}
		return s.putImage(ctx, c.entry.ID, needPoster, p, nil, rules)
	case need == needStoryboard:
		l, err := storyboard(c.vod.Dir, first)
		if err != nil {
			return err
		}
		q := url.Values{}
		q.Set("cols", strconv.Itoa(l.Cols))
		q.Set("rows", strconv.Itoa(l.Rows))
		q.Set("tile_w", strconv.Itoa(l.TileW))
		q.Set("tile_h", strconv.Itoa(l.TileH))
		times := make([]string, len(l.Times))
		for i, t := range l.Times {
			times[i] = strconv.FormatFloat(t, 'f', 2, 64)
		}
		q.Set("times", strings.Join(times, ","))
		return s.putImage(ctx, c.entry.ID, needStoryboard, l.Path, q, rules)
	}
	return nil
}

func (s *Service) putImage(ctx context.Context, id, kind, path string, q url.Values, rules Rules) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return errNoPreview
	}
	limit := rules.MaxImageBytes
	if limit <= 0 {
		limit = 2 << 20
	}
	if int64(len(data)) > limit {
		return errNoPreview
	}
	endpoint := endpointVODs + id + "/media/" + kind
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	if err := s.spend(ctx); err != nil {
		return err
	}
	return s.classify(s.cloud.DoSigned(ctx, http.MethodPut, endpoint, "image/jpeg", data, nil))
}

func (s *Service) noteErr(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.lastErr = ""
		return nil
	}
	if errors.Is(err, errRateLimited) {
		return nil // the next pass carries on
	}
	s.lastErr = err.Error()
	return err
}

// saveLocked writes the index; s.mu is held.
func (s *Service) saveLocked() error {
	if err := writeJSONFile(filepath.Join(s.opts.Dir, "share-index.json"), s.st); err != nil {
		return fmt.Errorf("save the share index: %w", err)
	}
	return nil
}
