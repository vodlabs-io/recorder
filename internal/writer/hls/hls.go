// Package hls records a Broadcast to a directory of segments and a VOD
// playlist, for processing to assemble once the Session ends.
//
// Reading the Origin is hlsingest's job; this is the Sink it hands bytes to.
package hls

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/vodlabs-io/recorder/internal/flvfix"
	"github.com/vodlabs-io/recorder/internal/provenance"
	"github.com/vodlabs-io/recorder/internal/segcodec"
	"github.com/vodlabs-io/recorder/internal/stream"
	"github.com/vodlabs-io/recorder/internal/writer/hlsingest"
)

const (
	fmp4InitPrefix = "init_"
	fmp4InitExt    = ".mp4"
	fmp4SegExt     = ".m4s"
)

// ffmpegSegmentExts are the segment extensions ffmpeg's HLS demuxer accepts
// (its allowed_segment_extensions default). It refuses to open a playlist
// naming any other.
var ffmpegSegmentExts = map[string]bool{
	".3gp": true, ".aac": true, ".avi": true, ".ac3": true, ".eac3": true,
	".flac": true, ".mkv": true, ".m3u8": true, ".m4a": true, ".m4s": true,
	".m4v": true, ".mpg": true, ".mov": true, ".mp2": true, ".mp3": true,
	".mp4": true, ".mpeg": true, ".mpegts": true, ".ogg": true, ".ogv": true,
	".oga": true, ".ts": true, ".vob": true, ".vtt": true, ".wav": true,
	".webvtt": true, ".cmfv": true, ".cmfa": true,
}

func playlistVersion(isFMP4 bool) int {
	if isFMP4 {
		return 6
	}
	return 3
}

// Config holds the configuration for HLS recording
type Config struct {
	URL          string
	OutDir       string
	PollInterval time.Duration
	UserAgent    string
	Headers      map[string]string // HTTP headers in "Key: Value" format
	Retries      int
	FileName     string
	// Variant is the session's quality preference ("best", "worst", "720p", …),
	// used only when URL turns out to be a master playlist. Empty means best.
	Variant string
	// URLTTL and RefreshURL cover an Origin that signs a playlist for less than
	// a Broadcast lasts; see hlsingest.Config.
	URLTTL     time.Duration
	RefreshURL func(context.Context) (string, error)
	// SeatLogin signs a seat's own requests in; see hlsingest.Config.
	SeatLogin map[string]string
	// MouflonKeys decrypts encrypted segment names; see hlsingest.Config.
	MouflonKeys map[string]string
	// SegmentRename rewrites segment URLs; see hlsingest.Config.
	SegmentRename *stream.SegmentRename
	// Provenance is written as a playlist comment; see provenance.Record.
	Provenance string
	// Tail skips segments the Session already recorded; see hlsingest.Config.
	Tail *hlsingest.Tail
	// OnConfigKey, when set, receives the Part's configuration key as the
	// Part finishes: the AAC configuration of its first MPEG-TS segment, or ""
	// when that is unknown (no AAC audio, or fragmented MP4 segments), marked
	// audio-only when the segments' program table lists no video, and with the
	// video codec when that is not H.264.
	OnConfigKey func(key string)
}

// Record records cfg.URL into cfg.OutDir until the Broadcast ends, ctx is
// cancelled or the Origin fails. It returns flvfix.ErrConfigChange when the
// Broadcast goes over to another video codec: the Part is complete up to there,
// and the next one starts with the new codec.
func Record(
	ctx context.Context,
	cfg Config,
	client *http.Client,
	logger *slog.Logger,
	progressCh chan<- int64,
) error {
	// Create index.m3u8 file and writer in the output dir
	idxFile, err := os.Create(filepath.Join(cfg.OutDir, cfg.FileName))
	if err != nil {
		return fmt.Errorf("create index.m3u8 file: %w", err)
	}
	defer logger.Debug("Closed index.m3u8 file")
	defer idxFile.Close()

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	sink := &archiveSink{
		outDir:      cfg.OutDir,
		idxFile:     idxFile,
		idxWriter:   bufio.NewWriter(idxFile),
		logger:      logger,
		progressCh:  progressCh,
		provenance:  cfg.Provenance,
		onConfigKey: cfg.OnConfigKey,
	}
	if cfg.Tail != nil {
		sink.stop = stop
	}

	err = hlsingest.Run(ctx, hlsingest.Config{
		URL:          cfg.URL,
		Variant:      cfg.Variant,
		UserAgent:    cfg.UserAgent,
		Headers:      cfg.Headers,
		SeatLogin:    cfg.SeatLogin,
		Retries:      cfg.Retries,
		PollInterval: cfg.PollInterval,
		// Some Origins stamp a local time with no offset, which the parser
		// rejects outright, taking the whole playlist with it.
		SanitizeTimestamps: true,
		URLTTL:             cfg.URLTTL,
		RefreshURL:         cfg.RefreshURL,
		MouflonKeys:        cfg.MouflonKeys,
		SegmentRename:      cfg.SegmentRename,
		Tail:               cfg.Tail,
	}, client, logger, sink)
	if sink.newVideo != "" {
		logger.Info("Video codec changed; the recording goes on in a new part",
			"from", sink.tracks.video, "to", sink.newVideo)
		return flvfix.ErrConfigChange
	}
	return err
}

