package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/vodlabs-io/recorder/internal/platformlogin"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

// platformLimiter paces one platform's requests, so a burst against one
// platform never spends another's allowance; a daemon-wide ceiling still bounds
// the total. Status checks and mid-recording re-signs draw on separate budgets,
// so a re-sign never waits behind status checks until its grant has expired.
type platformLimiter struct {
	platform string
	local    bool                      // a local platform's checks run on this machine, so its lanes never wait for the cloud
	highPri  chan streamer.StreamerRef // status: something is waiting on this one
	authPri  chan streamer.StreamerRef // status: authenticated re-check of a restricted streamer
	lowPri   chan streamer.StreamerRef // status: backlog
	stream   chan streamer.StreamerRef // re-signs for live recordings

	mu      sync.Mutex   // Guards the buckets, which are replaced when a pace is retuned
	status  *tokenBucket // status checks
	streams *tokenBucket // re-signs

	// What the lanes have learned about the path to the cloud, and how long
	// they are holding off while it is broken. Guarded apart from the buckets:
	// a lane holding off must not stand in the way of a retune.
	pauseMu  sync.Mutex
	fails    int                               // consecutive failed fetches, counted across both lanes
	failing  map[streamer.StreamerKey]struct{} // the streamers behind those failures
	cooldown time.Duration                     // the current hold, doubled each time it is extended
	until    time.Time                         // lanes hold until this
	resumed  chan struct{}                     // closed to release a hold early
}

// A platform's lanes hold off once a first attempt and all its retries have
// failed: by then the path to the cloud is broken, and since this daemon serves
// the scrapes behind its own checks, retrying would only add load to an outage.
var laneFailureThreshold = statusFetchRetries + 1

// laneHoldStreamers is how many different streamers must be among those
// failures before the platform holds off. One streamer the cloud keeps refusing
// (a stream whose re-sign errors, an account it cannot read) says nothing about
// the path to the cloud: it exhausts its own retries alone, and the platform's
// other checks carry on. Holding the platform on its say-so stopped every other
// check behind it, so live streamers went unseen and ended ones stayed
// "recording" until the hold lifted.
const laneHoldStreamers = 2

// The hold doubles while the failures continue, so a blip costs one short wait
// and an outage settles at one probe every few minutes. The cap is only what an
// outage costs when nothing announces its end: a reconnect releases the hold.
const (
	laneHoldBase = 30 * time.Second
	laneHoldMax  = 5 * time.Minute
)

// noteFailure records a failed fetch for key, reporting the hold it started or
// extended and whether the platform is holding off at all. A caller that is
// must not retry — the retries are the storm.
func (l *platformLimiter) noteFailure(now time.Time, key streamer.StreamerKey) (started time.Duration, holding bool) {
	l.pauseMu.Lock()
	defer l.pauseMu.Unlock()

	l.fails++
	if l.failing == nil {
		l.failing = make(map[streamer.StreamerKey]struct{})
	}
	l.failing[key] = struct{}{}
	switch {
	case l.fails < laneFailureThreshold, len(l.failing) < laneHoldStreamers:
		return 0, false
	case now.Before(l.until):
		return 0, true // the other lane's probe already extended the hold
	}
	l.cooldown = min(max(2*l.cooldown, laneHoldBase), laneHoldMax)
	l.until = now.Add(l.cooldown)
	return l.cooldown, true
}

// noteSuccess ends a run of failures, reporting whether it released a hold so
// the recovery is logged once instead of by every fetch behind it.
func (l *platformLimiter) noteSuccess() (recovered bool) {
	l.pauseMu.Lock()
	defer l.pauseMu.Unlock()
	recovered = !l.until.IsZero()
	l.fails, l.failing, l.cooldown, l.until = 0, nil, 0, time.Time{}
	return recovered
}

// hold reports how long this lane waits before its next fetch, along with the
// channel that releases it early.
func (l *platformLimiter) hold(now time.Time) (time.Duration, <-chan struct{}) {
	l.pauseMu.Lock()
	defer l.pauseMu.Unlock()
	if now.Before(l.until) {
		return l.until.Sub(now), l.resumed
	}
	return 0, l.resumed
}

