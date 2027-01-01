package appproxy

import (
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// fakeKeychain is an in-memory credential store.
type fakeKeychain struct {
	mu    sync.Mutex
	items map[string]string
	err   error         // returned by every call when set
	block chan struct{} // Get waits on it when set
	onGet func()
}

func useFakeKeychain(t *testing.T) *fakeKeychain {
	t.Helper()
	f := &fakeKeychain{items: map[string]string{}}
	prev := keychain
	keychain = f
	t.Cleanup(func() { keychain = prev })
	return f
}

func (f *fakeKeychain) Get(service, user string) (string, error) {
	if f.onGet != nil {
		f.onGet()
	}
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	v, ok := f.items[service+"|"+user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (f *fakeKeychain) Set(service, user, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.items[service+"|"+user] = password
	return nil
}

func (f *fakeKeychain) Delete(service, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if _, ok := f.items[service+"|"+user]; !ok {
		return keyring.ErrNotFound
	}
	delete(f.items, service+"|"+user)
	return nil
}

func TestCredentialsRoundTrip(t *testing.T) {
	f := useFakeKeychain(t)
	if _, _, err := LoadCredentials("/a/config.toml"); !errors.Is(err, ErrNoCredentials) {
		t.Fatalf("empty store: %v", err)
	}
	if err := SaveCredentials("/a/config.toml", "alice", `p"w\:@`); err != nil {
		t.Fatal(err)
	}
	if err := SaveCredentials("/b/config.toml", "bob", "other"); err != nil {
		t.Fatal(err)
	}
	u, p, err := LoadCredentials("/a/config.toml")
	if err != nil || u != "alice" || p != `p"w\:@` {
		t.Fatalf("load = %q %q %v", u, p, err)
	}
	for k := range f.items {
		if !strings.HasPrefix(k, keychainService+"|") {
			t.Errorf("item %q outside the service", k)
		}
	}
	if err := DeleteCredentials("/a/config.toml"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteCredentials("/a/config.toml"); err != nil {
		t.Fatalf("deleting nothing: %v", err)
	}
	if u, _, _ := LoadCredentials("/b/config.toml"); u != "bob" {
		t.Fatal("another profile's login went too")
	}
}

func TestCredentialsFailures(t *testing.T) {
	f := useFakeKeychain(t)
	f.items[keychainService+"|/c"] = "not json"
	if _, _, err := LoadCredentials("/c"); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("damaged: %v", err)
	}

	f.err = keyring.ErrUnsupportedPlatform
	if err := SaveCredentials("/c", "u", "p"); !errors.Is(err, ErrNoKeychain) {
		t.Fatalf("no keychain: %v", err)
	}
	f.err = errors.New("dbus: no secret service")
	if err := SaveCredentials("/c", "u", "p"); !errors.Is(err, ErrNoKeychain) || !strings.Contains(err.Error(), "dbus") {
		t.Fatalf("broken keychain: %v", err)
	}

	f.err = nil
	f.block = make(chan struct{})
	defer close(f.block)
	prev := keychainTimeout
	keychainTimeout = 50 * time.Millisecond
	defer func() { keychainTimeout = prev }()
	if _, _, err := LoadCredentials("/c"); !errors.Is(err, errKeychainTimeout) {
		t.Fatalf("locked keychain: %v", err)
	}
}

func TestLoad(t *testing.T) {
	useFakeKeychain(t)
	SaveCredentials("/cfg", "alice", "secret")

	s, err := Load(Saved{Enabled: true, Host: "P.example", Port: 1080, Auth: true}, "/cfg")
	if err != nil || s.Host != "p.example" || s.Username != "alice" || s.Password != "secret" {
		t.Fatalf("load = %+v, %v", s, err)
	}
	if s, err := Load(Saved{Enabled: false, Host: "p.example", Port: 1080, Auth: true}, "/cfg"); err != nil || s.Password != "" {
		t.Fatalf("off loads the login: %+v %v", s, err)
	}
	if _, err := Load(Saved{Enabled: true, Host: "p.example", Port: 1080, Auth: true}, "/missing"); !errors.Is(err, ErrNoCredentials) {
		t.Fatalf("missing login: %v", err)
	}
	if _, err := Load(Saved{Enabled: true, Host: "socks5://bad", Port: 1080}, "/cfg"); err == nil {
		t.Fatal("an invalid saved host loaded")
	}
	if s, err := Load(Saved{Enabled: false, Host: "socks5://bad"}, "/cfg"); err != nil || s.Enabled {
		t.Fatalf("an invalid setting that is off: %+v %v", s, err)
	}
}

func TestApplySavedReadsTheLoginOnlyWhenNeeded(t *testing.T) {
	off(t)
	f := useFakeKeychain(t)
	proxy := newSOCKSServer(t, "alice", "secret")
	SaveCredentials("/cfg", "alice", "secret")
	reads := 0
	f.onGet = func() { reads++ }

	ApplySaved(Saved{Enabled: true, Host: "127.0.0.1", Port: proxy.port(), Auth: true}, "/cfg")
	if p, err := Proxy(httptest.NewRequest("GET", "http://127.0.0.1:4222/", nil)); p != nil || err != nil {
		t.Fatalf("loopback: %v %v", p, err)
	}
	if reads != 0 {
		t.Fatal("a loopback request read the login")
	}
	for range 2 {
		p, err := Proxy(httptest.NewRequest("GET", "https://example.com/", nil))
		if err != nil {
			t.Fatal(err)
		}
		if pw, _ := p.User.Password(); p.User.Username() != "alice" || pw != "secret" {
			t.Fatalf("proxy %v", p)
		}
	}
	if reads != 1 {
		t.Fatalf("login read %d times, want once", reads)
	}

	// A login that can't be read fails every proxied request.
	ApplySaved(Saved{Enabled: true, Host: "127.0.0.1", Port: proxy.port(), Auth: true}, "/missing")
	var u *Unusable
	if _, err := Proxy(httptest.NewRequest("GET", "https://example.com/", nil)); !errors.As(err, &u) {
		t.Fatalf("missing login: %v", err)
	}
}
