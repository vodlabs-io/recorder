package cloud

import (
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
)

// A served subject is subscribed on every connection the client opens, says
// so through ready with that connection's ID, answers over the current one,
// and stops when told to.
func TestServeFollowsConnections(t *testing.T) {
	srv, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatalf("nats server: %v", err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats server not ready")
	}
	t.Cleanup(srv.Shutdown)
	log, err := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "off", Level: "error"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{logger: log, ResubscribeCh: make(chan struct{}, 1)}

	service, err := nats.Connect(srv.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	readies := make(chan uint64, 4)
	got := make(chan Inbound, 4)

	if err := c.Publish("x", nil); err != ErrNotConnected {
		t.Fatalf("publish with no connection: %v", err)
	}
	// Served with no connection: a subscription cycle is asked for.
	stop := c.Serve("share.work", func(in Inbound) { got <- in }, func(conn uint64) { readies <- conn })
	select {
	case <-c.ResubscribeCh:
	default:
		t.Fatal("serving didn't ask for a connection")
	}
	if !c.holding() {
		t.Fatal("not holding the connection")
	}

	connect := func() *nats.Conn {
		t.Helper()
		nc, err := nats.Connect(srv.ClientURL())
		if err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		c.nc = nc
		c.mu.Unlock()
		c.attachServed(nc)
		return nc
	}
	expectReady := func(nc *nats.Conn) {
		t.Helper()
		want, _ := nc.GetClientID()
		select {
		case conn := <-readies:
			if conn != want {
				t.Fatalf("ready with connection %d, want %d", conn, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no ready")
		}
	}
	request := func() {
		t.Helper()
		inbox := nats.NewInbox()
		sub, _ := service.SubscribeSync(inbox)
		defer sub.Unsubscribe()
		if err := service.PublishRequest("share.work", inbox, []byte("job")); err != nil {
			t.Fatal(err)
		}
		select {
		case in := <-got:
			if in.Reply != inbox || string(in.Data) != "job" {
				t.Fatalf("inbound: %+v", in)
			}
			if err := c.Publish(in.Reply, []byte("ok")); err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing served")
		}
		if m, err := sub.NextMsg(5 * time.Second); err != nil || string(m.Data) != "ok" {
			t.Fatalf("answer: %v %v", m, err)
		}
	}

	first := connect()
	expectReady(first)
	request()
	// Attaching again to the same connection changes nothing.
	c.attachServed(first)
	select {
	case <-readies:
		t.Fatal("ready twice on one connection")
	default:
	}

	// A resubscribe replaces the connection: served again, announced again.
	first.Close()
	second := connect()
	expectReady(second)
	request()

	// A reconnect of the same connection is announced too.
	c.announceServed(second)
	expectReady(second)

	stop()
	stop() // twice is fine
	if c.holding() {
		t.Fatal("still holding after stop")
	}
	select {
	case <-c.ResubscribeCh:
	default:
		t.Fatal("stopping didn't let the connection go")
	}
	// The server has dropped the subscription once it answers a flush.
	if err := second.Flush(); err != nil {
		t.Fatal(err)
	}
	inbox := nats.NewInbox()
	sub, _ := service.SubscribeSync(inbox)
	if err := service.PublishRequest("share.work", inbox, []byte("job")); err != nil {
		t.Fatal(err)
	}
	if m, err := sub.NextMsg(2 * time.Second); err != nats.ErrNoResponders && (err != nil || m.Header.Get("Status") != "503") {
		t.Fatalf("still served after stop: %v %v", m, err)
	}
}
