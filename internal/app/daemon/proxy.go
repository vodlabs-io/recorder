package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/knadh/koanf/parsers/toml"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
	"github.com/vodlabs-io/recorder/internal/appproxy"
	"github.com/vodlabs-io/recorder/internal/cloud"
	"github.com/vodlabs-io/recorder/internal/sysproxy"
	"github.com/vodlabs-io/recorder/internal/vlapi"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

const (
	// proxyStatusKey is the proxy's status in KV, for the app.
	proxyStatusKey = "daemon.proxy"
	// proxyKeyFileName holds the key the app presents to the relay.
	proxyKeyFileName = "proxy-relay.key"
	// proxyRetryEvery is how often a proxy whose login couldn't be read
	// tries again, as a keychain locked at login opens later.
	proxyRetryEvery = 30 * time.Second
)

// proxyState is the daemon's copy of the saved login, so reading the setting
// doesn't go to the credential store each time.
type proxyState struct {
	mu sync.Mutex
	// login is the saved username and password, once read.
	user, pass string
	loaded     bool
}

// loadProxy applies the [proxy] setting before anything connects. A proxy
// that is on but can't be used fails every connection until it can.
func (a *App) loadProxy() {
	c := a.appCfg.Proxy
	s, err := appproxy.Load(savedProxy(c), a.proxyAccount())
	if err == nil && s.Username != "" {
		a.proxy.user, a.proxy.pass, a.proxy.loaded = s.Username, s.Password, true
	}
	appproxy.Apply(s, err)
}

func savedProxy(c vlconfig.ProxyConfig) appproxy.Saved {
	return appproxy.Saved{Enabled: c.Enabled, Host: c.Host, Port: c.Port, Auth: c.Auth}
}

func (a *App) proxyAccount() string {
	return appproxy.Account(a.appCfg.Daemon.ConfigFilePath)
}

// logProxy says which proxy, if any, connections go through.
func (a *App) logProxy() {
	if s, err := appproxy.Current(); s.Enabled {
		if err != nil {
			a.log.Warn("The proxy is on but can't be used; nothing connects until it can", "proxy", s.String(), "error", err)
		} else {
			a.log.Info("Connecting through the proxy set in Recorder", "proxy", s.String())
		}
	} else if p := sysproxy.Applied(); p != "" {
		a.log.Info("Using the system proxy", "proxy", p)
	}
}

// startProxy publishes the proxy's status, keeps it tested, and runs the
// relay the app's own connections go through.
func (a *App) startProxy(ctx context.Context) {
	appproxy.SetPublisher(func(st appproxy.Status) {
		b, err := json.Marshal(st)
		if err != nil {
			return
		}
		pctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := a.natsKV.Put(pctx, proxyStatusKey, b); err != nil {
			a.log.Warn("Failed to write the proxy status", "error", err)
		}
	})
	go appproxy.Monitor(ctx, proxyCheckTarget())
	if !vlconfig.RunningInContainer() {
		go appproxy.RunRelay(ctx, appproxy.RelayOptions{
			KeyFile:  vlconfig.DefaultFilePath(proxyKeyFileName),
			Port:     a.appCfg.Proxy.RelayPort,
			SavePort: a.saveRelayPort,
			Logger:   a.log.With("component", "proxy-relay"),
		})
	}
	go a.retryProxyLogin(ctx)
}

