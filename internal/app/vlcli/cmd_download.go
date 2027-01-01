package vlcli

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/dustin/go-humanize"
	"github.com/urfave/cli/v3"
	"github.com/vodlabs-io/recorder/internal/download"
	"github.com/vodlabs-io/recorder/internal/vlapi"
)

// downloadCommand is `vod download <link>`: add a Shared VOD to the Download
// queue. Downloads are in a closed test, so the commands stay out of the help
// until they open, like `vod share`.
func (a *App) downloadCommand() *cli.Command {
	return &cli.Command{
		Name:      "download",
		Usage:     "Download a VOD someone shared, from its vod.garden link",
		ArgsUsage: "<link>",
		Hidden:    true,
		Before:    a.connectDaemon,
		Action:    a.runDownload,
	}
}

// downloadsCommand is `vod downloads`: the Download queue.
func (a *App) downloadsCommand() *cli.Command {
	return &cli.Command{
		Name:   "downloads",
		Usage:  "Show and manage the Download queue",
		Hidden: true,
		Before: a.connectDaemon,
		Flags:  []cli.Flag{jsonFlag()},
		Action: a.runDownloadsList,
		Commands: []*cli.Command{
			{
				Name:   "list",
				Usage:  "List downloads",
				Flags:  []cli.Flag{jsonFlag()},
				Action: a.runDownloadsList,
			},
			{
				Name:      "pause",
				Usage:     "Pause one download, or every download with --all",
				ArgsUsage: "<id>",
				Flags:     []cli.Flag{&cli.BoolFlag{Name: "all", Usage: "Pause the whole queue"}},
				Action:    a.downloadPauseOp("download.pause", "paused"),
			},
			{
				Name:      "resume",
				Usage:     "Resume one download, or the whole queue with --all",
				ArgsUsage: "<id>",
				Flags:     []cli.Flag{&cli.BoolFlag{Name: "all", Usage: "Resume the whole queue"}},
				Action:    a.downloadPauseOp("download.resume", "resumed"),
			},
			{
				Name:      "cancel",
				Usage:     "Cancel a download and delete what it fetched",
				ArgsUsage: "<id>",
				Action:    a.downloadOp("download.cancel", "cancelled"),
			},
			{
				Name:      "retry",
				Usage:     "Try a failed or cancelled download again",
				ArgsUsage: "<id>",
				Action:    a.downloadOp("download.retry", "queued again"),
			},
			{
				Name:      "rm",
				Usage:     "Remove a finished, failed or cancelled download from the list",
				ArgsUsage: "<id>",
				Action:    a.downloadOp("download.remove", "removed from the list"),
			},
			{
				Name:      "top",
				Usage:     "Move a download to the front of the queue",
				ArgsUsage: "<id>",
				Action:    a.runDownloadTop,
			},
			{
				Name:      "rate",
				Usage:     "Limit download speed, e.g. `10MB` a second; 0 for no limit",
				ArgsUsage: "<size>",
				Action:    a.runDownloadRate,
			},
		},
	}
}

type downloadIDReq struct {
	ID        int64  `json:"id,omitempty"`
	All       bool   `json:"all,omitempty"`
	Direction string `json:"direction,omitempty"`
}

func (a *App) runDownload(ctx context.Context, cmd *cli.Command) error {
	link := strings.TrimSpace(cmd.Args().First())
	if link == "" || cmd.Args().Len() > 1 {
		return fmt.Errorf("usage: %s download <link>", RootCommandName)
	}
	d, err := vlapi.Request[struct {
		Link string `json:"link"`
	}, download.Download](a.nc, "download.enqueue", struct {
		Link string `json:"link"`
	}{Link: link})
	if err != nil {
		return err
	}
	fmt.Printf("Queued download %d: %s (%s)\n", d.ID, describeDownload(*d), humanize.IBytes(uint64(d.Size)))
	fmt.Printf("Follow it with: %s downloads\n", RootCommandName)
	return nil
}

func (a *App) runDownloadsList(ctx context.Context, cmd *cli.Command) error {
	q, err := vlapi.Request[any, download.Queue](a.nc, "download.list", nil)
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		return emitJSON(q)
	}
	if q.Paused {
		fmt.Printf("The queue is paused (resume it with: %s downloads resume --all)\n", RootCommandName)
	}
	if q.Rate > 0 {
		fmt.Printf("Speed limit: %s a second\n", humanize.IBytes(uint64(q.Rate)))
	}
	if al := q.Allowance; al != nil && al.AllowanceBytes > 0 {
		renews := ""
		if !al.ResetsAt.IsZero() {
			renews = ", renews " + al.ResetsAt.Local().Format("Jan 2 15:04")
		}
		fmt.Printf("Today's allowance: %s of %s left%s\n", humanize.IBytes(uint64(max(al.RemainingBytes, 0))),
			humanize.IBytes(uint64(al.AllowanceBytes)), renews)
	}
	if len(q.Downloads) == 0 {
		fmt.Printf("No downloads. Add one with: %s download <link>\n", RootCommandName)
		return nil
	}
	w := newTable()
	fmt.Fprintln(w, "ID\tSTATUS\tVOD\tPROGRESS\tNOTE")
	for _, d := range q.Downloads {
		progress := humanize.IBytes(uint64(d.Size))
		if d.Size > 0 && d.Have < d.Size && d.Status != download.StatusDone {
			progress = fmt.Sprintf("%d%% of %s", d.Have*100/d.Size, humanize.IBytes(uint64(d.Size)))
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", d.ID, downloadStatus(d), describeDownload(d), progress, downloadNote(d))
	}
	return w.Flush()
}

