package processing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
	"github.com/vodlabs-io/recorder/internal/mpegts"
	"github.com/vodlabs-io/recorder/internal/provenance"
	"github.com/vodlabs-io/recorder/internal/recording"
	"github.com/vodlabs-io/recorder/internal/stream"
)

// processGroupJob concatenates a worker-defined group of parts into a single
// vodN.mp4, queues that file for move (when a destination is set), and frees the
// group's local inputs. The worker is authoritative for grouping and numbering,
// so the job is self-contained: its inputs and output name are frozen on the row.
//
// It is idempotent on retry: a stale partial output is discarded and re-produced
// while the inputs are still present, and a group whose inputs are already gone
// but whose output exists (a crash between concat and cleanup) is treated as
// produced. The per-file move row is enqueued idempotently, so a re-run never
// queues a duplicate move. An FLV part whose own convert job never ran is
// converted here. A group that lost some of its inputs, with no output yet, is
// joined from the ones left and reported.
func (j *job) processGroupJob(ctx context.Context, logger *slog.Logger, s *Service) error {
	if j.groupOutput == "" || len(j.groupInputs) == 0 {
		return fmt.Errorf("group job missing inputs or output")
	}

	outPath := filepath.Join(j.vod.BaseOutDir, j.groupOutput)
	inputs := j.groupInputPaths()
	present, missing := j.presentInputs(inputs)
	_, statErr := os.Stat(outPath)
	outExists := statErr == nil

	if len(missing) > 0 && !outExists {
		produced, err := s.fileMoveQueued(ctx, j.vod.SessionID, j.groupOutput)
		if err != nil {
			return err
		}
		if !produced && j.convertMissing(ctx, logger, missing) {
			present, missing = j.presentInputs(inputs)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	switch {
	case len(missing) == 0:
		_ = os.Remove(outPath) // discard a stale partial from a hard crash
		if err := j.joinGroup(ctx, logger, inputs, outPath); err != nil {
			return err
		}
	case outExists:
		logger.Warn("Resuming group from existing output", "output", j.groupOutput)
	case len(present) > 0:
		logger.Error("Joining a group without its missing parts",
			"output", j.groupOutput, "missing", missing, "on_disk", partEntries(j.vod.BaseOutDir))
		if err := j.joinGroup(ctx, logger, present, outPath); err != nil {
			return err
		}
	default:
		queued, err := s.fileMoveQueued(ctx, j.vod.SessionID, j.groupOutput)
		if err != nil {
			return err
		}
		if queued {
			logger.Info("Group already produced and queued for move", "output", j.groupOutput)
			return nil
		}
		if err := folderGone(j.vod.BaseOutDir); err != nil {
			return err
		}
		return fmt.Errorf("group %s: inputs missing and no output present", j.groupOutput)
	}

	// Grab the screenshot while the produced file is guaranteed local — the
	// move enqueued below may relocate it to a slow network destination. The
	// screenshot stays in the session folder's previews/ for the
	// end-of-session sweep to carry along. Best-effort: an ffmpeg without image support (older embedded
	// builds) must never fail the group.
	thumbPath := filepath.Join(j.vod.BaseOutDir, ThumbnailName(j.groupOutput))
	if _, err := os.Stat(thumbPath); os.IsNotExist(err) {
		if err := GenerateThumbnail(ctx, logger, outPath, thumbPath); err != nil {
			logger.Warn("Failed to generate thumbnail", "output", j.groupOutput, "error", err)
		}
	}
	// Previews come from the same local copy. A portrait video's thumbnail
	// becomes three frames side by side, so it is cached after this.
	hdr := PreviewHeader{Platform: j.vod.Platform, Username: j.vod.Username}
	if len(j.vod.Parts) > 0 {
		hdr.Start = j.vod.Parts[0].StartTime
	}
	if _, err := WritePreviews(ctx, logger, j.vod.BaseOutDir, j.vod.BaseOutDir, j.groupOutput, hdr); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		logger.Warn("Failed to generate previews", "output", j.groupOutput, "error", err)
	}
	// Copy it somewhere local before the move puts it out of easy reach.
	if _, err := os.Stat(thumbPath); err == nil {
		s.thumbnailCached(j.vod.SessionID, j.groupOutput, thumbPath)
	}

	// Queue the produced file for move before freeing inputs: the move targets the
	// output, so deleting the (now redundant) inputs is independent and safe.
	if err := s.enqueueFileMove(ctx, j, j.groupOutput); err != nil {
		return err
	}

	deletePartFiles := s.resolveDelete != nil && s.resolveDelete(ctx, j.strKey())
	j.deleteGroupInputs(logger, deletePartFiles, missing)
	logger.Info("Produced split group", "output", j.groupOutput, "part_count", len(j.groupInputs))
	return nil
}

// groupInputPaths maps the group's part stems to concat input paths: FLV parts
// are the converted .mp4 intermediates, WebM parts the raw .webm files, HLS
// parts the raw segment directories.
func (j *job) groupInputPaths() []string {
	paths := make([]string, 0, len(j.groupInputs))
	for _, stem := range j.groupInputs {
		switch j.vod.WriterName {
		case "flvwriter":
			paths = append(paths, filepath.Join(j.vod.BaseOutDir, stem+".mp4"))
		case "webmwriter":
			paths = append(paths, filepath.Join(j.vod.BaseOutDir, stem+".webm"))
		default:
			paths = append(paths, filepath.Join(j.vod.BaseOutDir, stem))
		}
	}
	return paths
}

// joinGroup joins the group's inputs into outPath. A join that ffmpeg stopped
// partway through FLV parts gets a second try on parts converted again from
// their raw files: a power cut can leave a conversion with stretches of zeros
// where its last writes never reached the disk, while the raw file is whole.
func (j *job) joinGroup(ctx context.Context, logger *slog.Logger, inputs []string, outPath string) error {
	err := j.concatGroup(ctx, logger, inputs, outPath)
	if err == nil || !j.lastRun.stopped || ctx.Err() != nil {
		return err
	}
	logger.Warn("A converted part cannot be read through; converting the parts again",
		"output", filepath.Base(outPath), "error", err)
	if !j.convertRaw(ctx, logger, j.groupInputs) {
		return err
	}
	return j.concatGroup(ctx, logger, inputs, outPath)
}

// concatGroup assembles the group's inputs into outPath. A lone FLV part's
// intermediate is renamed rather than remuxed. WebM parts are always remuxed,
// even alone: a part is written live, with no duration or cues to seek by, and
// the stream copy adds both.
func (j *job) concatGroup(ctx context.Context, logger *slog.Logger, inputs []string, outPath string) error {
	if j.vod.WriterName == "flvwriter" && len(inputs) == 1 {
		if err := os.Rename(inputs[0], outPath); err != nil {
			return fmt.Errorf("rename single part to %s: %w", filepath.Base(outPath), err)
		}
		logger.Info("Single part renamed", "to", filepath.Base(outPath))
		return nil
	}

	var listed []concatInput
	var runs []initRun
	var parts []partInfo
	var inBytes int64
	var wantSec float64
	for _, in := range inputs {
		// HLS parts are directories; concat their playlists, split at each
		// init-segment change. FLV and WebM parts are files.
		if recording.PartFileExt(j.vod.WriterName) != "" {
			listed = append(listed, concatInput{path: in})
			inBytes += pathSize(in)
			parts = append(parts, partInfo{name: filepath.Base(in)})
			continue
		}
		playlist := filepath.Join(in, "index.m3u8")
		if _, err := os.Stat(playlist); err != nil {
			logger.Warn("Skipping part with missing playlist", "part", filepath.Base(in), "error", err)
			continue
		}
		if err := endPlaylist(playlist); err != nil {
			logger.Warn("Failed to terminate part playlist", "part", filepath.Base(in), "error", err)
		}
		// A fragment cut short ends the whole join where it stands, so the
		// part is read without the ones that cannot be read through.
		read, dropped, first, err := cleanPlaylist(playlist)
		if err != nil {
			logger.Warn("Failed to check the part's fragments", "part", filepath.Base(in), "error", err)
		} else if dropped > 0 {
			defer os.Remove(read)
			logger.Warn("Leaving out fragments that cannot be read",
				"part", filepath.Base(in), "fragments", dropped, "first", first)
		}
		// So can a playlist naming no segment, such as one emptied by a crash
		// while it was being rewritten.
		if !playlistHasSegments(read) {
			logger.Warn("Skipping part with no segments listed", "part", filepath.Base(in))
			continue
		}
		inBytes += pathSize(in)
		sec := playlistDuration(read)
		wantSec += sec
		parts = append(parts, partInfo{
			name: filepath.Base(in), sec: sec, tracks: partTracks(playlist), playlist: playlist,
		})
		partRuns, err := initRuns(read)
		if err != nil {
			return fmt.Errorf("split part %s at init segments: %w", filepath.Base(in), err)
		}
		if len(partRuns) == 1 && partRuns[0].init == nil {
			if partRuns, err = tsResetRuns(read); err != nil {
				return fmt.Errorf("split part %s at clock restarts: %w", filepath.Base(in), err)
			}
			if len(partRuns) > 1 {
				logger.Info("Stream clock restarts within the part; joining each stretch on its own",
					"part", filepath.Base(in), "stretches", len(partRuns))
			}
		}
		for _, r := range partRuns {
			if r.playlist != read {
				defer os.Remove(r.playlist)
			}
		}
		runs = append(runs, partRuns...)
	}
	if len(listed) == 0 && len(runs) == 0 {
		return fmt.Errorf("group %s: none of its %d part(s) has anything to join; its parts are kept",
			filepath.Base(outPath), len(inputs))
	}

	// One video track holds one codec. ffmpeg copies a second one in after the
	// first without an error, and no player can decode it.
	if codecs := videoCodecs(runs); len(codecs) > 1 {
		return fmt.Errorf("group %s changes video codec (%s), which one file cannot hold; its parts are kept",
			filepath.Base(outPath), strings.Join(codecs, ", "))
	}

	j.clockSec = clockSpan(runs)

	// Runs under differing inits are remuxed one by one and the results
	// joined; the HLS demuxer applies only the first init it reads.
	remux := mixedInits(runs)
	if remux {
		logger.Info("Init segment changes within the group; remuxing each run",
			"output", filepath.Base(outPath), "runs", len(runs))
	}
	// MPEG-TS runs whose tracks do not line up are split where those change, cut
	// down to their first video and audio track, and joined after that.
	hasTS := slices.ContainsFunc(runs, func(r initRun) bool { return r.init == nil })
	realign := tsTracksReordered(runs)
	var playlists []string
	if realign {
		// Joined as they are, one run's video goes into the other's audio.
		logger.Info("Track order changes within the group; remuxing each run",
			"output", filepath.Base(outPath), "runs", len(runs))
	} else {
		var err error
		playlists, err = j.joinInputs(ctx, logger, listed, runs, outPath, func(r initRun) bool {
			return r.init != nil && remux
		})
		if err != nil {
			return err
		}
		if hasTS && j.newTracks {
			// A part can move its tracks to other PIDs partway, or list tracks
			// that carry nothing ahead of the ones that do. ffmpeg passes over
			// the media on the tracks it did not settle on and logs no error.
			realign = true
			logger.Warn("Tracks turned up partway through the parts; remuxing each run and joining again",
				"output", filepath.Base(outPath), "ffmpeg_notes", j.lastRun.notes)
		}
	}
	if realign {
		var split []initRun
		for _, r := range runs {
			if r.init != nil {
				split = append(split, r)
				continue
			}
			trackRuns, err := tsTrackRuns(r.playlist)
			if err != nil {
				return fmt.Errorf("split %s where its tracks change: %w", filepath.Base(r.playlist), err)
			}
			for _, tr := range trackRuns {
				if tr.playlist != r.playlist {
					defer os.Remove(tr.playlist)
				}
			}
			split = append(split, trackRuns...)
		}
		j.newTracks, j.unreadSec, j.stopRun = false, 0, ffmpegRun{}
		var err error
		if playlists, err = j.joinInputs(ctx, logger, nil, split, outPath, func(initRun) bool { return true }); err != nil {
			return err
		}
	}
	j.noteUnread(playlists...)
	if err := j.verifyGroupLength(ctx, logger, inBytes, wantSec, outPath, parts); err != nil {
		return err
	}
	if err := j.verifyGroupSound(ctx, logger, outPath, parts); err != nil {
		return err
	}
	return j.verifyGroupVideo(ctx, logger, outPath, parts)
}

// joinInputs joins the listed files, then the runs, into outPath. A run that
// remux picks is remuxed on its own first. It returns the playlists the join
// itself read.
//
// The concat demuxer takes its tracks from the first input alone, so where that
// is a remuxed run with no sound and a later one has some, the first is given
// an audio track to go with it.
func (j *job) joinInputs(
	ctx context.Context, logger *slog.Logger, listed []concatInput, runs []initRun, outPath string,
	remux func(initRun) bool,
) (playlists []string, err error) {
	var remuxed []string
	firstRemuxed := len(listed) == 0 && len(runs) > 0 && remux(runs[0])
	for _, r := range runs {
		if !remux(r) {
			playlists = append(playlists, r.playlist)
			listed = append(listed, playlistInput(logger, r.playlist))
			continue
		}
		mp4, err := j.remuxRun(ctx, logger, r)
		if err != nil {
			return nil, err
		}
		defer os.Remove(mp4)
		remuxed = append(remuxed, mp4)
		listed = append(listed, concatInput{path: mp4})
	}
	if sound := firstWithSound(ctx, logger, remuxed); sound >= 0 {
		j.sound = true
		if sound > 0 && firstRemuxed {
			logger.Info("Sound starts after the first run; giving that an audio track too",
				"output", filepath.Base(outPath), "runs_without_sound", sound)
			mp4, err := j.addAudioTrack(ctx, logger, remuxed[0], remuxed[sound])
			if err != nil {
				return nil, err
			}
			defer os.Remove(mp4)
			listed[0].path = mp4
		}
	}

	var sb strings.Builder
	for _, l := range listed {
		fmt.Fprintf(&sb, "file '%s'\n", l.path)
		if l.duration > 0 {
			fmt.Fprintf(&sb, "duration %.3f\n", l.duration)
		}
	}
	concatFilePath := filepath.Join(j.vod.BaseOutDir, "concat_list.txt")
	defer os.Remove(concatFilePath)
	if err := os.WriteFile(concatFilePath, []byte(sb.String()), 0o644); err != nil {
		return nil, fmt.Errorf("failed to write concat_list.txt: %w", err)
	}
	j.writeLogFile(fmt.Sprintf("Concatenating group %s: %d parts\n", filepath.Base(outPath), len(j.groupInputs)))

	hevc := len(listed) > 0 && hevcVideo(ctx, logger, listed[0].path)
	return playlists, j.runFFmpeg(ctx, j.concatArgs(concatFilePath, outPath, hevc), outPath, logger)
}

// concatInput is one entry of a group's concat list. A non-zero duration is
// listed with it, in place of the length the concat demuxer reads from it.
type concatInput struct {
	path     string
	duration float64
}

// playlistInput lists an MPEG-TS part playlist by its timestamps' span where
// that runs past its EXTINF total. The concat demuxer starts each input where
// the one before ends by its reported length, which for a playlist is the
// EXTINF total: tags that fall short put the next input over this one's tail,
// where the muxer squeezes it into a burst lasting milliseconds.
func playlistInput(logger *slog.Logger, playlist string) concatInput {
	in := concatInput{path: playlist}
	span, ok := tsSpan(playlist)
	if !ok {
		return in
	}
	tagged := playlistDuration(playlist)
	if span <= tagged {
		return in
	}
	in.duration = span
	if span-tagged >= 1 {
		logger.Info("Part's timestamps run past its playlist's durations; timing the join by the timestamps",
			"playlist", filepath.Base(filepath.Dir(playlist))+"/"+filepath.Base(playlist),
			"playlist_sec", tagged, "timestamps_sec", span)
	}
	return in
}

// verifyGroupLength fails a group whose output kept far less than its inputs
// held, or lost more than lostSlackSec where ffmpeg stopped reading or passed
// over a track. ffmpeg stops at a demux error it cannot get past, writes what
// it had and exits 0.
// The short output is removed and the error returns before deleteGroupInputs,
// so the parts are kept. inBytes is the inputs' size on disk,
// wantSec their playlist duration (0 when unknown), and parts describe them for
// the report.
func (j *job) verifyGroupLength(
	ctx context.Context, logger *slog.Logger, inBytes int64, wantSec float64, outPath string, parts []partInfo,
) error {
	var outBytes int64
	if fi, err := os.Stat(outPath); err == nil {
		outBytes = fi.Size()
	}
	run := j.lastRun
	if j.unreadSec > 0 {
		run = j.stopRun
	}
	stopped := run.stopped || j.unreadSec > 0 || j.newTracks
	var gotSec float64
	if wantSec > 0 || stopped {
		if probe, err := ffmpeg.Probe(ctx, logger, outPath); err == nil || errors.Is(err, ffmpeg.ErrNoVideo) {
			gotSec = probe.Duration
		} else {
			wantSec = 0 // no ffprobe in this build: judge by bytes alone
		}
	}
	var lostSec float64
	if stopped {
		lostSec = stopLostSec(inBytes, outBytes, wantSec, gotSec, j.unreadSec)
	}
	if !groupTooShort(inBytes, outBytes, wantSec, gotSec) && lostSec <= lostSlackSec {
		return nil
	}
	if !stopped && wantSec > 0 && j.wholeByClock(inBytes, outBytes, gotSec) {
		logger.Warn("Playlists run longer than their media; the group is whole by its size and timestamps",
			"output", filepath.Base(outPath), "input_bytes", inBytes, "output_bytes", outBytes,
			"playlist_sec", wantSec, "timestamps_sec", j.clockSec, "output_sec", gotSec)
		return nil
	}

	logger.Error("Group output is much shorter than its parts",
		"output", filepath.Base(outPath),
		"input_bytes", inBytes, "output_bytes", outBytes,
		"input_sec", wantSec, "output_sec", gotSec,
		"timestamps_sec", j.clockSec,
		"unread_sec", j.unreadSec,
		"parts", describeParts(parts),
		"fragments", describeFragments(parts),
		"ffmpeg_said", j.ffmpegSaid,
		"ffmpeg_notes", run.notes,
		"tracks_passed_over", j.newTracks,
		"last_segment", run.segment,
		"last_segment_boxes", segmentBoxes(j.vod.BaseOutDir, run.segment),
		"non_monotonic_dts", j.ffmpegNonMonotonic,
		"first_non_monotonic", j.ffmpegFirstNonMono)
	if err := os.Remove(outPath); err != nil && !os.IsNotExist(err) {
		logger.Warn("Failed to remove short output", "error", err)
	}
	if lostSec > lostSlackSec {
		return fmt.Errorf("group %s came out short: ffmpeg stopped reading its parts, losing about %.0fs; its parts are kept",
			filepath.Base(outPath), lostSec)
	}
	return fmt.Errorf("group %s came out short (%d of %d bytes, %.0f of %.0fs); its parts are kept",
		filepath.Base(outPath), outBytes, inBytes, gotSec, wantSec)
}

// wholeByClock reports whether an output holds all its MPEG-TS input whatever
// the playlists say: nearly every byte is there, it runs as long as the media's
// own timestamps, and none of those went backwards. Some origins tag segments
// as longer than they are. Time squeezed together at a clock restart keeps the
// bytes too, but leaves timestamps behind that ffmpeg had to move.
func (j *job) wholeByClock(inBytes, outBytes int64, gotSec float64) bool {
	return j.clockSec > 0 && j.ffmpegNonMonotonic == 0 &&
		float64(outBytes) >= float64(inBytes)*0.9 && gotSec >= j.clockSec*0.99-1
}

// lostSlackSec is how much media a join may lose before its group fails.
const lostSlackSec = 10

// stopLostSec estimates how much media a join lost where ffmpeg stopped
// reading. What it left unread is exact and comes first: the output's length
// can hide a loss, since gaps in the recording make it longer than the
// playlists' total. Where the unread media is unknown, it is the playlists'
// total the output falls short of or, for parts that are one file each, the
// missing bytes timed at the output's bitrate, allowing 1% for the container.
func stopLostSec(inBytes, outBytes int64, wantSec, gotSec, unreadSec float64) float64 {
	switch {
	case unreadSec > 0:
		return unreadSec
	case wantSec > 0:
		return wantSec - gotSec
	case outBytes > 0:
		return gotSec * (float64(inBytes)*0.99/float64(outBytes) - 1)
	}
	return 0
}

// noteUnread adds the media the latest ffmpeg run left unread of the
// playlists it was given, in the order it read them.
func (j *job) noteUnread(playlists ...string) {
	sec := unreadSec(playlists, j.lastRun)
	if sec > 0 {
		j.unreadSec += sec
		j.stopRun = j.lastRun
	}
}

// unreadSec sums the durations of the listed segments a run left unread.
// ffmpeg opens every segment in turn, so one that is not the last listed is
// where it stopped, whether or not it logged an error. That segment counts as
// unread. It is 0 when the segment is not among the playlists'.
func unreadSec(playlists []string, run ffmpegRun) float64 {
	var sec float64
	found, after := false, 0
	for _, p := range playlists {
		part := filepath.Base(filepath.Dir(p))
		for _, s := range playlistSegments(p) {
			if found {
				after++
			}
			found = found || part+"/"+s.uri == run.segment
			if found {
				sec += s.sec
			}
		}
	}
	if !found || (after == 0 && !run.stopped) {
		return 0
	}
	return sec
}

// groupTooShort reports whether a stream-copied output lost most of its input.
// With the parts' duration known, the output is short when it kept under three
// quarters of it (beyond a few seconds of slack). Bytes cannot judge that: a
// near-still broadcast in MPEG-TS is mostly per-packet overhead, so its MP4 is
// a fraction of the size at full length. Without a duration, keeping under a
// quarter of the bytes means the merge stopped early.
func groupTooShort(inBytes, outBytes int64, wantSec, gotSec float64) bool {
	if wantSec > 0 {
		return gotSec < wantSec*0.75 && wantSec-gotSec > 10
	}
	return inBytes > 0 && outBytes*4 < inBytes
}

// pathSize is a file's size, or the total size of the files under a directory.
func pathSize(path string) int64 {
	var n int64
	_ = filepath.WalkDir(path, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			n += fi.Size()
		}
		return nil
	})
	return n
}

