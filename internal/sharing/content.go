// Package sharing shares this Recorder's eligible VODs with vod.garden: it
// decides which VODs may be shared, hashes their files, keeps the backend's
// copy of the share index in step, and uploads each Shared VOD's manifest and
// previews. Video bytes are not uploaded here; the share cache that serves
// them comes later.
//
// Sharing is recorder-only. It talks to the cloud through internal/cloud's
// signed requests, so nothing here has to be written twice in the Fleet.
package sharing

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Content identity. A Shared VOD is its files' content: the sorted (role,
// size, SHA-256) of its video files, so byte-identical files on two Recorders
// are one Shared VOD and two recordings of a Broadcast are two.
//
// The backend computes the same id, so the encoding below is a protocol:
// change it only with a new prefix, on both sides at once.
const contentIDPrefix = "vodlabs-shared-vod-v1\n"

// RoleVideo is the only role a shared file has today. Previews are uploaded
// separately and re-encoded by the backend, so they are not content.
const RoleVideo = "video"

// Pieces: every file is cut into fixed pieces whose SHA-256s the manifest
// holds, so the share cache can refuse a piece that doesn't match.
const (
	PieceSizeSmall int64 = 4 << 20
	PieceSizeLarge int64 = 8 << 20
	// LargePieceThreshold: files above it use PieceSizeLarge.
	LargePieceThreshold int64 = 16 << 30
	// MaxFileSize is what the backend accepts for one file.
	MaxFileSize int64 = 1 << 40
	// MaxFilesPerVOD bounds a Shared VOD's file list (vod.mp4, vod1.mp4, …).
	MaxFilesPerVOD = 64
)

// PieceSize is the piece size for a file of size bytes.
func PieceSize(size int64) int64 {
	if size > LargePieceThreshold {
		return PieceSizeLarge
	}
	return PieceSizeSmall
}

// PieceCount is how many pieces a file of size bytes has.
func PieceCount(size, pieceSize int64) int64 {
	if size <= 0 || pieceSize <= 0 {
		return 0
	}
	return (size + pieceSize - 1) / pieceSize
}

// FileRef is one file as content identity sees it.
type FileRef struct {
	Role   string
	Size   int64
	SHA256 string // lowercase hex
}

// ErrInvalid marks files that can't make a Shared VOD.
var ErrInvalid = errors.New("sharing: invalid")

// ValidHash says whether s is a lowercase hex SHA-256.
func ValidHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ContentID is the Shared VOD id for files: the SHA-256, in lowercase hex, of
// contentIDPrefix followed by one line per file, sorted by role, then size,
// then hash: "<role> <size> <sha256>\n".
func ContentID(files []FileRef) (string, error) {
	if len(files) == 0 || len(files) > MaxFilesPerVOD {
		return "", fmt.Errorf("%w: a Shared VOD has 1 to %d files", ErrInvalid, MaxFilesPerVOD)
	}
	sorted := make([]FileRef, len(files))
	copy(sorted, files)
	for _, f := range sorted {
		if f.Role != RoleVideo {
			return "", fmt.Errorf("%w: file role %q", ErrInvalid, f.Role)
		}
		if f.Size <= 0 || f.Size > MaxFileSize {
			return "", fmt.Errorf("%w: file size %d", ErrInvalid, f.Size)
		}
		if !ValidHash(f.SHA256) {
			return "", fmt.Errorf("%w: file hash", ErrInvalid)
		}
	}
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Role != b.Role {
			return a.Role < b.Role
		}
		if a.Size != b.Size {
			return a.Size < b.Size
		}
		return a.SHA256 < b.SHA256
	})
	h := sha256.New()
	h.Write([]byte(contentIDPrefix))
	for _, f := range sorted {
		h.Write([]byte(f.Role + " " + strconv.FormatInt(f.Size, 10) + " " + f.SHA256 + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Digest is the share index digest the backend compares with its own: the
// SHA-256, in lowercase hex, of the sorted content ids joined by "\n". It is
// computed over the ids the backend holds for this Recorder, which are the
// ones it reported and the backend didn't refuse.
func Digest(ids []string) string {
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\n")))
	return hex.EncodeToString(sum[:])
}
