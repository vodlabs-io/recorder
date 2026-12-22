package hlsingest

// An Origin may publish a variant's video and its audio as two playlists: the
// master pairs each variant with an EXT-X-MEDIA audio rendition of its own
// (Chaturbate does, for every variant). A Sink takes one stream, so both
// playlists are read side by side and joined here: one init declaring both
// tracks, then each video segment followed by the audio fragments that play
// during it. Sync rides on the fragments' own decode times, which both
// renditions take from the same clock.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"
)

// maxPendingVideo is how many video segments may wait for the audio covering
// them. Past it the oldest goes out with whatever audio has arrived, so a
// stalled audio playlist delays the video by seconds rather than stopping it.
const maxPendingVideo = 3

// maxPendingVideoRetained is maxPendingVideo on an Origin read in batches, whose
// two renditions may each be a whole batch ahead of the other.
const maxPendingVideoRetained = 24

// maxPendingAudio bounds the audio fragments held for video that has not
// arrived, so a stalled video playlist cannot grow the queue without limit.
const maxPendingAudio = 32

// audioSlack is how far short of a video segment's end the audio received so
// far may stop and still count as covering it, in seconds; fragment boundaries
// of the two renditions need not line up.
const audioSlack = 0.05

// clockSlack is how far a segment may start before the one ahead of it, in
// seconds, without being read as its rendition's clock having restarted.
const clockSlack = 1.0

// audioGrace is how long the audio rendition is still read once the video has
// ended, for the segments it publishes last.
const audioGrace = 5 * time.Second

// runDemuxed reads a video media playlist and the audio rendition its master
// pairs it with, handing the Sink one joined stream. It returns when the video
// ends, or when the audio fails; the audio is not re-resolved by RefreshURL.
func (o *ingest) runDemuxed(ctx context.Context, videoURL, audioURL string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	audioCtx, stopAudio := context.WithCancel(ctx)
	defer stopAudio()

	m := &demuxMerger{sink: o.sink, logger: o.logger, stopAudio: stopAudio, maxPending: maxPendingVideo}
	if o.cfg.retainedOrigin {
		m.maxPending = maxPendingVideoRetained
	}
	// The two renditions are joined into segments of their own, so neither
	// rendition's segments can be matched against what the Session recorded.
	vcfg := o.cfg
	vcfg.Tail = nil
	video := &ingest{cfg: vcfg, client: o.client, logger: o.logger, sink: videoTrack{m}}
	acfg := vcfg
	acfg.RefreshURL, acfg.URLTTL = nil, 0
	audio := &ingest{cfg: acfg, client: o.client, logger: o.logger.With("rendition", "audio"), sink: audioTrack{m}}

	audioDone := make(chan error, 1)
	go func() {
		err := audio.run(audioCtx, audioURL)
		if err != nil {
			// The video alone is not the Broadcast; end the attempt so the
			// caller resolves both afresh.
			cancel()
		}
		audioDone <- err
	}()
	videoErr := video.run(ctx, videoURL)
	var audioErr error
	if videoErr == nil && ctx.Err() == nil {
		// The video ended with the Broadcast; the audio's last segments may
		// still be on their way.
		select {
		case audioErr = <-audioDone:
		case <-time.After(audioGrace):
			stopAudio()
			audioErr = <-audioDone
		}
	} else {
		stopAudio()
		audioErr = <-audioDone
	}

	flushErr := m.flush()
	switch {
	case videoErr != nil:
		return videoErr
	case audioErr != nil && !m.droppedAudio():
		var se *SinkError
		if errors.As(audioErr, &se) {
			return audioErr
		}
		return fmt.Errorf("audio rendition: %w", audioErr)
	case flushErr != nil:
		return &SinkError{err: flushErr}
	}
	return nil
}

// demuxMerger joins what the two renditions' ingests hand it. Each runs on its
// own goroutine; the mutex makes their calls into the Sink one at a time.
type demuxMerger struct {
	mu        sync.Mutex
	sink      Sink
	logger    *slog.Logger
	stopAudio func()
	// maxPending is how many video segments may wait for their audio.
	maxPending int

	// passthrough is set once the video turns out not to need the audio
	// joined: it carries a sound track of its own, or is not fragmented MP4,
	// or is encrypted. The video then goes to the Sink as it is.
	passthrough bool

	// videoInit and audioInit are the latest inits to arrive, nil before the
	// first. Segments already waiting go out under their own.
	videoInit, audioInit *trackInit
	// sentVideo and sentAudio are the inits the last one sent was made from.
	// sentAudio is nil while the audio has not been joined.
	sentVideo, sentAudio *trackInit
	// audioID is the audio track's id in the joined stream, zero until a joined
	// init has been sent.
	audioID uint32

	video []pendingSegment
	audio []pendingSegment
	// videoAt and audioAt are where the latest segment of each starts, in
	// seconds.
	videoAt, audioAt float64
	// audioEnd is where the audio received since its clock last restarted ends,
	// in seconds.
	audioEnd float64
	started  bool

	// err is a Sink failure, returned from every call after it.
	err error
}

