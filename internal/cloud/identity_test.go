package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

var errKeychainLocked = errors.New("failed to unlock correct collection")

// fakeKeychain is a keychain that can be locked, or emptied, between starts.
type fakeKeychain struct {
	mu    sync.Mutex
	items map[string]string
	err   error
	// prompt, when set, holds every call until it is closed, as an unlock
	// prompt does until the user answers it.
	prompt chan struct{}
	asked  atomic.Int32 // calls that waited on prompt
}

func (k *fakeKeychain) wait() {
	k.mu.Lock()
	prompt := k.prompt
	k.mu.Unlock()
	if prompt != nil {
		k.asked.Add(1)
		<-prompt
	}
}

// ask makes calls wait on a prompt, which the returned function answers.
func (k *fakeKeychain) ask() (answer func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	prompt := make(chan struct{})
	k.prompt = prompt
	return sync.OnceFunc(func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.prompt = nil
		close(prompt)
	})
}

func (k *fakeKeychain) Get(service, user string) (string, error) {
	k.wait()
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return "", k.err
	}
	if v, ok := k.items[service+"/"+user]; ok {
		return v, nil
	}
	return "", keyring.ErrNotFound
}

func (k *fakeKeychain) Set(service, user, password string) error {
	k.wait()
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return k.err
	}
	k.items[service+"/"+user] = password
	return nil
}

// fail makes every call return err; nil opens the keychain.
func (k *fakeKeychain) fail(err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.err = err
}

func (k *fakeKeychain) clear() {
	k.mu.Lock()
	defer k.mu.Unlock()
	clear(k.items)
}

// tempHome moves the home directory, where the identity is kept, to a temporary
// one.
func tempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

// identityHost is one machine: a home directory and a keychain that outlive the
// daemon, and a service that counts who registers.
type identityHost struct {
	t             *testing.T
	home          string
	keychain      *fakeKeychain
	srv           *httptest.Server
	offline       atomic.Bool
	registrations atomic.Int32
	heartbeats    atomic.Int32
	hadIdentity   bool
}

func newIdentityHost(t *testing.T) *identityHost {
	t.Helper()
	keyring.MockInit() // in-process keyring for the login store
	h := &identityHost{
		t: t, home: tempHome(t),
		keychain: &fakeKeychain{items: map[string]string{}},
	}
	t.Setenv("VLREC_CONFIG_DIR", filepath.Join(h.home, "config"))
	t.Setenv("VLREC_CACHE_DIR", filepath.Join(h.home, "cache"))

	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case h.offline.Load():
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case r.URL.Path == registerChallengeEndpoint:
			json.NewEncoder(w).Encode(challengeResponse{Nonce: "nonce"})
		case r.URL.Path == registerEndpoint:
			h.registrations.Add(1)
			json.NewEncoder(w).Encode(registerResponse{
				ClientID: r.Header.Get("X-NKey-Public"), AccountID: "ATEST",
			})
		default:
			if r.URL.Path == heartbeatEndpoint {
				h.heartbeats.Add(1)
			}
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}
	}))
	prevURL, prevKeychain := apiBaseURL, keychain
	apiBaseURL, keychain = h.srv.URL, h.keychain
	t.Cleanup(func() {
		h.srv.Close()
		apiBaseURL, keychain = prevURL, prevKeychain
	})
	return h
}

// client is a daemon's client before it has an identity.
func (h *identityHost) client() *Client {
	c := testClient(h.t)
	c.httpClient = h.srv.Client()
	c.hadIdentity = h.hadIdentity
	return c
}

// start runs a daemon's startup up to its identity and returns the client ID it
// came up with.
func (h *identityHost) start() (string, error) {
	h.t.Helper()
	c := h.client()
	err := c.obtainIdentity(context.Background())
	return c.ClientID(), err
}

func (h *identityHost) mustStart() string {
	h.t.Helper()
	id, err := h.start()
	if err != nil || id == "" {
		h.t.Fatalf("start = %q, %v; want an identity", id, err)
	}
	return id
}

func (h *identityHost) wantLocked() {
	h.t.Helper()
	before := h.registrations.Load()
	id, err := h.start()
	if !errors.Is(err, errIdentityLocked) || id != "" {
		h.t.Fatalf("start = %q, %v; want errIdentityLocked", id, err)
	}
	if n := h.registrations.Load(); n != before {
		h.t.Fatal("registered while the identity was locked")
	}
}

func (h *identityHost) wantRegistrations(want int32) {
	h.t.Helper()
	if got := h.registrations.Load(); got != want {
		h.t.Fatalf("registered %d times, want %d", got, want)
	}
}

// forgetHome makes the host look as an earlier version left it, with nothing
// recording where the identity is kept.
func (h *identityHost) forgetHome() {
	h.t.Helper()
	if err := os.Remove(identityHomePath()); err != nil {
		h.t.Fatal(err)
	}
}

