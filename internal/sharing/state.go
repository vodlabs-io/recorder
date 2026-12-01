package sharing

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// state is the share index as this Recorder keeps it (share-index.json), and
// its files' piece hashes (share-pieces/<sha256>), which can take hours to
// compute again on a large archive.
type state struct {
	// Generation is the current generation of the backend's copy of the
	// index; a full sync starts the next.
	Generation int64 `json:"generation"`
	// FullAt is when the last full sync completed.
	FullAt time.Time `json:"full_at,omitzero"`
	// ConfirmedAt is when the backend last agreed with the digest. It
	// withdraws a Recorder's VODs once it hasn't for 30 days.
	ConfirmedAt time.Time `json:"confirmed_at,omitzero"`
	// NeedFull asks the next pass for a full sync.
	NeedFull bool `json:"need_full,omitempty"`
	// Active says the backend may hold VODs from this Recorder, so turning
	// Sharing off has something to withdraw.
	Active bool `json:"active,omitempty"`
	// Files are hashed files, by path.
	Files map[string]fileEntry `json:"files"`
	// Reported is what the backend was last told, by content id.
	Reported map[string]reported `json:"reported"`
}

type fileEntry struct {
	Size      int64     `json:"size"`
	ModTime   time.Time `json:"mod_time"`
	SHA256    string    `json:"sha256"`
	PieceSize int64     `json:"piece_size"`
	BTRoot    string    `json:"bt_root"`
}

type reported struct {
	Dir         string   `json:"dir"`
	Platform    string   `json:"platform"`
	Username    string   `json:"username"`
	SessionID   string   `json:"session_id"`
	Size        int64    `json:"size"`
	Fingerprint string   `json:"fingerprint"`
	Status      string   `json:"status"`
	Reason      string   `json:"reason,omitempty"`
	Need        []string `json:"need,omitempty"`
	// Entry is what was sent, so a VOD on a Storage root that is offline can
	// be sent again in a full sync rather than dropped.
	Entry json.RawMessage `json:"entry"`
}

// held says whether the backend holds this VOD for us: anything it didn't
// refuse.
func (r reported) held() bool { return r.Status != OutcomeRefused }

func newState() *state {
	return &state{Files: map[string]fileEntry{}, Reported: map[string]reported{}}
}

func loadState(path string) (*state, error) {
	s := newState()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	if s.Files == nil {
		s.Files = map[string]fileEntry{}
	}
	if s.Reported == nil {
		s.Reported = map[string]reported{}
	}
	return s, nil
}

// heldIDs are the ids the backend holds for us, which the digest covers.
func (s *state) heldIDs() []string {
	var ids []string
	for id, r := range s.Reported {
		if r.held() {
			ids = append(ids, id)
		}
	}
	return ids
}

// piecesPath is where a file's piece hashes are kept.
func piecesPath(dir, sha string) string {
	return filepath.Join(dir, "share-pieces", sha[:2], sha)
}
