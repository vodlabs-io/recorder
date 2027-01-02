package sharing

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/cloud"
)

// fakeCache is the share cache's Worker: it takes a piece with a Bearer
// token, checks its hash, and answers with a receipt.
type fakeCache struct {
	mu     sync.Mutex
	pieces map[string][]byte // path → body
}

func (c *fakeCache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut || !strings.HasPrefix(r.URL.Path, "/v1/pieces/") {
		http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
		return
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	body, _ := io.ReadAll(r.Body)
	if tok == "refuse" {
		w.WriteHeader(http.StatusUnprocessableEntity)
		io.WriteString(w, `{"error":"hash_mismatch"}`)
		return
	}
	if tok == "expired" {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"expired"}`)
		return
	}
	c.mu.Lock()
	c.pieces[r.URL.Path] = body
	c.mu.Unlock()
	sum := sha256.Sum256(body)
	json.NewEncoder(w).Encode(map[string]string{"receipt": "rc." + tok + "." + hex.EncodeToString(sum[:4])})
}

// cacheClient reaches srv under the name cache.test, as the real client
// reaches the Worker under its own name.
func cacheClient(srv *httptest.Server) *http.Client {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "example.com"},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}
}

// replies collects what the Recorder sent on subject, as workReplies.
func (b *fakeBackend) replies(subject string) []workReply {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []workReply
	for _, o := range b.published {
		if o.subject == subject {
			var r workReply
			json.Unmarshal(o.data, &r)
			out = append(out, r)
		}
	}
	return out
}

func (b *fakeBackend) said(subject string) []presence {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []presence
	for _, o := range b.published {
		if o.subject == subject {
			var p presence
			json.Unmarshal(o.data, &p)
			out = append(out, p)
		}
	}
	return out
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// push sends jobs the way the service does, and returns the reply subject.
func (b *fakeBackend) push(t *testing.T, id string, jobs ...uploadJob) string {
	t.Helper()
	b.mu.Lock()
	handle := b.handle
	b.mu.Unlock()
	data, _ := json.Marshal(workPush{Jobs: jobs, UploadedToday: 5000})
	reply := "_INBOX.share.REC1." + id
	handle(cloud.Inbound{Reply: reply, Data: data})
	return reply
}

// ended lists how each job ended, from every answer on reply.
func ended(rs []workReply) (done map[string]string, failed map[string]string) {
	done, failed = map[string]string{}, map[string]string{}
	for _, r := range rs {
		for _, d := range r.Done {
			done[d.Job] = d.Receipt
		}
		for _, f := range r.Failed {
			failed[f.Job] = f.Reason
		}
	}
	return done, failed
}

type uploadFixture struct {
	s     *Service
	b     *fakeBackend
	dir   string
	file  fileEntry
	data  []byte
	hash  string // of the one piece
	cache *fakeCache
}

func newUploadFixture(t *testing.T, ctx context.Context) *uploadFixture {
	b, a := newFakeBackend(), &archive{t: t, root: t.TempDir()}
	f := &uploadFixture{b: b}
	f.dir = a.add(vodSpec{platform: "twitch", username: "one", session: "s1", start: t0, access: "signed_out",
		sizes: []int{70_000}})
	f.s = newTestService(t, b, a, linked(true))
	if err := f.s.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	for _, fe := range f.s.st.Files {
		f.file = fe
	}
	var err error
	if f.data, err = os.ReadFile(f.dir + "/vod.mp4"); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(f.data)
	f.hash = hex.EncodeToString(sum[:])
	f.cache = &fakeCache{pieces: map[string][]byte{}}
	srv := httptest.NewTLSServer(f.cache)
	t.Cleanup(srv.Close)
	f.s.transfer = cacheClient(srv)
	return f
}

func (f *uploadFixture) job(id, token, hash, fileSHA string) uploadJob {
	return uploadJob{ID: id, File: fileSHA, Index: 0, Offset: 0, Length: int64(len(f.data)), SHA256: hash,
		URL: "https://cache.test/v1/pieces/" + fileSHA + "/0", Token: token, ExpiresAt: time.Now().Add(time.Minute)}
}

func TestUploadsServeJobs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newUploadFixture(t, ctx)
	s, b, file := f.s, f.b, f.file
	go s.runUploads(ctx)

	// Something to share: the Recorder serves jobs and, once subscribed on a
	// connection, says so with its ID.
	waitFor(t, "serving", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.serving == 1 })
	b.mu.Lock()
	ready := b.ready
	b.mu.Unlock()
	ready(7)
	if p := b.said("_INBOX.share.REC1.ready"); len(p) != 1 || p[0].Conn != 7 || p[0].Slots != uploadSlots {
		t.Fatalf("ready: %+v", p)
	}

	other := strings.Repeat("cd", 32) // a file this Recorder doesn't have
	reply := b.push(t, "d1",
		f.job("j-ok", "tok1", f.hash, file.SHA256),
		f.job("j-gone", "tok3", f.hash, other),
	)
	// Taken at once, both of them.
	rs := b.replies(reply)
	if len(rs) == 0 || fmt.Sprint(rs[0].Accepted) != "[j-ok j-gone]" || len(rs[0].Refused) != 0 {
		t.Fatalf("first answer: %+v", rs)
	}
	waitFor(t, "both jobs to end", func() bool { d, fl := ended(b.replies(reply)); return len(d)+len(fl) == 2 })
	done, failed := ended(b.replies(reply))
	if !strings.HasPrefix(done["j-ok"], "rc.tok1.") || failed["j-gone"] != failMissing {
		t.Fatalf("ended: done %v failed %v", done, failed)
	}

	// A cache address that isn't HTTPS is never sent to.
	plain := f.job("j-http", "tok5", f.hash, file.SHA256)
	plain.URL = "http://cache.test/x"
	reply = b.push(t, "d1b", plain)
	waitFor(t, "plain http", func() bool { _, fl := ended(b.replies(reply)); return len(fl) == 1 })
	if _, fl := ended(b.replies(reply)); fl["j-http"] != failUpload {
		t.Fatalf("plain http: %v", fl)
	}

	// The cache refuses one, a token ran out, and a piece isn't what the
	// file holds now.
	reply = b.push(t, "d2", f.job("j-refused", "refuse", f.hash, file.SHA256))
	waitFor(t, "refused", func() bool { _, fl := ended(b.replies(reply)); return len(fl) == 1 })
	reply2 := b.push(t, "d3", f.job("j-expired", "expired", f.hash, file.SHA256))
	waitFor(t, "expired", func() bool { _, fl := ended(b.replies(reply2)); return len(fl) == 1 })
	reply3 := b.push(t, "d4", f.job("j-rot", "tok2", strings.Repeat("ab", 32), file.SHA256))
	waitFor(t, "rot", func() bool { _, fl := ended(b.replies(reply3)); return len(fl) == 1 })
	for r, want := range map[string]string{reply: failHash, reply2: failUpload, reply3: failHash} {
		if _, fl := ended(b.replies(r)); len(fl) != 1 {
			t.Fatalf("%s: %v", r, fl)
		} else {
			for _, reason := range fl {
				if reason != want {
					t.Errorf("%s failed as %q, want %q", r, reason, want)
				}
			}
		}
	}
	f.cache.mu.Lock()
	got := f.cache.pieces["/v1/pieces/"+file.SHA256+"/0"]
	f.cache.mu.Unlock()
	if string(got) != string(f.data) {
		t.Fatal("the cache didn't get the piece")
	}
	// The piece that no longer matched sends the file back for hashing.
	s.mu.Lock()
	_, kept := s.st.Files[f.dir+"/vod.mp4"]
	up := s.up.status
	s.mu.Unlock()
	if kept {
		t.Error("a file whose piece didn't match is still taken as hashed")
	}
	if up.Pieces != 1 || up.Bytes != int64(len(f.data)) || up.Cache != "on" || up.UploadedToday != 5000 || up.Active != 0 {
		t.Errorf("status: %+v", up)
	}

	// Sharing off: the Recorder says it's gone and stops serving; a job that
	// still arrives is refused.
	if err := s.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	s.pokeUploads()
	waitFor(t, "stop", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.serving == 0 })
	if p := b.said("_INBOX.share.REC1.gone"); len(p) != 1 || p[0].Conn != 7 {
		t.Fatalf("gone: %+v", p)
	}
	reply = b.push(t, "d5", f.job("j-late", "tok4", f.hash, file.SHA256))
	if rs := b.replies(reply); len(rs) != 1 || len(rs[0].Refused) != 1 || rs[0].Refused[0].Reason != refuseOff {
		t.Fatalf("late job: %+v", rs)
	}
}

// Jobs past what the Recorder takes are refused as busy; a job for a piece
// already going up rides along with it; answers that couldn't be sent go
// once the connection is back.
func TestUploadsBusyRepeatsAndReconnects(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newUploadFixture(t, ctx)
	s, b, file := f.s, f.b, f.file
	// Hold every slot, so jobs wait.
	for range uploadSlots {
		s.upSlots <- struct{}{}
	}
	go s.runUploads(ctx)
	waitFor(t, "serving", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.serving == 1 })

	var jobs []uploadJob
	for i := range maxAccepted + 2 {
		j := f.job(fmt.Sprintf("j%d", i), "tok", f.hash, file.SHA256)
		j.Index = int64(i) // pieces of their own; the file has one, so these fail once they run
		jobs = append(jobs, j)
	}
	reply := b.push(t, "d1", jobs...)
	rs := b.replies(reply)
	if len(rs) != 1 || len(rs[0].Accepted) != maxAccepted || len(rs[0].Refused) != 2 || rs[0].Refused[0].Reason != refuseBusy {
		t.Fatalf("busy: %+v", rs)
	}
	// The service let j0 go and sends its piece again: it rides along.
	again := f.job("j0-again", "tok", f.hash, file.SHA256)
	reply2 := b.push(t, "d2", again)
	if rs := b.replies(reply2); len(rs) != 1 || fmt.Sprint(rs[0].Accepted) != "[j0-again]" {
		t.Fatalf("repeat: %+v", rs)
	}

	// The connection drops; the slots free up and the jobs end meanwhile.
	b.mu.Lock()
	b.offline = true
	b.mu.Unlock()
	for range uploadSlots {
		<-s.upSlots
	}
	waitFor(t, "jobs to end", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.up.accepted == 0 })
	if rs := b.replies(reply); len(rs) != 1 {
		t.Fatalf("answered while offline: %+v", rs)
	}
	// Back: it says so, then sends what was kept.
	b.mu.Lock()
	b.offline = false
	ready := b.ready
	b.mu.Unlock()
	ready(9)
	done, failed := ended(b.replies(reply))
	if len(done) != 1 || done["j0"] == "" || len(failed) != maxAccepted-1 {
		t.Fatalf("after reconnecting: done %v failed %v", done, failed)
	}
	// One upload answered for the repeat: the service ends it when it records
	// the piece, so nothing is said of it.
	if d, fl := ended(b.replies(reply2)); len(d)+len(fl) != 0 {
		t.Fatalf("repeat answered: %v %v", d, fl)
	}
	if p := b.said("_INBOX.share.REC1.ready"); len(p) != 1 || p[0].Conn != 9 {
		t.Fatalf("ready: %+v", p)
	}
}

func TestUploadsIdleWithoutShares(t *testing.T) {
	b, a := newFakeBackend(), &archive{t: t, root: t.TempDir()}
	s := newTestService(t, b, a, linked(true))
	if s.uploadsWanted() {
		t.Fatal("serving jobs with Sharing off")
	}
	if err := s.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if s.uploadsWanted() {
		t.Fatal("serving jobs while the backend holds nothing")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.runUploads(ctx)
	time.Sleep(50 * time.Millisecond)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.serving != 0 {
		t.Fatal("holding the connection with nothing to share")
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(1 << 20)
	start := time.Now()
	n, err := io.Copy(io.Discard, l.Reader(context.Background(), strings.NewReader(strings.Repeat("x", 768<<10))))
	if err != nil || n != 768<<10 {
		t.Fatal(n, err)
	}
	// The first 256 KiB go at once; the other 512 KiB take half a second.
	if d := time.Since(start); d < 400*time.Millisecond || d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
	l.SetRate(0)
	if err := l.Wait(context.Background(), 64<<20); err != nil {
		t.Fatal(err)
	}
}

func TestCheckCacheURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://cache.example/v1/pieces/a/0": true,
		"http://cache.example/v1":             false,
		"https://127.0.0.1/v1":                false,
		"https://localhost/v1":                false,
		"https://user@cache.example/":         false,
		"file:///etc/passwd":                  false,
	} {
		if (CheckCacheURL(raw) == nil) != ok {
			t.Errorf("%s: want ok=%v", raw, ok)
		}
	}
}

// What was sent today is the backend's count at its last push plus the
// pieces sent since, and starts again from zero on a new UTC day.
func TestUploadedTodayCountsPiecesSentSincePush(t *testing.T) {
	now := time.Date(2026, 12, 1, 23, 58, 0, 0, time.UTC)
	s := &Service{now: func() time.Time { return now }}
	s.up.status.UploadedToday, s.up.day = 5000, utcDay(now) // as a push leaves it
	s.noteUpload(uploadResult{job: uploadJob{Length: 100}})
	s.noteUpload(uploadResult{job: uploadJob{Length: 1}, reason: failUpload})
	if got := s.uploadedTodayLocked(); got != 5100 {
		t.Fatalf("sent today = %d, want 5100", got)
	}
	now = now.Add(3 * time.Minute)
	if got := s.uploadedTodayLocked(); got != 0 {
		t.Fatalf("sent on a new day = %d, want 0", got)
	}
	s.noteUpload(uploadResult{job: uploadJob{Length: 40}})
	if got := s.uploadedTodayLocked(); got != 40 {
		t.Fatalf("sent on a new day = %d, want 40", got)
	}
}

// A job the service cancels ends without an answer, waiting or uploading.
func TestUploadsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newUploadFixture(t, ctx)
	s, b, file := f.s, f.b, f.file
	for range uploadSlots {
		s.upSlots <- struct{}{}
	}
	go s.runUploads(ctx)
	waitFor(t, "serving", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.serving == 1 })
	reply := b.push(t, "d1", f.job("j1", "tok", f.hash, file.SHA256))
	if rs := b.replies(reply); len(rs) != 1 || fmt.Sprint(rs[0].Accepted) != "[j1]" {
		t.Fatalf("taken: %+v", rs)
	}
	b.mu.Lock()
	handle := b.handle
	b.mu.Unlock()
	data, _ := json.Marshal(workPush{Cancel: []string{"j1"}})
	handle(cloud.Inbound{Reply: "_INBOX.share.REC1.d2", Data: data})
	waitFor(t, "the cancelled job to end", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.up.accepted == 0 })
	if rs := b.replies(reply); len(rs) != 1 {
		t.Fatalf("a cancelled job was answered: %+v", rs)
	}
	for range uploadSlots {
		<-s.upSlots
	}
}

func TestUploadsCancelledHandOver(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newUploadFixture(t, ctx)
	s, b, file := f.s, f.b, f.file
	for range uploadSlots {
		s.upSlots <- struct{}{}
	}
	go s.runUploads(ctx)
	waitFor(t, "serving", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.serving == 1 })
	b.push(t, "d1", f.job("j1", "tok", f.hash, file.SHA256))
	b.mu.Lock()
	handle := b.handle
	b.mu.Unlock()
	// One push cancels j1, sends j2 and j3 for the same piece, and cancels
	// j3: j2 takes the upload over.
	data, _ := json.Marshal(workPush{Jobs: []uploadJob{f.job("j2", "tok", f.hash, file.SHA256),
		f.job("j3", "tok", f.hash, file.SHA256)}, Cancel: []string{"j1", "j3"}})
	reply := "_INBOX.share.REC1.d2"
	handle(cloud.Inbound{Reply: reply, Data: data})
	for range uploadSlots {
		<-s.upSlots
	}
	waitFor(t, "j2 to end", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.up.accepted == 0 })
	var all []workReply
	for _, d := range []string{"d1", "d2"} {
		all = append(all, b.replies("_INBOX.share.REC1."+d)...)
	}
	done, failed := ended(all)
	if _, ok := done["j2"]; !ok || len(done) != 1 || len(failed) != 0 {
		t.Fatalf("done %v, failed %v", done, failed)
	}
}

// A burst piece goes at BurstUploadRate on the default upload speed; a
// speed the user chose holds for every piece.
func TestUploadsBurstOnlyOnDefaultRate(t *testing.T) {
	f := newUploadFixture(t, t.Context())
	j := f.job("j1", "t", f.hash, f.file.SHA256)
	if f.s.limitFor(j) != f.s.upLimit {
		t.Fatal("a plain piece burst")
	}
	j.Burst = true
	if f.s.limitFor(j) != f.s.burstLimit {
		t.Fatal("a burst piece didn't burst on the default speed")
	}
	if err := f.s.SetUploadRate(DefaultUploadRate); err != nil {
		t.Fatal(err)
	}
	if f.s.limitFor(j) != f.s.upLimit {
		t.Fatal("a burst piece went past the chosen speed")
	}
}
