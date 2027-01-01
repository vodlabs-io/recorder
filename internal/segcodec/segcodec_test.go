package segcodec

import (
	"encoding/binary"
	"slices"
	"testing"

	"github.com/vodlabs-io/recorder/internal/mpegts"
)

func box(typ string, parts ...[]byte) []byte {
	body := slices.Concat(parts...)
	return slices.Concat(binary.BigEndian.AppendUint32(nil, uint32(8+len(body))), []byte(typ), body)
}

// trak is a track with the given handler and sample entry.
func trak(handler, entry string) []byte {
	return box("trak", box("mdia",
		box("hdlr", make([]byte, 8), []byte(handler), make([]byte, 13)),
		box("minf", box("stbl", box("stsd", make([]byte, 8), box(entry, make([]byte, 78)))))))
}

func TestOfInit(t *testing.T) {
	sound := trak("soun", "mp4a")
	for name, tc := range map[string]struct {
		init []byte
		want string
	}{
		"H.264":                 {box("moov", trak("vide", "avc1"), sound), H264},
		"H.264, in-band sets":   {box("moov", trak("vide", "avc3")), H264},
		"HEVC behind the audio": {box("moov", sound, trak("vide", "hvc1")), HEVC},
		"HEVC, in-band sets":    {slices.Concat(box("ftyp"), box("moov", trak("vide", "hev1"))), HEVC},
		"AV1":                   {box("moov", trak("vide", "av01")), "av01"},
		"encrypted":             {box("moov", trak("vide", "encv")), ""},
		"audio only":            {box("moov", sound), ""},
		"no sample description": {box("moov", box("trak", box("mdia", box("hdlr", make([]byte, 8), []byte("vide"))))), ""},
		"cut short":             {box("moov", trak("vide", "avc1"))[:60], ""},
		"not an init segment":   {[]byte("MP4DATA:/live/init.mp4"), ""},
		"nothing":               {nil, ""},
	} {
		if got := OfInit(tc.init); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestOfStreams(t *testing.T) {
	for name, tc := range map[string]struct {
		types []byte
		want  string
	}{
		"H.264":                 {[]byte{0x1b, 0x0f}, H264},
		"HEVC behind the audio": {[]byte{0x0f, 0x24}, HEVC},
		"another":               {[]byte{0x02, 0x0f}, "ts-02"},
		"audio only":            {[]byte{0x0f}, ""},
		"nothing":               {nil, ""},
	} {
		var streams []mpegts.Stream
		for _, typ := range tc.types {
			streams = append(streams, mpegts.Stream{Type: typ})
		}
		if got := OfStreams(streams); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if got := OfTS([]byte("not a transport stream")); got != "" {
		t.Errorf("junk: %q, want none", got)
	}
}
