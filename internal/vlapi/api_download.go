package vlapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nats-io/nats.go/micro"
	"github.com/vodlabs-io/recorder/internal/download"
)

// DownloadController is the Download queue (download.*). LOCAL-ONLY, like
// encode.*: never bridge it, so nothing outside this machine can make it
// fetch VODs or fill its disks.
type DownloadController interface {
	Enqueue(ctx context.Context, link string) (download.Download, error)
	List(ctx context.Context) (download.Queue, error)
	Pause(ctx context.Context, id int64) error
	Resume(ctx context.Context, id int64) error
	SetPaused(ctx context.Context, paused bool) error
	SetRate(ctx context.Context, bytesPerSecond int64) error
	Cancel(ctx context.Context, id int64) error
	Retry(ctx context.Context, id int64) error
	Remove(ctx context.Context, id int64) error
	Reorder(ctx context.Context, id int64, direction string) error
}

// SetDownloadController installs the Download queue. Called once at startup.
func (s *Service) SetDownloadController(c DownloadController) { s.downloadCtl = c }

func (s *Service) addDownloadEndpoints(ms micro.Service) {
	g := ms.AddGroup("download")
	g.AddEndpoint("enqueue", micro.HandlerFunc(s.handleDownloadEnqueue))
	g.AddEndpoint("list", micro.HandlerFunc(s.handleDownloadList))
	g.AddEndpoint("pause", micro.HandlerFunc(s.handleDownloadPause))
	g.AddEndpoint("resume", micro.HandlerFunc(s.handleDownloadResume))
	g.AddEndpoint("cancel", micro.HandlerFunc(s.handleDownloadCancel))
	g.AddEndpoint("retry", micro.HandlerFunc(s.handleDownloadRetry))
	g.AddEndpoint("remove", micro.HandlerFunc(s.handleDownloadRemove))
	g.AddEndpoint("reorder", micro.HandlerFunc(s.handleDownloadReorder))
	g.AddEndpoint("set_rate", micro.HandlerFunc(s.handleDownloadSetRate))
}

func (s *Service) downloadCtlOr(req micro.Request) (DownloadController, bool) {
	if s.downloadCtl == nil {
		respond(req, fail(errUnavailable, "downloads are not available yet"))
		return nil, false
	}
	return s.downloadCtl, true
}

