package appproxy

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestEveryClientFollowsTheProxySetting scans the recorder's code for ways to
// reach the network that would get around this package. A new client either
// uses http.DefaultTransport, or picks its proxy with Proxy and opens its
// connections with DialContext; then it belongs on a list below.
func TestEveryClientFollowsTheProxySetting(t *testing.T) {
	rules := []struct {
		pattern *regexp.Regexp
		allowed []string // files that may match, as root-relative paths
		needs   string   // or: each file that matches must also contain this
		why     string
	}{
		{
			pattern: regexp.MustCompile(`http\.ProxyFromEnvironment`),
			allowed: []string{"internal/appproxy/egress.go"},
			why:     "pick the proxy with appproxy.Proxy",
		},
		{
			pattern: regexp.MustCompile(`&http\.Transport\{`),
			allowed: []string{"internal/writer/flv/client.go", "internal/cloud/scrape_guard.go", "internal/browsertls/browsertls.go"},
			why:     "clone http.DefaultTransport, or set Proxy: appproxy.Proxy and DialContext: appproxy.DialContext(...)",
		},
		{
			pattern: regexp.MustCompile(`\bnet\.(Dial|DialTimeout|DialTCP|DialUDP|ListenPacket|ListenUDP)\(|\btls\.Dial(WithDialer)?\(`),
			why:     "dial with appproxy.Dial or proxydial",
		},
		{
			pattern: regexp.MustCompile(`net\.Dialer\{`),
			allowed: []string{"internal/appproxy/egress.go"},
			needs:   "appproxy.DialContext(",
			why:     "pass the dialer through appproxy.DialContext",
		},
		{
			pattern: regexp.MustCompile(`webrtc\.NewAPI|webrtc\.NewPeerConnection\(|api\.NewPeerConnection\(`),
			allowed: []string{"internal/rtcflv/receiver.go"},
			why:     "use rtcflv.NewPeerConnection, which refuses while the proxy is on",
		},
	}

	root := filepath.Join("..", "..")
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			src := string(b)
			for _, r := range rules {
				if !r.pattern.MatchString(src) {
					continue
				}
				ok := false
				for _, a := range r.allowed {
					ok = ok || a == rel
				}
				if !ok && r.needs != "" && strings.Contains(src, r.needs) {
					ok = true
				}
				if !ok {
					t.Errorf("%s: %s would get around the proxy setting; %s", rel, r.pattern.FindString(src), r.why)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
