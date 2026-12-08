package sharing

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/vodlabs-io/recorder/internal/netguard"
)

// TransferClient is the HTTP client for the share cache: piece uploads here,
// and the Download queue's piece fetches. The cache's address comes from the
// backend, so the client dials only the public internet (or the proxy the
// environment configures). There is no overall timeout: callers bound each
// request with a context, since a piece on a slow line can take minutes.
func TransferClient() *http.Client {
	t := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:        15 * time.Second,
			KeepAlive:      30 * time.Second,
			ControlContext: netguard.ControlContext,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		DisableCompression:    true,
	}
	return &http.Client{Transport: netguard.Transport(t)}
}

// errBadCacheURL: the backend named a share cache address that isn't https.
var errBadCacheURL = errors.New("sharing: the share cache address is not https")

// CheckCacheURL accepts only an https address with a host.
func CheckCacheURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || netguard.BlockedHost(u.Hostname()) {
		return errBadCacheURL
	}
	return nil
}

// Limiter shares one rate, in bytes a second, among the transfers that read
// or write through it. A rate of 0 or less is no limit.
type Limiter struct {
	mu sync.Mutex
	l  *rate.Limiter
}

// limiterBurst is the most bytes one Wait lets through at once.
const limiterBurst = 256 << 10

// NewLimiter limits to bytesPerSecond.
func NewLimiter(bytesPerSecond int64) *Limiter {
	l := &Limiter{l: rate.NewLimiter(rate.Inf, limiterBurst)}
	l.SetRate(bytesPerSecond)
	return l
}

// SetRate changes the rate; transfers under way follow it from their next
// chunk.
func (l *Limiter) SetRate(bytesPerSecond int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if bytesPerSecond <= 0 {
		l.l.SetLimit(rate.Inf)
		return
	}
	l.l.SetLimit(rate.Limit(bytesPerSecond))
}

// Wait blocks until n more bytes fit the rate.
func (l *Limiter) Wait(ctx context.Context, n int) error {
	if l == nil {
		return ctx.Err()
	}
	for n > 0 {
		chunk := min(n, limiterBurst)
		if err := l.l.WaitN(ctx, chunk); err != nil {
			return err
		}
		n -= chunk
	}
	return nil
}

// Reader paces r through l.
func (l *Limiter) Reader(ctx context.Context, r io.Reader) io.Reader {
	return &limitedReader{ctx: ctx, r: r, l: l}
}

type limitedReader struct {
	ctx context.Context
	r   io.Reader
	l   *Limiter
}

func (lr *limitedReader) Read(p []byte) (int, error) {
	if len(p) > limiterBurst {
		p = p[:limiterBurst]
	}
	n, err := lr.r.Read(p)
	if n > 0 {
		if werr := lr.l.Wait(lr.ctx, n); werr != nil {
			return n, werr
		}
	}
	return n, err
}

// errorCode reads the {"error": "..."} the share cache answers with.
func errorCode(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil || len(e.Error) > 40 {
		return ""
	}
	return e.Error
}
