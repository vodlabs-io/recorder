package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nkeys"

	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

// TestHeldEntryKeepsItsRow subscribes with one entry the cloud has no room
// for. Its row stays, marked not watched with the cloud's reason, through a
// config reload, and loses the mark once a later cycle takes it.
func TestHeldEntryKeepsItsRow(t *testing.T) {
	var full atomic.Bool
	full.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := subscribeResponse{
			UserJWT:     "jwt",
			ExpiresAt:   time.Now().Add(time.Hour).Unix(),
			StreamerIDs: streamer.StreamerRefs{ref("twitch", "a")},
		}
		if full.Load() {
			resp.Rejected = []subscribeRejection{{
				Platform: "twitch", Username: "full",
				Error: codeOverCapacity, Message: "Over the limit of 1 streamer.",
			}}
		} else {
			resp.StreamerIDs = append(resp.StreamerIDs, ref("twitch", "full"))
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	prevAPI := apiBaseURL
	apiBaseURL = srv.URL
	defer func() { apiBaseURL = prevAPI }()

	c, _ := diffClient(t, "[streamers]\ntwitch = [\"a\", \"full\"]\n")
	_, kv := newTestKV(t)
	c.kv, c.store = kv, vlstate.NewStore(kv)
	c.httpClient = srv.Client()
	kp, _ := nkeys.CreateUser()
	seed, _ := kp.Seed()
	c.nkeySeed = string(seed)
	ctx := context.Background()

	doc := func(name string) vlstate.StreamerDoc {
		t.Helper()
		d, err := vlstate.GetStreamerDoc(ctx, kv, ref("twitch", name).StreamerKey)
		if err != nil {
			t.Fatalf("doc %s: %v", name, err)
		}
		return d
	}

	// The cycle fails at the NATS connect, after it has read the reply; the
	// second reconcile it would run next is run here.
	_ = c.newSubscription(ctx)
	c.subscriptions.Store(streamer.StreamerRefs{ref("twitch", "a")})
	c.reconcileDocs(ctx, streamer.StreamerRefs{ref("twitch", "a")})
	if d := doc("full"); d.Activity != "not_watched" || d.NotWatched != "Over the limit of 1 streamer." {
		t.Fatalf("held row = %q / %q, want not_watched with the cloud's reason", d.Activity, d.NotWatched)
	}
	if d := doc("a"); d.Activity != "monitoring" || d.NotWatched != "" {
		t.Fatalf("subscribed row = %q / %q, want monitoring", d.Activity, d.NotWatched)
	}

	if err := c.reloadConfig(ctx); err != nil {
		t.Fatalf("reloadConfig: %v", err)
	}
	if d := doc("full"); d.Activity != "not_watched" {
		t.Fatalf("held row after reload = %q, want not_watched", d.Activity)
	}

	full.Store(false)
	_ = c.newSubscription(ctx)
	both := streamer.StreamerRefs{ref("twitch", "a"), ref("twitch", "full")}
	c.reconcileDocs(ctx, both)
	if d := doc("full"); d.Activity != "monitoring" || d.NotWatched != "" {
		t.Fatalf("row once taken = %q / %q, want monitoring", d.Activity, d.NotWatched)
	}
}

// TestHeldEntriesPicksRoomAndQuota keeps only the codes that hold an entry
// without deleting it, and only those naming a streamer.
func TestHeldEntriesPicksRoomAndQuota(t *testing.T) {
	got := heldEntries([]subscribeRejection{
		{Platform: "twitch", Username: "room", Error: codeOverCapacity},
		{Platform: "kick", Username: "quota", Error: codeDailyCapReached, Message: "Try tomorrow."},
		{Platform: "twitch", Username: "gone", Error: codeNotFound},
		{Platform: "twitch", Username: "down", Error: codeUnavailable},
		{URL: "https://example.com/x", Error: codeOverCapacity},
	})
	if len(got) != 2 || got[0].ID.String() != "twitch.room" || got[1].Reason != "Try tomorrow." || got[0].Reason == "" {
		t.Fatalf("heldEntries = %+v", got)
	}
}
