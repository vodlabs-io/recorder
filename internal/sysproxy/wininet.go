package sysproxy

import "strings"

// parseWinINet reads the Windows proxy setting: ProxyServer is either one
// "host:port" for every scheme or "http=host:port;https=host:port;socks=...",
// and ProxyOverride is a ";"-separated bypass list. A scheme without its own
// entry goes through the SOCKS one, as Windows does.
func parseWinINet(server, override string) setting {
	var s setting
	server = strings.TrimSpace(server)
	if server == "" {
		return s
	}
	if !strings.Contains(server, "=") {
		p := proxyURL(server, "http")
		s.http, s.https = p, p
	} else {
		var socks string
		for _, part := range strings.Split(server, ";") {
			k, v, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "http":
				s.http = proxyURL(v, "http")
			case "https":
				s.https = proxyURL(v, "http")
			case "socks":
				socks = proxyURL(v, "socks5")
			}
		}
		if s.http == "" {
			s.http = socks
		}
		if s.https == "" {
			s.https = socks
		}
	}
	s.bypass = bypassList(strings.Split(override, ";"))
	return s
}
