// Package appproxy is the recorder's own proxy setting: a SOCKS5 server, with
// a username and password if it asks for one, that carries every connection
// the recorder makes to anything but this machine. While it is on, nothing
// connects directly: a connection the proxy can't carry fails instead.
//
// While it is off, connections follow the proxy the environment or the system
// configures, as http.ProxyFromEnvironment picks it.
//
// Every client that connects to the network must use Proxy (or ProxyFor) to
// pick its proxy and DialContext (or Dial) to open its connections.
// http.DefaultTransport is set up to, here.
package appproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// route is how the process reaches the network, replaced whole when the
// setting changes.
type route struct {
	gen      uint64
	on       bool
	settings Settings // when on
	proxy    *url.URL // when on and usable
	err      error    // why the proxy can't be used, when on and unusable
	login    *lazyLogin
}

// lazyLogin reads a route's username and password the first time a
// connection needs them.
type lazyLogin struct {
	once  sync.Once
	read  func() (user, pass string, err error)
	s     Settings
	proxy *url.URL
	err   error
}

// hasLogin reports whether the route signs in to the proxy.
func (r *route) hasLogin() bool { return r.settings.Username != "" || r.login != nil }

// full returns the route's settings with their login and its proxy URL, or
// why the proxy can't be used.
func (r *route) full() (Settings, *url.URL, error) {
	l := r.login
	if l == nil || r.err != nil {
		return r.settings, r.proxy, r.err
	}
	l.once.Do(func() {
		l.s = r.settings
		user, pass, err := l.read()
		if err != nil {
			l.err = &Unusable{Reason: err}
			return
		}
		l.s.Username, l.s.Password = user, pass
		l.proxy = l.s.URL()
	})
	return l.s, l.proxy, l.err
}

var (
	current atomic.Pointer[route]
	applyMu sync.Mutex

	hooksMu sync.Mutex
	hooks   []func(on bool)
)

func init() {
	current.Store(&route{})
	t := http.DefaultTransport.(*http.Transport)
	t.Proxy = Proxy
	t.DialContext = DialContext(&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second})
}

// Unusable is the error a connection gets while the proxy is on but can't be
// used, such as when its password can't be read.
type Unusable struct{ Reason error }

func (e *Unusable) Error() string {
	return "the proxy is on but can't be used: " + e.Reason.Error()
}

func (e *Unusable) Unwrap() error { return e.Reason }

// ErrDirect is the error a direct connection gets while the proxy is on.
var ErrDirect = errors.New("the proxy is on, so Recorder doesn't connect directly")

// Apply makes s the route every new connection takes and closes the
// connections opened under the previous one. s must be normalized. reason,
// when not nil, says why the proxy can't be used although it is on: every
// connection then fails with it.
func Apply(s Settings, reason error) {
	apply(s, reason, nil)
}

// ApplySaved applies a saved setting as Apply(Load(c, account)) would, but
// reads its login from the credential store only when a connection first
// needs it: for a short-lived process that mostly talks to this machine.
func ApplySaved(c Saved, account string) {
	s, err := Load(Saved{Enabled: c.Enabled, Host: c.Host, Port: c.Port}, account)
	if err != nil || !s.Enabled || !c.Auth {
		Apply(s, err)
		return
	}
	apply(s, nil, &lazyLogin{read: func() (string, string, error) { return LoadCredentials(account) }})
}

func apply(s Settings, reason error, login *lazyLogin) {
	applyMu.Lock()
	defer applyMu.Unlock()
	prev := current.Load()
	next := &route{on: s.Enabled}
	if s.Enabled {
		next.settings = s
		next.login = login
		if reason != nil {
			next.err = &Unusable{Reason: reason}
		} else if login == nil {
			next.proxy = s.URL()
		}
	}
	if sameRoute(prev, next) {
		return
	}
	next.gen = prev.gen + 1
	tracked.reset(next.gen)
	current.Store(next)

	hooksMu.Lock()
	fns := append([]func(bool){}, hooks...)
	hooksMu.Unlock()
	for _, fn := range fns {
		go fn(next.on)
	}
}

func sameRoute(a, b *route) bool {
	if a.on != b.on || a.settings != b.settings || a.login != nil || b.login != nil {
		return false
	}
	if (a.err == nil) != (b.err == nil) {
		return false
	}
	return a.err == nil || a.err.Error() == b.err.Error()
}

// OnChange calls fn, on a goroutine of its own, each time the route changes,
// with whether the proxy is now on.
func OnChange(fn func(on bool)) {
	hooksMu.Lock()
	hooks = append(hooks, fn)
	hooksMu.Unlock()
}

