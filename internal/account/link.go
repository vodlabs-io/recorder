// Package account links this Recorder to a VodLabs account ("Sign in" in the
// app), which Sharing needs: a Shared VOD is held by a Recorder on behalf of
// an account.
//
// The Recorder's NKey identity is the credential. Start asks the cloud for a
// short-lived code and returns the page where the user confirms it; a poller
// watches the link status until they do, and the state lands in the local KV
// (daemon.cloud_account), where the apps watch it. A link never expires; it
// ends when the user signs out here or unlinks the Recorder on their account
// page.
//
// Only the link comes back here, not the remote control the dashboard once
// had over a linked Recorder: nothing in this package answers requests from
// the cloud. This package is recorder-only and uses internal/cloud just to
// sign its requests.
package account

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/vodlabs-io/recorder/internal/cloud"
)

const (
	linkCodeEndpoint    = "/api/v1/link/code"
	linkStatusEndpoint  = "/api/v1/link/status"
	linkSignoutEndpoint = "/api/v1/link/signout"

	// KVKey holds the link state as State JSON, on the apps' "daemon.>"
	// watch.
	KVKey = "daemon.cloud_account"

	// pollInterval paces the status poll while the user confirms in their
	// browser; the cloud allows two a second.
	pollInterval = 2 * time.Second
)

// Signer is what the link needs of the cloud client.
type Signer interface {
	DoSigned(ctx context.Context, method, endpoint, contentType string, body []byte, out any) error
}

// KV is where the link state is published for the apps.
type KV interface {
	PutString(ctx context.Context, key, value string) (uint64, error)
}

// State is whether this Recorder is linked, and to which account.
type State struct {
	Linked bool   `json:"linked"`
	Email  string `json:"email,omitempty"`
}

// Started is what an app needs to run the sign-in: the page to open and the
// code it shows, for checking.
type Started struct {
	URL       string `json:"url"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expires_in"`
}

// ErrAlreadyLinked: Start on a Recorder that is linked.
var ErrAlreadyLinked = errors.New("this recorder is already signed in")

// Link is this Recorder's account link.
type Link struct {
	signer    Signer
	kv        KV
	path      string // the last known state, so an unlinked Recorder asks nothing at startup
	logger    *slog.Logger
	pollEvery time.Duration

	mu       sync.Mutex
	state    State
	known    bool // state was read from the cloud at least once
	stopPoll context.CancelFunc
	watchers []func(State)
}

// New returns the link as it was last known, from the file at path (unlinked
// when there is none). path may be empty, to keep nothing.
func New(signer Signer, kv KV, path string, logger *slog.Logger) *Link {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	l := &Link{signer: signer, kv: kv, path: path, logger: logger, pollEvery: pollInterval}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			if err := json.Unmarshal(b, &l.state); err != nil {
				logger.Warn("Ignoring an unreadable account link file", "path", path, "error", err)
				l.state = State{}
			}
		}
	}
	return l
}

// OnChange calls fn, from its own goroutine, whenever the link state changes.
func (l *Link) OnChange(fn func(State)) {
	l.mu.Lock()
	l.watchers = append(l.watchers, fn)
	l.mu.Unlock()
}

// Linked reports the last known state, without asking the cloud.
func (l *Link) Linked() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state.Linked
}

