package flvfix

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// xcamsAVCC is a sequence header captured from a WebRTC broadcaster's 1080p
// constrained-baseline stream (SPS id 19, PPS id 33). The encoder gave every
// IDR new ids and otherwise the same parameter sets.
const xcamsAVCC = "0142c028ffe100106742c0280a0c680780227e5807844235010006680441438f20"

// xcamsCfg returns the captured sequence-header payload with its SPS and PPS
// renumbered to spsID and ppsID, as the encoder sends on later IDRs.
func xcamsCfg(t *testing.T, spsID, ppsID uint32) []byte {
	t.Helper()
	avcc, err := hex.DecodeString(xcamsAVCC)
	if err != nil {
		t.Fatal(err)
	}
	sps := setUEFields(t, avcc[8:8+16], 24, []uint32{spsID})
	pps := setUEFields(t, avcc[8+16+3:], 0, []uint32{ppsID, spsID})
	p := []byte{0x17, 0x00, 0, 0, 0}
	p = append(p, avcc[:6]...)
	p = append(p, byte(len(sps)>>8), byte(len(sps)))
	p = append(p, sps...)
	p = append(p, 1, byte(len(pps)>>8), byte(len(pps)))
	return append(p, pps...)
}

// setUEFields rewrites the ue(v) fields after prefixBits to vals, keeping the
// rest of the RBSP.
func setUEFields(t *testing.T, nal []byte, prefixBits int, vals []uint32) []byte {
	t.Helper()
	rbsp := unescapeRBSP(nal[1:])
	r := bitReader{b: rbsp}
	var w bitWriter
	w.copyBits(rbsp, 0, prefixBits)
	r.skip(prefixBits)
	for _, v := range vals {
		r.ue()
		w.ue(v)
	}
	w.copyBits(rbsp, r.pos, lastOneBit(rbsp))
	w.bits(1, 1)
	if r.bad {
		t.Fatalf("unparsable NAL %x", nal)
	}
	return escapeRBSP([]byte{nal[0]}, w.buf)
}

// ueFields reads n ue(v) fields after prefixBits of a NAL's RBSP.
func ueFields(t *testing.T, nal []byte, prefixBits, n int) []uint32 {
	t.Helper()
	r := bitReader{b: unescapeRBSP(nal[1:])}
	r.skip(prefixBits)
	var v []uint32
	for range n {
		v = append(v, r.ue())
	}
	if r.bad {
		t.Fatalf("unparsable NAL %x", nal)
	}
	return v
}

// sliceNAL builds a CAVLC slice NAL (IDR when idr) referencing ppsID, with a
// body of macroblock bits that includes a run needing emulation prevention.
func sliceNAL(idr bool, ppsID uint32) []byte {
	var w bitWriter
	w.ue(0) // first_mb_in_slice
	if idr {
		w.ue(7) // slice_type I
	} else {
		w.ue(5) // slice_type P
	}
	w.ue(ppsID)
	w.bits(0x5a5a, 16)
	w.bits(0, 24) // escaped as 00 00 03 00
	w.bits(0x3c, 8)
	w.bits(1, 1)
	hdr := byte(0x41)
	if idr {
		hdr = 0x65
	}
	return escapeRBSP([]byte{hdr}, w.buf)
}

// frameTag builds a classic-FLV AVC coded-frame tag holding nals with 4-byte
// length fields.
func frameTag(ts int64, key bool, nals ...[]byte) []byte {
	p := []byte{0x27, 0x01, 0, 0, 0}
	if key {
		p[0] = 0x17
	}
	for _, n := range nals {
		p = append(p, byte(len(n)>>24), byte(len(n)>>16), byte(len(n)>>8), byte(len(n)))
		p = append(p, n...)
	}
	return buildTag(tagVideo, ts, p)
}

