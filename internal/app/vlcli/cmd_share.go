package vlcli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/urfave/cli/v3"
	"github.com/vodlabs-io/recorder/internal/sharing"
	"github.com/vodlabs-io/recorder/internal/vlapi"
)

// shareCommand is `vod share`: the Sharing switch, what it shares, and what
// it keeps out. Sharing is in a closed test, so the command stays out of the
// help until it opens.
func (a *App) shareCommand() *cli.Command {
	return &cli.Command{
		Name:   "share",
		Usage:  "Share this recorder's VODs with your VodLabs account",
		Hidden: true,
		Before: a.connectDaemon,
		Flags:  []cli.Flag{jsonFlag()},
		Action: a.runShareStatus,
		Commands: []*cli.Command{
			{
				Name:   "status",
				Usage:  "Show what is shared, what is being prepared and what is not shared",
				Flags:  []cli.Flag{jsonFlag(), &cli.BoolFlag{Name: "vods", Usage: "List every VOD and where it stands"}},
				Action: a.runShareStatus,
			},
			{
				Name:   "on",
				Usage:  "Turn Sharing on: every eligible VOD is shared as it becomes ready, the archive included",
				Action: func(ctx context.Context, cmd *cli.Command) error { return a.runShareSwitch(cmd, true) },
			},
			{
				Name:   "off",
				Usage:  "Turn Sharing off: everything this recorder shared stops being listed",
				Action: func(ctx context.Context, cmd *cli.Command) error { return a.runShareSwitch(cmd, false) },
			},
			{
				Name:      "exclude",
				Usage:     "Keep a platform, a streamer or one VOD from being shared",
				ArgsUsage: shareRuleUsage,
				Arguments: shareRuleArgs(),
				Action:    func(ctx context.Context, cmd *cli.Command) error { return a.runShareRule(cmd, "exclude") },
			},
			{
				Name:      "include",
				Usage:     "Remove an exclusion added with `share exclude`",
				ArgsUsage: shareRuleUsage,
				Arguments: shareRuleArgs(),
				Action:    func(ctx context.Context, cmd *cli.Command) error { return a.runShareRule(cmd, "include") },
			},
		},
	}
}

const shareRuleUsage = "platform <platform> | streamer <platform> <username> | vod <session-id or folder>"

func shareRuleArgs() []cli.Argument {
	return []cli.Argument{
		&cli.StringArg{Name: "kind"},
		&cli.StringArg{Name: "first"},
		&cli.StringArg{Name: "second"},
	}
}

// shareStatus asks for Sharing's status with every VOD, page by page.
func (a *App) shareStatus() (*vlapi.ShareStatus, error) {
	var all *vlapi.ShareStatus
	for {
		ask := vlapi.ShareStatusRequest{VODs: true}
		if all != nil {
			ask.Offset = len(all.VODs)
		}
		res, err := vlapi.Request[vlapi.ShareStatusRequest, vlapi.ShareStatus](a.nc, "share.status", ask)
		if err != nil {
			return nil, err
		}
		if all == nil {
			all = res
		} else {
			all.VODs = append(all.VODs, res.VODs...)
		}
		if len(res.VODs) == 0 || len(all.VODs) >= res.VODsTotal {
			return all, nil
		}
	}
}

func (a *App) runShareStatus(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "share"); err != nil {
		return err
	}
	res, err := a.shareStatus()
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		if !cmd.Bool("vods") {
			res.VODs, res.VODsTotal = nil, 0
		}
		return emitJSON(res)
	}
	printShareSummary(res)
	if cmd.Bool("vods") && len(res.VODs) > 0 {
		fmt.Println()
		return printShareVODs(res.VODs)
	}
	return nil
}

func (a *App) runShareSwitch(cmd *cli.Command, on bool) error {
	name := "share off"
	if on {
		name = "share on"
	}
	if err := rejectExtraArgs(cmd, 0, name); err != nil {
		return err
	}
	res, err := vlapi.Request[vlapi.ShareSetRequest, vlapi.ShareStatus](
		a.nc, "share.set", vlapi.ShareSetRequest{Enabled: &on})
	if err != nil {
		return err
	}
	switch {
	case !on:
		fmt.Println("Sharing is off. Nothing from this recorder is listed any more.")
	case !res.Linked:
		fmt.Printf("Sharing is on, but this recorder is not signed in, so nothing is shared yet. Run `%s cloud login`.\n", RootCommandName)
	default:
		fmt.Println("Sharing is on. Eligible VODs are prepared in the background and then listed on your account.")
		fmt.Printf("Run `%s share status` to follow along.\n", RootCommandName)
	}
	return nil
}

