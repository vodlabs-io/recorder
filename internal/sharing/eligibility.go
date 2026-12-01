package sharing

import (
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg" // DecodeConfig of previews
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vodlabs-io/recorder/internal/processing"
	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/vodindex"
	"github.com/vodlabs-io/recorder/internal/vodmeta"
)

// Why a VOD isn't shared. The first three are the backend's own refusals,
// checked here first so nothing is hashed that would be refused; the backend
// decides in the end, and its other reasons (removed, taken_down, duplicate,
// invalid) come back from a sync.
const (
	ReasonPlatform = "platform" // not a Platform vod.garden lists
	ReasonAccess   = "access"   // paid, age-gated, or signed in where vod.garden doesn't allow it
	ReasonAdult    = "adult"    // the Broadcast was marked adult
	// Only here.
	ReasonExcluded   = "excluded"    // the user excluded it
	ReasonNoManifest = "no_manifest" // no vod.json, so its Streamer and times aren't known
	ReasonNotReady   = "not_ready"   // still processing, moving or encoding
	ReasonFiles      = "files"       // a file is missing, or there are too many
)

// Rules are what the backend accepts (GET /api/v1/share/rules), by this
// Recorder's Platform keys.
type Rules struct {
	Platforms         []string `json:"platforms"`
	SignedInPlatforms []string `json:"signed_in_platforms"`
	MaxUpserts        int      `json:"max_upserts"`
	MaxRemoves        int      `json:"max_removes"`
	MaxFiles          int      `json:"max_files"`
	MaxImageBytes     int64    `json:"max_image_bytes"`
}

// check says why a VOD on platform, recorded with access, may not be shared,
// or "" when it may.
func (r Rules) check(platform, access string, adult bool) string {
	in := func(list []string) bool {
		for _, p := range list {
			if p == platform {
				return true
			}
		}
		return false
	}
	if !in(r.Platforms) {
		return ReasonPlatform
	}
	switch access {
	case recording.AccessSignedOut:
	case recording.AccessSignedIn:
		if !in(r.SignedInPlatforms) {
			return ReasonAccess
		}
	default:
		return ReasonAccess
	}
	if adult {
		return ReasonAdult
	}
	return ""
}

// candidate is a VOD that may be shared once its files are hashed: what the
// backend is told about it, from vod.json and metadata.json. Never its
// folder, paths or logs.
type candidate struct {
	vod    vodindex.VOD
	access string
	entry  shareVOD // ID and file hashes are filled in once hashed
	paths  []string // the files, in entry.Files order
}

// evaluate decides whether v may be shared, and gathers what a sync says
// about it.
func evaluate(v vodindex.VOD, settings Settings, rules Rules, hasLogin func(string) bool) (candidate, string) {
	c := candidate{vod: v}
	if v.State != vodindex.StateReady {
		return c, ReasonNotReady
	}
	if !v.FromManifest || v.SessionID == "" || v.Platform == "" || v.Username == "" {
		return c, ReasonNoManifest
	}
	if _, ok := settings.Excluded(v.Platform, v.Username, v.SessionID); ok {
		return c, ReasonExcluded
	}
	maxFiles := MaxFilesPerVOD
	if rules.MaxFiles > 0 && rules.MaxFiles < maxFiles {
		maxFiles = rules.MaxFiles
	}
	if len(v.Files) == 0 || len(v.Files) > maxFiles {
		return c, ReasonFiles
	}
	for _, f := range v.Files {
		if f.Missing || f.Bytes <= 0 {
			return c, ReasonFiles
		}
	}

	m, err := readManifest(v.Dir)
	if err != nil {
		return c, ReasonNoManifest
	}
	c.access = m.Access
	if c.access == "" {
		// Recorded before access was: signed in if a login is configured for
		// the Platform now, which is the most this Recorder can say.
		c.access = recording.AccessSignedOut
		if hasLogin != nil && hasLogin(v.Platform) {
			c.access = recording.AccessSignedIn
		}
	}
	meta, _ := vodmeta.Read(v.Dir)
	if reason := rules.check(v.Platform, c.access, meta.Adult()); reason != "" {
		return c, reason
	}

	e := shareVOD{
		Platform:    v.Platform,
		Username:    v.Username,
		DisplayName: v.DisplayName,
		StartedAt:   v.Start.UTC(),
		EndedAt:     v.End.UTC(),
		Duration:    v.DurationSec,
		Access:      c.access,
	}
	if n := len(v.Titles); n > 0 {
		e.Title = v.Titles[n-1].Text
	}
	if cats := meta.Categories(); len(cats) > 0 {
		e.Category = cats[len(cats)-1].Text
	}
	e.Media = mediaInfo(v.Dir, v.Files[0].Name)
	for _, f := range v.Files {
		e.Files = append(e.Files, shareFile{Role: RoleVideo, Name: f.Name, Size: f.Bytes,
			StartedAt: f.Start.UTC(), EndedAt: f.End.UTC(), Duration: f.DurationSec})
		c.paths = append(c.paths, filepath.Join(v.Dir, f.Name))
	}
	if e.StartedAt.IsZero() || e.EndedAt.Before(e.StartedAt) {
		return c, ReasonNoManifest
	}
	c.entry = e
	return c, ""
}

