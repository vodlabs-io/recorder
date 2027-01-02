package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/cloud"
	"github.com/vodlabs-io/recorder/internal/diskspace"
	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/sharing"
	"github.com/vodlabs-io/recorder/internal/vodindex"
	"github.com/vodlabs-io/recorder/internal/vodmeta"
)

// shared is one Shared VOD the fakes serve.
type shared struct {
	id    string
	files []sharedFile
}

type sharedFile struct {
	name   string
	data   []byte
	sha    string // what the backend says the file hashes to
	pieces []byte
}

func makeShared(t *testing.T, sizes ...int) *shared {
	t.Helper()
	v := &shared{}
	var refs []sharing.FileRef
	for i, n := range sizes {
		data := make([]byte, n)
		for k := range data {
			data[k] = byte(k*7 + i*13 + k/4096)
		}
		name := "vod.mp4"
		if len(sizes) > 1 {
			name = "vod" + strconv.Itoa(i+1) + ".mp4"
		}
		sum := sha256.Sum256(data)
		f := sharedFile{name: name, data: data, sha: hex.EncodeToString(sum[:])}
		ps := sharing.PieceSize(int64(n))
		for off := int64(0); off < int64(n); off += ps {
			p := sha256.Sum256(data[off:min(off+ps, int64(n))])
			f.pieces = append(f.pieces, p[:]...)
		}
		v.files = append(v.files, f)
		refs = append(refs, sharing.FileRef{Role: sharing.RoleVideo, Size: int64(n), SHA256: f.sha})
	}
	id, err := sharing.ContentID(refs)
	if err != nil {
		t.Fatal(err)
	}
	v.id = id
	return v
}

var t0 = time.Date(2024, 3, 9, 18, 30, 0, 0, time.UTC)

// fakeBackend answers the share API's Download calls.
type fakeBackend struct {
	mu       sync.Mutex
	vods     map[string]*shared
	cache    *fakeCache
	base     string
	status   string // a grants status to answer with instead of granting
	vodErr   *cloud.APIError
	resets   time.Time
	grantLog []grantRequest
}

func (b *fakeBackend) DoSigned(ctx context.Context, method, endpoint, _ string, body []byte, out any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	reply := func(v any) error {
		data, _ := json.Marshal(v)
		return json.Unmarshal(data, out)
	}
	switch {
	case method == http.MethodGet && strings.HasPrefix(endpoint, endpointVOD):
		if b.vodErr != nil {
			return b.vodErr
		}
		v := b.vods[strings.TrimPrefix(endpoint, endpointVOD)]
		if v == nil {
			return &cloud.APIError{Status: 404, Code: "not_found"}
		}
		var files []map[string]any
		var size int64
		for _, f := range v.files {
			files = append(files, map[string]any{"role": "video", "name": f.name, "sha256": f.sha,
				"size": len(f.data), "piece_size": sharing.PieceSize(int64(len(f.data))), "duration": 60})
			size += int64(len(f.data))
		}
		return reply(map[string]any{"vod": map[string]any{"id": v.id, "platform": "twitch", "username": "someone",
			"display_name": "Someone", "title": "A broadcast", "category": "Chatting", "started_at": t0,
			"ended_at": t0.Add(time.Hour), "duration": 3600, "size": size, "files": files, "status": "listed",
			"fetchable": true, "access": "signed_out"}})
	case method == http.MethodGet && strings.HasPrefix(endpoint, endpointManifest):
		sha := strings.TrimPrefix(endpoint, endpointManifest)
		for _, v := range b.vods {
			for _, f := range v.files {
				if f.sha == sha {
					return reply(map[string]any{"sha256": f.sha, "size": len(f.data),
						"piece_size": sharing.PieceSize(int64(len(f.data))),
						"pieces":     base64.StdEncoding.EncodeToString(f.pieces), "bt_root": "ab"})
				}
			}
		}
		return &cloud.APIError{Status: 404, Code: "not_found"}
	case method == http.MethodPost && endpoint == endpointGrants:
		var req grantRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return err
		}
		b.grantLog = append(b.grantLog, req)
		allowance := map[string]any{"allowance_bytes": 1e9, "remaining_bytes": 5e8, "resets_at": b.resets}
		if b.status != "" {
			return reply(map[string]any{"status": b.status, "granted": []any{}, "pending": req.Pieces,
				"holders_online": 0, "allowance": allowance})
		}
		var runs []map[string]any
		for _, i := range req.Pieces {
			runs = append(runs, map[string]any{"first": i, "last": i, "token": "dl." + req.File[:8]})
		}
		return reply(map[string]any{"status": "ok", "granted": runs, "base_url": b.base,
			"expires_at": time.Now().Add(time.Hour), "pending": []int64{}, "holders_online": 1, "allowance": allowance})
	}
	return &cloud.APIError{Status: 404, Code: "not_found"}
}

