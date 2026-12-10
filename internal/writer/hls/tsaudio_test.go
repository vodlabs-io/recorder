package hls

import (
	"bufio"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/vodlabs-io/recorder/internal/writer/hlsingest"
)

// tsPacket builds one 188-byte transport packet, padding the payload with an
// adaptation field of stuffing when it is short.
func tsPacket(pid int, start bool, payload []byte) []byte {
	pkt := make([]byte, 0, tsPacketSize)
	b1 := byte(pid>>8) & 0x1f
	if start {
		b1 |= 0x40
	}
	room := tsPacketSize - 4
	if len(payload) >= room {
		pkt = append(pkt, tsSyncByte, b1, byte(pid), 0x10)
		return append(pkt, payload[:room]...)
	}
	stuff := room - len(payload) // adaptation field: length byte + flags + 0xff...
	pkt = append(pkt, tsSyncByte, b1, byte(pid), 0x30, byte(stuff-1))
	if stuff > 1 {
		pkt = append(pkt, 0x00)
		for i := 2; i < stuff; i++ {
			pkt = append(pkt, 0xff)
		}
	}
	return append(pkt, payload...)
}

func psiSection(tableID byte, body []byte) []byte {
	secLen := len(body) + 5 + 4 // fixed header after length + CRC
	sec := []byte{0x00, tableID, 0xb0 | byte(secLen>>8), byte(secLen), 0x00, 0x01, 0xc1, 0x00, 0x00}
	sec = append(sec, body...)
	return append(sec, 0, 0, 0, 0) // CRC is not checked
}

// adtsFrame builds an ADTS header plus the first byte of a raw data block whose
// first syntax element is element (0 = SCE, 1 = CPE).
func adtsFrame(channels, element byte) []byte {
	const profileLC, freq48k = 1, 3
	length := 7 + 1
	return []byte{
		0xff, 0xf1,
		profileLC<<6 | freq48k<<2 | channels>>2,
		(channels&3)<<6 | byte(length>>11),
		byte(length >> 3),
		byte(length&7)<<5 | 0x1f,
		0xfc,
		element << 5,
	}
}

// segment builds a TS segment with a PAT, a PMT naming video on 0x100 and
// (unless streamType is 0) audio of streamType on 0x101, a video packet, and
// one audio PES holding frame.
func segment(streamType byte, frame []byte) []byte {
	var seg []byte
	seg = append(seg, tsPacket(0, true, psiSection(0x00, []byte{0x00, 0x01, 0xf0, 0x00}))...) // program 1 → PMT 0x1000
	pmt := []byte{0xe1, 0x00, 0xf0, 0x00, 0x1b, 0xe1, 0x00, 0xf0, 0x00}
	if streamType != 0 {
		pmt = append(pmt, streamType, 0xe1, 0x01, 0xf0, 0x00)
	}
	seg = append(seg, tsPacket(0x1000, true, psiSection(0x02, pmt))...)
	seg = append(seg, tsPacket(0x100, true, []byte{0, 0, 1, 0xe0, 0, 0, 0x80, 0, 0, 0, 0, 0, 1, 0x09, 0xf0})...)
	pes := append([]byte{0, 0, 1, 0xc0, 0, 0, 0x80, 0x80, 5, 0x21, 0, 1, 0, 1}, frame...)
	return append(seg, tsPacket(0x101, true, pes)...)
}

func TestTSAudioConfigTellsMonoFromStereo(t *testing.T) {
	stereo, ok := tsAudioConfig(segment(streamTypeAAC, adtsFrame(2, 1)))
	if !ok {
		t.Fatal("stereo segment: no config")
	}
	mono, ok := tsAudioConfig(segment(streamTypeAAC, adtsFrame(1, 0)))
	if !ok {
		t.Fatal("mono segment: no config")
	}
	if want := [4]byte{1, 3, 2, 1}; stereo != want {
		t.Errorf("stereo config = %v, want %v", stereo, want)
	}
	if want := [4]byte{1, 3, 1, 0}; mono != want {
		t.Errorf("mono config = %v, want %v", mono, want)
	}
	if audioConfigKey(stereo) == audioConfigKey(mono) {
		t.Error("mono and stereo share a config key")
	}
	again, _ := tsAudioConfig(segment(streamTypeAAC, adtsFrame(2, 1)))
	if audioConfigKey(again) != audioConfigKey(stereo) {
		t.Error("the same configuration gave two keys")
	}
}

