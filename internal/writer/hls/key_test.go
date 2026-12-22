package hls

import (
	"bufio"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/writer/hlsingest"
)

// TestPlaylistEndsTheEncryptionItDeclares pins that a segment with no Key is
// recorded as unencrypted after one that kept its own: an EXT-X-KEY applies
// until the next, so the playlist has to end it.
func TestPlaylistEndsTheEncryptionItDeclares(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := &archiveSink{
		outDir: dir, idxFile: f, idxWriter: bufio.NewWriter(f),
		logger: slog.New(slog.DiscardHandler), progressCh: make(chan int64, 16), targetDuration: 2,
	}
	key := &hlsingest.Key{Method: "SAMPLE-AES", URI: "https://origin.example/k"}
	for i, k := range []*hlsingest.Key{nil, key, key, nil, nil, key} {
		seg := hlsingest.Segment{URI: "https://origin.example/a.ts", Duration: 2, Sequence: uint64(i), Key: k}
		if err := s.Segment(seg, []byte("data")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Finish(nil); err != nil {
		t.Fatal(err)
	}

	body, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, "#EXT-X-KEY") || strings.HasSuffix(line, ".ts") {
			got = append(got, line)
		}
	}
	encrypted := `#EXT-X-KEY:METHOD=SAMPLE-AES,URI="https://origin.example/k"`
	want := []string{
		"000000.ts",
		encrypted, "000001.ts", "000002.ts",
		"#EXT-X-KEY:METHOD=NONE", "000003.ts", "000004.ts",
		encrypted, "000005.ts",
	}
	if !slices.Equal(got, want) {
		t.Errorf("recorded playlist:\n got %q\nwant %q", got, want)
	}
}
