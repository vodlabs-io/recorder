package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// errNotCached: the cache doesn't have a piece a grant covered (or had a bad
// copy of it); the next grants call reports it so the backend fetches it
// again.
var errNotCached = errors.New("piece not in the download cache")

// errToken: the cache refused the grant's token; the next grants call gets a
// new one.
var errToken = errors.New("the download cache refused the grant")

type pieceJob struct {
	index int64
	token string
}

// fetchRuns fetches the granted pieces a few at a time. It returns how many
// it got, the ones the cache didn't have, and the last other error.
func (s *Service) fetchRuns(ctx context.Context, r *run, j *job, f *file, base string, runs []grantRun) (int, []int64, error) {
	var jobs []pieceJob
	for _, g := range runs {
		if g.First < 0 || g.Last >= f.count() || g.First > g.Last || g.Token == "" {
			continue
		}
		for i := g.First; i <= g.Last; i++ {
			if !f.has(i) {
				jobs = append(jobs, pieceJob{index: i, token: g.Token})
			}
		}
	}
	base = strings.TrimRight(base, "/")
	var (
		mu        sync.Mutex
		got       int
		notCached []int64
		lastErr   error
		next      int
		refused   bool
	)
	take := func() (pieceJob, bool) {
		mu.Lock()
		defer mu.Unlock()
		if next >= len(jobs) || refused || ctx.Err() != nil {
			return pieceJob{}, false
		}
		pj := jobs[next]
		next++
		return pj, true
	}
	var wg sync.WaitGroup
	for w := 0; w < min(fetchers, len(jobs)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				pj, ok := take()
				if !ok {
					return
				}
				err := s.fetchPiece(ctx, r, f, base, pj)
				if err != nil && ctx.Err() == nil && !errors.Is(err, errNotCached) && !errors.Is(err, errToken) {
					// One more try for a network hiccup.
					err = s.fetchPiece(ctx, r, f, base, pj)
				}
				mu.Lock()
				switch {
				case err == nil:
					got++
				case errors.Is(err, errNotCached):
					notCached = append(notCached, pj.index)
				case errors.Is(err, errToken):
					refused, lastErr = true, err
				case ctx.Err() == nil:
					lastErr = err
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if lastErr != nil {
		s.log.Debug("Some pieces couldn't be fetched", "download", j.ID, "error", lastErr)
	}
	return got, notCached, lastErr
}

// fetchPiece fetches one piece, checks it against the manifest and writes it
// where it goes in the file.
func (s *Service) fetchPiece(ctx context.Context, r *run, f *file, base string, pj pieceJob) error {
	url := base + "/v1/pieces/" + f.SHA256 + "/" + itoa(pj.index)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+pj.token)
	resp, err := s.transfer.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return errNotCached
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w (%s)", errToken, cacheError(resp.Body))
	default:
		return fmt.Errorf("the download cache answered %d (%s)", resp.StatusCode, cacheError(resp.Body))
	}
	n := f.pieceLen(pj.index)
	buf := make([]byte, n+1)
	read, err := io.ReadFull(s.limit.Reader(ctx, io.LimitReader(resp.Body, n+1)), buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	if int64(read) != n {
		return fmt.Errorf("the download cache sent %d bytes for a piece of %d", read, n)
	}
	buf = buf[:n]
	sum := sha256.Sum256(buf)
	if !bytes.Equal(sum[:], f.pieceHash(pj.index)) {
		// The cache's copy is bad; reporting it as missing has it fetched
		// again from a Sharer.
		s.log.Warn("A piece from the download cache failed its check", "file", f.SHA256, "piece", pj.index)
		return errNotCached
	}
	if _, err := f.fh.WriteAt(buf, pj.index*f.PieceSize); err != nil {
		return err
	}
	f.mark(pj.index, true)
	r.add(n)
	return nil
}

// cacheError is the cache's error code from a reply body.
func cacheError(body io.Reader) string {
	var e struct {
		Error string `json:"error"`
	}
	data, _ := io.ReadAll(io.LimitReader(body, 4<<10))
	if json.Unmarshal(data, &e) == nil && e.Error != "" {
		return e.Error
	}
	return "no reason given"
}