// trackInit is one rendition's initialisation segment.
type trackInit struct {
	// mapURI is set for the video's, which the joined init is named after.
	mapURI string
	body   []byte
	scale  uint32
}

// pendingSegment is a fetched segment waiting to be joined, timed in seconds
// on its track's decode clock. start is NaN when the segment carries no
// decode time.
type pendingSegment struct {
	seg  Segment
	body []byte
	// init is the init the segment arrived under, the one that decodes it. Nil
	// when it arrived without one.
	init       *trackInit
	start, end float64
	// restartedFrom is set on the first segment after the track's decode clock
	// stepped back, as it does when a broadcaster's encoder starts over: the
	// start of the segment ahead of it, on the old clock. NaN otherwise.
	restartedFrom float64
}

// beforeRestart reports whether v is on the clock that a's rendition had before
// it restarted at a. False when a is no restart.
func (v pendingSegment) beforeRestart(a pendingSegment) bool {
	return nearer(v.start, a.restartedFrom, a.start)
}

// nearer reports whether t lies nearer to a than to b. False when any is NaN.
func nearer(t, a, b float64) bool { return math.Abs(t-a) < math.Abs(t-b) }

func (m *demuxMerger) droppedAudio() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.passthrough
}

// passVideoThrough stops joining: the video goes to the Sink as it is from now
// on, and the audio rendition is no longer read.
func (m *demuxMerger) passVideoThrough(reason string) error {
	m.passthrough = true
	m.stopAudio()
	m.logger.Warn("Recording the video rendition without its separate audio", "reason", reason)
	// The init sent last may declare the audio track, so the video's own goes
	// out even when it has not changed.
	var sent *trackInit
	sendInit := func(init *trackInit) error {
		if init == nil || init == sent {
			return nil
		}
		sent = init
		return m.sink.Init(Map{URI: init.mapURI}, init.body)
	}
	for _, v := range m.video {
		if err := sendInit(v.init); err != nil {
			return err
		}
		if err := m.sink.Segment(v.seg, v.body); err != nil {
			return err
		}
	}
	if err := sendInit(m.videoInit); err != nil {
		return err
	}
	m.video = nil
	m.audio = nil
	return nil
}

// timed places a segment on its track's decode clock. last is where the one
// ahead of it starts, and is moved on to this one.
func timed(seg Segment, body []byte, init *trackInit, last *float64) pendingSegment {
	nan := math.NaN()
	p := pendingSegment{seg: seg, body: body, init: init, start: nan, end: nan, restartedFrom: nan}
	if t, ok := fragmentStart(body); ok && init != nil && init.scale > 0 {
		p.start = float64(t) / float64(init.scale)
		p.end = p.start + seg.Duration
		if p.start < *last-clockSlack {
			p.restartedFrom = *last
		}
		*last = p.start
	}
	return p
}

func (m *demuxMerger) videoInitSeg(mp Map, body []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	if m.passthrough {
		return m.fail(m.sink.Init(mp, body))
	}
	m.videoInit = &trackInit{mapURI: mp.URI, body: body}
	if initHasSound(body) {
		return m.fail(m.passVideoThrough("the video rendition carries its own audio"))
	}
	scale, err := initTimescale(body)
	if err != nil {
		return m.fail(m.passVideoThrough(err.Error()))
	}
	m.videoInit.scale = scale
	return nil
}

func (m *demuxMerger) videoSegment(seg Segment, body []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	if m.passthrough {
		return m.fail(m.sink.Segment(seg, body))
	}
	switch {
	case !seg.IsFMP4:
		m.video = append(m.video, pendingSegment{seg: seg, body: body, init: m.videoInit})
		return m.fail(m.passVideoThrough("the video rendition is not fragmented MP4"))
	case seg.Key != nil:
		m.video = append(m.video, pendingSegment{seg: seg, body: body, init: m.videoInit})
		return m.fail(m.passVideoThrough("the video rendition is encrypted"))
	}
	m.video = append(m.video, timed(seg, body, m.videoInit, &m.videoAt))
	return m.fail(m.drain(false))
}

func (m *demuxMerger) audioInitSeg(_ Map, body []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil || m.passthrough {
		return m.err
	}
	scale, err := initTimescale(body)
	if err != nil {
		return m.fail(m.passVideoThrough("audio init: " + err.Error()))
	}
	m.audioInit = &trackInit{body: body, scale: scale}
	return nil
}

func (m *demuxMerger) audioSegment(seg Segment, body []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil || m.passthrough {
		return m.err
	}
	if !seg.IsFMP4 || seg.Key != nil {
		return m.fail(m.passVideoThrough("the audio rendition is not plain fragmented MP4"))
	}
	p := timed(seg, body, m.audioInit, &m.audioAt)
	m.audio = append(m.audio, p)
	if len(m.audio) > maxPendingAudio {
		m.audio = m.audio[1:]
	}
	if !math.IsNaN(p.restartedFrom) || p.end > m.audioEnd {
		m.audioEnd = p.end
	}
	return m.fail(m.drain(false))
}

