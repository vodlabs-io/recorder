package appproxy

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// tlsTarget is a TLS server the test check can trust, named "api.example"
// through the test proxy.
func tlsTarget(t *testing.T, proxy *socksServer) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	proxy.hosts["example.com"] = srv.Listener.Addr().String()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	checkRoots = pool
	t.Cleanup(func() { checkRoots = nil })
	return "example.com:443" // httptest's certificate names example.com
}

func TestCheckSucceeds(t *testing.T) {
	proxy := newSOCKSServer(t, "alice", "secret")
	res := Check(context.Background(), proxy.settings(), tlsTarget(t, proxy))
	if !res.OK {
		t.Fatalf("check failed: %+v", res)
	}
	if got := proxy.destinations(); len(got) != 1 || got[0] != "example.com:443" {
		t.Fatalf("destinations %v", got)
	}
}

func TestCheckNamesTheFailingStep(t *testing.T) {
	greetingTimeout = 300 * time.Millisecond
	t.Cleanup(func() { greetingTimeout = 5 * time.Second })
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	closedPort := closed.Addr().(*net.TCPAddr).Port
	closed.Close()

	notSOCKS := httptest.NewServer(http.NotFoundHandler())
	defer notSOCKS.Close()
	_, nsPort, _ := net.SplitHostPort(notSOCKS.Listener.Addr().String())

	authProxy := newSOCKSServer(t, "alice", "secret")
	refusing := newSOCKSServer(t, "", "")
	refusing.reply = 0x02
	interceptor := newSOCKSServer(t, "", "")
	interceptor.hosts["example.com"] = notSOCKS.Listener.Addr().String() // plain HTTP, no TLS
	untrusted := newSOCKSServer(t, "", "")
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	untrusted.hosts["example.com"] = srv.Listener.Addr().String()

	atoi := func(s string) int {
		n := 0
		for _, c := range s {
			n = n*10 + int(c-'0')
		}
		return n
	}
	tests := []struct {
		name string
		s    Settings
		step string
		says string
	}{
		{"closed port", Settings{Enabled: true, Host: "127.0.0.1", Port: closedPort}, StepServer, "refused the connection"},
		{"unknown host", Settings{Enabled: true, Host: "proxy.invalid", Port: 1080}, StepServer, "can't find"},
		{"not a SOCKS5 proxy", Settings{Enabled: true, Host: "127.0.0.1", Port: atoi(nsPort)}, StepSOCKS, "SOCKS5"},
		{"login needed", Settings{Enabled: true, Host: "127.0.0.1", Port: authProxy.port()}, StepLogin, "asks for a username"},
		{"wrong password", Settings{Enabled: true, Host: "127.0.0.1", Port: authProxy.port(), Username: "alice", Password: "nope"}, StepLogin, "rejected"},
		{"destination refused", refusing.settings(), StepConnect, "rules don't allow"},
		{"no TLS through it", interceptor.settings(), StepTLS, "encrypted connection"},
		{"untrusted certificate", untrusted.settings(), StepTLS, "intercepting"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := Check(context.Background(), tt.s, "example.com:443")
			if res.OK || res.Step != tt.step || !strings.Contains(res.Error, tt.says) {
				t.Fatalf("result %+v; want step %s saying %q", res, tt.step, tt.says)
			}
		})
	}
}
