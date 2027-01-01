package appproxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// off restores the default route after a test.
func off(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { Apply(Settings{}, nil) })
}

// target serves "hello" and counts the connections it accepts.
func target(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var conns atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello")
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, &conns
}

func TestProxyPicksTheAppProxy(t *testing.T) {
	off(t)
	s := Settings{Enabled: true, Host: "proxy.example", Port: 1080, Username: "u@x", Password: "p:w/@%"}
	Apply(s, nil)

	req := httptest.NewRequest("GET", "https://example.com/", nil)
	got, err := Proxy(req)
	if err != nil {
		t.Fatal(err)
	}
	if got.Scheme != "socks5h" || got.Host != "proxy.example:1080" {
		t.Fatalf("proxy = %v", got)
	}
	if pw, _ := got.User.Password(); got.User.Username() != "u@x" || pw != "p:w/@%" {
		t.Fatalf("login = %v", got.User)
	}
	// The login survives the URL's string form, which net/http parses back.
	back, err := url.Parse(got.String())
	if err != nil {
		t.Fatal(err)
	}
	if pw, _ := back.User.Password(); pw != "p:w/@%" {
		t.Fatalf("password after round trip = %q", pw)
	}

	for _, h := range []string{"http://127.0.0.1:4222/", "http://localhost:8080/", "http://[::1]/", "http://app.localhost/", "ws://127.0.0.5/"} {
		u, _ := url.Parse(h)
		if p, err := ProxyFor(u); p != nil || err != nil {
			t.Errorf("%s: proxy %v, err %v; want direct", h, p, err)
		}
	}
	u, _ := url.Parse("wss://nats.example.com/")
	if p, err := ProxyFor(u); err != nil || p == nil || p.Host != "proxy.example:1080" {
		t.Errorf("wss: proxy %v, err %v", p, err)
	}
}

func TestProxyUnusableFailsEveryRequest(t *testing.T) {
	off(t)
	Apply(Settings{Enabled: true, Host: "proxy.example", Port: 1080}, errors.New("keychain locked"))
	_, err := Proxy(httptest.NewRequest("GET", "https://example.com/", nil))
	var u *Unusable
	if !errors.As(err, &u) || !strings.Contains(err.Error(), "keychain locked") {
		t.Fatalf("err = %v", err)
	}
	if p, err := Proxy(httptest.NewRequest("GET", "http://127.0.0.1/", nil)); p != nil || err != nil {
		t.Fatalf("loopback: %v %v", p, err)
	}
}

func TestOffFollowsTheEnvironment(t *testing.T) {
	off(t)
	r := &route{}
	envProxy, _ := url.Parse("http://env-proxy:3128")
	got, err := pick(r, &url.URL{Scheme: "https", Host: "example.com"}, func() (*url.URL, error) { return envProxy, nil })
	if err != nil || got != envProxy {
		t.Fatalf("pick = %v, %v", got, err)
	}
}

func TestDialRefusesDirectConnectionsWhileOn(t *testing.T) {
	off(t)
	proxy := newSOCKSServer(t, "", "")
	Apply(proxy.settings(), nil)

	// TEST-NET-1: refused before any packet leaves.
	start := time.Now()
	_, err := Dial(context.Background(), "tcp", "192.0.2.1:443")
	if !errors.Is(err, ErrDirect) {
		t.Fatalf("direct dial err = %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("refusal took a dial attempt")
	}
	if _, err := Dial(context.Background(), "tcp", "example.com:443"); !errors.Is(err, ErrDirect) {
		t.Fatalf("named direct dial err = %v", err)
	}

	// The proxy itself and this machine are allowed.
	c, err := Dial(context.Background(), "tcp", proxy.addr())
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	c.Close()
	srv, _ := target(t)
	c, err = Dial(context.Background(), "tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("dial loopback: %v", err)
	}
	c.Close()
}

func TestRouteChangeClosesOpenConnections(t *testing.T) {
	off(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go io.Copy(io.Discard, c)
		}
	}()

	c, err := Dial(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if tracked.open() != 1 {
		t.Fatalf("tracked = %d", tracked.open())
	}

	Apply(Settings{Enabled: true, Host: "127.0.0.1", Port: 1}, nil)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatalf("read after the change: %v; want the connection closed", err)
	}
	if tracked.open() != 0 {
		t.Fatalf("tracked after change = %d", tracked.open())
	}

	// The same settings again change nothing.
	c2, err := Dial(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	Apply(Settings{Enabled: true, Host: "127.0.0.1", Port: 1}, nil)
	c2.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := c2.Read(make([]byte, 1)); !isTimeout(err) {
		t.Fatalf("read after a same-setting apply: %v; want it left open", err)
	}
}

func TestConnectionOpenedAcrossAChangeIsClosed(t *testing.T) {
	off(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	slow := func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		Apply(Settings{Enabled: true, Host: "127.0.0.1", Port: 1}, nil) // the route changes mid-dial
		return c, err
	}
	if _, err := dial(context.Background(), slow, "tcp", ln.Addr().String()); !errors.Is(err, errRouteChanged) {
		t.Fatalf("err = %v, want errRouteChanged", err)
	}
}

func TestHTTPGoesThroughTheProxyWithNamesUnresolved(t *testing.T) {
	off(t)
	srv, conns := target(t)
	proxy := newSOCKSServer(t, "alice", "s3cr:t@")
	proxy.hosts["target.invalid"] = srv.Listener.Addr().String()
	Apply(proxy.settings(), nil)

	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	client := &http.Client{Transport: http.DefaultTransport, Timeout: 5 * time.Second}
	res, err := client.Get("http://target.invalid:" + port + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "hello" {
		t.Fatalf("body = %q", body)
	}
	if got := proxy.destinations(); len(got) != 1 || got[0] != "target.invalid:"+port {
		t.Fatalf("proxy was asked for %v; want the name, unresolved", got)
	}
	if proxy.loginCount() != 1 || conns.Load() != 1 {
		t.Fatalf("logins %d, target connections %d", proxy.loginCount(), conns.Load())
	}
}

func TestHTTPFailsWhenTheProxyFails(t *testing.T) {
	off(t)
	srv, conns := target(t)
	proxy := newSOCKSServer(t, "alice", "right")
	proxy.hosts["target.invalid"] = srv.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	client := &http.Client{Transport: http.DefaultTransport, Timeout: 5 * time.Second}

	wrong := proxy.settings()
	wrong.Password = "wrong"
	Apply(wrong, nil)
	if _, err := client.Get("http://target.invalid:" + port + "/"); err == nil {
		t.Fatal("request with a wrong password succeeded")
	}

	proxy.ln.Close() // the proxy goes away
	Apply(proxy.settings(), nil)
	if _, err := client.Get("http://target.invalid:" + port + "/"); err == nil {
		t.Fatal("request through a dead proxy succeeded")
	}
	if conns.Load() != 0 {
		t.Fatalf("the target saw %d connections", conns.Load())
	}
}

func TestOnChangeHooks(t *testing.T) {
	off(t)
	got := make(chan bool, 4)
	OnChange(func(on bool) { got <- on })
	Apply(Settings{Enabled: true, Host: "a.example", Port: 1}, nil)
	select {
	case on := <-got:
		if !on {
			t.Fatal("hook said off")
		}
	case <-time.After(time.Second):
		t.Fatal("hook not called")
	}
}