// frameNALs splits a classic-FLV AVC coded-frame payload into its NALs.
func frameNALs(t *testing.T, p []byte) [][]byte {
	t.Helper()
	var nals [][]byte
	for pos := 5; pos < len(p); {
		n := int(be32(p[pos:]))
		nals = append(nals, p[pos+4:pos+4+n])
		pos += 4 + n
	}
	return nals
}

func TestCanonicalAVCConfigRenumbersCapturedIDs(t *testing.T) {
	base, err := hex.DecodeString("1700000000" + xcamsAVCC)
	if err != nil {
		t.Fatal(err)
	}
	if got := xcamsCfg(t, 19, 33); !bytes.Equal(got, base) {
		t.Fatalf("fixture builder changed the captured config:\n got %x\nwant %x", got, base)
	}
	// The SPS bytes the stream sent for ids 20, 21 and 22.
	for id, prefix := range map[uint32]string{20: "6742c0280a8c", 21: "6742c0280b0c", 22: "6742c0280b8c"} {
		if got := hex.EncodeToString(xcamsCfg(t, id, 33+id-19)[13:]); !strings.HasPrefix(got, prefix) {
			t.Fatalf("SPS for id %d = %s, want prefix %s", id, got, prefix)
		}
	}

	want, nalLen, ok := canonicalAVCConfig(base)
	if !ok || nalLen != 4 {
		t.Fatalf("captured config not eligible: ok=%v nalLen=%d", ok, nalLen)
	}
	avcc := want[5:]
	spsEnd := 8 + be16(avcc[6:8])
	if got := ueFields(t, avcc[8:spsEnd], 24, 1); got[0] != 0 {
		t.Fatalf("canonical SPS id = %d", got[0])
	}
	if got := ueFields(t, avcc[spsEnd+3:], 0, 2); got[0] != 0 || got[1] != 0 {
		t.Fatalf("canonical PPS ids = %v", got)
	}
	for _, ids := range [][2]uint32{{20, 34}, {21, 35}, {22, 36}, {31, 255}, {0, 0}} {
		got, _, ok := canonicalAVCConfig(xcamsCfg(t, ids[0], ids[1]))
		if !ok || !bytes.Equal(got, want) {
			t.Fatalf("ids %v: canonical form differs:\n got %x\nwant %x", ids, got, want)
		}
		if !bytes.Equal(videoConfigIdentity(got), videoConfigIdentity(want)) {
			t.Fatalf("ids %v: identity differs", ids)
		}
	}
}

func TestCanonicalAVCConfigLeavesCABACAlone(t *testing.T) {
	// avcSeqHdr's PPS selects CABAC.
	if _, _, ok := canonicalAVCConfig(avcSeqHdr(0x41, 30)); ok {
		t.Fatal("CABAC config must not be renumbered")
	}
}

func TestParamSetIDChangesKeepOneOutput(t *testing.T) {
	var src []byte
	src = append(src, fileHeader()...)
	src = append(src, aCfgTag(0)...)
	ids := [][2]uint32{{19, 33}, {20, 34}, {21, 35}, {22, 36}}
	for i, id := range ids {
		ts := int64(i) * 1000
		src = append(src, buildTag(tagVideo, ts, xcamsCfg(t, id[0], id[1]))...)
		src = append(src, frameTag(ts, true, sliceNAL(true, id[1]), sliceNAL(true, id[1]))...)
		for f := int64(40); f < 1000; f += 40 {
			src = append(src, aRaw(ts+f-20)...)
			src = append(src, frameTag(ts+f, false, sliceNAL(false, id[1]))...)
		}
	}

	out, s, err := run(t, src)
	if err != nil {
		t.Fatalf("parameter-set id changes must not rotate: %v", err)
	}
	if st := s.Stats(); st.configChanges != 0 || st.dupConfigsDropped != int64(len(ids)-1) {
		t.Fatalf("stats = %+v", st)
	}
	tags := parseOutput(t, out.Bytes())
	checkInvariants(t, tags)

	wantCfg, _, _ := canonicalAVCConfig(xcamsCfg(t, 19, 33))
	cfgs, frames := 0, 0
	for _, tag := range tags {
		if tag.typ != tagVideo {
			continue
		}
		if parseVideoInfo(tag.payload).config {
			cfgs++
			if !bytes.Equal(tag.payload, wantCfg) {
				t.Fatalf("emitted config %x, want %x", tag.payload, wantCfg)
			}
			continue
		}
		frames++
		key := parseVideoInfo(tag.payload).keyframe
		for _, nal := range frameNALs(t, tag.payload) {
			if want := sliceNAL(key, 0); !bytes.Equal(nal, want) {
				t.Fatalf("slice %x, want %x", nal, want)
			}
		}
	}
	if cfgs != 1 || frames != len(ids)*25 {
		t.Fatalf("got %d configs and %d frames", cfgs, frames)
	}
	if got := s.Stats().paramSetIDTags; got != int64(frames) {
		t.Fatalf("paramSetIDTags = %d, want %d", got, frames)
	}
}

