package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/platformlogin"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/version"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
	"github.com/vodlabs-io/recorder/internal/vlstate"
)

const (
	prodNATSEndpoint = "wss://nats.vodlabs.io"
	prodAPIBaseURL   = "https://api.vodlabs.io"
)

// The active cloud endpoints. Overridable via env for local full-stack
// development (e.g. VLREC_CLOUD_API_URL=http://127.0.0.1:8080
// VLREC_CLOUD_NATS_URL=ws://127.0.0.1:8081).
var (
	natsEndpoint = envOr("VLREC_CLOUD_NATS_URL", prodNATSEndpoint)
	apiBaseURL   = strings.TrimRight(envOr("VLREC_CLOUD_API_URL", prodAPIBaseURL), "/")
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// APIBaseURL returns the active cloud REST endpoint.
func APIBaseURL() string { return apiBaseURL }

// NATSEndpoint returns the active cloud NATS WebSocket endpoint.
func NATSEndpoint() string { return natsEndpoint }

type versionCheckedCallback func(ctx context.Context, u version.Upstream)

// Client manages the NATS connection and cloud API interactions.
type Client struct {
	nc              *nats.Conn                  // NATS connection
	localNC         *nats.Conn                  // daemon's local NATS connection (browser-context fetches go through it)
	parked          parkedChecks                // checks held for a browser context that is not up
	httpClient      *http.Client                // shared HTTP client for REST API calls and scrape requests
	streamersFile   *vlconfig.StreamersFile     // streamers.toml
	clientID        string                      // Unique ID for this client
	accountID       string                      // Unique ID for the client's account
	hadIdentity     bool                        // An earlier run had an identity, wherever it was kept (see loadCredentials)
	keychainRead    chan keychainAnswer         // A keychain read still waiting for its answer; nil when none (see readKeychain)
	subscriptionID  string                      // Unique ID for the subscription
	clientVersion   string                      // Build version
	consumerName    string                      // JetStream consumer name for receiving status updates
	nkeySeed        string                      // NKey seed for authentication
	userJWT         string                      // JWT for authenticating with NATS
	jwtExpiresAt    time.Time                   // Expiration time for the current JWT
	sharedChecks    bool                        // Whether to participate in shared status checks
	isSubscribed    bool                        // Whether the client is currently subscribed via NATS
	initialSubDone  bool                        // Whether the first subscription cycle has concluded (success, no-op or failure)
	subscriptions   atomic.Value                // Currently subscribed streamer IDs
	askedIDs        atomic.Value                // Streamer IDs the latest subscription cycle asked for
	droppedIDs      atomic.Value                // Subscribed streamer IDs the latest cycle no longer asked for (see isDropped)
	notWatched      atomic.Value                // []heldEntry: entries the latest subscription kept out for want of room or quota
	askAgainAt      time.Time                   // When to ask again for the entries left out for the daily quota; zero when there are none (subscription-handler goroutine only)
	logger          *vllog.FileLogger           // Logger for client operations
	scraperConfig   vlconfig.ScraperConfig      // Configuration for the scrape handler
	cond            *sync.Cond                  // Condition variable for waiting on subscription
	mu              sync.RWMutex                // Mutex to protect access to client state
	kv              jetstream.KeyValue          // Local KV bucket for storing per-streamer state
	store           *vlstate.Store              // Authoritative per-streamer view docs
	cookies         *platformauth.Store         // Local, encrypted third-party platform logins (PRIVACY: never leaves this machine)
	local           LocalSource                 // Checks the streamers of local platforms, which the cloud never hears of; nil when there are none
	statusReqCh     chan streamer.StreamerRef   // Queue for outgoing streamer status requests
	StatusReqPriCh  chan streamer.StreamerRef   // High-priority queue for streamer status requests
	authStatusReqCh chan streamer.StreamerRef   // Queue for authenticated re-checks of restricted streamers we hold a login for
	restricted      restrictedRechecks          // Rooms waiting on a further plain re-check
	awaitingSpace   restrictedRechecks          // Live rooms waiting for space to record them
	resigning       resignsUnderWay             // Live recordings with a re-sign asked for and not yet settled
	resigns         resignBackoff               // Live recordings whose re-signs keep failing, and when each may ask again
	unanswered      unansweredChecks            // Streamers whose status check was given up on, and is asked for again later
	signIns         *signInLedger               // Signed-in lookups of the platforms in signInScarce
	signInsOnce     sync.Once                   // Starts signIns for a client built without Init
	sweep           *loginSweep                 // Schedule for platforms this daemon must poll itself(see status_sweep.go)
	StreamReqCh     chan streamer.StreamerRef   // Queue for mid-recording stream re-signs (paced apart from status checks)
	limiterMu       sync.Mutex                  // Guards limiters
	limiters        map[string]*platformLimiter // Per-platform outgoing request pacing, created on first use
	ceiling         *tokenBucket                // Daemon-wide ceiling every outgoing request passes after its platform's token
	refreshReqMu    sync.Mutex                  // Guards refreshReqAt
	refreshReqAt    map[string]time.Time        // Last login-refresh request per platform (cooldown, see requestLoginRefresh)
	LagReportCh     chan streamer.StreamerKey   // Queue for lag reports from session workers
	StreamerCh      chan streamer.StreamerState // Queue for sending streamer updates to the session registry
	// sessionActive reports whether a session is recording the streamer. Set
	// once the session registry exists, while checks may already be running;
	// unset reads as no session.
	sessionActive atomic.Pointer[func(streamer.StreamerKey) bool]
	// canStart reports whether there is space to start recording the streamer.
	// Set with sessionActive; unset reads as space enough.
	canStart atomic.Pointer[func(context.Context, streamer.StreamerKey) bool]
	// reregistering is set while a lost identity is being replaced, so several
	// refused calls start one registration between them. See noteResponse.
	reregistering atomic.Bool
	// upgradeRequired is set once the service has refused a call for being too
	// old, so the daemon reports it once rather than on every refusal.
	upgradeRequired atomic.Bool
	// block is set while the service refuses this recorder (see blocked.go).
	blockMu sync.Mutex
	block   *blockState
	// lastUpgradeProbe is when a refused NATS upgrade last started a heartbeat
	// (unix seconds).
	lastUpgradeProbe atomic.Int64
	// runCtx is the daemon's lifetime, for work a single call starts but must
	// outlive it.
	runCtx context.Context
	// serviceState is the last reachability verdict published, so a repeat of
	// the same one keeps the time it began. See publishServiceState.
	// serviceStateMu serialises the publishers, which each read the last
	// verdict to carry its other fields forward.
	serviceState   atomic.Pointer[serviceState]
	serviceStateMu sync.Mutex
	// lastUpstream holds what the last heartbeat reported, so a later 426 can
	// say which version to move to.
	lastUpstream      atomic.Pointer[version.Upstream]
	ResubscribeCh     chan struct{}          // Trigger a new subscription: new JWT, new consumer, NATS reconnect. Only for a change to WHICH streamers are tracked
	ReloadCh          chan struct{}          // Re-read streamers.toml and apply it locally. For a change to HOW a tracked streamer is recorded (see reloadConfig)
	natsHandlerWg     sync.WaitGroup         // Tracks NATS handler goroutines for resubscription
	fetchWg           sync.WaitGroup         // Tracks the in-flight status fetches serve detaches (see waitFetches)
	stopScrapeHandler context.CancelFunc     // Cancel function to stop the scrape handler goroutine
	stopWatchHandler  context.CancelFunc     // Cancel function to stop the watch handler goroutine
	stopDeltaStreamer context.CancelFunc     // Cancel function to stop the linked-lifetime KV delta streamer (subscription-handler goroutine only)
	stopLinkPoller    context.CancelFunc     // Cancel function to stop the link-confirmation poller
	linkedEmail       string                 // Email of the linked account (display only; guarded by mu)
	lastBridgeAttach  atomic.Int64           // Unix time of the last dashboard keepalive/snapshot request
	OnConfigReloaded  func()                 // Callback invoked after each streamersFile.Load, by both newSubscription and reloadConfig
	onVersionChecked  versionCheckedCallback // Callback invoked after upstream version info arrives from heartbeat handler
	prevStopped       map[string]struct{}    // Snapshot of switched-off IDs from the previous newSubscription; used to detect off→on transitions
	intervals         intervalsCache         // Short-lived cache for GetIntervals (estimated polling intervals)
	served            servedSet              // Subjects features outside this package serve over the connection (serve.go)
}

// Init starts the cloud client. hadIdentity tells it that an earlier run of this
// recorder was registered, which a version that didn't record where it kept its
// identity can't say itself.
//
// It succeeds without an identity too, when registering fails or the stored one
// can't be read: the reason is published and the attempt repeated in the
// background.
func Init(
	ctx context.Context,
	localNC *nats.Conn,
	kv jetstream.KeyValue,
	store *vlstate.Store,
	sf *vlconfig.StreamersFile,
	httpClient *http.Client,
	cookies *platformauth.Store,
	cloudCfg vlconfig.CloudConfig,
	scraperCfg vlconfig.ScraperConfig,
	local LocalSource,
	hadIdentity bool,
	onVersionChecked versionCheckedCallback,
) (*Client, error) {
	logger, err := vllog.NewFileLogger(cloudCfg.Logger, "cloud")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to initialize cloud logger: %v\n", err)
		return nil, err
	}
	log := logger.With("func", "Init")

	client := &Client{
		runCtx:           ctx,
		httpClient:       httpClient,
		localNC:          localNC,
		kv:               kv,
		store:            store,
		cookies:          cookies,
		local:            local,
		hadIdentity:      hadIdentity,
		streamersFile:    sf,
		clientVersion:    version.Version,
		logger:           logger,
		scraperConfig:    scraperCfg,
		sharedChecks:     true,
		onVersionChecked: onVersionChecked,
		ResubscribeCh:    make(chan struct{}, 1),
		ReloadCh:         make(chan struct{}, 1),
		// One slot per subscribed streamer: every one of these carries at most
		// one entry per streamer at a time, and the bursts that fill them
		// (a subscription refresh, an enable-all, every tracked streamer
		// turning out to be live at once) are all that size.
		statusReqCh:     make(chan streamer.StreamerRef, streamer.MaxSubscribed),
		StatusReqPriCh:  make(chan streamer.StreamerRef, streamer.MaxSubscribed),
		authStatusReqCh: make(chan streamer.StreamerRef, streamer.MaxSubscribed),
		sweep:           newLoginSweep(),
		signIns:         newSignInLedger(vlconfig.DefaultFilePath(signInLedgerFile)),
		StreamReqCh:     make(chan streamer.StreamerRef, streamer.MaxSubscribed),
		LagReportCh:     make(chan streamer.StreamerKey, streamer.MaxSubscribed),
		StreamerCh:      make(chan streamer.StreamerState, streamer.MaxSubscribed),
	}
	client.cond = sync.NewCond(&client.mu)
	client.subscriptions.Store(streamer.StreamerRefs{})

	// Publish the current platform-login (account) status to the local KV so the
	// Accounts UI is populated on startup. The local KV is recreated each run, so
	// this repopulates it from the persistent encrypted cookie store. Local
	// only, so it happens whether or not this daemon has an identity yet.
	if client.cookies != nil {
		if err := platformlogin.PublishAll(ctx, client.kv, client.cookies); err != nil {
			log.Warn("Failed to publish initial account status", "error", err)
			if errors.Is(err, platformauth.ErrLocked) {
				go client.publishLoginsOnceUnlocked(ctx, platformauth.LockedRetry)
			}
		}
	}

	if err := client.obtainIdentity(ctx); err != nil {
		client.reportNoIdentity(ctx, err, 1)
		go client.retryRegistration(ctx, err)
		return client, nil
	}

	client.publishRegistration(ctx, registrationState{Registered: true})
	client.startCloudWork(ctx)
	return client, nil
}

