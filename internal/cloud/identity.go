package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
)

// This recorder's identity is a key it registers once and keeps. Registering
// again makes it a different recorder to the service, so that may happen only
// when there is no identity left to read, never when one can't be read yet: a
// daemon started at boot runs before the user's keychain is unlocked.

var (
	// errNoIdentity means no identity is stored, so this recorder may register.
	errNoIdentity = errors.New("no stored credentials")
	// errIdentityLocked means an identity is stored but can't be read right
	// now.
	errIdentityLocked = errors.New("this recorder's identity can't be read")
	// errDamagedCreds means the credentials file holds no identity.
	errDamagedCreds = errors.New("the credentials file is damaged")
)

// identityLockedRetry is how often an identity that can't be read is tried
// again. Asking a locked keychain can put an unlock prompt on the user's
// screen, so this is slower than the first retries of a failed registration.
var identityLockedRetry = 2 * time.Minute

// identityHome names the store whose copy of the identity counts. It is kept in
// a file of its own beside the credentials file, because a locked keychain
// can't say whether it holds an identity. The file holds this one word and no
// secret.
type identityHome string

const (
	// homeUnrecorded is an install that has no such file: a first run, or the
	// first start of a version that keeps one.
	homeUnrecorded identityHome = ""
	// homeKeychain: the identity is in the keychain. While that can't be read,
	// the recorder waits.
	homeKeychain identityHome = "keychain"
	// homeFile: the identity is in the credentials file, and any in the
	// keychain is an older one.
	homeFile identityHome = "file"
	// homeAny: no identity is known to be in the keychain. One found there
	// counts before the file's, but a keychain that can't be read is passed
	// over: on a host without one, that is every time.
	homeAny identityHome = "any"
)

// identityHomePath is where the identityHome is kept.
func identityHomePath() string {
	return homeFilePath(".vodlabs-identity-store", "")
}

// readIdentityHome returns the recorded identityHome, or homeUnrecorded.
func readIdentityHome() identityHome {
	b, err := os.ReadFile(identityHomePath())
	if err != nil {
		return homeUnrecorded
	}
	switch h := identityHome(strings.TrimSpace(string(b))); h {
	case homeKeychain, homeFile, homeAny:
		return h
	}
	return homeUnrecorded
}

// recordIdentityHome records where the identity is kept. A failure is only
// logged: the identity itself is stored, and the next start records it again.
func (c *Client) recordIdentityHome(h identityHome) {
	if readIdentityHome() == h {
		return
	}
	if err := writeFileAtomic(identityHomePath(), []byte(h+"\n")); err != nil {
		c.logger.Warn("Could not record where the credentials are kept",
			"path", identityHomePath(), "error", err)
	}
}

// keychainAPI is the part of go-keyring the identity uses, swapped by tests.
type keychainAPI interface {
	Get(service, user string) (string, error)
	Set(service, user, password string) error
}

type osKeychain struct{}

func (osKeychain) Get(service, user string) (string, error) { return keyring.Get(service, user) }
func (osKeychain) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}

var keychain keychainAPI = osKeychain{}

// keychainTimeout bounds a keychain call. A locked keychain asks the user to
// unlock it, and on a host with no one to answer the call never returns.
var keychainTimeout = 10 * time.Second

var errKeychainTimeout = errors.New("it didn't answer")

// keychainAnswer is what readKeychainCreds returned.
type keychainAnswer struct {
	creds fileCreds
	err   error
}

// readKeychain is readKeychainCreds within keychainTimeout. A read that takes
// longer is left waiting and is the one the next call takes up, so a locked
// keychain asks the user once.
func (c *Client) readKeychain() (fileCreds, error) {
	if c.keychainRead == nil {
		kc, service, ch := keychain, keyringServiceName(), make(chan keychainAnswer, 1)
		go func() {
			creds, err := readKeychainCreds(kc, service)
			ch <- keychainAnswer{creds, err}
		}()
		c.keychainRead = ch
	}
	select {
	case a := <-c.keychainRead:
		c.keychainRead = nil
		return a.creds, a.err
	case <-time.After(keychainTimeout):
		return fileCreds{}, errKeychainTimeout
	}
}

// writeKeychain is writeKeychainCreds within keychainTimeout.
func writeKeychain(creds fileCreds) error {
	kc, service, ch := keychain, keyringServiceName(), make(chan error, 1)
	go func() { ch <- writeKeychainCreds(kc, service, creds) }()
	select {
	case err := <-ch:
		return err
	case <-time.After(keychainTimeout):
		return errKeychainTimeout
	}
}

// readKeychainCreds reads the identity in the OS keychain. The error is
// errNoIdentity when the keychain answers that it has none, or the platform has
// no keychain, and the keychain's own when it can't tell.
func readKeychainCreds(kc keychainAPI, service string) (fileCreds, error) {
	var creds fileCreds
	for _, item := range []struct {
		name string
		dst  *string
	}{
		{keyringNKeySeed, &creds.NKeySeed},
		{keyringClientID, &creds.ClientID},
		{keyringAccountID, &creds.AccountID},
	} {
		v, err := kc.Get(service, item.name)
		if errors.Is(err, keyring.ErrNotFound) || errors.Is(err, keyring.ErrUnsupportedPlatform) {
			return fileCreds{}, errNoIdentity
		}
		if err != nil {
			return fileCreds{}, err
		}
		*item.dst = v
	}
	return creds, nil
}