// archiveSink writes each segment to disk under a name of its own and keeps a
// VOD playlist alongside them, rewritten as each segment lands so an
// interrupted Session still leaves a readable Part behind.
type archiveSink struct {
	outDir     string
	idxFile    *os.File
	idxWriter  *bufio.Writer
	logger     *slog.Logger
	progressCh chan<- int64

	provenance     string
	segLines       []string
	targetDuration float64
	initCount      int
	isFMP4         bool
	// lastWrittenKeyLine dedups the EXT-X-KEY passthrough, which is emitted
	// only for methods this writer cannot decrypt itself.
	lastWrittenKeyLine string

	onConfigKey func(key string)
	// tracks is what the Part's segments say of its tracks.
	tracks partTracks
	// pendingInit is an init segment no fragment has been recorded under yet.
	pendingInit []byte
	// stop ends the ingest. It is nil when the next Part could not tell which
	// segments this one holds, and would record them again.
	stop func()
	// newVideo is the codec the Broadcast went over to, "" until it does.
	newVideo string
}

// errVideoCodecChanged refuses a segment that belongs in the next Part.
var errVideoCodecChanged = errors.New("video codec changed")

// Init takes an fMP4 initialisation segment. It is written ahead of the first
// fragment it initialises: an ingest hands over the init of segments it then
// skips, and those are no part of this recording.
func (s *archiveSink) Init(_ hlsingest.Map, body []byte) error {
	s.isFMP4 = true
	s.pendingInit = body
	return nil
}

// writeInit writes the pending init segment and names it on the playlist.
func (s *archiveSink) writeInit() error {
	if s.pendingInit == nil {
		return nil
	}
	name := fmt.Sprintf("%s%02d%s", fmp4InitPrefix, s.initCount, fmp4InitExt)
	if err := os.WriteFile(filepath.Join(s.outDir, name), s.pendingInit, 0o644); err != nil {
		return fmt.Errorf("failed to write map file %s: %w", name, err)
	}
	s.initCount++
	s.segLines = append(s.segLines, fmt.Sprintf("#EXT-X-MAP:URI=%q", name))
	s.report(len(s.pendingInit))
	s.tracks.readInit(s.pendingInit)
	s.pendingInit = nil
	return nil
}

// codecChanged reports whether a segment is in another video codec than the
// Part's, and ends the ingest if so. A segment that does not tell never is.
//
// A segment joined with a separate audio rendition is recorded on regardless:
// the next Part could not tell which segments this one holds.
func (s *archiveSink) codecChanged(seg hlsingest.Segment, body []byte) bool {
	if s.stop == nil || s.tracks.video == "" || seg.AudioURI != "" {
		return false
	}
	var video string
	switch {
	case s.pendingInit != nil:
		video = segcodec.OfInit(s.pendingInit)
	case !s.isFMP4 && !seg.IsFMP4:
		video = segcodec.OfTS(body)
	}
	if video == "" || video == s.tracks.video {
		return false
	}
	s.newVideo = video
	s.stop()
	return true
}

