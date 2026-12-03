package webui

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// FileOpener opens one file of a finished recording.
type FileOpener interface {
	// OpenVODFile opens file, a bare file name, in the recording folder dir.
	// It returns ErrNotFound for anything it won't serve and ErrNotReady
	// before the recordings index is up.
	OpenVODFile(ctx context.Context, dir, file string) (*os.File, error)
}

// DownloadPlayer, when the FileOpener is one too, plays a Download's file
// while it downloads.
type DownloadPlayer interface {
	// PlayDownload opens file (its index) of Download id. It fails when the
	// Download isn't running.
	PlayDownload(id int64, file int) (DownloadFile, error)
}

// DownloadFile is a file still arriving: a read waits for its bytes.
type DownloadFile interface {
	Name() string
	Size() int64
	ReadAt(ctx context.Context, p []byte, off int64) (int, error)
}

var (
	ErrNotFound = errors.New("not a file of a finished recording")
	ErrNotReady = errors.New("recordings are not indexed yet")
)

// mediaTypes covers what recordings are made of. The runtime image has no
// mime database, and Go's own table lacks video types.
var mediaTypes = map[string]string{
	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".m4a":  "audio/mp4",
	".mov":  "video/quicktime",
	".webm": "video/webm",
	".mkv":  "video/x-matroska",
	".ts":   "video/mp2t",
	".flv":  "video/x-flv",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".json": "application/json",
	".vtt":  "text/vtt; charset=utf-8",
	".txt":  "text/plain; charset=utf-8",
}

func contentType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if t, ok := mediaTypes[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" && !strings.Contains(t, "html") && !strings.Contains(t, "javascript") && !strings.Contains(t, "svg") {
		return t
	}
	return "application/octet-stream"
}

// handleDownloadFile serves a file of a running Download with Range support,
// for playing while it downloads: a read of bytes not there yet waits for
// them, and asks the Download for them first. 409 when it isn't running.
func (m *media) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	dp, ok := m.files.(DownloadPlayer)
	if !ok {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	id, err1 := strconv.ParseInt(q.Get("id"), 10, 64)
	n, err2 := strconv.Atoi(q.Get("file"))
	if err1 != nil || err2 != nil {
		http.NotFound(w, r)
		return
	}
	f, err := dp.PlayDownload(id, n)
	if err != nil {
		writeStatus(w, http.StatusConflict)
		return
	}
	if c, ok := f.(io.Closer); ok {
		defer c.Close()
	}
	h := w.Header()
	h.Set("Content-Type", contentType(f.Name()))
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, f.Name(), time.Time{}, &arriving{ctx: r.Context(), f: f})
}

// arriving reads a DownloadFile as an io.ReadSeeker for ServeContent.
type arriving struct {
	ctx context.Context
	f   DownloadFile
	off int64
}

func (a *arriving) Read(p []byte) (int, error) {
	n, err := a.f.ReadAt(a.ctx, p, a.off)
	a.off += int64(n)
	return n, err
}

func (a *arriving) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += a.off
	case io.SeekEnd:
		offset += a.f.Size()
	default:
		return 0, errors.New("webui: bad whence")
	}
	if offset < 0 {
		return 0, errors.New("webui: negative position")
	}
	a.off = offset
	return offset, nil
}

// handleVODFile serves a recording's file with Range support, so a <video>
// can seek. download=1 asks the browser to save it instead.
func (m *media) handleVODFile(w http.ResponseWriter, r *http.Request) {
	if m.files == nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	f, err := m.files.OpenVODFile(r.Context(), q.Get("dir"), q.Get("file"))
	switch {
	case errors.Is(err, ErrNotReady):
		w.Header().Set("Retry-After", "5")
		writeStatus(w, http.StatusServiceUnavailable)
		return
	case err != nil:
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	name := filepath.Base(q.Get("file"))
	h := w.Header()
	h.Set("Content-Type", contentType(name))
	h.Set("Cache-Control", "private, no-cache")
	// Nothing served here is a page: never run it as one.
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if q.Get("download") == "1" {
		h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}
