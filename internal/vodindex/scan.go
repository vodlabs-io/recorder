// Package vodindex builds the VOD Archive: it scans the Download, Archive and
// Scan folders for finished session folders (vod.mp4 / vodN.mp4), preferring
// the vod.json manifest written at processing time and falling back to a
// best-effort parse of the folder layout without one. The filesystem is the
// source of truth, so manual deletes and imports are always reflected.
//
// Not everything it lists is strictly a VOD: a session whose processing is
// still running is a Recording, and is listed in the "processing" state so a
// just-ended session never goes invisible. Those entries become VODs in place.
package vodindex

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vodlabs-io/recorder/internal/diskspace"
	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/retention"
	"github.com/vodlabs-io/recorder/internal/vodmeta"
)

// Session states surfaced to clients. Ready sessions are playable; processing
// and moving sessions exist on disk but are still being worked on. Recording
// is never surfaced: sessions still being recorded are suppressed from the
// archive entirely (live activity is the dashboard's job).
const (
	StateReady      = "ready"
	StateProcessing = "processing"
	StateMoving     = "moving"
	StateEncoding   = "encoding"
	StateRecording  = "recording"
)

// maxScanDepth bounds the recursive walk below each root. The default output
// template is 3 levels ({platform}/{username}/{datetime}); custom templates go
// deeper, but nothing sensible exceeds this.
const maxScanDepth = 6

// File is one produced output file of a session (vod.mp4 or vodN.mp4).
type File struct {
	Name        string    `json:"name"`
	Bytes       int64     `json:"bytes"`
	Start       time.Time `json:"start,omitzero"`
	End         time.Time `json:"end,omitzero"`
	DurationSec float64   `json:"duration_sec,omitempty"`
	HasThumb    bool      `json:"has_thumb"`
	// VideoCodec is the file's video codec as vod.json names it ("h264",
	// "hevc"), empty when unknown.
	VideoCodec string `json:"video_codec,omitempty"`
	// Missing marks a file vod.json names that is not on disk. Its bytes are
	// left out of the VOD's total.
	Missing bool `json:"missing,omitempty"`
}

// VOD is one recorded session folder, grouping every split file it holds.
type VOD struct {
	Dir  string `json:"dir"`  // absolute session folder path
	Root string `json:"root"` // scan root the folder was found under
	// DirMod is the session folder's modification time, the key a later scan
	// uses to decide it can reuse this entry instead of reading the folder
	// again. Zero when it could not be read, which never matches and so always
	// forces a re-read.
	DirMod      time.Time `json:"dir_mod,omitzero"`
	Platform    string    `json:"platform"`
	Username    string    `json:"username"`
	SessionID   string    `json:"session_id"`
	Start       time.Time `json:"start,omitzero"`
	End         time.Time `json:"end,omitzero"`
	TotalBytes  int64     `json:"total_bytes"`
	DurationSec float64   `json:"duration_sec"`
	State       string    `json:"state"`
	// LegacyLayout marks a folder that still keeps sidecars flat beside its
	// videos, as recorders up to 0.0.20 did, rather than under previews/.
	LegacyLayout bool `json:"legacy_layout,omitempty"`
	// Reason is why a session in the moving state is not progressing. Empty when
	// the move is simply running.
	Reason       string `json:"reason,omitempty"`
	FromManifest bool   `json:"from_manifest"`
	// Imported is when a Download brought the VOD in, from its vod.json's
	// origin; zero for a VOD recorded here. SharedVOD is the Shared VOD it
	// came from.
	Imported  time.Time `json:"imported,omitzero"`
	SharedVOD string    `json:"shared_vod,omitempty"`
	Files     []File    `json:"files"`
	// Titles are the stream titles the platform reported while the session was
	// recording, oldest first — a long broadcast is usually retitled more than
	// once. Empty for a session whose folder has no metadata sidecar, and for
	// platforms that report no title at all.
	//
	// This is a summary: the sidecar holds the full readings (category, tags,
	// viewer counts, whatever else the platform said), and is read from disk by
	// whoever wants them. Only the titles are carried in the listing, which is
	// paged by byte size.
	Titles []Title `json:"titles,omitempty"`
	// DisplayName is the last name the platform showed for the streamer while
	// the session was recording. Empty when the sidecar has none.
	DisplayName string `json:"display_name,omitempty"`

	// Favorite and ProtectedBy are the user's marks, set on the copy served to
	// clients and never stored in the index's cache: a mark change bumps the
	// listing's rev instead. ProtectedBy lists what protects the VOD from
	// cleanup: "vod", "streamer", "platform", "favorite".
	Favorite    bool     `json:"favorite,omitempty"`
	ProtectedBy []string `json:"protected_by,omitempty"`
}