// verifyGroupVideo fails a group that came out with no video track though one
// of its parts carries video. ffmpeg drops an input stream whose codec it
// cannot determine, writes the rest and exits 0, so failing here, before
// deleteGroupInputs, keeps the parts for a retry. A session that asked for an
// audio-only variant is exempt, and a group none of whose parts is known to
// carry video is left alone.
func (j *job) verifyGroupVideo(ctx context.Context, logger *slog.Logger, outPath string, parts []partInfo) error {
	if stream.IsAudioOnlyVariant(j.vod.Variant) {
		return nil
	}
	probe, err := ffmpeg.Probe(ctx, logger, outPath)
	if err != nil && !errors.Is(err, ffmpeg.ErrNoVideo) {
		// Older embedded builds ship no ffprobe. Not being able to run the check
		// is no reason to fail a group that is probably fine.
		logger.Warn("Could not verify the group's video track",
			"output", filepath.Base(outPath), "error", err)
		return nil
	}
	if !groupLostVideo(j.vod.Variant, probe) {
		return nil
	}
	if !videoParts(parts) {
		logger.Info("Group has no video track, and none of its parts is known to carry one",
			"output", filepath.Base(outPath), "parts", describeParts(parts))
		return nil
	}

	logger.Error("Group has no video track",
		"output", filepath.Base(outPath),
		"audio_codec", probe.AudioCodec,
		"duration_sec", probe.Duration,
		"parts", describeParts(parts))
	return fmt.Errorf("group %s has no video track (audio %q, %.0fs): "+
		"the source's decoder configuration was unreadable; its parts are kept",
		filepath.Base(outPath), probe.AudioCodec, probe.Duration)
}

