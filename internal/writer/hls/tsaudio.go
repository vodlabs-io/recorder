package hls

// An MPEG-TS segment carries AAC as ADTS frames, and every frame's header
// names the audio configuration it was encoded with. A Part joined from
// segments that disagree (a broadcaster switching from a stereo encoder to a
// mono one, say) cannot be stream-copied into one MP4, which declares a single
// configuration for the whole track, so the Part reports its configuration and
// the session keeps differing Parts in separate groups.

import (
	"fmt"
	"hash/fnv"
)

const (
	tsPacketSize  = 188
	tsSyncByte    = 0x47
	streamTypeAAC = 0x0f // ISO/IEC 13818-7 audio with ADTS transport syntax
	// maxADTSGather bounds how many payload bytes are gathered from the first
	// audio PES while looking for an ADTS header.
	maxADTSGather = 64
)

// tsAudioConfig returns the AAC configuration of the first ADTS frame in an
// MPEG-TS segment: object type, sampling frequency index and channel
// configuration from the header, and the first syntax element of the frame,
// which tells a mono frame (a single channel element) from a stereo one (a
// channel pair element) whatever the header claims. ok is false when the
// segment holds no AAC audio this can read, so callers can treat the
// configuration as unknown.
func tsAudioConfig(body []byte) (cfg [4]byte, ok bool) {
	pmtPID, audioPID := -1, -1
	var pes []byte
	collecting := false
	for off := 0; off+tsPacketSize <= len(body); off += tsPacketSize {
		pkt := body[off : off+tsPacketSize]
		if pkt[0] != tsSyncByte {
			return cfg, false
		}
		start := pkt[1]&0x40 != 0
		pid := int(pkt[1]&0x1f)<<8 | int(pkt[2])
		payload, okp := tsPayload(pkt)
		if !okp {
			continue
		}
		switch {
		case pid == 0 && start && pmtPID < 0:
			pmtPID = patPMTPID(payload)
		case pid == pmtPID && start && audioPID < 0:
			audioPID = pmtAACPID(payload)
		case pid == audioPID && audioPID >= 0:
			if start {
				if collecting {
					return cfg, false // a whole PES went by without a readable header
				}
				payload = pesPayload(payload)
				if payload == nil {
					continue
				}
				collecting = true
			}
			if !collecting {
				continue
			}
			pes = append(pes, payload...)
			if len(pes) >= maxADTSGather {
				return adtsConfig(pes)
			}
		}
	}
	if collecting {
		return adtsConfig(pes)
	}
	return cfg, false
}

// tsPayload returns a packet's payload, skipping any adaptation field.
func tsPayload(pkt []byte) ([]byte, bool) {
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

// patPMTPID returns the PMT PID of the first program in a PAT section, or -1.
func patPMTPID(p []byte) int {
	if len(p) < 1 {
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

// pmtAACPID returns the PID of the first ADTS AAC stream in a PMT section, or -1.
func pmtAACPID(p []byte) int {
	if len(p) < 1 {
		return -1
	}
	p = p[1+int(p[0]):]
	if len(p) < 12 || p[0] != 0x02 {
		return -1
	}
	secLen := int(p[1]&0x0f)<<8 | int(p[2])
	end := min(3+secLen-4, len(p))
	progInfoLen := int(p[10]&0x0f)<<8 | int(p[11])
	for i := 12 + progInfoLen; i+5 <= end; {
		streamType := p[i]
		pid := int(p[i+1]&0x1f)<<8 | int(p[i+2])
		esInfoLen := int(p[i+3]&0x0f)<<8 | int(p[i+4])
		if streamType == streamTypeAAC {
			return pid
		}
		i += 5 + esInfoLen
	}
	return -1
}

// pesPayload strips the PES header from the first packet of a PES.
func pesPayload(p []byte) []byte {
	if len(p) < 9 || p[0] != 0 || p[1] != 0 || p[2] != 1 {
		return nil
	}
	i := 9 + int(p[8])
	if i > len(p) {
		return nil
	}
	return p[i:]
}

// adtsConfig reads the configuration of the first ADTS frame in b.
func adtsConfig(b []byte) (cfg [4]byte, ok bool) {
	for i := 0; i+8 <= len(b); i++ {
		if b[i] != 0xff || b[i+1]&0xf6 != 0xf0 {
			continue
		}
		protectionAbsent := b[i+1] & 0x01
		profile := b[i+2] >> 6
		freqIndex := (b[i+2] >> 2) & 0x0f
		channels := (b[i+2]&0x01)<<2 | b[i+3]>>6
		hdr := 7
		if protectionAbsent == 0 {
			hdr = 9
		}
		if i+hdr >= len(b) || freqIndex > 12 {
			continue
		}
		element := b[i+hdr] >> 5
		return [4]byte{profile, freqIndex, channels, element}, true
	}
	return cfg, false
}

// audioConfigKey turns an AAC configuration into the opaque key the session
// groups Parts by.
func audioConfigKey(cfg [4]byte) string {
	h := fnv.New64a()
	h.Write([]byte("hls-aac"))
	h.Write(cfg[:])
	return fmt.Sprintf("%016x", h.Sum64())
}