// resume ends a hold and wakes the lanes waiting it out. The channel is
// replaced rather than reused: it is the wake-up for one hold, and a later one
// needs its own.
func (l *platformLimiter) resume() {
	l.pauseMu.Lock()
	defer l.pauseMu.Unlock()
	if l.until.IsZero() {
		return
	}
	l.fails, l.failing, l.cooldown, l.until = 0, nil, 0, time.Time{}
	close(l.resumed)
	l.resumed = make(chan struct{})
}

// tokenBucket paces one class of request: burst tokens available at once, one
// more every interval. Retiring one closes retired as well as stopping its
// refiller, so anything already waiting on it is released rather than left
// waiting on a bucket nothing will ever put a token into again.
type tokenBucket struct {
	tokens  chan time.Time
	cfg     vlconfig.RateLimit
	retired chan struct{}
	cancel  context.CancelFunc
}

func (b *tokenBucket) retire() {
	b.cancel()
	close(b.retired)
}

// bucket returns the budget a request of this kind draws on.
func (l *platformLimiter) bucket(kind requestKind) *tokenBucket {
	l.mu.Lock()
	defer l.mu.Unlock()
	if kind == kindStream {
		return l.streams
	}
	return l.status
}

// retune replaces any bucket whose configured pace has changed, so a limit the
// cloud retunes takes effect on a running daemon rather than at the next
// restart. The lanes and everything queued in them are kept: only the budget
// they are served from is swapped.
func (l *platformLimiter) retune(ctx context.Context, log *slog.Logger, status, stream vlconfig.RateLimit) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for _, swap := range []struct {
		name string
		into **tokenBucket
		cfg  vlconfig.RateLimit
	}{
		{"status", &l.status, status},
		{"stream", &l.streams, stream},
	} {
		if (*swap.into).cfg == swap.cfg {
			continue
		}
		log.Info("Retuned platform rate limit", "platform", l.platform, "budget", swap.name,
			"burst", swap.cfg.Burst, "interval", swap.cfg.Interval)
		(*swap.into).retire()
		*swap.into = newTokenBucket(ctx, swap.cfg)
	}
}

// laneDepth is how many pending requests one of a platform's lanes holds,
// matching the daemon-wide channels that feed it.
const laneDepth = streamer.MaxSubscribed

// ceilingLimit bounds all outgoing requests after each platform's own token,
// since per-platform budgets sum to more than the cloud should see at once.
var ceilingLimit = vlconfig.RateLimit{Burst: 10, Interval: 500 * time.Millisecond}

// scrapeBudgetPerMinute is what the scrape handler admits in a minute. Each
// check the lanes send comes back as a scrape, so the budget matches the most
// the ceiling can emit; any lower would refuse the daemon's own checks.
var scrapeBudgetPerMinute = ceilingLimit.Burst + int(time.Minute/ceilingLimit.Interval)

// requestKind names which of a platform's budgets a request draws on, and how
// the request is made.
type requestKind int

const (
	kindStatus requestKind = iota // a plain status check
	kindAuthed                    // an authenticated re-check of a restricted streamer
	kindStream                    // a re-sign of a live recording's stream URLs
)

func (k requestKind) String() string {
	switch k {
	case kindAuthed:
		return "authed"
	case kindStream:
		return "stream"
	default:
		return "status"
	}
}

