package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/vodlabs-io/recorder/internal/streamer"
)

// Removing the last streamer empties the subscription the cloud holds. It kept
// the last list otherwise, and refused every later add as over the limit.
func TestRemovingEveryStreamerReleasesTheSubscription(t *testing.T) {
	_, c, path := newSubscribeCloud(t, "[streamers]\ntwitch = [\"alice\", \"bob\"]\n")
	inner := apiBaseURL
	var asked []int // how many streamers each subscribe named
	refuse := false
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subscribeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.StreamerIDs == nil {
			t.Errorf("subscribe body: streamer_ids %v, %v; want a list", req.StreamerIDs, err)
		}
		asked = append(asked, len(req.StreamerIDs))
		if refuse {
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		body, _ := json.Marshal(req)
		resp, err := forward(r.Context(), inner+r.URL.Path, body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		resp.SubscriptionID = "sub"
		json.NewEncoder(w).Encode(resp)
	}))
	defer proxy.Close()
	apiBaseURL = proxy.URL

	ctx := context.Background()
	cycle := func(streamers string, want ...int) {
		t.Helper()
		rewriteStreamers(t, c, path, streamers)
		asked = nil
		if err := c.newSubscription(ctx); err != nil {
			t.Fatalf("newSubscription: %v", err)
		}
		if !slices.Equal(asked, want) {
			t.Fatalf("subscribes named %v streamers, want %v", asked, want)
		}
	}
	subscribed := func() bool {
		c.mu.RLock()
		defer c.mu.RUnlock()
		return c.isSubscribed
	}

	// Nothing to release before anything was subscribed.
	cycle("")
	cycle("[streamers]\ntwitch = [\"alice\", \"bob\"]\n", 2)
	if !subscribed() {
		t.Fatal("not subscribed after subscribing to two streamers")
	}

	// A refused release fails nothing, and is tried again on the next cycle.
	refuse = true
	cycle("", 0)
	refuse = false
	cycle("", 0)
	if subscribed() || c.nc != nil && c.nc.IsConnected() {
		t.Fatal("still subscribed with no one to track")
	}
	if ids, _ := c.subscriptions.Load().(streamer.StreamerRefs); len(ids) != 0 {
		t.Fatalf("subscriptions = %v, want none", ids)
	}
	cycle("") // released once

	cycle("[streamers]\ntwitch = [\"alice\"]\n", 1)
	if !subscribed() {
		t.Fatal("not subscribed after tracking a streamer again")
	}
}

// forward passes a subscribe on to the stand-in cloud behind the test's own.
func forward(ctx context.Context, url string, body []byte) (subscribeResponse, error) {
	var out subscribeResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	return out, json.NewDecoder(resp.Body).Decode(&out)
}
