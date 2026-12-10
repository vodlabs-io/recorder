package sysproxy

import (
	"bufio"
	"net"
	"strings"
)

// parseScutil reads the output of `scutil --proxy`, the macOS proxy setting.
// A scheme without its own proxy goes through the SOCKS one.
func parseScutil(out string) setting {
	kv := map[string]string{}
	var exceptions []string
	inExceptions := false
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		k, v, ok := strings.Cut(line, " : ")
		if !ok {
			if line == "}" {
				inExceptions = false
			}
			continue
		}
		if inExceptions {
			exceptions = append(exceptions, v)
			continue
		}
		if k == "ExceptionsList" {
			inExceptions = strings.HasSuffix(v, "{")
			continue
		}
		kv[k] = v
	}

	proxy := func(prefix, scheme string) string {
		if kv[prefix+"Enable"] != "1" || kv[prefix+"Proxy"] == "" || kv[prefix+"Port"] == "" {
			return ""
		}
		return proxyURL(net.JoinHostPort(kv[prefix+"Proxy"], kv[prefix+"Port"]), scheme)
	}
	s := setting{http: proxy("HTTP", "http"), https: proxy("HTTPS", "http")}
	if socks := proxy("SOCKS", "socks5"); socks != "" {
		if s.http == "" {
			s.http = socks
		}
		if s.https == "" {
			s.https = socks
		}
	}
	s.bypass = bypassList(exceptions)
	return s
}