// Title is one stream title a session ran under, with when the recorder first
// saw it.
type Title struct {
	Text string    `json:"text"`
	At   time.Time `json:"at,omitzero"`
}

// maxListedTitles bounds how many titles one session contributes to the
// listing. A stream retitled past this is unusual, and the sidecar on disk
// still holds every one of them.
const maxListedTitles = 50

// ActiveWork describes a session the processing service is still working on
// (post-recording): concat/finalize in flight, or files moving to a
// destination. The scanner uses it to badge sessions and to suppress the
// half-populated destination folder of an in-flight move.
type ActiveWork struct {
	BaseOutDir string
	Dest       string // archive folder root ("" when not moving)
	RelDir     string // session dir relative to Dest
	Platform   string
	Username   string
	SessionID  string
	State      string // StateProcessing or StateMoving
	// Reason says why a move is not progressing (no_space, unreachable, …), so
	// the archive can show a stuck VOD's cause instead of an endless "Moving…".
	// Empty while a move is simply in progress.
	Reason string
}

// Result is one scan of every root.
type Result struct {
	Sessions         []VOD     `json:"sessions"`
	UnavailableRoots []string  `json:"unavailable_roots"`
	ScannedAt        time.Time `json:"scanned_at"`
	// Rev identifies this listing's content generation: it increases whenever
	// the sessions or unavailable roots actually change (scan, Learn, Forget)
	// and is otherwise stable across rescans and daemon restarts, so clients
	// can skip re-downloading an unchanged archive.
	Rev int64 `json:"rev"`
	// Unprocessed are raw Recordings with no VOD file, no vod.json and no work
	// queued: what a crash before processing leaves behind. They are reported,
	// never listed as VODs, and never deleted by cleanup.
	Unprocessed []Unprocessed `json:"unprocessed,omitempty"`
	// Scanning is true when a background rescan is in flight and this listing
	// may be stale or (before the first scan finishes) empty. Clients show a
	// "scanning" state instead of "no recordings" so a cold archive doesn't look
	// empty while the first scan runs.
	Scanning bool `json:"scanning"`
}

// Unprocessed is one raw Recording folder with nothing produced from it.
type Unprocessed struct {
	Dir   string `json:"dir"`
	Root  string `json:"root"`
	Bytes int64  `json:"bytes"`
}

// vodFileRe matches produced output files: vod.mp4 (sole group) or vodN.mp4,
// or the same as .webm for a VP8 recording.
var vodFileRe = regexp.MustCompile(`^vod(\d*)\.(mp4|webm)$`)

// datetimeFormat is the {datetime} output-template token's layout; session
// folders without a manifest commonly use it as the folder name, so the
// scanner tries it to recover the session start time.
const datetimeFormat = "2006-01-02_15-04-05-0700"

// overlay is the scanner's view of in-flight work: session folders to suppress
// entirely (still recording, or the half-copied destination side of a move),
// and post-recording work (processing/moving) keyed by session folder for
// state badges and placeholder listings.
type overlay struct {
	suppressed map[string]bool
	work       map[string]ActiveWork
}

// buildOverlay indexes active work by cleaned session folder.
//
// A moving session exists in two places at once (local files not yet swept,
// destination files already copied): only the local, authoritative folder is
// listed; the destination side is suppressed until the sweep completes. A
// still-recording session's folder (which may already hold vodN.mp4 from
// mid-stream splits) stays out of the VOD Archive until it ends.
func buildOverlay(active []ActiveWork) overlay {
	o := overlay{suppressed: make(map[string]bool), work: make(map[string]ActiveWork)}
	for _, w := range active {
		dir := filepath.Clean(w.BaseOutDir)
		if w.State == StateRecording {
			o.suppressed[dir] = true
			continue
		}
		w.BaseOutDir = dir
		o.work[dir] = w
		if w.State == StateMoving && w.Dest != "" && w.RelDir != "" {
			o.suppressed[filepath.Clean(filepath.Join(w.Dest, w.RelDir))] = true
		}
	}
	return o
}

