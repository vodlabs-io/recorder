package vlconfig

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/knadh/koanf/v2"
	"github.com/vodlabs-io/recorder/internal/streamer"
)

// tagsKey names the top-level [[tags]] tables of streamers.toml.
const tagsKey = "tags"

// Keys of a [[tags]] table that are not a platform's username list.
const (
	tagNameKey  = "name"
	tagColorKey = "color"
)

// MaxTagNameLen is the longest Tag name, in characters, that can be created.
const MaxTagNameLen = 40

// TagColors are the colors a Tag can be given besides the default, gray. Red
// and amber are left out: the app uses them for recording and attention.
var TagColors = []string{"blue", "cyan", "teal", "green", "indigo", "violet", "pink"}

// Kinds of Tag request the file refuses, for errors.Is.
var (
	ErrTagNotFound = errors.New("tag not found")
	ErrTagExists   = errors.New("tag exists")
	ErrTagInvalid  = errors.New("invalid tag")
)

// tagError is a refused Tag request, worded for the user.
type tagError struct {
	kind error
	msg  string
}

func (e *tagError) Error() string { return e.msg }
func (e *tagError) Unwrap() error { return e.kind }

func tagErrorf(kind error, format string, args ...any) error {
	return &tagError{kind: kind, msg: fmt.Sprintf(format, args...)}
}

// Tag is one Tag and the Streamers that carry it.
type Tag struct {
	Name      string                 `json:"name"`
	Color     string                 `json:"color,omitempty"`
	Streamers []streamer.StreamerKey `json:"streamers"`
}

// tag is one [[tags]] table.
type tag struct {
	name  string
	color string
	// usernames by platform, canonical, in the order they were added.
	usernames map[string][]string
	// uRLs are kept as written but tag nothing: a Tag names resolved Streamers.
	uRLs []string
}

// NormalizeTagName trims name and collapses its inner whitespace, then checks
// that a Tag may be created with it: 1 to MaxTagNameLen characters, with no
// comma and no control character. Names already in the file are exempt, so a
// hand-written one keeps working.
func NormalizeTagName(name string) (string, error) {
	name = foldSpace(name)
	switch {
	case name == "":
		return "", tagErrorf(ErrTagInvalid, "A tag needs a name.")
	case utf8.RuneCountInString(name) > MaxTagNameLen:
		return "", tagErrorf(ErrTagInvalid, "A tag name can be at most %d characters.", MaxTagNameLen)
	case strings.ContainsRune(name, ','):
		return "", tagErrorf(ErrTagInvalid, "A tag name can't contain a comma.")
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "", tagErrorf(ErrTagInvalid, "A tag name can't contain control characters.")
	}
	return name, nil
}

// NormalizeTagColor returns the stored form of a color: "" for gray, else one
// of TagColors.
func NormalizeTagColor(color string) (string, error) {
	color = strings.ToLower(strings.TrimSpace(color))
	switch {
	case color == "" || color == "gray" || color == "grey":
		return "", nil
	case slices.Contains(TagColors, color):
		return color, nil
	}
	return "", tagErrorf(ErrTagInvalid, "Unknown color %q: use gray, %s.", color, strings.Join(TagColors, ", "))
}

// foldSpace trims s and collapses each run of whitespace to one space.
func foldSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// SameTagName reports whether two names name the same Tag: equal ignoring case
// and runs of whitespace.
func SameTagName(a, b string) bool {
	return strings.EqualFold(foldSpace(a), foldSpace(b))
}

func indexTag(tags []tag, name string) int {
	return slices.IndexFunc(tags, func(t tag) bool { return SameTagName(t.name, name) })
}

