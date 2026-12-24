package vlcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/urfave/cli/v3"

	"github.com/vodlabs-io/recorder/internal/cloud"
	"github.com/vodlabs-io/recorder/internal/follows"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlapi"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

const importArgsUsage = "<platform> [<username>…]"

// errImportUnsupported is what the import gets from a daemon older than it.
var errImportUnsupported = fmt.Errorf(
	"the running daemon can't import follows yet; restart it with '%s restart'", RootCommandName)

func (a *App) importCommand() *cli.Command {
	return &cli.Command{
		Name:      "import",
		Usage:     "Add the streamers you follow on a platform you're signed in to",
		ArgsUsage: importArgsUsage,
		Description: "Lists the accounts you follow on the platform, and adds the ones you name, the " +
			"first few with --first, or all of them with --all. Sign in with '" + RootCommandName +
			" login <platform>' first.\n\n" +
			"The list is read on this device. It isn't stored or sent to VodLabs.",
		Before: a.connectDaemon,
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "all", Usage: "Add everyone you follow"},
			&cli.IntFlag{Name: "first", HideDefault: true, Usage: "Add the first `N` who aren't added yet, in the platform's order"},
			&cli.StringSliceFlag{Name: "tag", Usage: "Tag the added streamers; repeat it for more tags"},
			&cli.BoolFlag{Name: "no-record", Usage: "Watch the added streamers without recording them"},
			jsonFlag(),
		},
		Action: a.runImport,
	}
}

// followedAccount is a followed account as the import lists it.
type followedAccount struct {
	follows.Account
	// Tracked is whether this recorder has the streamer already.
	Tracked bool `json:"tracked"`
}

// importList is what the import prints with --json when it adds no one.
type importList struct {
	Accounts []followedAccount `json:"accounts"`
	Skipped  int               `json:"skipped"`
	// SlotsFree is how many more streamers can be tracked; null when the
	// service hasn't said.
	SlotsFree *int `json:"slots_free"`
}

func (a *App) runImport(ctx context.Context, cmd *cli.Command) error {
	args := cmd.Args().Slice()
	if len(args) == 0 {
		return a.importUsage()
	}
	platform, names := strings.ToLower(args[0]), args[1:]
	all, first := cmd.Bool("all"), int(cmd.Int("first"))
	switch {
	case all && (first > 0 || len(names) > 0), first > 0 && len(names) > 0:
		return errors.New("name the accounts to add, or use --first or --all, not more than one of them")
	case cmd.IsSet("first") && first <= 0:
		return errors.New("--first takes a number above 0")
	}
	adding := all || first > 0 || len(names) > 0

	list, err := a.readFollows(ctx, platform)
	if err != nil {
		return err
	}
	if !adding {
		if cmd.Bool("json") {
			return emitJSON(list)
		}
		return printFollows(platform, list)
	}

	picks, err := pickFollows(list, names, first)
	if err != nil {
		return err
	}
	if len(picks) == 0 {
		if cmd.Bool("json") {
			return emitJSON(vlapi.AddManyResponse{Results: []vlapi.AddManyResult{}})
		}
		fmt.Println("No one to add: they're all in your list already.")
		return nil
	}
	if free := list.SlotsFree; free != nil && len(picks) > *free {
		if *free <= 0 {
			return errors.New("every slot is used; remove a streamer you no longer need first")
		}
		return fmt.Errorf("that's %d streamers, and only %d slots are free. Add --first %d, or name the ones you want",
			len(picks), *free, *free)
	}

	req := vlapi.AddManyRequest{Tags: cmd.StringSlice("tag"), RecordOff: cmd.Bool("no-record")}
	for _, u := range picks {
		req.Streamers = append(req.Streamers, streamer.StreamerKey{Platform: platform, Username: u})
	}
	var res vlapi.AddManyResponse
	for len(req.Streamers) > 0 {
		part := req
		part.Streamers = req.Streamers[:min(len(req.Streamers), vlapi.AddManyMax)]
		req.Streamers = req.Streamers[len(part.Streamers):]
		r, err := importRequest[vlapi.AddManyRequest, vlapi.AddManyResponse](a.nc, "streamer.add_many", part)
		if err != nil {
			return err
		}
		res.Results = append(res.Results, r.Results...)
	}
	if cmd.Bool("json") {
		return emitJSON(res)
	}
	printAdded(res.Results)
	return nil
}

// importRequest is vlapi.Request for the import's subjects, telling an older
// daemon apart from a daemon that isn't running.
func importRequest[Req, Res any](nc *nats.Conn, subject string, req Req) (*Res, error) {
	res, err := vlapi.Request[Req, Res](nc, subject, req)
	if errors.Is(err, nats.ErrNoResponders) {
		return nil, errImportUnsupported
	}
	return res, err
}

