package rtcflv

import (
	"errors"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/vodlabs-io/recorder/internal/appproxy"
)

func TestWebRTCIsRefusedWhileTheProxyIsOn(t *testing.T) {
	t.Cleanup(func() { appproxy.Apply(appproxy.Settings{}, nil) })

	pc, err := NewPeerConnection(webrtc.Configuration{}, PeerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	appproxy.Apply(appproxy.Settings{Enabled: true, Host: "proxy.example", Port: 1080}, nil)
	deadline := time.Now().Add(5 * time.Second)
	for pc.ConnectionState() != webrtc.PeerConnectionStateClosed && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if pc.ConnectionState() != webrtc.PeerConnectionStateClosed {
		t.Fatal("a peer connection outlived the proxy turning on")
	}

	if _, err := NewPeerConnection(webrtc.Configuration{}, PeerOptions{}); !errors.Is(err, ErrProxied) {
		t.Fatalf("err = %v, want ErrProxied", err)
	}
	if err := Refused(); !errors.Is(err, ErrProxied) {
		t.Fatalf("Refused = %v", err)
	}

	appproxy.Apply(appproxy.Settings{}, nil)
	pc2, err := NewPeerConnection(webrtc.Configuration{}, PeerOptions{})
	if err != nil {
		t.Fatalf("with the proxy off: %v", err)
	}
	pc2.Close()
}