// handleDownloadEnqueue adds a Shared VOD by its link or id. The backend is
// asked about it first, so a link that can't be downloaded is refused here.
func (s *Service) handleDownloadEnqueue(req micro.Request) {
	ctl, ok := s.downloadCtlOr(req)
	if !ok {
		return
	}
	var body struct {
		Link string `json:"link"`
	}
	if !decode(req, &body) {
		return
	}
	if strings.TrimSpace(body.Link) == "" {
		respond(req, fail(errInvalidArg, "link is required"))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d, err := ctl.Enqueue(ctx, body.Link)
	if err != nil {
		respondDownloadError(req, err)
		return
	}
	respond(req, OK(d))
}

func (s *Service) handleDownloadList(req micro.Request) {
	ctl, ok := s.downloadCtlOr(req)
	if !ok {
		return
	}
	q, err := ctl.List(context.Background())
	if err != nil {
		respondDownloadError(req, err)
		return
	}
	respond(req, OK(q))
}

// downloadRequest names one Download; All, for pause and resume, means the
// whole queue.
type downloadRequest struct {
	ID        int64  `json:"id"`
	All       bool   `json:"all"`
	Direction string `json:"direction"`
}

func (s *Service) handleDownloadPause(req micro.Request) {
	s.handleDownloadPauseState(req, true)
}

func (s *Service) handleDownloadResume(req micro.Request) {
	s.handleDownloadPauseState(req, false)
}

func (s *Service) handleDownloadPauseState(req micro.Request, paused bool) {
	ctl, ok := s.downloadCtlOr(req)
	if !ok {
		return
	}
	var r downloadRequest
	if !decode(req, &r) {
		return
	}
	var err error
	switch {
	case r.All:
		err = ctl.SetPaused(context.Background(), paused)
	case r.ID <= 0:
		respond(req, fail(errInvalidArg, "id or all is required"))
		return
	case paused:
		err = ctl.Pause(context.Background(), r.ID)
	default:
		err = ctl.Resume(context.Background(), r.ID)
	}
	if err != nil {
		respondDownloadError(req, err)
		return
	}
	respond(req, OK("ok"))
}

func (s *Service) handleDownloadCancel(req micro.Request) {
	s.handleDownloadOp(req, func(c DownloadController, ctx context.Context, id int64) error { return c.Cancel(ctx, id) })
}

func (s *Service) handleDownloadRetry(req micro.Request) {
	s.handleDownloadOp(req, func(c DownloadController, ctx context.Context, id int64) error { return c.Retry(ctx, id) })
}

func (s *Service) handleDownloadRemove(req micro.Request) {
	s.handleDownloadOp(req, func(c DownloadController, ctx context.Context, id int64) error { return c.Remove(ctx, id) })
}

func (s *Service) handleDownloadOp(req micro.Request, op func(DownloadController, context.Context, int64) error) {
	ctl, ok := s.downloadCtlOr(req)
	if !ok {
		return
	}
	var r downloadRequest
	if !decode(req, &r) {
		return
	}
	if r.ID <= 0 {
		respond(req, fail(errInvalidArg, "id is required"))
		return
	}
	if err := op(ctl, context.Background(), r.ID); err != nil {
		respondDownloadError(req, err)
		return
	}
	respond(req, OK("ok"))
}

func (s *Service) handleDownloadReorder(req micro.Request) {
	ctl, ok := s.downloadCtlOr(req)
	if !ok {
		return
	}
	var r downloadRequest
	if !decode(req, &r) {
		return
	}
	if r.ID <= 0 || r.Direction == "" {
		respond(req, fail(errInvalidArg, "id and direction are required"))
		return
	}
	if err := ctl.Reorder(context.Background(), r.ID, r.Direction); err != nil {
		respondDownloadError(req, err)
		return
	}
	respond(req, OK("ok"))
}

// handleDownloadSetRate sets the download speed limit; 0 is none.
func (s *Service) handleDownloadSetRate(req micro.Request) {
	ctl, ok := s.downloadCtlOr(req)
	if !ok {
		return
	}
	var body struct {
		BytesPerSecond *int64 `json:"bytes_per_second"`
	}
	if !decode(req, &body) {
		return
	}
	if body.BytesPerSecond == nil || *body.BytesPerSecond < 0 {
		respond(req, fail(errInvalidArg, "bytes_per_second is required, 0 for no limit"))
		return
	}
	if err := ctl.SetRate(context.Background(), *body.BytesPerSecond); err != nil {
		respondDownloadError(req, err)
		return
	}
	respond(req, OK("ok"))
}

// respondDownloadError maps the queue's errors onto API codes. Its messages
// are written for people, so the sentinel's own words are dropped.
func respondDownloadError(req micro.Request, err error) {
	code := errInternal
	var sentinel error
	switch {
	case errors.Is(err, download.ErrNotFound):
		code, sentinel = ErrNotFound, download.ErrNotFound
	case errors.Is(err, download.ErrConflict):
		code, sentinel = ErrConflict, download.ErrConflict
	case errors.Is(err, download.ErrInvalid):
		code, sentinel = errInvalidArg, download.ErrInvalid
	case errors.Is(err, download.ErrRefused):
		code, sentinel = errUnavailable, download.ErrRefused
	case errors.Is(err, context.DeadlineExceeded):
		code = errUnavailable
	}
	msg := err.Error()
	if sentinel != nil {
		msg = strings.TrimPrefix(msg, sentinel.Error()+": ")
	}
	respond(req, fail(code, msg))
}
