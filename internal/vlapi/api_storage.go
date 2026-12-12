package vlapi

import (
	"context"
	"time"

	"github.com/nats-io/nats.go/micro"
	"github.com/vodlabs-io/recorder/internal/diskspace"
)

// storageRecheckTimeout bounds one storage.recheck request. A sample probes the
// Storage roots one after another, each with its own timeout, and a request made
// mid-sample waits for the next one, so a couple of hung network drives use up
// most of it.
const storageRecheckTimeout = 30 * time.Second

// StorageRecheck is the storage.recheck response: what the sample taken for the
// request found.
type StorageRecheck struct {
	Roots []diskspace.Root `json:"roots"`
}

// SetStorageRechecker installs the function that samples the Storage roots on
// request and acts on what it finds. Called once during daemon startup.
func (s *Service) SetStorageRechecker(fn func(context.Context) ([]diskspace.Root, error)) {
	s.recheckStorage = fn
}

// handleStorageRecheck samples the Storage roots now, retries the moves into
// every folder that is reachable, and rescans the VOD Archive. The fresh disk
// status also reaches every client over the KV watch.
func (s *Service) handleStorageRecheck(req micro.Request) {
	if s.recheckStorage == nil {
		respond(req, fail(errUnavailable, "storage re-check unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storageRecheckTimeout)
	defer cancel()
	roots, err := s.recheckStorage(ctx)
	if err != nil {
		respond(req, fail(errUnavailable, "storage re-check did not finish: "+err.Error()))
		return
	}
	if roots == nil {
		roots = []diskspace.Root{}
	}
	respond(req, OK(StorageRecheck{Roots: roots}))
}
