package sharing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// FileHash is what one read of a file yields: its SHA-256 (part of the
// content id), its piece hashes (the manifest) and its BitTorrent v2 pieces
// root, so P2P between Recorders can follow without reading the file again.
type FileHash struct {
	Size      int64
	SHA256    string // lowercase hex
	PieceSize int64
	// Pieces is every piece's SHA-256, 32 bytes each, in order.
	Pieces []byte
	// BTRoot is the file's pieces root as BEP 52 defines it, lowercase hex.
	BTRoot string
}

// btBlockSize is BEP 52's leaf size: each leaf of a file's merkle tree is the
// SHA-256 of 16 KiB of the file, the last one shorter.
const btBlockSize = 16 << 10

// Pacer slows hashing down; nil reads as fast as the disk allows.
type Pacer interface {
	// Wait is called after each n bytes read, and returns ctx's error when it
	// ends.
	Wait(ctx context.Context, n int) error
}

// RatePacer keeps hashing to about BytesPerSecond on average, so a
// multi-terabyte archive on a NAS doesn't starve live recordings of disk.
type RatePacer struct {
	BytesPerSecond int64

	start time.Time
	done  int64
	sleep func(ctx context.Context, d time.Duration) error
	now   func() time.Time
}

// Wait sleeps until the bytes read so far fit the rate.
func (p *RatePacer) Wait(ctx context.Context, n int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p == nil || p.BytesPerSecond <= 0 {
		return nil
	}
	now := time.Now
	if p.now != nil {
		now = p.now
	}
	if p.start.IsZero() {
		p.start = now()
	}
	p.done += int64(n)
	due := p.start.Add(time.Duration(float64(p.done) / float64(p.BytesPerSecond) * float64(time.Second)))
	wait := due.Sub(now())
	if wait <= 0 {
		return nil
	}
	if p.sleep != nil {
		return p.sleep(ctx, wait)
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// HashFile reads path once and returns its hashes. The piece size follows the
// file's size, as the backend expects.
func HashFile(ctx context.Context, path string, pace Pacer) (FileHash, error) {
	f, err := os.Open(path)
	if err != nil {
		return FileHash{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return FileHash{}, err
	}
	size := info.Size()
	h, err := hashReader(ctx, f, size, PieceSize(size), pace)
	if err != nil {
		return FileHash{}, fmt.Errorf("hash %s: %w", info.Name(), err)
	}
	// A file that changed while it was read would give a hash of nothing that
	// exists. Recordings are finished before they are eligible, so this means
	// someone is editing or replacing it.
	if after, err := os.Stat(path); err != nil || after.Size() != size || !after.ModTime().Equal(info.ModTime()) {
		return FileHash{}, fmt.Errorf("hash %s: %w", info.Name(), errChanged)
	}
	return h, nil
}

var errChanged = errors.New("the file changed while it was read")

// hashReader reads size bytes from r in pieces of pieceSize, a power-of-two
// multiple of 16 KiB, computing the file hash, piece hashes and the BEP 52
// pieces root in one pass. Memory stays at one piece plus 32 bytes a piece.
func hashReader(ctx context.Context, r io.Reader, size, pieceSize int64, pace Pacer) (FileHash, error) {
	if size <= 0 {
		return FileHash{}, fmt.Errorf("%w: empty file", ErrInvalid)
	}
	if pieceSize < btBlockSize || pieceSize%btBlockSize != 0 || !isPow2(pieceSize/btBlockSize) {
		return FileHash{}, fmt.Errorf("%w: piece size %d", ErrInvalid, pieceSize)
	}
	pieceBlocks := int(pieceSize / btBlockSize)
	nPieces := PieceCount(size, pieceSize)
	totalBlocks := (size + btBlockSize - 1) / btBlockSize

	out := FileHash{Size: size, PieceSize: pieceSize, Pieces: make([]byte, 0, nPieces*sha256.Size)}
	file := sha256.New()
	buf := make([]byte, pieceSize)
	leaves := make([][32]byte, 0, pieceBlocks)
	pieceRoots := make([][32]byte, 0, nPieces)
	var read int64
	for read < size {
		n := pieceSize
		if size-read < n {
			n = size - read
		}
		chunk := buf[:n]
		if _, err := io.ReadFull(r, chunk); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
				return FileHash{}, errChanged
			}
			return FileHash{}, err
		}
		read += n
		file.Write(chunk)
		sum := sha256.Sum256(chunk)
		out.Pieces = append(out.Pieces, sum[:]...)

		leaves = leaves[:0]
		for off := int64(0); off < n; off += btBlockSize {
			end := off + btBlockSize
			if end > n {
				end = n
			}
			leaves = append(leaves, sha256.Sum256(chunk[off:end]))
		}
		if totalBlocks <= int64(pieceBlocks) {
			// A file of one piece or less: its tree is over its own blocks,
			// padded to a power of two, not to a whole piece.
			pieceRoots = append(pieceRoots, merkleRoot(leaves, nextPow2(len(leaves)), [32]byte{}))
		} else {
			pieceRoots = append(pieceRoots, merkleRoot(leaves, pieceBlocks, [32]byte{}))
		}
		if pace != nil {
			if err := pace.Wait(ctx, int(n)); err != nil {
				return FileHash{}, err
			}
		} else if err := ctx.Err(); err != nil {
			return FileHash{}, err
		}
	}
	if len(pieceRoots) == 1 {
		out.BTRoot = hex.EncodeToString(pieceRoots[0][:])
	} else {
		// Past the end of the file every leaf is zero, so a missing piece's
		// subtree is the root of pieceBlocks zero leaves.
		pad := merkleRoot(nil, pieceBlocks, [32]byte{})
		root := merkleRoot(pieceRoots, nextPow2(len(pieceRoots)), pad)
		out.BTRoot = hex.EncodeToString(root[:])
	}
	out.SHA256 = hex.EncodeToString(file.Sum(nil))
	return out, nil
}

// merkleRoot is the root of a binary SHA-256 tree over width leaves (a power
// of two): nodes, then pad for every leaf past them.
func merkleRoot(nodes [][32]byte, width int, pad [32]byte) [32]byte {
	if width < 1 {
		width = 1
	}
	layer := make([][32]byte, width)
	copy(layer, nodes)
	for i := len(nodes); i < width; i++ {
		layer[i] = pad
	}
	var pair [64]byte
	for len(layer) > 1 {
		next := layer[:len(layer)/2]
		for i := range next {
			copy(pair[:32], layer[2*i][:])
			copy(pair[32:], layer[2*i+1][:])
			next[i] = sha256.Sum256(pair[:])
		}
		layer = next
	}
	return layer[0]
}

func isPow2(n int64) bool { return n > 0 && n&(n-1) == 0 }

func nextPow2(n int) int {
	p := 1
	for p < n {
		p <<= 1
	}
	return p
}
