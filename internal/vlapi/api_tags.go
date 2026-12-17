package vlapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nats-io/nats.go/micro"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// TagsKVKey holds the current TagsState for every local client. It sits
// outside "streamer.>" on purpose: Tags never leave this machine, and a remote
// view of the Streamers would carry anything stored there.
const TagsKVKey = "tags.state"

// TagsState is every Tag, sorted by name, with the Streamers that carry it:
// the tags.list reply and the value at TagsKVKey.
type TagsState struct {
	Tags []vlconfig.Tag `json:"tags"`
}

// TagsAssignRequest gives Add to every Streamer listed and takes Remove off
// them. A URL is resolved to its Streamer first.
type TagsAssignRequest struct {
	Streamers []streamer.StreamerRef `json:"streamers"`
	Add       []string               `json:"add,omitempty"`
	Remove    []string               `json:"remove,omitempty"`
}

// TagsAssignResponse lists each Streamer the request named, as resolved, with
// its Tags after the change.
type TagsAssignResponse struct {
	Streamers []StreamerTags `json:"streamers"`
}

// StreamerTags is one Streamer's Tags, sorted by name.
type StreamerTags struct {
	streamer.StreamerKey
	Tags []string `json:"tags"`
}

type TagsCreateRequest struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// TagNameResponse is a Tag's name as stored, the tags.create and tags.color
// reply.
type TagNameResponse struct {
	Name string `json:"name"`
}

// TagsRenameRequest renames Name to To. When To is another Tag's name the
// rename merges the two, and is refused with ErrConflict unless Merge is set,
// so the client can ask first.
type TagsRenameRequest struct {
	Name  string `json:"name"`
	To    string `json:"to"`
	Merge bool   `json:"merge,omitempty"`
}

type TagsRenameResponse struct {
	Name   string `json:"name"`
	Merged bool   `json:"merged,omitempty"`
}

type TagsDeleteRequest struct {
	Name string `json:"name"`
}

// TagsDeleteResponse names the deleted Tag as it was stored and says how many
// Streamers lost it.
type TagsDeleteResponse struct {
	Name      string `json:"name"`
	Streamers int    `json:"streamers"`
}

type TagsColorRequest struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

// addTagsEndpoints registers tags.*. LOCAL-ONLY: Tags never leave this
// machine, so tags.* must never be offered to a remote client.
func (s *Service) addTagsEndpoints(ms micro.Service) {
	g := ms.AddGroup("tags")
	g.AddEndpoint("list", micro.HandlerFunc(s.handleTagsList))
	g.AddEndpoint("assign", micro.HandlerFunc(s.handleTagsAssign))
	g.AddEndpoint("create", micro.HandlerFunc(s.handleTagsCreate))
	g.AddEndpoint("rename", micro.HandlerFunc(s.handleTagsRename))
	g.AddEndpoint("delete", micro.HandlerFunc(s.handleTagsDelete))
	g.AddEndpoint("color", micro.HandlerFunc(s.handleTagsColor))
}

// RefreshTags re-reads streamers.toml and publishes its Tags, for startup and
// for a file edited outside the daemon.
func (s *Service) RefreshTags(ctx context.Context) error {
	s.tagsMu.Lock()
	defer s.tagsMu.Unlock()
	if err := s.streamersFile.Load(); err != nil {
		return fmt.Errorf("load streamers: %w", err)
	}
	return s.publishTags(ctx)
}

// publishTags puts the in-memory Tags at TagsKVKey.
func (s *Service) publishTags(ctx context.Context) error {
	if s.kv == nil {
		return nil
	}
	data, err := json.Marshal(TagsState{Tags: s.streamersFile.Tags()})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = s.kv.Put(ctx, TagsKVKey, data)
	return err
}

// editTags applies edit to a freshly loaded streamers.toml, writes it and
// publishes the result. tagsMu keeps two Tag edits from loading the file under
// each other.
func (s *Service) editTags(edit func(*vlconfig.StreamersFile) error) error {
	s.tagsMu.Lock()
	defer s.tagsMu.Unlock()
	if err := s.streamersFile.Load(); err != nil {
		return fmt.Errorf("load streamers: %w", err)
	}
	if err := edit(s.streamersFile); err != nil {
		return err
	}
	if err := s.streamersFile.Write(); err != nil {
		return fmt.Errorf("write streamers: %w", err)
	}
	s.publishTagsLogged()
	return nil
}

// publishTagsLogged publishes after a change that is already on disk, where a
// failed publish leaves clients one edit behind until the next.
func (s *Service) publishTagsLogged() {
	if err := s.publishTags(context.Background()); err != nil {
		s.logger.Warn("Failed to publish tags", "error", err)
	}
}

// tagFail maps a refused Tag request onto the code clients switch on.
func tagFail(err error) Response[Err] {
	switch {
	case errors.Is(err, vlconfig.ErrTagNotFound):
		return fail(ErrNotFound, err.Error())
	case errors.Is(err, vlconfig.ErrTagExists):
		return fail(ErrConflict, err.Error())
	case errors.Is(err, vlconfig.ErrTagInvalid):
		return fail(errInvalidArg, err.Error())
	}
	return fail(errInternal, err.Error())
}

