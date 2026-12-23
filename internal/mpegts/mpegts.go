// Package mpegts reads the program tables of an MPEG transport stream: enough
// to tell which elementary streams a segment carries without demuxing it.
package mpegts

const (
	// PacketSize is the size of every transport stream packet.
	PacketSize = 188
	// SyncByte starts every transport stream packet.
	SyncByte = 0x47
)

// Stream is one elementary stream a program map table lists.
type Stream struct {
	Type byte
	PID  int
}

// Payload returns a packet's payload, skipping any adaptation field.
func Payload(pkt []byte) ([]byte, bool) {
	afc := (pkt[3] >> 4) & 0x3
	i := 4
	if afc&0x2 != 0 {
		i += 1 + int(pkt[4])
	}
	if afc&0x1 == 0 || i >= len(pkt) {
		return nil, false
	}
	return pkt[i:], true
}

// PMTPID returns the PMT PID of the first program in a PAT section, or -1.
func PMTPID(p []byte) int {
	if len(p) < 1 || 1+int(p[0]) > len(p) {
		return -1
	}
	p = p[1+int(p[0]):] // pointer field
	if len(p) < 8 || p[0] != 0x00 {
		return -1
	}
	secLen := int(p[1]&0x0f)<<8 | int(p[2])
	end := min(3+secLen-4, len(p)) // CRC excluded
	for i := 8; i+4 <= end; i += 4 {
		program := int(p[i])<<8 | int(p[i+1])
		if program != 0 { // 0 names the network PID
			return int(p[i+2]&0x1f)<<8 | int(p[i+3])
		}
	}
	return -1
}

// PMTStreams lists the elementary streams of a PMT section, in table order.
// ok is false when the section is not a PMT.
func PMTStreams(p []byte) (streams []Stream, ok bool) {
	if len(p) < 1 || 1+int(p[0]) > len(p) {
		return nil, false
	}
	p = p[1+int(p[0]):] // pointer field
	if len(p) < 12 || p[0] != 0x02 {
		return nil, false
	}
	secLen := int(p[1]&0x0f)<<8 | int(p[2])
	end := min(3+secLen-4, len(p))
	progInfoLen := int(p[10]&0x0f)<<8 | int(p[11])
	for i := 12 + progInfoLen; i+5 <= end; {
		streams = append(streams, Stream{
			Type: p[i],
			PID:  int(p[i+1]&0x1f)<<8 | int(p[i+2]),
		})
		i += 5 + (int(p[i+3]&0x0f)<<8 | int(p[i+4]))
	}
	return streams, true
}

// Streams returns the elementary streams the first program map table in a
// segment lists. ok is false when the segment is not a transport stream or
// holds no readable PMT.
func Streams(body []byte) (streams []Stream, ok bool) {
	pmtPID := -1
	for off := 0; off+PacketSize <= len(body); off += PacketSize {
		pkt := body[off : off+PacketSize]
		if pkt[0] != SyncByte {
			return nil, false
		}
		if pkt[1]&0x40 == 0 { // tables start a packet's payload
			continue
		}
		pid := int(pkt[1]&0x1f)<<8 | int(pkt[2])
		payload, okp := Payload(pkt)
		if !okp {
			continue
		}
		switch {
		case pid == 0 && pmtPID < 0:
			pmtPID = PMTPID(payload)
		case pid == pmtPID:
			return PMTStreams(payload)
		}
	}
	return nil, false
}

// Carrying returns the PIDs an elementary stream's packet starts on in a
// segment. A track a PMT lists can carry nothing at all.
func Carrying(body []byte) map[int]bool {
	pids := map[int]bool{}
	for off := 0; off+PacketSize <= len(body); off += PacketSize {
		pkt := body[off : off+PacketSize]
		if pkt[0] != SyncByte {
			break
		}
		if pkt[1]&0x40 == 0 {
			continue
		}
		if p, ok := Payload(pkt); ok && len(p) >= 3 && p[0] == 0 && p[1] == 0 && p[2] == 1 {
			pids[int(pkt[1]&0x1f)<<8|int(pkt[2])] = true
		}
	}
	return pids
}

// IsVideo reports whether a PMT stream type carries video.
func IsVideo(streamType byte) bool {
	switch streamType {
	case 0x01, // MPEG-1 video
		0x02, // MPEG-2 video
		0x10, // MPEG-4 Part 2 video
		0x1b, // H.264
		0x24, // HEVC
		0x33, // VVC
		0x42, // AVS
		0xea: // VC-1
		return true
	}
	return false
}

// IsAudio reports whether a stream type is audio.
func IsAudio(streamType byte) bool {
	switch streamType {
	case 0x03, // MPEG-1 audio
		0x04, // MPEG-2 audio
		0x0f, // AAC in ADTS
		0x11, // AAC in LATM
		0x81, // AC-3
		0x87: // E-AC-3
		return true
	}
	return false
}

// HasVideo reports whether any of the streams carries video.
func HasVideo(streams []Stream) bool {
	for _, s := range streams {
		if IsVideo(s.Type) {
			return true
		}
	}
	return false
}
