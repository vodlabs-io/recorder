package sharing

import (
	"time"

	"github.com/vodlabs-io/recorder/internal/vodindex"
)

// Where a VOD stands, as Status reports it: one of these, or one of the
// backend's outcomes (listed, pending, refused, withdrawn).
const (
	StatePreparing = "preparing"  // its files are being hashed
	StateSharing   = "sharing"    // hashed, not yet reported to the backend
	StateNotShared = "not_shared" // ineligible or excluded; Reason says why
)

// ReasonCopy: another folder holds the same files, and is the one shared.
const ReasonCopy = "copy"

// VODShare is one VOD in Status.
type VODShare struct {
	Dir       string    `json:"dir"`
	Platform  string    `json:"platform"`
	Username  string    `json:"username"`
	SessionID string    `json:"session_id,omitempty"`
	Start     time.Time `json:"start,omitzero"`
	Size      int64     `json:"size"`
	ID        string    `json:"id,omitempty"`
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"`
}

func shareOf(v vodindex.VOD, id, state, reason string) VODShare {
	return VODShare{Dir: v.Dir, Platform: v.Platform, Username: v.Username, SessionID: v.SessionID,
		Start: v.Start, Size: v.TotalBytes, ID: id, State: state, Reason: reason}
}

type hashProgress struct {
	Files     int   `json:"files"`
	Bytes     int64 `json:"bytes"`
	DoneBytes int64 `json:"done_bytes"`
}

func (s *Service) setHashing(p hashProgress) {
	s.mu.Lock()
	s.hashing = p
	s.mu.Unlock()
}

func (s *Service) hashed(n int64) {
	s.mu.Lock()
	s.hashing.DoneBytes += n
	s.mu.Unlock()
}

// Status is Sharing at a glance, for the apps and `vod share`.
type Status struct {
	Enabled bool `json:"enabled"`
	Linked  bool `json:"linked"`
	// Blocked is the backend's reason for taking no shares from this
	// Recorder: not_linked, not_enabled (a private alpha) or
	// sharing_suspended.
	Blocked     string         `json:"blocked,omitempty"`
	LastError   string         `json:"last_error,omitempty"`
	LastPass    time.Time      `json:"last_pass,omitzero"`
	ConfirmedAt time.Time      `json:"confirmed_at,omitzero"`
	Counts      map[string]int `json:"counts"`
	// SharedBytes is the size of the VODs the backend holds for us.
	SharedBytes int64        `json:"shared_bytes"`
	Preparing   hashProgress `json:"preparing"`
	Exclusions  []Exclusion  `json:"exclusions"`
	HashRate    int64        `json:"hash_rate"`
	// Uploads are pieces this Recorder put in the share cache for people
	// downloading what it shares.
	Uploads UploadStatus `json:"uploads"`
}

// Status reports where Sharing stands, and with vods every VOD the last pass
// looked at.
func (s *Service) Status(vods bool) (Status, []VODShare) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{
		Enabled:     s.settings.Enabled,
		Linked:      s.account != nil && s.account.Linked(),
		Blocked:     s.blocked,
		LastError:   s.lastErr,
		LastPass:    s.lastPass,
		ConfirmedAt: s.st.ConfirmedAt,
		Counts:      map[string]int{},
		Preparing:   s.hashing,
		Exclusions:  append([]Exclusion{}, s.settings.Exclusions...),
		HashRate:    s.settings.hashRate(),
		Uploads:     s.up.status,
	}
	st.Uploads.Rate = s.settings.uploadRate()
	st.Uploads.UploadedToday = s.uploadedTodayLocked()
	for _, v := range s.report {
		st.Counts[v.State]++
	}
	for _, r := range s.st.Reported {
		if r.held() {
			st.SharedBytes += r.Size
		}
	}
	if !vods {
		return st, nil
	}
	return st, append([]VODShare(nil), s.report...)
}
