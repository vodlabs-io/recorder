package appproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync/atomic"
	"time"
)

const socksVersion = 0x05

// SOCKS5 methods and reply codes the relay uses (RFC 1928, RFC 1929).
const (
	socksNoAuth        = 0x00
	socksUserPass      = 0x02
	socksNoMethod      = 0xff
	socksOK            = 0x00
	socksFailure       = 0x01
	socksNotAllowed    = 0x02
	socksTimedOut      = 0x06
	socksNoCommand     = 0x07
	socksNoAddressType = 0x08
)

// peerIsThisUser returns nil when the program on the other end of c, a
// connection from this computer, runs as the same OS user as Recorder.
var peerIsThisUser = connFromThisUser

// lastPeerWarning limits the log to one refused program a minute.
var lastPeerWarning atomic.Int64

// relaySOCKS serves a SOCKS5 client on c. One that offers a username and
// password must sign in with the key (any username); one that offers no
// sign-in must run as this OS user.
func relaySOCKS(c net.Conn, br *bufio.Reader, key string, log *slog.Logger) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	switch {
	case bytes.IndexByte(methods, socksUserPass) >= 0:
		if _, err := c.Write([]byte{socksVersion, socksUserPass}); err != nil || !socksKeyAuth(c, br, key) {
			return
		}
	case bytes.IndexByte(methods, socksNoAuth) >= 0:
		if err := peerIsThisUser(c); err != nil {
			if now := time.Now().UnixNano(); now-lastPeerWarning.Load() > int64(time.Minute) {
				lastPeerWarning.Store(now)
				log.Warn("The proxy relay refused a program it can't tell runs as this user", "error", err)
			}
			_, _ = c.Write([]byte{socksVersion, socksNoMethod})
			return
		}
		if _, err := c.Write([]byte{socksVersion, socksNoAuth}); err != nil {
			return
		}
	default:
		_, _ = c.Write([]byte{socksVersion, socksNoMethod})
		return
	}

	target, code := readSOCKSRequest(br)
	if code == socksOK {
		host, _, _ := net.SplitHostPort(target)
		if IsLoopback(host) {
			code = socksNotAllowed
		}
	}
	if code != socksOK {
		writeSOCKSReply(c, code)
		return
	}
	_ = c.SetReadDeadline(time.Time{})

	ctx, cancel := context.WithTimeout(context.Background(), relayDialTimeout)
	up, err := dialThroughProxy(ctx, target)
	cancel()
	if err != nil {
		log.Debug("Proxy relay could not connect", "target", target, "error", err)
		writeSOCKSReply(c, socksReplyFor(err))
		return
	}
	defer up.Close()
	if err := writeSOCKSReply(c, socksOK); err != nil {
		return
	}
	splice(c, br, up)
}

// socksKeyAuth reads a username/password sign-in and answers it: accepted
// when the password is the key.
func socksKeyAuth(c net.Conn, br *bufio.Reader, key string) bool {
	read := func() ([]byte, bool) {
		var n [1]byte
		if _, err := io.ReadFull(br, n[:]); err != nil {
			return nil, false
		}
		b := make([]byte, n[0])
		_, err := io.ReadFull(br, b)
		return b, err == nil
	}
	var ver [1]byte
	if _, err := io.ReadFull(br, ver[:]); err != nil || ver[0] != 0x01 {
		return false
	}
	if _, ok := read(); !ok {
		return false
	}
	pass, ok := read()
	if !ok {
		return false
	}
	if subtle.ConstantTimeCompare(pass, []byte(key)) != 1 {
		_, _ = c.Write([]byte{0x01, 0x01})
		return false
	}
	_, err := c.Write([]byte{0x01, 0x00})
	return err == nil
}

// readSOCKSRequest reads a SOCKS5 request and returns its destination as
// host:port, or the reply code that refuses it. Only CONNECT is served.
func readSOCKSRequest(br *bufio.Reader) (string, byte) {
	var h [4]byte
	if _, err := io.ReadFull(br, h[:]); err != nil || h[0] != socksVersion {
		return "", socksFailure
	}
	var host string
	switch h[3] {
	case 0x01:
		var a [4]byte
		if _, err := io.ReadFull(br, a[:]); err != nil {
			return "", socksFailure
		}
		host = netip.AddrFrom4(a).String()
	case 0x04:
		var a [16]byte
		if _, err := io.ReadFull(br, a[:]); err != nil {
			return "", socksFailure
		}
		host = netip.AddrFrom16(a).Unmap().String()
	case 0x03:
		var n [1]byte
		if _, err := io.ReadFull(br, n[:]); err != nil || n[0] == 0 {
			return "", socksFailure
		}
		name := make([]byte, n[0])
		if _, err := io.ReadFull(br, name); err != nil {
			return "", socksFailure
		}
		host = string(name)
	default:
		return "", socksNoAddressType
	}
	var p [2]byte
	if _, err := io.ReadFull(br, p[:]); err != nil {
		return "", socksFailure
	}
	if h[1] != 0x01 {
		return "", socksNoCommand
	}
	port := int(p[0])<<8 | int(p[1])
	if port == 0 {
		return "", socksFailure
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), socksOK
}

// writeSOCKSReply answers a request with code and no bound address.
func writeSOCKSReply(c net.Conn, code byte) error {
	_, err := c.Write([]byte{socksVersion, code, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err
}

// socksReplyFor passes on the upstream proxy's own refusal, or reports how
// reaching it failed.
func socksReplyFor(err error) byte {
	var re *ReplyError
	switch {
	case errors.As(err, &re):
		return re.Code
	case isTimeout(err), errors.Is(err, context.DeadlineExceeded):
		return socksTimedOut
	default:
		return socksFailure
	}
}
