package vlapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nats-io/nats.go/micro"

	"github.com/vodlabs-io/recorder/internal/follows"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// Importing the accounts a signed-in user follows: platformlogin.follows reads
// the list a page at a time, and streamer.add_many adds the ones they pick.
//
// PRIVACY: a follow list is answered to a local client and kept nowhere. It is
// never logged beyond a count, and platformlogin.* is never bridged.

// FollowsReader reads the accounts the user follows on a platform.
type FollowsReader interface {
	Read(ctx context.Context, platform, page string) (follows.Page, error)
}

// SetFollowsReader installs what platformlogin.follows reads with. Called once
// during daemon startup.
func (s *Service) SetFollowsReader(r FollowsReader) { s.followsReader = r }

// followsTimeout bounds reading one page, the wait for the platform's turn
// included.
const followsTimeout = 60 * time.Second

// FollowsRequest asks for one page of the accounts the user follows on
// Platform: the first when Page is empty, else the one a reply's Next named.
type FollowsRequest struct {
	Platform string `json:"platform"`
	Page     string `json:"page,omitempty"`
}

// FollowsResponse is one page of them, each username in the form streamers are
// tracked under. An account can come up on more than one page.
type FollowsResponse struct {
	Accounts []follows.Account `json:"accounts"`
	// Skipped counts the entries that name no account Recorder could track.
	Skipped int `json:"skipped,omitempty"`
	// Next asks for the page after this one. Absent on the last.
	Next string `json:"next,omitempty"`
}

func (s *Service) handlePlatformLoginFollows(req micro.Request) {
	if s.followsReader == nil {
		respond(req, fail(errUnavailable, "follow lists can't be read here"))
		return
	}
	var payload FollowsRequest
	if err := json.Unmarshal(req.Data(), &payload); err != nil {
		respond(req, fail(errInvalidArg, "invalid JSON"))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), followsTimeout)
	defer cancel()
	page, err := s.followsReader.Read(ctx, payload.Platform, payload.Page)
	log := s.logger.With("func", "handlePlatformLoginFollows", "platform", payload.Platform)
	if err != nil {
		log.Info("Couldn't read the follow list", "error", err)
		respond(req, s.failFollows(payload.Platform, err))
		return
	}
	res := FollowsResponse{Accounts: make([]follows.Account, 0, len(page.Accounts)), Skipped: page.Skipped, Next: page.Next}
	for _, a := range page.Accounts {
		a.Username = strings.ToLower(a.Username)
		if checkNewKey(streamer.StreamerKey{Platform: payload.Platform, Username: a.Username}) != "" {
			res.Skipped++
			continue
		}
		res.Accounts = append(res.Accounts, a)
	}
	log.Info("Read a page of the follow list", "accounts", len(res.Accounts), "last", res.Next == "")
	respond(req, OK(res))
}

// failFollows words a follow list that couldn't be read for the person asking.
func (s *Service) failFollows(platform string, err error) Response[Err] {
	name := vlconfig.DisplayNameFor(platform)
	switch {
	case errors.Is(err, follows.ErrNotSignedIn):
		// A login that is stored but can't be opened reads as none at all.
		if s.cookies != nil {
			if _, lerr := s.cookies.TryList(); lerr != nil {
				return failLogins("failed to read logins", lerr)
			}
		}
		return fail(ErrSignInNeeded, fmt.Sprintf("Sign in to %s first.", name))
	case errors.Is(err, follows.ErrLoginRefused):
		return fail(ErrSignInNeeded, fmt.Sprintf("%s didn't accept your saved login. Sign in again.", name))
	case errors.Is(err, follows.ErrNeedsDesktop):
		return fail(ErrDesktopNeeded, fmt.Sprintf(
			"%s shows this list only in a browser, so it takes the desktop app, open and signed in to %s.", name, name))
	case errors.Is(err, follows.ErrSlowDown):
		return fail(errUnavailable, fmt.Sprintf("%s is asking for a break. Try again in a few minutes.", name))
	case errors.Is(err, follows.ErrNotSupported):
		return fail(errInvalidArg, fmt.Sprintf("Recorder can't read who you follow on %s yet.", name))
	case errors.Is(err, follows.ErrBadPage):
		return fail(errInvalidArg, "The list has changed. Read it again from the start.")
	case errors.Is(err, context.DeadlineExceeded):
		return fail(errUnavailable, fmt.Sprintf("%s took too long to answer. Try again.", name))
	}
	return fail(errUnavailable, fmt.Sprintf("Couldn't read who you follow on %s: %v", name, err))
}

// AddManyMax is the most streamers one streamer.add_many takes.
const AddManyMax = streamer.MaxSubscribed

// AddManyRequest adds several streamers in one step, each under the name given.
// Unlike streamer.add it does not ask the service about each one first, so it is
// for names that come from the platform itself. RecordOff adds them watched but
// not recorded.
type AddManyRequest struct {
	Streamers []streamer.StreamerKey `json:"streamers"`
	Tags      []string               `json:"tags,omitempty"`
	RecordOff bool                   `json:"record_off,omitempty"`
}

