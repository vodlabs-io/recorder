package appproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/zalando/go-keyring"
)

// The username and password live in the OS credential store (Keychain,
// Credential Manager, Secret Service), never in a file: one item per config
// file, so separate profiles keep separate proxies.

const keychainService = "VodLabs Recorder proxy"

// keychainTimeout bounds a keychain call, which can wait on a locked
// keychain's prompt.
var keychainTimeout = 10 * time.Second

// ErrNoCredentials means no username and password are saved.
var ErrNoCredentials = errors.New("no proxy username and password are saved")

// ErrNoKeychain means the credential store can't be used, as in a container.
var ErrNoKeychain = errors.New("this computer has no credential store Recorder can use to keep the proxy password; set HTTPS_PROXY=socks5://user:password@host:port in Recorder's environment instead")

// keychainAPI is the part of go-keyring used here, swapped by tests.
type keychainAPI interface {
	Get(service, user string) (string, error)
	Set(service, user, password string) error
	Delete(service, user string) error
}

type osKeychain struct{}

func (osKeychain) Get(service, user string) (string, error) { return keyring.Get(service, user) }
func (osKeychain) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}
func (osKeychain) Delete(service, user string) error { return keyring.Delete(service, user) }

var keychain keychainAPI = osKeychain{}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// LoadCredentials reads the username and password saved for the config file
// at account.
func LoadCredentials(account string) (user, pass string, err error) {
	kc := keychain
	v, err := withTimeout(func() (string, error) { return kc.Get(keychainService, account) })
	if errors.Is(err, keyring.ErrNotFound) {
		return "", "", ErrNoCredentials
	}
	if err != nil {
		return "", "", fmt.Errorf("can't read the proxy password from the credential store: %w", err)
	}
	var c credentials
	if err := json.Unmarshal([]byte(v), &c); err != nil || c.Username == "" {
		return "", "", errors.New("the saved proxy username and password are damaged; enter them again")
	}
	return c.Username, c.Password, nil
}

// SaveCredentials saves the username and password for the config file at
// account.
func SaveCredentials(account, user, pass string) error {
	b, err := json.Marshal(credentials{Username: user, Password: pass})
	if err != nil {
		return err
	}
	kc := keychain
	_, err = withTimeout(func() (string, error) { return "", kc.Set(keychainService, account, string(b)) })
	if err != nil {
		if errors.Is(err, keyring.ErrUnsupportedPlatform) {
			return ErrNoKeychain
		}
		return fmt.Errorf("%w (%v)", ErrNoKeychain, err)
	}
	return nil
}

// DeleteCredentials removes the username and password saved for the config
// file at account. Deleting none is not an error.
func DeleteCredentials(account string) error {
	kc := keychain
	_, err := withTimeout(func() (string, error) { return "", kc.Delete(keychainService, account) })
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("can't remove the proxy password from the credential store: %w", err)
	}
	return nil
}

var errKeychainTimeout = errors.New("the credential store didn't answer; it may be locked")

func withTimeout(fn func() (string, error)) (string, error) {
	type result struct {
		v   string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := fn()
		ch <- result{v, err}
	}()
	t := time.NewTimer(keychainTimeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-t.C:
		return "", errKeychainTimeout
	}
}

// Account names the credential store item for the config file at path.
func Account(configFile string) string {
	if abs, err := filepath.Abs(configFile); err == nil {
		return abs
	}
	return configFile
}

// Saved is the part of the setting kept in config.toml.
type Saved struct {
	Enabled bool
	Host    string
	Port    int
	// Auth is whether the credential store holds a username and password.
	Auth bool
}

// Load builds the settings from what config.toml saved and, when they have a
// login, the credential store item for the config file at account. The error
// says why a proxy that is on can't be used; a proxy that is off loads
// without one.
func Load(c Saved, account string) (Settings, error) {
	raw := Settings{Enabled: c.Enabled, Host: c.Host, Port: c.Port}
	s, err := raw.Normalize()
	if err != nil {
		if !c.Enabled {
			return Settings{}, nil
		}
		return raw, fmt.Errorf("the proxy setting in config.toml isn't valid: %v", err)
	}
	if s.Enabled && c.Auth {
		user, pass, err := LoadCredentials(account)
		if err != nil {
			return s, err
		}
		s.Username, s.Password = user, pass
	}
	return s, nil
}
