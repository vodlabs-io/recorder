package processing

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vodlabs-io/recorder/internal/mpegts"
	"github.com/vodlabs-io/recorder/internal/segcodec"
)

// tsClockSlack is how far, in 90 kHz ticks, a segment may start before the
// one ahead of it without being read as a clock restart: B-frame reordering
// and audio that opens a hair early stay well inside it.
const tsClockSlack = 90000 // 1s

// tsHeadBytes caps how much of a segment is read to find its first timestamp.
const tsHeadBytes = 512 << 10

// tsResetRuns splits an MPEG-TS part playlist wherever the stream's clock goes
// backwards or its video codec changes, writing one playlist per stretch beside
// it (index.run00.m3u8, …). A playlist that does neither is returned as is.
//
// An origin that restarts its encoder mid-broadcast starts its timestamps over,
// often without the EXT-X-DISCONTINUITY tag, and MPEG-TS wraps its 33-bit clock
// every 26.5 hours. Joined as one playlist, every packet after the reset lands
// on top of time already written: the mp4 muxer squeezes them in, the output
// keeps nearly all its bytes but only part of its length, and the group is
// rejected as short with its parts kept. The concat demuxer lays separately
// listed inputs end to end, so listing each stretch on its own restores the
// timeline.
//
// Segments whose timestamp cannot be read (encrypted, or not MPEG-TS) never
// cause a split.
func tsResetRuns(playlist string) ([]initRun, error) {
	prev, havePrev := int64(0), false
	video := ""
	return splitTS(playlist, func(head []byte) bool {
		if v := segcodec.OfTS(head); v != "" {
			changed := video != "" && v != video
			if video = v; changed {
				prev, havePrev = tsFirstPTS(head)
				return true
			}
		}
		pts, ok := tsFirstPTS(head)
		if !ok {
			return false
		}
		reset := havePrev && pts+tsClockSlack < prev
		prev, havePrev = pts, true
		return reset
	})
}

// tsTrackRuns splits an MPEG-TS part playlist wherever a segment carries its
// video or audio on a PID the ones before it did not name, or where an audio
// track named so far without a sound in it starts, writing one playlist per
// stretch beside it. ffmpeg takes a track on another PID for a new one, and it
// settles on the tracks to copy as it opens an input.
//
// Segments whose tables cannot be read never cause a split.
func tsTrackRuns(playlist string) ([]initRun, error) {
	named, heard := map[int]bool{}, map[int]bool{}
	return splitTS(playlist, func(head []byte) bool {
		streams, _ := mpegts.Streams(head)
		carrying := mpegts.Carrying(head)
		var pids []int
		changed := false
		for _, s := range streams {
			audio := mpegts.IsAudio(s.Type)
			if !audio && !mpegts.IsVideo(s.Type) {
				continue
			}
			pids = append(pids, s.PID)
			starts := audio && carrying[s.PID] && !heard[s.PID]
			changed = changed || len(named) > 0 && (!named[s.PID] || starts)
		}
		if changed {
			clear(named)
			clear(heard)
		}
		for _, pid := range pids {
			named[pid] = true
			heard[pid] = heard[pid] || carrying[pid]
		}
		return changed
	})
}

// tsTracksReordered reports whether MPEG-TS runs list their video or audio at
// different places in their program tables, such as video first in one and audio
// first in another. The concat demuxer pairs the tracks of its inputs by place,
// so joined as they are, one run's video would go into the other's audio.
func tsTracksReordered(runs []initRun) bool {
	var first []mpegts.Stream
	reordered := false
	for _, r := range runs {
		if r.init != nil {
			continue
		}
		streams := tsStreams(r.playlist)
		if first == nil {
			first = streams
		}
		for i := range min(len(first), len(streams)) {
			a, b := first[i].Type, streams[i].Type
			reordered = reordered || mpegts.IsVideo(a) != mpegts.IsVideo(b) ||
				mpegts.IsAudio(a) != mpegts.IsAudio(b)
		}
	}
	return reordered
}

// videoCodecs lists the distinct video codecs of the runs, in the order they
// turn up. A run whose codec cannot be read adds none.
func videoCodecs(runs []initRun) []string {
	var codecs []string
	for _, r := range runs {
		codec := segcodec.OfInit(r.init)
		if r.init == nil {
			codec = segcodec.OfStreams(tsStreams(r.playlist))
		}
		if codec != "" && !slices.Contains(codecs, codec) {
			codecs = append(codecs, codec)
		}
	}
	return codecs
}

