package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vodlabs-io/recorder/internal/provenance"
	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/sharing"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/version"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vodindex"
	"github.com/vodlabs-io/recorder/internal/vodmeta"
	"github.com/vodlabs-io/recorder/internal/vodmove"
)

const manifestName = recording.ManifestName

// datetimeLayout is the {datetime} placeholder's layout, as a recording
// session renders it (internal/session).
const datetimeLayout = "2006-01-02_15-04-05-0700"

// sessionID is the session id an imported VOD carries.
func sessionID(vod string) string { return "shared-" + vod[:16] }

// importVOD lays the checked files out as a VOD: previews, metadata.json and
// vod.json in the staging folder, then the folder moves into the Download
// folder as if it had been recorded there, or straight into the Streamer's
// Archive folder when there is one.
func (s *Service) importVOD(ctx context.Context, r *run, j *job) outcome {
	s.setStage(ctx, r, j, StatusVerifying, "import")
	sid := sessionID(j.VOD)
	start := j.StartedAt
	if start.IsZero() {
		start = j.files[0].StartedAt
	}
	if start.IsZero() {
		start = s.now()
	}
	platform, username := safeName(j.Platform), safeName(j.Username)
	if s.opts.Previews != nil {
		for _, f := range j.files {
			if ctx.Err() != nil {
				return outcome{status: StatusQueued}
			}
			s.opts.Previews(ctx, j.staging, f.Name, PreviewHeader{Platform: j.Platform, Username: j.Username, Start: start})
		}
	}
	if err := s.writeSidecars(j, sid, start); err != nil {
		return failed(FailedImport, fmt.Errorf("the VOD's details couldn't be written: %w", err))
	}

	downloadDir, tmpl := s.folders()
	if downloadDir == "" {
		return paused(PausedDisk, "No Download folder is set", s.now().Add(retryDisk))
	}
	local := localDir(downloadDir, tmpl, platform, username, sid, start.Local())
	var warning string
	if j.target == "" {
		j.target = local
		if s.opts.Archive != nil {
			if dest, rel := s.opts.Archive(ctx, j.Platform, j.Username, local); dest != "" {
				j.target = unused(filepath.Join(dest, rel), sid)
			}
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET target=? WHERE id=?`, j.target, j.ID); err != nil {
			return waiting(WaitingNetwork, err.Error(), s.now().Add(retryNetwork))
		}
	}
	if !within(j.target, downloadDir) {
		s.setStage(ctx, r, j, StatusVerifying, "move")
		err := s.copyInto(ctx, j.staging, j.target)
		if ctx.Err() != nil {
			return outcome{status: StatusQueued}
		}
		if err == nil {
			_ = os.RemoveAll(j.staging)
			return s.imported(j, j.target, "")
		}
		s.log.Warn("Couldn't move a download to its Archive folder; keeping it in the Download folder",
			"download", j.ID, "dest", j.target, "error", err)
		_ = os.RemoveAll(j.target) // what was copied; the folder was free when chosen
		warning = "Kept in the Download folder: the Archive folder couldn't be written (" + err.Error() + ")"
		j.target = local
		_, _ = s.db.ExecContext(ctx, `UPDATE downloads SET target=? WHERE id=?`, j.target, j.ID)
	}
	dir := unused(j.target, sid)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return failed(FailedImport, fmt.Errorf("the Download folder can't be written: %w", err))
	}
	if err := os.Rename(j.staging, dir); err != nil {
		// Another volume (the Download folder was changed): copy instead.
		if err := s.copyInto(ctx, j.staging, dir); err != nil {
			if ctx.Err() != nil {
				return outcome{status: StatusQueued}
			}
			_ = os.RemoveAll(dir)
			return failed(FailedImport, fmt.Errorf("the VOD couldn't be placed in the Download folder: %w", err))
		}
		_ = os.RemoveAll(j.staging)
	}
	return s.imported(j, dir, warning)
}

// imported tells Sharing and the VOD Archive about a VOD now at dir.
func (s *Service) imported(j *job, dir, warning string) outcome {
	if s.opts.Imported != nil {
		for _, f := range j.files {
			s.opts.Imported(filepath.Join(dir, f.Name), sharing.FileHash{Size: f.Size, SHA256: f.SHA256,
				PieceSize: f.PieceSize, Pieces: f.Pieces, BTRoot: f.BTRoot})
		}
	}
	if s.opts.Changed != nil {
		s.opts.Changed(dir)
	}
	return outcome{status: StatusDone, dir: dir, warning: warning}
}

// manifestWithOrigin is vod.json with the origin a Download adds; the VOD
// Archive reads both (vodindex).
type manifestWithOrigin struct {
	recording.Manifest
	Origin vodindex.Origin `json:"origin"`
}

// writeSidecars writes metadata.json and, last, vod.json into the staging
// folder.
func (s *Service) writeSidecars(j *job, sid string, start time.Time) error {
	obs := vodmeta.Observation{At: start, LiveMetadata: streamer.LiveMetadata{
		Title: j.Title, DisplayName: j.DisplayName, Category: j.Category}}
	doc := vodmeta.Document{Platform: j.Platform, Username: j.Username, SessionID: sid, Access: j.access}
	if obs.Title != "" || obs.DisplayName != "" || obs.Category != "" {
		doc.Observations = []vodmeta.Observation{obs}
	}
	if err := vodmeta.Write(j.staging, doc); err != nil {
		return err
	}
	m := manifestWithOrigin{
		Manifest: recording.Manifest{
			Version: 1, Producer: provenance.Producer, ProducerVersion: version.Version,
			ProducerCommit: version.Commit, ProvenanceSpec: provenance.SpecVersion,
			Platform: j.Platform, Username: j.Username, SessionID: sid, Writer: "download",
			Start: start, End: j.EndedAt, DurationSec: j.Duration, Access: j.access,
		},
		Origin: vodindex.Origin{Kind: vodindex.OriginDownload, SharedVOD: j.VOD, ImportedAt: s.now().UTC()},
	}
	for _, f := range j.files {
		m.TotalBytes += f.Size
		m.Files = append(m.Files, recording.ManifestFile{Name: f.Name, Bytes: f.Size, Start: f.StartedAt,
			End: f.EndedAt, DurationSec: f.Duration})
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(j.staging, ".vod-manifest-*")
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
	return os.Rename(tmp.Name(), filepath.Join(j.staging, manifestName))
}

// copyInto copies every file of src into dest, vod.json last, so the VOD
// Archive never reads a manifest whose files aren't there yet. Files moved
// within one volume are renamed, so src empties as it goes.
func (s *Service) copyInto(ctx context.Context, src, dest string) error {
	s.setBusy(dest, true)
	defer s.setBusy(dest, false)
	store, err := vodmove.ForDest(dest)
	if err != nil {
		return err
	}
	var files []string
	err = filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".vod-") {
			rel, err := filepath.Rel(src, p)
			if err != nil {
				return err
			}
			if rel != manifestName {
				files = append(files, rel)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	files = append(files, manifestName)
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := store.Store(ctx, filepath.Join(src, rel), path.Clean(filepath.ToSlash(rel))); err != nil {
			var missing *vodmove.ErrSourceMissing
			if errors.As(err, &missing) && rel != manifestName {
				continue
			}
			return err
		}
	}
	return nil
}

// localDir is where a VOD would be in the Download folder: the output
// template rendered as a recording session renders it, with the start added
// to the last folder's name when the template can't tell two sessions apart.
func localDir(downloadDir, tmpl, platform, username, sid string, t time.Time) string {
	if tmpl == "" {
		tmpl = vlconfig.DefaultOutputTemplate
	}
	rel := filepath.Clean(strings.NewReplacer(
		"{platform}", platform,
		"{username}", username,
		"{session_id}", sid,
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
	).Replace(tmpl))
	if !filepath.IsLocal(rel) {
		rel = filepath.Join(platform, username)
	}
	dir := filepath.Join(downloadDir, rel)
	if !namesSessionsApart(tmpl) {
		if rel == "." {
			return filepath.Join(dir, t.Format(datetimeLayout))
		}
		dir += "_" + t.Format(datetimeLayout)
	}
	return dir
}

// namesSessionsApart reports whether tmpl gives every session a folder of its
// own (internal/session's rule).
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

// unused returns dir, or a name beside it that nothing uses yet.
func unused(dir, sid string) string {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return dir
	}
	dir += "_" + sid
	for n := 2; ; n++ {
		cand := dir
		if n > 2 {
			cand = dir + "-" + strconv.Itoa(n-1)
		}
		if _, err := os.Lstat(cand); errors.Is(err, fs.ErrNotExist) {
			return cand
		}
	}
}

// within reports whether p is root or inside it.
func within(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && filepath.IsLocal(rel)
}
