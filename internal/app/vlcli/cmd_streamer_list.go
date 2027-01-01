package vlcli

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/urfave/cli/v3"
	"github.com/vodlabs-io/recorder/internal/vlapi"
)

// streamerListItem mirrors the streamer.list response. Kept local to the CLI
// for the same reason accountStatus is: the daemon owns the shape, and the CLI
// only needs the fields it prints.
type streamerListItem struct {
	Platform        string `json:"platform"`
	Username        string `json:"username"`
	URL             string `json:"url,omitempty"`
	DisplayName     string `json:"display_name,omitempty"`
	Status          string `json:"status,omitempty"`
	OneShot         bool   `json:"one_shot,omitempty"`
	Monitor         bool   `json:"monitor"`
	Record          bool   `json:"record"`
	Variant         string `json:"variant"`
	OutputTemplate  string `json:"output_template"`
	DeletePartFiles *bool  `json:"delete_part_files"`
	SplitSize       string `json:"split_size"`
	SplitDuration   string `json:"split_duration"`
	ArchiveDir      string `json:"archive_dir"`
	// Tags comes from tags.list, not streamer.list; null from a daemon older
	// than Tags.
	Tags []string `json:"tags"`
}

func (a *App) streamerListCommand() *cli.Command {
	return &cli.Command{
		Name:    "list",
		Aliases: []string{"ls"},
		Usage:   "List tracked streamers with their status and settings",
		Flags: append([]cli.Flag{
			jsonFlag(),
			&cli.StringFlag{
				Name:    "platform",
				Aliases: []string{"p"},
				Usage:   "Only show streamers on this platform",
			},
		}, tagFilterFlags("streamers")...),
		Action: a.runStreamerList,
	}
}

func (a *App) runStreamerList(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "streamer list"); err != nil {
		return err
	}
	res, err := vlapi.Request[any, []streamerListItem](a.nc, "streamer.list", nil)
	if err != nil {
		return err
	}
	items := *res
	ix, err := a.fetchTagIndex()
	if err != nil {
		return err
	}
	tf, err := newTagFilter(cmd, ix)
	if err != nil {
		return err
	}
	if ix != nil {
		for i := range items {
			items[i].Tags = append([]string{}, ix.of(items[i].Platform, items[i].Username)...)
		}
	}

	p := strings.ToLower(cmd.String("platform"))
	if p != "" || tf != nil {
		kept := items[:0]
		for _, it := range items {
			if (p == "" || it.Platform == p) && (tf == nil || tf.keep(it.Tags)) {
				kept = append(kept, it)
			}
		}
		items = kept
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Platform != items[j].Platform {
			return items[i].Platform < items[j].Platform
		}
		return items[i].Username < items[j].Username
	})

	if cmd.Bool("json") {
		return emitJSON(items)
	}

	if len(items) == 0 {
		if p != "" || tf != nil {
			fmt.Println("No streamers match.")
			return nil
		}
		fmt.Printf("No streamers tracked. Add one with '%s record <url>'.\n", RootCommandName)
		return nil
	}

	w := newTable()
	header := "PLATFORM\tUSERNAME\tSTATUS\tRECORD\tVARIANT\tMODE"
	if ix != nil {
		header += "\tTAGS"
	}
	fmt.Fprintln(w, header)
	for _, it := range items {
		name := it.Username
		if it.DisplayName != "" && it.DisplayName != it.Username {
			name = fmt.Sprintf("%s (%s)", it.Username, it.DisplayName)
		}
		if it.Platform == "" && it.URL != "" {
			// A URL-only entry never resolved, so it has no identity to show.
			name = it.URL
		}
		mode := "monitor"
		switch {
		case it.OneShot:
			mode = "once"
		case !it.Monitor:
			mode = "paused"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s",
			dash(it.Platform), name, dash(it.Status), yesNo(it.Record), dash(it.Variant), mode)
		if ix != nil {
			fmt.Fprintf(w, "\t%s", dash(strings.Join(it.Tags, ", ")))
		}
		fmt.Fprintln(w)
	}
	return w.Flush()
}
