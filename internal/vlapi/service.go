package vlapi

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nats.go/micro"
	"github.com/vodlabs-io/recorder/internal/diskspace"
	"github.com/vodlabs-io/recorder/internal/platformauth"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vllog"
)

const ServiceName = "APIService"

// ConfigSignals are the two ways the API tells the cloud client that
// streamers.toml changed. Resubscribe re-runs the whole subscription cycle and
// is only for a change to WHICH streamers are tracked. Reload re-reads the file
// and applies it locally, for a change to HOW a tracked streamer is recorded.
type ConfigSignals struct {
	Resubscribe chan struct{}
	Reload      chan struct{}
}

// resubscribe asks for a new subscription; reload asks for a config re-read.
// Both are coalescing: a signal dropped because one is already queued loses
// nothing, since the queued handler reads the file rather than the signal.
func (s *Service) resubscribe() { signal(s.signals.Resubscribe) }
func (s *Service) reload()      { signal(s.signals.Reload) }

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// AddedRecorder records when a streamer was added.
type AddedRecorder interface {
	MarkAdded(ctx context.Context, key streamer.StreamerKey, at time.Time)
}

type Service struct {
	appConfig       vlconfig.AppConfig
	streamersFile   *vlconfig.StreamersFile
	configCtl       configController
	vodsCtl         VODController
	encodeCtl       EncodeController
	logger          *vllog.FileLogger
	ShutdownCh      chan struct{}
	ForceShutdownCh chan struct{}
	signals         ConfigSignals
	statusReqPriCh  chan streamer.StreamerRef
	kv              jetstream.KeyValue
	natsURL         string
	intervalsFn     intervalsFunc
	streamerFuncs   StreamerFuncs
	cookies         *platformauth.Store // Local, encrypted platform logins (PRIVACY: never leaves this machine)
	added           AddedRecorder       // nil records no added times
	// diskRoots reports free space per Storage root. Installed by the daemon
	// after startup rather than passed to Init, since only the daemon can
	// resolve per-streamer archive folders. nil omits the numbers from info.
	diskRoots func(context.Context) []diskspace.Root
	// recheckStorage samples the Storage roots on request. Installed by the
	// daemon after startup; nil answers storage.recheck as unavailable.
	recheckStorage func(context.Context) ([]diskspace.Root, error)
	// reportCtl handles error and bug reports. Installed by the daemon after
	// startup; nil answers reports.* with an internal error.
	reportCtl reportController
	// retentionCtl serves cleanup, favorites and protection. Installed by the
	// daemon after startup; nil answers retention.* as unavailable.
	retentionCtl RetentionController
	// accountCtl and sharingCtl serve cloud.link.* and share.*. Installed by
	// the daemon after startup; nil answers them as unavailable.
	accountCtl AccountController
	sharingCtl SharingController
	// downloadCtl serves download.*. Installed by the daemon after startup;
	// nil answers it as unavailable.
	downloadCtl DownloadController
	// tagsMu serializes Tag edits, which load, change and write streamers.toml.
	tagsMu sync.Mutex
	// proxyCtl serves proxy.*. Installed by the daemon after startup; nil
	// answers them as unavailable.
	proxyCtl ProxyController
	// loginKeyCtl changes where the logins' key is kept. Installed by the
	// daemon after startup; nil answers platformlogin.set_key as unavailable.
	loginKeyCtl LoginKeyController
	// followsReader serves platformlogin.follows. Installed by the daemon after
	// startup; nil answers it as unavailable.
	followsReader FollowsReader
}

// SetDiskStatusProvider installs the function that reports free space per
// Storage root, for `vod info`. Called once during daemon startup.
func (s *Service) SetDiskStatusProvider(fn func(context.Context) []diskspace.Root) {
	s.diskRoots = fn
}

