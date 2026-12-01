package daemon

import (
	"context"
	"path/filepath"

	"github.com/vodlabs-io/recorder/internal/account"
	"github.com/vodlabs-io/recorder/internal/sharing"
)

// startSharing links this Recorder to a VodLabs account and runs Sharing.
// Both live only here, in the Recorder: the Fleet has neither.
//
// Sharing is off until the user switches it on, and sends nothing while the
// Recorder is not linked. Nothing outside this machine can switch it on: the
// share.* endpoints are local-only (see vlapi).
func (a *App) startSharing(ctx context.Context) {
	link := account.New(a.cloudClient, a.natsKV, filepath.Join(configDir(), "account.json"), a.log.With("service", "account"))
	link.Init(ctx)
	a.apiSvc.SetAccountController(link)

	svc, err := sharing.New(a.cloudClient, link, a.vodIndex, sharing.Options{
		Dir:      configDir(),
		HasLogin: a.cookieStore.Has,
		Logger:   a.log.With("service", "sharing"),
	})
	if err != nil {
		// Not fatal: recording goes on, and the apps say Sharing is unavailable.
		a.log.Warn("Sharing is unavailable", "error", err)
		return
	}
	link.OnChange(func(account.State) { svc.Poke() })
	a.shareSvc.Store(svc)
	a.apiSvc.SetSharingController(svc)
	go svc.Run(ctx)
}

// pokeSharing asks Sharing to look at the archive again soon, after the
// index changed.
func (a *App) pokeSharing() {
	if svc := a.shareSvc.Load(); svc != nil {
		svc.Poke()
	}
}
