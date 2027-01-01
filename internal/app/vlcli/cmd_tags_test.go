package vlcli

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

func TestStreamerAndTags(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		want  streamer.StreamerRef
		tags  []string
		error string
	}{
		{args: []string{"https://www.twitch.tv/tenz", "Valorant", "FPS"},
			want: streamer.StreamerRef{URL: "https://www.twitch.tv/tenz"}, tags: []string{"Valorant", "FPS"}},
		{args: []string{"twitch", "tenz", "Just Chatting"},
			want: streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "tenz"}},
			tags: []string{"Just Chatting"}},
		// Only the first argument decides the form.
		{args: []string{"twitch", "tenz", "v1.0/beta"},
			want: streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "tenz"}},
			tags: []string{"v1.0/beta"}},
		{args: []string{"twitch", "tenz"}, error: "missing tag"},
		{args: []string{"https://www.twitch.tv/tenz"}, error: "missing tag"},
		{args: []string{"twitch"}, error: "missing username"},
		{args: nil, error: "missing streamer"},
	} {
		id, tags, err := streamerAndTags(tc.args, "streamer tag")
		if tc.error != "" {
			if err == nil || !strings.Contains(err.Error(), tc.error) {
				t.Errorf("%q: err = %v, want %q", tc.args, err, tc.error)
			}
			continue
		}
		if err != nil || id != tc.want || !reflect.DeepEqual(tags, tc.tags) {
			t.Errorf("%q = %+v %q %v; want %+v %q", tc.args, id, tags, err, tc.want, tc.tags)
		}
	}
}

func TestTagFilter(t *testing.T) {
	ix := newTagIndex([]vlconfig.Tag{
		{Name: "FPS", Streamers: []streamer.StreamerKey{{Platform: "twitch", Username: "tenz"}}},
		{Name: "Just Chatting", Streamers: []streamer.StreamerKey{
			{Platform: "twitch", Username: "tenz"}, {Platform: "kick", Username: "bob"}}},
	})
	if got := ix.of("Twitch", "TenZ"); !reflect.DeepEqual(got, []string{"FPS", "Just Chatting"}) {
		t.Errorf("of(tenz) = %v", got)
	}

	rows := map[string][]string{
		"tenz": ix.of("twitch", "tenz"),
		"bob":  ix.of("kick", "bob"),
		"amy":  ix.of("twitch", "amy"),
	}
	kept := func(f *tagFilter) []string {
		var out []string
		for _, name := range []string{"amy", "bob", "tenz"} {
			if f.keep(rows[name]) {
				out = append(out, name)
			}
		}
		return out
	}
	for _, tc := range []struct {
		names    []string
		untagged bool
		want     []string
	}{
		{names: []string{"fps"}, want: []string{"tenz"}},
		{names: []string{"  just   chatting "}, want: []string{"bob", "tenz"}},
		{names: []string{"FPS", "Just Chatting"}, want: []string{"bob", "tenz"}},
		{untagged: true, want: []string{"amy"}},
		{names: []string{"FPS"}, untagged: true, want: []string{"amy", "tenz"}},
	} {
		f, err := tagFilterFor(tc.names, tc.untagged, ix)
		if err != nil {
			t.Fatalf("%q: %v", tc.names, err)
		}
		if got := kept(f); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q untagged=%v kept %v, want %v", tc.names, tc.untagged, got, tc.want)
		}
	}

	if f, err := tagFilterFor(nil, false, ix); f != nil || err != nil {
		t.Errorf("no flags = %v, %v; want no filter", f, err)
	}
	if _, err := tagFilterFor([]string{"FPSS"}, false, ix); err == nil || !strings.Contains(err.Error(), `no tag named "FPSS"`) {
		t.Errorf("unknown tag: err = %v", err)
	}
	if _, err := tagFilterFor([]string{"FPS"}, false, nil); !errors.Is(err, errTagsUnsupported) {
		t.Errorf("older daemon: err = %v", err)
	}
}
