package platformauth

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zalando/go-keyring"
)

// fakeKeyring is a keychain that can be locked. While locked it refuses every
// call, as the Secret Service does before the user's keyring is unlocked.
type fakeKeyring struct {
	items  map[string]string
	locked bool
	gets   int
}

var errKeyringLocked = errors.New("failed to unlock correct collection")

func (k *fakeKeyring) Get(service, user string) (string, error) {
	k.gets++
	if k.locked {
		return "", errKeyringLocked
	}
	v, ok := k.items[service+"/"+user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (k *fakeKeyring) Set(service, user, password string) error {
	if k.locked {
		return errKeyringLocked
	}
	if k.items == nil {
		k.items = map[string]string{}
	}
	k.items[service+"/"+user] = password
	return nil
}

// startStore opens the store in dir the way a newly started daemon does, on a
// host that has a machine id.
func startStore(t *testing.T, dir string, kr keyringAPI) *Store {
	t.Helper()
	idPath := filepath.Join(dir, "machine-id")
	if err := os.WriteFile(idPath, []byte("abc123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := headlessStore(dir, []string{idPath}, "host")
	s.keyring = kr
	return s
}

func readJar(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, cookieFileName))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A daemon started before the keyring is unlocked must not lose the logins a
// keychain-held key encrypted: not to a read, and not to the next sign-in.
func TestStore_KeychainLockedAtStart(t *testing.T) {
	dir := t.TempDir()
	kr := &fakeKeyring{}
	if err := startStore(t, dir, kr).Set(testSession); err != nil {
		t.Fatal(err)
	}
	before := readJar(t, dir)

	kr.locked = true
	s := startStore(t, dir, kr)
	if s.Has("tiktok") {
		t.Fatal("Has = true with the keychain locked")
	}
	_ = s.Set(Session{Platform: "twitch", Cookies: []Cookie{{Name: "auth-token", Value: "v"}}})
	if !bytes.Equal(readJar(t, dir), before) {
		t.Error("a sign-in overwrote the locked logins")
	}

	kr.locked = false
	if !startStore(t, dir, kr).Has("tiktok") {
		t.Error("login lost after a start with the keychain locked")
	}
}

// Logins stored while there was no keychain stay readable once one appears.
func TestStore_KeychainAppearsLater(t *testing.T) {
	dir := t.TempDir()
	kr := &fakeKeyring{locked: true}
	if err := startStore(t, dir, kr).Set(testSession); err != nil {
		t.Fatal(err)
	}
	kr.locked = false
	if !startStore(t, dir, kr).Has("tiktok") {
		t.Error("login lost once the keychain became available")
	}
}

// A failed read of the keychain says nothing about the key in it, so it must
// never be answered by writing a new one.
func TestStore_FailedReadKeepsKeychainKey(t *testing.T) {
	dir := t.TempDir()
	kr := &fakeKeyring{}
	if err := startStore(t, dir, kr).Set(testSession); err != nil {
		t.Fatal(err)
	}
	startStore(t, dir, &getFailsKeyring{kr}).Has("tiktok")
	if !startStore(t, dir, kr).Has("tiktok") {
		t.Error("a failed keychain read replaced the key")
	}
}

// getFailsKeyring fails reads but accepts writes, as a keychain does when the
// user dismisses the first unlock prompt and answers the second.
type getFailsKeyring struct{ *fakeKeyring }

func (getFailsKeyring) Get(string, string) (string, error) { return "", errKeyringLocked }

// A locked store says so, keeps every sign-in and sign-out off it, and opens
// by itself once the keychain does.
func TestStore_LockedThenUnlocked(t *testing.T) {
	dir := t.TempDir()
	kr := &fakeKeyring{}
	if err := startStore(t, dir, kr).Set(testSession); err != nil {
		t.Fatal(err)
	}

	kr.locked = true
	s := startStore(t, dir, kr)
	if _, err := s.TryList(); !errors.Is(err, ErrLocked) {
		t.Fatalf("TryList error = %v, want ErrLocked", err)
	}
	if err := s.Set(testSession); !errors.Is(err, ErrLocked) {
		t.Errorf("Set error = %v, want ErrLocked", err)
	}
	if err := s.Remove("tiktok"); !errors.Is(err, ErrLocked) {
		t.Errorf("Remove error = %v, want ErrLocked", err)
	}
	if err := s.SetHealth("tiktok", false, 1); !errors.Is(err, ErrLocked) {
		t.Errorf("SetHealth error = %v, want ErrLocked", err)
	}

	// The daemon's own reads don't ask a locked keychain every time.
	asked := kr.gets
	for range 5 {
		s.Has("tiktok")
	}
	if kr.gets != asked {
		t.Errorf("%d reads of a locked store asked the keychain %d times", 5, kr.gets-asked)
	}

	kr.locked = false
	s.retryAt = time.Now()
	if !s.Has("tiktok") {
		t.Fatal("login still missing after the keychain unlocked")
	}

	// Locking again must not take the logins from a running daemon.
	kr.locked = true
	if err := s.Set(Session{Platform: "twitch", Cookies: []Cookie{{Name: "auth-token", Value: "v"}}}); err != nil {
		t.Fatalf("Set after the keychain locked again: %v", err)
	}
	kr.locked = false
	if list, err := startStore(t, dir, kr).TryList(); err != nil || len(list) != 2 {
		t.Errorf("TryList = %+v, %v; want both logins", list, err)
	}
}

// writeOldJar stores testSession the way a version that didn't record the key's
// source did.
func writeOldJar(t *testing.T, dir string, key []byte) {
	t.Helper()
	old := &Store{filePath: filepath.Join(dir, cookieFileName), keyOverride: key}
	if err := old.Set(testSession); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(readJar(t, dir), []byte(`"key"`)) {
		t.Fatal("the old jar names its key's source")
	}
}

// A jar that doesn't name its key's source opens with whichever key fits, and
// names it from then on.
func TestStore_OpensJarWithoutKeySource(t *testing.T) {
	keychainKey := bytes.Repeat([]byte{7}, 32)
	withKey := func() *fakeKeyring {
		kr := &fakeKeyring{}
		_ = kr.Set(keyringCookieService, keyEncKeyItem, base64.StdEncoding.EncodeToString(keychainKey))
		return kr
	}
	for _, tc := range []struct {
		name string
		key  []byte
		want keySource
	}{
		{"keychain", keychainKey, sourceKeychain},
		{"machine id, with a keychain that holds another key", derivedKey("abc123"), sourceMachine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeOldJar(t, dir, tc.key)
			if !startStore(t, dir, withKey()).Has("tiktok") {
				t.Fatal("login lost")
			}
			var env fileEnvelope
			if err := json.Unmarshal(readJar(t, dir), &env); err != nil || env.Key != tc.want {
				t.Errorf("recorded key source = %q (%v), want %q", env.Key, err, tc.want)
			}
		})
	}

	// It may be the locked keychain's, so it is locked rather than unreadable.
	t.Run("keychain, locked", func(t *testing.T) {
		dir := t.TempDir()
		writeOldJar(t, dir, keychainKey)
		kr := withKey()
		kr.locked = true
		if _, err := startStore(t, dir, kr).TryList(); !errors.Is(err, ErrLocked) {
			t.Errorf("TryList error = %v, want ErrLocked", err)
		}
	})
}

// A jar whose key is gone can't be opened by waiting: signing in again starts a
// new one, and the old file is kept until the last login is removed.
func TestStore_KeyGone(t *testing.T) {
	dir := t.TempDir()
	if err := startStore(t, dir, &fakeKeyring{}).Set(testSession); err != nil {
		t.Fatal(err)
	}
	before := readJar(t, dir)

	s := startStore(t, dir, &fakeKeyring{}) // the same host, its keychain emptied
	if _, err := s.TryList(); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("TryList error = %v, want ErrUnreadable", err)
	}
	if err := s.Set(testSession); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !s.Has("tiktok") {
		t.Error("the new login isn't stored")
	}
	aside := filepath.Join(dir, cookieFileName+unreadableSuffix)
	if kept, err := os.ReadFile(aside); err != nil || !bytes.Equal(kept, before) {
		t.Errorf("the unreadable jar wasn't put aside (%v)", err)
	}
	if err := s.Remove("tiktok"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(aside); !os.IsNotExist(err) {
		t.Errorf("removing the last login left %s behind", aside)
	}
}

func TestStore_DamagedJar(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, cookieFileName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := startStore(t, dir, &fakeKeyring{})
	if _, err := s.TryList(); !errors.Is(err, ErrUnreadable) {
		t.Errorf("TryList error = %v, want ErrUnreadable", err)
	}
	if err := s.Set(testSession); err != nil {
		t.Errorf("Set over a damaged jar: %v", err)
	}
}

// A keychain that takes the key but doesn't give it back isn't used.
func TestStore_KeychainForgetsKey(t *testing.T) {
	dir := t.TempDir()
	if err := startStore(t, dir, forgetfulKeyring{}).Set(testSession); err != nil {
		t.Fatal(err)
	}
	if !startStore(t, dir, forgetfulKeyring{}).Has("tiktok") {
		t.Error("login lost")
	}
}

type forgetfulKeyring struct{}

func (forgetfulKeyring) Get(string, string) (string, error) { return "", keyring.ErrNotFound }
func (forgetfulKeyring) Set(string, string, string) error   { return nil }

// promptingKeyring is a locked keychain that asks the user to unlock it: every
// call waits until answer is closed.
type promptingKeyring struct {
	*fakeKeyring
	answer  chan struct{}
	prompts atomic.Int32
}

func (k *promptingKeyring) Get(service, user string) (string, error) {
	k.prompts.Add(1)
	<-k.answer
	return k.fakeKeyring.Get(service, user)
}

func (k *promptingKeyring) Set(service, user, password string) error {
	k.prompts.Add(1)
	<-k.answer
	return k.fakeKeyring.Set(service, user, password)
}

// An unlock prompt nobody answers must not hang the daemon: the logins are
// locked until it is answered, and the user is asked only once.
func TestStore_UnlockPromptUnanswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		kr := &fakeKeyring{}
		if err := startStore(t, dir, kr).Set(testSession); err != nil {
			t.Fatal(err)
		}

		pk := &promptingKeyring{fakeKeyring: kr, answer: make(chan struct{})}
		s := startStore(t, dir, pk)
		start := time.Now()
		if _, err := s.TryList(); !errors.Is(err, ErrLocked) {
			t.Fatalf("TryList error = %v, want ErrLocked", err)
		}
		if waited := time.Since(start); waited != keychainTimeout {
			t.Errorf("the first read waited %v, want %v", waited, keychainTimeout)
		}

		start = time.Now()
		if _, err := s.TryList(); !errors.Is(err, ErrLocked) {
			t.Errorf("second TryList error = %v, want ErrLocked", err)
		}
		if err := s.Set(testSession); !errors.Is(err, ErrLocked) {
			t.Errorf("Set error = %v, want ErrLocked", err)
		}
		if waited := time.Since(start); waited != 0 {
			t.Errorf("reads behind an open prompt waited %v", waited)
		}

		close(pk.answer)
		synctest.Wait()
		if list, err := s.TryList(); err != nil || len(list) != 1 {
			t.Errorf("TryList after the prompt was answered = %+v, %v; want the login", list, err)
		}
		if n := pk.prompts.Load(); n != 1 {
			t.Errorf("the user was prompted %d times, want once", n)
		}
	})
}

