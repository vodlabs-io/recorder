package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nats-io/nkeys"

	"github.com/vodlabs-io/recorder/internal/vlstate"
)

func TestDailyCapRetry(t *testing.T) {
	capped := []subscribeRejection{{Error: codeNotFound}, {Error: codeDailyCapReached}}
	for _, now := range []string{
		"2026-12-24T00:00:00Z",
		"2026-12-24T08:30:00Z",
		"2026-12-24T23:59:59Z",
		"2026-12-25T01:00:00+02:00", // still the 24th in UTC
	} {
		at, err := time.Parse(time.RFC3339, now)
		if err != nil {
			t.Fatal(err)
		}
		from := time.Date(2026, 12, 25, 0, 5, 0, 0, time.UTC)
		for range 50 {
			if got := dailyCapRetry(capped, at); got.Before(from) || !got.Before(from.Add(30*time.Minute)) {
				t.Fatalf("dailyCapRetry at %s = %s, want within 30 minutes of %s", now, got, from)
			}
		}
	}
	other := []subscribeRejection{{Error: codeOverCapacity}, {Error: codeNotFound}}
	for _, rejected := range [][]subscribeRejection{nil, other} {
		if got := dailyCapRetry(rejected, time.Now()); !got.IsZero() {
			t.Errorf("dailyCapRetry(%v) = %s, want never", rejected, got)
		}
	}
}

// Entries left out for the daily quota are asked for again once it has started
// over, and only until a cycle leaves none out.
func TestAsksAgainAfterDailyCap(t *testing.T) {
	code := codeDailyCapReached
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(subscribeResponse{
			UserJWT:   "jwt",
			ExpiresAt: time.Now().Add(time.Hour).Unix(),
			Rejected:  []subscribeRejection{{Platform: "twitch", Username: "new", Error: code}},
		})
	}))
	defer srv.Close()
	prevAPI := apiBaseURL
	apiBaseURL = srv.URL
	defer func() { apiBaseURL = prevAPI }()

	c, _ := diffClient(t, "[streamers]\ntwitch = [\"new\"]\n")
	_, kv := newTestKV(t)
	c.kv, c.store = kv, vlstate.NewStore(kv)
	c.httpClient = srv.Client()
	kp, _ := nkeys.CreateUser()
	seed, _ := kp.Seed()
	c.nkeySeed = string(seed)

	now := time.Now()
	if c.askAgainDue(now.Add(48 * time.Hour)) {
		t.Fatal("asks again before any entry was left out")
	}
	if err := c.newSubscription(context.Background()); err != nil {
		t.Fatalf("newSubscription: %v", err)
	}
	if c.askAgainDue(now) {
		t.Error("asks again the same day")
	}
	if !c.askAgainDue(now.Add(25 * time.Hour)) {
		t.Error("does not ask again the next day")
	}

	code = codeOverCapacity
	if err := c.newSubscription(context.Background()); err != nil {
		t.Fatalf("newSubscription: %v", err)
	}
	if c.askAgainDue(now.Add(25 * time.Hour)) {
		t.Error("still asks again once nothing is left out for the quota")
	}
}
