package platformauth

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// server is a Linux server with no keychain: its config dir outlives a
// restart, its machine id and HOME may not.
type server struct {
	t         *testing.T
	dir       string
	keyFile   bool
	keyring   keyringAPI
	machineID string
}

func newServer(t *testing.T) *server {
	s := &server{t: t, dir: t.TempDir(), keyring: noKeyring{}, machineID: "aaaa"}
	s.setHome("/root")
	return s
}

func (s *server) setHome(home string) {
	s.t.Setenv("HOME", home)
	s.t.Setenv("USERPROFILE", home)
}

// start opens the store as a newly started daemon does.
func (s *server) start() *Store {
	s.t.Helper()
	idPath := filepath.Join(s.t.TempDir(), "machine-id")
	if err := os.WriteFile(idPath, []byte(s.machineID+"\n"), 0o444); err != nil {
		s.t.Fatal(err)
	}
	st := NewStore(WithFilePath(filepath.Join(s.dir, cookieFileName)), WithKeyring(s.keyring), WithKeyFile(s.keyFile))
	st.machineIDPaths = []string{idPath}
	return st
}

// keySourceOnDisk is the source the jar records for its key.
func (s *server) keySourceOnDisk() keySource {
	s.t.Helper()
	var env fileEnvelope
	if err := json.Unmarshal(readJar(s.t, s.dir), &env); err != nil {
		s.t.Fatal(err)
	}
	return env.Key
}

func (s *server) hasKeyFile() bool {
	_, err := os.Stat(filepath.Join(s.dir, keyFileName))
	return err == nil
}

func mustHave(t *testing.T, st *Store, platform string) {
	t.Helper()
	list, err := st.TryList()
	if err != nil {
		t.Fatalf("logins can't be read: %v", err)
	}
	for _, l := range list {
		if l.Platform == platform {
			return
		}
	}
	t.Fatalf("no %s login in %+v", platform, list)
}

// restarts are the changes a server's restart can make to what the machine key
// is derived from.
var restarts = map[string]func(*server){
	"HOME unset":           func(s *server) { s.setHome("") },
	"HOME changed":         func(s *server) { s.setHome("/home/recorder") },
	"new machine id":       func(s *server) { s.machineID = "bbbb" },
	"both":                 func(s *server) { s.setHome(""); s.machineID = "bbbb" },
	"no machine id at all": func(s *server) { s.machineID = "" },
}

func TestKeyFile_LoginsSurviveRestarts(t *testing.T) {
	for name, restart := range restarts {
		t.Run(name, func(t *testing.T) {
			s := newServer(t)
			s.keyFile = true
			if err := s.start().Set(testSession); err != nil {
				t.Fatal(err)
			}
			restart(s)
			mustHave(t, s.start(), "tiktok")
		})
	}
}

// Turning the key file on takes the stored logins along, whichever key they
// were under.
func TestKeyFile_MovesStoredLogins(t *testing.T) {
	for _, tc := range []struct {
		name    string
		keyring keyringAPI
		from    keySource
	}{
		{"from the machine key", noKeyring{}, sourceMachine},
		{"from the keychain", &fakeKeyring{}, sourceKeychain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t)
			s.keyring = tc.keyring
			st := s.start()
			if err := st.Set(testSession); err != nil {
				t.Fatal(err)
			}
			if got := s.keySourceOnDisk(); got != tc.from {
				t.Fatalf("stored under %q, want %q", got, tc.from)
			}

			if err := st.UseKeyFile(true); err != nil {
				t.Fatal(err)
			}
			if got := s.keySourceOnDisk(); got != sourceFile {
				t.Errorf("moved to %q, want %q", got, sourceFile)
			}
			info, err := os.Stat(filepath.Join(s.dir, keyFileName))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("%s mode = %v, want 0600", keyFileName, info.Mode().Perm())
			}
			mustHave(t, st, "tiktok")

			s.keyring, s.machineID = noKeyring{}, "bbbb"
			mustHave(t, s.start(), "tiktok")
		})
	}
}

// The setting can also be made in config.toml while the daemon is down.
func TestKeyFile_MovesStoredLoginsAtStart(t *testing.T) {
	s := newServer(t)
	if err := s.start().Set(testSession); err != nil {
		t.Fatal(err)
	}
	s.keyFile = true
	mustHave(t, s.start(), "tiktok")
	s.machineID = "bbbb"
	mustHave(t, s.start(), "tiktok")
}

// Logins whose keychain is locked can't be moved yet. They are left alone, and
// follow once it opens.
func TestKeyFile_LockedLoginsMoveLater(t *testing.T) {
	kr := &fakeKeyring{}
	s := newServer(t)
	s.keyring = kr
	if err := s.start().Set(testSession); err != nil {
		t.Fatal(err)
	}
	before := readJar(t, s.dir)

	kr.locked = true
	st := s.start()
	if err := st.UseKeyFile(true); !errors.Is(err, ErrLocked) {
		t.Fatalf("UseKeyFile error = %v, want ErrLocked", err)
	}
	if !bytes.Equal(readJar(t, s.dir), before) {
		t.Fatal("the locked logins were written over")
	}

	kr.locked = false
	mustHave(t, st, "tiktok")
	if got := s.keySourceOnDisk(); got != sourceFile {
		t.Errorf("kept under %q once unlocked, want %q", got, sourceFile)
	}
}

