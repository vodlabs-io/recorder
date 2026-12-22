package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/knadh/koanf/v2"
	flag "github.com/spf13/pflag"
	"github.com/zalando/go-keyring"

	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
)

// loginKeyApp is a daemon started on the config folder dir.
func loginKeyApp(t *testing.T, dir string) *App {
	t.Helper()
	lg, err := vllog.NewFileLogger(vlconfig.LoggerConfig{Mode: "off", Level: "info"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	fs := flag.NewFlagSet("vlrecd", flag.ContinueOnError)
	fs.String("config", filepath.Join(dir, "config.toml"), "")
	cfg, err := loadConfig(koanf.New("."), fs)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{log: lg, appCfg: cfg}
	a.cookieStore = platformauth.NewStore(
		platformauth.WithFilePath(filepath.Join(dir, "cookies.json")),
		platformauth.WithKeyFile(a.loginKeyFileChosen()))
	return a
}

var loginKeySession = platformauth.Session{Platform: "tiktok", Cookies: []platformauth.Cookie{{Name: "sessionid", Value: "v"}}}

func TestSetLoginKeyFileOutlivesARestart(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	a := loginKeyApp(t, dir)
	if err := a.cookieStore.Set(loginKeySession); err != nil {
		t.Fatal(err)
	}
	if err := a.SetLoginKeyFile(true); err != nil {
		t.Fatal(err)
	}

	keyring.MockInit() // the keychain, and the key in it, are gone
	a = loginKeyApp(t, dir)
	if p := a.cookieStore.KeyPlace(); !p.FileChosen || p.Kept != "file" {
		t.Errorf("after a restart the key is %+v, want the key file", p)
	}
	if !a.cookieStore.Has("tiktok") {
		t.Error("login lost")
	}

	if err := a.SetLoginKeyFile(false); err != nil {
		t.Fatal(err)
	}
	if p := loginKeyApp(t, dir).cookieStore.KeyPlace(); p.FileChosen || p.Kept != "keychain" {
		t.Errorf("after turning it off the key is %+v, want the keychain", p)
	}
}

// Logins already lost can't move, but the choice is kept for the next sign-in.
func TestSetLoginKeyFileKeepsTheChoiceWhenLoginsAreUnreadable(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	if err := loginKeyApp(t, dir).cookieStore.Set(loginKeySession); err != nil {
		t.Fatal(err)
	}
	keyring.MockInit()
	a := loginKeyApp(t, dir)
	if err := a.SetLoginKeyFile(true); !errors.Is(err, platformauth.ErrUnreadable) {
		t.Fatalf("error = %v, want ErrUnreadable", err)
	}
	if !loginKeyApp(t, dir).loginKeyFileChosen() {
		t.Error("the choice wasn't saved")
	}
}

func TestSetLoginKeyFileFailureSavesNothing(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cookies.key"), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := loginKeyApp(t, dir)
	if err := a.SetLoginKeyFile(true); err == nil || !strings.Contains(err.Error(), "cookies.key") {
		t.Fatalf("error = %v, want one naming cookies.key", err)
	}
	if loginKeyApp(t, dir).loginKeyFileChosen() {
		t.Error("the choice was saved anyway")
	}
}

func TestUnknownLoginKeyIsAuto(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[logins]\nkey = \"disk\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if loginKeyApp(t, dir).loginKeyFileChosen() {
		t.Error("an unknown value chose the key file")
	}
}
