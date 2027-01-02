package vlapi

import (
	"context"
	"errors"
	"time"

	"github.com/nats-io/nats.go/micro"
	"github.com/vodlabs-io/recorder/internal/account"
	"github.com/vodlabs-io/recorder/internal/sharing"
)

// AccountController is the Recorder's link to a VodLabs account
// (cloud.link.*). Installed by the daemon after startup; nil answers
// unavailable.
type AccountController interface {
	Start(ctx context.Context) (account.Started, error)
	Status(ctx context.Context, refresh bool) (account.State, error)
	Signout(ctx context.Context) error
}

// SharingController is Sharing (share.*). LOCAL-ONLY, like retention.*:
// nothing outside this machine may switch it on or change what it shares.
type SharingController interface {
	Status(vods bool) (sharing.Status, []sharing.VODShare)
	SetEnabled(on bool) error
	SetHashRate(bytesPerSecond int64) error
	SetUploadRate(bytesPerSecond int64) error
	Exclude(es ...sharing.Exclusion) error
	Include(es ...sharing.Exclusion) error
	Poke()
}

// SetAccountController installs the account link. Called once at startup.
func (s *Service) SetAccountController(c AccountController) { s.accountCtl = c }

// SetSharingController installs Sharing. Called once at startup.
func (s *Service) SetSharingController(c SharingController) { s.sharingCtl = c }

func (s *Service) addSharingEndpoints(ms micro.Service, cloudGroup micro.Group) {
	link := cloudGroup.AddGroup("link")
	link.AddEndpoint("start", micro.HandlerFunc(s.handleCloudLinkStart))
	link.AddEndpoint("status", micro.HandlerFunc(s.handleCloudLinkStatus))
	link.AddEndpoint("signout", micro.HandlerFunc(s.handleCloudLinkSignout))
	share := ms.AddGroup("share")
	share.AddEndpoint("status", micro.HandlerFunc(s.handleShareStatus))
	share.AddEndpoint("set", micro.HandlerFunc(s.handleShareSet))
	share.AddEndpoint("exclude", micro.HandlerFunc(s.handleShareExclude))
	share.AddEndpoint("include", micro.HandlerFunc(s.handleShareInclude))
}

func (s *Service) accountCtlOr(req micro.Request) (AccountController, bool) {
	if s.accountCtl == nil {
		respond(req, fail(errUnavailable, "sign-in is not available yet"))
		return nil, false
	}
	return s.accountCtl, true
}

// handleCloudLinkStart asks the cloud for a sign-in code and returns the page
// where the user confirms it. The daemon watches for the confirmation; apps
// watch the daemon.cloud_account KV key, or poll cloud.link.status.
func (s *Service) handleCloudLinkStart(req micro.Request) {
	ctl, ok := s.accountCtlOr(req)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	started, err := ctl.Start(ctx)
	switch {
	case errors.Is(err, account.ErrAlreadyLinked):
		respond(req, fail(ErrConflict, err.Error()))
	case err != nil:
		respond(req, fail(errUnavailable, err.Error()))
	default:
		respond(req, OK(started))
	}
}

// handleCloudLinkStatus reports the link. {"refresh":true} asks the cloud
// rather than answering from what the daemon last saw.
func (s *Service) handleCloudLinkStatus(req micro.Request) {
	ctl, ok := s.accountCtlOr(req)
	if !ok {
		return
	}
	var body struct {
		Refresh bool `json:"refresh"`
	}
	if !decode(req, &body) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st, err := ctl.Status(ctx, body.Refresh)
	if err != nil {
		respond(req, fail(errUnavailable, err.Error()))
		return
	}
	respond(req, OK(st))
}

// handleCloudLinkSignout unlinks this Recorder from its account; the backend
// withdraws everything it shares.
func (s *Service) handleCloudLinkSignout(req micro.Request) {
	ctl, ok := s.accountCtlOr(req)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := ctl.Signout(ctx); err != nil {
		respond(req, fail(errUnavailable, err.Error()))
		return
	}
	if s.sharingCtl != nil {
		s.sharingCtl.Poke()
	}
	respond(req, OK("signed out"))
}

