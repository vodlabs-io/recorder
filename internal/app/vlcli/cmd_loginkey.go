package vlcli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/urfave/cli/v3"
	"github.com/vodlabs-io/recorder/internal/vlapi"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

func (a *App) configLoginKeyCommand() *cli.Command {
	return &cli.Command{
		Name:      "login-key",
		Usage:     "Show, or choose, where the key that encrypts your platform logins is kept",
		ArgsUsage: "[auto|file]",
		Description: "auto (the default) uses the system keychain or, where there is none, a key made from this " +
			"machine's ID and the recorder's home folder.\n\n" +
			"file uses a random key in cookies.key, next to the logins. They then survive a new machine ID " +
			"or a changed HOME, as on a server that is recreated, but anyone who gets a copy of the " +
			"recorder's settings folder can use them.\n\n" +
			"Logins stored already move to the key you choose. Logins that can't be read any more don't: " +
			"sign in again after choosing.",
		Action: a.runConfigLoginKey,
	}
}

func (a *App) runConfigLoginKey(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 1, "config login-key"); err != nil {
		return err
	}
	var st *vlapi.LoginKeyState
	var err error
	switch arg := strings.ToLower(cmd.Args().First()); arg {
	case "":
		st, err = vlapi.Request[any, vlapi.LoginKeyState](a.nc, "platformlogin.key", nil)
	case vlconfig.LoginKeyAuto, vlconfig.LoginKeyFile:
		st, err = vlapi.Request[map[string]bool, vlapi.LoginKeyState](a.nc, "platformlogin.set_key",
			map[string]bool{"file": arg == vlconfig.LoginKeyFile})
		if err == nil && st.FileChosen {
			fmt.Fprintln(os.Stderr, loginKeyFileWarning)
		}
	default:
		return fmt.Errorf("expected auto or file, not %q", arg)
	}
	if err != nil {
		return err
	}
	fmt.Print(loginKeySummary(*st))
	return nil
}

const loginKeyFileWarning = "Warning: the key is kept next to your logins. Anyone who gets a copy of the recorder's " +
	"settings folder, such as a backup of it, can use your platform logins. Keep that folder private. " +
	"'" + RootCommandName + " config login-key auto' undoes this."

// loginKeySummary is what `vod config login-key` prints.
func loginKeySummary(st vlapi.LoginKeyState) string {
	setting := vlconfig.LoginKeyAuto
	if st.FileChosen {
		setting = vlconfig.LoginKeyFile
	}
	out := fmt.Sprintf("Login key: %s\n", setting)
	switch {
	case st.Pending != "":
		out += fmt.Sprintf("The logins stored now didn't move: %s\n", st.Pending)
	case st.Kept == "":
		out += "No platform logins stored yet.\n"
	default:
		out += fmt.Sprintf("Stored logins: %s\n", loginKeyPlace(st))
	}
	return out
}

// loginKeyPlace says where the key of the stored logins is kept, and what that
// means for them.
func loginKeyPlace(st vlapi.LoginKeyState) string {
	switch st.Kept {
	case "keychain":
		return "in the system keychain"
	case "machine":
		return "made from this machine's ID and home folder; if either changes, the logins can't be read. " +
			"To keep them through that: " + RootCommandName + " config login-key file"
	case "file":
		return "in " + st.File + "; anyone with a copy of that folder can use the logins"
	default:
		return st.Kept
	}
}