// Init publishes the link state for the apps at startup. A Recorder that was
// linked asks the cloud whether it still is, since the user may have unlinked
// it on their account page; one that never was asks nothing. Offline, the last
// known state stands and the next Status call retries.
func (l *Link) Init(ctx context.Context) {
	l.mu.Lock()
	linked := l.state.Linked
	if !linked {
		l.known = true // nothing to ask: linking always starts here
	}
	l.mu.Unlock()
	if !linked {
		l.publish(ctx, State{})
		return
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := l.fetch(fetchCtx)
	if err != nil {
		l.logger.Debug("Could not read the account link at startup", "error", err)
		l.publish(ctx, l.current())
		return
	}
	l.apply(ctx, st)
}

// Start asks the cloud for a sign-in code and starts watching for the user's
// confirmation. Calling it again (the user closed the tab, say) replaces the
// code and the watch.
func (l *Link) Start(ctx context.Context) (Started, error) {
	if st, err := l.fetch(ctx); err == nil {
		l.apply(ctx, st)
		if st.Linked {
			return Started{}, ErrAlreadyLinked
		}
	}
	hostname, _ := os.Hostname()
	body, _ := json.Marshal(map[string]string{"hostname": hostname})
	var out Started
	if err := l.signer.DoSigned(ctx, http.MethodPost, linkCodeEndpoint, "application/json", body, &out); err != nil {
		var apiErr *cloud.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "already_linked" {
			return Started{}, ErrAlreadyLinked
		}
		return Started{}, err
	}
	if out.URL == "" || out.ExpiresIn <= 0 {
		return Started{}, errors.New("the cloud answered without a sign-in page")
	}
	l.logger.Info("Sign-in code issued", "expires_in", out.ExpiresIn)

	l.mu.Lock()
	if l.stopPoll != nil {
		l.stopPoll()
	}
	pollCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(out.ExpiresIn)*time.Second)
	l.stopPoll = cancel
	l.mu.Unlock()
	go l.poll(pollCtx)
	return out, nil
}

// poll watches the link status until the Recorder shows up linked or the
// code runs out.
func (l *Link) poll(ctx context.Context) {
	t := time.NewTicker(l.pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			st, err := l.fetch(ctx)
			if err != nil {
				l.logger.Debug("Sign-in status check failed", "error", err)
				continue
			}
			if st.Linked {
				l.logger.Info("Signed in to a VodLabs account")
				l.apply(ctx, st)
				return
			}
		}
	}
}

// Status returns the link state; with refresh it asks the cloud first.
func (l *Link) Status(ctx context.Context, refresh bool) (State, error) {
	if refresh {
		st, err := l.fetch(ctx)
		if err != nil {
			return State{}, err
		}
		l.apply(ctx, st)
		return st, nil
	}
	return l.current(), nil
}

// Signout unlinks this Recorder from its account. The backend withdraws
// everything it shares.
func (l *Link) Signout(ctx context.Context) error {
	if err := l.signer.DoSigned(ctx, http.MethodPost, linkSignoutEndpoint, "", nil, nil); err != nil {
		return err
	}
	l.mu.Lock()
	if l.stopPoll != nil {
		l.stopPoll()
		l.stopPoll = nil
	}
	l.mu.Unlock()
	l.logger.Info("Signed out of the VodLabs account")
	l.apply(ctx, State{})
	return nil
}

func (l *Link) fetch(ctx context.Context) (State, error) {
	var st State
	err := l.signer.DoSigned(ctx, http.MethodGet, linkStatusEndpoint, "", nil, &st)
	if !st.Linked {
		st.Email = ""
	}
	return st, err
}

func (l *Link) current() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// apply records st, publishes it and tells the watchers when it changed.
func (l *Link) apply(ctx context.Context, st State) {
	l.mu.Lock()
	changed := !l.known || l.state != st
	l.state, l.known = st, true
	watchers := append([]func(State){}, l.watchers...)
	l.mu.Unlock()
	if !changed {
		return
	}
	l.remember(st)
	l.publish(ctx, st)
	for _, fn := range watchers {
		go fn(st)
	}
}

func (l *Link) publish(ctx context.Context, st State) {
	if l.kv == nil {
		return
	}
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	if _, err := l.kv.PutString(ctx, KVKey, string(b)); err != nil {
		l.logger.Warn("Could not publish the account link state", "error", err)
	}
}

// remember keeps st beside the Recorder's other settings.
func (l *Link) remember(st State) {
	if l.path == "" {
		return
	}
	if !st.Linked {
		if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			l.logger.Warn("Could not forget the account link", "error", err)
		}
		return
	}
	b, err := json.Marshal(st)
	if err == nil {
		tmp := l.path + ".tmp"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, l.path)
		}
	}
	if err != nil {
		l.logger.Warn("Could not keep the account link", "error", err)
	}
}
