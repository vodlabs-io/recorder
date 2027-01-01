package vlapi

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nats-io/nats.go/micro"
	"github.com/vodlabs-io/recorder/internal/appproxy"
)

// ProxyState is the recorder's own proxy setting, as proxy.get answers it. It
// never carries the password, which can be written but not read back.
type ProxyState struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username,omitempty"`
	HasPassword bool   `json:"has_password"`
	// LoginError says why a saved login can't be read.
	LoginError string `json:"login_error,omitempty"`
	// Available is false where the setting can't be used, as in a container,
	// which takes HTTPS_PROXY instead.
	Available bool            `json:"available"`
	Status    appproxy.Status `json:"status"`
}

// ProxySetRequest is proxy.set's body, and proxy.test's when it tests settings
// not saved yet.
type ProxySetRequest struct {
	Enabled  bool   `json:"enabled"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	// Password replaces the saved one; null keeps it. An empty username
	// removes the saved login.
	Password *string `json:"password"`
}

// ProxyTestRequest is proxy.test's body: the saved settings when Settings is
// null, else the form's.
type ProxyTestRequest struct {
	Settings *ProxySetRequest `json:"settings"`
}

// ProxyController is implemented by the daemon. Every proxy.* subject is
// local-only: none is reachable from outside this machine.
type ProxyController interface {
	Proxy() ProxyState
	SetProxy(ProxySetRequest) (ProxyState, error)
	TestProxy(context.Context, *ProxySetRequest) (appproxy.Result, error)
	ForgetProxyLogin() (ProxyState, error)
}

// SetProxyController installs the daemon's proxy setting. Called once during
// daemon startup.
func (s *Service) SetProxyController(c ProxyController) {
	s.proxyCtl = c
}

// proxyTestTimeout bounds proxy.test; the test's own steps finish within it.
const proxyTestTimeout = 20 * time.Second

func (s *Service) handleGetProxy(req micro.Request) {
	if s.proxyCtl == nil {
		respond(req, fail(errUnavailable, "the proxy setting is unavailable"))
		return
	}
	respond(req, OK(s.proxyCtl.Proxy()))
}

func (s *Service) handleSetProxy(req micro.Request) {
	if s.proxyCtl == nil {
		respond(req, fail(errUnavailable, "the proxy setting is unavailable"))
		return
	}
	var body ProxySetRequest
	if err := json.Unmarshal(req.Data(), &body); err != nil {
		respond(req, fail(errInvalidArg, "invalid JSON"))
		return
	}
	state, err := s.proxyCtl.SetProxy(body)
	if err != nil {
		respond(req, proxyFailure(err))
		return
	}
	respond(req, OK(state))
}

func (s *Service) handleTestProxy(req micro.Request) {
	if s.proxyCtl == nil {
		respond(req, fail(errUnavailable, "the proxy setting is unavailable"))
		return
	}
	var body ProxyTestRequest
	if len(req.Data()) > 0 {
		if err := json.Unmarshal(req.Data(), &body); err != nil {
			respond(req, fail(errInvalidArg, "invalid JSON"))
			return
		}
	}
	// A reply handler of its own: a test waits on the network for seconds,
	// which must not hold up the other requests.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), proxyTestTimeout)
		defer cancel()
		res, err := s.proxyCtl.TestProxy(ctx, body.Settings)
		if err != nil {
			respond(req, proxyFailure(err))
			return
		}
		respond(req, OK(res))
	}()
}

func (s *Service) handleForgetProxyLogin(req micro.Request) {
	if s.proxyCtl == nil {
		respond(req, fail(errUnavailable, "the proxy setting is unavailable"))
		return
	}
	state, err := s.proxyCtl.ForgetProxyLogin()
	if err != nil {
		respond(req, proxyFailure(err))
		return
	}
	respond(req, OK(state))
}

// proxyFailure answers a rejected setting with the field to correct, if one
// is to blame.
func proxyFailure(err error) Response[Err] {
	var fe *appproxy.FieldError
	if errors.As(err, &fe) {
		r := fail(errInvalidArg, fe.Message)
		r.Error.Field = fe.Field
		return r
	}
	return fail(errInternal, err.Error())
}
