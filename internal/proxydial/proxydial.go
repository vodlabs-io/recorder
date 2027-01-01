// Package proxydial opens TCP connections through the proxy in use for a URL
// (appproxy.ProxyFor), for clients that dial their own connections instead of
// sending requests through net/http. A new client that does must dial through
// here, or through appproxy.Dial, so the recorder's proxy setting covers it.
package proxydial

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/vodlabs-io/recorder/internal/appproxy"
	"golang.org/x/net/proxy"
)

// proxyFor picks a URL's proxy, replaced only by tests.
var proxyFor = appproxy.ProxyFor

// Dialer dials every address through one proxy. It satisfies nats.CustomDialer.
type Dialer struct {
	Proxy   *url.URL
	Timeout time.Duration
}

// For returns a Dialer for the proxy in use for target, a ws, wss, http or
// https URL, or nil when target is reached directly. An error means target
// can't be reached at all: the recorder's proxy is on but unusable.
func For(target string, timeout time.Duration) (*Dialer, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	p, err := proxyFor(u)
	if err != nil || p == nil {
		return nil, err
	}
	return &Dialer{Proxy: p, Timeout: timeout}, nil
}

// Dynamic dials target's host through whichever proxy is in use at each dial,
// or directly when there is none, so a long-lived client that reconnects (the
// service's NATS connection) follows a change of the proxy setting. It
// satisfies nats.CustomDialer.
type Dynamic struct {
	Target  string
	Timeout time.Duration
}

// Proxy names the proxy a dial would use now, nil for none.
func (d *Dynamic) Proxy() (*url.URL, error) {
	u, err := url.Parse(d.Target)
	if err != nil {
		return nil, err
	}
	return proxyFor(u)
}

// Dial connects to address through the proxy in use, or directly.
func (d *Dynamic) Dial(network, address string) (net.Conn, error) {
	pd, err := For(d.Target, d.Timeout)
	if err != nil {
		return nil, err
	}
	if pd != nil {
		return pd.Dial(network, address)
	}
	ctx := context.Background()
	if d.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.Timeout)
		defer cancel()
	}
	return appproxy.Dial(ctx, network, address)
}

// Dial connects to address, a host:port, through the proxy.
func (d *Dialer) Dial(network, address string) (net.Conn, error) {
	ctx := context.Background()
	if d.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.Timeout)
		defer cancel()
	}
	return d.DialContext(ctx, network, address)
}

// DialContext connects to address through the proxy: an HTTP CONNECT tunnel
// for an http or https proxy, or a SOCKS5 one.
func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	direct := tracked{}
	switch d.Proxy.Scheme {
	case "socks5", "socks5h":
		pd, err := proxy.FromURL(d.Proxy, direct)
		if err != nil {
			return nil, err
		}
		return pd.(proxy.ContextDialer).DialContext(ctx, network, address)
	case "http", "https":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", d.Proxy.Scheme)
	}

	conn, err := direct.DialContext(ctx, "tcp", canonicalAddr(d.Proxy))
	if err != nil {
		return nil, fmt.Errorf("proxy %s: %w", d.Proxy.Host, err)
	}
	if d.Proxy.Scheme == "https" {
		tc := tls.Client(conn, &tls.Config{ServerName: d.Proxy.Hostname()})
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("proxy %s: %w", d.Proxy.Host, err)
		}
		conn = tc
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: address},
		Host:   address,
		Header: make(http.Header),
	}
	if u := d.Proxy.User; u != nil {
		pw, _ := u.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+
			base64.StdEncoding.EncodeToString([]byte(u.Username()+":"+pw)))
	}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("proxy %s: %w", d.Proxy.Host, err)
	}
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("proxy %s: %w", d.Proxy.Host, err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("proxy %s refused CONNECT %s: %s", d.Proxy.Host, address, res.Status)
	}
	if !stop() {
		conn.Close()
		return nil, ctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

// tracked dials the proxy through appproxy, which closes the connection when
// the proxy setting changes.
type tracked struct{}

func (tracked) Dial(network, address string) (net.Conn, error) {
	return appproxy.Dial(context.Background(), network, address)
}

func (tracked) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return appproxy.Dial(ctx, network, address)
}

// canonicalAddr is the proxy's host:port, with the scheme's default port.
func canonicalAddr(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// bufferedConn reads what the proxy sent after its response before the
// connection itself.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
