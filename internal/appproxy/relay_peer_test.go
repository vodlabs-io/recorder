package appproxy

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestProcNetOwner(t *testing.T) {
	if binary.NativeEndian.Uint16([]byte{1, 0}) != 1 {
		t.Skip("the sample tables are from a little-endian machine")
	}
	// From /proc/net/tcp and tcp6 on an x86-64 machine: the relay on 37311,
	// a client on 51544, and an IPv6 client on 51600 with a v4-mapped address.
	tcp := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:91BF 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 41001 1 0000000000000000 100 0 0 10 0
   1: 0100007F:91BF 0100007F:C958 01 00000000:00000000 00:00000000 00000000  1000        0 41003 1 0000000000000000 20 4 30 10 -1
   2: 0100007F:C958 0100007F:91BF 01 00000000:00000000 00:00000000 00000000  1001        0 41002 1 0000000000000000 20 4 30 10 -1
`
	tcp6 := `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0000000000000000FFFF00000100007F:C990 0000000000000000FFFF00000100007F:91BF 01 00000000:00000000 00:00000000 00000000  1002        0 41005 1 0000000000000000 20 4 30 10 -1
`
	relay := netip.MustParseAddrPort("127.0.0.1:37311")
	if uid, ok := procNetOwner([]byte(tcp), netip.MustParseAddrPort("127.0.0.1:51544"), relay); !ok || uid != 1001 {
		t.Errorf("client: %d %v", uid, ok)
	}
	if uid, ok := procNetOwner([]byte(tcp6), netip.MustParseAddrPort("127.0.0.1:51600"), relay); !ok || uid != 1002 {
		t.Errorf("v4-mapped client: %d %v", uid, ok)
	}
	if _, ok := procNetOwner([]byte(tcp), netip.MustParseAddrPort("127.0.0.1:51545"), relay); ok {
		t.Error("matched a socket that isn't there")
	}
}

func TestTCPTableOwner(t *testing.T) {
	row := func(local, remote string, pid uint32) []byte {
		l, r := netip.MustParseAddrPort(local), netip.MustParseAddrPort(remote)
		b := make([]byte, 24)
		binary.LittleEndian.PutUint32(b[0:], 5) // ESTABLISHED
		copy(b[4:8], l.Addr().AsSlice())
		binary.BigEndian.PutUint16(b[8:], l.Port())
		copy(b[12:16], r.Addr().AsSlice())
		binary.BigEndian.PutUint16(b[16:], r.Port())
		binary.LittleEndian.PutUint32(b[20:], pid)
		return b
	}
	table := binary.LittleEndian.AppendUint32(nil, 3)
	table = append(table, row("127.0.0.1:37311", "127.0.0.1:51544", 100)...)
	table = append(table, row("127.0.0.1:51544", "127.0.0.1:37311", 4242)...)
	table = append(table, row("192.168.1.5:51544", "93.184.216.34:443", 7)...)

	relay := netip.MustParseAddrPort("127.0.0.1:37311")
	if pid, ok := tcpTableOwner(table, netip.MustParseAddrPort("127.0.0.1:51544"), relay); !ok || pid != 4242 {
		t.Errorf("client: %d %v", pid, ok)
	}
	if _, ok := tcpTableOwner(table, netip.MustParseAddrPort("127.0.0.1:51545"), relay); ok {
		t.Error("matched a socket that isn't there")
	}
	if _, ok := tcpTableOwner(table[:30], netip.MustParseAddrPort("127.0.0.1:51544"), relay); ok {
		t.Error("read past a short table")
	}
}