// tsStreams lists the streams of a playlist's first segment with a readable
// program table.
func tsStreams(playlist string) []mpegts.Stream {
	for _, seg := range playlistSegmentPaths(playlist) {
		head, err := readHead(seg, tsHeadBytes)
		if err != nil {
			continue
		}
		if streams, ok := mpegts.Streams(head); ok {
			return streams
		}
	}
	return nil
}

// tsSilent reports whether an MPEG-TS playlist's segments list audio but carry
// none of it. An mp4 cannot hold such a track: nothing says what its sample
// rate is. It is false when a segment cannot be read.
func tsSilent(playlist string) bool {
	audio := map[int]bool{}
	for _, seg := range playlistSegmentPaths(playlist) {
		body, err := os.ReadFile(seg)
		if err != nil {
			return false
		}
		streams, ok := mpegts.Streams(body)
		if !ok {
			return false
		}
		for _, s := range streams {
			if mpegts.IsAudio(s.Type) {
				audio[s.PID] = true
			}
		}
		for pid := range mpegts.Carrying(body) {
			if audio[pid] {
				return false
			}
		}
	}
	return len(audio) > 0
}

// splitTS splits an MPEG-TS part playlist into one playlist per stretch.
// startsRun is given the head of each segment in turn and reports whether a new
// stretch opens there. A playlist with one stretch is returned as is.
func splitTS(playlist string, startsRun func(head []byte) bool) ([]initRun, error) {
	data, err := os.ReadFile(playlist)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(playlist)

	var header, pending []string
	var segs []partSeg
	key, inBody := "", false
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || line == "#EXT-X-ENDLIST":
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			// fMP4: init runs handle it.
			return []initRun{{playlist: playlist}}, nil
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			inBody = true
			key = line
			pending = append(pending, line)
		case !strings.HasPrefix(line, "#"):
			inBody = true
			segs = append(segs, partSeg{lines: append(pending, line), init: -1, key: key})
			pending = nil
		case !inBody && !strings.HasPrefix(line, "#EXTINF") && !strings.HasPrefix(line, "#EXT-X-DISCONTINUITY"):
			header = append(header, line)
		default:
			inBody = true
			pending = append(pending, line)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	// starts[i] opens a new stretch at segs[i].
	var starts []int
	for i, s := range segs {
		head, err := readHead(filepath.Join(dir, s.lines[len(s.lines)-1]), tsHeadBytes)
		if err == nil && startsRun(head) {
			starts = append(starts, i)
		}
	}
	if len(starts) == 0 {
		return []initRun{{playlist: playlist}}, nil
	}

	base := strings.TrimSuffix(filepath.Base(playlist), filepath.Ext(playlist))
	bounds := append(append([]int{0}, starts...), len(segs))
	out := make([]initRun, 0, len(bounds)-1)
	for r := 0; r+1 < len(bounds); r++ {
		var sb strings.Builder
		for _, l := range header {
			sb.WriteString(l + "\n")
		}
		run := segs[bounds[r]:bounds[r+1]]
		if k := run[0].key; k != "" && !slices.Contains(run[0].lines, k) {
			sb.WriteString(k + "\n")
		}
		for _, s := range run {
			for _, l := range s.lines {
				if l == "#EXT-X-DISCONTINUITY" {
					continue // each stretch is its own input now
				}
				sb.WriteString(l + "\n")
			}
		}
		sb.WriteString("#EXT-X-ENDLIST\n")
		p := filepath.Join(dir, fmt.Sprintf("%s.run%02d.m3u8", base, r))
		if err := os.WriteFile(p, []byte(sb.String()), 0o644); err != nil {
			return nil, err
		}
		out = append(out, initRun{playlist: p})
	}
	return out, nil
}

