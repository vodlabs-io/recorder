package processing

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Descriptions of fMP4 fragments for the report of a join that came out short.
// A fragment can be whole and still stop ffmpeg, when its movie fragment does
// not fit the init segment it plays under or points outside its media data.
// The fragments stay on the user's machine, so the report describes them.

// reportedBoxes is how many top-level boxes describeBoxes lists.
const reportedBoxes = 8

// describeFragments sums up the fMP4 parts for a report: how many fragments
// and distinct inits each has, the track IDs the inits declare, and how many
// fragments carry a track that no init of the part does. It is "" when no part
// is fMP4.
func describeFragments(parts []partInfo) string {
	var out []string
	for _, p := range parts {
		if p.playlist == "" {
			continue
		}
		data, err := os.ReadFile(p.playlist)
		if err != nil {
			continue
		}
		dir := filepath.Dir(p.playlist)
		inits := playlistInits(dir, data)
		if len(inits) == 0 {
			continue
		}
		var declared [][]uint32
		for _, init := range inits {
			declared = append(declared, initTrackIDs(init))
		}

		total, stray, first := 0, 0, ""
		var strayIDs []uint32
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			total++
			ids := fragmentTrackIDs(filepath.Join(dir, line))
			if slices.ContainsFunc(declared, func(init []uint32) bool { return containsAll(init, ids) }) {
				continue
			}
			if stray == 0 {
				first, strayIDs = line, ids
			}
			stray++
		}
		s := fmt.Sprintf("%s %d fragments, %d init(s) with tracks %v", p.name, total, len(inits), declared)
		if stray > 0 {
			s += fmt.Sprintf(", %d on other tracks from %s %v", stray, first, strayIDs)
		}
		out = append(out, s)
	}
	return strings.Join(out, "; ")
}

func containsAll(set, ids []uint32) bool {
	for _, id := range ids {
		if !slices.Contains(set, id) {
			return false
		}
	}
	return true
}

// segmentBoxes describes a segment named as "part/segment" under dir, "" when
// there is none or it is not fMP4.
func segmentBoxes(dir, segment string) string {
	name := filepath.FromSlash(segment)
	if !filepath.IsLocal(name) {
		return ""
	}
	return describeBoxes(filepath.Join(dir, name))
}

// describeBoxes lists a fragment's top-level boxes with their sizes, and each
// track run of its movie fragments with its track ID, sample count and data
// offset, as in "styp 24, moof 588 (track 1: 50 samples at 596), mdat 35102".
// It returns "" for a file that is not fMP4.
func describeBoxes(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}

	var out []string
	end := fi.Size()
	for off := int64(0); off < end; {
		if len(out) == reportedBoxes {
			out = append(out, "…")
			break
		}
		hdr := make([]byte, 16)
		n, _ := f.ReadAt(hdr, off)
		if n < 8 {
			out = append(out, fmt.Sprintf("%d stray bytes", end-off))
			break
		}
		size, typ, hlen := int64(binary.BigEndian.Uint32(hdr)), string(hdr[4:8]), int64(8)
		switch {
		case size == 0:
			size = end - off
		case size == 1 && n == 16:
			size, hlen = int64(binary.BigEndian.Uint64(hdr[8:])), 16
		}
		if !boxType(typ) {
			if off == 0 {
				return ""
			}
			out = append(out, fmt.Sprintf("%d bytes that are no box", end-off))
			break
		}
		desc := fmt.Sprintf("%s %d", typ, size)
		if size < hlen || size > end-off {
			out = append(out, fmt.Sprintf("%s of %d left", desc, end-off))
			break
		}
		if typ == "moof" && size <= 16<<20 {
			moof := make([]byte, size-hlen)
			if _, err := f.ReadAt(moof, off+hlen); err == nil {
				desc += " (" + strings.Join(trackRuns(moof), "; ") + ")"
			}
		}
		out = append(out, desc)
		off += size
	}
	return strings.Join(out, ", ")
}

// trackRuns describes each track run of a movie fragment's payload.
func trackRuns(moof []byte) []string {
	const dataOffsetPresent = 0x1 // trun flag
	var out []string
	for _, traf := range childBoxes(moof, "traf") {
		track := "track unknown"
		for _, tfhd := range childBoxes(traf, "tfhd") {
			if len(tfhd) >= 8 {
				track = fmt.Sprintf("track %d", binary.BigEndian.Uint32(tfhd[4:]))
			}
		}
		runs := childBoxes(traf, "trun")
		if len(runs) == 0 {
			out = append(out, track+": no samples")
		}
		for _, trun := range runs {
			if len(trun) < 8 {
				out = append(out, track+": cut-off run")
				continue
			}
			s := fmt.Sprintf("%s: %d samples", track, binary.BigEndian.Uint32(trun[4:]))
			if trun[3]&dataOffsetPresent != 0 && len(trun) >= 12 {
				s += fmt.Sprintf(" at %d", int32(binary.BigEndian.Uint32(trun[8:])))
			}
			out = append(out, s)
		}
	}
	return out
}

// boxType reports whether s can be a box type: four printable characters.
func boxType(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] > '~' {
			return false
		}
	}
	return len(s) == 4
}