// sortTags orders tags by name ignoring case, the order they are shown and
// written in.
func sortTags(tags []tag) {
	slices.SortStableFunc(tags, func(a, b tag) int {
		if c := strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
}

// validPlatformKey reports whether p can be written as a [[tags]] key and read
// back: lowercase letters, digits, '-' and '_'. A dot would read back as a
// nested table.
func validPlatformKey(p string) bool {
	return p != "" && strings.IndexFunc(p, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) < 0
}

func canonicalKey(k streamer.StreamerKey) streamer.StreamerKey {
	return streamer.StreamerRef{StreamerKey: k}.Canonical().StreamerKey
}

func (t tag) has(k streamer.StreamerKey) bool {
	return slices.Contains(t.usernames[k.Platform], k.Username)
}

// add tags k, which must be canonical. Reports whether it was new.
func (t *tag) add(k streamer.StreamerKey) bool {
	if !k.Valid() || t.has(k) {
		return false
	}
	if t.usernames == nil {
		t.usernames = map[string][]string{}
	}
	t.usernames[k.Platform] = append(t.usernames[k.Platform], k.Username)
	return true
}

// remove untags k, which must be canonical. Reports whether it was tagged.
func (t *tag) remove(k streamer.StreamerKey) bool {
	users := t.usernames[k.Platform]
	i := slices.Index(users, k.Username)
	if i < 0 {
		return false
	}
	users = slices.Delete(users, i, i+1)
	if len(users) == 0 {
		delete(t.usernames, k.Platform)
	} else {
		t.usernames[k.Platform] = users
	}
	return true
}

// members returns the tagged Streamers, sorted by platform then username.
func (t tag) members() []streamer.StreamerKey {
	out := []streamer.StreamerKey{}
	for _, p := range slices.Sorted(maps.Keys(t.usernames)) {
		for _, u := range slices.Sorted(slices.Values(t.usernames[p])) {
			out = append(out, streamer.StreamerKey{Platform: p, Username: u})
		}
	}
	return out
}

func (t tag) count() int {
	n := 0
	for _, users := range t.usernames {
		n += len(users)
	}
	return n
}

// merge folds o into t. t keeps its name, and its color unless it has none.
func (t *tag) merge(o tag) {
	for _, k := range o.members() {
		t.add(k)
	}
	for _, u := range o.uRLs {
		if !slices.Contains(t.uRLs, u) {
			t.uRLs = append(t.uRLs, u)
		}
	}
	if t.color == "" {
		t.color = o.color
	}
}

func (t tag) view() Tag {
	return Tag{Name: t.name, Color: t.color, Streamers: t.members()}
}

// toKVs encodes the table as ordered TOML pairs: name, color, urls, then the
// platform username lists.
func (t tag) toKVs() []tomlKV {
	kvs := []tomlKV{{tagNameKey, t.name}}
	if t.color != "" {
		kvs = append(kvs, tomlKV{tagColorKey, t.color})
	}
	if len(t.uRLs) > 0 {
		kvs = append(kvs, tomlKV{urlsKey, t.uRLs})
	}
	for _, p := range platformKeyOrder(t.usernames) {
		kvs = append(kvs, tomlKV{p, t.usernames[p]})
	}
	return kvs
}

// loadTags reads the [[tags]] tables as written. Tables whose names match
// ignoring case merge into the first, a table without a name is skipped, and a
// name or color the app wouldn't create still loads.
func loadTags(k *koanf.Koanf) []tag {
	var tags []tag
	for _, tk := range k.Slices(tagsKey) {
		t := parseTag(tk)
		if t.name == "" {
			slog.Warn("Ignoring a [[tags]] table without a name in streamers.toml")
			continue
		}
		if len(t.uRLs) > 0 {
			slog.Warn("A [[tags]] table in streamers.toml lists urls, which tag nothing; list platform usernames instead")
		}
		if i := indexTag(tags, t.name); i >= 0 {
			tags[i].merge(t)
			continue
		}
		tags = append(tags, t)
	}
	sortTags(tags)
	return tags
}

func parseTag(tk *koanf.Koanf) tag {
	t := tag{
		name:      strings.TrimSpace(scalarString(tk.Get(tagNameKey))),
		color:     strings.TrimSpace(scalarString(tk.Get(tagColorKey))),
		usernames: map[string][]string{},
	}
	for _, p := range tableKeys(tk.Raw()) {
		if p == tagNameKey || p == tagColorKey || p == urlsKey {
			continue
		}
		users, ok := stringSliceValue(tk.Get(p))
		if !ok {
			continue
		}
		for _, u := range users {
			t.add(canonicalKey(streamer.StreamerKey{Platform: p, Username: u}))
		}
	}
	if urls, ok := stringSliceValue(tk.Get(urlsKey)); ok {
		t.uRLs = slices.DeleteFunc(urls, func(u string) bool { return u == "" })
	}
	return t
}

// scalarString renders a TOML scalar as text, so a name written as a number
// still loads. Anything else reads as empty.
func scalarString(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case int64, float64, bool:
		return fmt.Sprint(v)
	}
	return ""
}

// Tags returns every Tag, sorted by name, with the Streamers that carry it.
func (sf *StreamersFile) Tags() []Tag {
	sf.mu.RLock()
	defer sf.mu.RUnlock()
	out := make([]Tag, 0, len(sf.tags))
	for _, t := range sf.tags {
		out = append(out, t.view())
	}
	return out
}

// TagsFor returns the names of the Tags key carries, sorted.
func (sf *StreamersFile) TagsFor(key streamer.StreamerKey) []string {
	sf.mu.RLock()
	defer sf.mu.RUnlock()
	key = canonicalKey(key)
	var out []string
	for _, t := range sf.tags {
		if t.has(key) {
			out = append(out, t.name)
		}
	}
	return out
}

// AssignTags gives every Streamer in keys the Tags named in add, creating any
// that don't exist yet, and takes off the ones named in remove. Everything is
// checked before anything changes, so a refused request leaves the file as it
// was. Tagging a Streamer never adds it to the recording list.
func (sf *StreamersFile) AssignTags(keys []streamer.StreamerKey, add, remove []string) error {
	sf.mu.Lock()
	defer sf.mu.Unlock()

	canon := make([]streamer.StreamerKey, 0, len(keys))
	for _, k := range keys {
		k = canonicalKey(k)
		if !k.Valid() || !validPlatformKey(k.Platform) {
			return tagErrorf(ErrTagInvalid, "A tag goes on a platform and username.")
		}
		canon = append(canon, k)
	}
	var create []string
	for _, name := range add {
		if indexTag(sf.tags, name) >= 0 {
			continue
		}
		n, err := NormalizeTagName(name)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(create, func(c string) bool { return SameTagName(c, n) }) {
			create = append(create, n)
		}
	}
	for _, name := range remove {
		if indexTag(sf.tags, name) < 0 {
			return tagErrorf(ErrTagNotFound, "There's no tag named %q.", foldSpace(name))
		}
	}

	for _, n := range create {
		sf.tags = append(sf.tags, tag{name: n})
	}
	for _, name := range add {
		i := indexTag(sf.tags, name)
		for _, k := range canon {
			sf.tags[i].add(k)
		}
	}
	for _, name := range remove {
		i := indexTag(sf.tags, name)
		for _, k := range canon {
			sf.tags[i].remove(k)
		}
	}
	sortTags(sf.tags)
	return nil
}

// CreateTag adds a Tag that no Streamer carries yet, and returns its name as
// stored.
func (sf *StreamersFile) CreateTag(name, color string) (string, error) {
	n, err := NormalizeTagName(name)
	if err != nil {
		return "", err
	}
	c, err := NormalizeTagColor(color)
	if err != nil {
		return "", err
	}
	sf.mu.Lock()
	defer sf.mu.Unlock()
	if i := indexTag(sf.tags, n); i >= 0 {
		return "", tagErrorf(ErrTagExists, "A tag named %q already exists.", sf.tags[i].name)
	}
	sf.tags = append(sf.tags, tag{name: n, color: c})
	sortTags(sf.tags)
	return n, nil
}

// RenameTag renames the Tag called name to newName and returns the name that
// survives. When newName is another Tag's, the two merge into that one, its
// name and color kept, but only if merge is set: otherwise ErrTagExists, so
// the caller can ask first. merged reports a merge.
func (sf *StreamersFile) RenameTag(name, newName string, merge bool) (result string, merged bool, err error) {
	n, err := NormalizeTagName(newName)
	if err != nil {
		return "", false, err
	}
	sf.mu.Lock()
	defer sf.mu.Unlock()
	from := indexTag(sf.tags, name)
	if from < 0 {
		return "", false, tagErrorf(ErrTagNotFound, "There's no tag named %q.", foldSpace(name))
	}
	to := indexTag(sf.tags, n)
	if to < 0 || to == from {
		// A new name, or the same one with its case or spacing changed.
		sf.tags[from].name = n
		sortTags(sf.tags)
		return n, false, nil
	}
	if !merge {
		return "", false, tagErrorf(ErrTagExists, "A tag named %q already exists.", sf.tags[to].name)
	}
	sf.tags[to].merge(sf.tags[from])
	result = sf.tags[to].name
	sf.tags = slices.Delete(sf.tags, from, from+1)
	sortTags(sf.tags)
	return result, true, nil
}

// DeleteTag removes the Tag called name from every Streamer and returns how
// many carried it.
func (sf *StreamersFile) DeleteTag(name string) (int, error) {
	sf.mu.Lock()
	defer sf.mu.Unlock()
	i := indexTag(sf.tags, name)
	if i < 0 {
		return 0, tagErrorf(ErrTagNotFound, "There's no tag named %q.", foldSpace(name))
	}
	n := sf.tags[i].count()
	sf.tags = slices.Delete(sf.tags, i, i+1)
	return n, nil
}

// SetTagColor sets the color of the Tag called name. "" or "gray" is the
// default.
func (sf *StreamersFile) SetTagColor(name, color string) error {
	c, err := NormalizeTagColor(color)
	if err != nil {
		return err
	}
	sf.mu.Lock()
	defer sf.mu.Unlock()
	i := indexTag(sf.tags, name)
	if i < 0 {
		return tagErrorf(ErrTagNotFound, "There's no tag named %q.", foldSpace(name))
	}
	sf.tags[i].color = c
	return nil
}
