package vlcli

import (
	"context"
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlapi"
)

const tagArgsUsage = "<url> <tag>… | <platform> <username> <tag>…"

func (a *App) streamerTagCommand() *cli.Command {
	return &cli.Command{
		Name:      "tag",
		Usage:     "Add tags to a streamer, creating any tag that doesn't exist yet",
		ArgsUsage: tagArgsUsage,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return a.runStreamerTag(cmd, "streamer tag", true)
		},
	}
}

func (a *App) streamerUntagCommand() *cli.Command {
	return &cli.Command{
		Name:      "untag",
		Usage:     "Take tags off a streamer",
		ArgsUsage: tagArgsUsage,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return a.runStreamerTag(cmd, "streamer untag", false)
		},
	}
}

func (a *App) runStreamerTag(cmd *cli.Command, path string, add bool) error {
	id, names, err := streamerAndTags(cmd.Args().Slice(), path)
	if err != nil {
		return err
	}
	req := vlapi.TagsAssignRequest{Streamers: []streamer.StreamerRef{id}}
	if add {
		req.Add = names
	} else {
		req.Remove = names
	}
	res, err := tagsRequest[vlapi.TagsAssignRequest, vlapi.TagsAssignResponse](a.nc, "tags.assign", req)
	if err != nil {
		return err
	}
	for _, st := range res.Streamers {
		fmt.Printf("%s: %s\n", st.StreamerKey, tagsText(st.Tags))
	}
	return nil
}

// streamerAndTags reads "<url> <tag>…" or "<platform> <username> <tag>…".
// Only the first argument decides the form, so a tag may look like anything.
func streamerAndTags(args []string, path string) (streamer.StreamerRef, []string, error) {
	const tail = "<tag>…"
	var first, second string
	if len(args) > 0 {
		first, args = strings.TrimSpace(args[0]), args[1:]
	}
	if !looksLikeURL(first) && len(args) > 0 {
		second, args = strings.TrimSpace(args[0]), args[1:]
	}
	id, err := streamerRef(first, second, path, tail)
	if err != nil {
		return streamer.StreamerRef{}, nil, err
	}
	if len(args) == 0 {
		return streamer.StreamerRef{}, nil, fmt.Errorf("missing tag\n%s", usageLine(path, tail))
	}
	return id, args, nil
}

// tagsText renders a Streamer's Tags for a line of output.
func tagsText(tags []string) string {
	if len(tags) == 0 {
		return "no tags"
	}
	return strings.Join(tags, ", ")
}
