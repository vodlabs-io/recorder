// Package browsertls reaches hosts that refuse Go's own TLS handshake by
// presenting a browser's: Chaturbate's CDN answers every request made over Go's
// crypto/tls with 403 Forbidden, while the same request over a browser-shaped
// handshake is served.
package browsertls

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"

	utls "github.com/refraction-networking/utls"

	"github.com/vodlabs-io/recorder/internal/appproxy"
	"github.com/vodlabs-io/recorder/internal/proxydial"
)

// hostSuffixes name the hosts that get the browser handshake.
var hostSuffixes = []string{".mmcdn.com"}

// helloID is the handshake presented, replaced only by tests.
var helloID = utls.HelloChrome_Auto

// testConfig, when set, overrides the TLS config; tests only.
var testConfig *utls.Config

// Wrap returns a RoundTripper that sends HTTPS requests for the listed hosts
// over a browser handshake and everything else through base (the default
// transport when nil).
func Wrap(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &roundTripper{base: base, browser: newTransport()}
}

type roundTripper struct {
	base    http.RoundTripper
	browser http.RoundTripper
}

func (rt *roundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme == "https" && Matches(req.URL.Hostname()) {
		return rt.browser.RoundTrip(req)
	}
	return rt.base.RoundTrip(req)
}

// Matches reports whether host gets the browser handshake.
func Matches(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, s := range hostSuffixes {
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// newTransport speaks HTTP/1.1 over its own TLS connections, tunnelling
// through the proxy in use, since net/http does its own handshake after a
// proxy's CONNECT. It sends no Accept-Encoding: the CDN
// refuses a browser handshake that asks for gzip alone.
func newTransport() *http.Transport {
	return &http.Transport{
		DialTLSContext:        dialTLS,
		DisableCompression:    true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

func dialTLS(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var conn net.Conn
	pd, err := proxydial.For("https://"+addr, 30*time.Second)
	if err != nil {
		return nil, err
	}
	if pd != nil {
		conn, err = pd.DialContext(ctx, network, addr)
	} else {
		d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		conn, err = appproxy.DialContext(d)(ctx, network, addr)
	}
	if err != nil {
		return nil, err
	}

	cfg := &utls.Config{ServerName: host}
	if testConfig != nil {
		cfg = testConfig.Clone()
		cfg.ServerName = host
	}
	cfg.NextProtos = []string{"http/1.1"}
	uc := utls.UClient(conn, cfg, helloID)
	// The browser hello offers h2, which this transport cannot speak.
	if err := uc.BuildHandshakeState(); err != nil {
		conn.Close()
		return nil, err
	}
	for _, ext := range uc.Extensions {
		if alpn, ok := ext.(*utls.ALPNExtension); ok {
			alpn.AlpnProtocols = []string{"http/1.1"}
		}
	}
	hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := uc.HandshakeContext(hctx); err != nil {
		conn.Close()
		return nil, err
	}
	return uc, nil
}
