package sharing

import (
	"bytes"
	"context"
	"testing"
	"time"
)

// An upload trickles while one of a higher priority is under way, and goes
// at full speed again when it ends.
func TestPrioGateTricklesOutrankedUploads(t *testing.T) {
	var g prioGate
	ctx := context.Background()
	old := g.start(rank(1, 0))
	defer old()
	r := g.reader(ctx, rank(1, 0), bytes.NewReader(make([]byte, 1<<20)))
	buf := make([]byte, 64<<10)
	start := time.Now()
	if n, _ := r.Read(buf); n != len(buf) || time.Since(start) > trickleEvery/2 {
		t.Fatalf("alone: %d bytes in %v", n, time.Since(start))
	}
	seek := g.start(rank(5, 9))
	start = time.Now()
	if n, _ := r.Read(buf); n != trickleChunk || time.Since(start) < trickleEvery {
		t.Fatalf("outranked: %d bytes in %v", n, time.Since(start))
	}
	if n, _ := g.reader(ctx, rank(5, 9), bytes.NewReader(make([]byte, len(buf)))).Read(buf); n != len(buf) {
		t.Fatalf("the higher priority read %d", n)
	}
	// The same priority: the earlier piece first.
	if !rank(5, 3).above(rank(5, 9)) || rank(5, 9).above(rank(5, 3)) || !rank(6, 9).above(rank(5, 3)) {
		t.Fatal("rank order")
	}
	seek()
	seek() // ending twice is harmless
	start = time.Now()
	if n, _ := r.Read(buf); n != len(buf) || time.Since(start) > trickleEvery/2 {
		t.Fatalf("after the seek's upload: %d bytes in %v", n, time.Since(start))
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	g.start(rank(9, 0))
	if _, err := g.reader(cctx, rank(1, 0), bytes.NewReader(buf)).Read(buf); err == nil {
		t.Fatal("a cancelled trickle read went on")
	}
}