func TestParamSetIDsAlreadyZeroPassThrough(t *testing.T) {
	cfg := xcamsCfg(t, 0, 0)
	key := frameTag(0, true, sliceNAL(true, 0))
	src := stream(fileHeader(), aCfgTag(0), buildTag(tagVideo, 0, cfg), key, aRaw(20))
	out, s, err := run(t, src)
	if err != nil {
		t.Fatal(err)
	}
	if s.Stats().paramSetIDTags != 0 {
		t.Fatalf("stats = %+v", s.Stats())
	}
	if !bytes.Contains(out.Bytes(), key[:len(key)-prevSizeLen][tagHeaderLen:]) {
		t.Fatal("frame was rewritten")
	}
}

func TestInBandParamSetsRenumbered(t *testing.T) {
	cfg := xcamsCfg(t, 19, 33)
	avcc := cfg[5:]
	sps := avcc[8 : 8+16]
	pps := avcc[8+16+3:]
	src := stream(fileHeader(), aCfgTag(0), buildTag(tagVideo, 0, cfg),
		frameTag(0, true, sps, pps, sliceNAL(true, 33)), aRaw(20))
	out, _, err := run(t, src)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range parseOutput(t, out.Bytes()) {
		if tag.typ != tagVideo || parseVideoInfo(tag.payload).config {
			continue
		}
		nals := frameNALs(t, tag.payload)
		if ueFields(t, nals[0], 24, 1)[0] != 0 || ueFields(t, nals[1], 0, 2)[1] != 0 ||
			ueFields(t, nals[2], 0, 3)[2] != 0 {
			t.Fatalf("in-band ids not renumbered: %x", tag.payload)
		}
	}
}

func TestCABACParamSetIDChangeStillRotates(t *testing.T) {
	// avcSeqHdr's SPS content byte stands in for an id change here: a CABAC
	// config compares verbatim.
	src := stream(fileHeader(), vCfgTag(0, 0x41, 30), aCfgTag(0),
		gopSegment(0, 1000), vCfgTag(1000, 0x42, 30), gopSegment(1000, 2000))
	_, _, err := run(t, src)
	if !errors.Is(err, ErrConfigChange) {
		t.Fatalf("err = %v, want ErrConfigChange", err)
	}
}

