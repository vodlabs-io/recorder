// Package platformauth stores a user's third-party streaming-platform login
// sessions (cookies) on the local machine so the daemon can record
// login-restricted live streams (e.g. age-gated 18+ TikTok rooms).
//
// PRIVACY — READ THIS BEFORE CHANGING ANYTHING HERE:
//
// The cookies handled by this package are the user's private login credentials
// for third-party platforms. They MUST NEVER leave the user's device:
//
//   - They are NEVER uploaded to, proxied through, or made readable by the
//     vodlabs cloud. The cloud only ever sends the daemon a platform NAME
//     (scrapeRequest.AuthPlatform); the daemon reads the cookies from this
//     store and attaches them to the outbound request itself, and only ever to
//     the platform's own domains (see internal/cloud/scraper.go).
//   - They are NEVER written to the daemon's NATS KV store, and therefore never
//     reach the Dashboard bridge (which only mirrors streamer.*/daemon.*).
//     Only non-secret status (Status, below — platform/account/expiry, no cookie
//     values) is ever surfaced outside this package.
//   - They are NEVER logged. Log cookie counts, never names or values.
//
// At rest, cookies are encrypted with AES-256-GCM. The encryption key lives in
// the OS keychain when one can be opened as the first login is stored. On a
// headless host with no keychain it is derived from the machine id, or, where
// there is none (a container), read from a random cookies.key kept next to the
// jar. The file records which of these holds its key, and keeps that key until
// the last login is removed. A user who chooses the key file (UseKeyFile) gets
// cookies.key on any host. Cookies are never written to disk in plaintext.
package platformauth

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

const (
	// keyringCookieService and keyEncKeyItem name the keychain entry that holds
	// the AES key (not the cookies — those stay in the encrypted file, which
	// also dodges small per-credential size limits on some OS keychains).
	keyringCookieService = "vodlabs-cookies"
	keyEncKeyItem        = "enc_key_v1"

	// cookieFileName is the encrypted jar, resolved against the config dir.
	cookieFileName = "cookies.json"
	// legacyCookieFileName is the jar in $HOME that NewStore migrates.
	legacyCookieFileName = ".vodlabs-cookies.json"
	// keyFileName holds the random key, next to the jar, for a user who chose
	// it and on a host with neither a keychain nor a machine id.
	keyFileName = "cookies.key"

	// machineKeySalt domain-separates the fallback machine-derived key.
	machineKeySalt = "vodlabs-cookie-store-v1"

	fileVersion = 1

	// unreadableSuffix is added to the name of a jar no key opens, when a
	// sign-in starts a new one.
	unreadableSuffix = ".unreadable"
)

// LockedRetry is how long a locked store stays locked for the daemon's own
// reads. Asking the keychain again can put an unlock prompt on the user's
// screen, and the daemon reads the store at every signed-in check.
const LockedRetry = 2 * time.Minute

// keychainTimeout bounds a keychain call. A locked keychain asks the user to
// unlock it, and with no one to answer the call never returns.
const keychainTimeout = 10 * time.Second

var errKeychainTimeout = errors.New("it didn't answer")

var (
	// ErrLocked means logins are stored, but the key that opens them can't be
	// read right now: a daemon started at boot runs before the user's keychain
	// is unlocked. The store is left as it is until the key can be read.
	ErrLocked = errors.New("stored platform logins are locked")
	// ErrUnreadable means logins are stored, but no key opens them any more.
	// The next sign-in starts a new store.
	ErrUnreadable = errors.New("stored platform logins can't be read")
)

// keySource names where the key that encrypted the jar is kept. The values are
// written to the jar.
type keySource string

const (
	sourceKeychain keySource = "keychain"
	sourceMachine  keySource = "machine"
	sourceFile     keySource = "file"
	// sourceHostname is only ever read: a jar it opens is re-encrypted.
	sourceHostname keySource = "hostname"
)

// storeKey is an encryption key and where it came from. The zero value is no
// key.
type storeKey struct {
	source keySource
	key    []byte
}

// Cookie is a single stored cookie. Value is secret.
type Cookie struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain,omitempty"`
	Path     string `json:"path,omitempty"`
	Secure   bool   `json:"secure,omitempty"`
	HTTPOnly bool   `json:"http_only,omitempty"`
	// Expires is the cookie's expiry as a unix timestamp (seconds); 0 means a
	// session cookie with no explicit expiry.
	Expires int64 `json:"expires,omitempty"`
}

