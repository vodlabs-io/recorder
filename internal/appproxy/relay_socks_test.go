package appproxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// socksVia opens a SOCKS5 tunnel to target through the relay, signing in with
// key when it isn't empty.
func socksVia(t *testing.T, relay, key, target string) (net.Conn, error) {
	t.Helper()
	c, err := net.Dial("tcp", relay)
	if err != nil {
		t.Fatal(err)
	}
	user := ""
	if key != "" {
		user = "recorder"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := socksConnect(ctx, c, user, key, target); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// asThisUser makes the relay's same-user check answer err.
func asThisUser(t *testing.T, err error) {
	t.Helper()
	prev := peerIsThisUser
	peerIsThisUser = func(net.Conn) error { return err }
	t.Cleanup(func() { peerIsThisUser = prev })
}

func getHello(t *testing.T, c net.Conn) {
	t.Helper()
	defer c.Close()
	io.WriteString(c, "GET / HTTP/1.1\r\nHost: downloads.invalid\r\nConnection: close\r\n\r\n")
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	if string(body) != "hello" {
		t.Fatalf("body %q", body)
	}
}

func TestRelaySOCKSTunnelsThroughTheProxy(t *testing.T) {
	off(t)
	srv, conns := target(t)
	proxy := newSOCKSServer(t, "alice", "secret")
	proxy.hosts["downloads.invalid"] = srv.Listener.Addr().String()
	Apply(proxy.settings(), nil)
	relay, key := startRelay(t)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	dest := "downloads.invalid:" + port

	// With the key.
	asThisUser(t, errors.New("another user"))
	c, err := socksVia(t, relay, key, dest)
	if err != nil {
		t.Fatal(err)
	}
	getHello(t, c)

	// Without one, from a program this user runs.
	asThisUser(t, nil)
	c, err = socksVia(t, relay, "", dest)
	if err != nil {
		t.Fatal(err)
	}
	getHello(t, c)

	if got := proxy.destinations(); len(got) != 2 || got[0] != dest || got[1] != dest {
		t.Fatalf("proxy asked for %v", got)
	}
	if conns.Load() != 2 {
		t.Fatalf("target connections %d", conns.Load())
	}
}

func TestRelaySOCKSRefuses(t *testing.T) {
	off(t)
	proxy := newSOCKSServer(t, "alice", "secret")
	Apply(proxy.settings(), nil)
	relay, key := startRelay(t)
	wantReply := func(err error, code byte) bool {
		var re *ReplyError
		return errors.As(err, &re) && re.Code == code
	}

	asThisUser(t, errors.New("another user"))
	if _, err := socksVia(t, relay, "", "example.com:443"); !errors.Is(err, ErrAuthRequired) {
		t.Errorf("another user, no key: %v", err)
	}
	if _, err := socksVia(t, relay, strings.Repeat("0", len(key)), "example.com:443"); !errors.Is(err, ErrAuthRejected) {
		t.Errorf("wrong key: %v", err)
	}
	for _, dest := range []string{"127.0.0.1:4222", "localhost:4222", "[::1]:4222", "[::ffff:127.0.0.1]:4222"} {
		if _, err := socksVia(t, relay, key, dest); !wantReply(err, socksNotAllowed) {
			t.Errorf("loopback %s: %v", dest, err)
		}
	}
	// The proxy's own refusal is passed on.
	if _, err := socksVia(t, relay, key, "unknown.invalid:443"); !wantReply(err, 0x04) {
		t.Errorf("unreachable: %v", err)
	}
	if n := len(proxy.destinations()); n != 1 {
		t.Errorf("the proxy was asked %d times, want once", n)
	}

	// Only CONNECT: BIND is refused.
	c, _ := net.Dial("tcp", relay)
	defer c.Close()
	c.Write([]byte{5, 1, 2})
	c.Write(append([]byte{1, 8}, "recorder"...))
	c.Write(append([]byte{byte(len(key))}, key...))
	c.Write([]byte{5, 2, 0, 1, 93, 184, 216, 34, 1, 187})
	// The method, the sign-in's answer, then the reply.
	var ans [14]byte
	if _, err := io.ReadFull(c, ans[:]); err != nil || ans[5] != socksNoCommand {
		t.Errorf("BIND: % x %v", ans, err)
	}

	// A wrong proxy password is a failure, never a direct try.
	wrong := proxy.settings()
	wrong.Password = "nope"
	Apply(wrong, nil)
	if _, err := socksVia(t, relay, key, "example.com:443"); !wantReply(err, socksFailure) {
		t.Errorf("wrong password: %v", err)
	}
}
