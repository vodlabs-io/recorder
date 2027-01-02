package sharing

import (
	"context"
	"io"
	"sync"
	"time"
)

// Uploads go one at a time, the most recently asked-for piece first. The
// service gives each job a priority, higher for pieces asked for later (a
// viewer's seek), and sends such jobs even while older ones are going up.
// The upload ranked first, by priority and then by place in the file, gets
// the bandwidth and the others trickle, so the piece a viewer waits on
// arrives as soon as it can; they aren't stopped, so their connections stay
// open. The service cancels old jobs it no longer needs.

const (
	// trickleChunk bytes every trickleEvery: 8 KiB/s, enough to keep a
	// connection open while taking almost nothing from the piece that
	// outranks it.
	trickleChunk = 8 << 10
	trickleEvery = time.Second
)

// rankOf orders uploads: by priority, then the earlier piece first.
type rankOf struct {
	prio  uint64
	index int64
}

func rank(prio uint64, index int64) rankOf { return rankOf{prio, index} }

func (r rankOf) above(o rankOf) bool {
	return r.prio > o.prio || r.prio == o.prio && r.index < o.index
}

// prioGate knows the ranks of the uploads under way.
type prioGate struct {
	mu     sync.Mutex
	active map[rankOf]int
}

// start notes an upload of rank prio; done ends it.
func (g *prioGate) start(prio rankOf) (done func()) {
	g.mu.Lock()
	if g.active == nil {
		g.active = map[rankOf]int{}
	}
	g.active[prio]++
	g.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			if g.active[prio]--; g.active[prio] <= 0 {
				delete(g.active, prio)
			}
			g.mu.Unlock()
		})
	}
}

// outranked says whether an upload ranked higher is under way.
func (g *prioGate) outranked(prio rankOf) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for p := range g.active {
		if p.above(prio) {
			return true
		}
	}
	return false
}

// reader reads r for an upload of rank prio, trickling while outranked.
func (g *prioGate) reader(ctx context.Context, prio rankOf, r io.Reader) io.Reader {
	return &gatedReader{ctx: ctx, g: g, prio: prio, r: r}
}

type gatedReader struct {
	ctx  context.Context
	g    *prioGate
	prio rankOf
	r    io.Reader
}

func (gr *gatedReader) Read(p []byte) (int, error) {
	if gr.g.outranked(gr.prio) {
		t := time.NewTimer(trickleEvery)
		select {
		case <-t.C:
		case <-gr.ctx.Done():
			t.Stop()
			return 0, gr.ctx.Err()
		}
		if len(p) > trickleChunk {
			p = p[:trickleChunk]
		}
	}
	return gr.r.Read(p)
}