// rateLimitStatusRequests routes outgoing streamer requests to their platform's
// limiter. It never blocks, neither on a platform (which would stall all the
// others) nor on a live subscription (which would stop the only drain of the
// daemon-wide queues); the lane servers wait for the subscription instead.
func (c *Client) rateLimitStatusRequests(ctx context.Context) {
	log := c.logger.With("func", "rateLimitStatusRequests")
	log.Info("Started rate limiter", "ceiling", ceilingLimit)
	defer log.Info("Stopped rate limiter")

	for {
		id, kind, backlog := waitForRequest(ctx, c.StatusReqPriCh, c.authStatusReqCh, c.StreamReqCh, c.statusReqCh)
		if ctx.Err() != nil || id == (streamer.StreamerRef{}) {
			return // Context canceled
		}
		// A platform that tells a signed-out caller nothing, or hands it worse
		// streams, is never asked signed out by a daemon holding a login.
		if kind == kindStatus && c.asksSignedIn(id.Platform) {
			kind = kindAuthed
		}

		l := c.limiterFor(ctx, id.Platform)
		lane := l.highPri
		switch {
		case kind == kindAuthed:
			lane = l.authPri
		case kind == kindStream:
			if !c.resigning.begin(id) {
				log.Debug("Re-sign already under way; this request is answered with it", "id", id)
				continue
			}
			lane = l.stream
		case backlog:
			// Keep the daemon-wide split intact per platform: a batch that
			// arrived as backlog must not land in the lane a single urgent
			// check is served from, or it waits behind the whole batch.
			lane = l.lowPri
		}
		select {
		case lane <- id:
		default:
			// The lane already holds a full backlog for this one platform.
			// Dropping is what the producers do when their own queues fill
			// (see requestFreshStreams, handleFetchResult); blocking here
			// would hold up every other platform behind this one.
			log.Warn("Platform request lane is full, dropping request",
				"platform", id.Platform, "id", id, "kind", kind)
			c.resigning.settler(id, kind)()
		}
	}
}

// asksSignedIn reports whether a status check of this platform should carry the
// stored login from the start: it is login-gated, or a login lifts its streams.
func (c *Client) asksSignedIn(platform string) bool {
	wants := vlconfig.LoginRequiredFor(platform) || vlconfig.SignedInStreamsFor(platform)
	return wants && c.cookies != nil && c.cookies.Has(platform)
}

// signsIn reports whether a fetch of this kind carries the stored login: an
// authenticated check does, and so does a re-sign wherever a status check would
// (see asksSignedIn).
func (c *Client) signsIn(platform string, kind requestKind) bool {
	return kind == kindAuthed || (kind == kindStream && c.asksSignedIn(platform))
}

// limiterFor returns the platform's limiter, starting it on first use and
// retuning it when the pace from the heartbeat has changed. A URL-only lookup
// has no platform yet and shares the empty-name limiter at the default pace.
func (c *Client) limiterFor(ctx context.Context, platform string) *platformLimiter {
	c.limiterMu.Lock()
	defer c.limiterMu.Unlock()

	status := vlconfig.StatusLimitFor(platform)
	stream := vlconfig.StreamLimitFor(platform)

	if l, ok := c.limiters[platform]; ok {
		l.retune(ctx, c.logger.With("func", "limiterFor"), status, stream)
		return l
	}
	l := &platformLimiter{
		platform: platform,
		local:    vlconfig.IsLocal(platform),
		highPri:  make(chan streamer.StreamerRef, laneDepth),
		authPri:  make(chan streamer.StreamerRef, laneDepth),
		lowPri:   make(chan streamer.StreamerRef, laneDepth),
		stream:   make(chan streamer.StreamerRef, laneDepth),
		status:   newTokenBucket(ctx, status),
		streams:  newTokenBucket(ctx, stream),
		resumed:  make(chan struct{}),
	}
	if c.limiters == nil {
		c.limiters = make(map[string]*platformLimiter)
	}
	c.limiters[platform] = l

	c.logger.Info("Started platform rate limiter", "platform", platform,
		"status_burst", status.Burst, "status_interval", status.Interval,
		"stream_burst", stream.Burst, "stream_interval", stream.Interval)

	// Both lanes wait on the subscribed flag through a sync.Cond, which cannot
	// select on a context. Waking them belongs to whatever started them: one
	// broadcast when this limiter's context ends lets them re-check and return
	// rather than sleep on a flag no resubscribe is left to set.
	go func() {
		<-ctx.Done()
		c.cond.Broadcast()
	}()

	// Two goroutines, so the two budgets are genuinely independent: a status
	// check waiting for a token must not hold up a re-sign that has one.
	go c.runStatusLane(ctx, l)
	go c.runStreamLane(ctx, l)
	return l
}

