package cloud

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
)

// TestScrapeReplyCutShort checks that a site that hangs up mid-reply is
// answered with the backend's "failed to read response" word and logged as a
// warning naming the host, not reported as an error: the connection broke on
// this network or at the site, and the backend retries it.
func TestScrapeReplyCutShort(t *testing.T) {
	nc, _ := newTestKV(t)

	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		// Promises 100 bytes and sends 5.
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort")
		_ = buf.Flush()
	}))
	t.Cleanup(web.Close)

	logDir := t.TempDir()
	logger, err := vllog.NewFileLogger(vlconfig.LoggerConfig{
		Mode: "file", Level: "info", Directory: logDir, FileName: "scraper.log",
	}, "scraper")
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	t.Cleanup(func() { _ = logger.Close() })

	h := newScrapeHandler(logger, &http.Client{Timeout: 10 * time.Second}, nil, nil, nc)
	h.checkTarget = allowAnyScrapeTarget
	sub, err := nc.Subscribe("scrape.requests", h.handleScrapeRequest)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })

	reqData, err := json.Marshal(scrapeRequest{URL: web.URL + "/live", Method: http.MethodGet})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	msg, err := nc.Request("scrape.requests", reqData, 15*time.Second)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	var resp scrapeResponse
	if err := json.Unmarshal(msg.Data, &resp); err != nil {
		t.Fatalf("unmarshal reply: %v", err)
	}
	if !strings.HasPrefix(resp.Error, "failed to read response: ") {
		t.Fatalf("reply error = %q, want the backend's read-failure word", resp.Error)
	}

	raw, err := os.ReadFile(filepath.Join(logDir, "scraper.log"))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	var line string
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.Contains(l, "Failed to read response") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no read-failure line in log:\n%s", raw)
	}
	u, _ := url.Parse(web.URL)
	for _, want := range []string{"level=WARN", "host=" + u.Host, "error="} {
		if !strings.Contains(line, want) {
			t.Errorf("log line missing %q: %s", want, line)
		}
	}
}
