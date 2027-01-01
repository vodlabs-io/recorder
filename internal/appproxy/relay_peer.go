package appproxy

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// errPeerUnknown is the answer where the OS can't say who owns a connection.
var errPeerUnknown = errors.New("this system can't tell which user a local connection comes from")

// connEnds returns the client's and the relay's ends of c, a connection the
// relay accepted.
func connEnds(c net.Conn) (client, relay netip.AddrPort, err error) {
	r, ok1 := c.RemoteAddr().(*net.TCPAddr)
	l, ok2 := c.LocalAddr().(*net.TCPAddr)
	if !ok1 || !ok2 {
		return client, relay, errPeerUnknown
	}
	return unmapAP(r.AddrPort()), unmapAP(l.AddrPort()), nil
}

func unmapAP(ap netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

// procNetOwner finds the socket whose local end is local and remote end is
// remote in a Linux /proc/net/tcp or tcp6 table, and returns its owner's uid.
func procNetOwner(table []byte, local, remote netip.AddrPort) (uid int, ok bool) {
	sc := bufio.NewScanner(bytes.NewReader(table))
	sc.Scan() // the header
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 8 {
			continue
		}
		l, err1 := parseProcNetAddr(f[1])
		r, err2 := parseProcNetAddr(f[2])
		if err1 != nil || err2 != nil || l != local || r != remote {
			continue
		}
		u, err := strconv.Atoi(f[7])
		return u, err == nil
	}
	return 0, false
}

// parseProcNetAddr reads an address as /proc/net/tcp prints it: the IP as
// 32-bit words in host byte order, then the port, all in hex.
func parseProcNetAddr(s string) (netip.AddrPort, error) {
	ipHex, portHex, ok := strings.Cut(s, ":")
	raw, err := hex.DecodeString(ipHex)
	if !ok || err != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.AddrPort{}, errors.New("bad address")
	}
	port, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return netip.AddrPort{}, err
	}
	ip := make([]byte, len(raw))
	for i := 0; i < len(raw); i += 4 {
		binary.NativeEndian.PutUint32(ip[i:], binary.BigEndian.Uint32(raw[i:]))
	}
	a, _ := netip.AddrFromSlice(ip)
	return netip.AddrPortFrom(a.Unmap(), uint16(port)), nil
}

// tcpTableOwner finds the connection from local to remote in a Windows
// MIB_TCPTABLE_OWNER_PID and returns its owning process ID.
func tcpTableOwner(table []byte, local, remote netip.AddrPort) (pid uint32, ok bool) {
	const rowSize = 24
	if len(table) < 4 {
		return 0, false
	}
	n := int(binary.LittleEndian.Uint32(table))
	for i := 0; i < n && 4+(i+1)*rowSize <= len(table); i++ {
		row := table[4+i*rowSize:]
		// Addresses and ports are in network byte order; the rest is native.
		l := netip.AddrPortFrom(netip.AddrFrom4([4]byte(row[4:8])), binary.BigEndian.Uint16(row[8:10]))
		r := netip.AddrPortFrom(netip.AddrFrom4([4]byte(row[12:16])), binary.BigEndian.Uint16(row[16:18]))
		if l == local && r == remote {
			return binary.LittleEndian.Uint32(row[20:24]), true
		}
	}
	return 0, false
}
