package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vodlabs-io/recorder/internal/appproxy"
	"github.com/vodlabs-io/recorder/internal/vlapi"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
	"github.com/zalando/go-keyring"
)

func proxyTestApp(t *testing.T) *App {
	t.Helper()
	keyring.MockInit()
	t.Cleanup(func() { appproxy.Apply(appproxy.Settings{}, nil) })
	lg, err := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "off", Level: "info"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[processing]\nscan_dirs = [\"/vods\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{log: lg}
	a.appCfg.Daemon.ConfigFilePath = path
	return a
}

func ptr(s string) *string { return &s }

func TestSetProxyKeepsThePasswordOutOfTheConfigAndTheAPI(t *testing.T) {
	a := proxyTestApp(t)
	st, err := a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "Proxy.Example", Port: 1080, Username: "alice", Password: ptr("hunter2-secret")})
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Host != "proxy.example" || st.Username != "alice" || !st.HasPassword {
		t.Fatalf("state %+v", st)
	}
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "hunter2") {
		t.Fatalf("proxy.get shows the password: %s", b)
	}
	file, _ := os.ReadFile(a.appCfg.Daemon.ConfigFilePath)
	if strings.Contains(string(file), "hunter2") || strings.Contains(string(file), "alice") {
		t.Fatalf("config.toml holds the login:\n%s", file)
	}
	for _, want := range []string{"enabled = true", `host = "proxy.example"`, "port = 1080", "auth = true", "scan_dirs"} {
		if !strings.Contains(string(file), want) {
			t.Errorf("config.toml lacks %q:\n%s", want, file)
		}
	}
	if s, err := appproxy.Current(); err != nil || !s.Enabled || s.Password != "hunter2-secret" {
		t.Fatalf("applied %+v, %v", s, err)
	}

	// A restarted daemon reads the same setting back.
	b2 := &App{log: a.log}
	b2.appCfg.Daemon.ConfigFilePath = a.appCfg.Daemon.ConfigFilePath
	b2.appCfg.Proxy = a.appCfg.Proxy
	appproxy.Apply(appproxy.Settings{}, nil)
	b2.loadProxy()
	if s, err := appproxy.Current(); err != nil || s.Username != "alice" || s.Password != "hunter2-secret" {
		t.Fatalf("after restart %+v, %v", s, err)
	}
}

func TestSetProxyWithoutAPasswordKeepsTheSavedOne(t *testing.T) {
	a := proxyTestApp(t)
	if _, err := a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1080, Username: "alice", Password: ptr("secret")}); err != nil {
		t.Fatal(err)
	}
	// A new session username keeps the password, as many providers expect.
	if _, err := a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1081, Username: "alice-session-2"}); err != nil {
		t.Fatal(err)
	}
	if s, _ := appproxy.Current(); s.Username != "alice-session-2" || s.Password != "secret" || s.Port != 1081 {
		t.Fatalf("applied %+v", s)
	}
	// An empty password, sent, is an empty password.
	if _, err := a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1081, Username: "alice", Password: ptr("")}); err != nil {
		t.Fatal(err)
	}
	if s, _ := appproxy.Current(); s.Password != "" {
		t.Fatalf("password %q", s.Password)
	}
}

func TestClearingTheUsernameDeletesTheLogin(t *testing.T) {
	a := proxyTestApp(t)
	a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1080, Username: "alice", Password: ptr("secret")})
	st, err := a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1080})
	if err != nil {
		t.Fatal(err)
	}
	if st.Username != "" || st.HasPassword || a.appCfg.Proxy.Auth {
		t.Fatalf("state %+v, auth %v", st, a.appCfg.Proxy.Auth)
	}
	if _, _, err := appproxy.LoadCredentials(a.proxyAccount()); !errors.Is(err, appproxy.ErrNoCredentials) {
		t.Fatalf("credential store still has the login: %v", err)
	}
}

func TestForgetProxyLogin(t *testing.T) {
	a := proxyTestApp(t)
	a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1080, Username: "alice", Password: ptr("secret")})
	st, err := a.ForgetProxyLogin()
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Username != "" || a.appCfg.Proxy.Auth {
		t.Fatalf("state %+v", st)
	}
	if s, err := appproxy.Current(); err != nil || !s.Enabled || s.Username != "" {
		t.Fatalf("applied %+v %v", s, err)
	}
}

