package vlapi

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nats-io/nats.go/micro"
	"github.com/vodlabs-io/recorder/internal/retention"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// RetentionController is implemented by the daemon to serve automatic
// cleanup, favorites and protection. Local-only, like encode.*: never bridged
// to the Dashboard.
type RetentionController interface {
	RetentionStatus(ctx context.Context) (retention.Status, error)
	RetentionPreview(ctx context.Context, cfg *vlconfig.RetentionConfig) (retention.Preview, error)
	// RetentionApply saves a policy. A non-nil preview means the policy
	// deletes VODs now and planID did not confirm them; nothing was saved.
	RetentionApply(ctx context.Context, cfg vlconfig.RetentionConfig, planID string) (*retention.Preview, error)
	RetentionRun(ctx context.Context, planID string, resume bool) error
	RetentionForecast(ctx context.Context, days int) ([]retention.Forecast, error)
	RetentionHistory(ctx context.Context, q retention.HistoryQuery) (retention.HistoryPage, error)
	RetentionRules(ctx context.Context) ([]RuleInfo, error)
	RetentionProtect(ctx context.Context, rule retention.Rule, on bool) error
	MarkVODs(ctx context.Context, dirs []string, favorite, protected *bool) ([]MarkResult, error)
}

// RuleInfo is a protection rule with what it covers in the VOD Archive.
type RuleInfo struct {
	retention.Rule
	VODs  int   `json:"vods"`
	Bytes int64 `json:"bytes"`
}

