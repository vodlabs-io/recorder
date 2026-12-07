package processing

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
)

// cleanPlaylist checks the fragments an fMP4 part playlist lists and, when any
// cannot be read through, writes a copy beside it without them
// (index.clean.m3u8). ffmpeg's concat demuxer stops the whole join at the first
// fragment it cannot read past, keeps what it had and exits 0, so one cut-off
// fragment costs every part after it. Missing and empty fragments are left out
// too: ffmpeg skips them, but their durations would count toward the length the
// output is checked against.
//
// It returns the playlist to read (the original when nothing was left out), how
// many fragments were left out and the first one's name. Fragments it cannot
// judge are kept: MPEG-TS segments, ones still encrypted and byte ranges.
func cleanPlaylist(playlist string) (string, int, string, error) {
	data, err := os.ReadFile(playlist)
	if err != nil {
		return playlist, 0, "", err
	}
	if bytes.Contains(data, []byte("#EXT-X-BYTERANGE")) {
		return playlist, 0, "", nil
	}
	dir := filepath.Dir(playlist)

	var out, pending []string
	var dropped int
	var first string
	mapped, encrypted := false, false
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			mapped = true
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			encrypted = tagAttr(line, "METHOD") != "NONE"
		}
		if strings.HasPrefix(line, "#") {
			pending = append(pending, line)
			continue
		}
		if !mapped || encrypted || strings.Contains(line, "://") ||
			!fragmentDamaged(filepath.Join(dir, line)) {
			out = append(append(out, pending...), line)
			pending = nil
			continue
		}
		// Keep the fragment's MAP, KEY and DISCONTINUITY lines for those
		// after it; drop its own duration and timestamp.
		for _, l := range pending {
			if !strings.HasPrefix(l, "#EXTINF") && !strings.HasPrefix(l, "#EXT-X-PROGRAM-DATE-TIME") {
				out = append(out, l)
			}
		}
		pending = nil
		if dropped == 0 {
			first = line
		}
		dropped++
	}
	if err := sc.Err(); err != nil {
		return playlist, 0, "", err
	}
	if dropped == 0 {
		return playlist, 0, "", nil
	}
	out = append(out, pending...)

	base := strings.TrimSuffix(filepath.Base(playlist), filepath.Ext(playlist))
	clean := filepath.Join(dir, base+".clean.m3u8")
	if err := os.WriteFile(clean, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		return playlist, 0, "", err
	}
	return clean, dropped, first, nil
}

// fragmentDamaged reports whether an fMP4 fragment is missing, empty or cut
// short: a box runs past the end of the file, or a movie fragment has no media
// data after it. Only box headers are read.
func fragmentDamaged(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return true
	}

	end, off := fi.Size(), int64(0)
	hdr := make([]byte, 16)
	awaitingData := false
	for off < end {
		if end-off < 8 {
			return true
		}
		if _, err := f.ReadAt(hdr[:8], off); err != nil {
			return true
		}
		size, typ, hlen := int64(binary.BigEndian.Uint32(hdr)), string(hdr[4:8]), int64(8)
		switch size {
		case 0: // runs to the end of the file
			size = end - off
		case 1:
			if end-off < 16 {
				return true
			}
			if _, err := f.ReadAt(hdr[8:16], off+8); err != nil {
				return true
			}
			size, hlen = int64(binary.BigEndian.Uint64(hdr[8:])), 16
		}
		if size < hlen || size > end-off {
			return true
		}
		switch typ {
		case "moof":
			if awaitingData {
				return true
			}
			awaitingData = true
		case "mdat":
			awaitingData = false
		}
		off += size
	}
	return awaitingData
}

// playlistHasSegments reports whether a playlist names any segment. ffmpeg
// ends a concat join at a listed playlist with none, with a zero exit status.
func playlistHasSegments(playlist string) bool {
	data, err := os.ReadFile(playlist)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return true
		}
	}
	return false
}

// partLeftOut reports whether a part folder holds segment files that its
// playlist, missing or naming none, leaves out of the join. Deleting it would
// lose them.
func partLeftOut(dir string) bool {
	return holdsSegments(dir) && !playlistHasSegments(filepath.Join(dir, "index.m3u8"))
}

// holdsSegments reports whether a part folder holds any segment file, listed
// or not.
func holdsSegments(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		n := e.Name()
		if e.Type().IsRegular() && filepath.Ext(n) != ".m3u8" && !strings.HasPrefix(n, "init_") {
			return true
		}
	}
	return false
}

// tagAttr returns the named attribute of a playlist tag line, unquoted.
func tagAttr(line, name string) string {
	_, attrs, _ := strings.Cut(line, ":")
	for _, a := range strings.Split(attrs, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(a), "=")
		if ok && k == name {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}
