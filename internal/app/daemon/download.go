package daemon

import (
	"context"
	"path/filepath"
	"time"

	"github.com/vodlabs-io/recorder/internal/diskspace"
	"github.com/vodlabs-io/recorder/internal/download"
	"github.com/vodlabs-io/recorder/internal/processing"
	"github.com/vodlabs-io/recorder/internal/sharing"
	"github.com/vodlabs-io/recorder/internal/streamer"
	"github.com/vodlabs-io/recorder/internal/vlconfig"
	"github.com/vodlabs-io/recorder/internal/vodindex"
	"github.com/vodlabs-io/recorder/internal/webui"
)

// downloads is the Download queue and when its workers have stopped.
type downloads struct {
	svc  *download.Service
	done chan struct{}
}

// startDownloads runs the Download queue: Shared VODs fetched from VodLabs
// into the Download folder, then on to the Archive folder by each Streamer's
// usual rule. Like Sharing it lives only here, in the Recorder, and its
// download.* endpoints are local-only (see vlapi).
func (a *App) startDownloads(ctx context.Context) {
	dbPath := vlconfig.DefaultFilePath("downloads.db")
	if p := a.appCfg.Processing.DBPath; p != "" {
		dbPath = filepath.Join(filepath.Dir(p), "downloads.db")
	}
	logger := a.log.With("service", "download")
	svc, err := download.New(ctx, download.Options{
		DBPath:  dbPath,
		Cloud:   a.cloudClient,
		KV:      a.natsKV,
		Logger:  logger,
		Folders: a.downloadFolders,
		Archive: func(ctx context.Context, platform, username, localDir string) (string, string) {
			return a.resolveArchiveDir(ctx, streamer.StreamerKey{Platform: platform, Username: username}, localDir)
		},
		Floor: a.downloadFloor,
		Limit: a.downloadLimit,
		Changed: func(dirs ...string) {
			if a.vodIndex != nil {
				a.vodIndex.Learn(dirs...)
			}
		},
		Imported: func(path string, h sharing.FileHash) {
			// The file was checked against these hashes as it arrived, so
			// Sharing needn't read it again to share it.
			if s := a.shareSvc.Load(); s != nil {
				if err := s.Seed(path, h); err != nil {
					logger.Warn("Sharing will hash a downloaded file itself", "file", filepath.Base(path), "error", err)
				}
			}
		},
		Previews: func(ctx context.Context, dir, file string, hdr download.PreviewHeader) {
			// Like processing: a VOD without them still plays, with
			// placeholder art.
			if err := processing.GenerateThumbnail(ctx, logger, filepath.Join(dir, file),
				filepath.Join(dir, processing.ThumbnailName(file))); err != nil {
				logger.Warn("No thumbnail for a downloaded VOD", "file", file, "error", err)
			}
			if _, err := processing.WritePreviews(ctx, logger, dir, dir, file, processing.PreviewHeader{
				Platform: hdr.Platform, Username: hdr.Username, Start: hdr.Start}); err != nil {
				logger.Warn("No previews for a downloaded VOD", "file", file, "error", err)
			}
		},
	})
	if err != nil {
		// Not fatal: recording goes on, and the apps say downloads are
		// unavailable.
		a.log.Warn("Downloads are unavailable", "error", err)
		return
	}
	d := &downloads{svc: svc, done: make(chan struct{})}
	a.dl.Store(d)
	a.apiSvc.SetDownloadController(svc)
	go func() {
		defer close(d.done)
		svc.Run(ctx)
	}()
}

// stopDownloads waits for the workers, which stop with the daemon's context
// and record where each Download got to, then closes the queue.
func (a *App) stopDownloads() {
	d := a.dl.Load()
	if d == nil {
		return
	}
	select {
	case <-d.done:
	case <-time.After(15 * time.Second):
		a.log.Warn("Downloads didn't stop in time; they resume from their last saved pieces")
	}
	if err := d.svc.Close(); err != nil {
		a.log.Warn("Failed to close the Download queue", "error", err)
	}
}

// downloadFolders is the Download folder and output template as configured
// now: a Download that starts after config.set uses the new ones.
func (a *App) downloadFolders() (string, string) {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.appCfg.Session.DownloadDir, a.appCfg.Session.OutputTemplate
}

// downloadFloor is the free space a Download leaves on dir's volume: enough
// for recordings to start, and, while cleanup keeps free space, enough that
// a Download never makes it delete VODs to make room.
func (a *App) downloadFloor(dir string) uint64 {
	floor := uint64(diskspace.StartFloorBytes)
	if a.retentionReady() {
		if p := a.ret.cleaner.Policy(); p.Enabled && p.MinFree > 0 {
			floor = max(floor, uint64(p.MinFree))
		}
	}
	return floor + diskspace.MoveHeadroomBytes
}

// downloadLimit is Cleanup's storage limit, while it applies, and what
// recordings use now.
func (a *App) downloadLimit() (limit, used int64) {
	if !a.retentionReady() {
		return 0, 0
	}
	p := a.ret.cleaner.Policy()
	if !p.Enabled || p.MaxStorage <= 0 {
		return 0, 0
	}
	return p.MaxStorage, a.ret.cleaner.Status().Bytes
}

// PlayDownload opens a running Download's file for the players (webui).
func (a *App) PlayDownload(id int64, file int) (webui.DownloadFile, error) {
	d := a.dl.Load()
	if d == nil {
		return nil, download.ErrNotPlaying
	}
	p, err := d.svc.Play(id, file)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// downloadWork is the Archive folders a Download is writing, kept out of
// the VOD Archive and cleanup until they are whole.
func (a *App) downloadWork() []vodindex.ActiveWork {
	d := a.dl.Load()
	if d == nil {
		return nil
	}
	var work []vodindex.ActiveWork
	for _, dir := range d.svc.BusyDirs() {
		work = append(work, vodindex.ActiveWork{BaseOutDir: dir, State: vodindex.StateRecording})
	}
	return work
}
