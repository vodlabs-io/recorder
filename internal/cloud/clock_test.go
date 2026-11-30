package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nkeys"

	"github.com/vodlabs-io/recorder/internal/streamer"
)

// refusal is a reply the way the service sends one for a stale X-Timestamp:
// a plain-text 401, dated by the service's own clock.
func refusal(status int, serviceNow time.Time) *http.Response {
	h := make(http.Header)
	if !serviceNow.IsZero() {
		h.Set("Date", serviceNow.UTC().Format(http.TimeFormat))
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: h}
}

func TestRefusedForClock(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		resp *http.Response
		want time.Duration
	}{
		{"clock fast", refusal(http.StatusUnauthorized, now.Add(-10*time.Hour)), 10 * time.Hour},
		{"clock slow", refusal(http.StatusUnauthorized, now.Add(3*time.Hour)), 3 * time.Hour},
		{"within the limit", refusal(http.StatusUnauthorized, now.Add(-10*time.Second)), 0},
		{"no Date header", refusal(http.StatusUnauthorized, time.Time{}), 0},
		{"accepted despite the gap", refusal(http.StatusOK, now.Add(-10*time.Hour)), 0},
		{"other refusal", refusal(http.StatusForbidden, now.Add(-10*time.Hour)), 0},
		{"no reply", nil, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := refusedForClock(tc.resp, now)
			// The Date header carries whole seconds.
			if (got - tc.want).Abs() > time.Second {
				t.Errorf("refusedForClock = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDescribeSkew(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{time.Second, "1 second"},
		{54 * time.Second, "54 seconds"},
		{3*time.Minute + 10*time.Second, "3 minutes"},
		{59*time.Minute + 40*time.Second, "1 hour"},
		{10*time.Hour + 21*time.Minute + 54*time.Second, "10 hours 22 minutes"},
		{-(10*time.Hour + 21*time.Minute + 54*time.Second), "10 hours 22 minutes"},
		{2 * time.Hour, "2 hours"},
		{26*time.Hour + 10*time.Minute, "1 day 2 hours"},
		{72 * time.Hour, "3 days"},
	}
	for _, tc := range cases {
		if got := describeSkew(tc.d); got != tc.want {
			t.Errorf("describeSkew(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

// A refusal for the clock is published for the app to show, survives the
// other publishers carrying the state forward, and clears on the next call
// the service accepts.
func TestNoteClockPublishesAndClears(t *testing.T) {
	ctx := context.Background()
	c := testClient(t)

	c.noteClock(ctx, refusal(http.StatusUnauthorized, time.Now().Add(-2*time.Hour)))
	st := c.serviceState.Load()
	if st == nil {
		t.Fatal("no service state published for a refused clock")
	}
	if got := time.Duration(st.ClockSkewSec) * time.Second; (got - 2*time.Hour).Abs() > 2*time.Second {
		t.Fatalf("ClockSkewSec = %d, want about %d", st.ClockSkewSec, int64(2*time.Hour/time.Second))
	}
	if !st.Reachable {
		t.Error("a service that answered was published as unreachable")
	}

	// The subscription handler's verdicts carry the clock forward.
	c.publishServiceState(ctx, true, "")
	c.publishSubscribeState(ctx, errors.New("refused"), time.Now().Add(time.Minute))
	if c.serviceState.Load().ClockSkewSec == 0 {
		t.Fatal("another publisher dropped the clock warning")
	}

	// Noting the clock leaves the connection's own verdict alone.
	c.publishServiceState(ctx, false, "dropped")
	c.noteClock(ctx, refusal(http.StatusUnauthorized, time.Now().Add(-3*time.Hour)))
	if st := c.serviceState.Load(); st.Reachable || st.Error != "dropped" {
		t.Errorf("state = %+v, want the outage kept", st)
	}

	// A refusal for some other reason says nothing about the clock.
	c.noteClock(ctx, refusal(http.StatusForbidden, time.Now()))
	if c.serviceState.Load().ClockSkewSec == 0 {
		t.Error("a non-clock refusal cleared the clock warning")
	}

	c.noteClock(ctx, refusal(http.StatusOK, time.Now()))
	if got := c.serviceState.Load().ClockSkewSec; got != 0 {
		t.Errorf("ClockSkewSec = %d after an accepted call, want 0", got)
	}
}

// Nothing is published while the clock has never been a problem.
func TestNoteClockQuietWhenFine(t *testing.T) {
	c := testClient(t)
	c.noteClock(context.Background(), refusal(http.StatusOK, time.Now()))
	if st := c.serviceState.Load(); st != nil {
		t.Errorf("published %+v for a clock that was never off", st)
	}
}

func TestServiceStateClockJSON(t *testing.T) {
	b, err := json.Marshal(serviceState{Reachable: true, ClockSkewSec: 37314})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"clock_skew_sec":37314`) {
		t.Errorf("published %s, want clock_skew_sec", b)
	}
	b, err = json.Marshal(serviceState{Reachable: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "clock_skew_sec") {
		t.Errorf("published %s, want clock_skew_sec left out when the clock is fine", b)
	}
}

// signedClient is a client that can sign requests, pointed at srv.
func signedClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	key, err := nkeys.CreateUser()
	if err != nil {
		t.Fatalf("create user key: %v", err)
	}
	seed, err := key.Seed()
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	prev := apiBaseURL
	apiBaseURL = srv.URL
	t.Cleanup(func() { apiBaseURL = prev })
	c := testClient(t)
	c.nkeySeed = string(seed)
	c.httpClient = srv.Client()
	return c
}

// clockRefusingServer answers every request the way the service does for a
// clock skew hours off this machine's.
func clockRefusingServer(t *testing.T, skew time.Duration) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Now().Add(-skew).UTC().Format(http.TimeFormat))
		http.Error(w, "Timestamp expired or in future", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// An add the service refuses for the clock says so, rather than "could not
// check that right now (401 Unauthorized)", and is not a verdict on the
// streamer.
func TestResolveStreamerRefusedForClock(t *testing.T) {
	skew := 10*time.Hour + 21*time.Minute + 54*time.Second
	c := signedClient(t, clockRefusingServer(t, skew))

	_, err := c.ResolveStreamer(t.Context(), streamer.StreamerRef{URL: "https://app.ti.live/someone"})
	if err == nil {
		t.Fatal("ResolveStreamer succeeded against a refusing service")
	}
	if !strings.Contains(err.Error(), "clock is 10 hours 22 minutes off") {
		t.Errorf("error = %q, want it to name the clock", err)
	}
	var verdict interface{ Definitive() bool }
	if !errors.As(err, &verdict) || verdict.Definitive() {
		t.Errorf("error = %#v, want a non-definitive rejection", err)
	}
	if st := c.serviceState.Load(); st == nil || st.ClockSkewSec == 0 {
		t.Errorf("service state = %+v, want the clock warning published", st)
	}
}

// A heartbeat refused for the clock publishes the warning, and is retried
// within a minute so a fixed clock clears it quickly.
func TestHeartbeatRefusedForClock(t *testing.T) {
	c := signedClient(t, clockRefusingServer(t, 2*time.Hour))

	err := c.heartbeat(t.Context())
	var skewed *clockSkewError
	if !errors.As(err, &skewed) {
		t.Fatalf("heartbeat error = %v, want a clockSkewError", err)
	}
	if st := c.serviceState.Load(); st == nil || st.ClockSkewSec == 0 {
		t.Errorf("service state = %+v, want the clock warning published", st)
	}

	if got := heartbeatRetryAfter(err, heartbeatRetryMax); got != heartbeatClockRetry {
		t.Errorf("retry after a clock refusal = %v, want %v", got, heartbeatClockRetry)
	}
	if got := heartbeatRetryAfter(err, heartbeatRetryMin); got != heartbeatRetryMin {
		t.Errorf("first retry after a clock refusal = %v, want %v", got, heartbeatRetryMin)
	}
	other := fmt.Errorf("heartbeat failed: %s", "500 Internal Server Error")
	if got := heartbeatRetryAfter(other, heartbeatRetryMax); got != heartbeatRetryMax {
		t.Errorf("retry after another failure = %v, want the full backoff %v", got, heartbeatRetryMax)
	}
}