func (b *fakeBackend) grants() []grantRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]grantRequest(nil), b.grantLog...)
}

// fakeCache is the share cache's Worker: it serves pieces to a Bearer token.
type fakeCache struct {
	mu       sync.Mutex
	files    map[string][]byte
	missing  map[string]bool // "sha/i" it doesn't have (once)
	corrupt  map[string]bool // "sha/i" it serves bad bytes for (once)
	withhold map[string]bool // "sha/i" it doesn't have until cleared
	gets     map[string]int
}

func (c *fakeCache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/pieces/"), "/")
	if r.Method != http.MethodGet || len(parts) != 2 {
		http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
		return
	}
	sha, idx := parts[0], parts[1]
	if r.Header.Get("Authorization") != "Bearer dl."+sha[:8] {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"bad_token"}`)
		return
	}
	key := sha + "/" + idx
	c.mu.Lock()
	c.gets[key]++
	data := c.files[sha]
	miss, bad := c.missing[key] || c.withhold[key], c.corrupt[key]
	delete(c.missing, key)
	delete(c.corrupt, key)
	c.mu.Unlock()
	if miss || data == nil {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"error":"not_cached"}`)
		return
	}
	i, _ := strconv.ParseInt(idx, 10, 64)
	ps := sharing.PieceSize(int64(len(data)))
	piece := append([]byte(nil), data[i*ps:min((i+1)*ps, int64(len(data)))]...)
	if bad {
		piece[0] ^= 0xff
	}
	w.Write(piece)
}

func (c *fakeCache) count(key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gets[key]
}

// fakeDisk reports free space.
type fakeDisk struct{ free uint64 }

func (d fakeDisk) Sample(string) (diskspace.Usage, error) {
	return diskspace.Usage{TotalBytes: 1 << 40, FreeBytes: d.free, Device: "d"}, nil
}

type env struct {
	t        *testing.T
	backend  *fakeBackend
	cache    *fakeCache
	dlDir    string
	archive  string
	dbPath   string
	client   *http.Client
	mu       sync.Mutex
	changed  []string
	imported map[string]sharing.FileHash
	free     uint64
}

func newEnv(t *testing.T, vods ...*shared) *env {
	t.Helper()
	cache := &fakeCache{files: map[string][]byte{}, missing: map[string]bool{}, corrupt: map[string]bool{},
		withhold: map[string]bool{}, gets: map[string]int{}}
	b := &fakeBackend{vods: map[string]*shared{}, cache: cache, resets: time.Now().Add(6 * time.Hour)}
	for _, v := range vods {
		b.vods[v.id] = v
		for _, f := range v.files {
			cache.files[f.sha] = f.data
		}
	}
	srv := httptest.NewTLSServer(cache)
	t.Cleanup(srv.Close)
	b.base = "https://cache.example.com"
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "example.com"},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}
	dir := t.TempDir()
	return &env{t: t, backend: b, cache: cache, dlDir: filepath.Join(dir, "downloads"),
		dbPath: filepath.Join(dir, "state", "downloads.db"), client: client,
		imported: map[string]sharing.FileHash{}, free: 1 << 40}
}