// Scan walks every root and returns the sessions found. Roots that can't be
// read are reported in UnavailableRoots rather than failing the scan (a NAS
// archive folder may simply be offline). active badges in-flight sessions
// and suppresses their half-copied destination folders.
//
// Reachability is probed under a timeout: an unreachable network drive must be
// reported as unavailable, not stall the whole scan waiting for it.
func Scan(ctx context.Context, roots []string, active []ActiveWork) Result {
	return ScanReusing(ctx, roots, active, nil)
}

// ScanReusing is Scan with the previous scan's sessions available for reuse.
// A folder that the last walk listed as a session, whose modification time has
// not moved since, is carried over on the strength of one stat instead of
// being read again — on a networked archive that is the difference between
// milliseconds and a tenth of a second per session, over thousands of them.
//
// Only folders the previous walk actually listed are eligible, so anything new
// is still discovered by reading it. Sessions with work in flight are never
// reused: a file being appended to does not change its folder's modification
// time, so their sizes and durations must come from the filesystem.
func ScanReusing(ctx context.Context, roots []string, active []ActiveWork, prev map[string]VOD) Result {
	res := Result{ScannedAt: time.Now()}
	o := buildOverlay(active)

	// A session the queue is working on must be read, whatever its folder's
	// timestamp says.
	reuse := prev
	if len(prev) > 0 && len(active) > 0 {
		reuse = make(map[string]VOD, len(prev))
		for dir, v := range prev {
			reuse[dir] = v
		}
		for _, w := range active {
			delete(reuse, filepath.Clean(w.BaseOutDir))
			if w.Dest != "" && w.RelDir != "" {
				delete(reuse, filepath.Clean(filepath.Join(w.Dest, w.RelDir)))
			}
		}
	}

	seenDir := make(map[string]bool)
	for _, root := range diskspace.Normalize(roots) {
		if err := diskspace.Reachable(ctx, root, diskspace.DefaultProbeTimeout); err != nil {
			res.UnavailableRoots = append(res.UnavailableRoots, root)
			continue
		}
		scanDir(root, root, 0, o, seenDir, reuse, &res.Sessions, &res.Unprocessed)
	}

	// Sessions still processing may not have produced any output file yet; make
	// sure they appear (with what the queue knows about them) so a just-ended
	// recording is never invisible.
	for _, w := range active {
		dir := filepath.Clean(w.BaseOutDir)
		if w.State == StateRecording || seenDir[dir] {
			continue
		}
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		seenDir[dir] = true
		res.Sessions = append(res.Sessions, VOD{
			Dir:       dir,
			Platform:  w.Platform,
			Username:  w.Username,
			SessionID: w.SessionID,
			State:     w.State,
			Reason:    w.Reason,
		})
	}

	// State and Reason travel together: a moving session whose reason is dropped
	// here reads as an ordinary in-progress move forever, which is the symptom
	// the reason exists to remove.
	for i := range res.Sessions {
		if w, ok := o.work[res.Sessions[i].Dir]; ok {
			res.Sessions[i].State = w.State
			res.Sessions[i].Reason = w.Reason
			if w.State == StateMoving {
				clearMissing(&res.Sessions[i])
			}
		} else if res.Sessions[i].State == "" {
			res.Sessions[i].State = StateReady
		}
	}

	sortSessions(res.Sessions)
	return res
}