// runStatusLane serves a platform's status checks, keeping the priority order
// between them: a check someone is waiting on, then an authed re-check, then
// the backlog.
func (c *Client) runStatusLane(ctx context.Context, l *platformLimiter) {
	log := c.logger.With("func", "runStatusLane", "platform", l.platform)
	for {
		// Gate before taking rather than after: a request held back stays in
		// its lane, so an urgent check arriving during the wait is still served
		// ahead of a backlog that was queued first.
		if !l.local && !c.waitSubscribeCtx(ctx) {
			return
		}
		id, kind, _ := waitForRequest(ctx, l.highPri, l.authPri, nil, l.lowPri)
		if ctx.Err() != nil || id == (streamer.StreamerRef{}) {
			return
		}
		c.serve(ctx, log, l, id, kind)
	}
}

// runStreamLane serves a platform's mid-recording re-signs from their own
// budget.
func (c *Client) runStreamLane(ctx context.Context, l *platformLimiter) {
	log := c.logger.With("func", "runStreamLane", "platform", l.platform)
	for {
		if !l.local && !c.waitSubscribeCtx(ctx) {
			return
		}
		select {
		case id := <-l.stream:
			c.serve(ctx, log, l, id, kindStream)
		case <-ctx.Done():
			return
		}
	}
}

// serve spends a token from the platform's bucket and one from the daemon-wide
// ceiling, then makes the request. Taking them in that order means a platform
// held up by the ceiling delays only itself.
func (c *Client) serve(
	ctx context.Context,
	log *slog.Logger,
	l *platformLimiter,
	id streamer.StreamerRef,
	kind requestKind,
) {
	if kind == kindStream && !c.admitResign(ctx, log, l, id) {
		return
	}
	if !c.waitHold(ctx, l) {
		return
	}
	if !c.takeTokens(ctx, l, kind) {
		return
	}
	// Detached so the lane can move on to the next request, but tracked: a
	// fetch carries on writing view docs and dispatching after it returns, and
	// nothing could otherwise tell whether any were still doing so.
	c.fetchWg.Go(func() {
		// Settled however this ends, except by going back in the lane, and
		// before a result is dispatched: a session may ask again at once.
		settle := c.resigning.settler(id, kind)
		requeued := false
		defer func() {
			if !requeued {
				settle()
			}
		}()
		var str streamer.StreamerState
		var err error
		if l.local {
			str, err = c.checkLocal(ctx, id, kind == kindStream)
		} else {
			str, err = c.fetchSingleStatus(ctx, id, c.signsIn(id.Platform, kind), kind == kindStream)
		}
		if errors.Is(err, errBlocked) {
			return // every status is fetched again once the block lifts
		}
		if errors.Is(err, errNotSubscribed) {
			c.unanswered.forget(id)
			log.Info("Status check refused: not in this client's subscription", "id", id, "kind", kind)
			return
		}
		if err != nil {
			started, holding := l.noteFailure(time.Now(), id.StreamerKey)
			if holding {
				logHold(log, id, kind, started, err)
			}
			if kind == kindAuthed && signInScarce[id.Platform] && !errors.Is(err, ErrCheckNotRunnable) {
				// The platform may have been asked before the failure, and each
				// attempt spends the user's login: the ledger says when to ask again.
				c.noteSignedIn(id.StreamerKey, streamer.StatusUnknown)
				log.Warn("Failed to fetch status; not retrying a signed-in lookup", "id", id, "kind", kind, "error", err)
				return
			}
			if holding && !errors.Is(err, ErrCheckNotRunnable) {
				requeued = requeueHeld(log, l, id, kind)
				return
			}
			if errors.Is(err, ErrCheckNotRunnable) {
				// Park it for a desktop app to release, and set it aside for
				// the login sweep so it doesn't spend the platform's allowance.
				c.parked.park(id)
				c.unanswered.forget(id)
				c.sweep.noteUnrunnable(id.StreamerKey, time.Now())
				log.Info("Cloud cannot run this check yet; parked for a browser context",
					"id", id, "kind", kind, "reason", err)
				return
			}
			if kind == kindStream && c.resigns.failing(time.Now(), id) {
				// This room's re-signs have already failed for good: retries
				// would only ask the same question three more times.
				log.Warn("Re-sign failed again; backing off",
					"id", id, "error", err, "next_resign_after", c.resigns.failed(time.Now(), id))
				return
			}
			if kind != kindStream && c.unanswered.tracks(id) {
				// This check has already been given up on once, so it gets the
				// one attempt: retries would only ask the same question again.
				log.Warn("Status check failed again; asking again later",
					"id", id, "kind", kind, "error", err, "next_check_after", c.askAgainLater(ctx, id, kind))
				return
			}
			log.Warn("Failed to fetch status", "id", id, "kind", kind, "error", err)
			requeued = c.retryStatusFetch(ctx, log, l, id, kind, settle)
			return
		}
		if l.noteSuccess() {
			log.Info("Platform checks recovered", "id", id, "kind", kind)
		}
		if kind == kindStream {
			c.resigns.succeeded(id)
		}
		c.unanswered.forget(id)
		settle()
		c.logStreamers(streamer.List{str})
		c.handleFetchResult(ctx, str, kind)
	})
}

