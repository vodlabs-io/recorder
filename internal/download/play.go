package download

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Play while downloading: a running Download's file can be read while it
// arrives. A read waits for the pieces it covers, and the first one missing
// becomes where the Download fetches next, so a player gets the play
// position first, then the rest in order from there. Once the Download is
// done, reads go to the imported file, so playback carries on.

// ErrNotPlaying: the Download isn't running, so nothing it lacks will come.
var ErrNotPlaying = errors.New("download: not downloading now")

// Playback reads one file of a Download, while it runs or once it is done.
type Playback struct {
	s    *Service
	id   int64
	j    *job  // nil once done
	f    *file // nil once done
	name string
	size int64

	mu    sync.Mutex
	final *os.File // the imported file, once open
}

// Play opens file ord of Download id: while it downloads, or once it is done.
func (s *Service) Play(id int64, ord int) (*Playback, error) {
	s.mu.Lock()
	j := s.live[id]
	s.mu.Unlock()
	if j != nil {
		for _, f := range j.files {
			if f.Ord == ord {
				return &Playback{s: s, id: id, j: j, f: f, name: f.Name, size: f.Size}, nil
			}
		}
		return nil, ErrNotFound
	}
	p := &Playback{s: s, id: id}
	if err := s.db.QueryRow(`SELECT name, size FROM download_files WHERE download_id = ? AND ord = ?`, id, ord).
		Scan(&p.name, &p.size); err != nil {
		return nil, ErrNotFound
	}
	if _, err := p.open(); err != nil {
		return nil, err
	}
	return p, nil
}

// Name is the file's name, as it is saved.
func (p *Playback) Name() string { return p.name }

// Size is the whole file's size.
func (p *Playback) Size() int64 { return p.size }

// Close lets go of the imported file, if it was opened.
func (p *Playback) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.final != nil {
		err := p.final.Close()
		p.final = nil
		return err
	}
	return nil
}

// open opens the imported file: ErrNotPlaying unless the Download is done.
func (p *Playback) open() (*os.File, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.final != nil {
		return p.final, nil
	}
	d, err := p.s.Get(context.Background(), p.id)
	if err != nil || d.Status != StatusDone || d.Dir == "" {
		return nil, ErrNotPlaying
	}
	fh, err := os.Open(filepath.Join(d.Dir, p.name))
	if err != nil {
		return nil, ErrNotPlaying
	}
	p.final = fh
	return fh, nil
}

// ReadAt reads len(b) bytes at off, waiting until the pieces they're in have
// arrived, or until ctx ends or the Download stops.
func (p *Playback) ReadAt(ctx context.Context, b []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("download: negative offset")
	}
	if off >= p.size {
		return 0, io.EOF
	}
	end := min(off+int64(len(b)), p.size)
	n, err := p.readArriving(ctx, b[:end-off], off)
	if errors.Is(err, ErrNotPlaying) {
		// The run ended: done, the file is in the VOD Archive now.
		var fh *os.File
		if fh, err = p.openDone(ctx); err == nil {
			n, err = fh.ReadAt(b[:end-off], off)
		}
	}
	if err == nil && end < off+int64(len(b)) {
		err = io.EOF
	}
	return n, err
}

// readArriving reads from the file being downloaded, once its pieces are in.
func (p *Playback) readArriving(ctx context.Context, b []byte, off int64) (int, error) {
	f := p.f
	if f == nil {
		return 0, ErrNotPlaying
	}
	end := off + int64(len(b))
	for i := off / f.PieceSize; i <= (end-1)/f.PieceSize; i++ {
		if err := p.wait(ctx, i); err != nil {
			return 0, err
		}
	}
	select {
	case <-p.j.ended:
		return 0, ErrNotPlaying // its staging file may be gone
	default:
	}
	n, err := f.fh.ReadAt(b, off)
	if err != nil && n < len(b) {
		select {
		case <-p.j.ended:
			return 0, ErrNotPlaying
		default:
		}
	}
	return n, err
}

// openDone waits a moment for a Download whose run just ended to be marked
// done, then opens its imported file.
func (p *Playback) openDone(ctx context.Context) (*os.File, error) {
	for tries := 0; ; tries++ {
		fh, err := p.open()
		if err == nil || tries >= 20 {
			return fh, err
		}
		t := time.NewTimer(100 * time.Millisecond)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		}
	}
}

// wait returns once piece i is written, asking the Download for it first.
func (p *Playback) wait(ctx context.Context, i int64) error {
	f := p.f
	for asked := false; ; asked = true {
		f.mu.Lock()
		has := int(i/8) < len(f.have) && f.have[i/8]&(1<<(i%8)) != 0
		if has {
			f.mu.Unlock()
			return nil
		}
		if f.landed == nil {
			f.landed = make(chan struct{})
		}
		landed := f.landed
		f.mu.Unlock()
		// Once per read: a place the fetch loop isn't asking for already is
		// a jump, and it stops waiting on its request and asks from here.
		if !asked {
			prev := f.from.Swap(i)
			jumped := i < prev || i >= prev+maxGrantPieces
			if p.j.playing.Swap(int32(f.Ord+1)) != int32(f.Ord+1) {
				jumped = true
			}
			if jumped {
				// Back to where the download is, as after reading a file's
				// end, isn't a seek.
				p.j.move(i != f.firstMissing())
			}
		}
		select {
		case <-landed:
		case <-p.j.ended:
			return ErrNotPlaying
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// move tells the fetch loop a player jumped, and whether that was a seek.
func (j *job) move(seek bool) {
	j.moveMu.Lock()
	defer j.moveMu.Unlock()
	j.jumped = j.jumped || seek
	if j.moved != nil {
		close(j.moved)
		j.moved = nil
	}
}

// takeJump says whether a player seeked since the last call.
func (j *job) takeJump() bool {
	j.moveMu.Lock()
	defer j.moveMu.Unlock()
	jumped := j.jumped
	j.jumped = false
	return jumped
}

// untilMoved is ctx, also ended when a player jumps.
func (j *job) untilMoved(ctx context.Context) (context.Context, context.CancelFunc) {
	j.moveMu.Lock()
	if j.moved == nil {
		j.moved = make(chan struct{})
	}
	moved := j.moved
	j.moveMu.Unlock()
	c, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-moved:
			cancel()
		case <-c.Done():
		}
	}()
	return c, cancel
}

// goLive makes a running Download's files playable.
func (s *Service) goLive(j *job) {
	j.ended = make(chan struct{})
	s.mu.Lock()
	s.live[j.ID] = j
	s.mu.Unlock()
}

// endLive ends playback of a Download whose run stopped.
func (s *Service) endLive(id int64) {
	s.mu.Lock()
	j := s.live[id]
	delete(s.live, id)
	s.mu.Unlock()
	if j != nil {
		close(j.ended)
	}
}
