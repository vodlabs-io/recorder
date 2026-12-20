package appproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"
)

// Errors from the SOCKS5 handshake, each a different thing for the user to fix.
var (
	ErrNotSOCKS5      = errors.New("the server didn't answer as a SOCKS5 proxy; check the port (an HTTP proxy won't do)")
	ErrAuthRequired   = errors.New("the proxy asks for a username and password")
	ErrNoAuthMethod   = errors.New("the proxy accepts none of the sign-in methods Recorder offers")
	ErrAuthRejected   = errors.New("the proxy rejected the username or password")
	ErrTargetTooLong  = errors.New("the destination's name is too long for SOCKS5")
	errBadSOCKSAnswer = errors.New("the proxy sent an answer Recorder doesn't understand")
)

// ReplyError is a SOCKS5 proxy's refusal to connect to a destination.
type ReplyError struct {
	Code   byte
	Target string
}

func (e *ReplyError) Error() string {
	var why string
	switch e.Code {
	case 0x01:
		why = "a general failure"
	case 0x02:
		why = "its rules don't allow it"
	case 0x03:
		why = "the network is unreachable"
	case 0x04:
		why = "the host is unreachable"
	case 0x05:
		why = "the connection was refused"
	case 0x06:
		why = "it timed out"
	case 0x07:
		why = "it doesn't support connecting"
	case 0x08:
		why = "it doesn't support the address type"
	default:
		why = fmt.Sprintf("code %d", e.Code)
	}
	return fmt.Sprintf("the proxy couldn't connect to %s: %s", e.Target, why)
}

// socksConnect runs the SOCKS5 handshake on conn, signing in with user and
// pass if the proxy asks, and has the proxy connect to target, a host:port.
// A host name is sent as it is, for the proxy to resolve.
func socksConnect(ctx context.Context, conn net.Conn, user, pass, target string) error {
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
		defer conn.SetDeadline(time.Time{})
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	dl, _ := ctx.Deadline()
	err := handshake(conn, user, pass, target, dl)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// greetingTimeout bounds the wait for the answer to the greeting: a server
// that isn't a SOCKS5 proxy, such as an HTTP proxy, often waits for more.
var greetingTimeout = 5 * time.Second

func handshake(conn net.Conn, user, pass, target string, dl time.Time) error {
	if len(user) > maxCredentialLen || len(pass) > maxCredentialLen {
		return errors.New("the username or password is too long for SOCKS5")
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("bad port in %q", target)
	}

	methods := []byte{0x00}
	if user != "" {
		methods = append(methods, 0x02)
	}
	if _, err := conn.Write(append([]byte{0x05, byte(len(methods))}, methods...)); err != nil {
		return err
	}
	greet := time.Now().Add(greetingTimeout)
	if !dl.IsZero() && dl.Before(greet) {
		greet = dl
	}
	_ = conn.SetReadDeadline(greet)
	var sel [2]byte
	if _, err := io.ReadFull(conn, sel[:]); err != nil {
		if isTimeout(err) && (dl.IsZero() || time.Now().Before(dl)) {
			return ErrNotSOCKS5
		}
		return notSOCKS(err)
	}
	_ = conn.SetReadDeadline(dl)
	if sel[0] != 0x05 {
		return ErrNotSOCKS5
	}
	switch sel[1] {
	case 0x00:
	case 0x02:
		if user == "" {
			return ErrAuthRequired
		}
		msg := []byte{0x01, byte(len(user))}
		msg = append(msg, user...)
		msg = append(msg, byte(len(pass)))
		msg = append(msg, pass...)
		if _, err := conn.Write(msg); err != nil {
			return err
		}
		var res [2]byte
		if _, err := io.ReadFull(conn, res[:]); err != nil {
			// Some proxies close the connection instead of answering a
			// failed sign-in.
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return ErrAuthRejected
			}
			return err
		}
		if res[1] != 0x00 {
			return ErrAuthRejected
		}
	case 0xff:
		if user == "" {
			return ErrAuthRequired
		}
		return ErrNoAuthMethod
	default:
		return ErrNoAuthMethod
	}

	req := []byte{0x05, 0x01, 0x00}
	if a, err := netip.ParseAddr(host); err == nil {
		a = a.Unmap()
		if a.Is4() {
			req = append(req, 0x01)
		} else {
			req = append(req, 0x04)
		}
		req = append(req, a.AsSlice()...)
	} else {
		if len(host) > 255 {
			return ErrTargetTooLong
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return err
	}

	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return err
	}
	if head[0] != 0x05 {
		return errBadSOCKSAnswer
	}
	if head[1] != 0x00 {
		return &ReplyError{Code: head[1], Target: target}
	}
	var skip int
	switch head[3] {
	case 0x01:
		skip = 4
	case 0x04:
		skip = 16
	case 0x03:
		var n [1]byte
		if _, err := io.ReadFull(conn, n[:]); err != nil {
			return err
		}
		skip = int(n[0])
	default:
		return errBadSOCKSAnswer
	}
	_, err = io.ReadFull(conn, make([]byte, skip+2))
	return err
}

// notSOCKS reads a connection that closed before answering the greeting as a
// server that isn't a SOCKS5 proxy.
func notSOCKS(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrNotSOCKS5
	}
	return err
}
