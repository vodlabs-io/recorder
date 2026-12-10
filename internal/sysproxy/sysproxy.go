// Package sysproxy points the process's HTTP proxy at the operating system's
// proxy setting, the one a VPN client in "system proxy" mode sets and browsers
// follow. net/http reads only environment variables, so without this the
// recorder connects directly where the browser goes through the proxy.
package sysproxy

import (
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
)

// setting is the system's proxy for each scheme, as proxy URLs, and the hosts
// that bypass it, in NO_PROXY form.
type setting struct {
	http, https string
	bypass      []string
}

// envVars name a proxy configuration. If any is set the environment wins.
var envVars = []string{
	"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy",
	"ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy",
}

var (
	mu      sync.Mutex
	applied string

	readSetting = read // replaced by tests
)

// Apply sets HTTPS_PROXY, HTTP_PROXY and NO_PROXY from the system proxy
// setting, unless the environment already configures a proxy. Child processes
// inherit them. Call it before the first HTTP request: net/http reads these
// variables once.
func Apply() {
	for _, k := range envVars {
		if os.Getenv(k) != "" {
			return
		}
	}
	s, ok := readSetting()
	if !ok || (s.http == "" && s.https == "") {
		return
	}
	set := func(k, v string) {
		if v != "" {
			_ = os.Setenv(k, v)
		}
	}
	set("HTTPS_PROXY", s.https)
	set("HTTP_PROXY", s.http)
	set("NO_PROXY", strings.Join(s.bypass, ","))

	mu.Lock()
	applied = s.https
	if applied == "" {
		applied = s.http
	}
	mu.Unlock()
}

// Applied returns the proxy Apply took from the system, without credentials,
// or "" if it set none.
func Applied() string {
	mu.Lock()
	defer mu.Unlock()
	if u, err := url.Parse(applied); err == nil {
		return u.Redacted()
	}
	return applied
}

// proxyURL turns a "host:port" or a full URL into a proxy URL, defaulting the
// scheme. It returns "" for an entry without a host.
func proxyURL(entry, scheme string) string {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return ""
	}
	if !strings.Contains(entry, "://") {
		entry = scheme + "://" + entry
	}
	u, err := url.Parse(entry)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// bypassEntry turns a system bypass entry into NO_PROXY form, or "" for one
// NO_PROXY cannot express. Loopback and localhost never use the proxy anyway.
func bypassEntry(e string) string {
	e = strings.ToLower(strings.TrimSpace(e))
	switch {
	case e == "" || e == "<local>" || e == "*":
		return ""
	case strings.HasPrefix(e, "*."):
		return e[1:] // ".example.com" matches its subdomains
	}
	// An IPv4 prefix with a trailing wildcard, such as "10.*" or "192.168.*".
	if base, ok := strings.CutSuffix(e, ".*"); ok {
		parts := strings.Split(base, ".")
		if len(parts) > 3 {
			return ""
		}
		for _, p := range parts {
			if n, err := strconv.Atoi(p); err != nil || n < 0 || n > 255 {
				return ""
			}
		}
		bits := 8 * len(parts)
		for len(parts) < 4 {
			parts = append(parts, "0")
		}
		return strings.Join(parts, ".") + "/" + strconv.Itoa(bits)
	}
	if strings.Contains(e, "*") {
		return ""
	}
	return e
}

func bypassList(entries []string) []string {
	var out []string
	for _, e := range entries {
		if b := bypassEntry(e); b != "" {
			out = append(out, b)
		}
	}
	return out
}