// verifyGroupSound fails a group that came out with no sound though ffmpeg read
// some in one of its runs, so its parts are kept.
func (j *job) verifyGroupSound(ctx context.Context, logger *slog.Logger, outPath string, parts []partInfo) error {
	if !j.sound {
		return nil
	}
	probe, err := ffmpeg.Probe(ctx, logger, outPath)
	if err != nil || probe.AudioCodec != "" {
		return nil // no ffprobe in this build, or nothing lost
	}
	logger.Error("Group lost its sound",
		"output", filepath.Base(outPath),
		"duration_sec", probe.Duration,
		"parts", describeParts(parts),
		"ffmpeg_notes", j.lastRun.notes)
	if err := os.Remove(outPath); err != nil && !os.IsNotExist(err) {
		logger.Warn("Failed to remove the output without sound", "error", err)
	}
	return fmt.Errorf("group %s came out without the sound of its parts; they are kept", filepath.Base(outPath))
}

// groupLostVideo reports whether a probed group is missing video it should have
// had. Split from the probing so the decision can be tested without media.
func groupLostVideo(variant string, probe ffmpeg.ProbeResult) bool {
	if stream.IsAudioOnlyVariant(variant) {
		return false
	}
	return probe.VideoCodec == ""
}

// partInfo describes a part as the join read it.
type partInfo struct {
	name string
	// sec is the part's playlist duration, 0 when unknown.
	sec float64
	// tracks is one of the tracks constants, "" when unknown.
	tracks string
	// playlist is an HLS part's playlist, "" for a part that is one file.
	playlist string
}

