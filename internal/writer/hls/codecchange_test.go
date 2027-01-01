package hls

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/flvfix"
	"github.com/vodlabs-io/recorder/internal/writer/hlsingest"
)

// videoSegment is an MPEG-TS segment listing AAC and video of the given stream
// type, told apart from others by n.
func videoSegment(video, n byte) []byte {
	pmt := []byte{0xe1, 0x00, 0xf0, 0x00,
		video, 0xe1, 0x00, 0xf0, 0x00,
		streamTypeAAC, 0xe1, 0x01, 0xf0, 0x00}
	return slices.Concat(
		tsPacket(0, true, psiSection(0x00, []byte{0x00, 0x01, 0xf0, 0x00})),
		tsPacket(0x1000, true, psiSection(0x02, pmt)),
		tsPacket(0x101, true, append([]byte{0, 0, 1, 0xc0, 0, 0, 0x80, 0x80, 5, 0x21, 0, 1, 0, 1}, adtsFrame(2, 1)...)),
		tsPacket(0x100, true, []byte{0, 0, 1, 0xe0, 0, 0, 0, 0, 0, n}),
	)
}

// videoInit is an init segment declaring one video track of the given sample
// entry.
func videoInit(entry string) []byte {
	box := func(typ string, parts ...[]byte) []byte {
		body := slices.Concat(parts...)
		return slices.Concat(binary.BigEndian.AppendUint32(nil, uint32(8+len(body))), []byte(typ), body)
	}
	return box("moov", box("trak", box("mdia",
		box("hdlr", make([]byte, 8), []byte("vide"), make([]byte, 13)),
		box("minf", box("stbl", box("stsd", make([]byte, 8), box(entry, make([]byte, 78))))))))
}

// TestRecordStartsANewPartAtACodecChange records a Broadcast that goes over from
// H.264 to HEVC on one playlist, which goes on listing the old segments. Each
// segment lands in one Part, the two Parts key apart, and a key read back from
// disk is the one the writer reported.
func TestRecordStartsANewPartAtACodecChange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		playlist string
		files    map[string][]byte
	}{
		{"MPEG-TS",
			"#EXTINF:2.0,\na0.ts\n#EXTINF:2.0,\na1.ts\n#EXT-X-DISCONTINUITY\n#EXTINF:2.0,\nb0.ts\n#EXTINF:2.0,\nb1.ts\n",
			map[string][]byte{
				"a0.ts": videoSegment(0x1b, 0), "a1.ts": videoSegment(0x1b, 1),
				"b0.ts": videoSegment(0x24, 2), "b1.ts": videoSegment(0x24, 3),
			}},
		{"fragmented MP4",
			"#EXT-X-MAP:URI=\"a.mp4\"\n#EXTINF:2.0,\na0.m4s\n#EXTINF:2.0,\na1.m4s\n#EXT-X-DISCONTINUITY\n" +
				"#EXT-X-MAP:URI=\"b.mp4\"\n#EXTINF:2.0,\nb0.m4s\n#EXTINF:2.0,\nb1.m4s\n",
			map[string][]byte{
				"a.mp4": videoInit("avc1"), "a0.m4s": []byte("a0"), "a1.m4s": []byte("a1"),
				"b.mp4": videoInit("hvc1"), "b0.m4s": []byte("b0"), "b1.m4s": []byte("b1"),
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				name := strings.TrimPrefix(r.URL.Path, "/")
				if name == "live.m3u8" {
					fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:0\n"+tc.playlist+"#EXT-X-ENDLIST\n")
					return
				}
				w.Write(tc.files[name])
			}))
			defer srv.Close()

			tail := hlsingest.NewTail(nil)
			record := func() (dir, key string, err error) {
				dir = t.TempDir()
				err = Record(t.Context(), Config{
					URL: srv.URL + "/live.m3u8", OutDir: dir, FileName: "index.m3u8",
					PollInterval: 10 * time.Millisecond, Tail: tail,
					OnConfigKey: func(k string) { key = k },
				}, srv.Client(), slog.New(slog.DiscardHandler), make(chan int64, 100))
				return dir, key, err
			}
			first, firstKey, err := record()
			if !errors.Is(err, flvfix.ErrConfigChange) {
				t.Fatalf("first part: %v, want ErrConfigChange", err)
			}
			second, secondKey, err := record()
			if err != nil {
				t.Fatalf("second part: %v", err)
			}
			if firstKey == secondKey {
				t.Errorf("both parts key %q", firstKey)
			}

			for _, part := range []struct{ dir, key, prefix string }{{first, firstKey, "a"}, {second, secondKey, "b"}} {
				segs, _ := filepath.Glob(filepath.Join(part.dir, "0*"))
				var want [][]byte
				for i := range 2 {
					for _, ext := range []string{".ts", ".m4s"} {
						if body, ok := tc.files[fmt.Sprintf("%s%d%s", part.prefix, i, ext)]; ok {
							want = append(want, body)
						}
					}
				}
				if len(segs) != 2 || !bytes.Equal(mustReadFile(t, segs[0]), want[0]) || !bytes.Equal(mustReadFile(t, segs[1]), want[1]) {
					t.Errorf("part %s holds %v, want its two segments", part.prefix, segs)
				}
				inits, _ := filepath.Glob(filepath.Join(part.dir, "init_*"))
				if body, ok := tc.files[part.prefix+".mp4"]; ok && (len(inits) != 1 || !bytes.Equal(mustReadFile(t, inits[0]), body)) {
					t.Errorf("part %s holds inits %v, want its own alone", part.prefix, inits)
				}
				if key, ok := ConfigKeyOf(segs); !ok || key != part.key {
					t.Errorf("part %s: key read back = %q, %v; the writer reported %q", part.prefix, key, ok, part.key)
				}
			}
		})
	}
}

// TestRecordKeepsAPartWhoseNextCouldRepeatIt: with nothing to tell the next Part
// what this one holds, a codec change does not end it.
func TestRecordKeepsAPartWhoseNextCouldRepeatIt(t *testing.T) {
	s := &archiveSink{tracks: partTracks{video: "h264"}}
	if s.codecChanged(hlsingest.Segment{}, videoSegment(0x24, 0)) {
		t.Error("a Part without a Tail ended")
	}
	s.stop = func() {}
	if s.codecChanged(hlsingest.Segment{AudioURI: "https://cdn.example/audio.m4s"}, videoSegment(0x24, 0)) {
		t.Error("a Part joined from two renditions ended")
	}
	if !s.codecChanged(hlsingest.Segment{}, videoSegment(0x24, 0)) {
		t.Error("a Part went on past its codec")
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
