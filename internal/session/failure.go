package session

import (
	"errors"
	"fmt"

	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlerror"
)

// Errors a session can end with, each its own failure cause.
var (
	errNothingRecorded = errors.New("the stream ended before anything was recorded")
	errStreamInit      = errors.New("failed to initialize stream")
	errPartInit        = errors.New("failed to initialize part")
	errNoVariant       = errors.New("no variant to record in a codec the recorder can convert")
)

// failureCause names why a session failed, for the "cause" log attribute. A
// status that ends sessions (see sessionFailureLevel) is the cause when the
// error names no other.
func failureCause(err error, status streamer.LiveStatus) string {
	switch {
	case errors.Is(err, vlerror.ErrWriteFailed):
		return "write-failed"
	case errors.Is(err, errNothingRecorded):
		return "nothing-recorded"
	case errors.Is(err, errStreamInit):
		return "stream-init"
	case errors.Is(err, errPartInit):
		return "part-init"
	case errors.Is(err, errNoVariant):
		return "no-variant"
	}
	switch status {
	case streamer.StatusRestricted, streamer.StatusAuthRequired, streamer.StatusInvalid,
		streamer.StatusUnavailable, streamer.StatusDefunct:
		return "status-" + string(status)
	}
	return "other"
}

// nothingRecorded is the error for a session that ends with no bytes: it
// counts the attempts made and gives the last one's error.
func (w *worker) nothingRecorded() error {
	if w.recAttempts == 0 {
		return fmt.Errorf("%w: no recording was attempted", errNothingRecorded)
	}
	if w.lastPartErr == nil {
		return fmt.Errorf("%w in %d attempts", errNothingRecorded, w.recAttempts)
	}
	return fmt.Errorf("%w in %d attempts; the last ended with: %v", errNothingRecorded, w.recAttempts, w.lastPartErr)
}
