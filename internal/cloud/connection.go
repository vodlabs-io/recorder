package cloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/vodlabs-io/recorder/internal/appproxy"
	"github.com/vodlabs-io/recorder/internal/proxydial"
)

// natsProxyDialTimeout bounds a NATS dial through a proxy, CONNECT included.
const natsProxyDialTimeout = 10 * time.Second

// connect connects to NATS using the current user JWT
func (c *Client) connect() error {
	log := c.logger.With("func", "connect")
	headers := make(http.Header)
	headers.Set("X-Client-ID", c.clientID)
	headers.Set("X-Subscription-ID", c.subscriptionID)

	// A revoked-authentication error means this connection's JWT is dead, so
	// retrying it every ReconnectWait would never recover. Resubscribe once per
	// connection instead, which mints a fresh one.
	var revokedOnce sync.Once
	onRevoked := func() {
		revokedOnce.Do(func() {
			log.Warn("Authentication was revoked; resubscribing for a fresh token")
			c.triggerResubscribe()
		})
	}

	opts := []nats.Option{
		nats.Name(c.clientID),
		nats.UserJWTAndSeed(c.userJWT, c.nkeySeed),
		nats.WebSocketConnectionHeaders(headers),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(5 * time.Second),
		nats.DisconnectErrHandler(func(nc *nats.Conn, err error) {
			c.onDisconnect(nc, err)
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			log.Info("NATS reconnected")
			c.publishServiceState(context.Background(), true, "")
			c.resumeLanes()      // the path is back; stop holding off
			c.announceServed(nc) // a new connection ID to tell the service
		}),
		nats.ReconnectErrHandler(func(_ *nats.Conn, err error) {
			if isUpgradeRefused(err) {
				c.probeAfterRefusedUpgrade(c.lifetime(context.Background()))
			}
		}),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			log.Log(context.Background(), natsErrorLevel(err), "NATS error", "error", err)
			if errors.Is(err, nats.ErrAuthRevoked) {
				onRevoked()
			}
		}),
	}

	// Each dial, reconnects included, goes through the proxy in use then,
	// which resolves the host itself.
	pd := &proxydial.Dynamic{Target: natsEndpoint, Timeout: natsProxyDialTimeout}
	opts = append(opts, nats.SetCustomDialer(pd), nats.SkipHostLookup())
	if p, err := pd.Proxy(); err != nil {
		log.Warn("NATS can't connect until the proxy can be used", "error", err)
	} else if p != nil {
		log.Info("Connecting to NATS through a proxy", "proxy", appproxy.Describe(p))
	}

	nc, err := nats.Connect(natsEndpoint, opts...)
	if err != nil {
		return fmt.Errorf("NATS connection failed: %w", err)
	}

	// Written under the lock: readers take the current connection concurrently
	// with reconnect cycles.
	c.mu.Lock()
	c.nc = nc
	c.mu.Unlock()
	c.publishServiceState(context.Background(), true, "")
	log.Info("Connected to NATS",
		"endpoint", natsEndpoint,
		"account", c.accountID,
		"subscription_id", c.subscriptionID)

	return nil
}

// onDisconnect reports a lost connection as an outage. A connection this
// daemon closed itself (nothing left to subscribe to) is not one.
func (c *Client) onDisconnect(nc *nats.Conn, err error) {
	if err == nil && nc.IsClosed() {
		return
	}
	cause := ""
	if err != nil {
		// nats.go reconnects on its own, and the outage is published below.
		c.logger.With("func", "connect").Warn("NATS disconnected", "error", err)
		cause = err.Error()
	}
	// Nothing is checked while this is down, so say so: an outage is
	// otherwise indistinguishable from every streamer being offline.
	c.publishServiceState(context.Background(), false, cause)
}

// natsErrorLevel is Warn for a dropped socket, which nats.go recovers from by
// reconnecting, and Error for anything else.
func natsErrorLevel(err error) slog.Level {
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, io.EOF) {
		return slog.LevelWarn
	}
	return slog.LevelError
}

// closeConnection closes the NATS connection
func (c *Client) closeConnection() {
	log := c.logger.With("func", "closeConnection")

	// Read under the lock: a block can close the connection from any call.
	c.mu.RLock()
	nc := c.nc
	c.mu.RUnlock()
	if nc != nil && !nc.IsClosed() {
		nc.Close()
		log.Info("NATS connection closed")
	}
}

// isUpgradeRefused reports whether a NATS connect failed because the server
// answered the WebSocket upgrade with something other than 101, which is how
// nats.go reports any HTTP refusal.
func isUpgradeRefused(err error) bool {
	return err != nil && err.Error() == "invalid websocket connection"
}
