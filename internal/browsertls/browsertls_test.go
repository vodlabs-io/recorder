package browsertls

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	utls "github.com/refraction-networking/utls"
)

func TestMatches(t *testing.T) {
	for host, want := range map[string]bool{
		"edge24-sea.live.mmcdn.com":  true,
		"EDGE1.LIVE.MMCDN.COM.":      true,
		"thumb.live.mmcdn.com":       true,
		"mmcdn.com.example.org":      false,
		"chaturbate.com":             false,
		"notmmcdn.com":               false,
		"pull-f5-tt02.tiktokcdn.com": false,
	} {
		if got := Matches(host); got != want {
			t.Errorf("Matches(%q) = %v, want %v", host, got, want)
		}
	}
}

type recordingRT struct{ hosts []string }

func (r *recordingRT) RoundTrip(req *http.Request) (*http.Response, error) {
	r.hosts = append(r.hosts, req.URL.Host)
	return &http.Response{StatusCode: http.StatusTeapot, Body: http.NoBody, Request: req}, nil
}

func TestWrapLeavesOtherHostsToBase(t *testing.T) {
	base := &recordingRT{}
	c := &http.Client{Transport: Wrap(base)}
	for _, u := range []string{"https://example.com/a", "http://edge1.live.mmcdn.com/plain"} {
		resp, err := c.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if len(base.hosts) != 2 {
		t.Fatalf("base got %v, want both requests", base.hosts)
	}
}

// isGREASE reports a GREASE value, which browsers send and Go never does.
func isGREASE(v uint16) bool { return v&0x0f0f == 0x0a0a && v>>8 == v&0xff }

func TestWrapSendsListedHostsOverBrowserHello(t *testing.T) {
	var mu sync.Mutex
	var hello *tls.ClientHelloInfo
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Proto+" accept-encoding="+r.Header.Get("Accept-Encoding"))
	}))
	srv.TLS = &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		mu.Lock()
		hello = h
		mu.Unlock()
		return nil, nil
	}}
	srv.StartTLS()
	defer srv.Close()

	pool := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	u, _ := url.Parse(srv.URL)
	oldSuffixes, oldCfg := hostSuffixes, testConfig
	hostSuffixes = []string{u.Hostname()}
	testConfig = &utls.Config{RootCAs: pool}
	defer func() { hostSuffixes, testConfig = oldSuffixes, oldCfg }()

	base := &recordingRT{}
	resp, err := (&http.Client{Transport: Wrap(base)}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "HTTP/1.1 accept-encoding=" {
		t.Errorf("got %q, want HTTP/1.1 with no Accept-Encoding", body)
	}
	if len(base.hosts) != 0 {
		t.Errorf("base got %v, want none", base.hosts)
	}
	mu.Lock()
	defer mu.Unlock()
	if hello == nil {
		t.Fatal("server saw no hello")
	}
	if len(hello.SupportedProtos) != 1 || hello.SupportedProtos[0] != "http/1.1" {
		t.Errorf("ALPN %v, want [http/1.1]", hello.SupportedProtos)
	}
	grease := false
	for _, c := range hello.CipherSuites {
		grease = grease || isGREASE(c)
	}
	if !grease {
		t.Errorf("hello offers no GREASE cipher suite, so it is not the browser's: %x", hello.CipherSuites)
	}
}
