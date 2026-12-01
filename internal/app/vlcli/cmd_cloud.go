package vlcli

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"time"

	"github.com/urfave/cli/v3"
	"github.com/vodlabs-io/recorder/internal/account"
	"github.com/vodlabs-io/recorder/internal/vlapi"
)

func (a *App) cloudCommand() *cli.Command {
	return &cli.Command{
		Name:   "cloud",
		Usage:  "Per-platform polling intervals reported by the VodLabs service",
		Before: a.connectDaemon,
		Flags:  []cli.Flag{jsonFlag()},
		Action: a.runCloud,
		// Signing in is for Sharing, which is in a closed test: kept out of
		// the help until it opens.
		Commands: []*cli.Command{
			{
				Name:   "login",
				Usage:  "Sign this recorder in to your VodLabs account (opens the browser)",
				Hidden: true,
				Action: a.runCloudLogin,
			},
			{
				Name:   "logout",
				Usage:  "Sign this recorder out of your VodLabs account",
				Hidden: true,
				Action: a.runCloudLogout,
			},
			{
				Name:   "status",
				Usage:  "Show which VodLabs account this recorder is signed in to",
				Hidden: true,
				Flags:  []cli.Flag{jsonFlag()},
				Action: a.runCloudStatus,
			},
		},
	}
}

type linkStatusReq struct {
	Refresh bool `json:"refresh"`
}

// runCloudLogin signs the recorder in: the daemon asks for a code, the user
// confirms it on the page this opens, and the daemon watches for that. The
// recorder's own key is the credential, so it stays signed in until `vod
// cloud logout` or until it is unlinked on the account page.
func (a *App) runCloudLogin(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "cloud login"); err != nil {
		return err
	}
	status, err := vlapi.Request[linkStatusReq, account.State](
		a.nc, "cloud.link.status", linkStatusReq{Refresh: true})
	if err != nil {
		return err
	}
	if status.Linked {
		fmt.Printf("Already signed in as %s\n", status.Email)
		return nil
	}
	start, err := vlapi.Request[any, account.Started](a.nc, "cloud.link.start", nil)
	if err != nil {
		return err
	}

	fmt.Println("To sign in, confirm this recorder in your browser:")
	fmt.Printf("\n    %s\n\n", start.URL)
	fmt.Printf("Code: %s (expires in %s)\n", start.Code, formatSeconds(start.ExpiresIn))
	if openBrowser(start.URL) {
		fmt.Println("Opened your browser. Waiting for confirmation...")
	} else {
		fmt.Println("Open the address above in any browser. Waiting for confirmation...")
	}

	deadline := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
		status, err := vlapi.Request[linkStatusReq, account.State](
			a.nc, "cloud.link.status", linkStatusReq{})
		if err != nil {
			continue
		}
		if status.Linked {
			fmt.Printf("Signed in as %s\n", status.Email)
			return nil
		}
	}
	return fmt.Errorf("sign-in was not confirmed before the code expired; run `%s cloud login` again", RootCommandName)
}

func (a *App) runCloudLogout(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "cloud logout"); err != nil {
		return err
	}
	if _, err := vlapi.Request[any, string](a.nc, "cloud.link.signout", nil); err != nil {
		return err
	}
	fmt.Println("Signed out. Anything this recorder shared is no longer listed.")
	return nil
}

func (a *App) runCloudStatus(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "cloud status"); err != nil {
		return err
	}
	status, err := vlapi.Request[linkStatusReq, account.State](
		a.nc, "cloud.link.status", linkStatusReq{Refresh: true})
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		return emitJSON(status)
	}
	if status.Linked {
		fmt.Printf("Signed in as %s\n", status.Email)
	} else {
		fmt.Printf("Not signed in. Run `%s cloud login` to sign in.\n", RootCommandName)
	}
	return nil
}

// openBrowser opens url in the default browser, best effort.
func openBrowser(url string) bool {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", url)
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		c = exec.Command("xdg-open", url)
	}
	return c.Start() == nil
}

func (a *App) runCloud(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "cloud"); err != nil {
		return err
	}
	res, err := vlapi.Request[any, vlapi.CloudIntervals](a.nc, "cloud.intervals", nil)
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		return emitJSON(res)
	}

	if res.TargetSeconds > 0 {
		fmt.Printf("Target interval: %s\n\n", formatSeconds(res.TargetSeconds))
	}

	tw := newTable()
	fmt.Fprintln(tw, "PLATFORM\tINTERVAL\tUPDATED")
	for _, pi := range res.Intervals {
		interval := "unknown"
		if pi.EstimatedSeconds != nil {
			interval = formatSeconds(*pi.EstimatedSeconds)
		}
		updated := "—"
		if pi.UpdatedAt != nil {
			updated = formatAgo(time.Since(time.Unix(*pi.UpdatedAt, 0)))
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", pi.Platform, interval, updated)
	}
	return tw.Flush()
}

// formatSeconds renders a whole number of seconds as a compact duration (e.g. "4m32s").
func formatSeconds(sec int) string {
	return (time.Duration(sec) * time.Second).String()
}

// formatAgo renders elapsed time as "<duration> ago".
func formatAgo(d time.Duration) string {
	if d < time.Second {
		return "just now"
	}
	return d.Round(time.Second).String() + " ago"
}
