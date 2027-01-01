package vlapi

import (
	"path/filepath"
	"testing"

	"github.com/nats-io/nats.go/micro"
	"github.com/zalando/go-keyring"

	"github.com/vodlabs-io/recorder/internal/platformauth"
)

// storeLoginKey applies the choice to the store, without the daemon's config.
type storeLoginKey struct{ *platformauth.Store }

func (s storeLoginKey) SetLoginKeyFile(on bool) error { return s.UseKeyFile(on) }

func TestLoginKeyEndpoints(t *testing.T) {
	keyring.MockInit()
	nc, _ := newTestNATSKV(t)
	dir := t.TempDir()
	open := func() *Service {
		return &Service{cookies: platformauth.NewStore(platformauth.WithFilePath(filepath.Join(dir, "cookies.json")))}
	}
	s := open()
	ms, err := micro.AddService(nc, micro.Config{Name: "test", Version: "0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	g := ms.AddGroup("platformlogin")
	g.AddEndpoint("key", micro.HandlerFunc(func(r micro.Request) { s.handleGetLoginKey(r) }))
	g.AddEndpoint("set_key", micro.HandlerFunc(func(r micro.Request) { s.handleSetLoginKey(r) }))
	get := func() LoginKeyState {
		t.Helper()
		st, err := Request[any, LoginKeyState](nc, "platformlogin.key", nil)
		if err != nil {
			t.Fatal(err)
		}
		return *st
	}
	set := func(file bool) (*LoginKeyState, error) {
		return Request[map[string]bool, LoginKeyState](nc, "platformlogin.set_key", map[string]bool{"file": file})
	}

	if _, err := set(true); err == nil {
		t.Error("set_key succeeded before the daemon installed its controller")
	}
	s.SetLoginKeyController(storeLoginKey{s.cookies})
	if err := s.cookies.Set(platformauth.Session{Platform: "tiktok", Cookies: []platformauth.Cookie{{Name: "sessionid", Value: "v"}}}); err != nil {
		t.Fatal(err)
	}
	if st := get(); st.FileChosen || st.Kept != "keychain" {
		t.Errorf("before = %+v, want the keychain", st)
	}

	if _, err := Request[map[string]string, LoginKeyState](nc, "platformlogin.set_key", map[string]string{}); err == nil {
		t.Error("set_key took a request that names no choice")
	}
	st, err := set(true)
	if err != nil {
		t.Fatal(err)
	}
	want := platformauth.KeyPlace{FileChosen: true, Kept: "file", File: filepath.Join(dir, "cookies.key")}
	if st.KeyPlace != want || st.Pending != "" {
		t.Errorf("set_key = %+v, want %+v", st, want)
	}
	if got := get(); got.KeyPlace != want {
		t.Errorf("after = %+v, want %+v", got, want)
	}

	// Logins that can't be moved don't undo the choice.
	if _, err := set(false); err != nil {
		t.Fatal(err)
	}
	keyring.MockInit()
	s = open()
	s.SetLoginKeyController(storeLoginKey{s.cookies})
	if st, err = set(true); err != nil || st.Pending == "" || !st.FileChosen {
		t.Errorf("with unreadable logins = %+v, %v; want the choice and a reason", st, err)
	}
}