const (
	tracksVideo     = "video"
	tracksAudioOnly = "audio-only"
	// What an fMP4 part's init segments declare. A declared track may hold no
	// samples, so a part is not known to carry video by its init alone.
	tracksInitVideo     = "video by its init"
	tracksInitAudioOnly = "audio-only by its init"
)

// partTracks reads which tracks an HLS part carries: from its init segments
// when its segments are fragmented MP4, else from the program table of its
// first MPEG-TS segment. It returns "" when that cannot be read.
func partTracks(playlist string) string {
	data, err := os.ReadFile(playlist)
	if err != nil {
		return ""
	}
	if bytes.Contains(data, []byte("#EXT-X-MAP:")) {
		return initTracks(playlistInits(filepath.Dir(playlist), data))
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !filepath.IsAbs(line) {
			line = filepath.Join(filepath.Dir(playlist), line)
		}
		f, err := os.Open(line)
		if err != nil {
			return ""
		}
		head := make([]byte, 64<<10)
		n, _ := io.ReadFull(f, head)
		f.Close()
		streams, ok := mpegts.Streams(head[:n])
		switch {
		case !ok:
			return ""
		case mpegts.HasVideo(streams):
			return tracksVideo
		}
		return tracksAudioOnly
	}
	return ""
}

// videoParts reports whether any part is known to carry video.
func videoParts(parts []partInfo) bool {
	for _, p := range parts {
		if p.tracks == tracksVideo {
			return true
		}
	}
	return false
}

