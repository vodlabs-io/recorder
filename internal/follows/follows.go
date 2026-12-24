// Package follows reads the accounts a signed-in user follows on a platform, so
// they can be tracked without typing each one in.
//
// PRIVACY — READ THIS BEFORE CHANGING ANYTHING HERE:
//
// Who someone follows is theirs alone. The list is read on this machine, with
// the login stored on this machine, and handed only to this machine's own
// clients. It is NEVER written to disk or to the KV store, NEVER logged (counts
// only) and NEVER sent to the service, which supplies the recipe for reading it
// and learns only of the streamers the user goes on to add.
package follows

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/tidwall/gjson"

	"github.com/vodlabs-io/recorder/internal/appproxy"
	"github.com/vodlabs-io/recorder/internal/browserfetch"
	"github.com/vodlabs-io/recorder/internal/netguard"
	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/useragent"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

var (
	// ErrNotSupported means the platform's follow list can't be read by this
	// build.
	ErrNotSupported = errors.New("this platform's follow list can't be imported")
	// ErrNotSignedIn means no login is stored for the platform.
	ErrNotSignedIn = errors.New("not signed in")
	// ErrLoginRefused means the platform answered as if signed out.
	ErrLoginRefused = errors.New("the platform didn't accept the stored login")
	// ErrNeedsDesktop means the platform's list can only be read through the
	// desktop app, and none is running.
	ErrNeedsDesktop = errors.New("this platform's follow list needs the desktop app")
	// ErrSlowDown means the platform refused the request for coming too soon.
	ErrSlowDown = errors.New("the platform asks to slow down")
	// ErrBadPage means the page asked for is not one a previous answer named.
	ErrBadPage = errors.New("unknown page")
)

const (
	// requestTimeout bounds one request; browserTimeout one made through the
	// desktop app, which may have to load the platform's page first.
	requestTimeout = 20 * time.Second
	browserTimeout = 45 * time.Second
	// maxBody bounds the memory one answer takes.
	maxBody = 8 << 20
)