func Init(
	nc *nats.Conn,
	cfg vlconfig.AppConfig,
	streamersFile *vlconfig.StreamersFile,
	configCtl configController,
	vodsCtl VODController,
	encodeCtl EncodeController,
	logger *vllog.FileLogger,
	signals ConfigSignals,
	statusReqPriCh chan streamer.StreamerRef,
	kv jetstream.KeyValue,
	intervalsFn intervalsFunc,
	streamerFuncs StreamerFuncs,
	cookies *platformauth.Store,
	added AddedRecorder,
) (*Service, error) {
	vs := &Service{
		appConfig:       cfg,
		streamersFile:   streamersFile,
		configCtl:       configCtl,
		vodsCtl:         vodsCtl,
		encodeCtl:       encodeCtl,
		logger:          logger,
		ShutdownCh:      make(chan struct{}, 1),
		ForceShutdownCh: make(chan struct{}, 1),
		signals:         signals,
		statusReqPriCh:  statusReqPriCh,
		kv:              kv,
		natsURL:         nc.ConnectedUrl(),
		intervalsFn:     intervalsFn,
		streamerFuncs:   streamerFuncs,
		cookies:         cookies,
		added:           added,
	}
	ms, err := micro.AddService(nc, micro.Config{
		Name:    ServiceName,
		Version: "0.0.1",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create API service: %w", err)
	}

	ms.AddEndpoint("shutdown", micro.HandlerFunc(vs.handleShutdown))
	ms.AddEndpoint("shutdown_force", micro.HandlerFunc(vs.handleForceShutdown))
	ms.AddEndpoint("info", micro.HandlerFunc(vs.handleInfo))
	ms.AddEndpoint("update", micro.HandlerFunc(vs.handleUpdate))
	ms.AddEndpoint("platforms", micro.HandlerFunc(vs.handlePlatforms))
	cloudGroup := ms.AddGroup("cloud")
	cloudGroup.AddEndpoint("intervals", micro.HandlerFunc(vs.handleCloudIntervals))
	// Account link and Sharing. LOCAL-ONLY: nothing outside this machine may
	// sign it in or out, or change what it shares.
	vs.addSharingEndpoints(ms, cloudGroup)
	streamersGroup := ms.AddGroup("streamer")
	streamersGroup.AddEndpoint("list", micro.HandlerFunc(vs.handleListStreamers))
	streamersGroup.AddEndpoint("add", micro.HandlerFunc(vs.handleAddStreamer))
	streamersGroup.AddEndpoint("add_many", micro.HandlerFunc(vs.handleAddManyStreamers))
	streamersGroup.AddEndpoint("record_once", micro.HandlerFunc(vs.handleRecordOnce))
	streamersGroup.AddEndpoint("remove", micro.HandlerFunc(vs.handleRemoveStreamer))
	streamersGroup.AddEndpoint("remove_all", micro.HandlerFunc(vs.handleRemoveAll))
	streamersGroup.AddEndpoint("record_off", micro.HandlerFunc(vs.handleRecordOff))
	streamersGroup.AddEndpoint("record_off_all", micro.HandlerFunc(vs.handleRecordOffAll))
	streamersGroup.AddEndpoint("record_on", micro.HandlerFunc(vs.handleRecordOn))
	streamersGroup.AddEndpoint("record_on_all", micro.HandlerFunc(vs.handleRecordOnAll))
	streamersGroup.AddEndpoint("check", micro.HandlerFunc(vs.handleCheckStreamer))
	streamersGroup.AddEndpoint("finish_recording", micro.HandlerFunc(vs.handleFinishRecording))
	streamersGroup.AddEndpoint("set_variant", micro.HandlerFunc(vs.handleSetStreamerVariant))
	streamersGroup.AddEndpoint("set_options", micro.HandlerFunc(vs.handleSetStreamerOptions))
	vs.addTagsEndpoints(ms)
	configGroup := ms.AddGroup("config")
	configGroup.AddEndpoint("get", micro.HandlerFunc(vs.handleGetConfig))
	configGroup.AddEndpoint("set", micro.HandlerFunc(vs.handleSetConfig))
	// Local-only: names the container's mounted folders.
	configGroup.AddEndpoint("folders", micro.HandlerFunc(vs.handleConfigFolders))
	// Re-checking the Storage roots after the user fixed one.
	storageGroup := ms.AddGroup("storage")
	storageGroup.AddEndpoint("recheck", micro.HandlerFunc(vs.handleStorageRecheck))
	// The group name is the subject prefix, so it must track Subjects.vods* and
	// the bridge allowlist.
	vodsGroup := ms.AddGroup("vods")
	vodsGroup.AddEndpoint("list", micro.HandlerFunc(vs.handleListVODs))
	vodsGroup.AddEndpoint("thumbnail", micro.HandlerFunc(vs.handleVODThumbnail))
	vodsGroup.AddEndpoint("previews", micro.HandlerFunc(vs.handleVODPreviews))
	vodsGroup.AddEndpoint("contact_sheet", micro.HandlerFunc(vs.handleVODContactSheet))
	vodsGroup.AddEndpoint("media_base", micro.HandlerFunc(vs.handleVODMediaBase))
	vodsGroup.AddEndpoint("delete", micro.HandlerFunc(vs.handleDeleteVOD))
	vodsGroup.AddEndpoint("delete_many", micro.HandlerFunc(vs.handleDeleteManyVODs))
	vodsGroup.AddEndpoint("cancel_moves", micro.HandlerFunc(vs.handleCancelMoves))
	// Favorites and protection. LOCAL-ONLY, like retention.* below.
	vodsGroup.AddEndpoint("mark", micro.HandlerFunc(vs.handleMarkVODs))
	// Automatic cleanup. LOCAL-ONLY: never add retention.* to the Dashboard
	// bridge's allowlist, so cleanup can't be turned on or run remotely.
	retentionGroup := ms.AddGroup("retention")
	retentionGroup.AddEndpoint("status", micro.HandlerFunc(vs.handleRetentionStatus))
	retentionGroup.AddEndpoint("preview", micro.HandlerFunc(vs.handleRetentionPreview))
	retentionGroup.AddEndpoint("apply", micro.HandlerFunc(vs.handleRetentionApply))
	retentionGroup.AddEndpoint("run", micro.HandlerFunc(vs.handleRetentionRun))
	retentionGroup.AddEndpoint("forecast", micro.HandlerFunc(vs.handleRetentionForecast))
	retentionGroup.AddEndpoint("history", micro.HandlerFunc(vs.handleRetentionHistory))
	retentionGroup.AddEndpoint("rules", micro.HandlerFunc(vs.handleRetentionRules))
	retentionGroup.AddEndpoint("protect", micro.HandlerFunc(vs.handleRetentionProtect))
	// Encode queue (VOD merge / re-encode jobs). LOCAL-ONLY: never add encode.*
	// to internal/cloud/bridge.go's bridgeAllowedSubjects, so heavy encode work
	// can't be triggered from the Dashboard.
	encodeGroup := ms.AddGroup("encode")
	encodeGroup.AddEndpoint("enqueue", micro.HandlerFunc(vs.handleEncodeEnqueue))
	encodeGroup.AddEndpoint("list", micro.HandlerFunc(vs.handleEncodeList))
	encodeGroup.AddEndpoint("remove", micro.HandlerFunc(vs.handleEncodeRemove))
	encodeGroup.AddEndpoint("reorder", micro.HandlerFunc(vs.handleEncodeReorder))
	encodeGroup.AddEndpoint("cancel", micro.HandlerFunc(vs.handleEncodeCancel))
	encodeGroup.AddEndpoint("retry", micro.HandlerFunc(vs.handleEncodeRetry))
	encodeGroup.AddEndpoint("pause", micro.HandlerFunc(vs.handleEncodePause))
	encodeGroup.AddEndpoint("resume", micro.HandlerFunc(vs.handleEncodeResume))
	encodeGroup.AddEndpoint("encoders", micro.HandlerFunc(vs.handleEncodeEncoders))
	// Download queue (Shared VODs fetched from VodLabs). LOCAL-ONLY, like
	// encode.*: never add download.* to the Dashboard bridge's allowlist.
	vs.addDownloadEndpoints(ms)
	// Third-party platform logins (Accounts UI). PRIVACY: local-only. NEVER add
	// them to internal/cloud/bridge.go's bridgeAllowedSubjects.
	loginGroup := ms.AddGroup("platformlogin")
	loginGroup.AddEndpoint("set", micro.HandlerFunc(vs.handlePlatformLoginSet))
	loginGroup.AddEndpoint("remove", micro.HandlerFunc(vs.handlePlatformLoginRemove))
	loginGroup.AddEndpoint("list", micro.HandlerFunc(vs.handlePlatformLoginList))
	loginGroup.AddEndpoint("health", micro.HandlerFunc(vs.handlePlatformLoginHealth))
	loginGroup.AddEndpoint("follows", micro.HandlerFunc(vs.handlePlatformLoginFollows))
	loginGroup.AddEndpoint("key", micro.HandlerFunc(vs.handleGetLoginKey))
	loginGroup.AddEndpoint("set_key", micro.HandlerFunc(vs.handleSetLoginKey))
	// Error and bug reports. Local-only, like platformlogin.*.
	reportsGroup := ms.AddGroup("reports")
	reportsGroup.AddEndpoint("get", micro.HandlerFunc(vs.handleGetErrorReports))
	reportsGroup.AddEndpoint("set", micro.HandlerFunc(vs.handleSetErrorReports))
	reportsGroup.AddEndpoint("bug", micro.HandlerFunc(vs.handleSendBugReport))
	// The recorder's own proxy. LOCAL-ONLY: it decides where every connection
	// goes, and takes the proxy's password.
	proxyGroup := ms.AddGroup("proxy")
	proxyGroup.AddEndpoint("get", micro.HandlerFunc(vs.handleGetProxy))
	proxyGroup.AddEndpoint("set", micro.HandlerFunc(vs.handleSetProxy))
	proxyGroup.AddEndpoint("test", micro.HandlerFunc(vs.handleTestProxy))
	proxyGroup.AddEndpoint("forget", micro.HandlerFunc(vs.handleForgetProxyLogin))
	return vs, nil
}
