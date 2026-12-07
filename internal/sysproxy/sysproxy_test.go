package sysproxy

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync/atomic"
	"testing"
)

func TestParseWinINet(t *testing.T) {
	cases := []struct {
		name, server, override string
		want                   setting
	}{
		{
			name:     "one proxy for every scheme",
			server:   "127.0.0.1:7890",
			override: "localhost;127.*;10.*;172.16.*;192.168.*;*.local;<local>",
			want: setting{
				http: "http://127.0.0.1:7890", https: "http://127.0.0.1:7890",
				bypass: []string{"localhost", "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/16", "192.168.0.0/16", ".local"},
			},
		},
		{
			name:   "per scheme",
			server: "http=10.1.1.1:8080;https=10.1.1.1:8443;socks=10.1.1.1:1080",
			want:   setting{http: "http://10.1.1.1:8080", https: "http://10.1.1.1:8443"},
		},
		{
			name:   "socks only",
			server: "socks=127.0.0.1:10808",
			want:   setting{http: "socks5://127.0.0.1:10808", https: "socks5://127.0.0.1:10808"},
		},
		{
			name:   "with a scheme",
			server: "http://127.0.0.1:7890",
			want:   setting{http: "http://127.0.0.1:7890", https: "http://127.0.0.1:7890"},
		},
		{name: "empty", server: "  "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseWinINet(c.server, c.override)
			if got.http != c.want.http || got.https != c.want.https || !slices.Equal(got.bypass, c.want.bypass) {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestParseScutil(t *testing.T) {
	out := `<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : localhost
    2 : *.local
    3 : 169.254/16
  }
  ExcludeSimpleHostnames : 1
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}
`
	got := parseScutil(out)
	want := setting{
		http: "http://127.0.0.1:7890", https: "http://127.0.0.1:7890",
		bypass: []string{"127.0.0.1", "localhost", ".local", "169.254/16"},
	}
	if got.http != want.http || got.https != want.https || !slices.Equal(got.bypass, want.bypass) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	socksOnly := parseScutil("<dictionary> {\n  HTTPEnable : 0\n  SOCKSEnable : 1\n  SOCKSPort : 1080\n  SOCKSProxy : ::1\n}\n")
	if socksOnly.http != "socks5://[::1]:1080" || socksOnly.https != "socks5://[::1]:1080" {
		t.Errorf("socks only: got %+v", socksOnly)
	}

	if none := parseScutil("<dictionary> {\n  HTTPEnable : 0\n  HTTPSEnable : 0\n}\n"); none.http != "" || none.https != "" {
		t.Errorf("none enabled: got %+v", none)
	}
}

func TestApplyKeepsEnvironment(t *testing.T) {
	for _, k := range envVars {
		t.Setenv(k, "")
	}
	t.Setenv("NO_PROXY", "*")
	Apply()
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY"} {
		if v := os.Getenv(k); v != "" {
			t.Errorf("%s = %q, want it left unset", k, v)
		}
	}
}

// TestApplyRoutesRequests checks that a request goes through the proxy Apply
// took from the system.
func TestApplyRoutesRequests(t *testing.T) {
	for _, k := range envVars {
		t.Setenv(k, "")
	}
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "example.invalid" {
			proxied.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer proxy.Close()
	host := proxy.Listener.Addr().String()

	orig := readSetting
	readSetting = func() (setting, bool) { return parseWinINet(host, "<local>;*.lan"), true }
	t.Cleanup(func() { readSetting = orig; applied = "" })
	Apply()

	if got := os.Getenv("HTTP_PROXY"); got != "http://"+host {
		t.Fatalf("HTTP_PROXY = %q", got)
	}
	if got := os.Getenv("NO_PROXY"); got != ".lan" {
		t.Errorf("NO_PROXY = %q", got)
	}
	if got := Applied(); got != "http://"+host {
		t.Errorf("Applied() = %q", got)
	}
	// The first call of ProxyFromEnvironment in this test binary, so it reads
	// the variables Apply set.
	res, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}).Get("http://example.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if proxied.Load() != 1 {
		t.Errorf("the request did not reach the proxy")
	}
}