// Account is one account the user follows.
type Account struct {
	Username string `json:"username"`
	Name     string `json:"name,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
	Live     bool   `json:"live,omitempty"`
}

// Page is one page of a follow list, in the platform's order.
type Page struct {
	Accounts []Account
	// Skipped counts the entries that name no account Recorder could track.
	Skipped int
	// Next asks for the page after this one. Empty on the last.
	Next string
}

// BrowserFunc makes a request from a platform's signed-in page in the desktop
// app. It answers ErrNeedsDesktop when none is running.
type BrowserFunc func(ctx context.Context, req browserfetch.Request) (browserfetch.Response, error)

// Desktop is the BrowserFunc that asks the desktop app over nc, the daemon's own
// NATS connection.
func Desktop(nc *nats.Conn) BrowserFunc {
	return func(ctx context.Context, req browserfetch.Request) (browserfetch.Response, error) {
		var resp browserfetch.Response
		data, err := json.Marshal(req)
		if err != nil {
			return resp, err
		}
		msg, err := nc.RequestWithContext(ctx, browserfetch.RequestSubject, data)
		if errors.Is(err, nats.ErrNoResponders) {
			return resp, ErrNeedsDesktop
		}
		if err != nil {
			return resp, err
		}
		if err := json.Unmarshal(msg.Data, &resp); err != nil {
			return resp, errors.New("the desktop app's answer can't be read")
		}
		return resp, nil
	}
}

// Reader reads follow lists with the logins stored on this machine.
type Reader struct {
	client  *http.Client
	logins  *platformauth.Store
	browser BrowserFunc

	pace time.Duration // least time between two requests to one platform
	mu   sync.Mutex
	next map[string]time.Time // when each platform may be asked again
}

// NewReader returns a Reader of the logins in the store. Requests go to the
// public internet only, through the proxy in use.
func NewReader(logins *platformauth.Store, browser BrowserFunc) *Reader {
	t := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, ControlContext: netguard.ControlContext}
	t.Proxy = appproxy.Proxy
	t.DialContext = appproxy.DialContext(dialer)
	return &Reader{
		client:  &http.Client{Transport: netguard.Transport(t)},
		logins:  logins,
		browser: browser,
		pace:    time.Second,
		next:    make(map[string]time.Time),
	}
}

// position is where in a recipe a page is: what a Page's Next holds, encoded.
type position struct {
	List   int    `json:"l,omitempty"`
	Page   int    `json:"p,omitempty"`
	Cursor string `json:"c,omitempty"`
}

func (p position) encode() string {
	b, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodePosition(s string) (position, error) {
	var p position
	if s == "" {
		return p, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &p) != nil || p.List < 0 || p.Page < 0 {
		return position{}, ErrBadPage
	}
	return p, nil
}

// Read returns one page of a platform's follow list: the first when page is
// empty, else the one a previous Page's Next names. Requests to a platform are
// spaced out, so a caller reading page after page needs no pause of its own.
func (r *Reader) Read(ctx context.Context, platform, page string) (Page, error) {
	recipe, err := recipeFor(platform)
	if err != nil {
		return Page{}, err
	}
	pos, err := decodePosition(page)
	if err != nil || pos.List >= len(recipe.Lists) {
		return Page{}, ErrBadPage
	}
	list := &recipe.Lists[pos.List]

	sess, ok, err := r.logins.Fresh(ctx, r.client, platform)
	if !ok {
		if err != nil {
			return Page{}, err
		}
		return Page{}, ErrNotSignedIn
	}
	if errors.Is(err, platformauth.ErrRenewalRefused) {
		return Page{}, ErrLoginRefused
	}

	if err := r.wait(ctx, platform); err != nil {
		return Page{}, err
	}
	target, body := list.fill(pos, sess)
	var answer []byte
	if recipe.Browser {
		answer, err = r.fetchInBrowser(ctx, platform, list, target, body)
	} else {
		answer, err = r.fetch(ctx, platform, list, target, body, sess)
	}
	if err != nil {
		return Page{}, err
	}
	return list.read(answer, pos, len(recipe.Lists))
}

// wait holds a request until its platform's turn.
func (r *Reader) wait(ctx context.Context, platform string) error {
	r.mu.Lock()
	now := time.Now()
	at := r.next[platform]
	if at.Before(now) {
		at = now
	}
	r.next[platform] = at.Add(r.pace)
	r.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(at)):
		return nil
	}
}

// fill puts a page's values into the list's URL and body.
func (l *List) fill(pos position, sess platformauth.Session) (target, body string) {
	value := func(name string) string {
		switch name {
		case "cursor":
			return pos.Cursor
		case "page":
			return strconv.Itoa(l.FirstPage + pos.Page)
		case "offset":
			return strconv.Itoa(l.PageSize * pos.Page)
		}
		name = strings.TrimPrefix(name, "cookie:")
		for _, c := range sess.Cookies {
			if c.Name == name {
				return c.Value
			}
		}
		return ""
	}
	replace := func(s string, escape func(string) string) string {
		return placeholder.ReplaceAllStringFunc(s, func(m string) string {
			return escape(value(m[1 : len(m)-1]))
		})
	}
	inBody := jsonEscape
	if strings.HasPrefix(l.header("Content-Type"), "application/x-www-form-urlencoded") {
		inBody = url.QueryEscape
	}
	return replace(l.URL, url.QueryEscape), replace(l.Body, inBody)
}

// jsonEscape escapes s for the inside of a JSON string.
func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func (l *List) header(name string) string {
	for k, v := range l.Headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// fetch makes one request with this machine's own HTTP client and the stored
// login, which goes nowhere but the platform's own hosts.
func (r *Reader) fetch(
	ctx context.Context, platform string, l *List, target, body string, sess platformauth.Session,
) ([]byte, error) {
	login := vlconfig.LoginFlowFor(platform)
	if u, err := url.Parse(target); err != nil || login == nil || !login.AllowsHost(u.Host) {
		return nil, ErrNotSupported
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, l.method(), target, reader)
	if err != nil {
		return nil, ErrNotSupported
	}
	for k, v := range l.Headers {
		req.Header.Set(k, v)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", useragent.Fallback)
	}
	req.Header.Set("Cookie", sess.Header())
	if a := login.Auth; a != nil {
		for k, v := range sess.AuthHeaders(a.Scheme, a.Cookies, a.Origin,
			platformauth.SignedRequest{URL: target, Body: []byte(body)}) {
			req.Header.Set(k, v)
		}
	}
	// A copy per request, whose redirects stay on the platform's hosts: some
	// logins travel in headers that Go would carry to any host.
	client := *r.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" || !login.AllowsHost(req.URL.Host) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, withoutURL(err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, withoutURL(err)
	}
	return answer, statusError(resp.StatusCode)
}

// fetchInBrowser makes one request from the platform's page in the desktop app.
func (r *Reader) fetchInBrowser(ctx context.Context, platform string, l *List, target, body string) ([]byte, error) {
	if r.browser == nil {
		return nil, ErrNeedsDesktop
	}
	ctx, cancel := context.WithTimeout(ctx, browserTimeout)
	defer cancel()
	resp, err := r.browser(ctx, browserfetch.Request{
		Platform:  platform,
		URL:       target,
		Method:    l.method(),
		Body:      body,
		TimeoutMS: int(browserTimeout / time.Millisecond),
	})
	if err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	if resp.RedirectedTo != "" {
		return nil, ErrLoginRefused
	}
	return []byte(resp.Body), statusError(resp.Status)
}

// statusError is what an HTTP status says went wrong, or nil.
func statusError(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized, status == http.StatusForbidden,
		status >= 300 && status < 400: // sent away to a sign-in page
		return ErrLoginRefused
	case status == http.StatusTooManyRequests:
		return ErrSlowDown
	}
	return fmt.Errorf("the platform answered with an error (%d)", status)
}

// withoutURL drops the address from a failed request's error: it can carry a
// value from the login.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// read takes the accounts out of an answer and works out what comes next.
func (l *List) read(answer []byte, pos position, lists int) (Page, error) {
	if !gjson.ValidBytes(answer) {
		return Page{}, errors.New("the platform's answer can't be read")
	}
	root := gjson.ParseBytes(answer)
	items := root.Get(l.Items)
	if l.SignedIn != "" && !truthy(root.Get(l.SignedIn)) || l.SignedIn == "" && !items.Exists() {
		return Page{}, ErrLoginRefused
	}

	var match *regexp.Regexp
	if l.UsernameMatch != "" {
		match = regexp.MustCompile(l.UsernameMatch) // validate has compiled it before
	}
	var out Page
	entries := 0
	each := func(_, item gjson.Result) bool {
		entries++
		username := item.Get(l.Username).String()
		if match != nil {
			if m := match.FindStringSubmatch(username); m != nil {
				username = m[1]
			} else {
				username = ""
			}
		}
		username = strings.TrimSpace(username)
		if username == "" {
			out.Skipped++
			return true
		}
		a := Account{Username: username, Live: l.AllLive}
		if l.Name != "" {
			a.Name = strings.TrimSpace(item.Get(l.Name).String())
		}
		if l.Avatar != "" {
			a.Avatar = httpsURL(item.Get(l.Avatar).String())
		}
		if l.Live != "" && truthy(item.Get(l.Live)) {
			a.Live = true
		}
		out.Accounts = append(out.Accounts, a)
		return true
	}
	if items.IsArray() || items.IsObject() { // an empty list can be null
		items.ForEach(each)
	}

	switch cursor := l.cursor(root); {
	case entries > 0 && l.paged() && (l.More == "" || truthy(root.Get(l.More))) &&
		(l.Next == "" || (cursor != "" && cursor != pos.Cursor)):
		out.Next = position{List: pos.List, Page: pos.Page + 1, Cursor: cursor}.encode()
	case pos.List+1 < lists:
		out.Next = position{List: pos.List + 1}.encode()
	}
	return out, nil
}

// cursor is the {cursor} of the page after an answer.
func (l *List) cursor(root gjson.Result) string {
	if l.Next == "" {
		return ""
	}
	return root.Get(l.Next).String()
}

// truthy reads a flag a site may write as a bool, a number or a string.
func truthy(v gjson.Result) bool {
	switch v.Type {
	case gjson.True:
		return true
	case gjson.Number:
		return v.Num != 0
	case gjson.String:
		return v.Str != "" && v.Str != "0" && !strings.EqualFold(v.Str, "false") && !strings.EqualFold(v.Str, "n")
	case gjson.JSON:
		return !v.IsArray() || len(v.Array()) > 0
	}
	return false
}

// httpsURL is raw if it is a secure address, given a scheme when it lacks one.
func httpsURL(raw string) string {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	if u, err := url.Parse(raw); err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return raw
}