// MarkResult is one folder's outcome in vods.mark.
type MarkResult struct {
	Dir   string `json:"dir"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// SetRetentionController installs the cleanup controller. Called once during
// daemon startup; until then retention.* answers unavailable.
func (s *Service) SetRetentionController(c RetentionController) {
	s.retentionCtl = c
}

type retentionPreviewRequest struct {
	// Policy is the draft to preview; nil previews the current one.
	Policy *vlconfig.RetentionConfig `json:"policy,omitempty"`
}

type retentionApplyRequest struct {
	Policy vlconfig.RetentionConfig `json:"policy"`
	PlanID string                   `json:"plan_id,omitempty"`
}

type retentionApplyResponse struct {
	Applied bool `json:"applied"`
	// Preview is what the policy would delete now, returned instead of saving
	// it when the request didn't confirm that.
	Preview *retention.Preview `json:"preview,omitempty"`
	Status  *retention.Status  `json:"status,omitempty"`
}

type retentionRunRequest struct {
	PlanID string `json:"plan_id,omitempty"`
	Resume bool   `json:"resume,omitempty"`
}

type retentionForecastRequest struct {
	Days int `json:"days,omitempty"`
}

type retentionProtectRequest struct {
	Scope     string `json:"scope"`
	Platform  string `json:"platform"`
	Username  string `json:"username,omitempty"`
	Protected bool   `json:"protected"`
}

type vodsMarkRequest struct {
	Dirs      []string `json:"dirs"`
	Favorite  *bool    `json:"favorite,omitempty"`
	Protected *bool    `json:"protected,omitempty"`
}

type vodsMarkResponse struct {
	Results []MarkResult `json:"results"`
}

// vodsMarkMax bounds one vods.mark call.
const vodsMarkMax = 1000

const retentionTimeout = 60 * time.Second

func (s *Service) retention(req micro.Request) (RetentionController, bool) {
	if s.retentionCtl == nil {
		respond(req, fail(errUnavailable, "cleanup is not available yet"))
		return nil, false
	}
	return s.retentionCtl, true
}

func decode[T any](req micro.Request, v *T) bool {
	if len(req.Data()) == 0 {
		return true
	}
	if err := json.Unmarshal(req.Data(), v); err != nil {
		respond(req, fail(errInvalidArg, "invalid JSON"))
		return false
	}
	return true
}

func respondRetentionError(req micro.Request, err error, prefix string) {
	switch {
	case errors.Is(err, retention.ErrNeedsConfirmation):
		respond(req, fail(ErrConflict, err.Error()))
	case errors.Is(err, ErrNotFound):
		respond(req, fail(ErrNotFound, prefix+": "+err.Error()))
	default:
		respond(req, fail(errInvalidArg, prefix+": "+err.Error()))
	}
}

func (s *Service) handleRetentionStatus(req micro.Request) {
	c, ok := s.retention(req)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), retentionTimeout)
	defer cancel()
	st, err := c.RetentionStatus(ctx)
	if err != nil {
		respond(req, fail(errUnavailable, err.Error()))
		return
	}
	respond(req, OK(st))
}

func (s *Service) handleRetentionPreview(req micro.Request) {
	c, ok := s.retention(req)
	if !ok {
		return
	}
	var r retentionPreviewRequest
	if !decode(req, &r) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), retentionTimeout)
	defer cancel()
	pv, err := c.RetentionPreview(ctx, r.Policy)
	if err != nil {
		respondRetentionError(req, err, "preview failed")
		return
	}
	respond(req, OK(pv))
}

func (s *Service) handleRetentionApply(req micro.Request) {
	c, ok := s.retention(req)
	if !ok {
		return
	}
	var r retentionApplyRequest
	if !decode(req, &r) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), retentionTimeout)
	defer cancel()
	pv, err := c.RetentionApply(ctx, r.Policy, r.PlanID)
	switch {
	case errors.Is(err, retention.ErrNeedsConfirmation) && pv != nil:
		respond(req, OK(retentionApplyResponse{Preview: pv}))
		return
	case err != nil:
		respondRetentionError(req, err, "cleanup settings not saved")
		return
	}
	st, err := c.RetentionStatus(ctx)
	resp := retentionApplyResponse{Applied: true}
	if err == nil {
		resp.Status = &st
	}
	respond(req, OK(resp))
}

func (s *Service) handleRetentionRun(req micro.Request) {
	c, ok := s.retention(req)
	if !ok {
		return
	}
	var r retentionRunRequest
	if !decode(req, &r) {
		return
	}
	if err := c.RetentionRun(context.Background(), r.PlanID, r.Resume); err != nil {
		respondRetentionError(req, err, "cleanup not started")
		return
	}
	respond(req, OK("started"))
}

func (s *Service) handleRetentionForecast(req micro.Request) {
	c, ok := s.retention(req)
	if !ok {
		return
	}
	var r retentionForecastRequest
	if !decode(req, &r) {
		return
	}
	if r.Days <= 0 || r.Days > 7 {
		r.Days = 7
	}
	fc, err := c.RetentionForecast(context.Background(), r.Days)
	if err != nil {
		respond(req, fail(errUnavailable, err.Error()))
		return
	}
	respond(req, OK(fc))
}

func (s *Service) handleRetentionHistory(req micro.Request) {
	c, ok := s.retention(req)
	if !ok {
		return
	}
	var q retention.HistoryQuery
	if !decode(req, &q) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), retentionTimeout)
	defer cancel()
	page, err := c.RetentionHistory(ctx, q)
	if err != nil {
		respond(req, fail(errInternal, err.Error()))
		return
	}
	respond(req, OK(page))
}

func (s *Service) handleRetentionRules(req micro.Request) {
	c, ok := s.retention(req)
	if !ok {
		return
	}
	rules, err := c.RetentionRules(context.Background())
	if err != nil {
		respond(req, fail(errInternal, err.Error()))
		return
	}
	respond(req, OK(rules))
}

func (s *Service) handleRetentionProtect(req micro.Request) {
	c, ok := s.retention(req)
	if !ok {
		return
	}
	var r retentionProtectRequest
	if !decode(req, &r) {
		return
	}
	rule := retention.Rule{Scope: r.Scope, Platform: r.Platform, Username: r.Username}
	if err := c.RetentionProtect(context.Background(), rule, r.Protected); err != nil {
		respondRetentionError(req, err, "protection not changed")
		return
	}
	rules, err := c.RetentionRules(context.Background())
	if err != nil {
		respond(req, fail(errInternal, err.Error()))
		return
	}
	respond(req, OK(rules))
}

func (s *Service) handleMarkVODs(req micro.Request) {
	c, ok := s.retention(req)
	if !ok {
		return
	}
	var r vodsMarkRequest
	if !decode(req, &r) {
		return
	}
	if len(r.Dirs) == 0 || (r.Favorite == nil && r.Protected == nil) {
		respond(req, fail(errInvalidArg, "dirs and favorite or protected are required"))
		return
	}
	if len(r.Dirs) > vodsMarkMax {
		respond(req, fail(errInvalidArg, "too many VODs in one request"))
		return
	}
	res, err := c.MarkVODs(context.Background(), r.Dirs, r.Favorite, r.Protected)
	if err != nil {
		respond(req, fail(errInternal, err.Error()))
		return
	}
	respond(req, OK(vodsMarkResponse{Results: res}))
}