// What became of one streamer of an AddManyRequest.
const (
	AddManyAdded   = "added"
	AddManyAlready = "already_added"
	AddManyRefused = "refused"
)

// AddManyResponse holds a result for every streamer asked for, in order.
type AddManyResponse struct {
	Results []AddManyResult `json:"results"`
}

type AddManyResult struct {
	streamer.StreamerKey
	Result string `json:"result"`
	// Message says why a streamer was refused.
	Message string `json:"message,omitempty"`
}

// handleAddManyStreamers adds the streamers of a request with one write of
// streamers.toml and one subscription. The ones the service has no room for stay
// listed as not watched, with its reason, like any other.
func (s *Service) handleAddManyStreamers(req micro.Request) {
	var payload AddManyRequest
	if err := json.Unmarshal(req.Data(), &payload); err != nil {
		respond(req, fail(errInvalidArg, "invalid JSON"))
		return
	}
	if len(payload.Streamers) == 0 {
		respond(req, fail(errInvalidArg, "no streamers given"))
		return
	}
	if len(payload.Streamers) > AddManyMax {
		respond(req, fail(errInvalidArg, fmt.Sprintf("at most %d streamers at once", AddManyMax)))
		return
	}
	results, added, failure := s.addMany(payload)
	if failure != nil {
		respond(req, *failure)
		return
	}
	if len(added) > 0 {
		for _, id := range added {
			s.markAdded(id)
		}
		if len(payload.Tags) > 0 {
			s.publishTagsLogged()
		}
		s.resubscribe()
	}
	s.logger.With("func", "handleAddManyStreamers").Info("Added streamers",
		"asked", len(payload.Streamers), "added", len(added))
	respond(req, OK(AddManyResponse{Results: results}))
}

// addMany edits streamers.toml for handleAddManyStreamers: all of it, or on a
// failure none.
func (s *Service) addMany(payload AddManyRequest) ([]AddManyResult, streamer.StreamerRefs, *Response[Err]) {
	failed := func(r Response[Err]) ([]AddManyResult, streamer.StreamerRefs, *Response[Err]) { return nil, nil, &r }

	// Held over the whole edit, which nothing here waits in, so that a Tag edit
	// can't load the file under it.
	s.tagsMu.Lock()
	defer s.tagsMu.Unlock()
	if err := s.streamersFile.Load(); err != nil {
		return failed(fail(errInternal, fmt.Sprintf("failed to load streamers: %v", err)))
	}
	listed := make(map[string]bool)
	for _, id := range s.streamersFile.AllIDs() {
		listed[id.String()] = true
	}

	results := make([]AddManyResult, 0, len(payload.Streamers))
	var added streamer.StreamerRefs
	for _, key := range payload.Streamers {
		id := streamer.StreamerRef{StreamerKey: key}.Canonical()
		r := AddManyResult{StreamerKey: id.StreamerKey, Result: AddManyAdded}
		if why := checkNewKey(id.StreamerKey); why != "" {
			r.Result, r.Message = AddManyRefused, why
		} else if listed[id.String()] {
			r.Result = AddManyAlready
		} else {
			listed[id.String()] = true
			added = append(added, id)
		}
		results = append(results, r)
	}
	if len(added) == 0 {
		return results, nil, nil
	}

	// First, since only a Tag can be refused, and then nothing has changed.
	if len(payload.Tags) > 0 {
		if err := s.streamersFile.AssignTags(added.Keys(), payload.Tags, nil); err != nil {
			return failed(tagFail(err))
		}
	}
	for _, id := range added {
		s.streamersFile.AddID(id)
		if payload.RecordOff && s.streamersFile.IsRecording(id) {
			if err := s.streamersFile.AddRecordOffRule(id); err != nil {
				return failed(fail(errInternal, err.Error()))
			}
		}
	}
	if err := s.streamersFile.Write(); err != nil {
		return failed(fail(errInternal, fmt.Sprintf("failed to write streamers: %v", err)))
	}
	return results, added, nil
}

// checkNewKey says why a platform and username can't be tracked as they are, or
// "" when they can.
func checkNewKey(key streamer.StreamerKey) string {
	switch {
	case !slices.Contains(vlconfig.PlatformNames(), key.Platform):
		return "This platform isn't supported."
	case vlconfig.NoMonitor(key.Platform):
		return monitorUnsupportedMessage
	case key.Username == "" || len(key.Username) > maxUsernameLen ||
		strings.ContainsFunc(key.Username, func(r rune) bool { return r <= ' ' || r == 0x7f || strings.ContainsRune(`/\?#`, r) }):
		return "This isn't a username."
	}
	return ""
}

// maxUsernameLen is longer than any platform's usernames, in bytes.
const maxUsernameLen = 200
