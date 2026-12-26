package processing

import (
	"bytes"
	"io"
	"regexp"
	"strings"
)

// nonMonotonicKept is how many "Non-monotonic DTS" lines reach the log; the
// rest are only counted.
const nonMonotonicKept = 3

// notesKept is how many of ffmpeg's latest messages are kept for a report.
const notesKept = 4

// demuxStopped is what ffmpeg logs when an input error ends its reading early.
// It then writes what it had and exits 0.
const demuxStopped = "Error during demuxing"

// filterWriter wraps an io.Writer and thins out noisy ffmpeg messages. It also
// keeps ffmpeg's first complaint and its latest messages, and counts the
// timestamps ffmpeg had to move forward, for the job's error report.
type filterWriter struct {
	w    io.Writer
	buf  []byte // partial line buffer
	said string // first complaint, shortened by complaint
	// notes holds the latest notesKept messages, shortened, and segment the
	// one the HLS demuxer opened last, as "part/segment". Both stay as they
	// were at a demux error, which sets stopped.
	notes   []string
	segment string
	stopped bool
	// newTracks is set when ffmpeg passed over a video or audio track that
	// turned up after it had settled on the tracks to copy.
	newTracks bool
	// nonMonotonic counts "Non-monotonic DTS" lines: packets whose timestamp
	// went backwards and were squeezed in after the one before.
	nonMonotonic int
	firstNonMono string // the first of them, shortened by complaint
}

func (fw *filterWriter) Write(p []byte) (int, error) {
	fw.buf = append(fw.buf, p...)
	for {
		idx := bytes.IndexByte(fw.buf, '\n')
		if idx < 0 {
			break
		}
		line := fw.buf[:idx+1]
		fw.buf = fw.buf[idx+1:]
		if bytes.Contains(line, []byte("Non-monotonic DTS")) {
			fw.nonMonotonic++
			if fw.nonMonotonic == 1 {
				fw.firstNonMono = shorten(string(line))
			}
			if fw.nonMonotonic > nonMonotonicKept {
				continue
			}
		}
		fw.note(line)
		if _, err := fw.w.Write(line); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

// flush writes any remaining partial line in the buffer.
func (fw *filterWriter) flush() error {
	if len(fw.buf) > 0 {
		fw.note(fw.buf)
		_, err := fw.w.Write(fw.buf)
		fw.buf = nil
		return err
	}
	return nil
}

// note keeps what the error report needs from the line. Progress lines end in
// a carriage return, so each piece of the line is looked at on its own.
func (fw *filterWriter) note(line []byte) {
	for _, piece := range strings.Split(string(line), "\r") {
		if fw.said == "" {
			fw.said = complaint(piece)
		}
		fw.follow(strings.TrimSpace(piece))
	}
}

// follow keeps the latest messages up to a demux error. The one that names the
// fault often holds no word complaint looks for, such as "trun track id
// unknown, no tfhd was found" or "stream 0, offset 0x1f: partial file".
func (fw *filterWriter) follow(line string) {
	if fw.stopped || !logContextRe.MatchString(line) {
		return
	}
	if m := openingRe.FindStringSubmatch(line); m != nil {
		fw.segment = lastTwo(m[1])
		return
	}
	// The closing "[out#0/mp4] video:… audio:…" only sums up the sizes.
	if strings.Contains(line, "Auto-inserting") || strings.Contains(line, "Non-monotonic DTS") ||
		strings.HasPrefix(line, "[out#") {
		return
	}
	fw.newTracks = fw.newTracks || newTrackRe.MatchString(line)
	fw.notes = append(fw.notes, shorten(line))
	if len(fw.notes) > notesKept {
		fw.notes = fw.notes[1:]
	}
	fw.stopped = strings.Contains(line, demuxStopped)
}

var (
	complaintRe = regexp.MustCompile(`(?i)error|invalid|corrupt|impossible|failed|truncat`)
	// Windows prints the address without the 0x.
	logContextRe  = regexp.MustCompile(`\[([^\]@]+?) @ (?:0x)?[0-9a-fA-F]+\]`)
	openingRe     = regexp.MustCompile(`Opening '(.*)' for reading`)
	newTrackRe    = regexp.MustCompile(`New (?:video|audio) stream with index`)
	quotedRe      = regexp.MustCompile(`'[^']*'`)
	leadContextRe = regexp.MustCompile(`^(\[[^\]]*\]\s*)*`)
)

// complaint returns an ffmpeg log line shortened for an error report when it
// reads as a complaint, else "".
func complaint(line string) string {
	line = strings.TrimSpace(line)
	// The banner's build flags can hold "-Werror".
	if line == "" || strings.HasPrefix(line, "configuration:") || !complaintRe.MatchString(line) {
		return ""
	}
	return shorten(line)
}

// shorten readies an ffmpeg log line for an error report: the address in a
// "[mov @ 0x…]" prefix goes, every path keeps only its file name (the folders
// name the streamer, and sometimes the user), and the line is cut at 200 bytes.
func shorten(line string) string {
	line = strings.TrimSpace(line)
	line = logContextRe.ReplaceAllString(line, "[$1]")
	line = quotedRe.ReplaceAllStringFunc(line, func(q string) string {
		return "'" + baseName(strings.Trim(q, "'")) + "'"
	})
	// "[in#0/concat]" is a log context, not a path.
	ctx := leadContextRe.FindString(line)
	line = ctx + stripFolders(line[len(ctx):])
	if len(line) > 200 {
		line = strings.ToValidUTF8(line[:200], "") + "…"
	}
	return line
}

// stripFolders removes the folders of an unquoted path in s: everything from
// the start of the word holding the first separator to the last separator.
func stripFolders(s string) string {
	first := strings.IndexAny(s, `/\`)
	if first < 0 {
		return s
	}
	last := strings.LastIndexAny(s, `/\`)
	start := strings.LastIndexAny(s[:first], " '") + 1
	return s[:start] + s[last+1:]
}

// lastTwo is the last two elements of a slash- or backslash-separated path,
// joined by a slash: a segment's part folder and file name.
func lastTwo(p string) string {
	name := baseName(p)
	dir := baseName(strings.TrimRight(strings.TrimSuffix(p, name), `/\`))
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// baseName is the last element of a slash- or backslash-separated path.
func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}
