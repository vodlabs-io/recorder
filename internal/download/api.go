package download

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/vodlabs-io/recorder/internal/cloud"
	"github.com/vodlabs-io/recorder/internal/sharing"
)

// Cloud is what the queue needs of the cloud client: signed requests.
type Cloud interface {
	DoSigned(ctx context.Context, method, endpoint, contentType string, body []byte, out any) error
}

const (
	endpointVOD      = "/api/v1/share/vods/"
	endpointManifest = "/api/v1/share/manifests/"
	endpointGrants   = "/api/v1/share/grants"
	// grantWait is how many seconds a grants call may wait for pieces still
	// on their way to the cache. The cloud client gives up on a call after
	// 10 s.
	grantWait = 8
	// maxGrantPieces is the most pieces one grants call asks for.
	maxGrantPieces = 64
	// callsPerHour keeps the queue's backend calls well under the limit the
	// backend sets for uploads and Downloads together.
	callsPerHour = 1500
)

// Grant statuses.
const (
	grantOK        = "ok"
	grantWaiting   = "waiting_for_sharer"
	grantQueued    = "queued"
	grantExhausted = "allowance_exhausted"
)

// vodFile is one file of a Shared VOD as the backend describes it.
type vodFile struct {
	Role      string    `json:"role"`
	Name      string    `json:"name"`
	SHA256    string    `json:"sha256"`
	Size      int64     `json:"size"`
	PieceSize int64     `json:"piece_size"`
	StartedAt time.Time `json:"started_at,omitzero"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
	Duration  float64   `json:"duration"`
}

// vodInfo is GET /share/vods/{id}.
type vodInfo struct {
	ID          string    `json:"id"`
	Platform    string    `json:"platform"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	Title       string    `json:"title"`
	Category    string    `json:"category"`
	StartedAt   time.Time `json:"started_at"`
	EndedAt     time.Time `json:"ended_at"`
	Duration    float64   `json:"duration"`
	Size        int64     `json:"size"`
	Files       []vodFile `json:"files"`
	Status      string    `json:"status"`
	Fetchable   bool      `json:"fetchable"`
	Access      string    `json:"access"`
}

type manifestReply struct {
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	PieceSize int64  `json:"piece_size"`
	Pieces    string `json:"pieces"`
	BTRoot    string `json:"bt_root"`
}

type grantRequest struct {
	VOD     string  `json:"vod"`
	File    string  `json:"file"`
	Pieces  []int64 `json:"pieces"`
	Missing []int64 `json:"missing,omitempty"`
	Wait    int     `json:"wait"`
	// Seek: a player jumped to Pieces[0], so the Sharer may send its first
	// pieces faster. A download alone never sets it.
	Seek bool `json:"seek,omitempty"`
}

type grantRun struct {
	First int64  `json:"first"`
	Last  int64  `json:"last"`
	Token string `json:"token"`
}

type grantReply struct {
	Status        string     `json:"status"`
	Granted       []grantRun `json:"granted"`
	BaseURL       string     `json:"base_url"`
	ExpiresAt     time.Time  `json:"expires_at"`
	Pending       []int64    `json:"pending"`
	HoldersOnline int        `json:"holders_online"`
	Allowance     *Allowance `json:"allowance"`
}

// fetchVOD asks the backend for a Shared VOD and checks that its files are
// ones this Recorder can import.
func (s *Service) fetchVOD(ctx context.Context, id string) (vodInfo, error) {
	var out struct {
		VOD vodInfo `json:"vod"`
	}
	if err := s.call(ctx, http.MethodGet, endpointVOD+id, nil, &out); err != nil {
		return vodInfo{}, err
	}
	v := out.VOD
	if v.ID != id {
		return vodInfo{}, fmt.Errorf("%w: the backend answered for another VOD", ErrInvalid)
	}
	if err := checkFiles(id, v.Files); err != nil {
		return vodInfo{}, err
	}
	return v, nil
}

// checkFiles makes sure a Shared VOD's file list is what its id says, and
// that each file has a name the VOD Archive lists.
func checkFiles(id string, files []vodFile) error {
	refs := make([]sharing.FileRef, 0, len(files))
	names := map[string]bool{}
	for _, f := range files {
		if f.PieceSize != sharing.PieceSize(f.Size) {
			return fmt.Errorf("%w: a file has an unexpected piece size", ErrInvalid)
		}
		if !vodNameRe.MatchString(f.Name) || names[f.Name] {
			return fmt.Errorf("%w: the VOD has a file this Recorder can't import (%q)", ErrInvalid, f.Name)
		}
		names[f.Name] = true
		refs = append(refs, sharing.FileRef{Role: f.Role, Size: f.Size, SHA256: f.SHA256})
	}
	got, err := sharing.ContentID(refs)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if got != id {
		return fmt.Errorf("%w: the VOD's files don't match its id", ErrInvalid)
	}
	return nil
}

