package follows

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// Version is the newest recipe format this build reads.
const Version = 1

// A Recipe says how to read the accounts a signed-in user follows on one
// platform. The service supplies it with the platform list, so a site that
// changes its API needs no recorder release.
//
// A recipe is a description, not code, and it is bounded here: it can only name
// GET and POST requests to the hosts the platform's embedded login descriptor
// already allows its cookies on.
type Recipe struct {
	// Version is the oldest format version that reads the recipe.
	Version int `json:"v"`
	// Browser makes the requests from the platform's signed-in page in the
	// desktop app, for a site whose own scripts sign them.
	Browser bool `json:"browser,omitempty"`
	// Lists are read one after the other. A site that keeps the accounts on air
	// apart from the rest has two.
	Lists []List `json:"lists"`
}

// A List is one paged list of accounts. Items and the fields below it are gjson
// paths: Items into the answer, the rest into one item, except for Next, More
// and SignedIn, which are read from the answer.
//
// URL and Body may hold {cursor}, {page}, {offset} and {cookie:NAME}, which are
// filled in for each page.
type List struct {
	Method  string            `json:"method,omitempty"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	// FirstPage is what {page} starts at; PageSize is what each page adds to
	// {offset}.
	FirstPage int `json:"first_page,omitempty"`
	PageSize  int `json:"page_size,omitempty"`

	Items    string `json:"items"`
	Username string `json:"username"`
	// UsernameMatch is a regular expression whose first group is the username,
	// for an item that only holds it as part of something else (a link).
	UsernameMatch string `json:"username_match,omitempty"`
	Name          string `json:"name,omitempty"`
	Avatar        string `json:"avatar,omitempty"`
	// Live is truthy for an account on air. AllLive says so of the whole list.
	Live    string `json:"live,omitempty"`
	AllLive bool   `json:"all_live,omitempty"`

	// Next holds the {cursor} of the page after this one. More, when set, is
	// falsy on the last page.
	Next string `json:"next,omitempty"`
	More string `json:"more,omitempty"`
	// SignedIn is truthy when the site answered the login, for one that gives a
	// signed-out visitor an empty list. Without it, an answer with no Items is
	// taken as signed out.
	SignedIn string `json:"signed_in,omitempty"`
}

var (
	placeholder = regexp.MustCompile(`\{(cursor|page|offset|cookie:[^{}]+)\}`)
	methods     = map[string]bool{http.MethodGet: true, http.MethodPost: true}
)

// recipeFor returns a platform's recipe, or ErrNotSupported when it has none
// this build can use.
func recipeFor(platform string) (*Recipe, error) {
	for _, p := range vlconfig.Platforms() {
		if p.Name == platform {
			return parse(p)
		}
	}
	return nil, ErrNotSupported
}

// Supported reports whether a platform's follow list can be read by this build,
// given a login.
func Supported(p vlconfig.Platform) bool {
	_, err := parse(p)
	return err == nil
}

func parse(p vlconfig.Platform) (*Recipe, error) {
	if len(p.Follows) == 0 || p.Login == nil {
		return nil, ErrNotSupported
	}
	var r Recipe
	if err := json.Unmarshal(p.Follows, &r); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotSupported, err)
	}
	if err := r.validate(p.Login.AllowsHost); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotSupported, err)
	}
	return &r, nil
}

func (r *Recipe) validate(allows func(host string) bool) error {
	if r.Version < 1 || r.Version > Version {
		return fmt.Errorf("format version %d", r.Version)
	}
	if len(r.Lists) == 0 {
		return errors.New("no lists")
	}
	for i := range r.Lists {
		if err := r.Lists[i].validate(allows); err != nil {
			return fmt.Errorf("list %d: %w", i, err)
		}
	}
	return nil
}

func (l *List) validate(allows func(host string) bool) error {
	if l.Items == "" || l.Username == "" {
		return errors.New("names no items or no username")
	}
	if !methods[l.method()] {
		return fmt.Errorf("method %s", l.Method)
	}
	// The host is checked on the template, so nothing filled in can move it.
	u, err := url.Parse(placeholder.ReplaceAllString(l.URL, "0"))
	if err != nil {
		return errors.New("invalid URL")
	}
	if u.Scheme != "https" || !allows(u.Host) || strings.Contains(hostPart(l.URL), "{") {
		return errors.New("a host outside the platform's login")
	}
	if l.UsernameMatch != "" {
		re, err := regexp.Compile(l.UsernameMatch)
		if err != nil {
			return err
		}
		if re.NumSubexp() < 1 {
			return errors.New("username_match has no group")
		}
	}
	return nil
}

func (l *List) method() string {
	if l.Method == "" {
		return http.MethodGet
	}
	return l.Method
}

// paged reports whether asking again can bring anything new.
func (l *List) paged() bool {
	return l.Next != "" || strings.Contains(l.URL+l.Body, "{page}") || strings.Contains(l.URL+l.Body, "{offset}")
}

// hostPart is everything of a URL before its path.
func hostPart(raw string) string {
	_, rest, _ := strings.Cut(raw, "://")
	host, _, _ := strings.Cut(rest, "/")
	return host
}
