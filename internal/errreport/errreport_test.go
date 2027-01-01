package errreport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DeRuina/timberjack"
	"github.com/getsentry/sentry-go"
)

type fakeTransport struct {
	mu     sync.Mutex
	events []*sentry.Event
}

func (t *fakeTransport) Configure(sentry.ClientOptions) {}
func (t *fakeTransport) SendEvent(e *sentry.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.events = append(t.events, e)
}
func (t *fakeTransport) Flush(time.Duration) bool              { return true }
func (t *fakeTransport) FlushWithContext(context.Context) bool { return true }
func (t *fakeTransport) Close()                                {}
func (t *fakeTransport) taken() []*sentry.Event {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := t.events
	t.events = nil
	return out
}

// setup starts a client that records events instead of sending them.
func setup(t *testing.T, on bool) *fakeTransport {
	t.Helper()
	ft := &fakeTransport{}
	transport = ft
	t.Setenv(DSNEnv, "https://key@o1.ingest.us.sentry.io/1")
	t.Setenv("HOME", "/Users/jane")
	flush := Init(Options{Component: "daemon", Enabled: &on})
	t.Cleanup(func() {
		flush()
		transport = nil
		ready = false
		SetEnabled(false)
	})
	return ft
}

func TestHandlerReportsErrorsOnlyWhenOn(t *testing.T) {
	ft := setup(t, false)
	log := slog.New(Handler(slog.DiscardHandler))

	log.Error("first", "error", errors.New("boom"))
	if got := ft.taken(); len(got) != 0 {
		t.Fatalf("sent %d events while off", len(got))
	}

	SetEnabled(true)
	log.Info("before", "url", "https://cdn.example/live.flv?token=abc")
	log.Error("second", "error", errors.New("boom at /Users/jane/Downloads/x"))
	got := ft.taken()
	if len(got) != 1 {
		t.Fatalf("sent %d events, want 1", len(got))
	}
	ev := got[0]
	if ev.Exception[0].Type != "second" || ev.Exception[0].Value != "boom at ~/Downloads/x" {
		t.Errorf("exception = %q: %q", ev.Exception[0].Type, ev.Exception[0].Value)
	}
	if ev.ServerName != "" {
		t.Errorf("ServerName = %q, want it removed", ev.ServerName)
	}
	if ev.User.IPAddress != "{{auto}}" {
		t.Errorf("User.IPAddress = %q", ev.User.IPAddress)
	}
	if len(ev.Breadcrumbs) != 1 || ev.Breadcrumbs[0].Data["url"] != "https://cdn.example/live.flv?[removed]" {
		t.Errorf("breadcrumbs = %+v", ev.Breadcrumbs)
	}
}

func TestHandlerLimitsEachCallSite(t *testing.T) {
	ft := setup(t, true)
	log := slog.New(Handler(slog.DiscardHandler))
	for range 3 {
		log.Error("loop")
	}
	if got := ft.taken(); len(got) != 1 {
		t.Fatalf("sent %d events from one call site, want 1", len(got))
	}
}

// Events sent at the same time carry the same breadcrumbs, so scrubbing one
// must not write to what the others are reading (RECORDER-2V).
func TestConcurrentErrorsShareBreadcrumbs(t *testing.T) {
	ft := setup(t, true)
	sentry.CurrentHub().Scope().ClearBreadcrumbs()
	t.Cleanup(func() { sentry.CurrentHub().Scope().ClearBreadcrumbs() })
	log := slog.New(Handler(slog.DiscardHandler))
	for i := range 50 {
		log.Info("crumb", "i", i, "url", "https://cdn.example/live.flv?token=abc", "cookie_count", 3)
	}

	const senders = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range senders {
		wg.Go(func() {
			<-start
			log.Error("failed", CauseKey, fmt.Sprint(i), "error", errors.New("boom"))
		})
	}
	close(start)
	wg.Wait()

	got := ft.taken()
	if len(got) != senders {
		t.Fatalf("sent %d events, want %d", len(got), senders)
	}
	for _, ev := range got {
		if len(ev.Breadcrumbs) != 50 {
			t.Fatalf("event has %d breadcrumbs, want 50", len(ev.Breadcrumbs))
		}
		for _, b := range ev.Breadcrumbs {
			if b.Data["url"] != "https://cdn.example/live.flv?[removed]" || b.Data["cookie_count"] != removed {
				t.Fatalf("breadcrumb data = %v, want it scrubbed", b.Data)
			}
		}
	}
}

