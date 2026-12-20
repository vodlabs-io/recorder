package appproxy

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"testing"
)

// socksServer is a SOCKS5 proxy for tests. It requires user and pass when
// user is set, resolves names through hosts (and nothing else), and records
// every destination it was asked for, as sent.
type socksServer struct {
	t     *testing.T
	ln    net.Listener
	user  string
	pass  string
	hosts map[string]string // name -> host:port to connect to instead
	// reply, when set, is the reply code sent instead of connecting.
	reply byte

	mu       sync.Mutex
	asked    []string // destinations, as host:port, names unresolved
	logins   int
	accepted int
}

func newSOCKSServer(t *testing.T, user, pass string) *socksServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &socksServer{t: t, ln: ln, user: user, pass: pass, hosts: map[string]string{}}
	go s.serve()
	t.Cleanup(func() { ln.Close() })
	return s
}

func (s *socksServer) addr() string { return s.ln.Addr().String() }

func (s *socksServer) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// settings are Settings pointing at the server, with its login.
func (s *socksServer) settings() Settings {
	return Settings{Enabled: true, Host: "127.0.0.1", Port: s.port(), Username: s.user, Password: s.pass}
}

func (s *socksServer) destinations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asked...)
}

func (s *socksServer) loginCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

func (s *socksServer) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.accepted++
		s.mu.Unlock()
		go s.handle(c)
	}
}

func (s *socksServer) handle(c net.Conn) {
	defer c.Close()
	var head [2]byte
	if _, err := io.ReadFull(c, head[:]); err != nil || head[0] != 5 {
		return
	}
	methods := make([]byte, head[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	want := byte(0x00)
	if s.user != "" {
		want = 0x02
	}
	offered := false
	for _, m := range methods {
		offered = offered || m == want
	}
	if !offered {
		c.Write([]byte{5, 0xff})
		return
	}
	c.Write([]byte{5, want})
	if want == 0x02 {
		var vl [2]byte
		if _, err := io.ReadFull(c, vl[:]); err != nil {
			return
		}
		u := make([]byte, vl[1])
		io.ReadFull(c, u)
		var pl [1]byte
		io.ReadFull(c, pl[:])
		p := make([]byte, pl[0])
		io.ReadFull(c, p)
		if string(u) != s.user || string(p) != s.pass {
			c.Write([]byte{1, 1})
			return
		}
		s.mu.Lock()
		s.logins++
		s.mu.Unlock()
		c.Write([]byte{1, 0})
	}

	var req [4]byte
	if _, err := io.ReadFull(c, req[:]); err != nil || req[1] != 1 {
		return
	}
	var host string
	switch req[3] {
	case 1, 4:
		b := make([]byte, map[byte]int{1: 4, 4: 16}[req[3]])
		io.ReadFull(c, b)
		a, _ := netip.AddrFromSlice(b)
		host = a.String()
	case 3:
		var n [1]byte
		io.ReadFull(c, n[:])
		b := make([]byte, n[0])
		io.ReadFull(c, b)
		host = string(b)
	default:
		return
	}
	var pb [2]byte
	io.ReadFull(c, pb[:])
	dest := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(pb[:]))))
	s.mu.Lock()
	s.asked = append(s.asked, dest)
	s.mu.Unlock()

	if s.reply != 0 {
		c.Write([]byte{5, s.reply, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	to, ok := s.hosts[host]
	if !ok {
		c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0}) // host unreachable
		return
	}
	up, err := net.Dial("tcp", to)
	if err != nil {
		c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
	go func() { io.Copy(up, c); up.Close() }()
	io.Copy(c, up)
}
