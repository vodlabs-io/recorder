package follows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vodlabs-io/recorder/internal/browserfetch"
	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// site answers every request in place of the platforms, and keeps them.
type site struct {
	answer func(r *http.Request, body string) (status int, answer string)
	got    []*http.Request
	bodies []string
}

func (s *site) RoundTrip(r *http.Request) (*http.Response, error) {
	body := ""
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}
	s.got, s.bodies = append(s.got, r), append(s.bodies, body)
	status, answer := s.answer(r, body)
	if status == 0 {
		return nil, errors.New(answer)
	}
	resp := &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(answer)), Request: r}
	if status == http.StatusFound {
		resp.Header.Set("Location", answer)
	}
	return resp, nil
}

// withRecipe gives platform the recipe for the length of the test.
func withRecipe(t *testing.T, platform string, recipe any) {
	t.Helper()
	raw, err := json.Marshal(recipe)
	if err != nil {
		t.Fatal(err)
	}
	before := vlconfig.Platforms()
	t.Cleanup(func() { vlconfig.SetPlatforms(before) })
	list := slices.Clone(before)
	i := slices.IndexFunc(list, func(p vlconfig.Platform) bool { return p.Name == platform })
	if i < 0 {
		t.Fatalf("no platform %q", platform)
	}
	list[i].Follows = raw
	vlconfig.SetPlatforms(list)
}

// newReader returns a Reader over s with one stored login.
func newReader(t *testing.T, s *site, platform string, cookies ...platformauth.Cookie) *Reader {
	t.Helper()
	store := platformauth.NewStore(platformauth.WithFilePath(filepath.Join(t.TempDir(), "cookies.json")), platformauth.WithKeyFile(true))
	if len(cookies) > 0 {
		if err := store.Set(platformauth.Session{Platform: platform, Cookies: cookies, Healthy: true}); err != nil {
			t.Fatal(err)
		}
	}
	r := NewReader(store, nil)
	r.client.Transport = s
	r.pace = 0
	return r
}

// readAll reads a list to its end.
func readAll(t *testing.T, r *Reader, platform string) []Account {
	t.Helper()
	var all []Account
	next := ""
	for range 20 {
		p, err := r.Read(context.Background(), platform, next)
		if err != nil {
			t.Fatalf("page %d: %v", len(all), err)
		}
		all = append(all, p.Accounts...)
		if p.Next == "" {
			return all
		}
		next = p.Next
	}
	t.Fatal("the list never ends")
	return nil
}

func cookie(name, value string) platformauth.Cookie {
	return platformauth.Cookie{Name: name, Value: value}
}

func names(accounts []Account) string {
	var out []string
	for _, a := range accounts {
		n := a.Username
		if a.Live {
			n += "*"
		}
		out = append(out, n)
	}
	return strings.Join(out, " ")
}

