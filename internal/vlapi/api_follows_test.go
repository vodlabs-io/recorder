package vlapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/follows"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
)

func quietLogger(t *testing.T) *vllog.FileLogger {
	t.Helper()
	log, err := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "off", Level: "info"}, "test")
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	return log
}

func key(platform, username string) streamer.StreamerKey {
	return streamer.StreamerKey{Platform: platform, Username: username}
}

// newManyService is newAddService whose service must not be asked about a name.
func newManyService(t *testing.T, content string) (*Service, string) {
	t.Helper()
	s, _, path := newAddService(t, func(_ context.Context, id streamer.StreamerRef) (streamer.StreamerRef, error) {
		t.Errorf("asked the service about %s", id)
		return id, nil
	})
	s.logger = quietLogger(t)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func addMany(t *testing.T, s *Service, r AddManyRequest) *fakeRequest {
	t.Helper()
	req := jsonRequest(t, r)
	s.handleAddManyStreamers(req)
	return req
}

func TestAddMany(t *testing.T) {
	s, path := newManyService(t, "[streamers]\ntwitch = [\"tenz\"]\n")

	req := addMany(t, s, AddManyRequest{Streamers: []streamer.StreamerKey{
		key("twitch", "Shroud"),
		key("twitch", "TenZ"),
		key("chaturbate", "someone"),
		key("twitch", "shroud"),
		key("nosuchsite", "x"),
		key("generic", "page"),
		key("twitch", ""),
		key("twitch", "a/b"),
	}})
	var res AddManyResponse
	replyData(t, req, &res)

	want := []string{
		"twitch.shroud added", "twitch.tenz already_added", "chaturbate.someone added", "twitch.shroud already_added",
		"nosuchsite.x refused", "generic.page refused", " refused", "twitch.a/b refused",
	}
	var got []string
	for _, r := range res.Results {
		got = append(got, r.StreamerKey.String()+" "+r.Result)
		if (r.Message != "") != (r.Result == AddManyRefused) {
			t.Errorf("%s: %s with message %q", r.StreamerKey, r.Result, r.Message)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("results = %q, want %q", got, want)
	}

	written, err := vlconfig.NewStreamersFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ids := written.AllIDs().Strings()
	slices.Sort(ids)
	if want := []string{"chaturbate.someone", "twitch.shroud", "twitch.tenz"}; !slices.Equal(ids, want) {
		t.Errorf("streamers.toml lists %v, want %v", ids, want)
	}
	if n := len(s.signals.Resubscribe); n != 1 {
		t.Errorf("subscribed %d times, want once", n)
	}
	for _, id := range written.AllIDs() {
		if !written.IsRecording(id) {
			t.Errorf("%s is not recorded", id)
		}
	}
}

func TestAddMany_NothingNew(t *testing.T) {
	const content = "[streamers]\ntwitch = [\"tenz\"]\n"
	s, path := newManyService(t, content)
	var res AddManyResponse
	replyData(t, addMany(t, s, AddManyRequest{Streamers: []streamer.StreamerKey{key("twitch", "tenz")}, Tags: []string{"new"}}), &res)
	if len(res.Results) != 1 || res.Results[0].Result != AddManyAlready {
		t.Errorf("results = %+v", res.Results)
	}
	if got := fileContents(t, path); got != content {
		t.Errorf("streamers.toml changed:\n%s", got)
	}
	if n := len(s.signals.Resubscribe); n != 0 {
		t.Errorf("subscribed %d times, want none", n)
	}
}

func TestAddMany_TagsAndRecordOff(t *testing.T) {
	s, path := newManyService(t, "[streamers]\ntwitch = [\"tenz\"]\n")
	replyData(t, addMany(t, s, AddManyRequest{
		Streamers: []streamer.StreamerKey{key("twitch", "tenz"), key("twitch", "shroud"), key("kick", "xqc")},
		Tags:      []string{"Imported"},
		RecordOff: true,
	}), nil)

	written, err := vlconfig.NewStreamersFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range written.AllIDs() {
		isNew := id.Username != "tenz"
		if rec := written.IsRecording(id); rec == isNew {
			t.Errorf("%s: recording = %v", id, rec)
		}
		if tags := written.TagsFor(id.StreamerKey); slices.Contains(tags, "Imported") != isNew {
			t.Errorf("%s: tags = %v", id, tags)
		}
	}
}

func TestAddMany_RefusedChangesNothing(t *testing.T) {
	const content = "[streamers]\ntwitch = [\"tenz\"]\n"
	tooMany := make([]streamer.StreamerKey, AddManyMax+1)
	for i := range tooMany {
		tooMany[i] = key("twitch", fmt.Sprintf("s%d", i))
	}
	for name, r := range map[string]AddManyRequest{
		"no streamers":     {},
		"too many":         {Streamers: tooMany},
		"a tag it refuses": {Streamers: []streamer.StreamerKey{key("twitch", "shroud")}, Tags: []string{strings.Repeat("x", 500)}},
	} {
		t.Run(name, func(t *testing.T) {
			s, path := newManyService(t, content)
			if code := refusal(t, addMany(t, s, r)); code != errInvalidArg.Error() {
				t.Errorf("code = %s", code)
			}
			if got := fileContents(t, path); got != content {
				t.Errorf("streamers.toml changed:\n%s", got)
			}
			if n := len(s.signals.Resubscribe); n != 0 {
				t.Errorf("subscribed %d times, want none", n)
			}
		})
	}
}

type fakeFollows struct {
	platform, page string
	answer         follows.Page
	err            error
}

func (f *fakeFollows) Read(_ context.Context, platform, page string) (follows.Page, error) {
	f.platform, f.page = platform, page
	return f.answer, f.err
}

func TestFollows(t *testing.T) {
	logDir := t.TempDir()
	log, err := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "file", Level: "debug", Directory: logDir, FileName: "log"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeFollows{answer: follows.Page{
		Accounts: []follows.Account{
			{Username: "TenZ", Name: "TenZ!", Avatar: "https://img.example/1.png", Live: true},
			{Username: "two words"},
			{Username: "shroud"},
		},
		Skipped: 1,
		Next:    "abc",
	}}
	s := &Service{logger: log, followsReader: f}
	req := jsonRequest(t, FollowsRequest{Platform: "twitch", Page: "prev"})
	s.handlePlatformLoginFollows(req)
	var res FollowsResponse
	replyData(t, req, &res)
	want := FollowsResponse{
		Accounts: []follows.Account{
			{Username: "tenz", Name: "TenZ!", Avatar: "https://img.example/1.png", Live: true},
			{Username: "shroud"},
		},
		Skipped: 2,
		Next:    "abc",
	}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("reply = %+v, want %+v", res, want)
	}
	if f.platform != "twitch" || f.page != "prev" {
		t.Errorf("read %q page %q", f.platform, f.page)
	}
	b, err := os.ReadFile(filepath.Join(logDir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "Read a page of the follow list") {
		t.Fatalf("nothing logged: %s", b)
	}
	for _, secret := range []string{"tenz", "TenZ", "shroud", "two words"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the log names %q:\n%s", secret, b)
		}
	}
}

// An account list with nobody on it is an empty list, not null.
func TestFollows_Nobody(t *testing.T) {
	s := &Service{logger: quietLogger(t), followsReader: &fakeFollows{}}
	req := jsonRequest(t, FollowsRequest{Platform: "twitch"})
	s.handlePlatformLoginFollows(req)
	if !strings.Contains(string(req.reply), `"accounts":[]`) {
		t.Errorf("reply = %s", req.reply)
	}
}

func TestFollows_Refusals(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code error
		says string
	}{
		{follows.ErrNotSignedIn, ErrSignInNeeded, "Sign in to Twitch first."},
		{follows.ErrLoginRefused, ErrSignInNeeded, "Sign in again"},
		{follows.ErrNeedsDesktop, ErrDesktopNeeded, "desktop app"},
		{follows.ErrSlowDown, errUnavailable, "in a few minutes"},
		{follows.ErrNotSupported, errInvalidArg, "Twitch"},
		{follows.ErrBadPage, errInvalidArg, "from the start"},
		{fmt.Errorf("get: %w", context.DeadlineExceeded), errUnavailable, "too long"},
		{errors.New("status 500"), errUnavailable, "status 500"},
	} {
		s := &Service{logger: quietLogger(t), followsReader: &fakeFollows{err: tc.err}}
		req := jsonRequest(t, FollowsRequest{Platform: "twitch"})
		s.handlePlatformLoginFollows(req)
		env := req.envelope(t)
		if env.OK || env.Error == nil || env.Error.Code != tc.code.Error() || !strings.Contains(env.Error.Message, tc.says) {
			t.Errorf("%v: reply = %s, want code %s saying %q", tc.err, req.reply, tc.code, tc.says)
		}
	}

	s := &Service{logger: quietLogger(t)}
	req := jsonRequest(t, FollowsRequest{Platform: "twitch"})
	s.handlePlatformLoginFollows(req)
	if code := refusal(t, req); code != errUnavailable.Error() {
		t.Errorf("without a reader: code = %s", code)
	}
}