// The app reads the setting again when setting_rev changes: a server changed
// with `vod proxy` while the proxy is off moves nothing else in the status.
func TestSavingTheProxySettingMovesSettingRev(t *testing.T) {
	a := proxyTestApp(t)
	rev := func() uint64 { return appproxy.GetStatus().SettingRev }
	before := rev()
	for i, host := range []string{"p.example", "q.example"} {
		if _, err := a.SetProxy(vlapi.ProxySetRequest{Host: host, Port: 1080}); err != nil {
			t.Fatal(err)
		}
		if got := rev(); got != before+uint64(i)+1 {
			t.Fatalf("setting_rev %d after saving %s, want %d", got, host, before+uint64(i)+1)
		}
	}
}

func TestSetProxyRefuses(t *testing.T) {
	a := proxyTestApp(t)
	a.appCfg.Proxy.RelayPort = 51234
	tests := []struct {
		name  string
		req   vlapi.ProxySetRequest
		field string
	}{
		{"no host", vlapi.ProxySetRequest{Enabled: true, Port: 1080}, "host"},
		{"a URL as the host", vlapi.ProxySetRequest{Enabled: true, Host: "socks5://p.example", Port: 1080}, "host"},
		{"no port", vlapi.ProxySetRequest{Enabled: true, Host: "p.example"}, "port"},
		{"the relay itself", vlapi.ProxySetRequest{Enabled: true, Host: "127.0.0.1", Port: 51234}, "port"},
		{"a password alone", vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1080, Password: ptr("x")}, "username"},
	}
	for _, tt := range tests {
		_, err := a.SetProxy(tt.req)
		var fe *appproxy.FieldError
		if !errors.As(err, &fe) || fe.Field != tt.field {
			t.Errorf("%s: err %v, want a %s error", tt.name, err, tt.field)
		}
	}
	if a.appCfg.Proxy.Enabled || appproxy.On() {
		t.Fatal("a refused setting was applied")
	}
}

func TestSetProxyWithoutACredentialStore(t *testing.T) {
	a := proxyTestApp(t)
	keyring.MockInitWithError(keyring.ErrUnsupportedPlatform)
	_, err := a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1080, Username: "alice", Password: ptr("secret")})
	var fe *appproxy.FieldError
	if !errors.As(err, &fe) || fe.Field != "password" || !strings.Contains(fe.Message, "HTTPS_PROXY") {
		t.Fatalf("err %v", err)
	}
	if a.appCfg.Proxy.Enabled || appproxy.On() {
		t.Fatal("the proxy went on without its login")
	}
	// A proxy without a login needs no credential store.
	if _, err := a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1080}); err != nil {
		t.Fatal(err)
	}
}

func TestSetProxyInAContainer(t *testing.T) {
	a := proxyTestApp(t)
	t.Setenv("VLREC_CONTAINER", "1")
	if _, err := a.SetProxy(vlapi.ProxySetRequest{Enabled: true, Host: "p.example", Port: 1080}); err == nil {
		t.Fatal("set in a container")
	}
	if a.Proxy().Available {
		t.Fatal("available in a container")
	}
}

func TestTestProxyUsesTheFormOrTheSavedSetting(t *testing.T) {
	a := proxyTestApp(t)
	// A closed port fails at the server step, wherever the setting came from.
	res, err := a.TestProxy(context.Background(), &vlapi.ProxySetRequest{Host: "127.0.0.1", Port: 1})
	if err != nil || res.OK || res.Step != appproxy.StepServer {
		t.Fatalf("form: %+v %v", res, err)
	}
	a.appCfg.Proxy = vlconfig.ProxyConfig{Host: "127.0.0.1", Port: 1, Auth: true}
	res, err = a.TestProxy(context.Background(), nil)
	if err != nil || res.Step != appproxy.StepCredentials {
		t.Fatalf("saved, without its login: %+v %v", res, err)
	}
}