func TestZeroUEFieldsEmulationPrevention(t *testing.T) {
	// A PPS id of 1 followed by bits that are escaped as D0 00 00 03 00 60
	// and, once the id shrinks to one bit, line up into E0 00 00 01 80: the
	// rewrite must drop the first escape and add the second.
	var w bitWriter
	w.ue(0) // first_mb_in_slice
	w.ue(0) // slice_type
	w.ue(1) // pic_parameter_set_id
	w.bits(0, 28)
	w.bits(1, 1)
	w.bits(1, 1) // rbsp_stop_one_bit
	nal := escapeRBSP([]byte{0x41}, w.buf)
	got, changed, ok := zeroUEFields(nal, 0, []bool{false, false, true})
	if !ok || !changed {
		t.Fatalf("ok=%v changed=%v", ok, changed)
	}
	if !bytes.Equal(nal, []byte{0x41, 0xd0, 0, 0, 3, 0, 0x60}) {
		t.Fatalf("fixture %x", nal)
	}
	if want := []byte{0x41, 0xe0, 0, 0, 3, 1, 0x80}; !bytes.Equal(got, want) {
		t.Fatalf("got %x, want %x", got, want)
	}
	if v := ueFields(t, got, 0, 3); v[2] != 0 {
		t.Fatalf("pps id = %d", v[2])
	}
}

// TestParamSetIDChangeDecodes splices two x264 streams with different
// parameter-set ids, as the captured encoder does, and checks that the
// sanitized output and its MP4 remux decode to the source frames.
func TestParamSetIDChangeDecodes(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg on PATH")
	}
	dir := t.TempDir()
	var clips [][]byte
	var crcs []string
	for _, id := range []string{"19", "20", "21"} {
		path := filepath.Join(dir, "clip"+id+".flv")
		cmd := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi",
			"-i", "testsrc2=size=320x240:rate=25:duration=1",
			"-vf", "hue=h="+id, // frames differ between clips
			"-c:v", "libx264", "-profile:v", "baseline", "-g", "25",
			"-x264-params", "sps-id="+id, "-an", "-y", path)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("ffmpeg cannot encode baseline H.264: %v: %s", err, b)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		clips = append(clips, b)
		crcs = append(crcs, frameCRCs(t, ffmpeg, path)...)
	}

	src := fileHeader()
	for i, clip := range clips {
		pos := be32(clip[5:9]) + prevSizeLen
		for int(pos) < len(clip) {
			size := uint32(be24(clip[pos+1:]))
			unit := bytes.Clone(clip[pos : pos+tagHeaderLen+size+prevSizeLen])
			pos += tagHeaderLen + size + prevSizeLen
			if unit[0] != tagVideo {
				continue
			}
			putTagTimestamp(unit, tagTimestamp(unit)+int64(i)*1000)
			src = append(src, unit...)
		}
	}

	var out bytes.Buffer
	s := New(&out, nil, Options{})
	if _, err := s.Write(src); err != nil {
		t.Fatalf("parameter-set id change must not rotate: %v", err)
	}
	if err := s.Finish(); err != nil {
		t.Fatal(err)
	}
	if s.Stats().paramSetIDTags == 0 {
		t.Fatal("no frames renumbered: x264 ignored sps-id?")
	}
	flv := filepath.Join(dir, "out.flv")
	if err := os.WriteFile(flv, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	mp4 := filepath.Join(dir, "out.mp4")
	if b, err := exec.Command(ffmpeg, "-v", "error", "-i", flv, "-c", "copy", "-y", mp4).CombinedOutput(); err != nil {
		t.Fatalf("remux: %v: %s", err, b)
	}
	for _, path := range []string{flv, mp4} {
		if got := frameCRCs(t, ffmpeg, path); strings.Join(got, " ") != strings.Join(crcs, " ") {
			t.Fatalf("%s decodes to %d frames that differ from the %d source frames",
				filepath.Base(path), len(got), len(crcs))
		}
	}
}

// frameCRCs decodes path strictly and returns each video frame's CRC.
func frameCRCs(t *testing.T, ffmpeg, path string) []string {
	t.Helper()
	b, err := exec.Command(ffmpeg, "-v", "error", "-xerror", "-i", path,
		"-map", "0:v", "-f", "framecrc", "-").Output()
	if err != nil {
		t.Fatalf("decode %s: %v", filepath.Base(path), err)
	}
	var crcs []string
	for _, line := range strings.Split(string(b), "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.Split(line, ",")
		crcs = append(crcs, strings.TrimSpace(f[len(f)-1]))
	}
	return crcs
}