// Clients learn which platforms they can offer an import for from a recipe this
// build can use.
func TestPlatforms_FollowsOnlyWhenReadable(t *testing.T) {
	saved := vlconfig.Platforms()
	t.Cleanup(func() { vlconfig.SetPlatforms(saved) })
	recipe := func(version int, host string) json.RawMessage {
		return fmt.Appendf(nil, `{"v":%d,"lists":[{"url":"https://%s/f","items":"items","username":"name"}]}`, version, host)
	}
	ps := vlconfig.Platforms()
	for i, p := range ps {
		switch p.Name {
		case "twitch":
			ps[i].Follows = recipe(1, "gql.twitch.tv")
		case "youtube":
			ps[i].Follows = recipe(99, "www.youtube.com")
		case "tiktok":
			ps[i].Follows = recipe(1, "example.com")
		}
	}
	vlconfig.SetPlatforms(ps)

	req := jsonRequest(t, struct{}{})
	(&Service{}).handlePlatforms(req)
	var got []struct {
		Name    string          `json:"name"`
		Follows json.RawMessage `json:"follows"`
	}
	replyData(t, req, &got)
	for _, p := range got {
		if has := len(p.Follows) > 0 && string(p.Follows) != "null"; has != (p.Name == "twitch") {
			t.Errorf("%s: follows = %s", p.Name, p.Follows)
		}
	}
	for _, p := range vlconfig.Platforms() {
		if p.Name == "youtube" && len(p.Follows) == 0 {
			t.Error("answering changed the platform list itself")
		}
	}
}