// describeParts sums up the parts for a report: name, duration and tracks.
func describeParts(parts []partInfo) string {
	var sb strings.Builder
	for i, p := range parts {
		if i > 0 {
			sb.WriteString("; ")
		}
		tracks := p.tracks
		if tracks == "" {
			tracks = "tracks unknown"
		}
		fmt.Fprintf(&sb, "%s %.0fs %s", p.name, p.sec, tracks)
	}
	return sb.String()
}

// endPlaylist appends EXT-X-ENDLIST to a part playlist that lacks one, which is
// what a part killed mid-write leaves behind. ffmpeg reads an unterminated
// playlist as live: it opens only the last three segments, then blocks reloading
// until its retry budget runs out, reducing the whole part to a few seconds.
func endPlaylist(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if bytes.Contains(data, []byte("#EXT-X-ENDLIST")) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	tail := "#EXT-X-ENDLIST\n"
	if len(data) > 0 && data[len(data)-1] != '\n' {
		tail = "\n" + tail
	}
	_, err = f.WriteString(tail)
	return err
}

// concatArgs returns the ffmpeg arguments for concatenating a group. FLV output
// gets faststart and timestamp-repair flags, WebM output the timestamp repair;
// HLS just stream-copies the joined playlists. Every branch is a stream copy:
// nothing is encoded while a session records. hevc labels the MP4 branches'
// HEVC video for Apple's players (see hevcVideo).
func (j *job) concatArgs(concatFilePath, outPath string, hevc bool) []string {
	rec := j.provenanceRecord(filepath.Base(outPath))
	var args []string
	switch j.vod.WriterName {
	case "flvwriter":
		args = []string{
			"-hide_banner",
			"-loglevel", "warning",
			"-stats",
			"-analyzeduration", ffmpeg.AnalyzeDuration,
			"-f", "concat",
			"-safe", "0",
			"-i", concatFilePath,
			"-c", "copy",
			"-fflags", "+genpts",
			"-avoid_negative_ts", "make_zero",
			"-movflags", provenance.MovFlags("+faststart"),
		}
	case "webmwriter":
		// VP8 parts of different frame sizes join as they are: every VP8 key
		// frame carries its own size, and WebM players follow it.
		args = []string{
			"-hide_banner",
			"-loglevel", "warning",
			"-stats",
			"-f", "concat",
			"-safe", "0",
			"-i", concatFilePath,
			"-c", "copy",
			"-fflags", "+genpts",
			"-avoid_negative_ts", "make_zero",
			"-f", "webm",
		}
	default:
		args = []string{
			// The listed HLS playlists resolve to MPEG-TS segments, which carry no
			// container-level decoder config: a part that opens on audio is joined
			// into an audio-only group, with a zero exit status.
			"-analyzeduration", ffmpeg.AnalyzeDuration,
			"-f", "concat",
			"-safe", "0",
			"-i", concatFilePath,
			"-c", "copy",
		}
	}
	if hevc && j.vod.WriterName != "webmwriter" {
		args = append(args, hevcTagArgs...)
	}
	args = append(args, provenance.MetadataArgs(rec)...)
	return append(args, "-y", outPath)
}

