package vlcli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nats-io/nats.go"
	"github.com/urfave/cli/v3"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlapi"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// errTagsUnsupported is what tags.* gets from a daemon older than Tags.
var errTagsUnsupported = fmt.Errorf(
	"the running daemon doesn't support tags yet; restart it with '%s restart'", RootCommandName)

// tagsRequest is vlapi.Request for tags.*, telling an older daemon apart from
// a daemon that isn't running.
func tagsRequest[Req, Res any](nc *nats.Conn, subject string, req Req) (*Res, error) {
	res, err := vlapi.Request[Req, Res](nc, subject, req)
	if errors.Is(err, nats.ErrNoResponders) {
		return nil, errTagsUnsupported
	}
	return res, err
}

func (a *App) tagsCommand() *cli.Command {
	return &cli.Command{
		Name:   "tags",
		Usage:  "List, rename, color and delete the tags on your streamers",
		Before: a.connectDaemon,
		Flags:  []cli.Flag{jsonFlag()},
		Action: a.runTagsList,
		Commands: []*cli.Command{
			{
				Name:    "list",
				Aliases: []string{"ls"},
				Usage:   "List tags and how many streamers have each",
				Flags:   []cli.Flag{jsonFlag()},
				Action:  a.runTagsList,
			},
			{
				Name:      "rename",
				Usage:     "Rename a tag; renaming it to another tag's name merges the two",
				ArgsUsage: "<tag> <new name>",
				Flags: []cli.Flag{&cli.BoolFlag{Name: "yes", Aliases: []string{"y"},
					Usage: "Merge into an existing tag without asking"}},
				Arguments: []cli.Argument{&cli.StringArg{Name: "tag"}, &cli.StringArg{Name: "new"}},
				Action:    a.runTagsRename,
			},
			{
				Name:      "delete",
				Aliases:   []string{"rm"},
				Usage:     "Delete a tag; its streamers and their recordings stay",
				ArgsUsage: "<tag>",
				Flags: []cli.Flag{&cli.BoolFlag{Name: "yes", Aliases: []string{"y"},
					Usage: "Don't ask before deleting"}},
				Arguments: []cli.Argument{&cli.StringArg{Name: "tag"}},
				Action:    a.runTagsDelete,
			},
			{
				Name:      "color",
				Usage:     "Set a tag's color: " + strings.Join(tagColorNames(), ", "),
				ArgsUsage: "<tag> <color>",
				Arguments: []cli.Argument{&cli.StringArg{Name: "tag"}, &cli.StringArg{Name: "color"}},
				Action:    a.runTagsColor,
			},
		},
	}
}

// tagColorNames lists the colors a tag can have, gray (the default) first.
func tagColorNames() []string {
	return append([]string{"gray"}, vlconfig.TagColors...)
}

func (a *App) listTags() ([]vlconfig.Tag, error) {
	res, err := tagsRequest[struct{}, vlapi.TagsState](a.nc, "tags.list", struct{}{})
	if err != nil {
		return nil, err
	}
	return res.Tags, nil
}

func (a *App) runTagsList(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "tags"); err != nil {
		return err
	}
	tags, err := a.listTags()
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		if tags == nil {
			tags = []vlconfig.Tag{}
		}
		return emitJSON(tags)
	}
	if len(tags) == 0 {
		fmt.Printf("No tags yet. Tag a streamer with '%s streamer tag <url> <tag>'.\n", RootCommandName)
		return nil
	}
	w := newTable()
	fmt.Fprintln(w, "TAG\tCOLOR\tSTREAMERS")
	for _, t := range tags {
		fmt.Fprintf(w, "%s\t%s\t%d\n", t.Name, tagColor(t.Color), len(t.Streamers))
	}
	return w.Flush()
}

// tagColor names a tag's color, the default included.
func tagColor(c string) string {
	if c == "" {
		return "gray"
	}
	return c
}

func (a *App) runTagsRename(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "tags rename"); err != nil {
		return err
	}
	name, to := strings.TrimSpace(cmd.StringArg("tag")), strings.TrimSpace(cmd.StringArg("new"))
	if name == "" || to == "" {
		return fmt.Errorf("missing tag\nusage: %s tags rename <tag> <new name>", RootCommandName)
	}
	req := vlapi.TagsRenameRequest{Name: name, To: to, Merge: cmd.Bool("yes")}
	res, err := tagsRequest[vlapi.TagsRenameRequest, vlapi.TagsRenameResponse](a.nc, "tags.rename", req)
	if errors.Is(err, vlapi.ErrConflict) && !req.Merge {
		if !confirm(fmt.Sprintf("There's already a tag named %q. Merge %q into it?", to, name)) {
			if !stdoutIsTerminal() {
				return fmt.Errorf("there's already a tag named %q; pass --yes to merge into it", to)
			}
			fmt.Println("Nothing changed.")
			return nil
		}
		req.Merge = true
		res, err = tagsRequest[vlapi.TagsRenameRequest, vlapi.TagsRenameResponse](a.nc, "tags.rename", req)
	}
	if err != nil {
		return err
	}
	if res.Merged {
		fmt.Printf("Merged %q into %q.\n", name, res.Name)
	} else {
		fmt.Printf("Renamed %q to %q.\n", name, res.Name)
	}
	return nil
}

