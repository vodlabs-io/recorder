package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nkeys"

	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

// subscribeCloud is a stand-in for the cloud: a subscribe endpoint that can be
// told to refuse, and the NATS side with the consumer a subscription reads.
type subscribeCloud struct {
	js     jetstream.JetStream
	refuse atomic.Bool
}

func (s *subscribeCloud) announce(t *testing.T, username string, status streamer.LiveStatus) {
	t.Helper()
	data, err := json.Marshal(streamer.StreamerState{StreamerRef: ref("twitch", username), Status: status})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.js.Publish(context.Background(), "notify.streamers.twitch."+username, data); err != nil {
		t.Fatalf("publish: %v", err)
	}
}

// newSubscribeCloud starts the stand-in and returns a client pointed at it,
// with streamersTOML as its config.
func newSubscribeCloud(t *testing.T, streamersTOML string) (*subscribeCloud, *Client, string) {
	t.Helper()
	srv, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		JetStream: true, StoreDir: t.TempDir(),
		Websocket: server.WebsocketOpts{Host: "127.0.0.1", Port: -1, NoTLS: true},
	})
	if err != nil {
		t.Fatalf("nats server: %v", err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats server not ready")
	}
	t.Cleanup(srv.Shutdown)
	// The cloud exposes the JetStream API under its own prefix.
	if err := srv.GlobalAccount().AddMapping("JS.SVC.>", "$JS.API.>"); err != nil {
		t.Fatalf("mapping: %v", err)
	}
	nc, err := nats.Connect(srv.ClientURL())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(nc.Close)
	cloud := &subscribeCloud{}
	if cloud.js, err = jetstream.New(nc); err != nil {
		t.Fatalf("jetstream: %v", err)
	}
	ctx := context.Background()
	stream, err := cloud.js.CreateStream(ctx, jetstream.StreamConfig{
		Name: "NOTIFICATIONS", Subjects: []string{"notify.streamers.>"},
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cloud.refuse.Load() {
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		var req subscribeRequest
		json.NewDecoder(r.Body).Decode(&req)
		if _, err := stream.CreateOrUpdateConsumer(r.Context(), jetstream.ConsumerConfig{
			Name: "client", AckPolicy: jetstream.AckExplicitPolicy, DeliverPolicy: jetstream.DeliverNewPolicy,
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(subscribeResponse{
			UserJWT:      "jwt",
			ExpiresAt:    time.Now().Add(30 * 24 * time.Hour).Unix(),
			ConsumerName: "client",
			StreamerIDs:  req.StreamerIDs,
		})
	}))
	t.Cleanup(api.Close)
	prevAPI, prevNATS := apiBaseURL, natsEndpoint
	apiBaseURL, natsEndpoint = api.URL, srv.WebsocketURL()
	t.Cleanup(func() { apiBaseURL, natsEndpoint = prevAPI, prevNATS })

	c, path := diffClient(t, streamersTOML)
	_, kv := newTestKV(t)
	c.kv, c.store = kv, vlstate.NewStore(kv)
	c.httpClient = api.Client()
	c.scraperConfig = vlconfig.ScraperConfig{Logger: vlconfig.LoggerConfig{Mode: "off", Level: "error"}}
	kp, _ := nkeys.CreateUser()
	seed, _ := kp.Seed()
	c.nkeySeed = string(seed)
	t.Cleanup(c.closeSubscription)
	return cloud, c, path
}

func expectUpdate(t *testing.T, c *Client, username string, status streamer.LiveStatus) {
	t.Helper()
	select {
	case str := <-c.StreamerCh:
		if str.Username != username || str.Status != status {
			t.Fatalf("update = %s %s, want %s %s", str.Username, str.Status, username, status)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no update for %s", username)
	}
}

// A refused subscribe leaves the subscription before it in service: updates
// arrive over the same connection and checks aren't held back.
func TestRefusedSubscribeKeepsTheSubscription(t *testing.T) {
	cloud, c, _ := newSubscribeCloud(t, "[streamers]\ntwitch = [\"alice\"]\n")
	ctx := context.Background()
	if err := c.newSubscription(ctx); err != nil {
		t.Fatalf("first subscribe: %v", err)
	}
	cloud.announce(t, "alice", streamer.StatusOffline)
	expectUpdate(t, c, "alice", streamer.StatusOffline)
	conn := c.nc

	cloud.refuse.Store(true)
	if err := c.newSubscription(ctx); err == nil {
		t.Fatal("a refused subscribe reported success")
	}
	c.mu.RLock()
	subscribed := c.isSubscribed
	c.mu.RUnlock()
	if !subscribed || c.nc != conn || !conn.IsConnected() {
		t.Fatalf("subscribed %v, same connection %v, connected %v; want the subscription kept",
			subscribed, c.nc == conn, conn.IsConnected())
	}
	cloud.announce(t, "alice", streamer.StatusOffline)
	expectUpdate(t, c, "alice", streamer.StatusOffline)

	// Once granted, the new subscription takes over from the old one.
	cloud.refuse.Store(false)
	if err := c.newSubscription(ctx); err != nil {
		t.Fatalf("third subscribe: %v", err)
	}
	if c.nc == conn || !conn.IsClosed() {
		t.Fatal("the old connection outlived the subscription that replaced it")
	}
	cloud.announce(t, "alice", streamer.StatusOffline)
	expectUpdate(t, c, "alice", streamer.StatusOffline)
}

// A streamer removed from the config is let go at once, although the
// subscription kept after a refusal still covers it. A recording already
// running still hears how its stream does.
func TestRefusedSubscribeIgnoresRemovedStreamer(t *testing.T) {
	cloud, c, path := newSubscribeCloud(t, "[streamers]\ntwitch = [\"alice\", \"bob\"]\n")
	ctx := context.Background()
	if err := c.newSubscription(ctx); err != nil {
		t.Fatalf("first subscribe: %v", err)
	}

	cloud.refuse.Store(true)
	rewriteStreamers(t, c, path, "[streamers]\ntwitch = [\"alice\"]\n")
	if err := c.newSubscription(ctx); err == nil {
		t.Fatal("a refused subscribe reported success")
	}
	cloud.announce(t, "bob", streamer.StatusOffline)
	cloud.announce(t, "alice", streamer.StatusOffline)
	expectUpdate(t, c, "alice", streamer.StatusOffline)

	active := func(key streamer.StreamerKey) bool { return key.Username == "bob" }
	c.sessionActive.Store(&active)
	cloud.announce(t, "bob", streamer.StatusOffline)
	expectUpdate(t, c, "bob", streamer.StatusOffline)
}

// The spacing between subscribes holds at the cloud's end, however long the
// one before took to get there.
func TestSubscribesAreSpacedFromTheAnswer(t *testing.T) {
	const slow = 500 * time.Millisecond
	var mu sync.Mutex
	var arrived []time.Time
	second := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		first := len(arrived) == 0
		mu.Unlock()
		if first {
			time.Sleep(slow) // on its way
		}
		mu.Lock()
		arrived = append(arrived, time.Now())
		n := len(arrived)
		mu.Unlock()
		json.NewEncoder(w).Encode(subscribeResponse{ExpiresAt: time.Now().Add(time.Hour).Unix()})
		if n == 2 {
			close(second)
		}
	}))
	defer srv.Close()
	prevAPI := apiBaseURL
	apiBaseURL = srv.URL
	defer func() { apiBaseURL = prevAPI }()

	c, _ := diffClient(t, "[streamers]\ntwitch = [\"alice\"]\n")
	_, kv := newTestKV(t)
	c.kv, c.store = kv, vlstate.NewStore(kv)
	c.httpClient = srv.Client()
	kp, _ := nkeys.CreateUser()
	seed, _ := kp.Seed()
	c.nkeySeed = string(seed)

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { c.handleSubscription(ctx); close(stopped) }()
	defer func() { cancel(); <-stopped }()
	c.waitInitialSub()
	c.triggerResubscribe()
	select {
	case <-second:
	case <-time.After(10 * time.Second):
		t.Fatal("no second subscribe")
	}
	mu.Lock()
	defer mu.Unlock()
	if gap := arrived[1].Sub(arrived[0]); gap < subscribeMinInterval {
		t.Fatalf("subscribes arrived %v apart, want at least %v", gap, subscribeMinInterval)
	}
}
