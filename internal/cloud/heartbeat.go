package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/vodlabs-io/recorder/internal/version"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
)

const (
	heartbeatEndpoint = "/api/v1/heartbeat"
	heartbeatInterval = 6 * time.Hour
	// A failed heartbeat is retried from heartbeatRetryMin, doubling up to
	// heartbeatRetryMax, so the daemon isn't left without upstream version info
	// until the next interval.
	heartbeatRetryMin = 30 * time.Second
	heartbeatRetryMax = 30 * time.Minute
	// heartbeatClockRetry caps the wait while the service refuses this
	// machine's clock. Setting the clock is the user's fix, and the next
	// accepted heartbeat is what clears the app's warning, so it should come
	// within a minute of the fix rather than after the full backoff.
	heartbeatClockRetry = time.Minute
	// clockSkewLimit is how far this machine's clock may stray from the
	// service's before a signed request is refused for its timestamp.
	clockSkewLimit = 30 * time.Second
)

// apiUnreachableError is a request that never got an answer from the service:
// a DNS failure, a reset, a timeout, or a certificate this machine doesn't
// trust (often a proxy or antivirus intercepting TLS).
type apiUnreachableError struct{ err error }

func (e *apiUnreachableError) Error() string { return e.err.Error() }
func (e *apiUnreachableError) Unwrap() error { return e.err }

// clockSkewError is a refused request whose reply was dated far from this
// machine's clock, so the clock, not the service, needs fixing.
type clockSkewError struct {
	skew   time.Duration
	status string
}

func (e *clockSkewError) Error() string {
	return fmt.Sprintf("%s: this computer's clock is %s off; set it to the correct time",
		e.status, e.skew.Round(time.Second))
}

// clockSkew is how far now is from the reply's Date header, or 0 when it has
// none.
func clockSkew(resp *http.Response, now time.Time) time.Duration {
	date, err := http.ParseTime(resp.Header.Get("Date"))
	if err != nil {
		return 0
	}
	return now.Sub(date).Abs()
}

// heartbeatFailureLevel is the level a failed heartbeat logs at. A failure of
// this machine's own network or clock is the user's to fix, so it is only a
// warning and stays out of error reports.
func heartbeatFailureLevel(err error) slog.Level {
	var unreachable *apiUnreachableError
	var skewed *clockSkewError
	if errors.As(err, &unreachable) || errors.As(err, &skewed) {
		return slog.LevelWarn
	}
	return slog.LevelError
}

// heartbeatRetryAfter is how long to wait before retrying a heartbeat that
// failed with err, retry being the backoff reached so far.
func heartbeatRetryAfter(err error, retry time.Duration) time.Duration {
	var skewed *clockSkewError
	if errors.As(err, &skewed) {
		return min(retry, heartbeatClockRetry)
	}
	return retry
}

// heartbeatResponse is the heartbeat endpoint payload: version info, the current
// supported-platform list, and the limits, which a recorder that tracks no one
// learns from nothing else.
type heartbeatResponse struct {
	version.Upstream
	SupportedPlatforms []vlconfig.Platform `json:"supported_platforms"`
	Limits             *Limits             `json:"limits,omitempty"`
}

// handleHeartbeat sends a heartbeat now and every heartbeatInterval after,
// retrying failures with backoff.
func (c *Client) handleHeartbeat(ctx context.Context) {
	log := c.logger.With("func", "handleHeartbeat")
	log.Info("Started heartbeat")
	defer log.Info("Stopped Heartbeat")

	retry := heartbeatRetryMin
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-timer.C:
			next := heartbeatInterval
			if c.isBlocked() {
				// The block's own probe stands in for the heartbeat.
				timer.Reset(next)
				continue
			}
			if err := c.sendHeartbeat(ctx); err != nil {
				next = heartbeatRetryAfter(err, retry)
				log.Log(ctx, heartbeatFailureLevel(err), "Failed to send heartbeat",
					"error", err, "retry_in", next)
				retry = min(retry*2, heartbeatRetryMax)
			} else {
				retry = heartbeatRetryMin
			}
			timer.Reset(next)
		case <-ctx.Done():
			return
		}
	}
}

func (c *Client) sendHeartbeat(ctx context.Context) error {
	if err := c.checkBlocked(); err != nil {
		return err
	}
	return c.heartbeat(ctx)
}

// heartbeat is sendHeartbeat without the blocked gate, so it can probe a block.
func (c *Client) heartbeat(ctx context.Context) error {
	log := c.logger.With("func", "sendHeartbeat")

	timestamp := time.Now().Unix()
	reqURL := apiBaseURL + heartbeatEndpoint

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("X-Timestamp", fmt.Sprintf("%d", timestamp))
	c.setClientHeaders(req)
	req.Header.Set("X-Client-ID", c.clientID)

	if err := c.signRequest(req, nil); err != nil {
		return fmt.Errorf("failed to sign request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("heartbeat request failed: %w", &apiUnreachableError{err})
	}
	defer resp.Body.Close()
	c.noteResponse(ctx, resp)

	if skew := refusedForClock(resp, time.Now()); skew > 0 {
		return fmt.Errorf("heartbeat failed: %w", &clockSkewError{skew: skew, status: resp.Status})
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("heartbeat failed: %s - %s", resp.Status, string(body))
	}

	var result heartbeatResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}
	c.applyPlatforms(result.SupportedPlatforms)
	c.publishLimits(ctx, result.Limits)
	c.lastUpstream.Store(&result.Upstream)
	if c.onVersionChecked != nil {
		c.onVersionChecked(ctx, result.Upstream)
	}
	log.Info("Heartbeat sent")

	return nil
}

// applyPlatforms updates the supported-platform list from a heartbeat response.
// It ignores an empty/unchanged list and persists the new list to the cache.
//
// Only a change to WHICH platforms are supported resubscribes. The rest of a
// platform's metadata (label, rate limits) is read where it is used.
func (c *Client) applyPlatforms(p []vlconfig.Platform) {
	before := vlconfig.PlatformNames()
	if len(p) == 0 || !vlconfig.SetPlatforms(p) {
		return
	}
	if err := vlconfig.SavePlatformsCache(p); err != nil {
		c.logger.Warn("Failed to save platforms cache", "error", err)
	}
	after := vlconfig.PlatformNames()
	c.logger.Info("Supported platforms updated", "platforms", after)
	if !slices.Equal(before, after) {
		c.triggerResubscribe()
	}
}