// deleteGroupInputs frees a produced group's local inputs. FLV .mp4 intermediates
// are always removed; the raw part files and raw HLS segment directories are
// removed only when part-file deletion is enabled (otherwise they are retained
// for the end-of-session sweep, matching the global delete_part_files policy).
// An HLS part the join left out while it holds segments is always retained, as
// is every file of a part named in leftOut.
func (j *job) deleteGroupInputs(logger *slog.Logger, deletePartFiles bool, leftOut []string) {
	for _, stem := range j.groupInputs {
		if slices.Contains(leftOut, stem) {
			continue
		}
		if ext := recording.PartFileExt(j.vod.WriterName); ext != "" {
			if j.vod.WriterName == "flvwriter" {
				mp4 := filepath.Join(j.vod.BaseOutDir, stem+".mp4")
				if err := os.Remove(mp4); err != nil && !os.IsNotExist(err) {
					logger.Warn("Failed to remove intermediate part", "path", mp4, "error", err)
				}
			}
			if deletePartFiles {
				raw := filepath.Join(j.vod.BaseOutDir, stem+ext)
				if err := os.Remove(raw); err != nil && !os.IsNotExist(err) {
					logger.Warn("Failed to remove raw part", "path", raw, "error", err)
				}
			}
			continue
		}
		if !deletePartFiles {
			continue
		}
		dir := filepath.Join(j.vod.BaseOutDir, stem)
		if partLeftOut(dir) {
			logger.Warn("Keeping a part the join left out", "part", stem)
			continue
		}
		if err := os.RemoveAll(dir); err != nil && !os.IsNotExist(err) {
			logger.Warn("Failed to remove raw part dir", "path", dir, "error", err)
		}
	}
}