func (a *App) runShareRule(cmd *cli.Command, verb string) error {
	path := "share " + verb
	if err := rejectExtraArgs(cmd, 0, path); err != nil {
		return err
	}
	e, err := a.shareRuleFromArgs(cmd, path)
	if err != nil {
		return err
	}
	res, err := vlapi.Request[sharing.Exclusion, vlapi.ShareStatus](a.nc, "share."+verb, e)
	if err != nil {
		return err
	}
	if verb == "exclude" {
		fmt.Printf("Excluded %s.\n", describeExclusion(e))
	} else {
		fmt.Printf("%s can be shared again.\n", capitalize(describeExclusion(e)))
	}
	if len(res.Exclusions) > 0 {
		fmt.Printf("Exclusions now: %s\n", describeExclusions(res.Exclusions))
	}
	return nil
}

// shareRuleFromArgs reads an exclusion from the command line. A VOD is named
// by its session id, or by its folder, which is looked up among the VODs the
// last pass saw.
func (a *App) shareRuleFromArgs(cmd *cli.Command, path string) (sharing.Exclusion, error) {
	kind := strings.ToLower(strings.TrimSpace(cmd.StringArg("kind")))
	first := strings.TrimSpace(cmd.StringArg("first"))
	second := strings.TrimSpace(cmd.StringArg("second"))
	usage := fmt.Errorf("usage: %s %s %s", RootCommandName, path, shareRuleUsage)
	switch kind {
	case sharing.ExcludePlatform:
		if first == "" || second != "" {
			return sharing.Exclusion{}, usage
		}
		return sharing.Exclusion{Kind: kind, Platform: first}, nil
	case sharing.ExcludeStreamer:
		if first == "" || second == "" {
			return sharing.Exclusion{}, usage
		}
		return sharing.Exclusion{Kind: kind, Platform: first, Username: second}, nil
	case sharing.ExcludeVOD:
		if first == "" || second != "" {
			return sharing.Exclusion{}, usage
		}
		id, err := a.sessionIDFor(first)
		if err != nil {
			return sharing.Exclusion{}, err
		}
		return sharing.Exclusion{Kind: kind, SessionID: id}, nil
	}
	return sharing.Exclusion{}, usage
}

