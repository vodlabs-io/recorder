package vlcli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"
	"github.com/vodlabs-io/recorder/internal/retention"
	"github.com/vodlabs-io/recorder/internal/vlapi"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

type retentionPreviewRequest struct {
	Policy *vlconfig.RetentionConfig `json:"policy,omitempty"`
}

type retentionApplyRequest struct {
	Policy vlconfig.RetentionConfig `json:"policy"`
	PlanID string                   `json:"plan_id,omitempty"`
}

type retentionApplyResponse struct {
	Applied bool               `json:"applied"`
	Preview *retention.Preview `json:"preview,omitempty"`
	Status  *retention.Status  `json:"status,omitempty"`
}

type retentionRunRequest struct {
	PlanID string `json:"plan_id,omitempty"`
	Resume bool   `json:"resume,omitempty"`
}

type empty struct{}

// cleanupCommand shows and changes automatic cleanup.
func (a *App) cleanupCommand() *cli.Command {
	policyFlags := []cli.Flag{
		&cli.StringFlag{Name: "max-age", Usage: `Delete recordings older than this, e.g. "30d"; "off" to clear`},
		&cli.StringFlag{Name: "max-storage", Usage: `Keep recordings under this size, e.g. "500GiB"; "off" to clear`},
		&cli.StringFlag{Name: "min-free", Usage: `Keep this much free on each disk, e.g. "50GiB"; "off" to clear`},
		&cli.StringFlag{Name: "keep-favorites", Usage: "Never delete favorites: on or off"},
	}
	yes := &cli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "Don't ask before deleting"}
	return &cli.Command{
		Name:   "cleanup",
		Usage:  "Delete old recordings automatically, and see what cleanup did",
		Before: a.connectDaemon,
		Action: a.runCleanupStatus,
		Flags:  []cli.Flag{jsonFlag()},
		Commands: []*cli.Command{
			{Name: "status", Usage: "Show the cleanup policy, statistics, and the last and next cleanup",
				Flags: []cli.Flag{jsonFlag()}, Action: a.runCleanupStatus},
			{Name: "preview", Usage: "Show what the current policy, or the one given, would delete now",
				Flags:  append([]cli.Flag{jsonFlag(), &cli.BoolFlag{Name: "list", Usage: "List each recording"}}, policyFlags...),
				Action: a.runCleanupPreview},
			{Name: "set", Usage: "Change the cleanup policy; asks before deleting anything",
				Flags: append([]cli.Flag{yes}, policyFlags...), Action: a.runCleanupSet},
			{Name: "on", Usage: "Turn cleanup on; asks before deleting anything",
				Flags: []cli.Flag{yes}, Action: func(ctx context.Context, cmd *cli.Command) error { return a.setCleanupEnabled(cmd, true) }},
			{Name: "off", Usage: "Turn cleanup off",
				Action: func(ctx context.Context, cmd *cli.Command) error { return a.setCleanupEnabled(cmd, false) }},
			{Name: "run", Usage: "Clean up now",
				Flags:  []cli.Flag{yes, &cli.BoolFlag{Name: "dry-run", Usage: "Show what it would delete instead"}},
				Action: a.runCleanupRun},
			{Name: "resume", Usage: "Resume cleanup after it paused; asks before deleting",
				Flags: []cli.Flag{yes}, Action: a.runCleanupResume},
			{Name: "history", Usage: "List deleted recordings and why",
				Flags: []cli.Flag{jsonFlag(),
					&cli.StringFlag{Name: "platform", Aliases: []string{"p"}, Usage: "Only this platform"},
					&cli.StringFlag{Name: "username", Aliases: []string{"u"}, Usage: "Only this streamer"},
					&cli.IntFlag{Name: "limit", Aliases: []string{"n"}, Value: 50, Usage: "Maximum entries"}},
				Action: a.runCleanupHistory},
		},
	}
}

func (a *App) cleanupStatus() (*retention.Status, error) {
	return vlapi.Request[empty, retention.Status](a.nc, "retention.status", empty{})
}

func days(v *float64) string {
	if v == nil {
		return ""
	}
	if *v < 1 {
		return "under a day"
	}
	return fmt.Sprintf("about %.0f days", *v)
}

func policyLine(p vlconfig.RetentionConfig) string {
	var parts []string
	if p.MaxAge != "" {
		parts = append(parts, "older than "+p.MaxAge)
	}
	if p.MaxStorage != "" {
		parts = append(parts, "over "+p.MaxStorage+" in all")
	}
	if p.MinFreeSpace != "" {
		parts = append(parts, "below "+p.MinFreeSpace+" free on a disk")
	}
	if len(parts) == 0 {
		return "no limits set"
	}
	return "deletes recordings " + strings.Join(parts, ", ")
}