// Segment writes the segment and appends it to the playlist.
func (s *archiveSink) Segment(seg hlsingest.Segment, body []byte) error {
	if seg.IsFMP4 {
		s.isFMP4 = true
	}
	if s.codecChanged(seg, body) {
		return errVideoCodecChanged
	}
	if err := s.writeInit(); err != nil {
		return err
	}
	s.recordKeyLine(seg.Key)

	// A fragmented-MP4 segment is named for what it is rather than for whatever
	// the Origin called it: ffmpeg's HLS demuxer refuses a segment whose
	// extension does not match the container it detects, so CHZZK's ".m4v"
	// fragments would make the recorded playlist unreadable at assembly time.
	// Any other segment keeps the Origin's extension when the demuxer accepts
	// it and is otherwise named ".ts", the container HLS assumes.
	ext := fmp4SegExt
	if !s.isFMP4 {
		ext = ""
		if u, err := url.Parse(seg.URI); err == nil {
			ext = strings.ToLower(path.Ext(u.Path))
		}
		if !ffmpegSegmentExts[ext] {
			ext = ".ts"
		}
	}
	if !s.isFMP4 {
		s.tracks.readTS(body)
	}
	name := fmt.Sprintf("%06d%s", seg.Sequence, ext)
	if err := os.WriteFile(filepath.Join(s.outDir, name), body, 0o644); err != nil {
		return fmt.Errorf("failed to write segment file %s: %w", name, err)
	}
	s.report(len(body))

	dur := seg.Duration
	if dur <= 0 {
		dur = s.targetDuration
	}
	if dur > s.targetDuration {
		s.targetDuration = dur
	}
	s.segLines = append(s.segLines, fmt.Sprintf("#EXTINF:%.3f,", dur), name)

	if err := s.writePlaylist(); err != nil {
		return fmt.Errorf("failed to write playlist: %w", err)
	}
	return nil
}

// Finish terminates the playlist however the ingest ended, including on a fetch
// or parse failure — the ordinary way a Broadcast ends. Without EXT-X-ENDLIST a
// demuxer reads the Part as live: it opens the last three segments and then
// blocks reloading, so assembly keeps seconds of a Session that ran for hours.
func (s *archiveSink) Finish(error) error {
	if err := writeFinalPlaylist(
		s.idxFile, s.idxWriter, s.segLines, s.targetDuration, s.isFMP4, s.provenance); err != nil {
		return fmt.Errorf("failed to write final playlist: %w", err)
	}
	s.logger.Debug("Wrote final playlist")
	if s.onConfigKey != nil {
		s.onConfigKey(s.tracks.configKey())
	}
	return nil
}

func (s *archiveSink) report(n int) {
	select {
	case s.progressCh <- int64(n):
	default:
		// Channel full or closed, skip update
	}
}

// recordKeyLine carries an EXT-X-KEY through to the recorded playlist for a
// segment hlsingest could not decrypt, so assembly can still be told the
// segments are encrypted.
func (s *archiveSink) recordKeyLine(key *hlsingest.Key) {
	if key == nil {
		s.lastWrittenKeyLine = ""
		return
	}
	attrs := fmt.Sprintf("METHOD=%s", key.Method)
	if key.URI != "" {
		attrs += fmt.Sprintf(",URI=%q", key.URI)
	}
	if key.IVAttr != "" {
		attrs += fmt.Sprintf(",IV=%s", key.IVAttr)
	}
	line := "#EXT-X-KEY:" + attrs
	if line != s.lastWrittenKeyLine {
		s.segLines = append(s.segLines, line)
		s.lastWrittenKeyLine = line
	}
}

func (s *archiveSink) writePlaylist() error {
	if _, err := s.idxFile.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := s.idxFile.Truncate(0); err != nil {
		return err
	}
	s.idxWriter.Reset(s.idxFile)
	writePlaylistHeader(s.idxWriter, s.targetDuration, s.isFMP4, s.provenance)
	for _, line := range s.segLines {
		fmt.Fprintln(s.idxWriter, line)
	}
	return s.idxWriter.Flush()
}

func writePlaylistHeader(w *bufio.Writer, target float64, isFMP4 bool, prov string) {
	td := int(target + 0.9999)
	if td <= 0 {
		td = 1
	}
	fmt.Fprintln(w, "#EXTM3U")
	if prov != "" {
		fmt.Fprintln(w, provenance.PlaylistComment(prov))
	}
	fmt.Fprintf(w, "#EXT-X-VERSION:%d\n", playlistVersion(isFMP4))
	fmt.Fprintf(w, "#EXT-X-TARGETDURATION:%d\n", td)
	fmt.Fprintln(w, "#EXT-X-MEDIA-SEQUENCE:0")
	fmt.Fprintln(w, "#EXT-X-PLAYLIST-TYPE:VOD")
}

func writeFinalPlaylist(
	f *os.File,
	w *bufio.Writer,
	segLines []string,
	target float64,
	isFMP4 bool,
	prov string,
) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	w.Reset(f)
	writePlaylistHeader(w, target, isFMP4, prov)
	for _, line := range segLines {
		fmt.Fprintln(w, line)
	}
	fmt.Fprintln(w, "#EXT-X-ENDLIST")
	return w.Flush()
}
