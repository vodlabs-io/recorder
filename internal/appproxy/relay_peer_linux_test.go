package appproxy

import (
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestConnFromAnotherUserIsRefused(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root, to run a program as another user")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDialAsHelper$")
	cmd.Env = append(os.Environ(), "APPPROXY_DIAL="+ln.Addr().String())
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("can't run the helper as another user: %v", err)
	}
	defer cmd.Wait()
	defer stdin.Close()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
	s, err := ln.Accept()
	if err != nil {
		t.Fatalf("the helper didn't connect: %v", err)
	}
	defer s.Close()
	if err := connFromThisUser(s); err == nil || !strings.Contains(err.Error(), "user 65534") {
		t.Fatalf("a connection from another user: %v", err)
	}
}

// TestDialAsHelper is the other user's program in TestConnFromAnotherUserIsRefused.
func TestDialAsHelper(t *testing.T) {
	addr := os.Getenv("APPPROXY_DIAL")
	if addr == "" {
		t.Skip("run by TestConnFromAnotherUserIsRefused")
	}
	c, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.Copy(io.Discard, os.Stdin)
}