// scanOne rescans a single session folder and reports whether it currently
// holds a listable session. It is the targeted counterpart of Scan for changes
// whose folder the daemon already knows (a recording produced, a move completed):
// Index.Learn merges its result into the cached listing without walking every
// root. ok=false means dir should not be listed — folder gone or empty,
// suppressed as in-flight work, or outside every scan root — exactly the cases
// where a full Scan would not list it either.
func scanOne(roots []string, dir string, active []ActiveWork) (VOD, bool) {
	dir = filepath.Clean(dir)
	o := buildOverlay(active)
	if o.suppressed[dir] {
		return VOD{}, false
	}
	root, ok := rootOf(roots, dir)
	if !ok {
		return VOD{}, false
	}

	c, err := readDirContents(dir)
	if err != nil {
		return VOD{}, false
	}
	if !c.hasManifest && len(c.vodFiles) == 0 {
		// Not (or no longer) a session folder by contents. Still list the
		// placeholder Scan would when the queue is working on it (a just-ended
		// recording with no output produced yet is never invisible).
		if w, ok := o.work[dir]; ok {
			return VOD{
				Dir:       dir,
				Platform:  w.Platform,
				Username:  w.Username,
				SessionID: w.SessionID,
				State:     w.State,
				Reason:    w.Reason,
			}, true
		}
		return VOD{}, false
	}

	s := buildSession(root, dir, c)
	if w, ok := o.work[dir]; ok {
		s.State = w.State
		s.Reason = w.Reason
		if w.State == StateMoving {
			clearMissing(&s)
		}
	} else {
		s.State = StateReady
	}
	return s, true
}

// rootOf resolves which scan root contains dir (the deepest match, mirroring
// how the walk would reach it) and enforces Scan's depth bound so a Learn
// never lists a folder a full walk wouldn't.
func rootOf(roots []string, dir string) (string, bool) {
	best := ""
	for _, root := range diskspace.Normalize(roots) {
		if dir != root && !strings.HasPrefix(dir, root+string(filepath.Separator)) {
			continue
		}
		if len(root) > len(best) {
			best = root
		}
	}
	if best == "" {
		return "", false
	}
	if rel, err := filepath.Rel(best, dir); err != nil ||
		(rel != "." && strings.Count(rel, string(filepath.Separator))+1 > maxScanDepth) {
		return "", false
	}
	return best, true
}

// sortSessions orders newest first with a stable tiebreak on path for
// deterministic output. Order by start, falling back to end so a session whose
// manifest records only `end` still sorts by when it happened.
func sortSessions(sessions []VOD) {
	sort.Slice(sessions, func(i, j int) bool {
		ta, tb := sessionTime(sessions[i]), sessionTime(sessions[j])
		if !ta.Equal(tb) {
			return ta.After(tb)
		}
		return sessions[i].Dir < sessions[j].Dir
	})
}

// sessionTime is the timestamp a session is ordered by: its start, falling back
// to its end when start is unknown (a manifest without one, or the filesystem
// fallback where only file mtimes are available).
func sessionTime(s VOD) time.Time {
	if !s.Start.IsZero() {
		return s.Start
	}
	return s.End
}

// dirContents classifies one folder's entries for the session heuristic.
//
// A folder's name alone never settles what it is: a streamer can be called
// "previews", "pt1_best" or ".luna.", and the output template decides where
// that name stands. The fields say what a name may be, and scanDir looks inside
// the folder where it matters.
type dirContents struct {
	hasManifest  bool
	hasMetadata  bool
	hasPreviews  bool // a previews/ folder, which holds the thumbnails
	hasPartFiles bool // raw Part files, the sign of a Recording
	legacy       bool // a flat preview sidecar
	vodFiles     []os.DirEntry
	thumbs       map[string]bool // flat thumbnails, by video name sans extension
	subdirs      []string
	partDirs     []string // named as an HLS Part's folder is; see isPartDir
	dotDirs      []string // named as a hidden folder is; see isStreamerDir
}

// A Part is named ptN_<quality>: a media file, or for HLS a folder.
var (
	partFileRe = regexp.MustCompile(`^pt\d+_.*\.(ts|flv|webm|mp4|m4s|mkv)$`)
	partDirRe  = regexp.MustCompile(`^pt\d+_`)
)

// partContentRe matches what the HLS writer puts in a Part's folder: the
// playlist, the numbered segments and the fMP4 initialisation segments.
var partContentRe = regexp.MustCompile(`^(index\.m3u8|\d{6,}\.\w+|init_\d+\.\w+)$`)

// previewsDir holds a session's thumbnails and previews, one folder per
// video: previews/vod1/thumbnail.jpg.
const previewsDir = "previews"

// maxOwnerReads bounds how many folders isStreamerDir reads in one dot folder
// before calling it hidden.
const maxOwnerReads = 32