// Session is a stored login for one platform. It contains secret cookie values
// and must never be serialized anywhere but the encrypted store.
type Session struct {
	Platform   string   `json:"platform"`
	Account    string   `json:"account,omitempty"` // display label, best-effort (e.g. @user)
	Cookies    []Cookie `json:"cookies"`
	CapturedAt int64    `json:"captured_at"` // unix seconds
	// Healthy is false once an authenticated check found this login expired or
	// rejected. It defaults to true on capture. LastCheckedAt is the unix time of
	// the last authenticated check. Both are non-secret (surfaced in Status).
	Healthy       bool  `json:"healthy"`
	LastCheckedAt int64 `json:"last_checked_at,omitempty"`
	// Refused is set, with Healthy false, when the platform turns this account
	// itself away: signing in again with the same account cannot help.
	Refused bool `json:"refused,omitempty"`
}

// Header returns the value for an outbound "Cookie" request header: the full jar
// replayed as "name=value; name2=value2". PRIVACY: the result is secret and is
// only ever sent to the platform's own domains.
func (s Session) Header() string {
	parts := make([]string, 0, len(s.Cookies))
	for _, c := range s.Cookies {
		if c.Name == "" {
			continue
		}
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

// ExpiresHint returns when the login runs out (unix seconds), or 0 when
// unknown. For a platform whose login descriptor names a SessionCookie (e.g.
// TikTok's "sessionid") it is that cookie's expiry alone, and 0 when the cookie
// is a browser-session cookie with no expiry of its own or is missing: the
// jar's short-lived auxiliary tokens (e.g. TikTok's msToken) say nothing about
// the login. Only a platform with no SessionCookie falls back to the earliest
// expiry in the jar. Platforms can still end sessions server-side sooner, so it
// remains a hint.
func (s Session) ExpiresHint() int64 {
	if login := vlconfig.LoginFlowFor(s.Platform); login != nil && login.SessionCookie != "" {
		for _, c := range s.Cookies {
			if c.Name == login.SessionCookie && c.Expires > 0 {
				return c.Expires
			}
		}
		return 0
	}
	var earliest int64
	for _, c := range s.Cookies {
		if c.Expires <= 0 {
			continue
		}
		if earliest == 0 || c.Expires < earliest {
			earliest = c.Expires
		}
	}
	return earliest
}

// Status is the NON-SECRET projection of a session, safe to surface to the UI
// (and to write to the local platformlogin.* KV). It carries NO cookie values.
type Status struct {
	Platform      string `json:"platform"`
	Account       string `json:"account,omitempty"`
	ExpiresHint   int64  `json:"expires_hint,omitempty"` // unix seconds, 0 = unknown
	CapturedAt    int64  `json:"captured_at"`            // unix seconds
	CookieCount   int    `json:"cookie_count"`
	Healthy       bool   `json:"healthy"`
	LastCheckedAt int64  `json:"last_checked_at,omitempty"`
	// CanAuthenticate reports whether this jar can satisfy the platform's
	// request-authentication scheme. False means the capture dropped the cookie
	// the signature is derived from, so the login would show Active yet
	// authenticate nothing. Always true for platforms with no scheme.
	CanAuthenticate bool `json:"can_authenticate"`
	// Refused reports that the platform turns this account itself away, so
	// only a different account helps. Healthy is false with it.
	Refused bool `json:"refused,omitempty"`
}

func (s Session) Status() Status {
	hint := s.ExpiresHint()
	// Effective health: a login whose session cookie's expiry has passed is
	// expired regardless of the stored Healthy flag. This matters because some
	// platforms (TikTok, as of 2026-07) expose no reliable rejected-login
	// signal on the endpoints we check, so nothing else would ever flip the
	// Accounts row to "Expired".
	healthy := s.Healthy && (hint == 0 || time.Now().Unix() < hint)
	// A platform that declares no auth scheme needs nothing beyond the jar.
	canAuth := true
	if login := vlconfig.LoginFlowFor(s.Platform); login != nil && login.Auth != nil {
		canAuth = s.HasAuthSecret(login.Auth.Cookies)
	}
	return Status{
		Platform:        s.Platform,
		Account:         s.Account,
		ExpiresHint:     hint,
		CapturedAt:      s.CapturedAt,
		CookieCount:     len(s.Cookies),
		Healthy:         healthy,
		LastCheckedAt:   s.LastCheckedAt,
		CanAuthenticate: canAuth,
		Refused:         s.Refused && !healthy,
	}
}

// Store is the on-disk, encrypted cookie store. Safe for concurrent use.
type Store struct {
	mu       sync.Mutex
	filePath string
	// keyOverride, when set, is used instead of the keychain/machine key. Tests
	// set this to avoid touching the real keychain.
	keyOverride []byte
	// The key sources, swapped by tests.
	keyring        keyringAPI
	machineIDPaths []string
	hostname       func() (string, error)
	// keyFile is the user's choice to keep the key in cookies.key, whatever
	// else the host offers.
	keyFile bool

	// opened is the key the jar was last opened or written with. It is kept so
	// that a keychain locking again while the daemon runs doesn't take the
	// logins away.
	opened storeKey
	// lockedErr is the ErrLocked the last read ended in, repeated until retryAt.
	lockedErr error
	retryAt   time.Time
	// asked is the keychain call that outlasted keychainTimeout, nil when none
	// is still open.
	asked chan keychainAnswer
}

// keychainAnswer is what a keychain call returned. For a write, key is the key
// written.
type keychainAnswer struct {
	key string
	err error
}

// keyringAPI is the slice of go-keyring the store uses.
type keyringAPI interface {
	Get(service, user string) (string, error)
	Set(service, user, password string) error
}

type osKeyring struct{}

func (osKeyring) Get(service, user string) (string, error) { return keyring.Get(service, user) }
func (osKeyring) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}

// Option customizes a Store (used by tests to isolate the file path).
type Option func(*Store)

// WithFilePath overrides where the encrypted store is written. Intended for
// tests; production uses cookies.json in the config dir.
func WithFilePath(path string) Option {
	return func(s *Store) { s.filePath = path }
}

// WithKeyring replaces the OS keychain. Intended for tests.
func WithKeyring(kr keyringAPI) Option {
	return func(s *Store) { s.keyring = kr }
}

// WithKeyFile sets whether the user chose to keep the key in cookies.key.
// Logins stored under another key move to it when they are next read.
func WithKeyFile(on bool) Option {
	return func(s *Store) { s.keyFile = on }
}

// NewStore returns a Store backed by cookies.json in the config dir
// (encrypted), so VLREC_CONFIG_DIR moves the logins with the rest of the
// daemon's state.
func NewStore(opts ...Option) *Store {
	s := &Store{
		filePath:       vlconfig.DefaultFilePath(cookieFileName),
		keyring:        osKeyring{},
		machineIDPaths: []string{"/etc/machine-id", "/var/lib/dbus/machine-id"},
		hostname:       os.Hostname,
	}
	for _, o := range opts {
		o(s)
	}
	if s.filePath == vlconfig.DefaultFilePath(cookieFileName) {
		migrateLegacyCookieFile(s.filePath)
	}
	return s
}

// migrateLegacyCookieFile moves a pre-existing ~/.vodlabs-cookies.json into the
// config dir once, so stored logins survive the move. Skipped when
// VLREC_CONFIG_DIR is set: a redirected profile inherits nothing.
func migrateLegacyCookieFile(dst string) {
	if vlconfig.ConfigDirOverridden() {
		return
	}
	if _, err := os.Stat(dst); err == nil {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	legacy := filepath.Join(home, legacyCookieFileName)
	if _, err := os.Stat(legacy); err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return
	}
	// Best effort: a failed migration leaves the legacy file untouched and the
	// user signs in again, which is recoverable. Losing it is not.
	_ = os.Rename(legacy, dst)
}

// Set upserts one platform's session (replacing any existing login for it). It
// fails with ErrLocked rather than replace logins that may still be opened, and
// puts aside a jar nothing opens.
func (s *Store) Set(sess Session) error {
	if sess.Platform == "" {
		return fmt.Errorf("session platform is empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retryAt = time.Time{}
	sessions, err := s.load()
	if errors.Is(err, ErrUnreadable) {
		if err := os.Rename(s.filePath, s.filePath+unreadableSuffix); err != nil {
			return fmt.Errorf("put the unreadable cookie store aside: %w", err)
		}
		sessions, err = s.load()
	}
	if err != nil {
		return err
	}
	sessions[sess.Platform] = sess
	return s.save(sessions)
}

// Get returns the stored session for a platform, if any. PRIVACY: callers get
// the secret cookie values here; only the cookie-injection path should call it.
func (s *Store) Get(platform string) (Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sessions, err := s.load()
	if err != nil {
		return Session{}, false
	}
	sess, ok := sessions[platform]
	return sess, ok
}

// Has reports whether a session exists for the platform (no secrets returned).
func (s *Store) Has(platform string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	sessions, err := s.load()
	if err != nil {
		return false
	}
	_, ok := sessions[platform]
	return ok
}

// SetHealth records the outcome of an authenticated check for a platform: a
// still-valid login (healthy=true) or one the platform rejected (healthy=false),
// stamped with checkedAt (unix seconds). It clears Refused. No-ops if the
// platform isn't stored.
func (s *Store) SetHealth(platform string, healthy bool, checkedAt int64) error {
	return s.setVerdict(platform, healthy, false, checkedAt)
}

// SetRefused records that the platform turns the stored account itself away:
// unhealthy, and Refused. No-ops if the platform isn't stored.
func (s *Store) SetRefused(platform string, checkedAt int64) error {
	return s.setVerdict(platform, false, true, checkedAt)
}

func (s *Store) setVerdict(platform string, healthy, refused bool, checkedAt int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sessions, err := s.load()
	if err != nil {
		return err
	}
	sess, ok := sessions[platform]
	if !ok {
		return nil
	}
	sess.Healthy = healthy
	sess.Refused = refused
	sess.LastCheckedAt = checkedAt
	sessions[platform] = sess
	return s.save(sessions)
}

// Remove deletes the stored session for a platform (sign out). Removing a
// platform that isn't stored is not an error.
func (s *Store) Remove(platform string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retryAt = time.Time{}
	sessions, err := s.load()
	if err != nil {
		return err
	}
	if _, ok := sessions[platform]; !ok {
		return nil
	}
	delete(sessions, platform)
	return s.save(sessions)
}

// List returns the NON-SECRET status of every stored session, sorted by
// platform. Safe to surface to the UI and KV. It is empty when the store can't
// be read; TryList says so.
func (s *Store) List() []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.list()
	if err != nil {
		return nil
	}
	return list
}

// TryList is List for a caller that must tell an empty store from one it can't
// read, which it reports as ErrLocked or ErrUnreadable. It asks a locked
// keychain again at once.
func (s *Store) TryList() ([]Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retryAt = time.Time{}
	return s.list()
}

// UseKeyFile turns keeping the key in cookies.key on or off, and moves the
// stored logins to the key that then applies. A key in that file survives a
// change of machine id or home folder, but opens the logins for anyone who has
// a copy of the config dir.
//
// The choice stands when it fails with ErrLocked, and the logins move once they
// can be read; and with ErrUnreadable, for the next sign-in. After any other
// error, nothing has changed.
func (s *Store) UseKeyFile(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		if _, err := s.fileKey(); err != nil {
			return err
		}
	}
	prev := s.keyFile
	s.keyFile = on
	s.retryAt = time.Time{}
	sessions, err := s.load()
	if errors.Is(err, ErrLocked) || errors.Is(err, ErrUnreadable) {
		return err
	}
	if err == nil && len(sessions) > 0 && (on || s.opened.source == sourceFile) {
		s.opened = storeKey{} // save picks the key that applies now
		err = s.save(sessions)
	}
	if err != nil {
		s.keyFile = prev
		return err
	}
	if !on && s.opened.source != sourceFile {
		// Best effort: the key in it no longer opens anything.
		_ = os.Remove(s.keyFilePath())
	}
	return nil
}

// KeyPlace says where the key of the stored logins is kept. It holds no secret.
type KeyPlace struct {
	// FileChosen is whether the user chose the key file (UseKeyFile).
	FileChosen bool `json:"file_chosen"`
	// Kept is "keychain", "machine" (derived from the machine id and the home
	// folder) or "file", and empty while no login is stored.
	Kept string `json:"kept,omitempty"`
	// File is the key file's path, when the key is in it.
	File string `json:"file,omitempty"`
}

// KeyPlace returns where the key of the stored logins is kept. It answers for
// logins that can't be read too, and never asks the keychain.
func (s *Store) KeyPlace() KeyPlace {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := KeyPlace{FileChosen: s.keyFile}
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		return p
	}
	var env fileEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return p
	}
	p.Kept = string(env.Key)
	if env.Key == sourceFile {
		p.File = s.keyFilePath()
	}
	return p
}

