package mpegts

import "testing"

// packet builds one transport packet holding a PSI section, padded with an
// adaptation field of stuffing.
func packet(pid int, section []byte) []byte {
	pkt := []byte{SyncByte, 0x40 | byte(pid>>8)&0x1f, byte(pid), 0x30}
	stuff := PacketSize - 4 - len(section)
	pkt = append(pkt, byte(stuff-1), 0x00)
	for i := 2; i < stuff; i++ {
		pkt = append(pkt, 0xff)
	}
	return append(pkt, section...)
}

// section wraps a PSI table body, with a pointer field and a zero CRC.
func section(tableID byte, body []byte) []byte {
	secLen := len(body) + 5 + 4
	sec := []byte{0x00, tableID, 0xb0 | byte(secLen>>8), byte(secLen), 0x00, 0x01, 0xc1, 0x00, 0x00}
	return append(append(sec, body...), 0, 0, 0, 0)
}

// segment builds a PAT pointing at PMT 0x1000 and a PMT listing types, on PIDs
// from 0x100.
func segment(types ...byte) []byte {
	seg := packet(0, section(0x00, []byte{0x00, 0x01, 0xf0, 0x00}))
	pmt := []byte{0xe1, 0x00, 0xf0, 0x00}
	for i, ty := range types {
		pmt = append(pmt, ty, 0xe1, byte(i), 0xf0, 0x00)
	}
	return append(seg, packet(0x1000, section(0x02, pmt))...)
}

func TestStreams(t *testing.T) {
	cases := []struct {
		name      string
		seg       []byte
		ok, video bool
		count     int
	}{
		{"H.264 and AAC", segment(0x1b, 0x0f), true, true, 2},
		{"HEVC", segment(0x24, 0x0f), true, true, 2},
		{"AAC alone", segment(0x0f), true, false, 1},
		{"MP3 and ID3", segment(0x03, 0x15), true, false, 2},
		{"no PMT", packet(0, section(0x00, []byte{0x00, 0x01, 0xf0, 0x00})), false, false, 0},
		{"not a transport stream", []byte("#EXTM3U" + string(make([]byte, PacketSize))), false, false, 0},
		{"empty", nil, false, false, 0},
		{"pointer past the payload", badPointer(), false, false, 0},
	}
	for _, tc := range cases {
		streams, ok := Streams(tc.seg)
		if ok != tc.ok || len(streams) != tc.count || HasVideo(streams) != tc.video {
			t.Errorf("%s: Streams = %v, %v (video %v), want ok %v, %d streams, video %v",
				tc.name, streams, ok, HasVideo(streams), tc.ok, tc.count, tc.video)
		}
	}
	streams, _ := Streams(segment(0x1b, 0x0f))
	if streams[0] != (Stream{Type: 0x1b, PID: 0x100}) || streams[1] != (Stream{Type: 0x0f, PID: 0x101}) {
		t.Errorf("streams = %+v, want H.264 on 0x100 and AAC on 0x101", streams)
	}
}

// badPointer is a PAT whose pointer field points past its packet.
func badPointer() []byte {
	pkt := packet(0, section(0x00, []byte{0x00, 0x01, 0xf0, 0x00}))
	pkt[len(pkt)-len(section(0x00, []byte{0x00, 0x01, 0xf0, 0x00}))] = 0xff
	return pkt
}

func TestPSIPointerPastThePayload(t *testing.T) {
	if pid := PMTPID([]byte{0xff, 0x00}); pid != -1 {
		t.Errorf("PMTPID = %d, want -1", pid)
	}
	if _, ok := PMTStreams([]byte{0xff, 0x02}); ok {
		t.Error("PMTStreams read a section past the payload")
	}
}
