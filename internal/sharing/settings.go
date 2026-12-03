package sharing

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Settings are the user's choices about Sharing, kept in sharing.json beside
// the Recorder's other settings.
type Settings struct {
	// Enabled is the one switch per Recorder. Off until the user turns it on;
	// on shares every eligible VOD as it becomes Ready, the existing archive
	// included.
	Enabled bool `json:"enabled"`
	// Exclusions keep Platforms, Streamers or single VODs out. Each is its own
	// rule, so removing one never touches another.
	Exclusions []Exclusion `json:"exclusions,omitempty"`
	// HashRate caps how fast VOD files are read for hashing, in bytes a
	// second. 0 is the default, DefaultHashRate.
	HashRate int64 `json:"hash_rate,omitempty"`
	// UploadRate caps how fast pieces go up to the share cache when someone
	// downloads a VOD this Recorder shares, in bytes a second. 0 is the
	// default, DefaultUploadRate.
	UploadRate int64 `json:"upload_rate,omitempty"`
}

// DefaultHashRate keeps hashing to 50 MB/s, so an archive on a disk or NAS
// is read in the background without starving live recordings.
const DefaultHashRate int64 = 50 << 20

// Exclusion kinds.
const (
	ExcludePlatform = "platform"
	ExcludeStreamer = "streamer"
	ExcludeVOD      = "vod"
)

// Exclusion keeps matching VODs from being shared.
type Exclusion struct {
	Kind     string `json:"kind"`
	Platform string `json:"platform,omitempty"`
	Username string `json:"username,omitempty"`
	// SessionID names a VOD; it travels with the folder when it moves.
	SessionID string `json:"session_id,omitempty"`
}

// Normalize checks e and puts it in its stored form.
func (e Exclusion) Normalize() (Exclusion, error) {
	e.Platform = strings.ToLower(strings.TrimSpace(e.Platform))
	e.Username = strings.TrimPrefix(strings.TrimSpace(e.Username), "@")
	e.SessionID = strings.TrimSpace(e.SessionID)
	switch e.Kind {
	case ExcludePlatform:
		if e.Platform == "" {
			return e, errors.New("a platform exclusion names a platform")
		}
		e.Username, e.SessionID = "", ""
	case ExcludeStreamer:
		if e.Platform == "" || e.Username == "" {
			return e, errors.New("a streamer exclusion names a platform and a username")
		}
		e.SessionID = ""
	case ExcludeVOD:
		if e.SessionID == "" {
			return e, errors.New("a VOD exclusion names the VOD's session")
		}
		e.Platform, e.Username = "", ""
	default:
		return e, fmt.Errorf("unknown exclusion kind %q", e.Kind)
	}
	return e, nil
}

// Matches says whether e keeps the VOD out.
func (e Exclusion) Matches(platform, username, sessionID string) bool {
	switch e.Kind {
	case ExcludePlatform:
		return strings.EqualFold(e.Platform, platform)
	case ExcludeStreamer:
		return strings.EqualFold(e.Platform, platform) && strings.EqualFold(e.Username, username)
	case ExcludeVOD:
		return sessionID != "" && e.SessionID == sessionID
	}
	return false
}

// Excluded returns the first exclusion that keeps the VOD out.
func (s Settings) Excluded(platform, username, sessionID string) (Exclusion, bool) {
	for _, e := range s.Exclusions {
		if e.Matches(platform, username, sessionID) {
			return e, true
		}
	}
	return Exclusion{}, false
}

// hashRate is the rate hashing runs at.
func (s Settings) hashRate() int64 {
	if s.HashRate > 0 {
		return s.HashRate
	}
	return DefaultHashRate
}

// uploadRate is the rate uploads run at.
func (s Settings) uploadRate() int64 {
	if s.UploadRate > 0 {
		return s.UploadRate
	}
	return DefaultUploadRate
}

// loadSettings reads path; a missing file is the default, Sharing off.
func loadSettings(path string) (Settings, error) {
	var s Settings
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return s, nil
}

// writeJSONFile atomically writes v as path.
func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}