// A list paged by cursor, asked by POST, with the login in a header.
func TestReadByCursor(t *testing.T) {
	withRecipe(t, "twitch", Recipe{Version: 1, Lists: []List{{
		Method:   "POST",
		URL:      "https://gql.twitch.tv/gql",
		Headers:  map[string]string{"Client-Id": "web"},
		Body:     `{"operationName":"ChannelFollows","variables":{"limit":2,"cursor":"{cursor}"}}`,
		Items:    "data.user.follows.edges",
		Username: "node.login",
		Name:     "node.displayName",
		Avatar:   "node.profileImageURL",
		Next:     "data.user.follows.edges.@reverse.0.cursor",
		More:     "data.user.follows.pageInfo.hasNextPage",
	}}})
	s := &site{answer: func(_ *http.Request, body string) (int, string) {
		var q struct{ Variables struct{ Cursor string } }
		if err := json.Unmarshal([]byte(body), &q); err != nil {
			t.Errorf("body %s: %v", body, err)
		}
		switch q.Variables.Cursor {
		case "":
			return 200, `{"data":{"user":{"follows":{"pageInfo":{"hasNextPage":true},"edges":[
				{"cursor":"a","node":{"login":"one","displayName":"One ","profileImageURL":"https://cdn/1.png"}},
				{"cursor":"b\"2","node":{"login":"two","displayName":"二","profileImageURL":"http://cdn/2.png"}}]}}}}`
		case `b"2`:
			return 200, `{"data":{"user":{"follows":{"pageInfo":{"hasNextPage":false},"edges":[
				{"cursor":"c","node":{"login":"three"}}]}}}}`
		}
		t.Errorf("asked for cursor %q", q.Variables.Cursor)
		return 500, ""
	}}
	got := readAll(t, newReader(t, s, "twitch", cookie("auth-token", "secret")), "twitch")
	want := []Account{
		{Username: "one", Name: "One", Avatar: "https://cdn/1.png"},
		{Username: "two", Name: "二"}, // an insecure picture is left out
		{Username: "three"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("read %+v, want %+v", got, want)
	}
	for _, r := range s.got {
		if a := r.Header.Get("Authorization"); a != "OAuth secret" {
			t.Errorf("Authorization = %q", a)
		}
		if r.Header.Get("Client-Id") != "web" || r.Header.Get("Cookie") != "auth-token=secret" || r.Header.Get("User-Agent") == "" {
			t.Errorf("headers %v", r.Header)
		}
	}
}

// Two lists, the accounts on air first, both paged by offset and ended by an
// empty page.
func TestReadTwoLists(t *testing.T) {
	list := func(path string, live bool) List {
		return List{
			URL: "https://stripchat.com/api/" + path + "?limit=2&offset={offset}&page={page}", PageSize: 2, FirstPage: 1,
			Items: "models", Username: "username", AllLive: live, SignedIn: "user.id",
		}
	}
	withRecipe(t, "stripchat", Recipe{Version: 1, Lists: []List{list("online", true), list("offline", false)}})
	pages := map[string]string{
		"/api/online?limit=2&offset=0&page=1":  `[{"username":"a"},{"username":"b"}]`,
		"/api/online?limit=2&offset=2&page=2":  `[]`,
		"/api/offline?limit=2&offset=0&page=1": `[{"username":"c"}]`,
		"/api/offline?limit=2&offset=2&page=2": `null`,
	}
	s := &site{answer: func(r *http.Request, _ string) (int, string) {
		models, ok := pages[r.URL.RequestURI()]
		if !ok {
			t.Errorf("asked for %s", r.URL)
		}
		return 200, `{"user":{"id":7},"models":` + models + `}`
	}}
	got := readAll(t, newReader(t, s, "stripchat", cookie("stripchat_com_sessionId", "s")), "stripchat")
	if names(got) != "a* b* c" {
		t.Errorf("read %q, want the accounts on air first", names(got))
	}
	if len(s.got) != 4 {
		t.Errorf("%d requests, want 4", len(s.got))
	}
}

// One request holds the whole list; the username is part of a link.
func TestReadUsernameFromLink(t *testing.T) {
	withRecipe(t, "youtube", Recipe{Version: 1, Lists: []List{{
		Method: "POST", URL: "https://www.youtube.com/youtubei/v1/guide", Body: `{}`,
		Items: "items", Username: "url", UsernameMatch: `^/@([^/]+)$`, Name: "title", Live: "live",
	}}})
	s := &site{answer: func(*http.Request, string) (int, string) {
		return 200, `{"items":[{"url":"/@one","title":"One","live":true},{"url":"/channel/UC1","title":"No handle"},{"url":"/@two","live":false}]}`
	}}
	r := newReader(t, s, "youtube", cookie("SAPISID", "s"))
	p, err := r.Read(context.Background(), "youtube", "")
	if err != nil {
		t.Fatal(err)
	}
	if names(p.Accounts) != "one* two" || p.Skipped != 1 || p.Next != "" {
		t.Errorf("read %q, %d skipped, next %q", names(p.Accounts), p.Skipped, p.Next)
	}
	if !strings.HasPrefix(s.got[0].Header.Get("Authorization"), "SAPISIDHASH ") {
		t.Errorf("the request is not signed: %v", s.got[0].Header)
	}
}

func TestReadEndsWhenACursorRepeats(t *testing.T) {
	withRecipe(t, "tilive", Recipe{Version: 1, Lists: []List{{
		URL: "https://api.ti.live/following?cursor={cursor}", Items: "list", Username: "id", Next: "cursor",
	}}})
	s := &site{answer: func(*http.Request, string) (int, string) {
		return 200, `{"list":[{"id":5}],"cursor":"same"}`
	}}
	got := readAll(t, newReader(t, s, "tilive", cookie("token", "abcdefgh"), cookie("userId", "9")), "tilive")
	if names(got) != "5 5" {
		t.Errorf("read %q, want two pages", names(got))
	}
	if s.got[0].Header.Get("CheckSum") == "" {
		t.Error("the request is not signed")
	}
}

func TestReadRefusals(t *testing.T) {
	recipe := Recipe{Version: 1, Lists: []List{{
		URL: "https://chaturbate.com/api/{cookie:sessionid}/", Items: "rooms", Username: "username",
	}}}
	for name, c := range map[string]struct {
		status int
		answer string
		want   error
	}{
		"signed out by status":   {401, "", ErrLoginRefused},
		"forbidden":              {403, "", ErrLoginRefused},
		"sent to a sign-in page": {302, "https://accounts.example.com/login", ErrLoginRefused},
		"no list in the answer":  {200, `{"error":"login"}`, ErrLoginRefused},
		"too many requests":      {429, "", ErrSlowDown},
	} {
		t.Run(name, func(t *testing.T) {
			withRecipe(t, "chaturbate", recipe)
			s := &site{answer: func(*http.Request, string) (int, string) { return c.status, c.answer }}
			_, err := newReader(t, s, "chaturbate", cookie("sessionid", "secret")).Read(context.Background(), "chaturbate", "")
			if !errors.Is(err, c.want) {
				t.Errorf("error %v, want %v", err, c.want)
			}
			if len(s.got) != 1 {
				t.Errorf("%d requests, want 1: a redirect must not carry the login along", len(s.got))
			}
		})
	}
	for name, answer := range map[string]struct {
		status int
		body   string
	}{
		"server error": {503, "down"}, "not JSON": {200, "<html>"}, "no connection": {0, "connection refused"},
	} {
		t.Run(name, func(t *testing.T) {
			withRecipe(t, "chaturbate", recipe)
			s := &site{answer: func(*http.Request, string) (int, string) { return answer.status, answer.body }}
			_, err := newReader(t, s, "chaturbate", cookie("sessionid", "secret")).Read(context.Background(), "chaturbate", "")
			if err == nil || errors.Is(err, ErrLoginRefused) {
				t.Fatalf("error %v", err)
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "chaturbate.com") {
				t.Errorf("the error names the request: %v", err)
			}
		})
	}
}

func TestReadFollowsRedirectOnThePlatform(t *testing.T) {
	withRecipe(t, "chaturbate", Recipe{Version: 1, Lists: []List{{
		URL: "https://chaturbate.com/api", Items: "rooms", Username: "username",
	}}})
	s := &site{answer: func(r *http.Request, _ string) (int, string) {
		if r.URL.Host == "chaturbate.com" {
			return 302, "https://www.chaturbate.com/api"
		}
		return 200, `{"rooms":[{"username":"a"}]}`
	}}
	if got := readAll(t, newReader(t, s, "chaturbate", cookie("sessionid", "s")), "chaturbate"); names(got) != "a" {
		t.Errorf("read %q", names(got))
	}
}

func TestReadNeedsALogin(t *testing.T) {
	withRecipe(t, "chaturbate", Recipe{Version: 1, Lists: []List{{URL: "https://chaturbate.com/api", Items: "r", Username: "u"}}})
	s := &site{answer: func(*http.Request, string) (int, string) { return 200, `{"r":[]}` }}
	if _, err := newReader(t, s, "chaturbate").Read(context.Background(), "chaturbate", ""); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("error %v, want ErrNotSignedIn", err)
	}
	if len(s.got) != 0 {
		t.Error("asked the platform without a login")
	}
}

