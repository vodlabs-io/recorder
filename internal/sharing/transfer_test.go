package sharing

import (
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/appproxy"
)

// Pieces go through the recorder's proxy while it is on.
func TestTransfersUseTheProxy(t *testing.T) {
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	reached := make(chan struct{})
	go func() {
		if c, err := proxy.Accept(); err == nil {
			close(reached)
			c.Close()
		}
	}()

	t.Cleanup(func() { appproxy.Apply(appproxy.Settings{}, nil) })
	appproxy.Apply(appproxy.Settings{Enabled: true, Host: "127.0.0.1", Port: proxy.Addr().(*net.TCPAddr).Port}, nil)

	client := TransferClient()
	client.Timeout = 10 * time.Second
	req, err := http.NewRequest(http.MethodGet, "https://cache.example.com/piece", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("a proxy that hangs up still answered")
	}
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy was never asked")
	}
}