// importUsage names the platforms an import can read, for a call without one.
func (a *App) importUsage() error {
	usage := fmt.Sprintf("missing platform\nusage: %s import %s", RootCommandName, importArgsUsage)
	res, err := vlapi.Request[any, []vlconfig.Platform](a.nc, "platforms", nil)
	if err != nil {
		return err
	}
	var names []string
	for _, p := range *res {
		if len(p.Follows) > 0 {
			names = append(names, p.Name)
		}
	}
	if len(names) > 0 {
		usage += "\nplatforms: " + strings.Join(names, ", ")
	}
	return errors.New(usage)
}

// readFollows reads everyone the user follows on platform, each once.
func (a *App) readFollows(ctx context.Context, platform string) (importList, error) {
	list := importList{Accounts: []followedAccount{}}
	tracked := make(map[string]bool)
	items, err := vlapi.Request[any, []streamerListItem](a.nc, "streamer.list", nil)
	if err != nil {
		return list, err
	}
	for _, it := range *items {
		if it.Platform == platform {
			tracked[strings.ToLower(it.Username)] = true
		}
	}
	list.SlotsFree = a.slotsFree(ctx, len(*items))

	seen := make(map[string]bool)
	for page := ""; ; {
		res, err := importRequest[vlapi.FollowsRequest, vlapi.FollowsResponse](
			a.nc, "platformlogin.follows", vlapi.FollowsRequest{Platform: platform, Page: page})
		if err != nil {
			return list, err
		}
		list.Skipped += res.Skipped
		for _, acc := range res.Accounts {
			if !seen[acc.Username] {
				seen[acc.Username] = true
				list.Accounts = append(list.Accounts, followedAccount{Account: acc, Tracked: tracked[acc.Username]})
			}
		}
		if res.Next == "" || res.Next == page {
			return list, nil
		}
		page = res.Next
	}
}

// slotsFree is how many streamers can be tracked beside the ones already
// listed, or nil when the service hasn't said.
func (a *App) slotsFree(ctx context.Context, listed int) *int {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	js, err := jetstream.New(a.nc)
	if err != nil {
		return nil
	}
	kv, err := js.KeyValue(ctx, "streamers")
	if err != nil {
		return nil
	}
	entry, err := kv.Get(ctx, serviceStateKey)
	if err != nil {
		return nil
	}
	var st struct {
		Limits *cloud.Limits `json:"limits"`
	}
	if json.Unmarshal(entry.Value(), &st) != nil || st.Limits == nil {
		return nil
	}
	free := max(0, st.Limits.Available-listed)
	return &free
}

// pickFollows returns the usernames to add: the ones named, else the first ones
// of the list that aren't tracked, or all of those when first is 0.
func pickFollows(list importList, names []string, first int) ([]string, error) {
	var picks []string
	if len(names) > 0 {
		var unknown []string
		for _, n := range names {
			u := strings.ToLower(strings.TrimPrefix(n, "@"))
			i := slices.IndexFunc(list.Accounts, func(a followedAccount) bool { return a.Username == u })
			switch {
			case i < 0:
				unknown = append(unknown, n)
			case !list.Accounts[i].Tracked && !slices.Contains(picks, u):
				picks = append(picks, u)
			}
		}
		if len(unknown) > 0 {
			return nil, fmt.Errorf("you don't follow %s there; '%s streamer add' takes anyone",
				strings.Join(unknown, ", "), RootCommandName)
		}
		return picks, nil
	}
	for _, a := range list.Accounts {
		if first > 0 && len(picks) == first {
			break
		}
		if !a.Tracked {
			picks = append(picks, a.Username)
		}
	}
	return picks, nil
}

func printFollows(platform string, list importList) error {
	if len(list.Accounts) == 0 {
		if list.Skipped > 0 {
			fmt.Println("None of the accounts you follow there can be recorded.")
		} else {
			fmt.Println("You don't follow anyone there yet.")
		}
		return nil
	}
	w := newTable()
	fmt.Fprintln(w, "USERNAME\tNAME\tLIVE\tADDED")
	open := 0
	for _, a := range list.Accounts {
		if !a.Tracked {
			open++
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", a.Username, dash(a.Name), yesNo(a.Live), yesNo(a.Tracked))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Printf("\n%d accounts, %d not added yet", len(list.Accounts), open)
	if list.SlotsFree != nil {
		fmt.Printf(", %d slots free", *list.SlotsFree)
	}
	fmt.Println(".")
	if open > 0 {
		cmd := RootCommandName + " import " + platform
		fmt.Printf("Add them with '%s --all', or some with '%s --first N' or '%s <username>…'.\n", cmd, cmd, cmd)
	}
	return nil
}

func printAdded(results []vlapi.AddManyResult) {
	added := 0
	for _, r := range results {
		switch r.Result {
		case vlapi.AddManyAdded:
			added++
		case vlapi.AddManyAlready:
			fmt.Printf("%s: already added\n", r.StreamerKey)
		default:
			fmt.Printf("%s: %s\n", r.StreamerKey, r.Message)
		}
	}
	noun := "streamers"
	if added == 1 {
		noun = "streamer"
	}
	fmt.Printf("Added %d %s.\n", added, noun)
}