// proxyCheckTarget is where a connection test connects through the proxy:
// the VodLabs service, which every recorder needs to reach.
func proxyCheckTarget() string {
	const fallback = "api.vodlabs.io:443"
	u, err := url.Parse(cloud.APIBaseURL())
	if err != nil || u.Hostname() == "" || appproxy.IsLoopback(u.Hostname()) {
		return fallback
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// retryProxyLogin reads the saved login again while the proxy is on but
// couldn't read it, as a keychain locked at login opens later.
func (a *App) retryProxyLogin(ctx context.Context) {
	t := time.NewTicker(proxyRetryEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s, err := appproxy.Current()
		var unusable *appproxy.Unusable
		if !s.Enabled || !errors.As(err, &unusable) {
			continue
		}
		a.proxy.mu.Lock()
		a.cfgMu.RLock()
		c := a.appCfg.Proxy
		a.cfgMu.RUnlock()
		next, err := appproxy.Load(savedProxy(c), a.proxyAccount())
		if err == nil {
			a.proxy.user, a.proxy.pass, a.proxy.loaded = next.Username, next.Password, next.Username != ""
			a.log.Info("The proxy's login can be read now", "proxy", next.String())
		}
		appproxy.Apply(next, err)
		a.proxy.mu.Unlock()
	}
}

// Proxy answers proxy.get. Implements vlapi.ProxyController.
func (a *App) Proxy() vlapi.ProxyState {
	a.proxy.mu.Lock()
	defer a.proxy.mu.Unlock()
	return a.proxyStateLocked()
}

func (a *App) proxyStateLocked() vlapi.ProxyState {
	a.cfgMu.RLock()
	c := a.appCfg.Proxy
	a.cfgMu.RUnlock()
	st := vlapi.ProxyState{
		Enabled:   c.Enabled,
		Host:      c.Host,
		Port:      c.Port,
		Available: !vlconfig.RunningInContainer(),
		Status:    appproxy.GetStatus(),
	}
	if c.Auth {
		if err := a.readLoginLocked(); err != nil {
			st.LoginError = err.Error()
		} else {
			st.Username = a.proxy.user
			st.HasPassword = a.proxy.pass != ""
		}
	}
	return st
}

// readLoginLocked reads the saved login into a.proxy, once.
func (a *App) readLoginLocked() error {
	if a.proxy.loaded {
		return nil
	}
	user, pass, err := appproxy.LoadCredentials(a.proxyAccount())
	if err != nil {
		return err
	}
	a.proxy.user, a.proxy.pass, a.proxy.loaded = user, pass, true
	return nil
}

// settingsFromLocked builds the settings a request describes, with the saved
// password where it leaves it out.
func (a *App) settingsFromLocked(req vlapi.ProxySetRequest, c vlconfig.ProxyConfig) (appproxy.Settings, error) {
	s := appproxy.Settings{
		Enabled:  req.Enabled,
		Host:     req.Host,
		Port:     req.Port,
		Username: strings.TrimSpace(req.Username),
	}
	switch {
	case req.Password != nil:
		s.Password = *req.Password
	case s.Username != "" && c.Auth:
		if err := a.readLoginLocked(); err != nil {
			return s, &appproxy.FieldError{Field: "password", Message: "The saved password can't be read (" + err.Error() + "). Enter it again."}
		}
		s.Password = a.proxy.pass
	}
	n, err := s.Normalize()
	if err != nil {
		return n, err
	}
	if n.Host != "" && appproxy.IsLoopback(n.Host) && c.RelayPort > 0 && n.Port == c.RelayPort {
		return n, &appproxy.FieldError{Field: "port", Message: "That's the port Recorder's own relay listens on; enter your proxy's port."}
	}
	return n, nil
}

// SetProxy answers proxy.set: it saves the setting and applies it at once.
// Implements vlapi.ProxyController.
func (a *App) SetProxy(req vlapi.ProxySetRequest) (vlapi.ProxyState, error) {
	if vlconfig.RunningInContainer() {
		return vlapi.ProxyState{}, &appproxy.FieldError{Message: "In a container, set HTTPS_PROXY=socks5://user:password@host:port in the container's environment instead."}
	}
	a.proxy.mu.Lock()
	defer a.proxy.mu.Unlock()
	a.cfgMu.RLock()
	c := a.appCfg.Proxy
	a.cfgMu.RUnlock()

	s, err := a.settingsFromLocked(req, c)
	if err != nil {
		return vlapi.ProxyState{}, err
	}

	// The login is saved first, so config.toml never claims one the
	// credential store doesn't hold.
	account := a.proxyAccount()
	if s.Username != "" {
		if !a.proxy.loaded || a.proxy.user != s.Username || a.proxy.pass != s.Password || !c.Auth {
			if err := appproxy.SaveCredentials(account, s.Username, s.Password); err != nil {
				return vlapi.ProxyState{}, &appproxy.FieldError{Field: "password", Message: err.Error()}
			}
			a.proxy.user, a.proxy.pass, a.proxy.loaded = s.Username, s.Password, true
		}
	} else if c.Auth || a.proxy.loaded {
		if err := appproxy.DeleteCredentials(account); err != nil {
			return vlapi.ProxyState{}, err
		}
		a.proxy.user, a.proxy.pass, a.proxy.loaded = "", "", false
	}

	next := c
	next.Enabled, next.Host, next.Port, next.Auth = s.Enabled, s.Host, s.Port, s.Username != ""
	if err := a.writeProxyConfig(next); err != nil {
		return vlapi.ProxyState{}, err
	}
	appproxy.Apply(s, nil)
	a.log.Info("Proxy setting changed", "proxy", s.String())
	return a.proxyStateLocked(), nil
}

// TestProxy answers proxy.test: it tests the saved setting, or the form's when
// req is set. Implements vlapi.ProxyController.
func (a *App) TestProxy(ctx context.Context, req *vlapi.ProxySetRequest) (appproxy.Result, error) {
	a.proxy.mu.Lock()
	a.cfgMu.RLock()
	c := a.appCfg.Proxy
	a.cfgMu.RUnlock()
	var s appproxy.Settings
	var err error
	if req != nil {
		r := *req
		r.Enabled = true // a test needs a server, on or off
		s, err = a.settingsFromLocked(r, c)
	} else {
		saved := savedProxy(c)
		saved.Enabled = true
		s, err = appproxy.Load(saved, a.proxyAccount())
		if err != nil {
			a.proxy.mu.Unlock()
			return appproxy.Result{Step: appproxy.StepCredentials, Error: err.Error()}, nil
		}
	}
	a.proxy.mu.Unlock()
	if err != nil {
		return appproxy.Result{}, err
	}
	res := appproxy.Check(ctx, s, proxyCheckTarget())
	if req == nil && !res.OK {
		appproxy.Suspect()
	}
	return res, nil
}

// ForgetProxyLogin answers proxy.forget: it deletes the saved username and
// password. Implements vlapi.ProxyController.
func (a *App) ForgetProxyLogin() (vlapi.ProxyState, error) {
	a.proxy.mu.Lock()
	defer a.proxy.mu.Unlock()
	if err := appproxy.DeleteCredentials(a.proxyAccount()); err != nil {
		return vlapi.ProxyState{}, err
	}
	a.proxy.user, a.proxy.pass, a.proxy.loaded = "", "", false
	a.cfgMu.RLock()
	c := a.appCfg.Proxy
	a.cfgMu.RUnlock()
	if c.Auth {
		c.Auth = false
		if err := a.writeProxyConfig(c); err != nil {
			return vlapi.ProxyState{}, err
		}
	}
	s, err := appproxy.Load(savedProxy(c), a.proxyAccount())
	appproxy.Apply(s, err)
	a.log.Info("Proxy login forgotten")
	return a.proxyStateLocked(), nil
}

// saveRelayPort keeps the relay's port, so a restarted daemon listens where
// the app last found it.
func (a *App) saveRelayPort(port int) error {
	a.cfgMu.RLock()
	c := a.appCfg.Proxy
	a.cfgMu.RUnlock()
	c.RelayPort = port
	return a.writeProxyConfig(c)
}

// writeProxyConfig saves the [proxy] section, keeping the file's other keys.
func (a *App) writeProxyConfig(c vlconfig.ProxyConfig) error {
	path := a.appCfg.Daemon.ConfigFilePath
	a.cfgFileMu.Lock()
	err := writeProxySection(path, c)
	a.cfgFileMu.Unlock()
	if err != nil {
		return fmt.Errorf("failed to save the proxy setting: %w", err)
	}
	a.cfgMu.Lock()
	a.appCfg.Proxy = c
	a.cfgMu.Unlock()
	appproxy.SettingSaved()
	return nil
}

func writeProxySection(path string, c vlconfig.ProxyConfig) error {
	if path == "" {
		return fmt.Errorf("config file path is empty")
	}
	if err := vlconfig.EnsureConfigFileExists(path); err != nil {
		return fmt.Errorf("failed to ensure config file exists: %w", err)
	}
	k := koanf.New(".")
	if err := k.Load(file.Provider(path), toml.Parser()); err != nil {
		return fmt.Errorf("failed to load config file: %w", err)
	}
	k.Set("proxy.enabled", c.Enabled)
	k.Set("proxy.host", c.Host)
	k.Set("proxy.port", c.Port)
	k.Set("proxy.auth", c.Auth)
	if c.RelayPort > 0 {
		k.Set("proxy.relay_port", c.RelayPort)
	}
	b, err := toml.Parser().Marshal(k.Raw())
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return fmt.Errorf("failed to write config file %s: %w", path, err)
	}
	return nil
}
