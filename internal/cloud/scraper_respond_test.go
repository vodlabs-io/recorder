package cloud

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/nats-io/nats.go"
)

func TestRespondFailedLevel(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nats.ErrConnectionClosed, "level=WARN"},
		{fmt.Errorf("respond: %w", nats.ErrConnectionDraining), "level=WARN"},
		{errors.New("nats: maximum payload exceeded"), "level=ERROR"},
	} {
		var buf bytes.Buffer
		respondFailed(slog.New(slog.NewTextHandler(&buf, nil)), "Failed to send scrape response", tc.err)
		if !strings.Contains(buf.String(), tc.want) {
			t.Errorf("%v logged %q, want %s", tc.err, buf.String(), tc.want)
		}
	}
}
