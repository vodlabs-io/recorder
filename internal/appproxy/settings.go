package appproxy

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

// maxCredentialLen is the longest username or password SOCKS5 can carry
// (RFC 1929: one length byte each).
const maxCredentialLen = 255

// Settings are the user's proxy settings: a SOCKS5 server and, when it asks
// for them, a username and password.
type Settings struct {
	Enabled  bool
	Host     string
	Port     int
	Username string
	Password string
}

// FieldError is a setting the user has to correct.
type FieldError struct {
	Field   string // "host", "port", "username" or "password"
	Message string
}

func (e *FieldError) Error() string { return e.Message }

// Normalize validates s and returns it with the host in canonical form: an IP
// address as Go prints it, a name in lower-case ASCII. Empty fields are
// allowed while the proxy is off, so a turned-off proxy keeps what was typed.
func (s Settings) Normalize() (Settings, error) {
	s.Host = strings.TrimSpace(s.Host)
	s.Username = strings.TrimSpace(s.Username)
	if s.Host == "" {
		if s.Enabled {
			return s, &FieldError{"host", "Enter the proxy server's name or address."}
		}
	} else {
		h, problem := normalizeHost(s.Host)
		if problem != "" {
			return s, &FieldError{"host", problem}
		}
		s.Host = h
	}
	if s.Port < 0 || s.Port > 65535 || (s.Port == 0 && (s.Enabled || s.Host != "")) {
		return s, &FieldError{"port", "Enter a port from 1 to 65535."}
	}
	if len(s.Username) > maxCredentialLen {
		return s, &FieldError{"username", "The username can be at most 255 bytes long."}
	}
	if len(s.Password) > maxCredentialLen {
		return s, &FieldError{"password", "The password can be at most 255 bytes long."}
	}
	if s.Username == "" && s.Password != "" {
		return s, &FieldError{"username", "Enter the username that goes with the password."}
	}
	return s, nil
}

// normalizeHost accepts a host name or an IP address, IPv6 with or without
// brackets, and nothing else: no scheme, port, path or login. It returns what
// is wrong with h, if anything, as a message for the user.
func normalizeHost(h string) (string, string) {
	if strings.Contains(h, "://") {
		return "", "Enter only the server's name or address, without socks5://."
	}
	if strings.ContainsAny(h, "@/?# \t") {
		return "", "Enter only the server's name or address."
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if a, err := netip.ParseAddr(h); err == nil {
		if a.Zone() != "" {
			return "", "Enter the address without a zone (%)."
		}
		return a.Unmap().String(), ""
	}
	if strings.Contains(h, ":") {
		return "", "Enter the port in its own field."
	}
	ascii, err := idna.Lookup.ToASCII(strings.TrimSuffix(h, "."))
	if err != nil || ascii == "" || len(ascii) > 253 {
		return "", "That isn't a valid server name."
	}
	return strings.ToLower(ascii), ""
}

// Address is the proxy's host:port.
func (s Settings) Address() string {
	return net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
}

// URL is the proxy as net/http takes it. socks5h: the proxy resolves host
// names, so no lookup happens on this machine.
func (s Settings) URL() *url.URL {
	u := &url.URL{Scheme: "socks5h", Host: s.Address()}
	if s.Username != "" {
		u.User = url.UserPassword(s.Username, s.Password)
	}
	return u
}

// String describes the proxy for logs and messages, without its login.
func (s Settings) String() string {
	if !s.Enabled {
		return "off"
	}
	d := "SOCKS5 proxy " + s.Address()
	if s.Username != "" {
		d += " (with a username and password)"
	}
	return d
}

// Describe is a proxy URL for logs: its scheme and address, never its login.
func Describe(u *url.URL) string {
	if u == nil {
		return "none"
	}
	return u.Scheme + "://" + u.Host
}

// ParseLink splits a pasted proxy link into settings: socks5://user:pass@host:port
// (also socks5h:// and socks://), user:pass@host:port, host:port, or the
// host:port:user:pass form proxy sellers list. The result still needs
// Normalize.
func ParseLink(raw string) (Settings, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Settings{}, errors.New("empty proxy link")
	}
	lower := strings.ToLower(raw)
	if i := strings.Index(lower, "://"); i >= 0 {
		switch lower[:i] {
		case "socks5", "socks5h", "socks":
		default:
			return Settings{}, fmt.Errorf("%s:// isn't a SOCKS5 proxy", raw[:i])
		}
		return parseAuthority(raw[i+3:])
	}
	if strings.Contains(raw, "@") || strings.HasPrefix(raw, "[") {
		return parseAuthority(raw)
	}
	parts := strings.Split(raw, ":")
	switch len(parts) {
	case 2:
		return parseAuthority(raw)
	case 4:
		port, err := strconv.Atoi(parts[1])
		if err != nil {
			return Settings{}, fmt.Errorf("%q isn't a port", parts[1])
		}
		return Settings{Host: parts[0], Port: port, Username: parts[2], Password: parts[3]}, nil
	}
	return Settings{}, errors.New("not a proxy link")
}

// parseAuthority reads [user[:pass]@]host:port, with %-escapes in the login.
func parseAuthority(a string) (Settings, error) {
	a = strings.TrimRight(a, "/")
	u, err := url.Parse("socks5://" + a)
	if err != nil {
		return Settings{}, errors.New("not a proxy link")
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return Settings{}, errors.New("a proxy link has no path")
	}
	var s Settings
	s.Host = u.Hostname()
	if p := u.Port(); p != "" {
		if s.Port, err = strconv.Atoi(p); err != nil {
			return Settings{}, fmt.Errorf("%q isn't a port", p)
		}
	}
	if u.User != nil {
		s.Username = u.User.Username()
		s.Password, _ = u.User.Password()
	}
	return s, nil
}
