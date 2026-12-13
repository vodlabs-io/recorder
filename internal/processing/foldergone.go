package processing

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/vodlabs-io/recorder/internal/diskspace"
)

// errFolderGone is a job whose session folder was deleted, moved, or left on a
// drive that is no longer connected while the job waited in the queue.
var errFolderGone = errors.New("the recording's folder is gone")

// folderGone returns errFolderGone if dir no longer exists.
func folderGone(dir string) error {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", errFolderGone, dir)
	}
	return nil
}

// failureLevel is the log level of a failed job. A full disk or a gone folder
// is the user's to fix and the job's error says so, so it is only a warning and
// stays out of error reports.
func failureLevel(err error) slog.Level {
	if errors.Is(err, errDiskFull) || errors.Is(err, errFolderGone) || diskspace.IsNoSpace(err) {
		return slog.LevelWarn
	}
	return slog.LevelError
}
