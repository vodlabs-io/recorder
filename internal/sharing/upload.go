package sharing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/vodlabs-io/recorder/internal/cloud"
)

// Uploads to the share cache. Nobody downloads from a Recorder directly: when
// someone downloads a Shared VOD this Recorder holds, the backend sends it
// upload jobs over the cloud connection it already has, one piece each. The
// Recorder reads the piece, checks it against its hash, and puts it in the
// share cache, which answers with a receipt the Recorder sends back the same
// way. Nothing is asked for on a timer: while Sharing has something to share,
// the Recorder keeps the connection open and says it is there, and the jobs
// come to it.
//
// The exchange, all JSON:
//   - The service sends {"jobs":[...],"uploaded_today":n} on share.work, with
//     a reply subject.
//   - The Recorder answers at once on that subject with the jobs it took
//     ("accepted") and those it didn't ("refused", with a reason), then once
//     per job, as each ends, with a receipt ("done") or a reason ("failed").
//   - Once it is subscribed on a connection, the Recorder says so on
//     _INBOX.share.<client id>.ready with that connection's ID; when it stops
//     serving, on _INBOX.share.<client id>.gone.

const (
	// workSubject is where the service sends upload jobs.
	workSubject = "share.work"
	// uploadSlots is how many pieces go up at once: the service sends two,
	// and two more of a higher priority when a viewer seeks (prio.go).
	uploadSlots = 4
	// maxAccepted is how many jobs may wait for a slot or run at once; more
	// are refused as busy.
	maxAccepted = 8
	// maxJobs is the most jobs one message is read for.
	maxJobs = 16
	// maxPending is how many answers wait for the connection to come back.
	maxPending = 64
)

// shareInbox starts the subjects this Recorder tells the service things on.
func shareInbox(clientID string) string { return "_INBOX.share." + clientID + "." }

// DefaultUploadRate keeps uploads to 10 Mbit/s, so serving a download never
// crowds out live recordings on a home connection.
const DefaultUploadRate int64 = 10_000_000 / 8

// BurstUploadRate is how fast a burst piece goes up on the default upload
// speed. The service bursts only a viewer's first few seeks, and caps how
// much it asks each Recorder to burst a minute.
const BurstUploadRate = 4 * DefaultUploadRate

// Why an upload job failed, as the backend reads it.
const (
	// failHash: the piece didn't match its hash (the file changed or rotted),
	// or the cache refused it for that.
	failHash = "hash_mismatch"
	// failMissing: this Recorder no longer has the file.
	failMissing = "missing"
	// failRead: the file couldn't be read now (a disk that went away).
	failRead = "read"
	// failUpload: the cache couldn't be reached, or refused the token.
	failUpload = "upload"
)

// Why a job was refused.
const (
	// refuseOff: Sharing is off, or has nothing to share.
	refuseOff = "off"
	// refuseBusy: too many jobs waiting already.
	refuseBusy = "busy"
)

type workDone struct {
	Job     string `json:"job"`
	Receipt string `json:"receipt"`
}

type workFailed struct {
	Job    string `json:"job"`
	Reason string `json:"reason"`
}