// waitHold keeps a lane back for as long as its platform is holding off,
// reporting false when the daemon stopped first.
func (c *Client) waitHold(ctx context.Context, l *platformLimiter) bool {
	for {
		wait, resumed := l.hold(time.Now())
		if wait == 0 {
			return true
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-resumed:
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
			return false
		}
	}
}

// logHold warns once as a hold starts or is extended, logging the failures
// behind it at debug.
func logHold(log *slog.Logger, id streamer.StreamerRef, kind requestKind, started time.Duration, err error) {
	if started == 0 {
		log.Debug("Fetch failed while holding off", "id", id, "kind", kind, "error", err)
		return
	}
	log.Warn("Holding off platform checks after repeated failures",
		"id", id, "kind", kind, "hold", started, "error", err)
}

// requeueHeld puts a request that failed while its platform is holding off
// back in its lane, where the lane waits out the hold before running it again.
// Dropping it instead would strand an already-live streamer: the cloud pushes an
// update only when a status changes. Each failure re-queues only itself, so a
// hold still admits one round of probes per expiry rather than a retry storm. It
// reports whether the request is back in its lane.
func requeueHeld(log *slog.Logger, l *platformLimiter, id streamer.StreamerRef, kind requestKind) bool {
	lane := l.highPri
	switch kind {
	case kindAuthed:
		lane = l.authPri
	case kindStream:
		lane = l.stream
	}
	select {
	case lane <- id:
		return true
	default:
		log.Warn("Platform request lane is full, dropping held request",
			"platform", l.platform, "id", id, "kind", kind)
		return false
	}
}

// resumeLanes releases every platform's hold, on a reconnect: the path to the
// cloud is back.
func (c *Client) resumeLanes() {
	c.limiterMu.Lock()
	defer c.limiterMu.Unlock()
	for _, l := range c.limiters {
		l.resume()
	}
}

// takeTokens waits for a token from the platform's budget for this kind of
// request and then from the daemon-wide ceiling, reporting false when the
// context was canceled before both were in hand.
//
// Waiting on the bucket's retirement as well lets a caller pick up the
// replacement bucket when a retune happens mid-wait.
func (c *Client) takeTokens(ctx context.Context, l *platformLimiter, kind requestKind) bool {
	for {
		b := l.bucket(kind)
		select {
		case <-b.tokens:
		case <-b.retired:
			continue // retuned mid-wait; take the replacement's budget instead
		case <-ctx.Done():
			return false
		}
		break
	}
	select {
	case <-c.ceiling.tokens:
	case <-ctx.Done():
		return false
	}
	return true
}

// waitFetches blocks until every status fetch serve has detached has finished,
// which can be after their context ends. Anything that rewrites the state they
// read (e.g. a test swapping the cloud endpoint) must wait here first.
func (c *Client) waitFetches() { c.fetchWg.Wait() }