// publishLoginsOnceUnlocked publishes the account status of logins that were
// locked at startup, when the keychain that opens them is unlocked. A daemon
// started at boot runs before the user signs in to the desktop, which is what
// unlocks it.
func (c *Client) publishLoginsOnceUnlocked(ctx context.Context, every time.Duration) {
	log := c.logger.With("func", "publishLoginsOnceUnlocked")
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		err := platformlogin.PublishAll(ctx, c.kv, c.cookies)
		if errors.Is(err, platformauth.ErrLocked) {
			continue
		}
		if err != nil {
			log.Warn("Failed to publish account status", "error", err)
			return
		}
		log.Info("Stored platform logins are unlocked")
		return
	}
}

// startCloudWork runs the startup that needs an identity: the link state, the
// outgoing request pumps, and the first subscription cycle. Called from Init
// once registered, or later by the registration retry.
func (c *Client) startCloudWork(ctx context.Context) {
	// The daemon-wide ceiling is built before the rate limiter, so every path
	// that spends a token (including a retry that outlives its request) finds it.
	c.ceiling = newTokenBucket(ctx, ceilingLimit)
	go c.rateLimitStatusRequests(ctx)
	go c.handleLagReports(ctx)
	go c.handleSubscription(ctx)
	// A no-op until a login for a login-gated platform is stored.
	go c.runLoginSweep(ctx)

	// Wait for the first subscription cycle to finish. This completes even when
	// there are no streamers to subscribe to.
	c.waitInitialSub()

	go c.handleHeartbeat(ctx)
}

func (c *Client) Close() {
	c.closeConnection()
	c.logger.Close()
}

// ClientID is the public key that identifies this recorder to the service,
// or "" before it has registered.
func (c *Client) ClientID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.clientID
}