func (a *App) runTagsDelete(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "tags delete"); err != nil {
		return err
	}
	name := strings.TrimSpace(cmd.StringArg("tag"))
	if name == "" {
		return fmt.Errorf("missing tag\nusage: %s tags delete <tag>", RootCommandName)
	}
	if !cmd.Bool("yes") {
		tags, err := a.listTags()
		if err != nil {
			return err
		}
		t, ok := findTag(tags, name)
		if !ok {
			return fmt.Errorf("%w: There's no tag named %q.", vlapi.ErrNotFound, name)
		}
		question := fmt.Sprintf("Delete the tag %q? No streamer has it.", t.Name)
		if n := len(t.Streamers); n > 0 {
			question = fmt.Sprintf("Delete the tag %q from %s? The streamers and their recordings stay.",
				t.Name, streamerCount(n))
		}
		if !confirm(question) {
			if !stdoutIsTerminal() {
				return errors.New("this deletes a tag; pass --yes to confirm")
			}
			fmt.Println("Nothing deleted.")
			return nil
		}
	}
	res, err := tagsRequest[vlapi.TagsDeleteRequest, vlapi.TagsDeleteResponse](
		a.nc, "tags.delete", vlapi.TagsDeleteRequest{Name: name})
	if err != nil {
		return err
	}
	if res.Streamers == 0 {
		fmt.Printf("Deleted %q.\n", res.Name)
	} else {
		fmt.Printf("Deleted %q from %s.\n", res.Name, streamerCount(res.Streamers))
	}
	return nil
}

func (a *App) runTagsColor(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "tags color"); err != nil {
		return err
	}
	name, color := strings.TrimSpace(cmd.StringArg("tag")), strings.TrimSpace(cmd.StringArg("color"))
	if name == "" || color == "" {
		return fmt.Errorf("missing tag or color\nusage: %s tags color <tag> <%s>",
			RootCommandName, strings.Join(tagColorNames(), "|"))
	}
	res, err := tagsRequest[vlapi.TagsColorRequest, vlapi.TagNameResponse](
		a.nc, "tags.color", vlapi.TagsColorRequest{Name: name, Color: color})
	if err != nil {
		return err
	}
	c, _ := vlconfig.NormalizeTagColor(color)
	fmt.Printf("%q is now %s.\n", res.Name, tagColor(c))
	return nil
}

func findTag(tags []vlconfig.Tag, name string) (vlconfig.Tag, bool) {
	for _, t := range tags {
		if vlconfig.SameTagName(t.Name, name) {
			return t, true
		}
	}
	return vlconfig.Tag{}, false
}

func streamerCount(n int) string {
	if n == 1 {
		return "1 streamer"
	}
	return fmt.Sprintf("%d streamers", n)
}

// tagIndex looks up a Streamer's Tags.
type tagIndex struct {
	tags       []vlconfig.Tag
	byStreamer map[streamer.StreamerKey][]string
}

func newTagIndex(tags []vlconfig.Tag) *tagIndex {
	ix := &tagIndex{tags: tags, byStreamer: map[streamer.StreamerKey][]string{}}
	for _, t := range tags {
		for _, k := range t.Streamers {
			ix.byStreamer[k] = append(ix.byStreamer[k], t.Name)
		}
	}
	return ix
}

// of returns the Tags of the Streamer platform/username, sorted by name.
func (ix *tagIndex) of(platform, username string) []string {
	k := streamer.StreamerRef{StreamerKey: streamer.StreamerKey{Platform: platform, Username: username}}
	return ix.byStreamer[k.Canonical().StreamerKey]
}

// fetchTagIndex returns the daemon's Tags, or nil from a daemon older than
// Tags.
func (a *App) fetchTagIndex() (*tagIndex, error) {
	tags, err := a.listTags()
	if errors.Is(err, errTagsUnsupported) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return newTagIndex(tags), nil
}

// tagFilterFlags are --tag and --untagged. what names the rows they filter.
func tagFilterFlags(what string) []cli.Flag {
	return []cli.Flag{
		&cli.StringSliceFlag{Name: "tag", Aliases: []string{"t"},
			Usage: "Only show " + what + " with this tag; repeat it for any of several"},
		&cli.BoolFlag{Name: "untagged",
			Usage: "Only show " + what + " without tags (with --tag, add them to what it shows)"},
	}
}

// tagFilter keeps rows whose Streamer has any of the named Tags, plus untagged
// ones when asked.
type tagFilter struct {
	names    map[string]bool
	untagged bool
}

// newTagFilter reads --tag and --untagged. It returns nil when neither is set.
func newTagFilter(cmd *cli.Command, ix *tagIndex) (*tagFilter, error) {
	return tagFilterFor(cmd.StringSlice("tag"), cmd.Bool("untagged"), ix)
}

// tagFilterFor matches each name to a whole Tag name, ignoring case. A name
// that matches no Tag is an error, so a typo doesn't pass for an empty result.
func tagFilterFor(names []string, untagged bool, ix *tagIndex) (*tagFilter, error) {
	if len(names) == 0 && !untagged {
		return nil, nil
	}
	if ix == nil {
		return nil, errTagsUnsupported
	}
	f := &tagFilter{names: map[string]bool{}, untagged: untagged}
	for _, n := range names {
		t, ok := findTag(ix.tags, n)
		if !ok {
			return nil, fmt.Errorf("there's no tag named %q; '%s tags' lists them", strings.TrimSpace(n), RootCommandName)
		}
		f.names[t.Name] = true
	}
	return f, nil
}

func (f *tagFilter) keep(tags []string) bool {
	if len(tags) == 0 {
		return f.untagged
	}
	for _, t := range tags {
		if f.names[t] {
			return true
		}
	}
	return false
}
