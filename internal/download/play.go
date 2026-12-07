package download

import (
	"context"
	"errors"
	"io"
)

// Play while downloading: a running Download's file can be read while it
// arrives. A read waits for the pieces it covers, and the first one missing
// becomes where the Download fetches next, so a player gets the play
// position first, then the rest in order from there.

// ErrNotPlaying: the Download isn't running, so nothing it lacks will come.
var ErrNotPlaying = errors.New("download: not downloading now")

// Playback reads one file of a running Download.
type Playback struct {
	j *job
	f *file
}

// Play opens file ord of Download id for reading while it downloads.
func (s *Service) Play(id int64, ord int) (*Playback, error) {
	s.mu.Lock()
	j := s.live[id]
	s.mu.Unlock()
	if j == nil {
		return nil, ErrNotPlaying
	}
	for _, f := range j.files {
		if f.Ord == ord {
			return &Playback{j: j, f: f}, nil
		}
	}
	return nil, ErrNotFound
}

// Name is the file's name, as it is saved.
func (p *Playback) Name() string { return p.f.Name }

// Size is the whole file's size.
func (p *Playback) Size() int64 { return p.f.Size }

// ReadAt reads len(b) bytes at off, waiting until the pieces they're in have
// arrived, or until ctx ends or the Download stops.
func (p *Playback) ReadAt(ctx context.Context, b []byte, off int64) (int, error) {
	f := p.f
	if off < 0 {
		return 0, errors.New("download: negative offset")
	}
	if off >= f.Size {
		return 0, io.EOF
	}
	end := min(off+int64(len(b)), f.Size)
	for i := off / f.PieceSize; i <= (end-1)/f.PieceSize; i++ {
		if err := p.wait(ctx, i); err != nil {
			return 0, err
		}
	}
	n, err := f.fh.ReadAt(b[:end-off], off)
	if err == nil && end < off+int64(len(b)) {
		err = io.EOF
	}
	return n, err
}

// wait returns once piece i is written, asking the Download for it first.
func (p *Playback) wait(ctx context.Context, i int64) error {
	f := p.f
	for {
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
		f.from.Store(i)
		p.j.playing.Store(int32(f.Ord + 1))
		select {
		case <-landed:
		case <-p.j.ended:
			return ErrNotPlaying
		case <-ctx.Done():
			return ctx.Err()
		}
	}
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
