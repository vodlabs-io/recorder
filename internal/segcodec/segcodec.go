// Package segcodec reads which video codec an HLS segment carries, from its
// headers alone. A stream copy cannot put two codecs in one video track, so
// recordings are grouped and joined by it.
package segcodec

import (
	"encoding/binary"
	"fmt"

	"github.com/vodlabs-io/recorder/internal/mpegts"
)

// The codecs told apart by name. Any other is named by its MPEG-TS stream type
// or its MP4 sample entry.
const (
	H264 = "h264"
	HEVC = "hevc"
)

// OfTS returns the codec of the first video track an MPEG-TS segment's program
// table lists. It is "" when the table lists none or cannot be read.
func OfTS(segment []byte) string {
	streams, _ := mpegts.Streams(segment)
	return OfStreams(streams)
}

// OfStreams is OfTS for a program table already read.
func OfStreams(streams []mpegts.Stream) string {
	for _, s := range streams {
		if !mpegts.IsVideo(s.Type) {
			continue
		}
		switch s.Type {
		case 0x1b:
			return H264
		case 0x24:
			return HEVC
		}
		return fmt.Sprintf("ts-%02x", s.Type)
	}
	return ""
}

// OfInit returns the codec of the first video track a fragmented-MP4 init
// segment declares. It is "" when it declares none, when it cannot be read, or
// when the track is encrypted and does not say.
func OfInit(init []byte) string {
	for _, trak := range children(child(init, "moov"), "trak") {
		mdia := child(trak, "mdia")
		// The handler type follows version+flags and a reserved word.
		if hdlr := child(mdia, "hdlr"); len(hdlr) < 12 || string(hdlr[8:12]) != "vide" {
			continue
		}
		// The first sample entry follows version+flags and the entry count.
		stsd := child(child(child(mdia, "minf"), "stbl"), "stsd")
		if len(stsd) < 16 {
			return ""
		}
		switch entry := string(stsd[12:16]); entry {
		case "avc1", "avc3", "dva1", "dvav":
			return H264
		case "hvc1", "hev1", "dvh1", "dvhe":
			return HEVC
		case "encv":
			return ""
		default:
			return entry
		}
	}
	return ""
}

// child returns the payload of the first box of type typ directly inside b.
func child(b []byte, typ string) []byte {
	if found := children(b, typ); len(found) > 0 {
		return found[0]
	}
	return nil
}

// children returns the payloads of the boxes of type typ directly inside b.
func children(b []byte, typ string) [][]byte {
	var out [][]byte
	for len(b) >= 8 {
		size, head := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		switch size {
		case 0:
			size = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return out
			}
			size, head = binary.BigEndian.Uint64(b[8:]), 16
		}
		if size < head || size > uint64(len(b)) {
			return out
		}
		if string(b[4:8]) == typ {
			out = append(out, b[head:size])
		}
		b = b[size:]
	}
	return out
}