// vodNameRe is a VOD file the Archive lists: vod.mp4, vod2.webm.
var vodNameRe = regexp.MustCompile(`^vod(\d*)\.(mp4|webm)$`)

// fetchManifest asks for a file's piece hashes.
func (s *Service) fetchManifest(ctx context.Context, f *file) error {
	var m manifestReply
	if err := s.call(ctx, http.MethodGet, endpointManifest+f.SHA256, nil, &m); err != nil {
		return err
	}
	pieces, err := base64.StdEncoding.DecodeString(m.Pieces)
	switch {
	case err != nil:
		return fmt.Errorf("%w: the file's piece list can't be read", ErrInvalid)
	case m.SHA256 != f.SHA256 || m.Size != f.Size || m.PieceSize != f.PieceSize:
		return fmt.Errorf("%w: the file's piece list is for another file", ErrInvalid)
	case int64(len(pieces)) != sharing.PieceCount(f.Size, f.PieceSize)*32:
		return fmt.Errorf("%w: the file's piece list is the wrong length", ErrInvalid)
	}
	f.Pieces, f.BTRoot = pieces, m.BTRoot
	return nil
}

// grants asks for pieces of one file.
func (s *Service) grants(ctx context.Context, req grantRequest) (grantReply, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return grantReply{}, err
	}
	var out grantReply
	err = s.call(ctx, http.MethodPost, endpointGrants, body, &out)
	if err == nil && out.Allowance != nil {
		s.noteAllowance(*out.Allowance)
	}
	return out, err
}

// errBudget: the hourly budget of backend calls is spent.
var errBudget = errors.New("too many calls to VodLabs for now")

// call sends one signed request within the hourly budget.
func (s *Service) call(ctx context.Context, method, endpoint string, body []byte, out any) error {
	if err := s.spend(ctx); err != nil {
		return err
	}
	ct := ""
	if body != nil {
		ct = "application/json"
	}
	err := s.opts.Cloud.DoSigned(ctx, method, endpoint, ct, body, out)
	var apiErr *cloud.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusTooManyRequests {
		s.mu.Lock()
		s.backoff = s.now().Add(time.Minute)
		s.mu.Unlock()
	}
	return err
}

// callGap spaces calls out, so a burst (the manifests of a VOD of many
// files) stays under the backend's per-second limit.
var callGap = 100 * time.Millisecond

// spend takes a call from the hourly budget, and waits for its turn.
func (s *Service) spend(ctx context.Context) error {
	s.mu.Lock()
	now := s.now()
	if now.Before(s.backoff) {
		s.mu.Unlock()
		return errBudget
	}
	cut := 0
	for cut < len(s.calls) && now.Sub(s.calls[cut]) > time.Hour {
		cut++
	}
	s.calls = s.calls[cut:]
	if len(s.calls) >= callsPerHour {
		s.mu.Unlock()
		return errBudget
	}
	at := now
	if n := len(s.calls); n > 0 && s.calls[n-1].Add(callGap).After(at) {
		at = s.calls[n-1].Add(callGap)
	}
	s.calls = append(s.calls, at)
	s.mu.Unlock()
	if wait := at.Sub(now); wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

// apiCode is the backend's status and error code, or 0 and "" for an error
// that isn't the backend's answer (the network, a timeout).
func apiCode(err error) (int, string) {
	var apiErr *cloud.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status, apiErr.Code
	}
	return 0, ""
}

// refusal words the backend's reasons for not serving this Recorder at all.
func refusal(code string) string {
	switch code {
	case "not_linked":
		return "Sign in to VodLabs to download VODs"
	case "not_enabled":
		return "Downloads are in a private test for now"
	case "cache_off":
		return "Downloads are switched off for now"
	}
	return ""
}

// safeName makes a value from the backend safe as one folder name.
func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r < 0x20 || r == 0x7f:
			return -1
		case strings.ContainsRune(`/\:*?"<>|`, r):
			return '_'
		}
		return r
	}, s)
	s = strings.Trim(s, " .")
	if s == "" || filepath.Base(s) != s {
		return "_"
	}
	if r := []rune(s); len(r) > 100 {
		s = strings.TrimRight(string(r[:100]), " .")
	}
	return s
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
