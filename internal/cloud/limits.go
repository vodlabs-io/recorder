package cloud

import (
	"context"
	"time"
)

// Limits is how many streamers the service lets this recorder track, as of its
// last Subscribe or heartbeat. The app shows it where many can be added at once.
type Limits struct {
	// Streamers is the most a recorder may track.
	Streamers int `json:"streamers"`
	// Available is the most this one may track now, those it tracks already
	// included: less than Streamers while other recorders on its network leave
	// it less.
	Available int `json:"available"`
	// NetworkUsed is how many places those hold.
	NetworkUsed int `json:"network_used"`
	// NewToday is how many streamers no one tracks yet may still be added before
	// midnight UTC. Absent when that is not limited.
	NewToday *int `json:"new_today,omitempty"`
}

func (l *Limits) equal(o *Limits) bool {
	if l == nil || o == nil {
		return l == o
	}
	a, b := *l, *o
	a.NewToday, b.NewToday = nil, nil
	return a == b && (l.NewToday == nil) == (o.NewToday == nil) &&
		(l.NewToday == nil || *l.NewToday == *o.NewToday)
}

// publishLimits records the limits an answer of the service carried. One without
// any (nil) leaves the last ones standing.
func (c *Client) publishLimits(ctx context.Context, l *Limits) {
	if l == nil {
		return
	}
	c.serviceStateMu.Lock()
	defer c.serviceStateMu.Unlock()

	now := time.Now().UTC()
	st := serviceState{Reachable: true, Since: now}
	if prev := c.serviceState.Load(); prev != nil {
		if prev.Limits.equal(l) {
			return
		}
		st = *prev
	}
	st.Limits = l
	st.UpdatedAt = now
	c.storeServiceState(ctx, st)
}