func (a *App) runCleanupStatus(ctx context.Context, cmd *cli.Command) error {
	st, err := a.cleanupStatus()
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		return emitJSON(st)
	}
	state := "off"
	switch {
	case st.Paused != nil:
		state = "paused"
	case st.Active:
		state = "on"
	}
	fmt.Printf("Cleanup: %s (%s)\n", state, policyLine(st.Policy))
	if st.Policy.KeepFavorites {
		fmt.Println("Favorites are never deleted.")
	}
	fmt.Printf("Recordings: %d, %s", st.VODs, humanBytes(uint64(st.Bytes)))
	if st.ScanVODs > 0 {
		fmt.Printf(" (plus %d in scan folders, never cleaned up)", st.ScanVODs)
	}
	fmt.Println()
	fmt.Printf("Protected: %d, %s · Favorites: %d\n", st.Protected.VODs, humanBytes(uint64(st.Protected.Bytes)), st.Favorites)
	for _, d := range st.Disks {
		if d.Known {
			fmt.Printf("Free on %s: %s of %s\n", firstPath(d.Paths), humanBytes(uint64(d.Free)), humanBytes(uint64(d.Total)))
		} else {
			fmt.Printf("Free on %s: unavailable\n", firstPath(d.Paths))
		}
	}
	if st.LastRun != nil {
		fmt.Printf("Last cleanup: %s, deleted %d (%s)\n", st.LastRun.StartedAt.Local().Format("2006-01-02 15:04"),
			st.LastRun.Deleted, humanBytes(uint64(st.LastRun.FreedBytes)))
	} else {
		fmt.Println("Last cleanup: none yet")
	}
	if !st.NextRunAt.IsZero() {
		fmt.Printf("Next cleanup: %s\n", st.NextRunAt.Local().Format("2006-01-02 15:04"))
	}
	if st.Active {
		fmt.Printf("Deleting soon: %d at the next cleanup, %d within a week\n", st.DueNext.VODs, st.DueWeek.VODs)
	}
	if s := days(st.RunwayLimitDays); s != "" {
		fmt.Printf("The storage limit fills in %s at the recent rate.\n", s)
	}
	if s := days(st.RunwayFloorDays); s != "" {
		fmt.Printf("A disk reaches the free-space floor in %s at the recent rate.\n", s)
	}
	if len(st.Unprocessed) > 0 {
		fmt.Printf("Unprocessed recordings: %d (not deleted by cleanup):\n", len(st.Unprocessed))
		for _, u := range st.Unprocessed {
			fmt.Printf("  %s (%s)\n", u.Dir, humanBytes(uint64(u.Bytes)))
		}
	}
	for _, at := range st.Attention {
		fmt.Printf("Note: %s\n", at.Message)
	}
	return nil
}

func firstPath(p []string) string {
	if len(p) == 0 {
		return "(unknown)"
	}
	return p[0]
}

// draftPolicy applies the policy flags to the current policy.
func draftPolicy(cur vlconfig.RetentionConfig, cmd *cli.Command) (vlconfig.RetentionConfig, bool, error) {
	changed := false
	set := func(flag string, dst *string) {
		if cmd.IsSet(flag) {
			v := strings.TrimSpace(cmd.String(flag))
			if strings.EqualFold(v, "off") {
				v = ""
			}
			*dst, changed = v, true
		}
	}
	set("max-age", &cur.MaxAge)
	set("max-storage", &cur.MaxStorage)
	set("min-free", &cur.MinFreeSpace)
	if cmd.IsSet("keep-favorites") {
		switch strings.ToLower(cmd.String("keep-favorites")) {
		case "on", "true", "yes":
			cur.KeepFavorites = true
		case "off", "false", "no":
			cur.KeepFavorites = false
		default:
			return cur, false, errors.New("--keep-favorites takes on or off")
		}
		changed = true
	}
	return cur, changed, nil
}