// Logins that are already lost can't be moved, but the next sign-in is kept
// under the key file.
func TestKeyFile_AfterLoginsWereLost(t *testing.T) {
	s := newServer(t)
	if err := s.start().Set(testSession); err != nil {
		t.Fatal(err)
	}
	s.machineID = "bbbb"
	st := s.start()
	if err := st.UseKeyFile(true); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("UseKeyFile error = %v, want ErrUnreadable", err)
	}
	if err := st.Set(testSession); err != nil {
		t.Fatal(err)
	}
	s.machineID = "cccc"
	mustHave(t, s.start(), "tiktok")
}

// A key file that can't be used leaves the logins, and the choice, as they were.
func TestKeyFile_UnusableKeyFileChangesNothing(t *testing.T) {
	s := newServer(t)
	st := s.start()
	if err := st.Set(testSession); err != nil {
		t.Fatal(err)
	}
	before := readJar(t, s.dir)
	if err := os.WriteFile(filepath.Join(s.dir, keyFileName), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.UseKeyFile(true); err == nil {
		t.Fatal("UseKeyFile succeeded with a corrupt key file")
	}
	if !bytes.Equal(readJar(t, s.dir), before) {
		t.Error("the logins were written anyway")
	}
	if on := st.KeyPlace().FileChosen; on {
		t.Error("the key file counts as chosen after it failed")
	}
	mustHave(t, st, "tiktok")
}

func TestKeyFile_TurnedOffAgain(t *testing.T) {
	s := newServer(t)
	st := s.start()
	if err := st.UseKeyFile(true); err != nil {
		t.Fatal(err)
	}
	if err := st.Set(testSession); err != nil {
		t.Fatal(err)
	}
	if err := st.UseKeyFile(false); err != nil {
		t.Fatal(err)
	}
	if got := s.keySourceOnDisk(); got != sourceMachine {
		t.Errorf("moved back to %q, want %q", got, sourceMachine)
	}
	if s.hasKeyFile() {
		t.Errorf("%s left behind", keyFileName)
	}
	mustHave(t, s.start(), "tiktok")
}

// A host without a machine id has nowhere else to keep the key.
func TestKeyFile_TurnedOffWithoutMachineID(t *testing.T) {
	s := newServer(t)
	s.machineID, s.keyFile = "", true
	st := s.start()
	if err := st.Set(testSession); err != nil {
		t.Fatal(err)
	}
	if err := st.UseKeyFile(false); err != nil {
		t.Fatal(err)
	}
	mustHave(t, s.start(), "tiktok")
}

// Turning off a key file that was never on must not move logins out of a
// keychain that has locked again since.
func TestKeyFile_TurnedOffKeepsKeychainKey(t *testing.T) {
	kr := &fakeKeyring{}
	s := newServer(t)
	s.keyring = kr
	st := s.start()
	if err := st.Set(testSession); err != nil {
		t.Fatal(err)
	}
	kr.locked = true
	if err := st.UseKeyFile(false); err != nil {
		t.Fatal(err)
	}
	if got := s.keySourceOnDisk(); got != sourceKeychain {
		t.Errorf("key moved to %q", got)
	}
}

func TestKeyPlace(t *testing.T) {
	s := newServer(t)
	st := s.start()
	if got := st.KeyPlace(); got != (KeyPlace{}) {
		t.Errorf("with no logins = %+v, want none", got)
	}
	if err := st.Set(testSession); err != nil {
		t.Fatal(err)
	}
	if got := st.KeyPlace(); got.Kept != "machine" || got.FileChosen {
		t.Errorf("without a keychain = %+v, want machine", got)
	}
	if err := st.UseKeyFile(true); err != nil {
		t.Fatal(err)
	}
	want := KeyPlace{FileChosen: true, Kept: "file", File: filepath.Join(s.dir, keyFileName)}
	if got := st.KeyPlace(); got != want {
		t.Errorf("with the key file = %+v, want %+v", got, want)
	}
	// Still known when the logins can't be read.
	if err := os.Remove(filepath.Join(s.dir, keyFileName)); err != nil {
		t.Fatal(err)
	}
	if got := s.start().KeyPlace(); got.Kept != "file" {
		t.Errorf("unreadable = %+v, want file", got)
	}
}

// Logins that can't be read say what most likely became of their key.
func TestStore_UnreadableSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		keyFile bool
		keyring keyringAPI
		lose    func(*server)
		want    string
	}{
		{"machine id changed", false, noKeyring{}, func(s *server) { s.machineID = "bbbb" }, "machine's ID"},
		{"HOME unset", false, noKeyring{}, func(s *server) { s.setHome("") }, "home folder"},
		{"key file gone", true, noKeyring{}, func(s *server) { os.Remove(filepath.Join(s.dir, keyFileName)) }, keyFileName},
		{"keychain emptied", false, &fakeKeyring{}, func(s *server) { s.keyring = &fakeKeyring{} }, "keychain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t)
			s.keyFile, s.keyring = tc.keyFile, tc.keyring
			if err := s.start().Set(testSession); err != nil {
				t.Fatal(err)
			}
			tc.lose(s)
			_, err := s.start().TryList()
			if !errors.Is(err, ErrUnreadable) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want ErrUnreadable naming the %s", err, tc.want)
			}
		})
	}
}
