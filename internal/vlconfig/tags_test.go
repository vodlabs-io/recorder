package vlconfig

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/streamer"
)

func skey(platform, username string) streamer.StreamerKey {
	return streamer.StreamerKey{Platform: platform, Username: username}
}

// tagNames returns the names of sf's Tags, in order.
func tagNames(sf *StreamersFile) []string {
	var out []string
	for _, t := range sf.Tags() {
		out = append(out, t.Name)
	}
	return out
}

// tagByName returns the Tag called name, failing the test if there is none.
func tagByName(t *testing.T, sf *StreamersFile, name string) Tag {
	t.Helper()
	for _, tg := range sf.Tags() {
		if tg.Name == name {
			return tg
		}
	}
	t.Fatalf("no tag %q in %v", name, tagNames(sf))
	return Tag{}
}

// reload writes sf and loads the result into a fresh StreamersFile.
func reload(t *testing.T, sf *StreamersFile) *StreamersFile {
	t.Helper()
	if err := sf.Write(); err != nil {
		t.Fatalf("Write: %v", err)
	}
	out, err := NewStreamersFile(sf.path)
	if err != nil {
		t.Fatalf("NewStreamersFile: %v", err)
	}
	return out
}

func TestTags_Load(t *testing.T) {
	sf := loadFile(t, `
[streamers]
twitch = ["tenz"]

[[tags]]
name = "Valorant"
color = "blue"
twitch = ["TenZ", "shroud"]
kick = ["foo"]

[[tags]]
name = "Empty"
`)
	got := sf.Tags()
	want := []Tag{
		{Name: "Empty", Streamers: []streamer.StreamerKey{}},
		{Name: "Valorant", Color: "blue", Streamers: []streamer.StreamerKey{
			skey("kick", "foo"), skey("twitch", "shroud"), skey("twitch", "tenz"),
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Tags() = %+v\nwant %+v", got, want)
	}
	if got := sf.TagsFor(skey("twitch", "TENZ")); !reflect.DeepEqual(got, []string{"Valorant"}) {
		t.Errorf("TagsFor(tenz) = %v", got)
	}
	if got := sf.TagsFor(skey("twitch", "nobody")); len(got) != 0 {
		t.Errorf("TagsFor(nobody) = %v, want none", got)
	}
}

// Listing a Streamer under a tag never adds it to the recording list.
func TestTags_MembersNeverSubscribe(t *testing.T) {
	sf := loadFile(t, `
[streamers]
twitch = ["tenz"]

[[tags]]
name = "Valorant"
twitch = ["tenz", "shroud"]
`)
	if got, want := idStrings(sf.AllIDs()), []string{"twitch.tenz"}; !reflect.DeepEqual(got, want) {
		t.Errorf("AllIDs = %v, want %v", got, want)
	}
}

func TestTags_LoadIsLenient(t *testing.T) {
	sf := loadFile(t, `
[[tags]]
name = "valorant"
twitch = ["a"]

[[tags]]
name = "  Valorant "
color = "blue"
twitch = ["b"]

[[tags]]
color = "pink"
twitch = ["c"]

[[tags]]
name = "a, b"
color = "mauve"
urls = ["https://example.com/x"]

[[tags]]
name = "this name is far longer than forty characters allows"

[[tags]]
name = 2024
`)
	if got, want := tagNames(sf), []string{"2024", "a, b", "this name is far longer than forty characters allows", "valorant"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("names = %q, want %q", got, want)
	}
	// Merged into the first spelling, which had no color, so the second's applies.
	v := tagByName(t, sf, "valorant")
	if v.Color != "blue" || len(v.Streamers) != 2 {
		t.Errorf("merged valorant = %+v", v)
	}
	if c := tagByName(t, sf, "a, b").Color; c != "mauve" {
		t.Errorf("unknown color = %q, want it kept", c)
	}

	// Nothing typed by hand is lost on the next write.
	again := reload(t, sf)
	if !reflect.DeepEqual(again.Tags(), sf.Tags()) {
		t.Errorf("after write:\n%+v\nwant\n%+v", again.Tags(), sf.Tags())
	}
	data, err := os.ReadFile(sf.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`color = 'mauve'`, `'https://example.com/x'`} {
		if !strings.Contains(string(data), s) {
			t.Errorf("written file lacks %s:\n%s", s, data)
		}
	}
}

func TestTags_WriteShape(t *testing.T) {
	sf := loadFile(t, `
[[tags]]
name = "b"
twitch = ["z", "y"]

[[rules]]
twitch = ["x"]
record = false

[[tags]]
name = "A"
color = "teal"
kick = ["k"]
twitch = ["t"]
`)
	if err := sf.Write(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(sf.path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	rules := strings.Index(got, "[[rules]]")
	a := strings.Index(got, "name = 'A'")
	b := strings.Index(got, "name = 'b'")
	if rules < 0 || a < rules || b < a {
		t.Errorf("want [[rules]], then tag A, then tag b:\n%s", got)
	}
	tagA := got[a:b]
	if !(strings.Index(tagA, "color") < strings.Index(tagA, "twitch")) {
		t.Errorf("want color before the username lists:\n%s", tagA)
	}
	if !strings.Contains(got[b:], "'z',\n  'y'") {
		t.Errorf("want members kept in the order added:\n%s", got[b:])
	}
}

// Removing Streamers, purging one-shots, resolving URLs and merging rules leave
// Tags alone.
func TestTags_SurviveStreamerChanges(t *testing.T) {
	const file = `
[streamers]
twitch = ["tenz", "shroud"]
urls = ["https://www.tiktok.com/@bob/live"]

[[rules]]
twitch = ["tenz"]
monitor = false

[[rules]]
twitch = ["shroud"]
monitor = false

[[tags]]
name = "Valorant"
twitch = ["tenz", "shroud"]
`
	want := []Tag{{Name: "Valorant", Streamers: []streamer.StreamerKey{skey("twitch", "shroud"), skey("twitch", "tenz")}}}
	for name, change := range map[string]func(*StreamersFile){
		"RemoveID":      func(sf *StreamersFile) { sf.RemoveID(keyID("twitch", "shroud")) },
		"RemoveAll":     func(sf *StreamersFile) { sf.RemoveAll() },
		"PurgeOneShots": func(sf *StreamersFile) { sf.PurgeOneShots() },
		// Write merges the two rules above.
		"consolidateRules": func(*StreamersFile) {},
		"Normalize": func(sf *StreamersFile) {
			sf.Normalize(streamer.StreamerRefs{{URL: "https://www.tiktok.com/@bob/live", StreamerKey: skey("tiktok", "bob")}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			sf := loadFile(t, file)
			change(sf)
			if got := reload(t, sf).Tags(); !reflect.DeepEqual(got, want) {
				t.Errorf("Tags = %+v, want %+v", got, want)
			}
		})
	}
}

func TestAssignTags(t *testing.T) {
	sf := loadFile(t, `
[[tags]]
name = "Valorant"
twitch = ["tenz"]
`)
	keys := []streamer.StreamerKey{skey("twitch", "Shroud"), skey("kick", "foo")}
	if err := sf.AssignTags(keys, []string{"valorant", "  Just   Chatting ", "just chatting"}, nil); err != nil {
		t.Fatalf("AssignTags: %v", err)
	}
	if got, want := tagNames(sf), []string{"Just Chatting", "Valorant"}; !reflect.DeepEqual(got, want) {
		t.Errorf("names = %q, want %q", got, want)
	}
	if got := tagByName(t, sf, "Valorant").Streamers; len(got) != 3 {
		t.Errorf("Valorant = %v, want 3 Streamers", got)
	}
	if got := sf.TagsFor(skey("twitch", "shroud")); !reflect.DeepEqual(got, []string{"Just Chatting", "Valorant"}) {
		t.Errorf("TagsFor(shroud) = %v", got)
	}

	if err := sf.AssignTags(keys[:1], nil, []string{"VALORANT"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got := sf.TagsFor(skey("twitch", "shroud")); !reflect.DeepEqual(got, []string{"Just Chatting"}) {
		t.Errorf("TagsFor(shroud) after remove = %v", got)
	}
	// A Tag outlives its last Streamer.
	if err := sf.AssignTags(keys, nil, []string{"Just Chatting"}); err != nil {
		t.Fatal(err)
	}
	if tg := tagByName(t, sf, "Just Chatting"); len(tg.Streamers) != 0 {
		t.Errorf("Just Chatting = %+v, want no Streamers", tg)
	}
}

// A refused request changes nothing.
func TestAssignTags_Refused(t *testing.T) {
	for name, tc := range map[string]struct {
		keys        []streamer.StreamerKey
		add, remove []string
		want        error
	}{
		"comma":           {[]streamer.StreamerKey{skey("twitch", "a")}, []string{"ok", "a,b"}, nil, ErrTagInvalid},
		"empty name":      {[]streamer.StreamerKey{skey("twitch", "a")}, []string{"   "}, nil, ErrTagInvalid},
		"no username":     {[]streamer.StreamerKey{skey("twitch", "")}, []string{"ok"}, nil, ErrTagInvalid},
		"dotted platform": {[]streamer.StreamerKey{skey("a.b", "c")}, []string{"ok"}, nil, ErrTagInvalid},
		"unknown tag":     {[]streamer.StreamerKey{skey("twitch", "a")}, []string{"ok"}, []string{"nope"}, ErrTagNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			sf := loadFile(t, `
[[tags]]
name = "Valorant"
`)
			before := sf.Tags()
			err := sf.AssignTags(tc.keys, tc.add, tc.remove)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if !reflect.DeepEqual(sf.Tags(), before) {
				t.Errorf("Tags changed to %+v", sf.Tags())
			}
		})
	}
}

func TestCreateTag(t *testing.T) {
	sf := loadFile(t, `
[[tags]]
name = "Valorant"
`)
	name, err := sf.CreateTag(" New  tag ", "GREY")
	if err != nil || name != "New tag" {
		t.Fatalf("CreateTag = %q, %v", name, err)
	}
	if tg := tagByName(t, sf, "New tag"); tg.Color != "" || len(tg.Streamers) != 0 {
		t.Errorf("created %+v", tg)
	}
	if _, err := sf.CreateTag("valorant", ""); !errors.Is(err, ErrTagExists) {
		t.Errorf("duplicate: err = %v, want ErrTagExists", err)
	}
	if _, err := sf.CreateTag("Red one", "red"); !errors.Is(err, ErrTagInvalid) {
		t.Errorf("red: err = %v, want ErrTagInvalid", err)
	}
}

func TestRenameTag(t *testing.T) {
	const file = `
[[tags]]
name = "Valorant"
color = "blue"
twitch = ["a", "b"]

[[tags]]
name = "FPS"
twitch = ["b", "c"]
`
	t.Run("new name", func(t *testing.T) {
		sf := loadFile(t, file)
		got, merged, err := sf.RenameTag("valorant", "Valo", false)
		if err != nil || got != "Valo" || merged {
			t.Fatalf("RenameTag = %q, %v, %v", got, merged, err)
		}
		if tg := tagByName(t, sf, "Valo"); tg.Color != "blue" || len(tg.Streamers) != 2 {
			t.Errorf("renamed %+v", tg)
		}
	})
	t.Run("case only", func(t *testing.T) {
		sf := loadFile(t, file)
		if got, _, err := sf.RenameTag("Valorant", "VALORANT", false); err != nil || got != "VALORANT" {
			t.Fatalf("RenameTag = %q, %v", got, err)
		}
	})
	t.Run("onto another asks first", func(t *testing.T) {
		sf := loadFile(t, file)
		if _, _, err := sf.RenameTag("Valorant", "fps", false); !errors.Is(err, ErrTagExists) {
			t.Fatalf("err = %v, want ErrTagExists", err)
		}
		if len(sf.Tags()) != 2 {
			t.Errorf("tags changed: %+v", sf.Tags())
		}
	})
	t.Run("merge", func(t *testing.T) {
		sf := loadFile(t, file)
		got, merged, err := sf.RenameTag("Valorant", "fps", true)
		if err != nil || got != "FPS" || !merged {
			t.Fatalf("RenameTag = %q, %v, %v", got, merged, err)
		}
		want := []Tag{{Name: "FPS", Color: "blue", Streamers: []streamer.StreamerKey{
			skey("twitch", "a"), skey("twitch", "b"), skey("twitch", "c"),
		}}}
		if !reflect.DeepEqual(sf.Tags(), want) {
			t.Errorf("Tags = %+v, want %+v", sf.Tags(), want)
		}
	})
	t.Run("missing", func(t *testing.T) {
		sf := loadFile(t, file)
		if _, _, err := sf.RenameTag("nope", "x", false); !errors.Is(err, ErrTagNotFound) {
			t.Errorf("err = %v, want ErrTagNotFound", err)
		}
	})
}

func TestDeleteTag(t *testing.T) {
	sf := loadFile(t, `
[streamers]
twitch = ["a"]

[[tags]]
name = "Valorant"
twitch = ["a", "b"]
`)
	n, err := sf.DeleteTag("VALORANT")
	if err != nil || n != 2 {
		t.Fatalf("DeleteTag = %d, %v", n, err)
	}
	again := reload(t, sf)
	if len(again.Tags()) != 0 || len(again.AllIDs()) != 1 {
		t.Errorf("after delete: tags %+v, streamers %v", again.Tags(), again.AllIDs())
	}
	if _, err := sf.DeleteTag("Valorant"); !errors.Is(err, ErrTagNotFound) {
		t.Errorf("err = %v, want ErrTagNotFound", err)
	}
}

func TestSetTagColor(t *testing.T) {
	sf := loadFile(t, `
[[tags]]
name = "Valorant"
color = "blue"
`)
	if err := sf.SetTagColor("valorant", "Pink"); err != nil {
		t.Fatal(err)
	}
	if c := tagByName(t, sf, "Valorant").Color; c != "pink" {
		t.Errorf("color = %q, want pink", c)
	}
	if err := sf.SetTagColor("Valorant", "gray"); err != nil {
		t.Fatal(err)
	}
	if c := tagByName(t, sf, "Valorant").Color; c != "" {
		t.Errorf("color = %q, want gray (empty)", c)
	}
	if err := sf.SetTagColor("Valorant", "amber"); !errors.Is(err, ErrTagInvalid) {
		t.Errorf("amber: err = %v, want ErrTagInvalid", err)
	}
	if err := sf.SetTagColor("nope", "blue"); !errors.Is(err, ErrTagNotFound) {
		t.Errorf("missing: err = %v, want ErrTagNotFound", err)
	}
}

func TestNormalizeTagName(t *testing.T) {
	for in, want := range map[string]string{
		"  Just \t Chatting ":              "Just Chatting",
		"🎮 games":                          "🎮 games",
		strings.Repeat("é", MaxTagNameLen): strings.Repeat("é", MaxTagNameLen),
	} {
		if got, err := NormalizeTagName(in); err != nil || got != want {
			t.Errorf("NormalizeTagName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "  ", "a,b", "bell\a", strings.Repeat("x", MaxTagNameLen+1)} {
		if _, err := NormalizeTagName(in); !errors.Is(err, ErrTagInvalid) {
			t.Errorf("NormalizeTagName(%q) err = %v, want ErrTagInvalid", in, err)
		}
	}
}
