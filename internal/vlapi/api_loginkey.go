package vlapi

import (
	"encoding/json"
	"errors"

	"github.com/nats-io/nats.go/micro"
	"github.com/vodlabs-io/recorder/internal/platformauth"
)

// LoginKeyState is where the key that encrypts the platform logins is kept. It
// holds no secret.
type LoginKeyState struct {
	platformauth.KeyPlace
	// Pending says why the logins stored now couldn't move to the key a
	// platformlogin.set_key request chose. The choice stands all the same.
	Pending string `json:"pending,omitempty"`
}

// LoginKeyController is implemented by the daemon.
type LoginKeyController interface {
	// SetLoginKeyFile turns keeping the key in a file on or off. The choice was
	// still made when the error is platformauth.ErrLocked or ErrUnreadable.
	SetLoginKeyFile(on bool) error
}

// SetLoginKeyController installs the daemon's login key setting. Called once
// during daemon startup.
func (s *Service) SetLoginKeyController(c LoginKeyController) {
	s.loginKeyCtl = c
}

func (s *Service) handleGetLoginKey(req micro.Request) {
	if s.cookies == nil {
		respond(req, fail(errInternal, "cookie store unavailable"))
		return
	}
	respond(req, OK(LoginKeyState{KeyPlace: s.cookies.KeyPlace()}))
}

func (s *Service) handleSetLoginKey(req micro.Request) {
	if s.cookies == nil || s.loginKeyCtl == nil {
		respond(req, fail(errUnavailable, "the login key can't be changed right now"))
		return
	}
	var body struct {
		File *bool `json:"file"`
	}
	if err := json.Unmarshal(req.Data(), &body); err != nil || body.File == nil {
		respond(req, fail(errInvalidArg, `expected {"file": true|false}`))
		return
	}
	err := s.loginKeyCtl.SetLoginKeyFile(*body.File)
	st := LoginKeyState{KeyPlace: s.cookies.KeyPlace()}
	switch {
	case errors.Is(err, platformauth.ErrLocked), errors.Is(err, platformauth.ErrUnreadable):
		st.Pending = err.Error()
	case err != nil:
		respond(req, fail(errInternal, err.Error()))
		return
	}
	respond(req, OK(st))
}