func (e *env) service() *Service {
	e.t.Helper()
	s, err := New(context.Background(), Options{
		DBPath: e.dbPath, Cloud: e.backend, Transfer: e.client, Disk: fakeDisk{free: e.free},
		Folders: func() (string, string) { return e.dlDir, "" },
		Archive: func(_ context.Context, _, _, local string) (string, string) {
			if e.archive == "" {
				return "", ""
			}
			rel, _ := filepath.Rel(e.dlDir, local)
			return e.archive, rel
		},
		Changed: func(dirs ...string) {
			e.mu.Lock()
			e.changed = append(e.changed, dirs...)
			e.mu.Unlock()
		},
		Imported: func(path string, h sharing.FileHash) {
			e.mu.Lock()
			e.imported[path] = h
			e.mu.Unlock()
		},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// run runs s until stop says so or the test times out.
func runUntil(t *testing.T, s *Service, stop func(Queue) bool) Queue {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		q, err := s.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if stop(q) {
			return q
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out; queue is %+v", q.Downloads)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func statusIs(status string) func(Queue) bool {
	return func(q Queue) bool { return len(q.Downloads) > 0 && q.Downloads[0].Status == status }
}

const mib = 1 << 20

func TestParseLink(t *testing.T) {
	id := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{id, id, true},
		{"  " + strings.ToUpper(id) + "\n", id, true},
		{"https://vod.garden/twitch/someone?shared=" + id, id, true},
		{"https://vod.garden/twitch/someone#shared=" + id, id, true},
		{"https://www.vod.garden/s/" + id, id, true},
		{"vodlabs://download/" + id, id, true},
		{"vodlabs://download?vod=" + id, id, true},
		{"https://example.com/" + id, "", false},
		{"https://vod.garden/twitch/someone", "", false},
		{"https://vod.garden/" + id + "/" + strings.Repeat("cd", 32), "", false},
		{"https://vod.garden/" + id + "/" + id, id, true},
		{"https://vod.garden/" + id + "0", "", false},
	} {
		got, err := ParseLink(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("ParseLink(%q) = %q, %v; want %q, ok %v", tc.in, got, err, tc.want, tc.ok)
		}
	}
}

func TestDownloadImportsIntoTheDownloadFolder(t *testing.T) {
	v := makeShared(t, 2*4*mib+1000, 300_000)
	e := newEnv(t, v)
	s := e.service()
	defer s.Close()
	d, err := s.Enqueue(context.Background(), "https://vod.garden/twitch/someone?shared="+v.id)
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != StatusQueued || d.Platform != "twitch" || d.Size != int64(2*4*mib+1000+300_000) {
		t.Fatalf("enqueued %+v", d)
	}
	if _, err := s.Enqueue(context.Background(), v.id); err == nil {
		t.Fatal("a second Download of the same VOD was taken")
	}
	q := runUntil(t, s, statusIs(StatusDone))
	got := q.Downloads[0]
	want := filepath.Join(e.dlDir, "twitch", "someone", t0.Local().Format(datetimeLayout))
	if got.Dir != want || got.Have != got.Size || got.Warning != "" {
		t.Fatalf("done %+v, want dir %s", got, want)
	}
	for _, f := range v.files {
		data, err := os.ReadFile(filepath.Join(want, f.name))
		if err != nil || !bytes.Equal(data, f.data) {
			t.Fatalf("%s: %v (%d bytes)", f.name, err, len(data))
		}
		local, err := sharing.HashFile(context.Background(), filepath.Join(want, f.name), nil)
		if err != nil {
			t.Fatal(err)
		}
		// The BitTorrent root is worked out here, not taken from the manifest.
		if h := e.imported[filepath.Join(want, f.name)]; h.SHA256 != f.sha || !bytes.Equal(h.Pieces, f.pieces) ||
			h.BTRoot != local.BTRoot {
			t.Fatalf("Sharing wasn't told %s's hashes: %+v", f.name, h)
		}
	}
	m, err := recording.ReadManifest(want)
	if err != nil || m.SessionID != sessionID(v.id) || m.Access != "signed_out" || len(m.Files) != 2 ||
		!m.Start.Equal(t0) || m.TotalBytes != d.Size {
		t.Fatalf("vod.json %+v, %v", m, err)
	}
	var origin struct {
		Origin vodindex.Origin `json:"origin"`
	}
	raw, _ := os.ReadFile(filepath.Join(want, recording.ManifestName))
	if json.Unmarshal(raw, &origin); origin.Origin.Kind != "download" || origin.Origin.SharedVOD != v.id ||
		origin.Origin.ImportedAt.IsZero() {
		t.Fatalf("origin %+v", origin)
	}
	doc, err := vodmeta.Read(want)
	if err != nil || len(doc.Observations) != 1 || doc.Observations[0].Title != "A broadcast" {
		t.Fatalf("metadata.json %+v, %v", doc, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(e.dlDir, stagingDir)); len(entries) != 0 {
		t.Fatalf("the staging folder still holds %v", entries)
	}
	if len(e.changed) == 0 || e.changed[len(e.changed)-1] != want {
		t.Fatalf("the VOD Archive was told %v", e.changed)
	}
}

func TestDownloadMovesToTheArchiveFolder(t *testing.T) {
	v := makeShared(t, 100_000)
	e := newEnv(t, v)
	e.archive = filepath.Join(t.TempDir(), "archive")
	s := e.service()
	defer s.Close()
	if _, err := s.Enqueue(context.Background(), v.id); err != nil {
		t.Fatal(err)
	}
	got := runUntil(t, s, statusIs(StatusDone)).Downloads[0]
	want := filepath.Join(e.archive, "twitch", "someone", t0.Local().Format(datetimeLayout))
	if got.Dir != want {
		t.Fatalf("landed in %s, want %s", got.Dir, want)
	}
	if data, err := os.ReadFile(filepath.Join(want, "vod.mp4")); err != nil || !bytes.Equal(data, v.files[0].data) {
		t.Fatal("the file wasn't moved whole", err)
	}
	if _, err := os.Stat(filepath.Join(want, recording.ManifestName)); err != nil {
		t.Fatal(err)
	}
	if len(s.BusyDirs()) != 0 {
		t.Fatalf("still busy: %v", s.BusyDirs())
	}
}

func TestDownloadReportsPiecesTheCacheLacks(t *testing.T) {
	v := makeShared(t, 3*4*mib)
	e := newEnv(t, v)
	sha := v.files[0].sha
	e.cache.missing[sha+"/1"] = true
	e.cache.corrupt[sha+"/2"] = true
	s := e.service()
	defer s.Close()
	if _, err := s.Enqueue(context.Background(), v.id); err != nil {
		t.Fatal(err)
	}
	runUntil(t, s, statusIs(StatusDone))
	g := e.backend.grants()
	if len(g) != 2 || len(g[0].Pieces) != 3 || len(g[0].Missing) != 0 {
		t.Fatalf("grants %+v", g)
	}
	if len(g[1].Missing) != 2 || g[1].Missing[0]+g[1].Missing[1] != 3 || len(g[1].Pieces) != 2 {
		t.Fatalf("the second grant didn't report pieces 1 and 2 missing: %+v", g[1])
	}
	if e.cache.count(sha+"/0") != 1 {
		t.Fatal("piece 0 was fetched again")
	}
}

func TestDownloadPausesForTheAllowance(t *testing.T) {
	v := makeShared(t, 100_000)
	e := newEnv(t, v)
	e.backend.status = grantExhausted
	s := e.service()
	defer s.Close()
	if _, err := s.Enqueue(context.Background(), v.id); err != nil {
		t.Fatal(err)
	}
	q := runUntil(t, s, statusIs(StatusPaused))
	d := q.Downloads[0]
	if d.Reason != PausedAllowance || !d.ResumeAt.Equal(e.backend.resets.Truncate(time.Second)) {
		t.Fatalf("paused %+v, want until %v", d, e.backend.resets)
	}
	if q.Allowance == nil || q.Allowance.AllowanceBytes != 1e9 {
		t.Fatalf("allowance %+v", q.Allowance)
	}
}

func TestAllowanceIsWholeOnceItResets(t *testing.T) {
	e := newEnv(t)
	s := e.service()
	defer s.Close()
	resets := time.Now().Add(time.Hour)
	s.noteAllowance(Allowance{AllowanceBytes: 1e9, RemainingBytes: 5e8, ResetsAt: resets})

	q, err := s.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if q.Allowance.RemainingBytes != 5e8 || !q.Allowance.ResetsAt.Equal(resets) {
		t.Fatalf("before the reset: %+v", q.Allowance)
	}

	s.now = func() time.Time { return resets.Add(time.Minute) }
	if q, err = s.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if q.Allowance.RemainingBytes != 1e9 || !q.Allowance.ResetsAt.IsZero() {
		t.Fatalf("after the reset: %+v", q.Allowance)
	}
	if data, _ := json.Marshal(q.Allowance); strings.Contains(string(data), "resets_at") {
		t.Fatalf("a reset time that has passed was sent: %s", data)
	}
}

func TestDownloadWaitsForASharer(t *testing.T) {
	v := makeShared(t, 100_000)
	e := newEnv(t, v)
	e.backend.status = grantWaiting
	s := e.service()
	defer s.Close()
	if _, err := s.Enqueue(context.Background(), v.id); err != nil {
		t.Fatal(err)
	}
	d := runUntil(t, s, statusIs(StatusWaiting)).Downloads[0]
	if d.Reason != WaitingSharer || d.ResumeAt.IsZero() {
		t.Fatalf("waiting %+v", d)
	}
}

func TestDownloadPausesWithoutRoom(t *testing.T) {
	v := makeShared(t, 100_000)
	e := newEnv(t, v)
	e.free = 3 << 30 // above the 2 GiB start floor, below the 4 GiB floor set here
	s, err := New(context.Background(), Options{DBPath: e.dbPath, Cloud: e.backend, Transfer: e.client,
		Disk: fakeDisk{free: e.free}, Folders: func() (string, string) { return e.dlDir, "" },
		Floor: func(string) uint64 { return 4 << 30 }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Enqueue(context.Background(), v.id); err != nil {
		t.Fatal(err)
	}
	d := runUntil(t, s, statusIs(StatusPaused)).Downloads[0]
	if d.Reason != PausedDisk || !strings.Contains(d.Error, "more free space") {
		t.Fatalf("paused %+v", d)
	}
}

// A Download that would take recordings over Cleanup's storage limit waits
// rather than make Cleanup delete older ones; under the limit it runs.
func TestDownloadWaitsForRoomUnderTheStorageLimit(t *testing.T) {
	v := makeShared(t, 100_000)
	e := newEnv(t, v)
	used := int64(950_000)
	s, err := New(context.Background(), Options{DBPath: e.dbPath, Cloud: e.backend, Transfer: e.client,
		Disk: fakeDisk{free: e.free}, Folders: func() (string, string) { return e.dlDir, "" },
		Limit: func() (int64, int64) { return 1_000_000, used }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Enqueue(context.Background(), v.id); err != nil {
		t.Fatal(err)
	}
	d := runUntil(t, s, statusIs(StatusPaused)).Downloads[0]
	if d.Reason != PausedDisk || !strings.Contains(d.Error, "storage limit") {
		t.Fatalf("paused %+v", d)
	}

	used = 800_000
	if ok, msg := s.underLimit(&job{Download: Download{ID: d.ID, Size: 100_000}}); !ok {
		t.Fatalf("under the limit, yet %q", msg)
	}
}

func TestDownloadFailsWhenFilesNeverCheckOut(t *testing.T) {
	v := makeShared(t, 100_000)
	// The backend names a file hash the bytes don't have; the pieces still
	// match their own hashes.
	bad := strings.Repeat("0", 64)
	v.files[0].sha = bad
	id, _ := sharing.ContentID([]sharing.FileRef{{Role: sharing.RoleVideo, Size: 100_000, SHA256: bad}})
	v.id = id
	e := newEnv(t, v)
	s := e.service()
	defer s.Close()
	if _, err := s.Enqueue(context.Background(), v.id); err != nil {
		t.Fatal(err)
	}
	d := runUntil(t, s, statusIs(StatusFailed)).Downloads[0]
	if d.Reason != FailedVerify {
		t.Fatalf("failed %+v", d)
	}
	if _, err := os.Stat(filepath.Join(e.dlDir, stagingDir, "1")); !os.IsNotExist(err) {
		t.Fatal("a failed download's files were kept", err)
	}
}

func TestDownloadResumesFromItsPieces(t *testing.T) {
	v := makeShared(t, 3*4*mib)
	e := newEnv(t, v)
	sha := v.files[0].sha
	// Pieces 0 and 2 arrive; 1 isn't in the cache yet.
	e.cache.mu.Lock()
	e.cache.withhold[sha+"/1"] = true
	e.cache.mu.Unlock()
	s := e.service()
	if _, err := s.Enqueue(context.Background(), v.id); err != nil {
		t.Fatal(err)
	}
	runUntil(t, s, func(q Queue) bool { return q.Downloads[0].Have == 2*4*mib })
	s.Close()

	// A restart: only piece 1 is fetched.
	e.cache.mu.Lock()
	delete(e.cache.withhold, sha+"/1")
	e.cache.mu.Unlock()
	s2 := e.service()
	defer s2.Close()
	if d, _ := s2.Get(context.Background(), 1); d.Status != StatusQueued || d.Have != 2*4*mib {
		t.Fatalf("after a restart %+v", d)
	}
	runUntil(t, s2, statusIs(StatusDone))
	if e.cache.count(sha+"/0") != 1 || e.cache.count(sha+"/2") != 1 {
		t.Fatalf("pieces were fetched again: %v", e.cache.gets)
	}
}

func TestQueueControls(t *testing.T) {
	a, b := makeShared(t, 1000), makeShared(t, 2000)
	e := newEnv(t, a, b)
	s := e.service()
	defer s.Close()
	ctx := context.Background()
	da, _ := s.Enqueue(ctx, a.id)
	db, _ := s.Enqueue(ctx, b.id)
	if err := s.Reorder(ctx, db.ID, "top"); err != nil {
		t.Fatal(err)
	}
	q, _ := s.List(ctx)
	if q.Downloads[0].ID != db.ID {
		t.Fatalf("order %+v", q.Downloads)
	}
	if err := s.Pause(ctx, da.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(ctx, db.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Pause(ctx, db.ID); err == nil {
		t.Fatal("a cancelled download was paused")
	}
	if err := s.Retry(ctx, db.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRate(ctx, 1_000_000); err != nil {
		t.Fatal(err)
	}
	q, _ = s.List(ctx)
	if !q.Paused || q.Rate != 1_000_000 {
		t.Fatalf("queue %+v", q)
	}
	for _, d := range q.Downloads {
		switch d.ID {
		case da.ID:
			if d.Status != StatusPaused || d.Reason != PausedUser {
				t.Fatalf("a %+v", d)
			}
		case db.ID:
			if d.Status != StatusQueued {
				t.Fatalf("b %+v", d)
			}
		}
	}
	if err := s.Remove(ctx, da.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, da.ID); err != ErrNotFound {
		t.Fatal("removed download still there", err)
	}
}

func TestEnqueueRefusals(t *testing.T) {
	v := makeShared(t, 1000)
	e := newEnv(t, v)
	s := e.service()
	defer s.Close()
	ctx := context.Background()
	if _, err := s.Enqueue(ctx, "https://example.com/x"); err == nil {
		t.Fatal("a foreign link was taken")
	}
	if _, err := s.Enqueue(ctx, strings.Repeat("e", 64)); err == nil || !strings.Contains(err.Error(), "no Shared VOD") {
		t.Fatalf("unknown VOD: %v", err)
	}
	e.backend.vodErr = &cloud.APIError{Status: 403, Code: "not_linked"}
	if _, err := s.Enqueue(ctx, v.id); err == nil || !strings.Contains(err.Error(), "Sign in") {
		t.Fatalf("not linked: %v", err)
	}
}

func TestLocalDir(t *testing.T) {
	at := time.Date(2024, 3, 9, 18, 30, 0, 0, time.FixedZone("x", 3600))
	stamp := at.Format(datetimeLayout)
	for _, tc := range []struct{ tmpl, want string }{
		{"", filepath.Join("d", "twitch", "u", stamp)},
		{"{platform}/{username}", filepath.Join("d", "twitch", "u_"+stamp)},
		{"{username}/{date}_{time}", filepath.Join("d", "u", "2024-03-09_18-30-00")},
		{"../../{username}", filepath.Join("d", "twitch", "u_"+stamp)},
	} {
		if got := localDir("d", tc.tmpl, "twitch", "u", "shared-x", at); got != tc.want {
			t.Errorf("localDir(%q) = %q, want %q", tc.tmpl, got, tc.want)
		}
	}
	if safeName("../x") != ".._x" && safeName("../x") != "_x" {
		t.Errorf("safeName(../x) = %q", safeName("../x"))
	}
	if safeName("a/b") != "a_b" || safeName("..") != "_" || safeName("") != "_" {
		t.Error("safeName lets a path through")
	}
}

func TestMain(m *testing.M) {
	// Calls needn't be spaced out against a fake backend.
	callGap = time.Millisecond
	os.Exit(m.Run())
}

// A burst of calls goes out callGap apart, and a cancelled wait gives up.
func TestSpendSpacesCalls(t *testing.T) {
	defer func(g time.Duration) { callGap = g }(callGap)
	callGap = 50 * time.Millisecond
	s := &Service{now: time.Now}
	ctx := context.Background()
	start := time.Now()
	for range 4 {
		if err := s.spend(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < 3*callGap {
		t.Errorf("4 calls took %v, want at least %v", took, 3*callGap)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.spend(cancelled); err != context.Canceled {
		t.Errorf("spend with a cancelled context = %v", err)
	}
}

// servingBackend is a fakeBackend that can also serve a subject, as the
// cloud client does.
type servingBackend struct {
	*fakeBackend
	mu     sync.Mutex
	handle func(cloud.Inbound)
	serves int
}

func (b *servingBackend) Serve(subject string, handle func(cloud.Inbound), _ func(uint64)) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if subject == noticeSubject {
		b.handle = handle
		b.serves++
	}
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.handle = nil
	}
}

func (b *servingBackend) handler() func(cloud.Inbound) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.handle
}

// A Download waiting for a Sharer listens for notices while it waits, and
// one naming its file starts it at once instead of at its next retry.
func TestDownloadStartsOnANotice(t *testing.T) {
	v := makeShared(t, 100_000)
	e := newEnv(t, v)
	e.backend.status = grantWaiting
	sb := &servingBackend{fakeBackend: e.backend}
	s, err := New(context.Background(), Options{DBPath: e.dbPath, Cloud: sb, Transfer: e.client,
		Disk: fakeDisk{free: e.free}, Folders: func() (string, string) { return e.dlDir, "" }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Enqueue(context.Background(), v.id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	status := func() string {
		q, _ := s.List(context.Background())
		return q.Downloads[0].Status
	}
	waitFor("waiting and listening", func() bool { return status() == StatusWaiting && sb.handler() != nil })

	// A notice for another file changes nothing; one for its file starts it.
	e.backend.mu.Lock()
	e.backend.status = ""
	e.backend.mu.Unlock()
	sb.handler()(cloud.Inbound{Data: []byte(`{"files":["` + strings.Repeat("cd", 32) + `"]}`)})
	time.Sleep(200 * time.Millisecond)
	if status() != StatusWaiting {
		t.Fatalf("another file's notice started it: %s", status())
	}
	sb.handler()(cloud.Inbound{Data: []byte(`{"files":["` + v.files[0].sha + `"]}`)})
	waitFor("done", func() bool { return status() == StatusDone })
	waitFor("no longer listening", func() bool { return sb.handler() == nil })
}

// A player reading a running Download gets the piece it waits on first, and
// the right bytes; once the Download stops, reads end.
func TestPlayWhileDownloading(t *testing.T) {
	v := makeShared(t, 10*mib) // pieces of 4, 4 and 2 MiB
	e := newEnv(t, v)
	f := v.files[0]
	e.cache.mu.Lock()
	for i := 0; i < 3; i++ {
		e.cache.withhold[f.sha+"/"+strconv.Itoa(i)] = true
	}
	e.cache.mu.Unlock()
	s := e.service()
	defer s.Close()
	d, err := s.Enqueue(context.Background(), v.id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	var p *Playback
	deadline := time.Now().Add(10 * time.Second)
	for p == nil {
		if p, err = s.Play(d.ID, 0); err != nil && !errors.Is(err, ErrNotPlaying) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the download never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if p.Name() != f.name || p.Size() != int64(len(f.data)) {
		t.Fatalf("playback of %q, %d bytes", p.Name(), p.Size())
	}

	// A read in the last piece waits; that piece is let through, and comes
	// before the others.
	off := int64(8*mib + 100)
	got := make([]byte, 1000)
	read := make(chan error, 1)
	go func() {
		_, err := p.ReadAt(context.Background(), got, off)
		read <- err
	}()
	time.Sleep(50 * time.Millisecond)
	e.cache.mu.Lock()
	delete(e.cache.withhold, f.sha+"/2")
	e.cache.mu.Unlock()
	select {
	case err := <-read:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the read never ended")
	}
	if !bytes.Equal(got, f.data[off:off+1000]) {
		t.Fatal("wrong bytes")
	}
	if p.f.has(0) || p.f.has(1) {
		t.Fatal("pieces held back arrived")
	}
	// Only the request after the jump says so.
	seeks := 0
	for _, g := range e.backend.grants() {
		if g.Seek {
			if seeks++; g.Pieces[0] != 2 {
				t.Fatalf("a seek to %d", g.Pieces[0])
			}
		}
	}
	if seeks == 0 {
		t.Fatal("no grant request said the player jumped")
	}

	// Past the end: EOF. A cancelled read gives up.
	if _, err := p.ReadAt(context.Background(), make([]byte, 10), p.Size()); err != io.EOF {
		t.Fatalf("past the end: %v", err)
	}
	cctx, ccancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer ccancel()
	if _, err := p.ReadAt(cctx, make([]byte, 10), 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a read of a held-back piece: %v", err)
	}
	// The Download stops: a waiting read ends, and it can't be played.
	go func() {
		_, err := p.ReadAt(context.Background(), make([]byte, 10), 0)
		read <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if err := s.Pause(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-read:
		if !errors.Is(err, ErrNotPlaying) {
			t.Fatalf("a read when the download stopped: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the read outlived the download")
	}
	if _, err := s.Play(d.ID, 0); !errors.Is(err, ErrNotPlaying) {
		t.Fatalf("play after stopping: %v", err)
	}
}

// A player that jumps while the fetch loop is preparing a request gets the
// piece it jumped to, and only the request for that piece is marked as a seek.
func TestJumpWhilePreparingRequest(t *testing.T) {
	v := makeShared(t, 10*mib) // pieces of 4, 4 and 2 MiB
	e := newEnv(t, v)
	f := v.files[0]
	e.cache.mu.Lock()
	e.cache.withhold[f.sha+"/0"] = true
	e.cache.withhold[f.sha+"/1"] = true
	e.cache.mu.Unlock()
	s := e.service()
	defer s.Close()
	d, err := s.Enqueue(context.Background(), v.id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The free space check runs between picking the pieces and asking for
	// them: jump to the last piece during the first one after the files open.
	read := make(chan error, 1)
	jumped := false
	s.opts.Floor = func(string) uint64 {
		p, err := s.Play(d.ID, 0)
		if jumped || err != nil {
			return 0
		}
		jumped = true
		go func() {
			_, err := p.ReadAt(ctx, make([]byte, 10), 8*mib)
			read <- err
		}()
		for pending := false; !pending && ctx.Err() == nil; time.Sleep(time.Millisecond) {
			p.j.moveMu.Lock()
			pending = p.j.jumped
			p.j.moveMu.Unlock()
		}
		return 0
	}
	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case err := <-read:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the read never ended")
	}
	seeks := 0
	for _, g := range e.backend.grants() {
		if g.Seek {
			if seeks++; g.Pieces[0] != 2 {
				t.Fatalf("a seek to %d", g.Pieces[0])
			}
		}
	}
	if seeks != 1 {
		t.Fatalf("%d requests marked as a seek, want 1", seeks)
	}
}

// A jump ends what the fetch loop is waiting on; nothing else does.
func TestUntilMoved(t *testing.T) {
	j := &job{}
	ctx, stop := j.untilMoved(context.Background())
	defer stop()
	select {
	case <-ctx.Done():
		t.Fatal("ended before a jump")
	case <-time.After(20 * time.Millisecond):
	}
	j.move(true)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("a jump didn't end it")
	}
	if !j.takeJump() || j.takeJump() {
		t.Fatal("a seek is taken once")
	}
	j.move(false)
	if j.takeJump() {
		t.Fatal("a jump back to the download counted as a seek")
	}
	ctx2, stop2 := j.untilMoved(context.Background())
	defer stop2()
	if ctx2.Err() != nil {
		t.Fatal("an old jump ended a new wait")
	}
}

// A player keeps reading when the Download it watches finishes: from the
// imported file. One opened after that reads it too.
func TestPlayCarriesOnWhenDone(t *testing.T) {
	v := makeShared(t, 10*mib)
	e := newEnv(t, v)
	f := v.files[0]
	e.cache.mu.Lock()
	e.cache.withhold[f.sha+"/2"] = true
	e.cache.mu.Unlock()
	s := e.service()
	defer s.Close()
	d, err := s.Enqueue(context.Background(), v.id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	var p *Playback
	deadline := time.Now().Add(10 * time.Second)
	for p == nil {
		if p, err = s.Play(d.ID, 0); err != nil && !errors.Is(err, ErrNotPlaying) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the download never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer p.Close()
	got := make([]byte, 100)
	if _, err := p.ReadAt(context.Background(), got, 10); err != nil || !bytes.Equal(got, f.data[10:110]) {
		t.Fatalf("while downloading: %v", err)
	}
	e.cache.mu.Lock()
	delete(e.cache.withhold, f.sha+"/2")
	e.cache.mu.Unlock()
	waitDone := time.Now().Add(20 * time.Second)
	for {
		q, _ := s.List(context.Background())
		if q.Downloads[0].Status == StatusDone {
			break
		}
		if time.Now().After(waitDone) {
			t.Fatalf("not done: %+v", q.Downloads[0])
		}
		time.Sleep(20 * time.Millisecond)
	}
	off := int64(9 * mib)
	if _, err := p.ReadAt(context.Background(), got, off); err != nil || !bytes.Equal(got, f.data[off:off+100]) {
		t.Fatalf("after it finished: %v", err)
	}
	p2, err := s.Play(d.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close()
	if _, err := p2.ReadAt(context.Background(), got, 0); err != nil || !bytes.Equal(got, f.data[:100]) {
		t.Fatalf("opened after it finished: %v", err)
	}
}
