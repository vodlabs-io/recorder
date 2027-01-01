package cloud

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/platformlogin"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
	"github.com/vodlabs-io/recorder/internal/vlstate"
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

	// The platform turning the account itself away marks it refused, not
	// expired, and a lapsed answer after it marks it expired.
	refusedLines := func() int { return len(logLines("found the platform refusing this account")) }
	c.applyAuthedResult(ctx, streamer.StreamerState{
		StreamerRef: streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "alice"}},
		Status:      streamer.StatusAuthRequired,
		AuthReason:  streamer.AuthReasonAccountRefused,
	})
	expect("refused", 2, 1, false)
	if sess, _ := cookies.Get("twitch"); !sess.Refused {
		t.Fatal("refused: login not marked refused")
	}
	if refusedLines() != 1 {
		t.Fatalf("refused: %d refusal lines, want 1", refusedLines())
	}
	check("twitch", "alice", streamer.StatusAuthRequired)
	expect("lapsed after refused", 3, 1, false)
	if sess, _ := cookies.Get("twitch"); sess.Refused {
		t.Fatal("lapsed after refused: login still marked refused")
	}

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

// TestBanShapedReplyMarksLoginRefused feeds the cloud's reply to a signed-in
// check that the platform answered as it does for a banned account through the
// path every such reply takes. The login ends refused, not expired, the
// Accounts doc says so, and no further signed-in lookup is spent on it. The
// same reply without its reason, as an older cloud sends it, still reads as
// expired.
func TestBanShapedReplyMarksLoginRefused(t *testing.T) {
	keyring.MockInit()
	ctx := context.Background()

	for _, tc := range []struct {
		name        string
		reply       string
		wantRefused bool
	}{
		{"with reason", `{"streamers":[{"platform":"bigo","username":"nilo","status":"auth_required","auth_reason":"account_refused","prev_status":"offline","streams":null,"headers":null,"live_metadata":{}}],"as_of":1}`, true},
		{"older cloud", `{"streamers":[{"platform":"bigo","username":"nilo","status":"auth_required","prev_status":"offline","streams":null,"headers":null,"live_metadata":{}}],"as_of":1}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cookies := platformauth.NewStore(
				platformauth.WithFilePath(filepath.Join(t.TempDir(), "cookies.json")),
			)
			if err := cookies.Set(platformauth.Session{
				Platform: "bigo",
				Cookies:  []platformauth.Cookie{{Name: "yyuid", Value: "1"}},
				Healthy:  true,
			}); err != nil {
				t.Fatalf("seed cookie store: %v", err)
			}
			logger, err := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "off", Level: "error"}, "test")
			if err != nil {
				t.Fatalf("logger: %v", err)
			}
			nc, kv := newTestKV(t)
			c := &Client{
				cookies:    cookies,
				kv:         kv,
				store:      vlstate.NewStore(kv),
				logger:     logger,
				localNC:    nc,
				StreamerCh: make(chan streamer.StreamerState, 1),
			}

			var resp streamersResponse
			if err := json.Unmarshal([]byte(tc.reply), &resp); err != nil {
				t.Fatalf("decode reply: %v", err)
			}
			c.handleFetchResult(ctx, resp.Streamers[0], kindAuthed)

			entry, err := kv.Get(ctx, platformlogin.Key("bigo"))
			if err != nil {
				t.Fatalf("account doc: %v", err)
			}
			var st platformauth.Status
			if err := json.Unmarshal(entry.Value(), &st); err != nil {
				t.Fatalf("decode account doc: %v", err)
			}
			if st.Healthy || st.Refused != tc.wantRefused {
				t.Fatalf("account doc healthy=%v refused=%v, want unhealthy, refused=%v", st.Healthy, st.Refused, tc.wantRefused)
			}
			if v := c.askSignedIn(resp.Streamers[0].StreamerRef, false); v != signInDeferred {
				t.Fatalf("signed-in lookup after the verdict = %v, want deferred", v)
			}
		})
	}
}
