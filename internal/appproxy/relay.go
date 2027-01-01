package appproxy

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The relay carries the desktop app's own connections (its downloads, error
// reports and web views) through the proxy, so the app never holds the
// password. It listens on loopback while the proxy is on and tunnels, over
// HTTP CONNECT or SOCKS5, for a client that presents the key in the relay key
// file, which only this user can read, or, over SOCKS5 without a key, for a
// program the OS says runs as this user (web views can't send a key). It
// forwards host names unresolved and never connects directly: a destination
// the proxy can't reach gets an error.

const (
	relayHeaderTimeout = 10 * time.Second
	relayDialTimeout   = 30 * time.Second
	relayMaxConns      = 256
	relayKeyBytes      = 32
	// relayUser is the username the key is presented under; any is accepted.
	relayUser = "recorder"
)

// RelayOptions configure RunRelay.
type RelayOptions struct {
	// KeyFile holds the key clients present, created if missing.
	KeyFile string
	// Port is the port to listen on, 0 for any. If it is taken, another is
	// picked and passed to SavePort.
	Port     int
	SavePort func(port int) error
	Logger   *slog.Logger
}

// RunRelay keeps the relay listening while the proxy is on, until ctx ends.
func RunRelay(ctx context.Context, o RelayOptions) {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	changed := make(chan struct{}, 1)
	OnChange(func(bool) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})

	var ln net.Listener
	var srvDone chan struct{}
	stop := func() {
		if ln != nil {
			ln.Close()
			<-srvDone
			ln = nil
			updateStatus(func(s *Status) { s.Relay = "" })
		}
	}
	defer stop()

	for {
		on := On()
		switch {
		case on && ln == nil:
			key, err := relayKey(o.KeyFile)
			if err == nil {
				ln, err = listenRelay(o)
			}
			if err != nil {
				o.Logger.Warn("The proxy relay can't start", "error", err)
				updateStatus(func(s *Status) { s.Relay, s.RelayError = "", err.Error() })
				break
			}
			o.Port = ln.Addr().(*net.TCPAddr).Port
			srvDone = make(chan struct{})
			go func(ln net.Listener, key string) {
				defer close(srvDone)
				serveRelay(ln, key, o.Logger)
			}(ln, key)
			o.Logger.Info("Proxy relay listening", "address", ln.Addr().String())
			updateStatus(func(s *Status) { s.Relay, s.RelayError = ln.Addr().String(), "" })
		case !on:
			stop()
			updateStatus(func(s *Status) { s.RelayError = "" })
		}

		// A relay that failed to start is retried while the proxy stays on.
		var retry time.Duration
		if on && ln == nil {
			retry = 30 * time.Second
		}
		if _, ok := sleep(ctx, changed, nil, retry); !ok {
			return
		}
	}
}

func listenRelay(o RelayOptions) (net.Listener, error) {
	if o.Port > 0 {
		ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(o.Port)))
		if err == nil {
			return ln, nil
		}
		o.Logger.Warn("The proxy relay's port is taken; picking another", "port", o.Port, "error", err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if o.SavePort != nil {
		if err := o.SavePort(ln.Addr().(*net.TCPAddr).Port); err != nil {
			o.Logger.Warn("Could not save the proxy relay's port", "error", err)
		}
	}
	return ln, nil
}

// relayKey reads the key in path, creating the file, readable by this user
// only, if it is missing.
func relayKey(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if k := strings.TrimSpace(string(b)); len(k) >= 2*relayKeyBytes {
			return k, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("reading the relay key: %w", err)
	}
	buf := make([]byte, relayKeyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	k := hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("writing the relay key: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(k+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("writing the relay key: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("writing the relay key: %w", err)
	}
	return k, nil
}

func serveRelay(ln net.Listener, key string, log *slog.Logger) {
	sem := make(chan struct{}, relayMaxConns)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return
		}
		select {
		case sem <- struct{}{}:
		default:
			writeRelayError(c, http.StatusServiceUnavailable, "too many connections through the proxy relay")
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			relayConn(c, key, log)
		}()
	}
}