func (s *Service) handleTagsList(req micro.Request) {
	s.tagsMu.Lock()
	defer s.tagsMu.Unlock()
	if err := s.streamersFile.Load(); err != nil {
		respond(req, fail(errInternal, fmt.Sprintf("failed to load streamers: %v", err)))
		return
	}
	respond(req, OK(TagsState{Tags: s.streamersFile.Tags()}))
}

func (s *Service) handleTagsAssign(req micro.Request) {
	var payload TagsAssignRequest
	if err := json.Unmarshal(req.Data(), &payload); err != nil {
		respond(req, fail(errInvalidArg, "invalid JSON"))
		return
	}
	if len(payload.Streamers) == 0 {
		respond(req, fail(errInvalidArg, "no streamers given"))
		return
	}
	// URLs resolve before the edit, which holds the file: resolving can take a
	// round trip to the cloud.
	keys := make([]streamer.StreamerKey, 0, len(payload.Streamers))
	for _, ref := range payload.Streamers {
		if ref.URL != "" && !ref.StreamerKey.Valid() {
			if !looksLikeWebAddress(ref.URL) {
				respond(req, fail(errInvalidArg, "That doesn't look like a web address."))
				return
			}
			resolved, _, ok := s.resolveURLRef(req, ref)
			if !ok {
				return
			}
			ref = resolved
		}
		if k := ref.Canonical().StreamerKey; !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	res := TagsAssignResponse{Streamers: make([]StreamerTags, 0, len(keys))}
	if err := s.editTags(func(sf *vlconfig.StreamersFile) error {
		if err := sf.AssignTags(keys, payload.Add, payload.Remove); err != nil {
			return err
		}
		for _, k := range keys {
			res.Streamers = append(res.Streamers, StreamerTags{StreamerKey: k, Tags: nonNil(sf.TagsFor(k))})
		}
		return nil
	}); err != nil {
		respond(req, tagFail(err))
		return
	}
	respond(req, OK(res))
}

// nonNil makes an empty list encode as [] rather than null.
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (s *Service) handleTagsCreate(req micro.Request) {
	var payload TagsCreateRequest
	if err := json.Unmarshal(req.Data(), &payload); err != nil {
		respond(req, fail(errInvalidArg, "invalid JSON"))
		return
	}
	var name string
	if err := s.editTags(func(sf *vlconfig.StreamersFile) (err error) {
		name, err = sf.CreateTag(payload.Name, payload.Color)
		return err
	}); err != nil {
		respond(req, tagFail(err))
		return
	}
	respond(req, OK(TagNameResponse{Name: name}))
}

func (s *Service) handleTagsRename(req micro.Request) {
	var payload TagsRenameRequest
	if err := json.Unmarshal(req.Data(), &payload); err != nil {
		respond(req, fail(errInvalidArg, "invalid JSON"))
		return
	}
	var res TagsRenameResponse
	if err := s.editTags(func(sf *vlconfig.StreamersFile) (err error) {
		res.Name, res.Merged, err = sf.RenameTag(payload.Name, payload.To, payload.Merge)
		return err
	}); err != nil {
		respond(req, tagFail(err))
		return
	}
	respond(req, OK(res))
}

func (s *Service) handleTagsDelete(req micro.Request) {
	var payload TagsDeleteRequest
	if err := json.Unmarshal(req.Data(), &payload); err != nil {
		respond(req, fail(errInvalidArg, "invalid JSON"))
		return
	}
	var res TagsDeleteResponse
	if err := s.editTags(func(sf *vlconfig.StreamersFile) (err error) {
		res.Name = storedTagName(sf, payload.Name)
		res.Streamers, err = sf.DeleteTag(payload.Name)
		return err
	}); err != nil {
		respond(req, tagFail(err))
		return
	}
	respond(req, OK(res))
}

func (s *Service) handleTagsColor(req micro.Request) {
	var payload TagsColorRequest
	if err := json.Unmarshal(req.Data(), &payload); err != nil {
		respond(req, fail(errInvalidArg, "invalid JSON"))
		return
	}
	var res TagNameResponse
	if err := s.editTags(func(sf *vlconfig.StreamersFile) error {
		if err := sf.SetTagColor(payload.Name, payload.Color); err != nil {
			return err
		}
		res.Name = storedTagName(sf, payload.Name)
		return nil
	}); err != nil {
		respond(req, tagFail(err))
		return
	}
	respond(req, OK(res))
}

// storedTagName returns name as sf stores it, or name itself when sf has no
// such Tag.
func storedTagName(sf *vlconfig.StreamersFile, name string) string {
	for _, t := range sf.Tags() {
		if vlconfig.SameTagName(t.Name, name) {
			return t.Name
		}
	}
	return name
}
