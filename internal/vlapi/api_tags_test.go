package vlapi

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

func jsonRequest(t *testing.T, payload any) *fakeRequest {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &fakeRequest{data: b}
}

// replyData decodes a successful reply's data into out, failing on a refusal.
func replyData(t *testing.T, r *fakeRequest, out any) {
	t.Helper()
	var env struct {
		OK    bool            `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Error *Err            `json:"error"`
	}
	if err := json.Unmarshal(r.reply, &env); err != nil {
		t.Fatalf("decode reply %q: %v", r.reply, err)
	}
	if !env.OK {
		t.Fatalf("refused: %+v", env.Error)
	}
	if out != nil {
		if err := json.Unmarshal(env.Data, out); err != nil {
			t.Fatalf("decode data %s: %v", env.Data, err)
		}
	}
}

// refusal returns a refused reply's error code, failing on success.
func refusal(t *testing.T, r *fakeRequest) string {
	t.Helper()
	env := r.envelope(t)
	if env.OK || env.Error == nil {
		t.Fatalf("accepted, want a refusal: %s", r.reply)
	}
	return env.Error.Code
}

func newTagsService(t *testing.T, content string) (*Service, string) {
	t.Helper()
	s, _, path := newAddService(t, func(context.Context, streamer.StreamerRef) (streamer.StreamerRef, error) {
		return streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "resolved"}}, nil
	})
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func listTags(t *testing.T, s *Service) []vlconfig.Tag {
	t.Helper()
	req := jsonRequest(t, struct{}{})
	s.handleTagsList(req)
	var st TagsState
	replyData(t, req, &st)
	return st.Tags
}

func TestTagsAssign(t *testing.T) {
	s, path := newTagsService(t, "[streamers]\ntwitch = [\"tenz\"]\n")

	req := jsonRequest(t, TagsAssignRequest{
		Streamers: []streamer.StreamerRef{
			{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "TenZ"}},
			{URL: "https://www.twitch.tv/somebody"},
		},
		Add: []string{"Valorant"},
	})
	s.handleTagsAssign(req)
	var res TagsAssignResponse
	replyData(t, req, &res)
	wantRes := []StreamerTags{
		{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "tenz"}, Tags: []string{"Valorant"}},
		{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "resolved"}, Tags: []string{"Valorant"}},
	}
	if !reflect.DeepEqual(res.Streamers, wantRes) {
		t.Errorf("reply = %+v, want %+v", res.Streamers, wantRes)
	}
	want := []vlconfig.Tag{{Name: "Valorant", Streamers: []streamer.StreamerKey{
		{Platform: "twitch", Username: "resolved"}, {Platform: "twitch", Username: "tenz"},
	}}}
	if got := listTags(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("tags.list = %+v, want %+v", got, want)
	}

	// Taking off the last Tag answers an empty list, not null.
	req = jsonRequest(t, TagsAssignRequest{
		Streamers: []streamer.StreamerRef{{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "tenz"}}},
		Remove:    []string{"valorant"},
	})
	s.handleTagsAssign(req)
	if !strings.Contains(string(req.reply), `"tags":[]`) {
		t.Errorf("reply = %s, want an empty tags list", req.reply)
	}
	if got := fileContents(t, path); !strings.Contains(got, "[[tags]]") || !strings.Contains(got, "'Valorant'") {
		t.Errorf("streamers.toml lacks the tag:\n%s", got)
	}
	// Tagging subscribes nobody.
	if got := s.streamersFile.AllIDs().Strings(); !reflect.DeepEqual(got, []string{"twitch.tenz"}) {
		t.Errorf("AllIDs = %v", got)
	}
}

func TestTagsAssign_RefusedWritesNothing(t *testing.T) {
	const file = "[[tags]]\nname = \"Valorant\"\n"
	s, path := newTagsService(t, file)
	req := jsonRequest(t, TagsAssignRequest{
		Streamers: []streamer.StreamerRef{{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "a"}}},
		Add:       []string{"Valorant", "a,b"},
	})
	s.handleTagsAssign(req)
	if code := refusal(t, req); code != errInvalidArg.Error() {
		t.Errorf("code = %q, want %q", code, errInvalidArg)
	}
	if got := fileContents(t, path); got != file {
		t.Errorf("file changed:\n%s", got)
	}
}

func TestTagsRename_AsksBeforeMerging(t *testing.T) {
	s, _ := newTagsService(t, `
[[tags]]
name = "Valorant"
twitch = ["a"]

[[tags]]
name = "FPS"
twitch = ["b"]
`)
	req := jsonRequest(t, TagsRenameRequest{Name: "valorant", To: "fps"})
	s.handleTagsRename(req)
	if code := refusal(t, req); code != ErrConflict.Error() {
		t.Errorf("code = %q, want %q", code, ErrConflict)
	}

	req = jsonRequest(t, TagsRenameRequest{Name: "valorant", To: "fps", Merge: true})
	s.handleTagsRename(req)
	var res TagsRenameResponse
	replyData(t, req, &res)
	if res != (TagsRenameResponse{Name: "FPS", Merged: true}) {
		t.Errorf("reply = %+v", res)
	}
	if tags := listTags(t, s); len(tags) != 1 || len(tags[0].Streamers) != 2 {
		t.Errorf("tags = %+v, want one with both Streamers", tags)
	}
}

func TestTagsCreateColorDelete(t *testing.T) {
	s, _ := newTagsService(t, "")

	req := jsonRequest(t, TagsCreateRequest{Name: " Just  Chatting ", Color: "teal"})
	s.handleTagsCreate(req)
	var created TagNameResponse
	replyData(t, req, &created)
	if created.Name != "Just Chatting" {
		t.Errorf("created %q", created.Name)
	}

	req = jsonRequest(t, TagsColorRequest{Name: "just chatting", Color: "red"})
	s.handleTagsColor(req)
	if code := refusal(t, req); code != errInvalidArg.Error() {
		t.Errorf("red: code = %q", code)
	}

	req = jsonRequest(t, TagsColorRequest{Name: "just chatting", Color: "Pink"})
	s.handleTagsColor(req)
	var colored TagNameResponse
	replyData(t, req, &colored)
	if colored.Name != "Just Chatting" {
		t.Errorf("color reply names %q, want the stored name", colored.Name)
	}

	req = jsonRequest(t, TagsDeleteRequest{Name: "JUST CHATTING"})
	s.handleTagsDelete(req)
	var deleted TagsDeleteResponse
	replyData(t, req, &deleted)
	if deleted != (TagsDeleteResponse{Name: "Just Chatting"}) {
		t.Errorf("delete reply = %+v", deleted)
	}
	if len(listTags(t, s)) != 0 {
		t.Error("tag still listed after delete")
	}

	req = jsonRequest(t, TagsDeleteRequest{Name: "Just Chatting"})
	s.handleTagsDelete(req)
	if code := refusal(t, req); code != ErrNotFound.Error() {
		t.Errorf("second delete: code = %q", code)
	}
}

// A hand edit is what tags.list reports next.
func TestTagsList_ReadsTheFile(t *testing.T) {
	s, path := newTagsService(t, "")
	if err := os.WriteFile(path, []byte("[[tags]]\nname = \"Hand\"\nkick = [\"x\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tags := listTags(t, s)
	if len(tags) != 1 || tags[0].Name != "Hand" || len(tags[0].Streamers) != 1 {
		t.Errorf("tags = %+v", tags)
	}
}

func TestAddStreamer_WithTags(t *testing.T) {
	resolved := streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "tenz"}}
	s, sf, _ := newAddService(t, func(context.Context, streamer.StreamerRef) (streamer.StreamerRef, error) {
		return resolved, nil
	})

	req := jsonRequest(t, AddRequest{StreamerRef: streamer.StreamerRef{URL: "https://www.twitch.tv/TenZ"}, Tags: []string{"Valorant"}})
	s.handleAddStreamer(req)
	if env := req.addEnvelope(t); !env.OK {
		t.Fatalf("add refused: %+v", env.Error)
	}
	if got := sf.TagsFor(resolved.StreamerKey); !reflect.DeepEqual(got, []string{"Valorant"}) {
		t.Errorf("TagsFor = %v", got)
	}

	// A tag the file can't take refuses the whole add.
	other := streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: "twitch", Username: "other"}}
	s2, sf2, path2 := newAddService(t, func(context.Context, streamer.StreamerRef) (streamer.StreamerRef, error) {
		return other, nil
	})
	req = jsonRequest(t, AddRequest{StreamerRef: other, Tags: []string{"a,b"}})
	s2.handleAddStreamer(req)
	if code := refusal(t, req); code != errInvalidArg.Error() {
		t.Errorf("code = %q", code)
	}
	if err := sf2.Load(); err != nil {
		t.Fatal(err)
	}
	if ids := sf2.AllIDs(); len(ids) != 0 || len(sf2.Tags()) != 0 {
		t.Errorf("refused add left %v and tags %+v in %s", ids.Strings(), sf2.Tags(), path2)
	}
}