// legacySidecar matches the flat preview sidecars of recorders up to
// 0.0.20 other than thumbnails, which are vodN.jpg.
var legacySidecar = regexp.MustCompile(`^(contact-sheet\.json|.+\.(thumbs\.vtt|scrub\.jpg|previews\.json|thumbs\.\d{3}\.jpg))$`)

// readDirContents reads dir and sorts its entries into the parts the session
// heuristic cares about: a manifest, produced vod*.mp4 files, their thumbnails,
// raw Parts, and subfolders by what their names may mean.
func readDirContents(dir string) (dirContents, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return dirContents{}, err
	}
	c := dirContents{thumbs: make(map[string]bool)}
	for _, e := range entries {
		name := e.Name()
		switch {
		case e.IsDir():
			switch {
			case name == retention.TrashDirName:
				// Deleted VODs on their way out.
			case strings.HasPrefix(name, "."):
				c.dotDirs = append(c.dotDirs, name)
			case partDirRe.MatchString(name):
				c.partDirs = append(c.partDirs, name)
			default:
				c.hasPreviews = c.hasPreviews || name == previewsDir
				c.subdirs = append(c.subdirs, name)
			}
		case name == recording.ManifestName:
			c.hasManifest = true
		case name == vodmeta.FileName:
			// Noted but not a session marker on its own: the sidecar is written
			// as soon as a recording starts, long before it has produced
			// anything to list.
			c.hasMetadata = true
		case vodFileRe.MatchString(name):
			c.vodFiles = append(c.vodFiles, e)
		case legacySidecar.MatchString(name):
			c.legacy = true
		case partFileRe.MatchString(name):
			c.hasPartFiles = true
		case strings.HasSuffix(name, ".jpg"):
			c.thumbs[strings.TrimSuffix(name, ".jpg")] = true
		}
	}
	return c, nil
}

// isPartDir reports whether dir, named ptN_…, is an HLS Part rather than the
// folder of a streamer or a session with such a name: it holds what the HLS
// writer records.
func isPartDir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && partContentRe.MatchString(e.Name()) {
			return true
		}
	}
	return false
}

// isStreamerDir reports whether the dot folder dir is a streamer's rather than
// a hidden one: the first session found in it names a streamer whose username
// the folder's name starts with. Hidden folders can hold sessions too (a trash,
// a snapshot of the archive), but not of a streamer they are named after.
//
// The comparison allows for file systems that keep the case a folder was first
// created with, and for Windows dropping the dot a name ends with.
func isStreamerDir(dir string) bool {
	reads := maxOwnerReads
	name := strings.ToLower(strings.TrimRight(sessionOwner(dir, &reads), ". "))
	return strings.HasPrefix(name, ".") &&
		strings.HasPrefix(strings.ToLower(filepath.Base(dir)), name)
}

// sessionOwner returns the username the first session at or under dir was
// recorded for, as its manifest or metadata sidecar has it, or "" when reads
// runs out before one is found.
func sessionOwner(dir string, reads *int) string {
	if *reads <= 0 {
		return ""
	}
	*reads--
	c, err := readDirContents(dir)
	if err != nil {
		return ""
	}
	if c.hasManifest {
		if m, err := recording.ReadManifest(dir); err == nil && m.Username != "" {
			return m.Username
		}
	}
	if c.hasMetadata {
		if doc, err := vodmeta.Read(dir); err == nil && doc.Username != "" {
			return doc.Username
		}
	}
	for _, sub := range c.subdirs {
		if owner := sessionOwner(filepath.Join(dir, sub), reads); owner != "" {
			return owner
		}
	}
	return ""
}