func readManifest(dir string) (recording.Manifest, error) {
	var m recording.Manifest
	data, err := os.ReadFile(filepath.Join(dir, recording.ManifestName))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(data, &m)
}

// mediaInfo describes the first file from its previews.json, where it has
// one.
func mediaInfo(dir, file string) shareMedia {
	out := shareMedia{Container: strings.TrimPrefix(strings.ToLower(filepath.Ext(file)), ".")}
	data, err := os.ReadFile(filepath.Join(dir, processing.PreviewsManifestName(file)))
	if err != nil {
		return out
	}
	var p processing.PreviewsManifest
	if json.Unmarshal(data, &p) != nil {
		return out
	}
	out.Width, out.Height, out.FPS, out.VideoCodec = p.Width, p.Height, p.FrameRate, p.Codec
	return out
}

// storyboardLayout is the grid of a first file's scrub strip, as the backend
// takes it in a storyboard upload's query.
type storyboardLayout struct {
	Path         string
	Cols, Rows   int
	TileW, TileH int
	Times        []float64 // seconds
}

var errNoPreview = errors.New("no preview")

// posterPath is the first file's screenshot.
func posterPath(dir, file string) (string, error) {
	p := filepath.Join(dir, processing.ThumbnailName(file))
	if _, err := os.Stat(p); err != nil {
		return "", errNoPreview
	}
	return p, nil
}

// storyboard reads the first file's hover strip and its layout. A strip with
// a gap (a slot no frame could fill) has times that don't line up with its
// tiles, so it isn't used.
func storyboard(dir, file string) (storyboardLayout, error) {
	data, err := os.ReadFile(filepath.Join(dir, processing.PreviewsManifestName(file)))
	if err != nil {
		return storyboardLayout{}, errNoPreview
	}
	var p processing.PreviewsManifest
	if json.Unmarshal(data, &p) != nil || p.Scrub.Cols < 1 || p.Tile[0] < 1 || p.Tile[1] < 1 ||
		len(p.Scrub.TimesMs) != p.Scrub.Count || p.Scrub.Count == 0 {
		return storyboardLayout{}, errNoPreview
	}
	path := filepath.Join(dir, processing.ScrubStripName(file))
	f, err := os.Open(path)
	if err != nil {
		return storyboardLayout{}, errNoPreview
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return storyboardLayout{}, errNoPreview
	}
	l := storyboardLayout{Path: path, Cols: p.Scrub.Cols, TileW: p.Tile[0], TileH: p.Tile[1]}
	l.Rows = cfg.Height / l.TileH
	if l.Rows < 1 || l.Cols*l.TileW > cfg.Width || l.Cols*l.Rows != p.Scrub.Count {
		return storyboardLayout{}, errNoPreview
	}
	for _, ms := range p.Scrub.TimesMs {
		l.Times = append(l.Times, float64(ms)/1000)
	}
	return l, nil
}

// vodTime orders VODs newest first, so a VOD that just finished (and is still
// in the page cache) is hashed before the archive.
func vodTime(v vodindex.VOD) time.Time {
	if !v.End.IsZero() {
		return v.End
	}
	return v.Start
}
