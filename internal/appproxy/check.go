package appproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"
)

// The steps of a connection test, in order; Result.Step names the one that
// failed.
const (
	StepCredentials = "credentials" // reading the saved username and password
	StepServer      = "server"      // reaching the proxy server
	StepSOCKS       = "socks"       // the SOCKS5 greeting
	StepLogin       = "login"       // signing in with the username and password
	StepConnect     = "connect"     // the proxy connecting to the destination
	StepTLS         = "tls"         // an encrypted connection through the proxy
)

// checkTimeout bounds a whole connection test.
const checkTimeout = 15 * time.Second

// checkRoots verifies the test's TLS handshake: the system's when nil.
// Replaced only by tests.
var checkRoots *x509.CertPool

// Result is the outcome of a connection test.
type Result struct {
	OK     bool   `json:"ok"`
	Step   string `json:"step,omitempty"`
	Error  string `json:"error,omitempty"`
	Millis int64  `json:"ms"`
}

// Check connects through s to target, a host:port that serves TLS, and
// completes a TLS handshake with it, reporting the first step that fails. It
// dials the proxy server directly: s need not be the proxy in use.
func Check(ctx context.Context, s Settings, target string) Result {
	start := time.Now()
	res := check(ctx, s, target)
	res.Millis = time.Since(start).Milliseconds()
	return res
}

func check(ctx context.Context, s Settings, target string) Result {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	fail := func(step string, err error) Result {
		return Result{Step: step, Error: err.Error()}
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", s.Address())
	if err != nil {
		return fail(StepServer, serverError(s, err))
	}
	defer conn.Close()

	if err := socksConnect(ctx, conn, s.Username, s.Password, target); err != nil {
		switch {
		case errors.Is(err, ErrNotSOCKS5):
			return fail(StepSOCKS, err)
		case errors.Is(err, ErrAuthRequired), errors.Is(err, ErrNoAuthMethod), errors.Is(err, ErrAuthRejected):
			return fail(StepLogin, err)
		case errors.Is(err, context.DeadlineExceeded):
			return fail(StepSOCKS, errors.New("the proxy stopped answering"))
		}
		var re *ReplyError
		if errors.As(err, &re) {
			return fail(StepConnect, err)
		}
		return fail(StepSOCKS, err)
	}

	host, _, _ := net.SplitHostPort(target)
	tc := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: checkRoots})
	if err := tc.HandshakeContext(ctx); err != nil {
		var unknown x509.UnknownAuthorityError
		var invalid x509.CertificateInvalidError
		var hostErr x509.HostnameError
		if errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &hostErr) {
			return fail(StepTLS, fmt.Errorf("the certificate %s presented through the proxy isn't valid; the proxy may be intercepting encrypted connections, which Recorder doesn't allow (%v)", host, err))
		}
		return fail(StepTLS, fmt.Errorf("an encrypted connection to %s through the proxy failed: %v", host, err))
	}
	return Result{OK: true}
}

// serverError explains a failed connection to the proxy server.
func serverError(s Settings, err error) error {
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr):
		return fmt.Errorf("can't find the proxy server %s", s.Host)
	case errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("%s refused the connection; check the port, and that the proxy is running", s.Address())
	case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
		return fmt.Errorf("%s didn't answer", s.Address())
	}
	return fmt.Errorf("can't reach the proxy server %s: %v", s.Address(), err)
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
