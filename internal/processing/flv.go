package processing

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/vodlabs-io/recorder/internal/ffmpeg"
	"github.com/vodlabs-io/recorder/internal/provenance"
)

// processFLVConvert converts a single flvwriter .ts part into .mp4. Conversions
// run eagerly, per part, during recording so a group's concat (which consumes the
// .mp4 intermediates) is ready the moment its split boundary is reached.
func (j *job) processFLVConvert(ctx context.Context, logger *slog.Logger) error {
	if j.inputPath == "" {
		return fmt.Errorf("missing input path for convert job")
	}
	if err := folderGone(j.vod.BaseOutDir); err != nil {
		return err
	}
	return j.convertFLVPart(ctx, logger, j.inputPath)
}

// convertFLVPart converts the flvwriter part at inputPath into the .mp4
// intermediate beside it.
func (j *job) convertFLVPart(ctx context.Context, logger *slog.Logger, inputPath string) error {
	outputPath := inputPath
	if before, ok := strings.CutSuffix(outputPath, ".ts"); ok {
		outputPath = before + ".mp4"
	} else if !strings.HasSuffix(outputPath, ".mp4") {
		outputPath = outputPath + ".mp4"
	}

	args := flvConvertArgs(inputPath, outputPath, j.provenanceRecord(filepath.Base(outputPath)),
		hevcVideo(ctx, logger, inputPath))

	logger.Info("Converting flvwriter part", "input", inputPath, "output", outputPath)
	j.writeLogFile(fmt.Sprintf("Converting .ts to .mp4 with args: %s\n", strings.Join(args, " ")))

	return j.runFFmpeg(ctx, args, outputPath, logger)
}

// flvConvertArgs is the .ts -> .mp4 remux for one flvwriter part. hevc labels
// HEVC video for Apple's players (see hevcVideo).
func flvConvertArgs(inputPath, outputPath, rec string, hevc bool) []string {
	args := []string{
		// MPEG-TS carries no container-level decoder config, so the codec
		// parameters are only known once a video packet has been parsed. A
		// part that opens on audio pushes that past the default window, and
		// the copy then silently produces an audio-only .mp4 and exits 0.
		"-analyzeduration", ffmpeg.AnalyzeDuration,
		"-i", inputPath,
		"-err_detect", "ignore_err",
		"-fflags", "+genpts+discardcorrupt+igndts",
		"-avoid_negative_ts", "make_zero",
		"-loglevel", "error",
		"-c", "copy",
		"-flags", "+global_header",
		"-movflags", provenance.MovFlags("+faststart"),
	}
	if hevc {
		args = append(args, hevcTagArgs...)
	}
	args = append(args, provenance.MetadataArgs(rec)...)
	return append(args, "-y", outputPath)
}

// hevcTagArgs label HEVC video hvc1 in an MP4. ffmpeg's default, hev1, is one
// QuickTime, Photos and Safari will not play.
var hevcTagArgs = []string{"-tag:v", "hvc1"}

// hevcVideo reports whether the file's video is HEVC. ffmpeg refuses an hvc1
// label on any other codec, so the label is only asked for after this check.
// A file that cannot be probed is taken as not HEVC.
func hevcVideo(ctx context.Context, logger *slog.Logger, path string) bool {
	res, err := ffmpeg.Probe(ctx, logger, path)
	if err != nil {
		logger.Debug("Could not probe the video codec", "file", filepath.Base(path), "error", err)
		return false
	}
	return res.VideoCodec == "hevc"
}
