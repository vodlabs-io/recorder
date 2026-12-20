//go:build !linux && !windows

package appproxy

import "net"

func connFromThisUser(net.Conn) error { return errPeerUnknown }
