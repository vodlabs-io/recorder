package session

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// hostOS is the system whose folder naming rules session folders follow; tests
// set it to check another system's.
var hostOS = runtime.GOOS

// datetimeLayout is the {datetime} placeholder's layout. The VOD Archive reads
// a session folder named this way back as the session's start.
const datetimeLayout = "2006-01-02_15-04-05-0700"

// sessionLogName is the log every session keeps in its folder.
const sessionLogName = "session.log"

// outputTemplate returns the template a session's folder is built from: tmpl,
// or vlconfig.DefaultOutputTemplate when tmpl is empty or a full path (see
// vlconfig.ValidateOutputTemplate), so a config saved with one still records.
func outputTemplate(tmpl string) string {
	if tmpl == "" || vlconfig.ValidateOutputTemplate(tmpl) != nil {
		return vlconfig.DefaultOutputTemplate
	}
	return tmpl
}

// renderOutputDir expands an output-path template into a directory path relative
// to the download folder. tmpl supports the placeholders documented in
// default_config.toml; unrecognized {tokens} are left verbatim. tmpl is read
// through outputTemplate.
//
// All calendar components use t's local time (matching {datetime}'s offset);
// {timestamp} is the only UTC value (Unix epoch seconds).
func renderOutputDir(tmpl, platform, username, sessionID string, t time.Time) string {
	tmpl = outputTemplate(tmpl)
	return strings.NewReplacer(
		"{platform}", platform,
		"{username}", username,
		"{session_id}", sessionID,
		"{datetime}", t.Format(datetimeLayout),
		"{date}", t.Format("2006-01-02"),
		"{time}", t.Format("15-04-05"),
		"{year}", t.Format("2006"),
		"{month}", t.Format("01"),
		"{day}", t.Format("02"),
		"{hour}", t.Format("15"),
		"{minute}", t.Format("04"),
		"{second}", t.Format("05"),
		"{utc_offset}", t.Format("-0700"),
		"{timestamp}", strconv.FormatInt(t.UTC().Unix(), 10),
	).Replace(tmpl)
}

// sessionDir creates the folder a new session records into and returns it.
// Each session gets a folder of its own, whatever the template says: the
// files in it have the same names in every session (session.log, vod.json,
// vod.mp4, the parts), and the VOD Archive lists, moves and deletes a session
// as its whole folder, so two sessions sharing one overwrite each other.
//
//   - A template that cannot tell two sessions apart ({platform}/{username},
//     {platform}/{username}/{date}) gets the start {datetime} added to its
//     last folder's name, so a later session never lands in an earlier one's
//     folder, here or in the Archive folder, which repeats this layout. Added
//     to the name rather than as a folder inside it, because that folder may
//     already hold a recording made before this rule, and the Archive would
//     list and delete it as one VOD with the new session inside.
//   - A folder that already exists, such as two Streamers starting in the
//     same second under {platform}/{datetime}, is never joined: the session
//     ID is added to the name.
//
// The path returned is the one a listing of the download folder shows (see
// recording.DirOnDisk), as the VOD Archive finds a session's work by it.
func sessionDir(downloadDir, tmpl, platform, username, sessionID string, t time.Time) (string, error) {
	tmpl = outputTemplate(tmpl)
	rel := filepath.Clean(renderOutputDir(tmpl, platform, username, sessionID, t))
	dir := filepath.Join(downloadDir, rel)
	if !namesSessionsApart(tmpl) {
		stamp := t.Format(datetimeLayout)
		if rel == "." || rel == string(filepath.Separator) {
			// The download folder itself: its name is not the template's.
			dir = filepath.Join(dir, stamp)
		} else {
			dir += "_" + stamp
		}
	}
	return claimDir(recording.DirOnDisk(hostOS, downloadDir, dir), sessionID)
}

// namesSessionsApart reports whether tmpl gives every session of a Streamer a
// folder of its own: it names the session, or the second the session started.
func namesSessionsApart(tmpl string) bool {
	has := func(tokens ...string) bool {
		for _, tok := range tokens {
			if !strings.Contains(tmpl, tok) {
				return false
			}
		}
		return true
	}
	if has("{session_id}") || has("{datetime}") || has("{timestamp}") {
		return true
	}
	day := has("{date}") || has("{year}", "{month}", "{day}")
	clock := has("{time}") || has("{hour}", "{minute}", "{second}")
	return day && clock
}

// claimDir creates dir for one session alone. A dir that already exists holds
// something else, so the session takes dir_<sessionID> instead.
func claimDir(dir, sessionID string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	err := os.Mkdir(dir, 0o755)
	if errors.Is(err, fs.ErrExist) {
		dir += "_" + sessionID
		err = os.Mkdir(dir, 0o755)
	}
	if err != nil {
		return "", err
	}
	return dir, nil
}
