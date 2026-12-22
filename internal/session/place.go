package session

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// On an origin that keeps the whole broadcast, a session goes on from its place
// in it (see hlsingest.Tail), which its checkpoint carries. A checkpoint is
// written between parts, so the part in progress keeps the place it has reached
// in a file of its own beside the checkpoint, rewritten after every segment: a
// session whose recorder stops without warning goes on from there. Writing the
// checkpoint again takes the file's place and removes it.

func placePath(dir, sessionID string) string {
	return filepath.Join(dir, sessionID+".place")
}

// readPlace returns the place the part in progress had reached, empty when it
// kept none.
func readPlace(dir, sessionID string) string {
	data, err := os.ReadFile(placePath(dir, sessionID))
	if err != nil {
		return ""
	}
	return string(data)
}

func removePlace(dir, sessionID string) {
	_ = os.Remove(placePath(dir, sessionID))
}

// placeSaver returns a function that keeps the place a part has reached. It logs
// the first failure of a run of them.
func placeSaver(dir, sessionID string, logger *slog.Logger) func(place string) {
	failing := false
	return func(place string) {
		err := replaceFile(placePath(dir, sessionID), []byte(place))
		if err != nil && !failing {
			logger.Warn("Failed to save how far into the broadcast the recording is", "error", err)
		}
		failing = err != nil
	}
}

// replaceFile atomically writes data to path.
func replaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".checkpoint-*")
	if err != nil {
		return fmt.Errorf("create: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename into place: %w", err)
	}
	return nil
}