// On reports whether the proxy is on, usable or not.
func On() bool { return current.Load().on }

// Current returns the proxy settings in force, and why the proxy can't be
// used if it is on but unusable. Enabled is false while it is off.
func Current() (Settings, error) {
	r := current.Load()
	return r.settings, r.err
}

// Proxy picks the proxy for a request, for http.Transport's Proxy.
func Proxy(req *http.Request) (*url.URL, error) {
	return pick(current.Load(), req.URL, func() (*url.URL, error) {
		return http.ProxyFromEnvironment(req)
	})
}

// ProxyFor picks the proxy for a connection to u, a ws, wss, http or https
// URL, for clients that open their own connections. nil means direct.
func ProxyFor(u *url.URL) (*url.URL, error) {
	probe := *u
	switch u.Scheme {
	case "ws":
		probe.Scheme = "http"
	case "wss":
		probe.Scheme = "https"
	}
	return pick(current.Load(), &probe, func() (*url.URL, error) {
		return http.ProxyFromEnvironment(&http.Request{URL: &probe})
	})
}

func pick(r *route, u *url.URL, env func() (*url.URL, error)) (*url.URL, error) {
	if IsLoopback(u.Hostname()) {
		return nil, nil
	}
	if !r.on {
		return env()
	}
	_, u, err := r.full()
	return u, err
}

// IsLoopback reports whether host is this machine: localhost, a name under
// .localhost, or a loopback address. Connections to it never use a proxy.
func IsLoopback(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.Unmap().IsLoopback()
}

// isProxy reports whether addr, a host:port, is the proxy itself.
func (r *route) isProxy(addr string) bool {
	if !r.on {
		return false
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != strconv.Itoa(r.settings.Port) {
		return false
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == r.settings.Host {
		return true
	}
	a, aerr := netip.ParseAddr(host)
	b, berr := netip.ParseAddr(r.settings.Host)
	return aerr == nil && berr == nil && a.Unmap() == b.Unmap()
}

// DialContext wraps d for an http.Transport, or any client that opens its own
// connections. While the proxy is on it connects only to this machine and to
// the proxy, and a connection it opened is closed when the route changes, so
// nothing keeps running on a route the user switched away from.
func DialContext(d *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dial(ctx, d.DialContext, network, addr)
	}
}

// Dial opens a connection as DialContext does, with a default dialer.
func Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	return dial(ctx, defaultDialer.DialContext, network, addr)
}

var defaultDialer = &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}

func dial(ctx context.Context, dialFn func(context.Context, string, string) (net.Conn, error), network, addr string) (net.Conn, error) {
	r := current.Load()
	if r.on && !r.isProxy(addr) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil || !IsLoopback(host) {
			return nil, fmt.Errorf("%w (%s)", ErrDirect, addr)
		}
	}
	c, err := dialFn(ctx, network, addr)
	if err != nil {
		if r.isProxy(addr) && ctx.Err() == nil {
			Suspect()
		}
		return nil, err
	}
	return tracked.add(c, r.gen)
}

// tracked holds every connection the dialers opened, so a change of route
// closes them.
var tracked = &tracker{conns: map[*trackedConn]struct{}{}}

type tracker struct {
	mu    sync.Mutex
	gen   uint64
	conns map[*trackedConn]struct{}
}

// errRouteChanged fails a connection opened as the route changed.
var errRouteChanged = errors.New("the proxy setting changed while connecting")

func (t *tracker) add(c net.Conn, gen uint64) (net.Conn, error) {
	tc := &trackedConn{Conn: c}
	t.mu.Lock()
	if gen != t.gen {
		t.mu.Unlock()
		c.Close()
		return nil, errRouteChanged
	}
	t.conns[tc] = struct{}{}
	t.mu.Unlock()
	return tc, nil
}

// reset moves to gen and closes every connection opened before it.
func (t *tracker) reset(gen uint64) {
	t.mu.Lock()
	t.gen = gen
	old := t.conns
	t.conns = map[*trackedConn]struct{}{}
	t.mu.Unlock()
	for c := range old {
		c.Conn.Close()
	}
}

func (t *tracker) remove(c *trackedConn) {
	t.mu.Lock()
	delete(t.conns, c)
	t.mu.Unlock()
}

// open is how many tracked connections are open, for tests.
func (t *tracker) open() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.conns)
}

type trackedConn struct {
	net.Conn
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() { tracked.remove(c) })
	return c.Conn.Close()
}

// CloseWrite half-closes the connection, when it can be.
func (c *trackedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
