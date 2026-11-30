package cloud

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// refusedForClock is how far this machine's clock is from the service's when
// resp refuses a signed call and the gap explains it, or 0 otherwise.
//
// The service turns away a request whose X-Timestamp is out of its window
// with a plain 401, so the reply's own Date header is the only way to tell a
// wrong clock from any other refusal.
func refusedForClock(resp *http.Response, now time.Time) time.Duration {
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		return 0
	}
	if skew := clockSkew(resp, now); skew > clockSkewLimit {
		return skew
	}
	return 0
}

// noteClock watches a signed call's reply for the service refusing it because
// this machine's clock is wrong, and publishes that for the app to show.
// Every signed call fails while the clock is off, the heartbeat, every add and
// every check alike, and without this the only trace is a warning in the log.
// The next call the service accepts clears it.
func (c *Client) noteClock(ctx context.Context, resp *http.Response) {
	if resp == nil {
		return
	}
	if skew := refusedForClock(resp, time.Now()); skew > 0 {
		c.publishClockSkew(ctx, skew)
		return
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		c.publishClockSkew(ctx, 0)
	}
}

// clockRejection refuses an add the service turned away for this machine's
// clock. It is not a verdict on the streamer.
func clockRejection(skew time.Duration) *rejectionError {
	return &rejectionError{
		Code: codeUnavailable,
		Message: fmt.Sprintf("This computer's clock is %s off, so the VodLabs service "+
			"refused to check that streamer. Set the clock to the correct time "+
			"and try again. Nothing was added.", describeSkew(skew)),
	}
}

// describeSkew says how far off a clock is the way a person would: seconds
// under a minute, then to the minute, then to the hour once it is a day or
// more.
func describeSkew(d time.Duration) string {
	d = d.Abs()
	if d < time.Minute {
		return plural(int(d.Round(time.Second)/time.Second), "second")
	}
	d = d.Round(time.Minute)
	if d >= 24*time.Hour {
		d = d.Round(time.Hour)
		days, hours := int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour)
		return joinUnits(plural(days, "day"), hours, "hour")
	}
	hours, minutes := int(d/time.Hour), int(d%time.Hour/time.Minute)
	if hours == 0 {
		return plural(minutes, "minute")
	}
	return joinUnits(plural(hours, "hour"), minutes, "minute")
}

// joinUnits appends n of unit to lead, or leaves lead alone when n is 0.
func joinUnits(lead string, n int, unit string) string {
	if n == 0 {
		return lead
	}
	return lead + " " + plural(n, unit)
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