// describeDownload names a Download's VOD: who, and the title or when.
func describeDownload(d download.Download) string {
	who := d.DisplayName
	if who == "" {
		who = d.Username
	}
	s := d.Platform + "/" + who
	switch {
	case d.Title != "":
		title := []rune(d.Title)
		if len(title) > 40 {
			title = append(title[:39], '…')
		}
		s += ": " + string(title)
	case !d.StartedAt.IsZero():
		s += " " + d.StartedAt.Local().Format("2006-01-02 15:04")
	}
	return s
}

func downloadStatus(d download.Download) string {
	switch {
	case d.Status == download.StatusVerifying && d.Stage != "":
		return d.Stage
	case d.Reason != "" && (d.Status == download.StatusPaused || d.Status == download.StatusWaiting):
		return d.Status + " (" + d.Reason + ")"
	}
	return d.Status
}

func downloadNote(d download.Download) string {
	note := d.Error
	if note == "" {
		note = d.Warning
	}
	if note == "" && d.Status == download.StatusDone {
		note = d.Dir
	}
	if !d.ResumeAt.IsZero() && (d.Status == download.StatusPaused || d.Status == download.StatusWaiting) {
		if note != "" {
			note += "; "
		}
		note += "tries again " + d.ResumeAt.Local().Format("Jan 2 15:04")
	}
	return dash(note)
}

func downloadID(cmd *cli.Command) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(cmd.Args().First()), 10, 64)
	if err != nil || id <= 0 || cmd.Args().Len() > 1 {
		return 0, fmt.Errorf("usage: %s downloads %s <id>", RootCommandName, cmd.Name)
	}
	return id, nil
}

// downloadOp returns an action that sends {id} to subject.
func (a *App) downloadOp(subject, done string) cli.ActionFunc {
	return func(ctx context.Context, cmd *cli.Command) error {
		id, err := downloadID(cmd)
		if err != nil {
			return err
		}
		if _, err := vlapi.Request[downloadIDReq, string](a.nc, subject, downloadIDReq{ID: id}); err != nil {
			return err
		}
		fmt.Printf("Download %d %s.\n", id, done)
		return nil
	}
}

// downloadPauseOp pauses or resumes one Download, or with --all the queue.
func (a *App) downloadPauseOp(subject, done string) cli.ActionFunc {
	return func(ctx context.Context, cmd *cli.Command) error {
		if cmd.Bool("all") {
			if cmd.Args().Len() > 0 {
				return fmt.Errorf("usage: %s downloads %s --all", RootCommandName, cmd.Name)
			}
			if _, err := vlapi.Request[downloadIDReq, string](a.nc, subject, downloadIDReq{All: true}); err != nil {
				return err
			}
			fmt.Printf("The download queue is %s.\n", done)
			return nil
		}
		return a.downloadOp(subject, done)(ctx, cmd)
	}
}

func (a *App) runDownloadTop(ctx context.Context, cmd *cli.Command) error {
	id, err := downloadID(cmd)
	if err != nil {
		return err
	}
	if _, err := vlapi.Request[downloadIDReq, string](a.nc, "download.reorder",
		downloadIDReq{ID: id, Direction: "top"}); err != nil {
		return err
	}
	fmt.Printf("Download %d is next.\n", id)
	return nil
}

func (a *App) runDownloadRate(ctx context.Context, cmd *cli.Command) error {
	raw := strings.TrimSpace(cmd.Args().First())
	if raw == "" || cmd.Args().Len() > 1 {
		return fmt.Errorf("usage: %s downloads rate <size a second, e.g. 10MB>, or 0 for no limit", RootCommandName)
	}
	var rate int64
	if raw != "0" {
		n, err := humanize.ParseBytes(strings.TrimSuffix(strings.TrimSuffix(raw, "/s"), "ps"))
		if err != nil || n == 0 || n > 1<<40 {
			return fmt.Errorf("%q isn't a speed; try 10MB, or 0 for no limit", raw)
		}
		rate = int64(n)
	}
	if _, err := vlapi.Request[struct {
		BytesPerSecond int64 `json:"bytes_per_second"`
	}, string](a.nc, "download.set_rate", struct {
		BytesPerSecond int64 `json:"bytes_per_second"`
	}{BytesPerSecond: rate}); err != nil {
		return err
	}
	if rate == 0 {
		fmt.Println("Downloads have no speed limit.")
	} else {
		fmt.Printf("Downloads are limited to %s a second.\n", humanize.IBytes(uint64(rate)))
	}
	return nil
}
