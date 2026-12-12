package cloud

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
)

// TestApplyAuthedResultLogsHealthChanges checks that a signed-in check logs
// when it turns a login away or accepts it again, once per change, and never
// writes the login's cookies to the log.
func TestApplyAuthedResultLogsHealthChanges(t *testing.T) {
	keyring.MockInit() // in-process keyring — never touches the real OS keychain
	ctx := context.Background()

	cookies := platformauth.NewStore(
		platformauth.WithFilePath(filepath.Join(t.TempDir(), "cookies.json")),
	)
	if err := cookies.Set(platformauth.Session{
		Platform: "twitch",
		Cookies:  []platformauth.Cookie{{Name: "auth-token", Value: "s3cr3t-cookie-value"}},
		Healthy:  true,
	}); err != nil {
		t.Fatalf("seed cookie store: %v", err)
	}

	logDir := t.TempDir()
	logger, err := vllog.NewFileLogger(vlconfig.LoggerConfig{
		Mode: "file", Level: "info", Directory: logDir, FileName: "daemon.log",
	}, "daemon")
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	t.Cleanup(func() { _ = logger.Close() })

	nc, kv := newTestKV(t)
	c := &Client{cookies: cookies, kv: kv, localNC: nc, logger: logger}

	const (
		turnedAway = "Signed-in check turned the login away"
		accepted   = "Signed-in check accepted the login again"
	)
	check := func(platform, user string, status streamer.LiveStatus) {
		c.applyAuthedResult(ctx, streamer.StreamerState{
			StreamerRef: streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: platform, Username: user}},
			Status:      status,
		})
	}
	logLines := func(msg string) []string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(logDir, "daemon.log"))
		if err != nil && !os.IsNotExist(err) {
			t.Fatalf("read log: %v", err)
		}
		var lines []string
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.Contains(l, msg) {
				lines = append(lines, l)
			}
		}
		return lines
	}
	healthy := func() bool {
		t.Helper()
		sess, ok := cookies.Get("twitch")
		if !ok {
			t.Fatal("twitch login missing from the store")
		}
		return sess.Healthy
	}
	expect := func(step string, wantAway, wantAccepted int, wantHealthy bool) {
		t.Helper()
		if got := len(logLines(turnedAway)); got != wantAway {
			t.Fatalf("%s: %d turned-away lines, want %d", step, got, wantAway)
		}
		if got := len(logLines(accepted)); got != wantAccepted {
			t.Fatalf("%s: %d accepted lines, want %d", step, got, wantAccepted)
		}
		if got := healthy(); got != wantHealthy {
			t.Fatalf("%s: healthy = %v, want %v", step, got, wantHealthy)
		}
	}

	check("twitch", "alice", streamer.StatusLive)
	expect("live on a healthy login", 0, 0, true)

	check("twitch", "alice", streamer.StatusAuthRequired)
	expect("turned away", 1, 0, false)
	line := logLines(turnedAway)[0]
	for _, want := range []string{"level=INFO", "platform=twitch", "id=twitch.alice"} {
		if !strings.Contains(line, want) {
			t.Errorf("turned-away line missing %q: %s", want, line)
		}
	}

	check("twitch", "bob", streamer.StatusAuthRequired)
	expect("turned away again", 1, 0, false)

	check("twitch", "bob", streamer.StatusRestricted)
	expect("restricted", 1, 0, false)

	check("twitch", "bob", streamer.StatusLive)
	expect("accepted again", 1, 1, true)
	line = logLines(accepted)[0]
	for _, want := range []string{"level=INFO", "platform=twitch", "id=twitch.bob"} {
		if !strings.Contains(line, want) {
			t.Errorf("accepted line missing %q: %s", want, line)
		}
	}

	check("twitch", "alice", streamer.StatusLive)
	expect("live again", 1, 1, true)

	// A live-feed read that the platform refused names no streamer.
	check("twitch", "", streamer.StatusAuthRequired)
	expect("live feed refused", 2, 1, false)
	if line := logLines(turnedAway)[1]; strings.Contains(line, "id=") {
		t.Errorf("live-feed line names a streamer: %s", line)
	}

	// No login stored: nothing changes, nothing is logged.
	check("kick", "carol", streamer.StatusAuthRequired)
	expect("no login stored", 2, 1, false)

	raw, err := os.ReadFile(filepath.Join(logDir, "daemon.log"))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	for _, secret := range []string{"auth-token", "s3cr3t-cookie-value"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("log contains cookie %q:\n%s", secret, raw)
		}
	}
}
