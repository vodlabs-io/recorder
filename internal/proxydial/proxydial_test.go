package proxydial

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/vodlabs-io/recorder/internal/appproxy"
)

// connectProxy is an HTTP CONNECT proxy that records the targets it tunnels
// to and, if auth is set, requires it as Proxy-Authorization.
type connectProxy struct {
	auth string

	mu      sync.Mutex
	targets []string
}

func (p *connectProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
		return
	}
	if p.auth != "" && r.Header.Get("Proxy-Authorization") != p.auth {
		http.Error(w, "auth", http.StatusProxyAuthRequired)
		return
	}
	p.mu.Lock()
	p.targets = append(p.targets, r.Host)
	p.mu.Unlock()
	up, err := net.Dial("tcp", r.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusOK)
	c, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		up.Close()
		return
	}
	// Bytes the client sent right after CONNECT may already be in rw's buffer.
	go func() { _, _ = io.Copy(up, rw.Reader); up.Close() }()
	_, _ = io.Copy(c, up)
	c.Close()
}

func (p *connectProxy) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...)
}

func startProxy(t *testing.T, p *connectProxy) *url.URL {
	t.Helper()
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return u
}

func TestNATSWebSocketThroughProxy(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	wsPort := l.Addr().(*net.TCPAddr).Port
	l.Close()
	ns, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      -1,
		NoLog:     true,
		NoSigs:    true,
		Websocket: server.WebsocketOpts{Host: "127.0.0.1", Port: wsPort, NoTLS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	go ns.Start()
	t.Cleanup(ns.Shutdown)
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats server not ready")
	}
	wsAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(wsPort))

	p := &connectProxy{}
	d := &Dialer{Proxy: startProxy(t, p), Timeout: 5 * time.Second}
	nc, err := nats.Connect("ws://"+wsAddr, nats.SetCustomDialer(d), nats.SkipHostLookup(), nats.NoReconnect())
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := p.seen(); len(got) != 1 || got[0] != wsAddr {
		t.Errorf("proxy tunnelled to %v, want [%s]", got, wsAddr)
	}
}

func TestDialSendsCredentials(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		c, err := echo.Accept()
		if err == nil {
			_, _ = io.Copy(c, c)
			c.Close()
		}
	}()

	p := &connectProxy{auth: "Basic dXNlcjpwYXNz"} // user:pass
	pu := startProxy(t, p)
	pu.User = url.UserPassword("user", "pass")
	conn, err := (&Dialer{Proxy: pu, Timeout: 5 * time.Second}).Dial("tcp", echo.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
}

func TestDialRefused(t *testing.T) {
	pu := startProxy(t, &connectProxy{auth: "Basic nope"})
	_, err := (&Dialer{Proxy: pu, Timeout: 5 * time.Second}).Dial("tcp", "example.com:443")
	if err == nil || !strings.Contains(err.Error(), "407") {
		t.Fatalf("err = %v, want a 407 refusal", err)
	}
}

func TestFor(t *testing.T) {
	orig := proxyFor
	t.Cleanup(func() { proxyFor = orig })
	pu, _ := url.Parse("http://127.0.0.1:7890")
	var asked string
	proxyFor = func(u *url.URL) (*url.URL, error) {
		asked = u.String()
		if u.Hostname() == "direct.example" {
			return nil, nil
		}
		return pu, nil
	}

	d, err := For("wss://nats.example", time.Second)
	if err != nil || d == nil || d.Proxy != pu {
		t.Fatalf("For(wss) = %+v, %v", d, err)
	}
	if asked != "wss://nats.example" {
		t.Errorf("asked for %q", asked)
	}
	if d, err := For("wss://direct.example", time.Second); err != nil || d != nil {
		t.Errorf("direct: got %+v, %v", d, err)
	}
}

func TestDynamicFollowsTheProxyInUse(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); c.Close() }()
		}
	}()

	orig := proxyFor
	t.Cleanup(func() { proxyFor = orig })
	first, second := &connectProxy{}, &connectProxy{}
	firstURL, secondURL := startProxy(t, first), startProxy(t, second)
	use := firstURL
	proxyFor = func(*url.URL) (*url.URL, error) { return use, nil }

	d := &Dynamic{Target: "wss://nats.example", Timeout: 5 * time.Second}
	for _, want := range []*connectProxy{first, second} {
		c, err := d.Dial("tcp", echo.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		if got := want.seen(); len(got) != 1 {
			t.Fatalf("proxy saw %v", got)
		}
		use = secondURL
	}
	if p, _ := d.Proxy(); p != secondURL {
		t.Fatalf("Proxy() = %v", p)
	}
}

func TestDynamicFailsClosed(t *testing.T) {
	t.Cleanup(func() { appproxy.Apply(appproxy.Settings{}, nil) })

	// Unusable: nothing is dialed.
	appproxy.Apply(appproxy.Settings{Enabled: true, Host: "proxy.example", Port: 1080}, errors.New("keychain locked"))
	d := &Dynamic{Target: "wss://nats.example", Timeout: time.Second}
	var u *appproxy.Unusable
	if _, err := d.Dial("tcp", "nats.example:443"); !errors.As(err, &u) {
		t.Fatalf("unusable: %v", err)
	}

	// A loopback target is dialed directly, but only to this machine.
	appproxy.Apply(appproxy.Settings{Enabled: true, Host: "proxy.example", Port: 1080}, nil)
	local := &Dynamic{Target: "ws://127.0.0.1:4222", Timeout: time.Second}
	if _, err := local.Dial("tcp", "192.0.2.1:443"); !errors.Is(err, appproxy.ErrDirect) {
		t.Fatalf("direct dial while on: %v", err)
	}
}