// scanDir recursively looks for session folders under dir. A folder containing
// a manifest or any vod*.mp4 is a session folder; its subtree is not descended
// further (raw Parts live inside it).
func scanDir(root, dir string, depth int, o overlay, seenDir map[string]bool, reuse map[string]VOD, out *[]VOD, raw *[]Unprocessed) {
	if depth > maxScanDepth || o.suppressed[dir] || seenDir[dir] {
		return
	}
	// The previous walk already established this folder is a session; if
	// nothing has been added to or removed from it since, its listing still
	// holds. One stat replaces a read of the folder, its manifest and every
	// file in it.
	if prev, ok := reuse[dir]; ok && !prev.DirMod.IsZero() {
		if info, err := os.Stat(dir); err == nil && info.ModTime().Equal(prev.DirMod) {
			seenDir[dir] = true
			*out = append(*out, prev)
			return
		}
	}
	c, err := readDirContents(dir)
	if err != nil {
		return
	}
	if c.hasManifest || len(c.vodFiles) > 0 {
		seenDir[dir] = true
		*out = append(*out, buildSession(root, dir, c))
		return
	}
	subdirs := c.subdirs
	var parts []string
	for _, name := range c.partDirs {
		if isPartDir(filepath.Join(dir, name)) {
			parts = append(parts, name)
		} else {
			subdirs = append(subdirs, name)
		}
	}
	for _, name := range c.dotDirs {
		if isStreamerDir(filepath.Join(dir, name)) {
			subdirs = append(subdirs, name)
		}
	}
	if (c.hasPartFiles || len(parts) > 0) && depth > 0 {
		// Work the queue knows about is listed as processing by Scan.
		if _, busy := o.work[dir]; !busy {
			*raw = append(*raw, Unprocessed{Dir: dir, Root: root, Bytes: recordingBytes(dir, parts)})
		}
	}
	// Also below a raw Recording: whatever made this folder look like one must
	// not hide the VODs under it.
	for _, sub := range subdirs {
		scanDir(root, filepath.Join(dir, sub), depth+1, o, seenDir, reuse, out, raw)
	}
}

// buildSession assembles a VOD from a folder's contents, preferring the
// manifest and falling back to the folder layout ({platform}/{username}/
// {datetime}) plus file stats for folders without one.
func buildSession(root, dir string, c dirContents) VOD {
	hasManifest, vodFiles := c.hasManifest, c.vodFiles
	s := VOD{Dir: dir, Root: root, LegacyLayout: c.legacy}
	// thumb reports whether a video has its thumbnail, flat or in previews/.
	thumb := func(name string) bool {
		if c.thumbs[trimExt(name)] {
			s.LegacyLayout = true
			return true
		}
		if !c.hasPreviews {
			return false
		}
		_, err := os.Stat(filepath.Join(dir, previewsDir, trimExt(name), "thumbnail.jpg"))
		return err == nil
	}
	if c.hasMetadata {
		s.Titles, s.DisplayName = readSidecar(dir)
	}
	// Stamp the folder so a later walk can decide to reuse this entry. Left
	// zero on error, which simply means it will be read again.
	if info, err := os.Stat(dir); err == nil {
		s.DirMod = info.ModTime()
	}

	// Index the files actually on disk.
	type diskFile struct {
		bytes   int64
		modTime time.Time
	}
	onDisk := make(map[string]diskFile, len(vodFiles))
	for _, e := range vodFiles {
		df := diskFile{}
		if info, err := e.Info(); err == nil {
			df.bytes = info.Size()
			df.modTime = info.ModTime()
		}
		onDisk[e.Name()] = df
	}

	if hasManifest {
		if m, origin, err := readManifest(dir); err == nil {
			s.FromManifest = true
			if origin.Kind == OriginDownload {
				s.Imported, s.SharedVOD = origin.ImportedAt, origin.SharedVOD
			}
			s.Platform = m.Platform
			s.Username = m.Username
			s.SessionID = m.SessionID
			s.Start = m.Start
			s.End = m.End
			s.TotalBytes = m.TotalBytes
			s.DurationSec = m.DurationSec

			// Start from the manifest's file list (files mid-move may not be on
			// disk here yet) and fold in any extra vod*.mp4 present on disk.
			listed := make(map[string]bool, len(m.Files))
			for _, mf := range m.Files {
				listed[mf.Name] = true
				f := File{
					Name:        mf.Name,
					Bytes:       mf.Bytes,
					Start:       mf.Start,
					End:         mf.End,
					DurationSec: mf.DurationSec,
					HasThumb:    thumb(mf.Name),
					VideoCodec:  mf.VideoCodec,
				}
				if df, ok := onDisk[mf.Name]; ok {
					if df.bytes > 0 {
						f.Bytes = df.bytes
					}
				} else {
					f.Missing = true
				}
				s.Files = append(s.Files, f)
			}
			for name, df := range onDisk {
				if !listed[name] {
					s.Files = append(s.Files, File{
						Name:     name,
						Bytes:    df.bytes,
						HasThumb: thumb(name),
					})
				}
			}
			sortFiles(s.Files)
			if hasMissing(s.Files) {
				// What is on disk, not what the manifest promised.
				s.TotalBytes = 0
				for _, f := range s.Files {
					if !f.Missing {
						s.TotalBytes += f.Bytes
					}
				}
			}
			return s
		}
	}

	// No (readable) manifest: recover what the layout offers.
	// The default template nests sessions as {platform}/{username}/{datetime},
	// so the parent is the username and the grandparent the platform.
	if rel, err := filepath.Rel(root, dir); err == nil && rel != "." {
		comps := strings.Split(rel, string(filepath.Separator))
		if len(comps) >= 2 {
			s.Username = comps[len(comps)-2]
		}
		if len(comps) >= 3 {
			s.Platform = comps[len(comps)-3]
		}
	}
	if t, err := time.ParseInLocation(datetimeFormat, filepath.Base(dir), time.Local); err == nil {
		s.Start = t
	}

	for name, df := range onDisk {
		s.Files = append(s.Files, File{
			Name:     name,
			Bytes:    df.bytes,
			HasThumb: thumb(name),
		})
		s.TotalBytes += df.bytes
		if df.modTime.After(s.End) {
			s.End = df.modTime
		}
	}
	if s.Start.IsZero() {
		// Last resort: the earliest output file's mtime approximates the
		// session end, which still beats no date at all for filtering.
		for _, df := range onDisk {
			if !df.modTime.IsZero() && (s.Start.IsZero() || df.modTime.Before(s.Start)) {
				s.Start = df.modTime
			}
		}
	}
	sortFiles(s.Files)
	return s
}