// --- persistence (caller holds s.mu) ---

func (s *Store) list() ([]Status, error) {
	sessions, err := s.load()
	if err != nil {
		return nil, err
	}
	out := make([]Status, 0, len(sessions))
	for _, sess := range sessions {
		out = append(out, sess.Status())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Platform < out[j].Platform })
	return out, nil
}

type fileEnvelope struct {
	Version int `json:"v"`
	// Key is where the key that encrypted Data is kept. Empty in a jar written
	// before it was recorded.
	Key  keySource `json:"key,omitempty"`
	Data string    `json:"data"` // base64(nonce || AES-256-GCM ciphertext)
}

// load reads and decrypts the store. A missing file yields an empty map. A jar
// that doesn't record its key's source, was written under the hostname-derived
// key, or isn't under the key file the user chose, is re-saved. One that can't be
// decrypted is ErrLocked or ErrUnreadable, never an empty map: a caller that
// took it for empty would write over it.
func (s *Store) load() (map[string]Session, error) {
	raw, err := os.ReadFile(s.filePath)
	if os.IsNotExist(err) {
		// The next save picks a key of its own.
		s.opened, s.lockedErr = storeKey{}, nil
		return map[string]Session{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read cookie store: %w", err)
	}
	if s.lockedErr != nil && time.Now().Before(s.retryAt) {
		return nil, s.lockedErr
	}
	s.lockedErr = nil
	var env fileEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, s.unreadable("")
	}
	blob, err := base64.StdEncoding.DecodeString(env.Data)
	if err != nil {
		return nil, s.unreadable("")
	}
	plain, key, err := s.open(env.Key, blob)
	if errors.Is(err, ErrLocked) {
		s.lockedErr, s.retryAt = err, time.Now().Add(LockedRetry)
	}
	if err != nil {
		return nil, err
	}
	var sessions map[string]Session
	if err := json.Unmarshal(plain, &sessions); err != nil {
		return nil, s.unreadable("")
	}
	if sessions == nil {
		sessions = map[string]Session{}
	}
	if key.source == sourceHostname {
		key = storeKey{} // re-saved under a key that outlives the hostname
	}
	if s.keyFile && key.source != sourceFile {
		// Kept under its old key while the key file can't be used.
		if fk, err := s.fileKey(); err == nil {
			key = storeKey{source: sourceFile, key: fk}
		}
	}
	s.opened = key
	if key.key == nil || key.source != env.Key {
		// Best effort: on failure the next load tries again.
		_ = s.save(sessions)
	}
	return sessions, nil
}

