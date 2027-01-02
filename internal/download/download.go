// Package download is the Recorder's Download queue: Shared VODs fetched from
// VodLabs' download cache, piece by piece, checked against the piece hashes
// the Sharer's Recorder published, and imported into the VOD Archive as if
// they had been recorded here.
//
// The queue lives in downloads.db beside encoding.db and, like the encode
// queue, is daemon-local: its API subjects and KV keys are never bridged to
// the Dashboard. A Download that is stopped part way, by a restart or by the
// user, resumes from the pieces it already has.
package download

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// Sentinel errors mapped onto API error codes.
var (
	ErrNotFound = errors.New("download not found")
	ErrConflict = errors.New("conflicting download state")
	ErrInvalid  = errors.New("invalid download request")
	// ErrRefused: the backend won't let this Recorder download (not signed
	// in, not in the alpha, Downloads switched off). Its message says why.
	ErrRefused = errors.New("downloads are not available")
)

// Statuses. A Download is exactly one of these.
const (
	StatusQueued      = "queued"
	StatusWaiting     = "waiting" // for a Sharer to come online, or for the cache
	StatusDownloading = "downloading"
	StatusPaused      = "paused"
	StatusVerifying   = "verifying" // checking the files, then importing them
	StatusDone        = "done"
	StatusFailed      = "failed"
	StatusCancelled   = "cancelled"
)

// Why a Download is paused.
const (
	PausedUser      = "user"
	PausedAllowance = "allowance"
	PausedDisk      = "disk"
)

// Why a Download failed, for the apps to word. Error carries the details.
const (
	FailedWithdrawn = "withdrawn" // no longer shared
	FailedNotFound  = "not_found"
	FailedFiles     = "files"   // the Shared VOD's files can't be imported
	FailedVerify    = "verify"  // kept failing its check
	FailedImport    = "import"  // the files couldn't be placed
	FailedRefused   = "refused" // the backend refused this Recorder
)

// Download is one queue row. JSON tags are the wire contract shared with the
// apps and the CLI (shared/types.ts DownloadJob).
type Download struct {
	ID          int64     `json:"id"`
	VOD         string    `json:"vod"`
	Platform    string    `json:"platform"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name,omitempty"`
	Title       string    `json:"title,omitempty"`
	Category    string    `json:"category,omitempty"`
	StartedAt   time.Time `json:"started_at,omitzero"`
	EndedAt     time.Time `json:"ended_at,omitzero"`
	Duration    float64   `json:"duration,omitempty"`
	Size        int64     `json:"size"`
	// Have is how many bytes are downloaded and checked.
	Have     int64  `json:"have"`
	Position int    `json:"position"`
	Status   string `json:"status"`
	// Stage qualifies verifying: "verify", "import" or "move".
	Stage string `json:"stage,omitempty"`
	// Reason is why a Download is paused (Paused*) or failed (Failed*).
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
	// ResumeAt is when a paused or waiting Download tries again by itself.
	ResumeAt time.Time `json:"resume_at,omitzero"`
	// Dir is the VOD's folder once it is imported.
	Dir         string    `json:"dir,omitempty"`
	Warning     string    `json:"warning,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	CompletedAt time.Time `json:"completed_at,omitzero"`
}

// Allowance is the day's download allowance as the backend last reported it.
type Allowance struct {
	AllowanceBytes int64 `json:"allowance_bytes"`
	RemainingBytes int64 `json:"remaining_bytes"`
	// ResetsAt is zero once it has passed, until the backend reports the next.
	ResetsAt time.Time `json:"resets_at,omitzero"`
}

// Queue is the whole queue as the apps show it.
type Queue struct {
	Downloads []Download `json:"downloads"`
	Paused    bool       `json:"paused"`
	// Rate is the download speed limit in bytes a second; 0 is no limit.
	Rate      int64      `json:"rate"`
	Allowance *Allowance `json:"allowance,omitempty"`
}

// Progress is one running Download's progress, published in the KV.
type Progress struct {
	ID    int64  `json:"id"`
	Stage string `json:"stage"` // "download", "verify", "import", "move"
	Have  int64  `json:"have"`
	Size  int64  `json:"size"`
	// Speed is bytes a second over the last few seconds.
	Speed  int64 `json:"speed,omitempty"`
	EtaSec int64 `json:"eta_sec,omitempty"`
	// Sources is how many Sharers are online for what is still missing.
	Sources int `json:"sources"`
}

// idRe is a Shared VOD id: the SHA-256 of its files, in lowercase hex.
var idRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// hexRunRe finds the runs of hex digits in a link; a Shared VOD's id is one
// exactly 64 long.
var hexRunRe = regexp.MustCompile(`[0-9a-fA-F]+`)

// ParseLink takes what the user pasted (a Shared VOD's id, a vod.garden link
// to it, or a vodlabs://download link) and returns the Shared VOD's id.
func ParseLink(link string) (string, error) {
	s := strings.TrimSpace(link)
	if idRe.MatchString(strings.ToLower(s)) {
		return strings.ToLower(s), nil
	}
	lower := strings.ToLower(s)
	ok := strings.HasPrefix(lower, "vodlabs://download") ||
		strings.HasPrefix(lower, "https://vod.garden/") || strings.HasPrefix(lower, "https://www.vod.garden/")
	if !ok {
		return "", errors.New("paste a vod.garden link to a Shared VOD, or its id")
	}
	var ids []string
	for _, run := range hexRunRe.FindAllString(s, -1) {
		if len(run) != 64 {
			continue
		}
		id := strings.ToLower(run)
		dup := false
		for _, x := range ids {
			dup = dup || x == id
		}
		if !dup {
			ids = append(ids, id)
		}
	}
	switch len(ids) {
	case 1:
		return ids[0], nil
	case 0:
		return "", errors.New("that link doesn't name a Shared VOD")
	default:
		return "", errors.New("that link names more than one Shared VOD")
	}
}