func printPreview(pv *retention.Preview, list bool) {
	if pv.Scanning {
		fmt.Println("(the archive is still being scanned; this may change)")
	}
	if pv.VODs == 0 {
		fmt.Println("Nothing would be deleted now.")
	} else {
		fmt.Printf("Deletes %s (%s) now", recordings(pv.VODs), humanBytes(uint64(pv.Bytes)))
		if !pv.Oldest.IsZero() {
			fmt.Printf(", recorded %s to %s", pv.Oldest.Local().Format("2006-01-02"), pv.Newest.Local().Format("2006-01-02"))
		}
		fmt.Println(".")
		for _, r := range pv.ByReason {
			fmt.Printf("  %s: %d (%s)\n", reasonLabel(r.Reason), r.VODs, humanBytes(uint64(r.Bytes)))
		}
	}
	if pv.Skipped.Protected > 0 {
		fmt.Printf("Keeps %s it would otherwise delete: protected.\n", recordings(pv.Skipped.Protected))
	}
	if pv.Skipped.Fresh > 0 {
		fmt.Printf("Keeps %s made in the last 24 hours.\n", recordings(pv.Skipped.Fresh))
	}
	if pv.KeepsDays != nil {
		fmt.Printf("In the long run it keeps %s of recordings.\n", days(pv.KeepsDays))
	}
	for _, w := range pv.Warnings {
		fmt.Printf("Note: %s\n", w.Message)
	}
	if list && len(pv.Items) > 0 {
		w := newTable()
		fmt.Fprintln(w, "STARTED\tPLATFORM\tUSERNAME\tSIZE\tREASON\tFOLDER")
		for _, it := range pv.Items {
			started := "-"
			if t := it.When(); !t.IsZero() {
				started = t.Local().Format("2006-01-02 15:04")
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", started, dash(it.Platform), dash(it.Username),
				humanBytes(uint64(it.Bytes)), it.Summary, filepath.Base(it.Dir))
		}
		_ = w.Flush()
		if pv.Truncated {
			fmt.Printf("…and %d more.\n", pv.VODs-len(pv.Items))
		}
	}
}

func reasonLabel(r retention.Reason) string {
	switch r {
	case retention.ReasonAge:
		return "older than the maximum age"
	case retention.ReasonStorage:
		return "over the storage limit"
	case retention.ReasonFree:
		return "below the free-space floor"
	case retention.ReasonManual:
		return "deleted by you"
	case retention.ReasonExternal:
		return "removed outside the recorder"
	}
	return string(r)
}

func (a *App) runCleanupPreview(ctx context.Context, cmd *cli.Command) error {
	st, err := a.cleanupStatus()
	if err != nil {
		return err
	}
	draft, changed, err := draftPolicy(st.Policy, cmd)
	if err != nil {
		return err
	}
	req := retentionPreviewRequest{}
	if changed {
		req.Policy = &draft
	}
	pv, err := vlapi.Request[retentionPreviewRequest, retention.Preview](a.nc, "retention.preview", req)
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		return emitJSON(pv)
	}
	if !pv.Active && !changed {
		fmt.Println("Cleanup is off. Turning it on with this policy would do this:")
	}
	printPreview(pv, cmd.Bool("list"))
	return nil
}