// open decrypts the jar with the key kept at source, or, when the jar doesn't
// say, with whichever key opens it.
func (s *Store) open(source keySource, blob []byte) ([]byte, storeKey, error) {
	if s.keyOverride != nil {
		plain, err := decrypt(s.keyOverride, blob)
		if err != nil {
			return nil, storeKey{}, s.unreadable("")
		}
		return plain, storeKey{key: s.keyOverride}, nil
	}
	if s.opened.key != nil {
		if plain, err := decrypt(s.opened.key, blob); err == nil {
			return plain, s.opened, nil
		}
	}
	sources := []keySource{source}
	if source == "" {
		// The keychain comes last: asking it can raise an unlock prompt.
		sources = []keySource{sourceMachine, sourceFile, sourceHostname, sourceKeychain}
	}
	var locked error
	for _, src := range sources {
		key, err := s.readKey(src)
		if err != nil {
			locked = err
			continue
		}
		if key == nil {
			continue
		}
		if plain, err := decrypt(key, blob); err == nil {
			return plain, storeKey{source: src, key: key}, nil
		}
	}
	if locked != nil {
		return nil, storeKey{}, fmt.Errorf("%w: %w", ErrLocked, locked)
	}
	return nil, storeKey{}, s.unreadable(source)
}

// unreadable is ErrUnreadable with the likely reason, given where the jar's key
// is kept, and what the user can do about it. An empty source is one the jar
// doesn't name.
func (s *Store) unreadable(source keySource) error {
	reason, advice := "the key it was encrypted with is gone", "Sign in again to replace them"
	switch source {
	case sourceKeychain:
		reason = "its key is no longer in the system keychain"
	case sourceMachine:
		reason = "its key, made from this machine's ID and the recorder's home folder (HOME), no longer fits because one of them changed"
		if !s.keyFile {
			advice = "To keep logins through such changes, run 'vod config login-key file'. Then sign in again to replace them"
		}
	case sourceFile:
		reason = fmt.Sprintf("its key file %s is missing or was replaced", s.keyFilePath())
	}
	return fmt.Errorf("%w: %s is damaged, or %s. %s", ErrUnreadable, s.filePath, reason, advice)
}

