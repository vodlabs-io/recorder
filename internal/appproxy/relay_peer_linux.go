package appproxy

import (
	"errors"
	"fmt"
	"net"
	"os"
)

// connFromThisUser finds the client's socket in the kernel's tables and
// compares its owner with this process's user.
func connFromThisUser(c net.Conn) error {
	client, relay, err := connEnds(c)
	if err != nil {
		return err
	}
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		table, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if uid, ok := procNetOwner(table, client, relay); ok {
			if uid != os.Getuid() {
				return fmt.Errorf("the connection comes from user %d", uid)
			}
			return nil
		}
	}
	return fmt.Errorf("no socket matches the connection from %s", client)
}