// flush hands over every video segment still waiting, once both renditions
// have stopped.
func (m *demuxMerger) flush() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil || m.passthrough {
		return m.err
	}
	return m.fail(m.drain(true))
}

func (m *demuxMerger) fail(err error) error {
	if err != nil && m.err == nil {
		m.err = err
	}
	return err
}

// covered reports whether the audio playing during v has arrived.
func (m *demuxMerger) covered(v pendingSegment) bool {
	if m.audioInit == nil || math.IsNaN(v.end) {
		return false
	}
	if slices.ContainsFunc(m.audio, v.beforeRestart) {
		// The audio has started over: no more is coming for v.
		return true
	}
	// Audio of the clock v's rendition has left says nothing about v.
	return m.audioEnd >= v.end-audioSlack && !nearer(m.audioEnd, v.restartedFrom, v.start)
}

// audioHeld reports whether the next audio fragment is on a restarted clock
// that v, the next video segment, is not on yet. It is no restart when a later
// fragment is back on the old clock.
func (m *demuxMerger) audioHeld(v pendingSegment) bool {
	if len(m.audio) == 0 || !v.beforeRestart(m.audio[0]) {
		return false
	}
	return !slices.ContainsFunc(m.audio[1:], func(a pendingSegment) bool {
		return a.start >= m.audio[0].restartedFrom
	})
}

// drain hands the Sink every waiting video segment the audio has caught up
// with, joined with that audio. final hands over the rest regardless.
func (m *demuxMerger) drain(final bool) error {
	for len(m.video) > 0 && m.video[0].init != nil {
		v := m.video[0]
		if !final && !m.covered(v) && !math.IsNaN(v.end) && len(m.video) <= m.maxPending {
			return nil
		}

		// Audio left from a clock both renditions have restarted since: the
		// video it plays with never came. False when a is no restart, or v is
		// untimed.
		for i, a := range slices.Backward(m.audio) {
			if math.Abs(v.start-a.start) <= math.Abs(v.start-a.restartedFrom) {
				m.audio = m.audio[i:]
				break
			}
		}
		// Audio from before the first video segment: nothing to play it against.
		// An untimed segment compares false and is kept.
		for !m.started && len(m.audio) > 0 && m.audio[0].end <= v.start && !m.audioHeld(v) {
			m.audio = m.audio[1:]
		}

		// A joined segment goes out under one init, so the audio fragment next
		// in line decides which audio init that is.
		audioInit := m.audioInit
		if len(m.audio) > 0 {
			audioInit = m.audio[0].init
		}
		if m.audioHeld(v) && m.sentAudio != nil {
			audioInit = m.sentAudio
		}
		if v.init != m.sentVideo || audioInit != m.sentAudio {
			init, id := v.init.body, uint32(0)
			if audioInit != nil {
				merged, audioID, err := mergeInits(v.init.body, audioInit.body)
				if err != nil {
					return m.passVideoThrough("join inits: " + err.Error())
				}
				init, id = merged, audioID
			}
			if err := m.sink.Init(Map{URI: v.init.mapURI}, init); err != nil {
				return err
			}
			m.sentVideo, m.sentAudio, m.audioID = v.init, audioInit, id
		}

		body := v.body
		if m.audioID != 0 {
			body = append([]byte(nil), v.body...)
			for len(m.audio) > 0 && !m.audioHeld(v) {
				a := m.audio[0]
				if a.init != m.sentAudio {
					// It needs an init of its own: left for the next video
					// segment, which goes out under that one.
					break
				}
				if !math.IsNaN(a.start) && !math.IsNaN(v.end) && a.start >= v.end-audioSlack {
					break
				}
				m.audio = m.audio[1:]
				frag, err := retrackFragments(a.body, m.audioID)
				if err != nil {
					m.logger.Warn("Dropping an unreadable audio segment", "error", err, "segment_url", a.seg.URI)
					continue
				}
				body = append(body, frag...)
			}
		}
		if err := m.sink.Segment(v.seg, body); err != nil {
			return err
		}
		m.started = true
		m.video = m.video[1:]
	}
	return nil
}

// videoTrack and audioTrack are the Sinks the two renditions' ingests write to.
type videoTrack struct{ m *demuxMerger }

func (t videoTrack) Init(mp Map, body []byte) error       { return t.m.videoInitSeg(mp, body) }
func (t videoTrack) Segment(s Segment, body []byte) error { return t.m.videoSegment(s, body) }
func (t videoTrack) Finish(error) error                   { return nil }

type audioTrack struct{ m *demuxMerger }

func (t audioTrack) Init(mp Map, body []byte) error       { return t.m.audioInitSeg(mp, body) }
func (t audioTrack) Segment(s Segment, body []byte) error { return t.m.audioSegment(s, body) }
func (t audioTrack) Finish(error) error                   { return nil }
