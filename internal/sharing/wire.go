package sharing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

// The share API's JSON, as the backend reads it.

const (
	endpointRules     = "/api/v1/share/rules"
	endpointSync      = "/api/v1/share/sync"
	endpointManifests = "/api/v1/share/manifests/"
	endpointVODs      = "/api/v1/share/vods/"
)

// What a sync says became of one VOD.
const (
	OutcomeListed    = "listed"
	OutcomePending   = "pending"
	OutcomeRefused   = "refused"
	OutcomeWithdrawn = "withdrawn"
)

// What a sync can ask for next.
const (
	needManifestPrefix = "manifest:"
	needPoster         = "poster"
	needStoryboard     = "storyboard"
)

type shareFile struct {
	Role      string    `json:"role"`
	Name      string    `json:"name"`
	SHA256    string    `json:"sha256"`
	Size      int64     `json:"size"`
	StartedAt time.Time `json:"started_at,omitzero"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
	Duration  float64   `json:"duration"`
}

type shareMedia struct {
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	FPS        float64 `json:"fps"`
	VideoCodec string  `json:"video_codec"`
	AudioCodec string  `json:"audio_codec"`
	Container  string  `json:"container"`
}

// shareVOD is one VOD as a sync reports it. It is everything that leaves the
// Recorder about a VOD; folder names, paths and logs never do.
type shareVOD struct {
	ID          string      `json:"id"`
	Platform    string      `json:"platform"`
	Username    string      `json:"username"`
	DisplayName string      `json:"display_name"`
	Title       string      `json:"title"`
	Category    string      `json:"category"`
	StartedAt   time.Time   `json:"started_at"`
	EndedAt     time.Time   `json:"ended_at"`
	Duration    float64     `json:"duration"`
	Access      string      `json:"access"`
	Adult       bool        `json:"adult"`
	Media       shareMedia  `json:"media"`
	Files       []shareFile `json:"files"`
}

// fingerprint changes whenever anything a sync would say about v does.
func (v shareVOD) fingerprint() string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type syncRequest struct {
	Sharing    bool       `json:"sharing"`
	Generation int64      `json:"generation,omitempty"`
	Upsert     []shareVOD `json:"upsert,omitempty"`
	Remove     []string   `json:"remove,omitempty"`
	Complete   bool       `json:"complete,omitempty"`
	Digest     string     `json:"digest,omitempty"`
}

type syncOutcome struct {
	ID     string   `json:"id"`
	Status string   `json:"status"`
	Reason string   `json:"reason,omitempty"`
	Need   []string `json:"need,omitempty"`
}

type syncResponse struct {
	Sharing    bool          `json:"sharing"`
	Generation int64         `json:"generation"`
	Results    []syncOutcome `json:"results"`
	InSync     bool          `json:"in_sync"`
	NeedFull   bool          `json:"need_full"`
	Withdrawn  int           `json:"withdrawn"`
}

type manifestBody struct {
	Size      int64  `json:"size"`
	PieceSize int64  `json:"piece_size"`
	Pieces    string `json:"pieces"` // standard base64 of the 32-byte piece hashes
	BTRoot    string `json:"bt_root"`
}