// tsFirstPTS returns the first video PTS in the head of an MPEG-TS segment, in
// 90 kHz ticks, falling back to the first PTS of any stream when the head holds
// no video. ok is false when the data is not readable MPEG-TS.
func tsFirstPTS(buf []byte) (pts int64, ok bool) {
	anyPTS, haveAny := int64(0), false
	for off := 0; off+188 <= len(buf); off += 188 {
		sid, v, found, sync := tsPacketPTS(buf[off : off+188])
		if !sync {
			return 0, false // not MPEG-TS, or encrypted
		}
		if !found {
			continue
		}
		if sid >= 0xE0 && sid <= 0xEF {
			return v, true
		}
		if !haveAny {
			anyPTS, haveAny = v, true
		}
	}
	return anyPTS, haveAny
}

// tsSpanTail is added to a measured span to cover its last frame's own length.
const tsSpanTail = 0.1

// tsSpan returns how long an MPEG-TS playlist's timestamps run, in seconds:
// from the earliest PTS at the head of its first segment to the latest in its
// last, plus tsSpanTail. ok is false when either end cannot be read.
func tsSpan(playlist string) (sec float64, ok bool) {
	segs := playlistSegmentPaths(playlist)
	if len(segs) == 0 {
		return 0, false
	}
	head, err := readHead(segs[0], tsHeadBytes)
	if err != nil {
		return 0, false
	}
	lo, _, ok := tsPTSBounds(head)
	if !ok {
		return 0, false
	}
	last, err := os.ReadFile(segs[len(segs)-1])
	if err != nil {
		return 0, false
	}
	_, hi, ok := tsPTSBounds(last)
	if !ok || hi < lo {
		return 0, false
	}
	return float64(hi-lo)/90000 + tsSpanTail, true
}

// clockSpan adds up how long the runs' timestamps run, in seconds. It is 0 when
// a run is not MPEG-TS or cannot be read.
func clockSpan(runs []initRun) float64 {
	var sum float64
	for _, r := range runs {
		if r.init != nil {
			return 0
		}
		sec, ok := tsSpan(r.playlist)
		if !ok {
			return 0
		}
		sum += sec
	}
	return sum
}

// tsPTSBounds returns the lowest and highest PTS of any stream in MPEG-TS
// data. ok is false when the data is not MPEG-TS or carries no PTS.
func tsPTSBounds(buf []byte) (lo, hi int64, ok bool) {
	for off := 0; off+188 <= len(buf); off += 188 {
		_, v, found, sync := tsPacketPTS(buf[off : off+188])
		if !sync {
			return 0, 0, false
		}
		if !found {
			continue
		}
		if !ok || v < lo {
			lo = v
		}
		if !ok || v > hi {
			hi = v
		}
		ok = true
	}
	return lo, hi, ok
}

// tsPacketPTS reads the PTS of a PES that starts in an MPEG-TS packet. sync is
// false when the packet does not open on a sync byte; found is false when no
// PES with a PTS starts in it.
func tsPacketPTS(pkt []byte) (sid byte, pts int64, found, sync bool) {
	if pkt[0] != 0x47 {
		return 0, 0, false, false
	}
	if pkt[1]&0x40 == 0 { // no payload unit start
		return 0, 0, false, true
	}
	p := 4
	switch pkt[3] >> 4 & 0x3 {
	case 1:
	case 3:
		p += 1 + int(pkt[4])
	default:
		return 0, 0, false, true
	}
	if p+14 > len(pkt) {
		return 0, 0, false, true
	}
	pes := pkt[p:]
	if pes[0] != 0 || pes[1] != 0 || pes[2] != 1 {
		return 0, 0, false, true
	}
	if pes[7]&0x80 == 0 { // no PTS
		return 0, 0, false, true
	}
	return pes[3], pesTimestamp(pes[9:14]), true, true
}

// readHead reads at most n bytes from the start of a file.
func readHead(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	m, err := io.ReadFull(f, buf)
	if err != nil && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	return buf[:m], nil
}

// playlistSegmentPaths lists the segment files a part playlist names, in order.
func playlistSegmentPaths(playlist string) []string {
	data, err := os.ReadFile(playlist)
	if err != nil {
		return nil
	}
	dir := filepath.Dir(playlist)
	var paths []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			paths = append(paths, filepath.Join(dir, line))
		}
	}
	return paths
}

// pesTimestamp decodes a 33-bit PES PTS/DTS field.
func pesTimestamp(b []byte) int64 {
	return int64(b[0]>>1&0x07)<<30 | int64(b[1])<<22 | int64(b[2]>>1)<<15 |
		int64(b[3])<<7 | int64(b[4]>>1)
}