// statusFetchRetries and statusFetchRetryBackoff bound the recovery below:
// attempt N waits N*backoff, so a fetch is given up on after roughly 30s.
var (
	statusFetchRetries      = 3
	statusFetchRetryBackoff = 5 * time.Second
)

// retryStatusFetch re-attempts a status fetch that failed in transit. The cloud
// pushes an update only when a status changes, so a dropped fetch would strand
// an already-live streamer without a recording. Retries spend tokens like first
// attempts; once the platform starts holding off, the request is re-queued to
// run after the hold, which it reports. One given up on is asked for again later
// (see unansweredChecks). settle is called before a result is dispatched (see
// resignsUnderWay).
func (c *Client) retryStatusFetch(
	ctx context.Context,
	log *slog.Logger,
	l *platformLimiter,
	id streamer.StreamerRef,
	kind requestKind,
	settle func(),
) (requeued bool) {
	var lastErr error
	for attempt := 1; attempt <= statusFetchRetries; attempt++ {
		select {
		case <-time.After(time.Duration(attempt) * statusFetchRetryBackoff):
		case <-ctx.Done():
			return false
		}
		if !c.takeTokens(ctx, l, kind) {
			return false
		}

		str, err := c.fetchSingleStatus(ctx, id, c.signsIn(id.Platform, kind), kind == kindStream)
		if errors.Is(err, errBlocked) {
			return false
		}
		if errors.Is(err, errNotSubscribed) {
			c.unanswered.forget(id)
			log.Info("Status check refused: not in this client's subscription", "id", id, "kind", kind)
			return false
		}
		if err != nil {
			if started, holding := l.noteFailure(time.Now(), id.StreamerKey); holding {
				logHold(log, id, kind, started, err)
				return requeueHeld(log, l, id, kind)
			}
			log.Debug("Status fetch retry failed",
				"id", id, "kind", kind, "attempt", attempt, "error", err)
			lastErr = err
			continue
		}
		l.noteSuccess()
		if kind == kindStream {
			c.resigns.succeeded(id)
		}
		c.unanswered.forget(id)
		log.Info("Status fetch recovered", "id", id, "kind", kind, "attempt", attempt)
		settle()
		c.logStreamers(streamer.List{str})
		c.handleFetchResult(ctx, str, kind)
		return false
	}
	// The error is what Sentry titles the event by; without it every give-up
	// reads "None", whatever went wrong. A failure of this machine's own
	// network (DNS, a reset, a timeout) is the user's to fix, so it is only a
	// warning and stays out of error reports.
	level := slog.LevelError
	var unreachable *PlatformUnreachableError
	if errors.As(lastErr, &unreachable) {
		level = slog.LevelWarn
	}
	args := []any{"id", id, "kind", kind, "attempts", statusFetchRetries, "error", lastErr}
	if kind == kindStream {
		// The session asks again before its next attempt, and until a re-sign
		// succeeds those wait out a growing delay (see resignBackoff).
		args = append(args, "next_resign_after", c.resigns.failed(time.Now(), id))
	} else {
		// Nothing else asks before the cloud's next announcement, which may not
		// come during this broadcast.
		args = append(args, "next_check_after", c.askAgainLater(ctx, id, kind))
	}
	log.Log(ctx, level, "Giving up on status fetch", args...)
	return false
}

