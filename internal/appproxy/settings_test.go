package appproxy

import (
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	long := strings.Repeat("x", 256)
	tests := []struct {
		name  string
		in    Settings
		host  string
		field string // the field rejected, "" for none
	}{
		{"name", Settings{Enabled: true, Host: " Proxy.Example.COM ", Port: 1080}, "proxy.example.com", ""},
		{"trailing dot", Settings{Enabled: true, Host: "proxy.example.com.", Port: 1080}, "proxy.example.com", ""},
		{"ipv4", Settings{Enabled: true, Host: "203.0.113.7", Port: 1080}, "203.0.113.7", ""},
		{"ipv6 bracketed", Settings{Enabled: true, Host: "[2001:DB8::1]", Port: 1080}, "2001:db8::1", ""},
		{"ipv6 bare", Settings{Enabled: true, Host: "2001:db8::1", Port: 1080}, "2001:db8::1", ""},
		{"mapped ipv4", Settings{Enabled: true, Host: "::ffff:203.0.113.7", Port: 1080}, "203.0.113.7", ""},
		{"idn", Settings{Enabled: true, Host: "прокси.пример", Port: 1080}, "xn--h1adldfi.xn--e1afmkfd", ""},
		{"loopback proxy", Settings{Enabled: true, Host: "localhost", Port: 9050}, "localhost", ""},
		{"off and empty", Settings{}, "", ""},
		{"on without host", Settings{Enabled: true, Port: 1080}, "", "host"},
		{"scheme", Settings{Enabled: true, Host: "socks5://proxy.example", Port: 1080}, "", "host"},
		{"login in host", Settings{Enabled: true, Host: "u:p@proxy.example", Port: 1080}, "", "host"},
		{"port in host", Settings{Enabled: true, Host: "proxy.example:1080", Port: 1080}, "", "host"},
		{"path", Settings{Enabled: true, Host: "proxy.example/x", Port: 1080}, "", "host"},
		{"zone", Settings{Enabled: true, Host: "fe80::1%en0", Port: 1080}, "", "host"},
		{"bad name", Settings{Enabled: true, Host: "-bad-.example", Port: 1080}, "", "host"},
		{"no port", Settings{Enabled: true, Host: "proxy.example"}, "", "port"},
		{"port too big", Settings{Enabled: true, Host: "proxy.example", Port: 65536}, "", "port"},
		{"off keeps host, needs port", Settings{Host: "proxy.example"}, "", "port"},
		{"username too long", Settings{Enabled: true, Host: "p.example", Port: 1, Username: long}, "", "username"},
		{"password too long", Settings{Enabled: true, Host: "p.example", Port: 1, Username: "u", Password: long}, "", "password"},
		{"password without username", Settings{Enabled: true, Host: "p.example", Port: 1, Password: "p"}, "", "username"},
		{"255 bytes each", Settings{Enabled: true, Host: "p.example", Port: 1, Username: long[:255], Password: long[:255]}, "p.example", ""},
		{"empty password", Settings{Enabled: true, Host: "p.example", Port: 1, Username: "u"}, "p.example", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.in.Normalize()
			if tt.field != "" {
				fe, ok := err.(*FieldError)
				if !ok || fe.Field != tt.field {
					t.Fatalf("err = %v, want a %s error", err, tt.field)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Host != tt.host {
				t.Fatalf("host = %q, want %q", got.Host, tt.host)
			}
		})
	}
}

func TestNormalizeKeepsThePasswordAsTyped(t *testing.T) {
	s, err := Settings{Enabled: true, Host: "p.example", Port: 1, Username: " u ", Password: " p "}.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	if s.Username != "u" || s.Password != " p " {
		t.Fatalf("username %q, password %q", s.Username, s.Password)
	}
}

func TestParseLink(t *testing.T) {
	tests := []struct {
		in   string
		want Settings
		bad  bool
	}{
		{in: "socks5://alice:pa%3Ass@proxy.example:1080", want: Settings{Host: "proxy.example", Port: 1080, Username: "alice", Password: "pa:ss"}},
		{in: "socks5h://proxy.example:1080/", want: Settings{Host: "proxy.example", Port: 1080}},
		{in: "SOCKS://u@[2001:db8::1]:9050", want: Settings{Host: "2001:db8::1", Port: 9050, Username: "u"}},
		{in: "alice:secret@proxy.example:1080", want: Settings{Host: "proxy.example", Port: 1080, Username: "alice", Password: "secret"}},
		{in: "proxy.example:1080", want: Settings{Host: "proxy.example", Port: 1080}},
		{in: "proxy.example:1080:alice:secret", want: Settings{Host: "proxy.example", Port: 1080, Username: "alice", Password: "secret"}},
		{in: "http://proxy.example:8080", bad: true},
		{in: "proxy.example", bad: true},
		{in: "socks5://proxy.example:1080/path", bad: true},
		{in: "proxy.example:port:alice:secret", bad: true},
		{in: "", bad: true},
	}
	for _, tt := range tests {
		got, err := ParseLink(tt.in)
		if tt.bad {
			if err == nil {
				t.Errorf("%q: parsed as %+v, want an error", tt.in, got)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("%q = %+v, %v; want %+v", tt.in, got, err, tt.want)
		}
	}
}

func TestStringAndDescribeLeaveOutTheLogin(t *testing.T) {
	s := Settings{Enabled: true, Host: "p.example", Port: 1080, Username: "alice", Password: "secret"}
	for _, text := range []string{s.String(), Describe(s.URL())} {
		if strings.Contains(text, "alice") || strings.Contains(text, "secret") {
			t.Errorf("%q shows the login", text)
		}
	}
	if Describe(s.URL()) != "socks5h://p.example:1080" {
		t.Errorf("Describe = %q", Describe(s.URL()))
	}
}