// A keychain that is locked at one start doesn't cost the recorder the identity
// it keeps there.
func TestLockedKeychainKeepsIdentity(t *testing.T) {
	h := newIdentityHost(t)
	first := h.mustStart()

	h.keychain.fail(errKeychainLocked)
	h.wantLocked()
	if _, err := os.Stat(credsFilePath()); !os.IsNotExist(err) {
		t.Errorf("a credentials file was written (%v)", err)
	}

	h.keychain.fail(nil)
	if got := h.mustStart(); got != first {
		t.Errorf("came back as %s, want %s", got, first)
	}
	h.wantRegistrations(1)
}

// Init comes up without the cloud while the identity is locked, says why, and
// picks the identity up once the keychain opens.
func TestInitWaitsForLockedKeychain(t *testing.T) {
	h := newIdentityHost(t)
	first := h.mustStart()
	h.keychain.fail(errKeychainLocked)

	prevRetry := identityLockedRetry
	identityLockedRetry = 10 * time.Millisecond
	defer func() { identityLockedRetry = prevRetry }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nc, kv := newTestKV(t)
	sf, err := vlconfig.NewStreamersFile(filepath.Join(h.home, "streamers.toml"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := Init(ctx, nc, kv, vlstate.NewStore(kv), sf, h.srv.Client(), platformauth.NewStore(),
		vlconfig.CloudConfig{Logger: vlconfig.LoggerConfig{Mode: "off", Level: "error"}},
		vlconfig.ScraperConfig{}, nil, false, nil)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if id := c.ClientID(); id != "" {
		t.Fatalf("came up as %s while the keychain was locked", id)
	}
	published := func() (st registrationState) {
		t.Helper()
		e, err := kv.Get(ctx, RegistrationKey)
		if err != nil {
			t.Fatalf("registration state: %v", err)
		}
		if err := json.Unmarshal(e.Value(), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := published(); st.Registered || !st.Locked || !strings.Contains(st.Error, errKeychainLocked.Error()) {
		t.Errorf("published %+v, want locked with the keychain's reason", st)
	}

	h.keychain.fail(nil)
	deadline := time.Now().Add(10 * time.Second)
	for !published().Registered {
		if time.Now().After(deadline) {
			t.Fatal("never noticed the keychain opening")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st := published(); st.Locked || st.Error != "" {
		t.Errorf("published %+v once registered", st)
	}
	if got := c.ClientID(); got != first {
		t.Errorf("came up as %s, want %s", got, first)
	}
	h.wantRegistrations(1)
	// The first heartbeat is the last of the startup the retry ran.
	for h.heartbeats.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the cloud startup never ran")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A host whose keychain never works registers on its first run and keeps that
// identity in the credentials file.
func TestHostWithoutKeychainRegistersOnce(t *testing.T) {
	for name, keychainErr := range map[string]error{
		"broken keychain": errors.New("dbus: couldn't determine address of session bus"),
		"no keychain":     keyring.ErrUnsupportedPlatform,
	} {
		t.Run(name, func(t *testing.T) {
			h := newIdentityHost(t)
			h.keychain.fail(keychainErr)
			first := h.mustStart()
			if got := h.mustStart(); got != first {
				t.Errorf("second start as %s, want %s", got, first)
			}
			h.wantRegistrations(1)
		})
	}
}

// A first run that can't reach the service doesn't stop a host without a
// keychain from registering later, whatever the user did in between.
func TestHostWithoutKeychainRegistersAfterOfflineFirstRun(t *testing.T) {
	h := newIdentityHost(t)
	h.keychain.fail(errKeychainLocked)
	h.offline.Store(true)
	if _, err := h.start(); err == nil || errors.Is(err, errIdentityLocked) {
		t.Fatalf("offline start = %v, want a failed registration", err)
	}

	h.offline.Store(false)
	h.hadIdentity = true // streamers added meanwhile
	h.mustStart()
	h.wantRegistrations(1)
}

// shortKeychainTimeout makes an unanswered prompt cost the test little.
func shortKeychainTimeout(t *testing.T) {
	t.Helper()
	prev := keychainTimeout
	keychainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { keychainTimeout = prev })
}

// A keychain waiting on an unlock prompt counts as locked, and asks only once
// however often the daemon tries again.
func TestUnansweredKeychainPromptKeepsIdentity(t *testing.T) {
	h := newIdentityHost(t)
	first := h.mustStart()
	shortKeychainTimeout(t)
	answer := h.keychain.ask()
	defer answer()

	c := h.client()
	for range 3 {
		if err := c.obtainIdentity(context.Background()); !errors.Is(err, errIdentityLocked) {
			t.Fatalf("obtainIdentity = %v, want errIdentityLocked", err)
		}
	}
	if n := h.keychain.asked.Load(); n != 1 {
		t.Errorf("asked the user %d times, want once", n)
	}

	answer()
	keychainTimeout = 10 * time.Second
	if err := c.obtainIdentity(context.Background()); err != nil {
		t.Fatalf("obtainIdentity after the answer: %v", err)
	}
	if got := c.ClientID(); got != first {
		t.Errorf("came up as %s, want %s", got, first)
	}
	h.wantRegistrations(1)
}

// A host whose keychain never answers still registers on its first run.
func TestHostWithUnansweredKeychainRegistersOnce(t *testing.T) {
	h := newIdentityHost(t)
	shortKeychainTimeout(t)
	defer h.keychain.ask()()
	first := h.mustStart()
	if got := h.mustStart(); got != first {
		t.Errorf("second start as %s, want %s", got, first)
	}
	h.wantRegistrations(1)
}

// Installs an earlier version registered keep their identity through the first
// start of this one.
func TestUpgradeKeepsIdentity(t *testing.T) {
	t.Run("keychain", func(t *testing.T) {
		h := newIdentityHost(t)
		first := h.mustStart()
		h.forgetHome()
		if got := h.mustStart(); got != first {
			t.Errorf("upgraded to %s, want %s", got, first)
		}
		h.keychain.fail(errKeychainLocked)
		h.wantLocked()
		h.wantRegistrations(1)
	})

	t.Run("keychain locked", func(t *testing.T) {
		h := newIdentityHost(t)
		first := h.mustStart()
		h.forgetHome()
		h.hadIdentity = true
		h.keychain.fail(errKeychainLocked)
		h.wantLocked()
		h.keychain.fail(nil)
		if got := h.mustStart(); got != first {
			t.Errorf("upgraded to %s, want %s", got, first)
		}
		h.wantRegistrations(1)
	})

	t.Run("credentials file", func(t *testing.T) {
		h := newIdentityHost(t)
		h.keychain.fail(errKeychainLocked)
		first := h.mustStart()
		h.forgetHome()
		h.hadIdentity = true
		if got := h.mustStart(); got != first {
			t.Errorf("upgraded to %s, want %s", got, first)
		}
		h.wantRegistrations(1)
	})

	// What a locked start of an earlier version left: one identity in the
	// keychain and another in the file.
	t.Run("both", func(t *testing.T) {
		h := newIdentityHost(t)
		h.keychain.fail(errKeychainLocked)
		h.mustStart()
		data, err := os.ReadFile(credsFilePath())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(credsFilePath()); err != nil {
			t.Fatal(err)
		}
		h.keychain.fail(nil)
		inKeychain := h.mustStart()
		if err := os.WriteFile(credsFilePath(), data, 0o600); err != nil {
			t.Fatal(err)
		}
		h.forgetHome()

		if got := h.mustStart(); got != inKeychain {
			t.Errorf("upgraded to %s, want the keychain's %s", got, inKeychain)
		}
		h.keychain.fail(errKeychainLocked)
		h.wantLocked()
		h.wantRegistrations(2)
	})
}

// A keychain that answers it has no identity lets the recorder register again.
func TestEmptiedKeychainRegistersAgain(t *testing.T) {
	h := newIdentityHost(t)
	first := h.mustStart()
	h.keychain.clear()
	second := h.mustStart()
	if second == first {
		t.Fatal("kept an identity that is gone")
	}
	h.keychain.fail(errKeychainLocked)
	h.wantLocked()
	h.wantRegistrations(2)
}

// An identity registered in place of one in a locked keychain is the one the
// next starts use, whether or not the keychain opens.
func TestReplacedIdentityOutlivesLockedKeychain(t *testing.T) {
	h := newIdentityHost(t)
	h.mustStart()
	h.keychain.fail(errKeychainLocked)
	c := h.client()
	if err := c.register(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := h.mustStart(); got != c.ClientID() {
		t.Errorf("locked start as %s, want %s", got, c.ClientID())
	}
	h.keychain.fail(nil)
	if got := h.mustStart(); got != c.ClientID() {
		t.Errorf("open start as %s, want %s", got, c.ClientID())
	}
	h.wantRegistrations(2)
}

// The way out the error names for a keychain that will never open again.
func TestGivingUpLockedKeychainRegisters(t *testing.T) {
	h := newIdentityHost(t)
	first := h.mustStart()
	h.keychain.fail(errKeychainLocked)
	_, err := h.start()
	if err == nil || !strings.Contains(err.Error(), identityHomePath()) {
		t.Fatalf("error %v doesn't name %s", err, identityHomePath())
	}
	if err := os.WriteFile(identityHomePath(), []byte("file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := h.mustStart()
	if second == first {
		t.Fatal("kept the locked identity")
	}
	if got := h.mustStart(); got != second {
		t.Errorf("next start as %s, want %s", got, second)
	}
	h.wantRegistrations(2)
}

// A credentials file that is there but can't be read is not a missing one.
func TestUnreadableCredentialsFileKeepsIdentity(t *testing.T) {
	h := newIdentityHost(t)
	h.keychain.fail(errKeychainLocked)
	h.mustStart()
	// A directory in its place fails to read on every platform.
	if err := os.Rename(credsFilePath(), credsFilePath()+".aside"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(credsFilePath(), 0o700); err != nil {
		t.Fatal(err)
	}
	h.wantLocked()
}

// The file recording where the identity is kept holds none of it.
func TestIdentityHomeHoldsNoSecret(t *testing.T) {
	h := newIdentityHost(t)
	h.mustStart()
	b, err := os.ReadFile(identityHomePath())
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); got != "keychain\n" {
		t.Errorf("recorded %q, want only where the identity is kept", got)
	}
}