// relayConn serves one connection on c: SOCKS5 when its first byte says so,
// an HTTP CONNECT request otherwise.
func relayConn(c net.Conn, key string, log *slog.Logger) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(relayHeaderTimeout))
	br := bufio.NewReader(c)
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	if first[0] == socksVersion {
		relaySOCKS(c, br, key, log)
		return
	}
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	if !relayAuthorized(req, key) {
		writeRelayError(c, http.StatusProxyAuthRequired, "the proxy relay didn't accept this app's key")
		return
	}
	if req.Method != http.MethodConnect {
		writeRelayError(c, http.StatusMethodNotAllowed, "the proxy relay only tunnels (CONNECT)")
		return
	}
	target := req.Host
	host, port, err := net.SplitHostPort(target)
	if p, perr := strconv.Atoi(port); err != nil || perr != nil || p < 1 || p > 65535 || host == "" {
		writeRelayError(c, http.StatusBadRequest, "bad destination")
		return
	}
	if IsLoopback(host) {
		writeRelayError(c, http.StatusForbidden, "this machine is reached directly, not through the proxy")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), relayDialTimeout)
	up, err := dialThroughProxy(ctx, target)
	cancel()
	if err != nil {
		log.Debug("Proxy relay could not connect", "target", host, "error", err)
		writeRelayError(c, http.StatusBadGateway, err.Error())
		return
	}
	defer up.Close()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	splice(c, br, up)
}

// relayAuthorized checks the request's Proxy-Authorization for the key.
func relayAuthorized(req *http.Request, key string) bool {
	h := req.Header.Get("Proxy-Authorization")
	scheme, cred, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cred))
	if err != nil {
		return false
	}
	_, pass, ok := strings.Cut(string(raw), ":")
	return ok && subtle.ConstantTimeCompare([]byte(pass), []byte(key)) == 1
}

// writeRelayError answers with code and msg as the body. Proxy-Status
// (RFC 9209) tells the app the answer is the relay's, not the destination's.
func writeRelayError(c net.Conn, code int, msg string) {
	msg = strings.ReplaceAll(msg, "\r", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")
	extra := ""
	if code == http.StatusProxyAuthRequired {
		extra = "Proxy-Authenticate: Basic realm=\"Recorder\"\r\n"
	}
	fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nProxy-Status: recorder\r\n%sContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		code, http.StatusText(code), extra, len(msg), msg)
}

// dialThroughProxy opens a tunnel to target through the proxy in force. It
// never connects directly.
func dialThroughProxy(ctx context.Context, target string) (net.Conn, error) {
	r := current.Load()
	if !r.on {
		return nil, errors.New("the proxy is off")
	}
	s, _, err := r.full()
	if err != nil {
		return nil, err
	}
	conn, err := dial(ctx, defaultDialer.DialContext, "tcp", s.Address())
	if err != nil {
		return nil, serverError(s, err)
	}
	if err := socksConnect(ctx, conn, s.Username, s.Password, target); err != nil {
		conn.Close()
		var re *ReplyError
		if ctx.Err() == nil && !errors.As(err, &re) {
			Suspect()
		}
		return nil, err
	}
	return conn, nil
}

// splice copies between the client, whose buffered bytes come first, and up.
// A direction that ends cleanly half-closes the other side and waits a while
// for its reply; one that fails (the route changed, the proxy dropped) ends
// both at once.
func splice(c net.Conn, br *bufio.Reader, up net.Conn) {
	done := make(chan error, 2)
	go func() {
		_, err := io.Copy(up, br)
		closeWrite(up)
		done <- err
	}()
	go func() {
		_, err := io.Copy(c, up)
		closeWrite(c)
		done <- err
	}()
	if err := <-done; err != nil {
		return
	}
	t := time.NewTimer(30 * time.Second)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}