type uploadJob struct {
	ID        string    `json:"id"`
	File      string    `json:"file"`
	Index     int64     `json:"index"`
	Offset    int64     `json:"offset"`
	Length    int64     `json:"length"`
	SHA256    string    `json:"sha256"`
	URL       string    `json:"url"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	// Prio: higher goes first (prio.go).
	Prio uint64 `json:"prio,omitempty"`
	// Burst: a viewer's early seek waits on this piece. On the default
	// upload speed it goes at BurstUploadRate.
	Burst bool `json:"burst,omitempty"`
}

// workPush is what the service sends on workSubject.
type workPush struct {
	Jobs []uploadJob `json:"jobs"`
	// Cancel are jobs the service gave up on: a newer seek needs the slots.
	Cancel        []string `json:"cancel,omitempty"`
	UploadedToday int64    `json:"uploaded_today"`
}

// workReply is every answer to a workPush: what was taken, then how each
// job ended.
type workReply struct {
	Accepted []string     `json:"accepted,omitempty"`
	Refused  []workFailed `json:"refused,omitempty"`
	Done     []workDone   `json:"done,omitempty"`
	Failed   []workFailed `json:"failed,omitempty"`
}

// presence is what the Recorder says on .ready and .gone.
type presence struct {
	Conn  uint64 `json:"conn"`
	Slots int    `json:"slots,omitempty"`
}

// UploadStatus is the uploads part of Status.
type UploadStatus struct {
	// Cache is "on" once the backend has sent this Recorder a job.
	Cache string `json:"cache,omitempty"`
	// Active is how many pieces are going up now.
	Active int `json:"active"`
	// UploadedToday is what this Recorder sent today (UTC), in bytes: the
	// backend's count at its last push, plus the pieces sent since.
	UploadedToday int64 `json:"uploaded_today"`
	// Pieces and Bytes count uploads since the Recorder started.
	Pieces    int64     `json:"pieces"`
	Bytes     int64     `json:"bytes"`
	LastAt    time.Time `json:"last_at,omitzero"`
	LastError string    `json:"last_error,omitempty"`
	// Rate is the upload limit, in bytes a second.
	Rate int64 `json:"rate"`
}

// uploads is the uploader's state, under Service.mu.
type uploads struct {
	status UploadStatus
	// accepted counts jobs taken and not ended: running or waiting for a
	// slot.
	accepted int
	// pieces are the pieces being uploaded, by "file/index", with the other
	// jobs the service sent for the same piece meanwhile.
	pieces map[string]*pieceUpload
	// pending are answers that couldn't be sent: they go once the
	// connection is back.
	pending []outbound
	// conn is the connection last announced on.
	conn uint64
	// day is the UTC day status.UploadedToday counts.
	day string
	// cancel ends a job taken and not ended, by ID.
	cancel map[string]context.CancelCauseFunc
}

// errJobCancelled: the service cancelled the job, so nothing is answered.
var errJobCancelled = errors.New("sharing: the service cancelled the job")

type pieceUpload struct {
	others []uploadJob
}

type outbound struct {
	subject string
	data    []byte
}

type uploadResult struct {
	job     uploadJob
	receipt string
	reason  string // empty on success
	err     error
}

func pieceKey(j uploadJob) string { return j.File + "/" + strconv.FormatInt(j.Index, 10) }

// uploadsWanted says whether to take upload jobs: Sharing is on and linked,
// the backend takes this Recorder's shares, and it holds at least one of them.
func (s *Service) uploadsWanted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uploadsWantedLocked()
}

func (s *Service) uploadsWantedLocked() bool {
	if !s.settings.Enabled || s.account == nil || !s.account.Linked() || s.blocked != "" || !s.st.Active {
		return false
	}
	return len(s.st.heldIDs()) > 0
}

// runUploads serves upload jobs while there is something to share, until
// ctx ends. It wakes only when Sharing or the link changed.
func (s *Service) runUploads(ctx context.Context) {
	var stop func()
	leave := func() {
		s.sayGone()
		stop()
		stop = nil
	}
	for {
		wanted := s.uploadsWanted()
		switch {
		case wanted && stop == nil:
			stop = s.cloud.Serve(workSubject, func(in cloud.Inbound) { s.onWork(ctx, in) }, s.announce)
		case !wanted && stop != nil:
			leave()
		}
		select {
		case <-ctx.Done():
			if stop != nil {
				leave()
			}
			return
		case <-s.uploadPoke:
		}
	}
}

// announce tells the service this Recorder takes jobs on connection conn,
// and sends what couldn't be sent while it was away.
func (s *Service) announce(conn uint64) {
	s.mu.Lock()
	s.up.conn = conn
	pending := s.up.pending
	s.up.pending = nil
	s.mu.Unlock()
	if id := s.cloud.ClientID(); id != "" {
		data, _ := json.Marshal(presence{Conn: conn, Slots: uploadSlots})
		if err := s.cloud.Publish(shareInbox(id)+"ready", data); err != nil {
			s.log.Debug("Couldn't say this Recorder takes upload jobs", "error", err)
		}
	}
	for _, o := range pending {
		s.publish(o.subject, o.data)
	}
}

// sayGone tells the service this Recorder takes no more jobs. If it can't,
// the service finds out at the next job.
func (s *Service) sayGone() {
	s.mu.Lock()
	conn := s.up.conn
	s.mu.Unlock()
	if id := s.cloud.ClientID(); id != "" {
		data, _ := json.Marshal(presence{Conn: conn})
		_ = s.cloud.Publish(shareInbox(id)+"gone", data)
	}
}

// publish sends an answer, or keeps it for when the connection is back.
func (s *Service) publish(subject string, data []byte) {
	if err := s.cloud.Publish(subject, data); err != nil {
		s.mu.Lock()
		s.up.pending = append(s.up.pending, outbound{subject, data})
		if len(s.up.pending) > maxPending {
			s.up.pending = s.up.pending[len(s.up.pending)-maxPending:]
		}
		s.mu.Unlock()
	}
}

func (s *Service) reply(subject string, r workReply) {
	data, err := json.Marshal(r)
	if err != nil {
		return
	}
	s.publish(subject, data)
}

// onWork takes the jobs the service sent: it answers with those it took,
// and starts them.
func (s *Service) onWork(ctx context.Context, in cloud.Inbound) {
	var push workPush
	if in.Reply == "" || json.Unmarshal(in.Data, &push) != nil {
		return
	}
	jobs := push.Jobs[:min(len(push.Jobs), maxJobs)]
	var r workReply
	var start []takenJob
	s.mu.Lock()
	for _, id := range push.Cancel[:min(len(push.Cancel), maxJobs)] {
		if cancel := s.up.cancel[id]; cancel != nil {
			cancel(errJobCancelled)
		}
		for _, p := range s.up.pieces {
			p.others = slices.DeleteFunc(p.others, func(o uploadJob) bool { return o.ID == id })
		}
	}
	s.up.status.Cache = "on"
	s.up.status.UploadedToday = push.UploadedToday
	s.up.day = utcDay(s.now())
	on := s.uploadsWantedLocked()
	if s.up.pieces == nil {
		s.up.pieces = map[string]*pieceUpload{}
	}
	for _, j := range jobs {
		key := pieceKey(j)
		switch p := s.up.pieces[key]; {
		case !on:
			r.Refused = append(r.Refused, workFailed{Job: j.ID, Reason: refuseOff})
		case p != nil:
			// Already going up under another job, which the service let go
			// of: one upload answers both.
			p.others = append(p.others, j)
			r.Accepted = append(r.Accepted, j.ID)
		case s.up.accepted >= maxAccepted:
			r.Refused = append(r.Refused, workFailed{Job: j.ID, Reason: refuseBusy})
		default:
			s.up.accepted++
			s.up.pieces[key] = &pieceUpload{}
			r.Accepted = append(r.Accepted, j.ID)
			start = append(start, s.takeLocked(ctx, j))
		}
	}
	s.mu.Unlock()
	s.reply(in.Reply, r)
	for _, t := range start {
		go s.runJob(ctx, in.Reply, t)
	}
}

// takenJob is a job taken, with the context its cancel ends.
type takenJob struct {
	job    uploadJob
	ctx    context.Context
	cancel context.CancelCauseFunc
}

// takeLocked makes j cancellable by ID from the moment it is taken.
func (s *Service) takeLocked(ctx context.Context, j uploadJob) takenJob {
	jctx, cancel := context.WithCancelCause(ctx)
	if s.up.cancel == nil {
		s.up.cancel = map[string]context.CancelCauseFunc{}
	}
	s.up.cancel[j.ID] = cancel
	return takenJob{job: j, ctx: jctx, cancel: cancel}
}

// runJob waits for a slot, uploads the piece and says how it went.
func (s *Service) runJob(parent context.Context, reply string, t takenJob) {
	ctx, j := t.ctx, t.job
	defer t.cancel(nil)
	defer func() {
		s.mu.Lock()
		delete(s.up.cancel, j.ID)
		s.mu.Unlock()
	}()
	if !j.ExpiresAt.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, j.ExpiresAt)
		defer cancel()
	}
	var r uploadResult
	select {
	case s.upSlots <- struct{}{}:
		s.addActive(1)
		r = s.uploadPiece(ctx, j)
		<-s.upSlots
		s.addActive(-1)
	case <-ctx.Done():
		r = uploadResult{job: j, reason: failUpload, err: errors.New("the job ran out before a slot was free")}
	}
	cancelled := errors.Is(context.Cause(ctx), errJobCancelled)
	s.mu.Lock()
	s.up.accepted--
	key := pieceKey(j)
	p := s.up.pieces[key]
	delete(s.up.pieces, key)
	// A job the service sent for the piece meanwhile takes the upload over.
	var next *takenJob
	if cancelled && parent.Err() == nil && p != nil && len(p.others) > 0 {
		t := s.takeLocked(parent, p.others[0])
		next = &t
		s.up.pieces[key] = &pieceUpload{others: p.others[1:]}
		s.up.accepted++
	}
	s.mu.Unlock()
	if next != nil {
		go s.runJob(parent, reply, *next)
		return
	}
	if ctx.Err() != nil && (errors.Is(context.Cause(ctx), context.Canceled) || cancelled) {
		return // shutting down, or cancelled: the service hands the job on
	}
	s.noteUpload(r)
	var out workReply
	if r.reason == "" {
		// The receipt names this job; the service ends the others when it
		// records the piece.
		out.Done = []workDone{{Job: j.ID, Receipt: r.receipt}}
	} else {
		out.Failed = []workFailed{{Job: j.ID, Reason: r.reason}}
		if p != nil {
			for _, o := range p.others {
				out.Failed = append(out.Failed, workFailed{Job: o.ID, Reason: r.reason})
			}
		}
	}
	s.reply(reply, out)
}

// fileBySHA finds a hashed file of this Recorder's that is still as it was.
func (s *Service) fileBySHA(sha string) (string, fileEntry, bool) {
	s.mu.Lock()
	var paths []string
	for p, fe := range s.st.Files {
		if fe.SHA256 == sha {
			paths = append(paths, p)
		}
	}
	s.mu.Unlock()
	for _, p := range paths {
		if fe, ok := s.cachedFile(p); ok {
			return p, fe, true
		}
	}
	return "", fileEntry{}, false
}

// uploadPiece reads one piece, checks it, and puts it in the share cache.
func (s *Service) uploadPiece(ctx context.Context, j uploadJob) uploadResult {
	res := uploadResult{job: j}
	path, fe, ok := s.fileBySHA(j.File)
	if !ok {
		res.reason = failMissing
		return res
	}
	if !ValidHash(j.SHA256) || j.Length <= 0 || j.Length > fe.PieceSize || j.Offset != j.Index*fe.PieceSize ||
		j.Offset+j.Length > fe.Size || CheckCacheURL(j.URL) != nil {
		res.reason, res.err = failUpload, errors.New("the job doesn't fit the file")
		return res
	}
	data, err := readPiece(path, j.Offset, j.Length)
	if err != nil {
		res.reason, res.err = failRead, err
		return res
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != j.SHA256 {
		// The file changed or rotted: hash it again on the next pass.
		s.mu.Lock()
		delete(s.st.Files, path)
		_ = s.saveLocked()
		s.mu.Unlock()
		res.reason, res.err = failHash, errors.New("a piece no longer matches its hash")
		return res
	}
	done := s.prio.start(rank(j.Prio, j.Index))
	defer done()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, j.URL,
		s.prio.reader(ctx, rank(j.Prio, j.Index), s.limitFor(j).Reader(ctx, bytes.NewReader(data))))
	if err != nil {
		res.reason, res.err = failUpload, err
		return res
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("Authorization", "Bearer "+j.Token)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := s.transfer.Do(req)
	if err != nil {
		res.reason, res.err = failUpload, err
		return res
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == http.StatusOK:
		var out struct {
			Receipt string `json:"receipt"`
		}
		if json.Unmarshal(body, &out) != nil || out.Receipt == "" {
			res.reason, res.err = failUpload, errors.New("the share cache sent no receipt")
			return res
		}
		res.receipt = out.Receipt
	case resp.StatusCode == http.StatusUnprocessableEntity:
		res.reason, res.err = failHash, errors.New("the share cache refused a piece as not matching its hash")
	default:
		code := errorCode(body)
		if code == "" {
			code = http.StatusText(resp.StatusCode)
		}
		res.reason, res.err = failUpload, fmt.Errorf("the share cache answered %d (%s)", resp.StatusCode, code)
	}
	return res
}

func readPiece(path string, offset, length int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data := make([]byte, length)
	if _, err := f.ReadAt(data, offset); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Service) noteUpload(r uploadResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.reason == "" {
		s.up.status.Pieces++
		s.up.status.Bytes += r.job.Length
		s.up.status.LastAt = s.now()
		s.up.status.LastError = ""
		s.countTodayLocked(r.job.Length)
		return
	}
	if r.err != nil {
		s.up.status.LastError = r.err.Error()
	}
	if r.reason == failHash {
		s.log.Warn("A shared piece didn't match its hash; the file will be hashed again", "error", r.err)
	}
}

// countTodayLocked adds n bytes to what was sent today, counting from zero
// on a new UTC day. Under s.mu.
func (s *Service) countTodayLocked(n int64) {
	if today := utcDay(s.now()); s.up.day != today {
		s.up.day, s.up.status.UploadedToday = today, 0
	}
	s.up.status.UploadedToday += n
}

// uploadedTodayLocked is what was sent today: nothing yet on a new UTC day.
// Under s.mu.
func (s *Service) uploadedTodayLocked() int64 {
	if s.up.day != utcDay(s.now()) {
		return 0
	}
	return s.up.status.UploadedToday
}

func utcDay(t time.Time) string { return t.UTC().Format(time.DateOnly) }

func (s *Service) addActive(n int) {
	s.mu.Lock()
	s.up.status.Active += n
	s.mu.Unlock()
}

// limitFor is the rate j goes up at: a burst piece's own on the default
// upload speed, the chosen speed always otherwise.
func (s *Service) limitFor(j uploadJob) *Limiter {
	if j.Burst && s.Settings().UploadRate == 0 {
		return s.burstLimit
	}
	return s.upLimit
}

// SetUploadRate sets how fast pieces go up to the share cache, in bytes a
// second; 0 is the default.
func (s *Service) SetUploadRate(bytesPerSecond int64) error {
	if bytesPerSecond < 0 {
		return errors.New("the rate can't be negative")
	}
	if err := s.updateSettings(func(st *Settings) error { st.UploadRate = bytesPerSecond; return nil }); err != nil {
		return err
	}
	s.upLimit.SetRate(s.Settings().uploadRate())
	return nil
}

// pokeUploads wakes the uploader, after Sharing or the link changed, so it
// starts or stops serving jobs.
func (s *Service) pokeUploads() {
	select {
	case s.uploadPoke <- struct{}{}:
	default:
	}
}
