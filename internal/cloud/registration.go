package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// RegistrationKey is the KV key holding whether this daemon has an identity yet.
// It rides the clients' existing "daemon.>" KV watch, so every UI receives it
// without a new subscription.
const RegistrationKey = "daemon.registration"

// Retry pacing for a failed registration. The first attempts are quick because
// the usual cause is a host that is not on the network yet and comes back
// within seconds; the ceiling keeps a daemon left running beside a genuinely
// unreachable API from polling it forever.
const (
	registerRetryMin = 5 * time.Second
	registerRetryMax = 5 * time.Minute
)

// registrationState is the published document.
type registrationState struct {
	// Registered is false while this daemon runs without an identity: it has
	// never obtained one, or can't read the one it has. Once true it stays true
	// for as long as the daemon runs.
	Registered bool `json:"registered"`
	// Locked is set, with Registered false, when an identity is stored but
	// can't be read, as from a keychain that isn't unlocked yet.
	Locked bool `json:"locked,omitempty"`
	// Error is the last failure, for a UI to show rather than leaving the user
	// to read container logs.
	Error string `json:"error,omitempty"`
	// Attempts counts failures so far, so a UI can distinguish "just started"
	// from "has been failing for a while".
	Attempts  int       `json:"attempts,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// nextRegisterDelay backs off geometrically up to the ceiling.
func nextRegisterDelay(d time.Duration) time.Duration {
	if d *= 2; d > registerRetryMax {
		return registerRetryMax
	}
	return d
}

// publishRegistration writes the current registration state to the local KV.
// Best effort: this exists to explain a failure, and must never become one.
func (c *Client) publishRegistration(ctx context.Context, st registrationState) {
	if c.kv == nil {
		return
	}
	st.UpdatedAt = time.Now().UTC()
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	if _, err := c.kv.Put(ctx, RegistrationKey, b); err != nil {
		c.logger.Debug("Failed to publish registration state", "error", err)
	}
}

// reportNoIdentity logs and publishes why this daemon has no identity to work
// with.
func (c *Client) reportNoIdentity(ctx context.Context, err error, attempts int) {
	locked := errors.Is(err, errIdentityLocked)
	if locked {
		c.logger.Warn("Can't read this recorder's identity; cloud work waits until it can be read",
			"attempts", attempts, "error", err)
	} else if attempts == 1 {
		c.logger.Error("Registration failed; the daemon will keep retrying", "error", err)
	} else {
		c.logger.Warn("Registration retry failed", "attempts", attempts, "error", err)
	}
	c.publishRegistration(ctx, registrationState{
		Locked: locked, Error: err.Error(), Attempts: attempts,
	})
}

// retryRegistration re-attempts, after Init failed with last, to load this
// daemon's identity or register one, until that succeeds or ctx ends. It then
// runs the cloud startup that Init had to skip. It reports whether the daemon
// ended up registered. The daemon stays up meanwhile so its UIs can show why it
// is not registered.
func (c *Client) retryRegistration(ctx context.Context, last error) bool {
	log := c.logger.With("func", "retryRegistration")
	delay := registerRetryMin
	for attempts := 2; ; attempts++ {
		wait := delay
		if errors.Is(last, errIdentityLocked) {
			wait = identityLockedRetry
		} else {
			delay = nextRegisterDelay(delay)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(jitter(wait)):
		}
		if c.isBlocked() {
			// The block's probe asks instead; register once it lifts.
			if !c.waitUnblocked(ctx) {
				return false
			}
			delay = registerRetryMin
		}

		if last = c.obtainIdentity(ctx); last != nil {
			c.reportNoIdentity(ctx, last, attempts)
			continue
		}

		log.Info("Obtained an identity after retrying", "attempts", attempts)
		c.publishRegistration(ctx, registrationState{Registered: true})
		c.startCloudWork(ctx)
		return true
	}
}
