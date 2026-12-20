package vlcli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/urfave/cli/v3"
	"github.com/vodlabs-io/recorder/internal/appproxy"
	"github.com/vodlabs-io/recorder/internal/vlapi"
)

func (a *App) proxyCommand() *cli.Command {
	return &cli.Command{
		Name:  "proxy",
		Usage: "Show or change the SOCKS5 proxy Recorder connects through",
		Description: "While the proxy is on, Recorder sends its connections through it: the VodLabs service, " +
			"live streams and the app's own downloads. It never connects directly instead: if the proxy fails, " +
			"those connections fail too. Connections to this computer stay direct. Platforms that stream over " +
			"WebRTC can't be recorded through a proxy. The username and password are kept in the system's " +
			"credential store, not in config.toml.",
		Before: a.connectDaemon,
		Flags:  []cli.Flag{jsonFlag()},
		Action: a.runProxyStatus,
		Commands: []*cli.Command{
			{
				Name:   "status",
				Usage:  "Show the proxy setting and whether it works",
				Flags:  []cli.Flag{jsonFlag()},
				Action: a.runProxyStatus,
			},
			{
				Name:      "set",
				Usage:     "Set the proxy and turn it on",
				ArgsUsage: "[socks5://username@host:port]",
				Description: "A link replaces the whole setting: give it as socks5://username:password@host:port, " +
					"username:password@host:port, host:port:username:password or host:port. Flags change only " +
					"what they name. Without the password in the link, you're asked for it; leave it empty to " +
					"keep the saved one.",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "host", Usage: "the proxy's host name or address"},
					&cli.IntFlag{Name: "port", Usage: "the proxy's port"},
					&cli.StringFlag{Name: "username", Aliases: []string{"u"}, Usage: "the proxy's username"},
					&cli.BoolFlag{Name: "password-stdin", Usage: "read the password from the first line of stdin"},
					&cli.BoolFlag{Name: "off", Usage: "save the setting but leave the proxy off"},
				},
				Action: a.runProxySet,
			},
			{
				Name:   "on",
				Usage:  "Turn the saved proxy on",
				Action: func(ctx context.Context, cmd *cli.Command) error { return a.runProxySwitch(cmd, true) },
			},
			{
				Name:   "off",
				Usage:  "Turn the proxy off, keeping its setting",
				Action: func(ctx context.Context, cmd *cli.Command) error { return a.runProxySwitch(cmd, false) },
			},
			{
				Name:   "test",
				Usage:  "Test the saved proxy, on or off",
				Flags:  []cli.Flag{jsonFlag()},
				Action: a.runProxyTest,
			},
			{
				Name:   "forget",
				Usage:  "Delete the saved username and password",
				Action: a.runProxyForget,
			},
		},
	}
}

func (a *App) getProxy() (*vlapi.ProxyState, error) {
	return vlapi.Request[any, vlapi.ProxyState](a.nc, "proxy.get", nil)
}

func (a *App) runProxyStatus(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "proxy"); err != nil {
		return err
	}
	st, err := a.getProxy()
	if err != nil {
		return err
	}
	if cmd.Bool("json") {
		return emitJSON(st)
	}
	printProxy(st)
	return nil
}

func (a *App) runProxySet(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 1, "proxy set"); err != nil {
		return err
	}
	cur, err := a.getProxy()
	if err != nil {
		return err
	}
	req := vlapi.ProxySetRequest{Enabled: !cmd.Bool("off"), Host: cur.Host, Port: cur.Port, Username: cur.Username}
	link := cmd.Args().First()
	if link != "" {
		s, err := appproxy.ParseLink(link)
		if err != nil {
			return err
		}
		req.Host, req.Port, req.Username = s.Host, s.Port, s.Username
		if s.Password != "" {
			req.Password = &s.Password
		}
	}
	if cmd.IsSet("host") {
		req.Host = cmd.String("host")
	}
	if cmd.IsSet("port") {
		req.Port = int(cmd.Int("port"))
	}
	if cmd.IsSet("username") {
		req.Username = cmd.String("username")
	}

	switch {
	case cmd.Bool("password-stdin"):
		if req.Username == "" {
			return errors.New("--password-stdin needs a username")
		}
		pw, err := readLine(bufio.NewReader(os.Stdin))
		if err != nil {
			return fmt.Errorf("failed to read the password: %w", err)
		}
		req.Password = &pw
	case req.Password == nil && req.Username != "" && (link != "" || cmd.IsSet("username")) && isatty.IsTerminal(os.Stdin.Fd()):
		prompt := "Password for " + req.Username
		if cur.HasPassword {
			prompt += " (empty keeps the saved one)"
		}
		pw, err := promptPassword(prompt + ": ")
		if err != nil {
			return err
		}
		if pw != "" || !cur.HasPassword {
			req.Password = &pw
		}
	}

	st, err := vlapi.Request[vlapi.ProxySetRequest, vlapi.ProxyState](a.nc, "proxy.set", req)
	if err != nil {
		return err
	}
	printProxy(st)
	if st.Enabled {
		return a.printProxyTest(false)
	}
	return nil
}