// handleFetchResult routes a completed on-demand status fetch. A plain fetch or
// re-sign that hit a login wall while a login for the platform is stored is
// escalated to an authenticated re-check instead of being dispatched, when the
// platform's signed-in lookups allow one (see askSignedIn) and a session would
// use the stream (see standsBy). Only non-authed results escalate, so a
// still-restricted authed result cannot loop.
func (c *Client) handleFetchResult(ctx context.Context, str streamer.StreamerState, kind requestKind) {
	if kind != kindAuthed && str.Status == streamer.StatusRestricted {
		if why := c.standsBy(ctx, str.StreamerRef); why != standbyNone {
			// Restricted here says only that a signed-out check gets no
			// stream. A room already known to be live keeps that status.
			if doc, err := vlstate.GetStreamerDoc(ctx, c.kv, str.StreamerKey); err == nil &&
				(doc.Status == streamer.StatusLive || doc.Status == streamer.StatusPaused) {
				str.Status = doc.Status
			}
			c.standBy(ctx, str, why)
			return
		}
	}
	switch {
	case kind == kindAuthed:
		// Every authenticated check, whoever asked for it, counts against the
		// login sweep's schedule, computed from what the check found.
		c.sweep.noteChecked(str.StreamerKey, vlstate.StreamerDoc{
			Status:           str.Status,
			LastLiveStart:    str.LastLiveStart,
			LastLiveDuration: str.LastLiveDuration,
		}, time.Now())
		c.noteSignedIn(str.StreamerKey, str.Status)
		c.applyAuthedResult(ctx, str)
	case str.Status == streamer.StatusRestricted && c.cookies != nil && c.cookies.Has(str.Platform):
		switch c.askSignedIn(str.StreamerRef, kind == kindStream) {
		case signInHeld:
			// A session or a lookup moments ago covers the room, and a
			// restricted reading would end that session.
			return
		case signInDeferred:
			if c.recording(str.StreamerKey) {
				return // the session keeps the stream it has
			}
			c.scheduleRestrictedRecheck(ctx, str)
		default:
			select {
			case c.authStatusReqCh <- str.StreamerRef:
				// Record the wall (doc only, no dispatch) so a re-check that never
				// lands still leaves nudgeRestrictedStreamers something to find.
				c.recordWall(ctx, str)
				return // the authed re-check's result will dispatch instead
			default:
				// Queue full — dispatch the restricted state rather than block.
			}
		}
	default:
		if str.Status == streamer.StatusOffline {
			c.noteEnded(str.StreamerKey)
		}
		c.scheduleRestrictedRecheck(ctx, str)
	}
	c.dispatchStreamer(ctx, str)
}

// applyAuthedResult updates a stored login's health from the outcome of an
// authenticated re-check and republishes its account status doc. A rejected
// login (StatusAuthRequired) flips it to expired ("sign in again"), or to
// refused ("use a different account") when the platform turned the account
// itself away; a successful live check confirms it healthy. A still-restricted result leaves health
// untouched (the usual cause is a stale jar, not a dead login) but asks a
// running desktop app to refresh the jar. Other outcomes (errors) change
// nothing. Only a change of health is logged, so repeated checks stay quiet.
func (c *Client) applyAuthedResult(ctx context.Context, str streamer.StreamerState) {
	if c.cookies == nil {
		return
	}
	log := c.logger.With("func", "applyAuthedResult", "platform", str.Platform, "status", str.Status)
	switch str.Status {
	case streamer.StatusAuthRequired, streamer.StatusLive:
		healthy := str.Status == streamer.StatusLive
		refused := !healthy && str.AuthReason == streamer.AuthReasonAccountRefused
		prev, stored := c.cookies.Get(str.Platform)
		var err error
		if refused {
			err = c.cookies.SetRefused(str.Platform, time.Now().Unix())
		} else {
			err = c.cookies.SetHealth(str.Platform, healthy, time.Now().Unix())
		}
		if err != nil {
			log.Warn("Failed to set login health", "healthy", healthy, "refused", refused, "error", err)
		} else if stored && (prev.Healthy != healthy || prev.Refused != refused) {
			var args []any
			if id := str.StreamerRef.String(); id != "" { // a live-feed read names no streamer
				args = append(args, "id", id)
			}
			switch {
			case healthy:
				log.Info("Signed-in check accepted the login again; marked it healthy", args...)
			case refused:
				log.Info("Signed-in check found the platform refusing this account; marked it refused", args...)
			default:
				log.Info("Signed-in check turned the login away; marked it expired", args...)
			}
		}
	case streamer.StatusRestricted:
		// The check ran with cookies attached and the room stayed locked. The
		// dominant cause is a stale jar (short-lived tokens stopped rotating
		// since capture) — ask a running desktop app to refresh it. The
		// desktop's re-store nudges walled streamers, closing the loop.
		c.requestLoginRefresh(str.Platform)
		return
	default:
		return
	}
	// Republish the non-secret account status so the Accounts UI updates.
	if sess, ok := c.cookies.Get(str.Platform); ok {
		if err := platformlogin.Put(ctx, c.kv, sess.Status()); err != nil {
			log.Warn("Failed to publish account status", "error", err)
		}
	}
}

