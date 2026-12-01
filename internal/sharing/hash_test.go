package sharing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fileHash(seed string) string {
	h := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(h[:])
}

// The backend pins the same vector in its own tests: the two sides must
// agree on every id.
func TestContentIDMatchesTheBackend(t *testing.T) {
	a := FileRef{RoleVideo, 100, fileHash("a")}
	b := FileRef{RoleVideo, 50, fileHash("b")}
	id1, err := ContentID([]FileRef{a, b})
	if err != nil {
		t.Fatal(err)
	}
	id2, _ := ContentID([]FileRef{b, a})
	if id1 != id2 {
		t.Fatalf("order changed the id: %s %s", id1, id2)
	}
	if want := "ec751868169e9f3be6236c3721044ff056ee442fcd1c5c2f6116ad0df7367547"; id1 != want {
		t.Fatalf("id = %s, want %s", id1, want)
	}
	for _, bad := range [][]FileRef{
		nil,
		{{"preview", 1, fileHash("a")}},
		{{RoleVideo, 0, fileHash("a")}},
		{{RoleVideo, 1, "NOTHEX"}},
	} {
		if _, err := ContentID(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("ContentID(%v) = %v, want ErrInvalid", bad, err)
		}
	}
}

func TestDigestIsOrderFree(t *testing.T) {
	if Digest([]string{"b", "a"}) != Digest([]string{"a", "b"}) {
		t.Fatal("order changed the digest")
	}
	// sha256("a\nb")
	if got, want := Digest([]string{"b", "a"}), fileHash("a\nb"); got != want {
		t.Fatalf("digest = %s, want %s", got, want)
	}
}

func TestPieceSizeFollowsFileSize(t *testing.T) {
	if PieceSize(1) != PieceSizeSmall || PieceSize(LargePieceThreshold) != PieceSizeSmall ||
		PieceSize(LargePieceThreshold+1) != PieceSizeLarge {
		t.Fatal("piece sizes")
	}
	if PieceCount(PieceSizeSmall, PieceSizeSmall) != 1 || PieceCount(PieceSizeSmall+1, PieceSizeSmall) != 2 {
		t.Fatal("piece counts")
	}
}

// naiveBTRoot builds BEP 52's tree the way the BEP describes it: a leaf per
// 16 KiB block, zero leaves to the next power of two, hashed pairwise up.
func naiveBTRoot(data []byte) string {
	var leaves [][32]byte
	for off := 0; off < len(data); off += btBlockSize {
		end := min(off+btBlockSize, len(data))
		leaves = append(leaves, sha256.Sum256(data[off:end]))
	}
	n := 1
	for n < len(leaves) {
		n *= 2
	}
	for len(leaves) < n {
		leaves = append(leaves, [32]byte{})
	}
	for len(leaves) > 1 {
		var next [][32]byte
		for i := 0; i < len(leaves); i += 2 {
			next = append(next, sha256.Sum256(append(leaves[i][:], leaves[i+1][:]...)))
		}
		leaves = next
	}
	return hex.EncodeToString(leaves[0][:])
}

func TestHashMatchesANaiveTree(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const piece = 4 * btBlockSize // small pieces, so a test file spans many
	for _, size := range []int{
		1, btBlockSize - 1, btBlockSize, btBlockSize + 1,
		3 * btBlockSize, piece - 1, piece, piece + 1,
		2 * piece, 5*piece + 7, 9*piece - btBlockSize, 16 * piece, 17*piece + 1,
	} {
		data := make([]byte, size)
		rng.Read(data)
		got, err := hashReader(context.Background(), bytes.NewReader(data), int64(size), piece, nil)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if want := naiveBTRoot(data); got.BTRoot != want {
			t.Errorf("size %d: BT root %s, want %s", size, got.BTRoot, want)
		}
		if sum := sha256.Sum256(data); got.SHA256 != hex.EncodeToString(sum[:]) {
			t.Errorf("size %d: file hash", size)
		}
		if int64(len(got.Pieces)) != PieceCount(int64(size), piece)*32 {
			t.Fatalf("size %d: %d bytes of piece hashes", size, len(got.Pieces))
		}
		for i := int64(0); i < PieceCount(int64(size), piece); i++ {
			end := min((i+1)*piece, int64(size))
			sum := sha256.Sum256(data[i*piece : end])
			if !bytes.Equal(got.Pieces[i*32:(i+1)*32], sum[:]) {
				t.Errorf("size %d: piece %d hash", size, i)
			}
		}
	}
}

func TestHashFileUsesTheRealPieceSize(t *testing.T) {
	data := make([]byte, PieceSizeSmall+btBlockSize+3)
	rand.New(rand.NewSource(2)).Read(data)
	path := filepath.Join(t.TempDir(), "vod.mp4")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := HashFile(context.Background(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.PieceSize != PieceSizeSmall || len(got.Pieces) != 64 || got.Size != int64(len(data)) {
		t.Fatalf("got %+v", got)
	}
	if got.BTRoot != naiveBTRoot(data) {
		t.Fatal("BT root")
	}
}

func TestHashStopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	data := make([]byte, 3*btBlockSize)
	if _, err := hashReader(ctx, bytes.NewReader(data), int64(len(data)), btBlockSize, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestHashRefusesAShortFile(t *testing.T) {
	data := make([]byte, 10)
	if _, err := hashReader(context.Background(), bytes.NewReader(data), 20, btBlockSize, nil); !errors.Is(err, errChanged) {
		t.Fatalf("err = %v", err)
	}
}

func TestRatePacerKeepsTheRate(t *testing.T) {
	now := time.Unix(1000, 0)
	var slept time.Duration
	p := &RatePacer{BytesPerSecond: 100,
		now:   func() time.Time { return now },
		sleep: func(_ context.Context, d time.Duration) error { slept += d; now = now.Add(d); return nil },
	}
	for range 5 {
		if err := p.Wait(context.Background(), 50); err != nil {
			t.Fatal(err)
		}
	}
	if slept != 2500*time.Millisecond {
		t.Fatalf("slept %s, want 2.5s", slept)
	}
}