// save encrypts and writes the store atomically with 0600 permissions.
func (s *Store) save(sessions map[string]Session) error {
	if len(sessions) == 0 {
		// Nothing to store — remove the file so an empty store leaves no trace.
		for _, path := range []string{s.filePath, s.filePath + unreadableSuffix} {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove cookie store: %w", err)
			}
		}
		s.opened = storeKey{}
		return nil
	}
	plain, err := json.Marshal(sessions)
	if err != nil {
		return fmt.Errorf("marshal sessions: %w", err)
	}
	key := s.opened
	if key.key == nil {
		if key, err = s.newKey(); err != nil {
			return err
		}
	}
	blob, err := encrypt(key.key, plain)
	if err != nil {
		return err
	}
	env := fileEnvelope{Version: fileVersion, Key: key.source, Data: base64.StdEncoding.EncodeToString(blob)}
	out, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return err
	}
	// The config dir may not exist yet.
	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o700); err != nil {
		return fmt.Errorf("create cookie store dir: %w", err)
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, out, 0600); err != nil {
		return fmt.Errorf("write cookie store: %w", err)
	}
	if err := os.Rename(tmp, s.filePath); err != nil {
		return fmt.Errorf("replace cookie store: %w", err)
	}
	s.opened = key
	return nil
}