// confirm asks on the terminal; without one it refuses, so a script must
// pass --yes.
func confirm(question string) bool {
	if !stdoutIsTerminal() {
		return false
	}
	fmt.Printf("%s [y/N] ", question)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

func (a *App) applyCleanup(cfg vlconfig.RetentionConfig, yes bool) error {
	res, err := vlapi.Request[retentionApplyRequest, retentionApplyResponse](a.nc, "retention.apply",
		retentionApplyRequest{Policy: cfg})
	if err != nil {
		return err
	}
	if res.Applied {
		fmt.Printf("Saved: cleanup %s (%s).\n", onOff(cfg.Enabled), policyLine(cfg))
		return nil
	}
	pv := res.Preview
	printPreview(pv, false)
	if !yes && !confirm(fmt.Sprintf("Delete %s now?", recordings(pv.VODs))) {
		if !stdoutIsTerminal() {
			return errors.New("this deletes recordings now; pass --yes to confirm")
		}
		fmt.Println("Nothing changed.")
		return nil
	}
	res, err = vlapi.Request[retentionApplyRequest, retentionApplyResponse](a.nc, "retention.apply",
		retentionApplyRequest{Policy: cfg, PlanID: pv.PlanID})
	if err != nil {
		return err
	}
	if !res.Applied {
		return errors.New("the archive changed since the preview; run the command again")
	}
	fmt.Printf("Saved: cleanup on (%s). Deleting %s now; see vod cleanup history.\n", policyLine(cfg), recordings(pv.VODs))
	return nil
}

func recordings(n int) string {
	if n == 1 {
		return "1 recording"
	}
	return fmt.Sprintf("%d recordings", n)
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (a *App) runCleanupSet(ctx context.Context, cmd *cli.Command) error {
	st, err := a.cleanupStatus()
	if err != nil {
		return err
	}
	draft, changed, err := draftPolicy(st.Policy, cmd)
	if err != nil {
		return err
	}
	if !changed {
		return errors.New("give at least one of --max-age, --max-storage, --min-free, --keep-favorites")
	}
	return a.applyCleanup(draft, cmd.Bool("yes"))
}

func (a *App) setCleanupEnabled(cmd *cli.Command, on bool) error {
	st, err := a.cleanupStatus()
	if err != nil {
		return err
	}
	cfg := st.Policy
	cfg.Enabled = on
	if on && cfg.MaxAge == "" && cfg.MaxStorage == "" && cfg.MinFreeSpace == "" {
		return errors.New("set a policy first, e.g. vod cleanup set --max-age 30d")
	}
	return a.applyCleanup(cfg, cmd.Bool("yes"))
}

func (a *App) runCleanupRun(ctx context.Context, cmd *cli.Command) error {
	pv, err := vlapi.Request[retentionPreviewRequest, retention.Preview](a.nc, "retention.preview", retentionPreviewRequest{})
	if err != nil {
		return err
	}
	if cmd.Bool("dry-run") {
		printPreview(pv, true)
		return nil
	}
	if pv.VODs == 0 {
		fmt.Println("Nothing to delete.")
		return nil
	}
	printPreview(pv, false)
	if !cmd.Bool("yes") && !confirm(fmt.Sprintf("Delete %s now?", recordings(pv.VODs))) {
		if !stdoutIsTerminal() {
			return errors.New("this deletes recordings; pass --yes to confirm")
		}
		fmt.Println("Nothing deleted.")
		return nil
	}
	if _, err := vlapi.Request[retentionRunRequest, string](a.nc, "retention.run", retentionRunRequest{PlanID: pv.PlanID}); err != nil {
		return err
	}
	fmt.Println("Cleaning up now; see vod cleanup history.")
	return nil
}

func (a *App) runCleanupResume(ctx context.Context, cmd *cli.Command) error {
	st, err := a.cleanupStatus()
	if err != nil {
		return err
	}
	if st.Paused == nil {
		fmt.Println("Cleanup isn't paused.")
		return nil
	}
	fmt.Println(st.Paused.Message)
	pv, err := vlapi.Request[retentionPreviewRequest, retention.Preview](a.nc, "retention.preview", retentionPreviewRequest{})
	if err != nil {
		return err
	}
	printPreview(pv, false)
	if !cmd.Bool("yes") && !confirm("Resume cleanup and delete these recordings?") {
		if !stdoutIsTerminal() {
			return errors.New("resuming deletes recordings; pass --yes to confirm")
		}
		fmt.Println("Still paused.")
		return nil
	}
	if _, err := vlapi.Request[retentionRunRequest, string](a.nc, "retention.run",
		retentionRunRequest{PlanID: pv.PlanID, Resume: true}); err != nil {
		return err
	}
	fmt.Println("Cleanup resumed.")
	return nil
}

func (a *App) runCleanupHistory(ctx context.Context, cmd *cli.Command) error {
	q := retention.HistoryQuery{Limit: int(cmd.Int("limit")), Platform: cmd.String("platform"), Username: cmd.String("username")}
	page, err := vlapi.Request[retention.HistoryQuery, retention.HistoryPage](a.nc, "retention.history", q)
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		return emitJSON(page)
	}
	if len(page.Deletions) == 0 {
		fmt.Println("Nothing deleted yet.")
		return nil
	}
	w := newTable()
	fmt.Fprintln(w, "DELETED\tPLATFORM\tUSERNAME\tRECORDED\tSIZE\tWHY\tFOLDER")
	for _, d := range page.Deletions {
		rec := "-"
		if !d.Start.IsZero() {
			rec = d.Start.Local().Format("2006-01-02")
		}
		why := d.Summary
		if d.State == retention.StateFailed {
			why = "not deleted: " + d.Error
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.UpdatedAt.Local().Format("2006-01-02 15:04"),
			dash(d.Platform), dash(d.Username), rec, humanBytes(uint64(max(d.Bytes, 0))), why, d.Dir)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(page.Deletions) < page.Total {
		fmt.Printf("\nShowing %d of %d. Use --limit to see more.\n", len(page.Deletions), page.Total)
	}
	return nil
}

// MARK: Favorites and protection

type vodsMarkRequest struct {
	Dirs      []string `json:"dirs"`
	Favorite  *bool    `json:"favorite,omitempty"`
	Protected *bool    `json:"protected,omitempty"`
}

type vodsMarkResponse struct {
	Results []vlapi.MarkResult `json:"results"`
}

type retentionProtectRequest struct {
	Scope     string `json:"scope"`
	Platform  string `json:"platform"`
	Username  string `json:"username,omitempty"`
	Protected bool   `json:"protected"`
}

func (a *App) markCommands() []*cli.Command {
	protectFlags := []cli.Flag{
		&cli.BoolFlag{Name: "streamer", Usage: "Protect every recording of a streamer: give <platform> <username>"},
		&cli.BoolFlag{Name: "platform", Usage: "Protect every recording on a platform: give <platform>"},
	}
	mark := func(fav, prot *bool, verb string) cli.ActionFunc {
		return func(ctx context.Context, cmd *cli.Command) error {
			return a.runMark(cmd, fav, prot, verb)
		}
	}
	t, f := true, false
	return []*cli.Command{
		{Name: "favorite", Usage: "Add recordings to your favorites: <folder>…", Action: mark(&t, nil, "Added to favorites")},
		{Name: "unfavorite", Usage: "Remove recordings from your favorites: <folder>…", Action: mark(&f, nil, "Removed from favorites")},
		{Name: "protect", Usage: "Protect recordings from cleanup: <folder>…, or --streamer / --platform",
			Flags: protectFlags, Action: func(ctx context.Context, cmd *cli.Command) error { return a.runProtect(cmd, true) }},
		{Name: "unprotect", Usage: "Remove protection: <folder>…, or --streamer / --platform",
			Flags: protectFlags, Action: func(ctx context.Context, cmd *cli.Command) error { return a.runProtect(cmd, false) }},
	}
}

func absDirs(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if p, err := filepath.Abs(a); err == nil {
			out = append(out, filepath.Clean(p))
		}
	}
	return out
}

func (a *App) runMark(cmd *cli.Command, fav, prot *bool, verb string) error {
	dirs := absDirs(cmd.Args().Slice())
	if len(dirs) == 0 {
		return errors.New("give one or more recording folders (vod vods list --paths prints them)")
	}
	res, err := vlapi.Request[vodsMarkRequest, vodsMarkResponse](a.nc, "vods.mark",
		vodsMarkRequest{Dirs: dirs, Favorite: fav, Protected: prot})
	if err != nil {
		return err
	}
	failed := 0
	for _, r := range res.Results {
		if r.OK {
			fmt.Printf("%s: %s\n", verb, r.Dir)
		} else {
			failed++
			fmt.Printf("Not changed: %s (%s)\n", r.Dir, r.Error)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d not changed", failed)
	}
	return nil
}

func (a *App) runProtect(cmd *cli.Command, on bool) error {
	args := cmd.Args().Slice()
	scope := ""
	switch {
	case cmd.Bool("streamer") && cmd.Bool("platform"):
		return errors.New("use --streamer or --platform, not both")
	case cmd.Bool("streamer"):
		if len(args) != 2 {
			return errors.New("--streamer takes <platform> <username>")
		}
		scope = retention.ScopeStreamer
	case cmd.Bool("platform"):
		if len(args) != 1 {
			return errors.New("--platform takes <platform>")
		}
		scope = retention.ScopePlatform
	default:
		verb := "Protected"
		if !on {
			verb = "Unprotected"
		}
		return a.runMark(cmd, nil, &on, verb)
	}
	req := retentionProtectRequest{Scope: scope, Platform: args[0], Protected: on}
	if scope == retention.ScopeStreamer {
		req.Username = args[1]
	}
	rules, err := vlapi.Request[retentionProtectRequest, []vlapi.RuleInfo](a.nc, "retention.protect", req)
	if err != nil {
		return err
	}
	what := req.Platform
	if req.Username != "" {
		what = req.Platform + " " + req.Username
	}
	if on {
		fmt.Printf("Every recording of %s is protected from cleanup.\n", what)
	} else {
		fmt.Printf("Removed the protection on %s. Recordings protected one by one stay protected.\n", what)
	}
	if len(*rules) > 0 {
		fmt.Println("Protected:")
		for _, r := range *rules {
			name := r.Platform
			if r.Username != "" {
				name += " " + r.Username
			}
			fmt.Printf("  %s (%d recordings, %s)\n", name, r.VODs, humanBytes(uint64(r.Bytes)))
		}
	}
	return nil
}