func writeKeychainCreds(kc keychainAPI, service string, creds fileCreds) error {
	if err := kc.Set(service, keyringNKeySeed, creds.NKeySeed); err != nil {
		return err
	}
	if err := kc.Set(service, keyringClientID, creds.ClientID); err != nil {
		return err
	}
	return kc.Set(service, keyringAccountID, creds.AccountID)
}

// readFileCreds reads the identity in the credentials file. The error is
// fs.ErrNotExist when there is no file, and errDamagedCreds when it holds no
// identity.
func readFileCreds() (fileCreds, error) {
	data, err := os.ReadFile(credsFilePath())
	if err != nil {
		return fileCreds{}, err
	}
	var creds fileCreds
	if err := json.Unmarshal(data, &creds); err != nil {
		return fileCreds{}, fmt.Errorf("%w: %w", errDamagedCreds, err)
	}
	if creds.NKeySeed == "" || creds.ClientID == "" {
		return fileCreds{}, errDamagedCreds
	}
	return creds, nil
}

// loadCredentials loads this recorder's identity from the keychain or the
// credentials file. It fails with errNoIdentity only when neither can hold one,
// and with errIdentityLocked when one is there but can't be read now.
func (c *Client) loadCredentials() error {
	log := c.logger.With("func", "loadCredentials")
	home := readIdentityHome()

	var keychainErr error // why the keychain could not answer
	if home != homeFile {
		creds, err := c.readKeychain()
		if err == nil {
			c.setIdentity(creds)
			c.recordIdentityHome(homeKeychain)
			log.Info("Loaded credentials from keyring",
				"client_id", creds.ClientID, "account_id", creds.AccountID)
			return nil
		}
		if !errors.Is(err, errNoIdentity) {
			keychainErr = err
		}
		if keychainErr != nil && home == homeKeychain {
			return lockedKeychain(keychainErr)
		}
	}

	creds, err := readFileCreds()
	switch {
	case err == nil:
		c.setIdentity(creds)
		if home != homeFile {
			c.recordIdentityHome(homeAny)
		}
		log.Info("Loaded credentials from file",
			"client_id", creds.ClientID, "account_id", creds.AccountID)
		return nil
	case errors.Is(err, errDamagedCreds):
		log.Warn("Ignoring the credentials file", "path", credsFilePath(), "error", err)
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %w", errIdentityLocked, err)
	}

	if home == homeUnrecorded && keychainErr != nil && c.hadIdentity {
		// An earlier version registered and left no file, so the identity is in
		// the keychain.
		return lockedKeychain(keychainErr)
	}
	if home != homeFile {
		c.recordIdentityHome(homeAny)
	}
	return errNoIdentity
}

// lockedKeychain is errIdentityLocked with what the user can do about it.
func lockedKeychain(err error) error {
	return fmt.Errorf("%w: it is in the system keychain, which can't be opened (%w). "+
		"Unlock the keychain. If that is no longer possible, write the word \"file\" to %s "+
		"to register this recorder as a new one", errIdentityLocked, err, identityHomePath())
}

// saveCredentials saves this recorder's identity to the keychain, or to the
// credentials file where the keychain can't be used.
func (c *Client) saveCredentials() error {
	log := c.logger.With("func", "saveCredentials", "client_id", c.clientID, "account_id", c.accountID)
	creds := fileCreds{NKeySeed: c.nkeySeed, ClientID: c.clientID, AccountID: c.accountID}
	keychainErr := writeKeychain(creds)
	if keychainErr == nil {
		c.recordIdentityHome(homeKeychain)
		log.Info("Saved credentials to keyring")
		return nil
	}

	log.Info("Keyring unavailable, saving credentials to file", "error", keychainErr)
	data, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal credentials: %w", err)
	}
	if err := os.WriteFile(credsFilePath(), data, 0600); err != nil {
		return fmt.Errorf("failed to write credentials file: %w", err)
	}
	if readIdentityHome() == homeKeychain {
		// The keychain still holds the identity this one replaces.
		c.recordIdentityHome(homeFile)
	}
	log.Info("Saved credentials to file", "path", credsFilePath())
	return nil
}

// setIdentity makes creds the identity this client signs with.
func (c *Client) setIdentity(creds fileCreds) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nkeySeed = creds.NKeySeed
	c.clientID = creds.ClientID
	c.accountID = creds.AccountID
}

// obtainIdentity loads this recorder's identity, or registers one when none is
// stored.
func (c *Client) obtainIdentity(ctx context.Context) error {
	err := c.loadCredentials()
	if !errors.Is(err, errNoIdentity) {
		return err
	}
	c.logger.Info("No existing credentials, registering...")
	return c.register(ctx)
}