func TestReadInBrowser(t *testing.T) {
	withRecipe(t, "tiktok", Recipe{Version: 1, Browser: true, Lists: []List{{
		URL:   "https://www.tiktok.com/api/user/list/?scene=21&minCursor={cursor}",
		Items: "userList", Username: "user.uniqueId", Next: "minCursor", More: "hasMore",
	}}})
	s := &site{answer: func(*http.Request, string) (int, string) { return 500, "" }}
	r := newReader(t, s, "tiktok", cookie("sessionid", "s"))
	if _, err := r.Read(context.Background(), "tiktok", ""); !errors.Is(err, ErrNeedsDesktop) {
		t.Errorf("without a desktop app: %v, want ErrNeedsDesktop", err)
	}

	var asked []browserfetch.Request
	r.browser = func(_ context.Context, req browserfetch.Request) (browserfetch.Response, error) {
		asked = append(asked, req)
		if strings.HasSuffix(req.URL, "minCursor=") {
			return browserfetch.Response{Status: 200, Body: `{"userList":[{"user":{"uniqueId":"a"}}],"hasMore":true,"minCursor":17}`}, nil
		}
		return browserfetch.Response{Status: 200, Body: `{"userList":[{"user":{"uniqueId":"b"}}],"hasMore":false,"minCursor":9}`}, nil
	}
	if got := readAll(t, r, "tiktok"); names(got) != "a b" {
		t.Errorf("read %q", names(got))
	}
	if len(asked) != 2 || asked[1].URL != "https://www.tiktok.com/api/user/list/?scene=21&minCursor=17" || asked[0].Platform != "tiktok" {
		t.Errorf("asked the desktop app %+v", asked)
	}
	if len(s.got) != 0 {
		t.Error("asked the platform outside the desktop app")
	}
	r.browser = func(context.Context, browserfetch.Request) (browserfetch.Response, error) {
		return browserfetch.Response{Status: 200, RedirectedTo: "https://www.tiktok.com/login"}, nil
	}
	if _, err := r.Read(context.Background(), "tiktok", ""); !errors.Is(err, ErrLoginRefused) {
		t.Errorf("sent to the sign-in page: %v, want ErrLoginRefused", err)
	}
}