// sessionIDFor takes a session id as given, or finds the id of the VOD in a
// folder.
func (a *App) sessionIDFor(arg string) (string, error) {
	if !strings.ContainsAny(arg, `/\`) {
		if st, err := os.Stat(arg); err != nil || !st.IsDir() {
			return arg, nil
		}
	}
	dir, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	res, err := a.shareStatus()
	if err != nil {
		return "", err
	}
	for _, v := range res.VODs {
		if filepath.Clean(v.Dir) == filepath.Clean(dir) {
			if v.SessionID == "" {
				return "", fmt.Errorf("the VOD in %s has no session id, so it can't be excluded on its own", dir)
			}
			return v.SessionID, nil
		}
	}
	return "", fmt.Errorf("no VOD found in %s; `%s share status --vods` lists the VODs Sharing knows", dir, RootCommandName)
}

func printShareSummary(res *vlapi.ShareStatus) {
	switch {
	case !res.Enabled:
		fmt.Printf("Sharing: off (turn it on with `%s share on`)\n", RootCommandName)
	case !res.Linked:
		fmt.Printf("Sharing: on, but this recorder is not signed in (`%s cloud login`)\n", RootCommandName)
	case res.Blocked == "not_enabled":
		fmt.Println("Sharing: on, but it isn't open to your account yet")
	case res.Blocked == "sharing_suspended":
		fmt.Println("Sharing: on, but it is suspended for your account")
	case res.Blocked == "not_linked":
		fmt.Printf("Sharing: on, but your account no longer has this recorder (`%s cloud login`)\n", RootCommandName)
	default:
		fmt.Println("Sharing: on")
	}

	held := res.Counts[sharing.OutcomeListed] + res.Counts[sharing.OutcomePending]
	if held > 0 {
		fmt.Printf("Shared: %d VODs (%s)\n", held, humanBytes(uint64(res.SharedBytes)))
	}
	if n := res.Counts[sharing.StatePreparing]; n > 0 {
		p := res.Preparing
		fmt.Printf("Preparing: %d VODs", n)
		if p.Bytes > 0 {
			fmt.Printf(", %s of %s hashed", humanBytes(uint64(p.DoneBytes)), humanBytes(uint64(p.Bytes)))
		}
		fmt.Println()
	}
	if reasons := notSharedReasons(res.VODs); len(reasons) > 0 {
		fmt.Printf("Not shared: %s\n", reasons)
	}
	if !res.LastPass.IsZero() {
		fmt.Printf("Last checked: %s\n", formatAgo(time.Since(res.LastPass)))
	}
	if res.LastError != "" {
		fmt.Printf("Last problem: %s\n", res.LastError)
	}
	if len(res.Exclusions) > 0 {
		fmt.Printf("Excluded: %s\n", describeExclusions(res.Exclusions))
	}
	if up := res.Uploads; up.UploadedToday > 0 || up.Active > 0 {
		fmt.Printf("Sent for downloads today: %s", humanBytes(uint64(up.UploadedToday)))
		if up.Active > 0 {
			fmt.Printf(" (sending %d pieces now)", up.Active)
		}
		fmt.Println()
	}
	fmt.Printf("Hashing speed: up to %s/s\n", humanBytes(uint64(res.HashRate)))
	fmt.Printf("Upload speed for downloads: up to %s/s\n", humanBytes(uint64(res.Uploads.Rate)))
}

// reasonText says why a VOD is not shared, in words.
var reasonText = map[string]string{
	sharing.ReasonPlatform:   "platform not supported",
	sharing.ReasonAccess:     "recorded behind a sign-in, paywall or age gate",
	sharing.ReasonAdult:      "marked adult",
	sharing.ReasonExcluded:   "excluded",
	sharing.ReasonNoManifest: "no vod.json",
	sharing.ReasonNotReady:   "not ready",
	sharing.ReasonFiles:      "files missing or too many",
	sharing.ReasonCopy:       "a copy of another VOD",
}

func notSharedReasons(vods []sharing.VODShare) string {
	counts := map[string]int{}
	for _, v := range vods {
		if v.State == sharing.StateNotShared || v.State == sharing.OutcomeRefused {
			counts[v.Reason]++
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		text := reasonText[k]
		if text == "" {
			text = dash(k)
		}
		parts = append(parts, fmt.Sprintf("%d %s", counts[k], text))
	}
	return strings.Join(parts, ", ")
}

func printShareVODs(vods []sharing.VODShare) error {
	tw := newTable()
	fmt.Fprintln(tw, "STATE\tSTREAMER\tSTARTED\tSIZE\tWHY NOT\tFOLDER")
	for _, v := range vods {
		started := "—"
		if !v.Start.IsZero() {
			started = v.Start.Local().Format("2006-01-02 15:04")
		}
		why := ""
		if v.Reason != "" {
			if why = reasonText[v.Reason]; why == "" {
				why = v.Reason
			}
		}
		fmt.Fprintf(tw, "%s\t%s/%s\t%s\t%s\t%s\t%s\n", v.State, v.Platform, v.Username,
			started, humanBytes(uint64(v.Size)), dash(why), v.Dir)
	}
	return tw.Flush()
}

func describeExclusion(e sharing.Exclusion) string {
	switch e.Kind {
	case sharing.ExcludePlatform:
		return "platform " + e.Platform
	case sharing.ExcludeStreamer:
		return "streamer " + e.Platform + "/" + e.Username
	case sharing.ExcludeVOD:
		return "VOD " + e.SessionID
	}
	return e.Kind
}

func describeExclusions(list []sharing.Exclusion) string {
	parts := make([]string, len(list))
	for i, e := range list {
		parts[i] = describeExclusion(e)
	}
	return strings.Join(parts, ", ")
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