func hasMissing(files []File) bool {
	for _, f := range files {
		if f.Missing {
			return true
		}
	}
	return false
}

// clearMissing drops missing flags on a session the queue is moving: its
// files are mid-move, not gone.
func clearMissing(s *VOD) {
	for i := range s.Files {
		s.Files[i].Missing = false
	}
}

// recordingBytes totals a raw Recording: the files in dir and in the Parts
// named by parts, but not in other folders, which are scanned on their own.
func recordingBytes(dir string, parts []string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err == nil && e.IsDir() && filepath.Dir(p) == dir && !slices.Contains(parts, e.Name()) {
			return filepath.SkipDir
		}
		if err == nil && e.Type().IsRegular() {
			if info, err := e.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// sortFiles orders split files numerically: vod.mp4, vod1.mp4, vod2.mp4, …
// vod10.mp4 (lexical order would put vod10 before vod2).
func sortFiles(files []File) {
	sort.Slice(files, func(i, j int) bool {
		return vodFileNum(files[i].Name) < vodFileNum(files[j].Name)
	})
}

// vodFileNum extracts the split index of a vodN.mp4 or vodN.webm name; the
// undecorated vod.mp4 or vod.webm sorts first, unmatched names last.
func vodFileNum(name string) int {
	m := vodFileRe.FindStringSubmatch(name)
	if m == nil {
		return 1 << 30
	}
	if m[1] == "" {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 1 << 30
	}
	return n
}

func trimExt(name string) string {
	return strings.TrimSuffix(name, filepath.Ext(name))
}

// readSidecar lifts the title timeline and the streamer's latest display name
// out of a session's metadata sidecar. A missing or unreadable sidecar yields
// nothing: both decorate a listing that stands on its own without them.
func readSidecar(dir string) (titles []Title, displayName string) {
	doc, err := vodmeta.Read(dir)
	if err != nil {
		return nil, ""
	}
	for _, o := range doc.Observations {
		if n := strings.TrimSpace(o.DisplayName); n != "" {
			displayName = n
		}
	}
	seen := doc.Titles()
	if len(seen) == 0 {
		return nil, displayName
	}
	if len(seen) > maxListedTitles {
		seen = seen[:maxListedTitles]
	}
	titles = make([]Title, 0, len(seen))
	for _, t := range seen {
		titles = append(titles, Title{Text: t.Text, At: t.At})
	}
	return titles, displayName
}
