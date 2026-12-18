//go:build linux || windows

package appproxy

import (
	"net"
	"testing"
)

func TestConnFromThisUser(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := connFromThisUser(s); err != nil {
		t.Fatalf("a connection from this test: %v", err)
	}
}