func (s *Service) sharingCtlOr(req micro.Request) (SharingController, bool) {
	if s.sharingCtl == nil {
		respond(req, fail(errUnavailable, "sharing is not available yet"))
		return nil, false
	}
	return s.sharingCtl, true
}

// ShareStatusRequest is share.status. With VODs, the answer carries a page of
// the VODs the last pass looked at, from Offset.
type ShareStatusRequest struct {
	VODs   bool `json:"vods"`
	Offset int  `json:"offset,omitempty"`
}

// ShareStatus answers share.status: Sharing at a glance and, when asked for,
// a page of the VODs the last pass looked at. VODsTotal is how many there are
// over all pages.
type ShareStatus struct {
	sharing.Status
	VODs      []sharing.VODShare `json:"vods,omitempty"`
	VODsTotal int                `json:"vods_total,omitempty"`
}

// shareVODsPage is how many VODs one share.status answer carries, so that it
// fits a NATS message (1 MiB) whatever the size of the archive.
const shareVODsPage = 500

func shareVODs(vods []sharing.VODShare, offset int) []sharing.VODShare {
	from := min(max(offset, 0), len(vods))
	return vods[from:min(from+shareVODsPage, len(vods))]
}

func (s *Service) handleShareStatus(req micro.Request) {
	ctl, ok := s.sharingCtlOr(req)
	if !ok {
		return
	}
	var body ShareStatusRequest
	if !decode(req, &body) {
		return
	}
	st, vods := ctl.Status(body.VODs)
	respond(req, OK(ShareStatus{Status: st, VODs: shareVODs(vods, body.Offset), VODsTotal: len(vods)}))
}

// ShareSetRequest is share.set: the switch, how fast files are hashed, and
// how fast pieces go up to the share cache. Fields left out stay as they are.
type ShareSetRequest struct {
	Enabled    *bool  `json:"enabled,omitempty"`
	HashRate   *int64 `json:"hash_rate,omitempty"`
	UploadRate *int64 `json:"upload_rate,omitempty"`
}

func (s *Service) handleShareSet(req micro.Request) {
	ctl, ok := s.sharingCtlOr(req)
	if !ok {
		return
	}
	var body ShareSetRequest
	if !decode(req, &body) {
		return
	}
	if body.HashRate != nil {
		if err := ctl.SetHashRate(*body.HashRate); err != nil {
			respond(req, fail(errInvalidArg, err.Error()))
			return
		}
	}
	if body.UploadRate != nil {
		if err := ctl.SetUploadRate(*body.UploadRate); err != nil {
			respond(req, fail(errInvalidArg, err.Error()))
			return
		}
	}
	if body.Enabled != nil {
		if err := ctl.SetEnabled(*body.Enabled); err != nil {
			respond(req, fail(errInternal, err.Error()))
			return
		}
	}
	st, _ := ctl.Status(false)
	respond(req, OK(ShareStatus{Status: st}))
}

// ShareRulesRequest is share.exclude and share.include: one exclusion, or
// several changed together in Exclusions.
type ShareRulesRequest struct {
	sharing.Exclusion
	Exclusions []sharing.Exclusion `json:"exclusions,omitempty"`
}

func (r ShareRulesRequest) rules() []sharing.Exclusion {
	if len(r.Exclusions) > 0 {
		return r.Exclusions
	}
	return []sharing.Exclusion{r.Exclusion}
}

func (s *Service) handleShareExclude(req micro.Request) {
	s.changeExclusion(req, true)
}

func (s *Service) handleShareInclude(req micro.Request) {
	s.changeExclusion(req, false)
}

func (s *Service) changeExclusion(req micro.Request, add bool) {
	ctl, ok := s.sharingCtlOr(req)
	if !ok {
		return
	}
	var body ShareRulesRequest
	if !decode(req, &body) {
		return
	}
	change := ctl.Include
	if add {
		change = ctl.Exclude
	}
	if err := change(body.rules()...); err != nil {
		respond(req, fail(errInvalidArg, err.Error()))
		return
	}
	st, _ := ctl.Status(false)
	respond(req, OK(ShareStatus{Status: st}))
}
