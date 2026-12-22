package daemon

import (
	"errors"
	"fmt"

	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

// loginKeyFileChosen reports whether [logins] key asks for the key file.
func (a *App) loginKeyFileChosen() bool {
	switch key := a.appCfg.Logins.Key; key {
	case vlconfig.LoginKeyFile:
		return true
	case vlconfig.LoginKeyAuto, "":
	default:
		a.log.Warn(`Unknown [logins] key in the config file; using "auto"`, "key", key)
	}
	return false
}

// SetLoginKeyFile moves the stored logins to the key file, or back off it, and
// records the choice in config.toml. An error that is platformauth.ErrLocked or
// ErrUnreadable means the choice was made, but the logins stored now couldn't
// be moved. Implements vlapi.LoginKeyController.
func (a *App) SetLoginKeyFile(on bool) error {
	moveErr := a.cookieStore.UseKeyFile(on)
	if moveErr != nil && !errors.Is(moveErr, platformauth.ErrLocked) && !errors.Is(moveErr, platformauth.ErrUnreadable) {
		return fmt.Errorf("failed to change the login key: %w", moveErr)
	}
	key := vlconfig.LoginKeyAuto
	if on {
		key = vlconfig.LoginKeyFile
	}
	a.cfgMu.RLock()
	path := a.appCfg.Daemon.ConfigFilePath
	a.cfgMu.RUnlock()
	a.cfgFileMu.Lock()
	err := writeConfigKey(path, "logins.key", key)
	a.cfgFileMu.Unlock()
	if err != nil {
		return fmt.Errorf("failed to persist config: %w", err)
	}
	a.cfgMu.Lock()
	a.appCfg.Logins.Key = key
	a.cfgMu.Unlock()
	a.log.Info("Login key setting changed", "key", key, "logins_moved", moveErr == nil)
	return moveErr
}