// A prompt that ends without unlocking the keychain says nothing about what the
// keychain does now, so the next read asks it again.
func TestStore_UnlockPromptDismissedLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		kr := &fakeKeyring{}
		if err := startStore(t, dir, kr).Set(testSession); err != nil {
			t.Fatal(err)
		}
		kr.locked = true
		pk := &promptingKeyring{fakeKeyring: kr, answer: make(chan struct{})}
		s := startStore(t, dir, pk)
		if _, err := s.TryList(); !errors.Is(err, ErrLocked) {
			t.Fatalf("TryList error = %v, want ErrLocked", err)
		}
		close(pk.answer)
		synctest.Wait()

		kr.locked = false
		if list, err := s.TryList(); err != nil || len(list) != 1 {
			t.Errorf("TryList after the keychain unlocked = %+v, %v; want the login", list, err)
		}
	})
}

// The first sign-in on a host with nobody to answer the prompt is stored under
// a key kept outside the keychain.
func TestStore_FirstSignInPromptUnanswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		pk := &promptingKeyring{fakeKeyring: &fakeKeyring{}, answer: make(chan struct{})}
		if err := startStore(t, dir, pk).Set(testSession); err != nil {
			t.Fatal(err)
		}
		if !startStore(t, dir, pk).Has("tiktok") {
			t.Error("login lost")
		}
		if n := pk.prompts.Load(); n != 1 {
			t.Errorf("the user was prompted %d times, want once", n)
		}
		close(pk.answer)
	})
}

// readableKeyring answers reads at once and prompts for writes only.
type readableKeyring struct{ *promptingKeyring }

func (k readableKeyring) Get(service, user string) (string, error) {
	return k.fakeKeyring.Get(service, user)
}

// A key the keychain takes only after the wait is over doesn't replace the one
// the login was stored under.
func TestStore_KeychainWriteAnsweredLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		kr := readableKeyring{&promptingKeyring{fakeKeyring: &fakeKeyring{}, answer: make(chan struct{})}}
		s := startStore(t, dir, kr)
		if err := s.Set(testSession); err != nil {
			t.Fatal(err)
		}
		close(kr.answer)
		synctest.Wait()
		if len(kr.items) != 1 {
			t.Fatalf("the keychain holds %d keys, want the late one", len(kr.items))
		}
		if !s.Has("tiktok") || !startStore(t, dir, kr).Has("tiktok") {
			t.Error("login lost")
		}
	})
}