func TestHandlerGroupsByCause(t *testing.T) {
	ft := setup(t, true)
	log := slog.New(Handler(slog.DiscardHandler))
	for _, cause := range []string{"nothing-recorded", "part-init", "nothing-recorded"} {
		log.Error("Session failed", "error", errors.New("x"), CauseKey, cause)
	}
	got := ft.taken()
	if len(got) != 2 {
		t.Fatalf("sent %d events, want one per cause", len(got))
	}
	for i, cause := range []string{"nothing-recorded", "part-init"} {
		ev := got[i]
		if ev.Tags[CauseKey] != cause || !slices.Equal(ev.Fingerprint, []string{"{{ default }}", cause}) {
			t.Errorf("event %d: tag %q, fingerprint %v, want cause %q", i, ev.Tags[CauseKey], ev.Fingerprint, cause)
		}
	}
}

func TestBugReportSentWhileErrorReportsOff(t *testing.T) {
	ft := setup(t, false)
	id, err := SendBugReport(BugReport{
		Message:   "Recording stops\nafter an hour. Mail me at jane@example.com",
		Component: "app",
		ClientID:  "UABC",
		Extra:     map[string]string{"app_version": "0.0.20"},
		Logs:      []Attachment{{Name: "daemon.log", Data: []byte("x")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := ft.taken()
	if len(got) != 1 {
		t.Fatalf("sent %d events, want 1", len(got))
	}
	ev := got[0]
	if string(ev.EventID) != id {
		t.Errorf("event ID %q, returned %q", ev.EventID, id)
	}
	if ev.Message != "Bug report: Recording stops" || ev.User.ID != "UABC" {
		t.Errorf("message %q, user %q", ev.Message, ev.User.ID)
	}
	if d := ev.Contexts["bug_report"]["description"]; !strings.Contains(d.(string), "[email]") {
		t.Errorf("description = %q, want the email removed", d)
	}
	if len(ev.Attachments) != 1 || ev.Fingerprint[1] != id {
		t.Errorf("attachments %d, fingerprint %v", len(ev.Attachments), ev.Fingerprint)
	}
}

func TestBugReportUnavailableWithoutClient(t *testing.T) {
	if _, err := SendBugReport(BugReport{Message: "x"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestClientDSN(t *testing.T) {
	t.Setenv(DSNEnv, "off")
	if key, _ := clientDSN(); key != "" {
		t.Errorf("off: key %q", key)
	}
	t.Setenv(DSNEnv, "https://k@h/2")
	if key, env := clientDSN(); key != "https://k@h/2" || env != "development" {
		t.Errorf("override: %q %q", key, env)
	}
	os.Unsetenv(DSNEnv)
	if key, _ := clientDSN(); key != "" {
		t.Errorf("devel build without override: key %q", key)
	}
}

func TestScrubStringWindowsHome(t *testing.T) {
	setHome(`C:\Users\Jane`)
	t.Cleanup(func() { setHome("") })
	in := `open C:\Users\Jane\Videos\a.flv; path="C:\\Users\\Jane\\Videos" eyJa.eyJb.c`
	want := `open ~\Videos\a.flv; path="~\\Videos" [removed]`
	if got := scrubString(in); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

const sampleCrash = `panic: runtime error: index out of range [3] with length 3

goroutine 42 [running]:
github.com/vodlabs-io/recorder/internal/session.(*Worker).run(0x14000123456)
	/Users/jane/src/recorder/internal/session/worker.go:120 +0x1f4
created by github.com/vodlabs-io/recorder/internal/session.Start in goroutine 1
	/Users/jane/src/recorder/internal/session/registry.go:80 +0x88

goroutine 1 [select]:
main.main()
`

func TestCrashSummary(t *testing.T) {
	title, frame := crashSummary(sampleCrash)
	if title != "panic: runtime error: index out of range [3] with length 3" {
		t.Errorf("title = %q", title)
	}
	if frame != "github.com/vodlabs-io/recorder/internal/session.(*Worker).run" {
		t.Errorf("frame = %q", frame)
	}
	if g := firstGoroutine(sampleCrash); strings.Contains(g, "main.main") || !strings.Contains(g, "worker.go:120") {
		t.Errorf("firstGoroutine = %q", g)
	}
}

func TestWatchCrashesReportsPreviousRun(t *testing.T) {
	ft := setup(t, true)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, CrashFile), []byte(sampleCrash), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WatchCrashes(dir); err != nil {
		t.Fatal(err)
	}
	got := ft.taken()
	if len(got) != 1 || got[0].Level != sentry.LevelFatal {
		t.Fatalf("events = %+v", got)
	}
	if a := got[0].Attachments; len(a) != 1 || strings.Contains(string(a[0].Payload), "/Users/jane") {
		t.Errorf("crash attachment not scrubbed: %+v", a)
	}
	if _, err := os.Stat(filepath.Join(dir, CrashFilePrev)); err != nil {
		t.Errorf("previous crash not kept: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, CrashFile)); len(b) != 0 {
		t.Errorf("crash file not reset: %q", b)
	}
}

func TestLogTails(t *testing.T) {
	setHome("/Users/jane")
	t.Cleanup(func() { setHome("") })
	dir := t.TempDir()
	long := strings.Repeat("old line\n", maxLogTailBytes/9+10) + "level=ERROR path=/Users/jane/x\n"
	files := map[string]string{
		"daemon.log": long,
		"daemon-2026-10-30T07-55-32.123-size.log":   "rotated",
		"daemon-2026-10-30T07-55-32.123-size_1.log": "rotated",
		"cloud-2026-11-21T05-41-25.750-time.log":    "rotated",
		"cloud-2026-11-21T05-41-25.750-size.log.gz": "rotated",
		"desktop.prev.log":                          "prev",
		"notes.txt":                                 "not a log",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := LogTails(dir, dir)
	if len(got) != 2 || got[0].Name != "daemon.log" || got[1].Name != "desktop.prev.log" {
		t.Fatalf("attachments = %v", names(got))
	}
	d := string(got[0].Data)
	if len(d) > maxLogTailBytes || !strings.HasPrefix(d, "old line\n") || !strings.HasSuffix(d, "path=~/x\n") {
		t.Errorf("tail starts %q, ends %q, %d bytes", d[:20], d[len(d)-20:], len(d))
	}
}

// The rotator's own backups must be skipped, whatever it names them.
func TestLogTailsSkipsRotatorBackups(t *testing.T) {
	dir := t.TempDir()
	l := &timberjack.Logger{Filename: filepath.Join(dir, "daemon.log"), MaxBackups: 20, LocalTime: true}
	for _, reason := range []string{"", "", "manual check"} {
		if _, err := l.Write([]byte("line\n")); err != nil {
			t.Fatal(err)
		}
		if err := l.RotateWithReason(reason); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.Write([]byte("current\n")); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("rotator left %d files, want 4", len(entries))
	}
	got := LogTails(dir)
	if len(got) != 1 || got[0].Name != "daemon.log" || string(got[0].Data) != "current\n" {
		t.Fatalf("attachments = %v", names(got))
	}
}

// Backups that sort first and would fill the budget must not crowd out the
// current logs, and every current log gets a tail even when they alone exceed
// the budget.
func TestLogTailsBudget(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("log line\n", maxLogTailBytes*3/2/9)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 10 {
		write(fmt.Sprintf("cloud-2026-11-%02dT05-41-25.750-size.log", i+1), big)
	}
	current := []string{
		"cloud.log", "crash.log", "daemon.log", "desktop.log", "desktop.prev.log",
		"processing.log", "scraper.log", "session.log", "vlrecd-stderr.log", "vlrecd-stderr.prev.log",
	}
	for _, name := range current {
		write(name, big)
	}
	write("crash.log", "panic: boom\n")

	got := LogTails(dir)
	if n := names(got); !slices.Equal(n, current) {
		t.Fatalf("attachments = %v, want %v", n, current)
	}
	total := 0
	for _, a := range got {
		total += len(a.Data)
		if len(a.Data) > maxLogTailBytes {
			t.Errorf("%s: %d bytes, over the per-file limit", a.Name, len(a.Data))
		}
	}
	if total > maxLogBytes {
		t.Errorf("attached %d bytes, over the %d budget", total, maxLogBytes)
	}
	if string(got[1].Data) != "panic: boom\n" {
		t.Errorf("crash.log = %q", got[1].Data)
	}
}

func names(as []Attachment) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.Name)
	}
	return out
}