// newKey returns the key for a jar that has none yet: the random key in
// cookies.key when the user chose it, else the keychain-held key when a
// keychain is available, else one derived from the machine id, else the one in
// cookies.key after all. The random keys are created on first use.
//
// Without a keychain the key is weaker, but the jar is never plaintext. The
// machine id's defends against casual disk/backup harvesting, the key file only
// against a copy of the jar alone, and neither against a local attacker running
// as this user.
func (s *Store) newKey() (storeKey, error) {
	if s.keyOverride != nil {
		return storeKey{key: s.keyOverride}, nil
	}
	if !s.keyFile {
		if key := s.newKeychainKey(); key != nil {
			return storeKey{source: sourceKeychain, key: key}, nil
		}
		if id := s.machineID(); id != "" {
			return storeKey{source: sourceMachine, key: derivedKey(id)}, nil
		}
	}
	key, err := s.fileKey()
	if err != nil {
		return storeKey{}, err
	}
	return storeKey{source: sourceFile, key: key}, nil
}

// readKey returns the key kept at source: nil when it holds none, an error when
// it can't be read right now. It never creates one.
func (s *Store) readKey(source keySource) ([]byte, error) {
	switch source {
	case sourceKeychain:
		key, err := s.keychainKey()
		if err != nil {
			return nil, fmt.Errorf("the system keychain can't be opened (%w). "+
				"Unlock it and try again, or delete %s to start over", err, s.filePath)
		}
		return key, nil
	case sourceMachine:
		if id := s.machineID(); id != "" {
			return derivedKey(id), nil
		}
	case sourceFile:
		if _, err := os.Stat(s.keyFilePath()); errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return s.readFileKey()
	case sourceHostname:
		return s.hostnameKey(), nil
	}
	return nil, nil
}

// keychainKey returns the key in the OS keychain: nil when the keychain has
// none, or the platform has no keychain, and an error when it can't tell.
func (s *Store) keychainKey() ([]byte, error) {
	b64, err := s.getKeychainItem()
	if errors.Is(err, keyring.ErrNotFound) || errors.Is(err, keyring.ErrUnsupportedPlatform) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(key) != 32 {
		return nil, nil
	}
	return key, nil
}

// newKeychainKey returns the keychain's key, creating it when the keychain
// answers that it has none. Nil when the keychain can't be used. A keychain
// that fails to answer may hold the key of a jar put aside, so nothing is
// written to it.
func (s *Store) newKeychainKey() []byte {
	key, err := s.keychainKey()
	if err != nil || key != nil {
		return key
	}
	key = make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil
	}
	if err := s.setKeychainItem(base64.StdEncoding.EncodeToString(key)); err != nil {
		return nil
	}
	// A key the keychain accepts but doesn't give back would lock the jar for
	// good.
	if stored, err := s.keychainKey(); err != nil || !bytes.Equal(stored, key) {
		return nil
	}
	return key
}

