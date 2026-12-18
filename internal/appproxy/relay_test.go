package appproxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startRelay runs the relay for a test and returns its address and key.
func startRelay(t *testing.T) (addr, key string) {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "proxy-relay.key")
	ctx, cancel := context.WithCancel(context.Background())
	saved := make(chan int, 1)
	done := make(chan struct{})
	go func() {
		RunRelay(ctx, RelayOptions{KeyFile: keyFile, SavePort: func(p int) error { saved <- p; return nil }})
		close(done)
	}()
	// The next test must not see this relay's address.
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if a := GetStatus().Relay; a != "" {
			b, err := os.ReadFile(keyFile)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case p := <-saved:
				if !strings.HasSuffix(a, ":"+strconv.Itoa(p)) {
					t.Fatalf("saved port %d, listening on %s", p, a)
				}
			default:
				t.Fatal("the picked port wasn't saved")
			}
			return a, strings.TrimSpace(string(b))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("relay didn't start")
	return "", ""
}

// connect sends CONNECT target through the relay and returns the status line
// and, on 200, the tunnel.
func connect(t *testing.T, relay, key, target string) (int, string, net.Conn) {
	t.Helper()
	c, err := net.Dial("tcp", relay)
	if err != nil {
		t.Fatal(err)
	}
	req := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
	if key != "" {
		req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("recorder:"+key)) + "\r\n"
	}
	io.WriteString(c, req+"\r\n")
	br := bufio.NewReader(c)
	res, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		if res.Header.Get("Proxy-Status") != "recorder" {
			t.Errorf("%d without Proxy-Status: %v", res.StatusCode, res.Header)
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		c.Close()
		return res.StatusCode, string(body), nil
	}
	if br.Buffered() > 0 {
		t.Fatal("bytes after the CONNECT answer")
	}
	return res.StatusCode, "", c
}

func TestRelayTunnelsThroughTheProxy(t *testing.T) {
	off(t)
	srv, conns := target(t)
	proxy := newSOCKSServer(t, "alice", "secret")
	proxy.hosts["downloads.invalid"] = srv.Listener.Addr().String()
	Apply(proxy.settings(), nil)
	relay, key := startRelay(t)

	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	code, msg, c := connect(t, relay, key, "downloads.invalid:"+port)
	if code != 200 {
		t.Fatalf("CONNECT = %d %s", code, msg)
	}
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
	if got := proxy.destinations(); len(got) != 1 || got[0] != "downloads.invalid:"+port {
		t.Fatalf("proxy asked for %v", got)
	}
	if conns.Load() != 1 {
		t.Fatalf("target connections %d", conns.Load())
	}
}

func TestRelayRefuses(t *testing.T) {
	off(t)
	proxy := newSOCKSServer(t, "alice", "secret")
	Apply(proxy.settings(), nil)
	relay, key := startRelay(t)

	if code, _, _ := connect(t, relay, "", "example.com:443"); code != http.StatusProxyAuthRequired {
		t.Errorf("no key: %d", code)
	}
	if code, _, _ := connect(t, relay, strings.Repeat("0", len(key)), "example.com:443"); code != http.StatusProxyAuthRequired {
		t.Errorf("wrong key: %d", code)
	}
	if code, _, _ := connect(t, relay, key, "127.0.0.1:4222"); code != http.StatusForbidden {
		t.Errorf("loopback: %d", code)
	}
	if code, msg, _ := connect(t, relay, key, "unknown.invalid:443"); code != http.StatusBadGateway || !strings.Contains(msg, "unreachable") {
		t.Errorf("unreachable: %d %q", code, msg)
	}

	// A plain request is refused: the relay only tunnels.
	c, _ := net.Dial("tcp", relay)
	io.WriteString(c, "GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\nProxy-Authorization: Basic "+
		base64.StdEncoding.EncodeToString([]byte("x:"+key))+"\r\n\r\n")
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	c.Close()
	if err != nil || res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: %v %v", res, err)
	}

	// A wrong proxy password is the upstream's refusal, never a direct try.
	wrong := proxy.settings()
	wrong.Password = "nope"
	Apply(wrong, nil)
	if code, msg, _ := connect(t, relay, key, "example.com:443"); code != http.StatusBadGateway || !strings.Contains(msg, "rejected") {
		t.Errorf("wrong password: %d %q", code, msg)
	}
}

func TestRelayStopsWhenTheProxyIsOff(t *testing.T) {
	off(t)
	proxy := newSOCKSServer(t, "", "")
	Apply(proxy.settings(), nil)
	relay, _ := startRelay(t)
	Apply(Settings{}, nil)
	deadline := time.Now().Add(5 * time.Second)
	for GetStatus().Relay != "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if c, err := net.DialTimeout("tcp", relay, time.Second); err == nil {
		c.Close()
		t.Fatal("the relay still listens with the proxy off")
	}
}

func TestRelayKeyFileIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "proxy-relay.key")
	k1, err := relayKey(path)
	if err != nil {
		t.Fatal(err)
	}
	k2, _ := relayKey(path)
	if k1 != k2 || len(k1) != 64 {
		t.Fatalf("keys %q %q", k1, k2)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(path)
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", fi.Mode())
		}
	}
}
