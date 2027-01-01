package appproxy

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetExtendedTcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// TCP_TABLE_OWNER_PID_CONNECTIONS: connected sockets with their owners.
const tcpTableOwnerPIDConnections = 4

// connFromThisUser finds the process that owns the client's socket and
// compares its user with this process's.
func connFromThisUser(c net.Conn) error {
	client, relay, err := connEnds(c)
	if err != nil {
		return err
	}
	if !client.Addr().Is4() {
		return errPeerUnknown
	}
	pid, err := tcpOwnerPID(client, relay)
	if err != nil {
		return err
	}
	return processIsThisUser(pid)
}

func tcpOwnerPID(local, remote netip.AddrPort) (uint32, error) {
	if err := procGetExtendedTcpTable.Find(); err != nil {
		return 0, err
	}
	size := uint32(64 << 10)
	for range 4 {
		buf := make([]byte, size)
		r, _, _ := procGetExtendedTcpTable.Call(
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)),
			0, windows.AF_INET, tcpTableOwnerPIDConnections, 0)
		switch windows.Errno(r) {
		case 0:
			if pid, ok := tcpTableOwner(buf, local, remote); ok {
				return pid, nil
			}
			return 0, fmt.Errorf("no socket matches the connection from %s", local)
		case windows.ERROR_INSUFFICIENT_BUFFER:
			size += 16 << 10
		default:
			return 0, fmt.Errorf("reading the TCP table: %w", windows.Errno(r))
		}
	}
	return 0, errors.New("reading the TCP table: it kept growing")
}

func processIsThisUser(pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("opening process %d: %w", pid, err)
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return fmt.Errorf("reading process %d's user: %w", pid, err)
	}
	defer tok.Close()
	them, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("reading process %d's user: %w", pid, err)
	}
	us, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !them.User.Sid.Equals(us.User.Sid) {
		return fmt.Errorf("process %d runs as another user", pid)
	}
	return nil
}