// convertMissing converts the FLV parts among stems whose raw file is on disk
// but whose intermediate is not, as when the recorder stopped as the part
// ended and its convert job was never queued. It reports whether any was
// converted.
func (j *job) convertMissing(ctx context.Context, logger *slog.Logger, stems []string) bool {
	if !j.convertRaw(ctx, logger, stems) {
		return false
	}
	logger.Warn("Converted parts whose conversion never ran", "parts", stems)
	return true
}

// convertRaw converts the FLV parts among stems whose raw file is on disk, over
// any conversion already there. It reports whether any was converted.
func (j *job) convertRaw(ctx context.Context, logger *slog.Logger, stems []string) bool {
	if j.vod.WriterName != "flvwriter" {
		return false
	}
	converted := false
	for _, stem := range stems {
		raw := filepath.Join(j.vod.BaseOutDir, stem+".ts")
		if _, err := os.Stat(raw); err != nil {
			continue
		}
		if err := j.convertFLVPart(ctx, logger, raw); err != nil {
			if ctx.Err() != nil {
				return converted
			}
			logger.Warn("Failed to convert the part", "part", stem, "error", err)
			continue
		}
		converted = true
	}
	return converted
}

// presentInputs splits the group's input paths into those on disk and the
// stems of those that are not.
func (j *job) presentInputs(paths []string) (present []string, missing []string) {
	for i, p := range paths {
		if _, err := os.Stat(p); err != nil {
			missing = append(missing, j.groupInputs[i])
			continue
		}
		present = append(present, p)
	}
	return present, missing
}

// partEntries names the part files and folders in dir.
func partEntries(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "pt") {
			names = append(names, e.Name())
		}
	}
	return names
}
