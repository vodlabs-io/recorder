package session

import (
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlerror"
)

func TestSessionFailureLevel(t *testing.T) {
	cases := []struct {
		err    error
		status streamer.LiveStatus
		want   slog.Level
	}{
		{errors.New("stream is restricted"), streamer.StatusRestricted, slog.LevelWarn},
		{errors.New("stream needs a platform login"), streamer.StatusAuthRequired, slog.LevelWarn},
		{errors.New("streamer account is unavailable"), streamer.StatusDefunct, slog.LevelWarn},
		{errors.New("status is unknown"), streamer.StatusUnknown, slog.LevelError},
		{fmt.Errorf("part: %w", vlerror.ErrWriteFailed), streamer.StatusRestricted, slog.LevelError},
	}
	for _, c := range cases {
		if got := sessionFailureLevel(c.err, c.status); got != c.want {
			t.Errorf("sessionFailureLevel(%v, %s) = %v, want %v", c.err, c.status, got, c.want)
		}
	}
}

func TestFailureCause(t *testing.T) {
	cases := []struct {
		err    error
		status streamer.LiveStatus
		want   string
	}{
		{(&worker{recAttempts: 2}).nothingRecorded(), streamer.StatusOffline, "nothing-recorded"},
		{fmt.Errorf("%w: %w", errPartInit, errors.New("mkdir: permission denied")), streamer.StatusLive, "part-init"},
		{fmt.Errorf("%w: %w", errStreamInit, errors.New("no streams")), streamer.StatusLive, "stream-init"},
		{fmt.Errorf("%w: %w", errNoVariant, errors.New("vp9")), streamer.StatusLive, "no-variant"},
		{fmt.Errorf("part: %w", vlerror.ErrWriteFailed), streamer.StatusRestricted, "write-failed"},
		{errors.New("stream is restricted"), streamer.StatusRestricted, "status-restricted"},
		{errors.New("stream needs a platform login"), streamer.StatusAuthRequired, "status-auth_required"},
		{errors.New("status is unknown"), streamer.StatusUnknown, "other"},
	}
	for _, c := range cases {
		if got := failureCause(c.err, c.status); got != c.want {
			t.Errorf("failureCause(%v, %s) = %q, want %q", c.err, c.status, got, c.want)
		}
	}
}

func TestNothingRecordedSaysWhy(t *testing.T) {
	cases := []struct {
		w    *worker
		want string
	}{
		{&worker{}, "the stream ended before anything was recorded: no recording was attempted"},
		{&worker{recAttempts: 3}, "the stream ended before anything was recorded in 3 attempts"},
		{&worker{recAttempts: 3, lastPartErr: errors.New("playlist status 403")},
			"the stream ended before anything was recorded in 3 attempts; the last ended with: playlist status 403"},
	}
	for _, c := range cases {
		if got := c.w.nothingRecorded().Error(); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
}