func (a *App) runProxySwitch(cmd *cli.Command, on bool) error {
	if err := rejectExtraArgs(cmd, 0, "proxy"); err != nil {
		return err
	}
	cur, err := a.getProxy()
	if err != nil {
		return err
	}
	if on && cur.Host == "" {
		return fmt.Errorf("no proxy is set; set one with '%s proxy set'", RootCommandName)
	}
	st, err := vlapi.Request[vlapi.ProxySetRequest, vlapi.ProxyState](a.nc, "proxy.set", vlapi.ProxySetRequest{
		Enabled: on, Host: cur.Host, Port: cur.Port, Username: cur.Username,
	})
	if err != nil {
		return err
	}
	printProxy(st)
	if on {
		return a.printProxyTest(false)
	}
	return nil
}

func (a *App) runProxyTest(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "proxy test"); err != nil {
		return err
	}
	return a.printProxyTest(cmd.Bool("json"))
}

// printProxyTest tests the saved proxy and says how it went. A failed test is
// an error, for scripts.
func (a *App) printProxyTest(asJSON bool) error {
	if !asJSON {
		fmt.Println("Testing the proxy…")
	}
	res, err := vlapi.Request[vlapi.ProxyTestRequest, appproxy.Result](a.nc, "proxy.test", vlapi.ProxyTestRequest{})
	if err != nil {
		return err
	}
	if asJSON {
		if err := emitJSON(res); err != nil {
			return err
		}
	} else if res.OK {
		fmt.Printf("It works: an encrypted connection through the proxy took %d ms.\n", res.Millis)
	}
	if !res.OK {
		return fmt.Errorf("the proxy test failed at %s: %s", proxyStepText(res.Step), res.Error)
	}
	return nil
}

func (a *App) runProxyForget(ctx context.Context, cmd *cli.Command) error {
	if err := rejectExtraArgs(cmd, 0, "proxy forget"); err != nil {
		return err
	}
	st, err := vlapi.Request[any, vlapi.ProxyState](a.nc, "proxy.forget", nil)
	if err != nil {
		return err
	}
	fmt.Println("The proxy's username and password are deleted.")
	printProxy(st)
	return nil
}

func printProxy(st *vlapi.ProxyState) {
	if !st.Available {
		fmt.Println("Proxy:   not available in a container; set HTTPS_PROXY=socks5://username:password@host:port in its environment")
		return
	}
	server := "not set"
	if st.Host != "" {
		server = appproxy.Settings{Host: st.Host, Port: st.Port}.Address()
	}
	state := "off"
	if st.Enabled {
		state = "on"
	}
	fmt.Printf("Proxy:   %s (SOCKS5 %s)\n", state, server)
	switch {
	case st.Username != "" && st.HasPassword:
		fmt.Printf("Login:   %s, password saved\n", st.Username)
	case st.Username != "":
		fmt.Printf("Login:   %s, no password\n", st.Username)
	case st.LoginError != "":
		fmt.Printf("Login:   saved, but it can't be read: %s\n", st.LoginError)
	}
	if !st.Enabled {
		return
	}
	s := st.Status
	switch s.State {
	case "ok":
		fmt.Printf("Status:  working (tested %s)\n", clock(s.CheckedAt))
	case "checking":
		fmt.Println("Status:  testing…")
	case "failing":
		fmt.Printf("Status:  not working, at %s: %s\n", proxyStepText(s.Step), s.Error)
		fmt.Println("         Recorder connects to nothing outside this computer until it works.")
	}
	if s.WebRTCRefusedAt > 0 {
		fmt.Printf("WebRTC:  a recording was refused at %s: its platform streams over WebRTC, which the proxy can't carry\n", clock(s.WebRTCRefusedAt))
	}
	if s.RelayError != "" {
		fmt.Printf("Relay:   %s\n", s.RelayError)
	}
}

func clock(unix int64) string {
	if unix == 0 {
		return "-"
	}
	return time.Unix(unix, 0).Format("15:04:05")
}

// proxyStepText names a test step for a sentence.
func proxyStepText(step string) string {
	switch step {
	case appproxy.StepCredentials:
		return "reading the saved login"
	case appproxy.StepServer:
		return "reaching the proxy"
	case appproxy.StepSOCKS:
		return "speaking SOCKS5 with it"
	case appproxy.StepLogin:
		return "signing in"
	case appproxy.StepConnect:
		return "connecting through it"
	case appproxy.StepTLS:
		return "an encrypted connection through it"
	}
	return "the test"
}

// promptPassword asks for a password on the terminal without showing it.
func promptPassword(prompt string) (string, error) {
	restore, err := noEcho(os.Stdin)
	if err != nil {
		return "", fmt.Errorf("can't hide the password as you type it here (%v); use --password-stdin", err)
	}
	fmt.Fprint(os.Stderr, prompt)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	type line struct {
		s   string
		err error
	}
	got := make(chan line, 1)
	go func() {
		s, err := readLine(bufio.NewReader(os.Stdin))
		got <- line{s, err}
	}()
	select {
	case l := <-got:
		restore()
		fmt.Fprintln(os.Stderr)
		return l.s, l.err
	case <-sig:
		restore()
		fmt.Fprintln(os.Stderr)
		return "", errors.New("cancelled")
	}
}

// readLine reads one line, without its line ending. Spaces are kept: they
// may be part of a password.
func readLine(r *bufio.Reader) (string, error) {
	s, err := r.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && s != "") {
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r"), nil
}
