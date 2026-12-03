package cloud

import (
	"errors"
	"sync"

	"github.com/nats-io/nats.go"
)

// Served subjects: a feature outside this package receiving requests the
// service sends over the cloud connection, rather than asking for them. While
// one is served the connection stays open even with no cloud streamers, and
// every connection the client opens (a resubscribe, a reconnect) carries the
// subscription and says so through the feature's ready callback.

// ErrNotConnected is returned by Publish while there is no cloud connection.
var ErrNotConnected = errors.New("not connected to the service")

// Inbound is one message the service sent on a served subject.
type Inbound struct {
	// Reply is where an answer goes, "" when none is expected.
	Reply string
	Data  []byte
}

type served struct {
	subject string
	handle  func(Inbound)
	ready   func(conn uint64)

	// The subscription and the connection it is on; guarded by servedSet.mu.
	sub  *nats.Subscription
	conn *nats.Conn
}

type servedSet struct {
	mu   sync.Mutex
	list []*served
}

// Serve hands every message the service sends on subject to handle, from now
// until stop is called, and keeps the cloud connection open meanwhile. ready
// runs once the subscription is in place on a connection, with the
// connection's ID on the service's side, and again after every reconnect, so
// the feature can tell the service it is there. handle runs on the
// connection's dispatch goroutine: anything slow belongs on another.
func (c *Client) Serve(subject string, handle func(Inbound), ready func(conn uint64)) (stop func()) {
	s := &served{subject: subject, handle: handle, ready: ready}
	c.served.mu.Lock()
	c.served.list = append(c.served.list, s)
	c.served.mu.Unlock()

	c.mu.RLock()
	nc := c.nc
	c.mu.RUnlock()
	if nc != nil && nc.IsConnected() {
		c.attachServed(nc)
	} else {
		// Nothing may be holding a connection open yet: a subscription cycle
		// opens one now that something needs it.
		c.triggerResubscribe()
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			c.served.mu.Lock()
			for i, x := range c.served.list {
				if x == s {
					c.served.list = append(c.served.list[:i], c.served.list[i+1:]...)
					break
				}
			}
			sub := s.sub
			s.sub, s.conn = nil, nil
			holding := len(c.served.list) > 0
			c.served.mu.Unlock()
			if sub != nil {
				_ = sub.Unsubscribe()
			}
			if !holding {
				// The connection may have been open only for this.
				c.triggerResubscribe()
			}
		})
	}
}

// holding says whether a served subject needs the cloud connection.
func (c *Client) holding() bool {
	c.served.mu.Lock()
	defer c.served.mu.Unlock()
	return len(c.served.list) > 0
}

// attachServed subscribes every served subject not yet on nc, then runs the
// ready callbacks. Called once a new connection is up.
func (c *Client) attachServed(nc *nats.Conn) {
	log := c.logger.With("func", "attachServed")
	c.served.mu.Lock()
	var fresh []*served
	for _, s := range c.served.list {
		if s.conn == nc {
			continue // already on this connection
		}
		handle := s.handle
		sub, err := nc.Subscribe(s.subject, func(m *nats.Msg) {
			handle(Inbound{Reply: m.Reply, Data: m.Data})
		})
		if err != nil {
			log.Warn("Failed to subscribe a served subject", "subject", s.subject, "error", err)
			continue
		}
		s.sub, s.conn = sub, nc
		fresh = append(fresh, s)
	}
	c.served.mu.Unlock()
	if len(fresh) == 0 {
		return
	}
	// The subscriptions must reach the server before the service hears that
	// they're there.
	if err := nc.Flush(); err != nil {
		log.Warn("Failed to flush served subscriptions", "error", err)
		return
	}
	conn, err := nc.GetClientID()
	if err != nil {
		return
	}
	for _, s := range fresh {
		s.ready(conn)
	}
}

// announceServed runs every ready callback again after nc reconnected: the
// subscriptions carry over, the connection ID doesn't.
func (c *Client) announceServed(nc *nats.Conn) {
	c.served.mu.Lock()
	var all []*served
	for _, s := range c.served.list {
		if s.conn == nc {
			all = append(all, s)
		}
	}
	c.served.mu.Unlock()
	if len(all) == 0 {
		return
	}
	conn, err := nc.GetClientID()
	if err != nil {
		return
	}
	for _, s := range all {
		s.ready(conn)
	}
}

// Publish sends data on subject over the cloud connection: an answer to a
// served message, or a word to the service about one.
func (c *Client) Publish(subject string, data []byte) error {
	c.mu.RLock()
	nc := c.nc
	c.mu.RUnlock()
	if nc == nil || !nc.IsConnected() {
		return ErrNotConnected
	}
	return nc.Publish(subject, data)
}