// loginRefreshCooldown bounds how often the daemon asks the desktop to refresh
// one platform's login, no matter how many restricted streamers are retrying.
const loginRefreshCooldown = 3 * time.Minute

// requestLoginRefresh publishes a fire-and-forget refresh request for the
// platform's login on LOCAL NATS (see platformlogin.RefreshRequestSubject). A desktop
// app picks it up if one is running; headless daemons simply have no listener.
// No-op when no login is stored: an authed check completing after a sign-out
// must not ask the desktop to refresh (and thereby re-store) a removed login.
func (c *Client) requestLoginRefresh(platform string) {
	if c.cookies == nil || !c.cookies.Has(platform) {
		return
	}
	c.refreshReqMu.Lock()
	if t, ok := c.refreshReqAt[platform]; ok && time.Since(t) < loginRefreshCooldown {
		c.refreshReqMu.Unlock()
		return
	}
	if c.refreshReqAt == nil {
		c.refreshReqAt = make(map[string]time.Time)
	}
	c.refreshReqAt[platform] = time.Now()
	c.refreshReqMu.Unlock()

	payload, err := json.Marshal(platformlogin.RefreshRequest{Platform: platform})
	if err != nil {
		return
	}
	if err := c.localNC.Publish(platformlogin.RefreshRequestSubject, payload); err != nil {
		c.logger.Warn("Failed to publish login refresh request", "platform", platform, "error", err)
		return
	}
	c.logger.Info("Requested login refresh from desktop", "platform", platform)
}

// newTokenBucket returns a bucket paced by cfg with its refiller already
// running. It starts full, so a daemon that has been idle answers the first few
// requests without waiting.
func newTokenBucket(ctx context.Context, cfg vlconfig.RateLimit) *tokenBucket {
	ctx, cancel := context.WithCancel(ctx)
	tokens := make(chan time.Time, cfg.Burst)
	for range cfg.Burst {
		tokens <- time.Now()
	}
	go refillTokenBucket(ctx, tokens, cfg.Interval)
	return &tokenBucket{
		tokens:  tokens,
		cfg:     cfg,
		retired: make(chan struct{}),
		cancel:  cancel,
	}
}

// refillTokenBucket refills the tokenBucket at the specified interval
func refillTokenBucket(ctx context.Context, tokenBucket chan time.Time, interval time.Duration) {
	for {
		select {
		case t := <-time.After(interval):
			select {
			case tokenBucket <- t:
			default:
			}
		case <-ctx.Done():
			return
		}
	}
}

// waitForRequest takes the next request, preferring the high-priority,
// authenticated and re-sign channels over the low-priority backlog. It reports
// the request's kind and whether it came from the backlog. A caller with fewer
// lanes passes nil for the rest. An empty ID means the context was canceled.
func waitForRequest(
	ctx context.Context,
	highPri <-chan streamer.StreamerRef,
	authPri <-chan streamer.StreamerRef,
	streamPri <-chan streamer.StreamerRef,
	lowPri <-chan streamer.StreamerRef,
) (streamer.StreamerRef, requestKind, bool) {
	select {
	case id := <-highPri:
		return id, kindStatus, false
	case id := <-authPri:
		return id, kindAuthed, false
	case id := <-streamPri:
		return id, kindStream, false
	case <-ctx.Done():
		return streamer.StreamerRef{}, kindStatus, false
	default:
		select {
		case id := <-highPri:
			return id, kindStatus, false
		case id := <-authPri:
			return id, kindAuthed, false
		case id := <-streamPri:
			return id, kindStream, false
		case id := <-lowPri:
			return id, kindStatus, true
		case <-ctx.Done():
			return streamer.StreamerRef{}, kindStatus, false
		}
	}
}