func TestTSAudioConfigMonoPayloadUnderStereoHeader(t *testing.T) {
	// A header claiming stereo over a single channel element still keys apart
	// from real stereo.
	lying, _ := tsAudioConfig(segment(streamTypeAAC, adtsFrame(2, 0)))
	stereo, _ := tsAudioConfig(segment(streamTypeAAC, adtsFrame(2, 1)))
	if audioConfigKey(lying) == audioConfigKey(stereo) {
		t.Error("a mono payload under a stereo header keyed as stereo")
	}
}

func TestTSAudioConfigUnknown(t *testing.T) {
	for name, seg := range map[string][]byte{
		"no audio stream":  segment(0, nil),
		"non-AAC audio":    segment(0x03, adtsFrame(2, 1)), // MPEG-1 audio
		"not a TS segment": []byte("#EXTM3U\nnot a segment, just text padded to one packet......................................................................................................................"),
		"empty":            nil,
	} {
		if _, ok := tsAudioConfig(seg); ok {
			t.Errorf("%s: got a config, want unknown", name)
		}
	}
}

// audioOnlySegment builds a TS segment whose PMT lists only an AAC stream on
// 0x101, holding one audio PES with frame.
func audioOnlySegment(frame []byte) []byte {
	var seg []byte
	seg = append(seg, tsPacket(0, true, psiSection(0x00, []byte{0x00, 0x01, 0xf0, 0x00}))...)
	pmt := []byte{0xe1, 0x01, 0xf0, 0x00, streamTypeAAC, 0xe1, 0x01, 0xf0, 0x00}
	seg = append(seg, tsPacket(0x1000, true, psiSection(0x02, pmt))...)
	pes := append([]byte{0, 0, 1, 0xc0, 0, 0, 0x80, 0x80, 5, 0x21, 0, 1, 0, 1}, frame...)
	return append(seg, tsPacket(0x101, true, pes)...)
}

// sinkKey runs segments through an archiveSink and returns the config key it
// reports as the Part finishes.
func sinkKey(t *testing.T, segs ...[]byte) string {
	t.Helper()
	dir := t.TempDir()
	idx, err := os.Create(filepath.Join(dir, "index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	var key string
	s := &archiveSink{
		outDir: dir, idxFile: idx, idxWriter: bufio.NewWriter(idx),
		logger: slog.New(slog.DiscardHandler), progressCh: make(chan int64, len(segs)+1),
		onConfigKey: func(k string) { key = k },
	}
	for i, body := range segs {
		seg := hlsingest.Segment{URI: fmt.Sprintf("https://cdn.example/%d.ts", i), Duration: 2, Sequence: uint64(i)}
		if err := s.Segment(seg, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Finish(nil); err != nil {
		t.Fatal(err)
	}
	return key
}

// TestConfigKeyTellsAudioOnlyParts pins the grouping a merge depends on: a
// merge that starts on a Part with no video stops where video begins, so such a
// Part keys apart from one with video and the same audio.
func TestConfigKeyTellsAudioOnlyParts(t *testing.T) {
	frame := adtsFrame(2, 1)
	withVideo := sinkKey(t, segment(streamTypeAAC, frame))
	audioOnly := sinkKey(t, audioOnlySegment(frame))
	if withVideo == audioOnly {
		t.Fatalf("audio-only and video Parts share the key %q", withVideo)
	}
	cfg, _ := tsAudioConfig(segment(streamTypeAAC, frame))
	if want := audioConfigKey(cfg); withVideo != want {
		t.Errorf("video Part key = %q, want the audio key %q unchanged", withVideo, want)
	}
	if again := sinkKey(t, audioOnlySegment(frame), audioOnlySegment(frame)); again != audioOnly {
		t.Errorf("two audio-only Parts keyed %q and %q", audioOnly, again)
	}
	// The first program table decides, as the first audio frame does.
	if mixed := sinkKey(t, audioOnlySegment(frame), segment(streamTypeAAC, frame)); mixed != audioOnly {
		t.Errorf("Part starting audio-only keyed %q, want %q", mixed, audioOnly)
	}
}