func TestReadSpacesRequests(t *testing.T) {
	withRecipe(t, "chaturbate", Recipe{Version: 1, Lists: []List{{
		URL: "https://chaturbate.com/api?offset={offset}", PageSize: 1, Items: "r", Username: "u",
	}}})
	var at []time.Time
	s := &site{answer: func(r *http.Request, _ string) (int, string) {
		at = append(at, time.Now())
		if r.URL.Query().Get("offset") == "2" {
			return 200, `{"r":[]}`
		}
		return 200, fmt.Sprintf(`{"r":[{"u":"n%s"}]}`, r.URL.Query().Get("offset"))
	}}
	r := newReader(t, s, "chaturbate", cookie("sessionid", "s"))
	r.pace = 60 * time.Millisecond
	if got := readAll(t, r, "chaturbate"); names(got) != "n0 n1" {
		t.Errorf("read %q", names(got))
	}
	for i := 1; i < len(at); i++ {
		if d := at[i].Sub(at[i-1]); d < 50*time.Millisecond {
			t.Errorf("request %d came %v after the one before, want 60ms", i, d)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.pace = time.Hour
	_, _ = r.Read(context.Background(), "chaturbate", "")
	if _, err := r.Read(ctx, "chaturbate", ""); !errors.Is(err, context.Canceled) {
		t.Errorf("a wait given up answers %v", err)
	}
}

func TestReadUnknownPage(t *testing.T) {
	withRecipe(t, "chaturbate", Recipe{Version: 1, Lists: []List{{URL: "https://chaturbate.com/api", Items: "r", Username: "u"}}})
	r := newReader(t, &site{}, "chaturbate", cookie("sessionid", "s"))
	for _, page := range []string{"%%", "bm90IGpzb24", position{List: 1}.encode(), position{List: -1}.encode()} {
		if _, err := r.Read(context.Background(), "chaturbate", page); !errors.Is(err, ErrBadPage) {
			t.Errorf("page %q: %v, want ErrBadPage", page, err)
		}
	}
}

func TestRecipeBounds(t *testing.T) {
	ok := List{URL: "https://chaturbate.com/api?c={cursor}", Items: "r", Username: "u"}
	with := func(f func(*List)) Recipe {
		l := ok
		f(&l)
		return Recipe{Version: 1, Lists: []List{l}}
	}
	for name, c := range map[string]struct {
		recipe any
		want   bool
	}{
		"fine":                     {with(func(*List) {}), true},
		"a subdomain":              {with(func(l *List) { l.URL = "https://api.chaturbate.com/x" }), true},
		"another host":             {with(func(l *List) { l.URL = "https://example.com/x" }), false},
		"a host that only ends so": {with(func(l *List) { l.URL = "https://notchaturbate.com/x" }), false},
		"a host filled in":         {with(func(l *List) { l.URL = "https://{cookie:h}.chaturbate.com/x" }), false},
		"a host after a user":      {with(func(l *List) { l.URL = "https://chaturbate.com@example.com/x" }), false},
		"no encryption":            {with(func(l *List) { l.URL = "http://chaturbate.com/x" }), false},
		"another method":           {with(func(l *List) { l.Method = "DELETE" }), false},
		"no username":              {with(func(l *List) { l.Username = "" }), false},
		"a match without a group":  {with(func(l *List) { l.UsernameMatch = "^/@.+" }), false},
		"a match that isn't one":   {with(func(l *List) { l.UsernameMatch = "(" }), false},
		"a format from later":      {Recipe{Version: Version + 1, Lists: []List{ok}}, false},
		"no format version":        {Recipe{Lists: []List{ok}}, false},
		"no lists":                 {Recipe{Version: 1}, false},
		"not a recipe":             {"soon", false},
	} {
		raw, err := json.Marshal(c.recipe)
		if err != nil {
			t.Fatal(err)
		}
		p := vlconfig.Platform{Name: "chaturbate", Login: vlconfig.LoginFlowFor("chaturbate"), Follows: raw}
		if got := Supported(p); got != c.want {
			t.Errorf("%s: supported = %v, want %v", name, got, c.want)
		}
	}
	if Supported(vlconfig.Platform{Name: "chaturbate", Login: vlconfig.LoginFlowFor("chaturbate")}) {
		t.Error("a platform without a recipe is supported")
	}
	raw, _ := json.Marshal(with(func(*List) {}))
	if Supported(vlconfig.Platform{Name: "kick", Follows: raw}) {
		t.Error("a platform without a login is supported")
	}
}

// A value from the login fills its place in a request escaped.
func TestFill(t *testing.T) {
	sess := platformauth.Session{Cookies: []platformauth.Cookie{cookie("uid", `a&"b`)}}
	l := List{URL: "https://x/{cookie:uid}?p={page}", FirstPage: 1, Body: `{"u":"{cookie:uid}","m":"{cookie:none}"}`}
	target, body := l.fill(position{Page: 2}, sess)
	if target != "https://x/"+url.QueryEscape(`a&"b`)+"?p=3" {
		t.Errorf("url %s", target)
	}
	if !json.Valid([]byte(body)) || !bytes.Contains([]byte(body), []byte(`"m":""`)) {
		t.Errorf("body %s", body)
	}
	l.Headers = map[string]string{"content-type": "application/x-www-form-urlencoded"}
	l.Body = "u={cookie:uid}"
	if _, body = l.fill(position{}, sess); body != "u=a%26%22b" {
		t.Errorf("form body %s", body)
	}
}