// getKeychainItem reads the keychain entry within keychainTimeout. While an
// earlier call is still open it fails at once, so a locked keychain shows the
// user one unlock prompt, and that call's answer is used when it comes.
func (s *Store) getKeychainItem() (string, error) {
	if s.asked != nil {
		select {
		case a := <-s.asked:
			s.asked = nil
			if a.err == nil {
				return a.key, nil
			}
			// It may have failed long ago: ask again.
		default:
			return "", errKeychainTimeout
		}
	}
	kr := s.keychain()
	return s.askKeychain(func() (string, error) {
		return kr.Get(keyringCookieService, keyEncKeyItem)
	})
}

// setKeychainItem writes the keychain entry within keychainTimeout. It is only
// called once getKeychainItem has had an answer, so no other call is open.
func (s *Store) setKeychainItem(key string) error {
	kr := s.keychain()
	_, err := s.askKeychain(func() (string, error) {
		return key, kr.Set(keyringCookieService, keyEncKeyItem, key)
	})
	return err
}

// askKeychain runs one keychain call, and leaves it open in s.asked when it
// takes longer than keychainTimeout.
func (s *Store) askKeychain(call func() (string, error)) (string, error) {
	ch := make(chan keychainAnswer, 1)
	go func() {
		key, err := call()
		ch <- keychainAnswer{key, err}
	}()
	select {
	case a := <-ch:
		return a.key, a.err
	case <-time.After(keychainTimeout):
		s.asked = ch
		return "", errKeychainTimeout
	}
}

func (s *Store) keychain() keyringAPI {
	if s.keyring == nil {
		return osKeyring{}
	}
	return s.keyring
}

// derivedKey hashes a stable, non-portable machine identifier into a key, so
// the encrypted file can't be decrypted by simply copying it elsewhere.
func derivedKey(id string) []byte {
	h := sha256.New()
	h.Write([]byte(machineKeySalt))
	h.Write([]byte(id))
	if home, err := os.UserHomeDir(); err == nil {
		h.Write([]byte(home))
	}
	return h.Sum(nil)
}

// machineID returns the host's machine id, or "" when it has none. It is not
// required to be secret — it just anchors the derived key to this host.
func (s *Store) machineID() string {
	for _, p := range s.machineIDPaths {
		if b, err := os.ReadFile(p); err == nil {
			if id := strings.TrimSpace(string(b)); id != "" {
				return id
			}
		}
	}
	return ""
}

// hostnameKey returns the key a host with no keychain and no machine id
// derived from its hostname, which a container changes on every recreate. Nil
// when the host has a machine id: its current key is that same derivation.
func (s *Store) hostnameKey() []byte {
	if s.keyOverride != nil || s.machineID() != "" || s.hostname == nil {
		return nil
	}
	host, err := s.hostname()
	if err != nil || host == "" {
		return nil
	}
	return derivedKey(host)
}

func (s *Store) keyFilePath() string {
	return filepath.Join(filepath.Dir(s.filePath), keyFileName)
}

// fileKey reads the random key in cookies.key, creating it on first use.
func (s *Store) fileKey() ([]byte, error) {
	path := s.keyFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create cookie key dir: %w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate key: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, werr := f.Write([]byte(base64.StdEncoding.EncodeToString(key)))
		// Logins that move to this key can't be opened without it. Best effort:
		// not every filesystem can sync.
		_ = f.Sync()
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(path)
			return nil, fmt.Errorf("write cookie key: %w", werr)
		}
		return key, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create cookie key: %w", err)
	}
	return s.readFileKey()
}

// readFileKey reads the random key in an existing cookies.key.
func (s *Store) readFileKey() ([]byte, error) {
	path := s.keyFilePath()
	// Another process may have created it a moment ago and still be writing.
	for range 20 {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read cookie key: %w", err)
		}
		if key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b))); err == nil && len(key) == 32 {
			return key, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("cookie key %s is corrupt; delete it and sign in again", path)
}

func encrypt(key, plaintext []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

func decrypt(key, blob []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(blob) < ns {
		return nil, fmt.Errorf("ciphertext too short")
	}
	nonce, ct := blob[:ns], blob[ns:]
	return gcm.Open(nil, nonce, ct, nil)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
