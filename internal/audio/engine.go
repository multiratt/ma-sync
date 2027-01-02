package audio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"strings"
	"sync"
	"time"

	"ma-rocknix/internal/config"
	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/platform"
	"ma-rocknix/internal/rocknix"
	"ma-rocknix/internal/sendspin"
	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui/sdl2"
)

type PlayState string

const (
	StateStopped   PlayState = "stopped"
	StatePlaying   PlayState = "playing"
	StatePaused    PlayState = "paused"
	StateLoading   PlayState = "loading"
	StateBuffering PlayState = "buffering"
)

type Snapshot struct {
	State          PlayState
	Buffering      bool
	Seeking        bool
	Track          *store.Track
	Queue          []store.Track
	QueueIndex     int
	PositionS      int
	DurationS      int
	Source         string // "cloud" | "offline" | "sd_local" | "remote"
	Codec          string // "opus" | "flac" | "mp3" | "vorbis" | "wav"
	Volume         int
	Muted          bool
	Shuffle        bool
	RepeatMode     string // "off" | "all" | "one"
	ActivePlayer   string // "" = This Device
	PlayerName     string
	SleepTimerEnd  time.Time
	SendspinOnline bool
	SendspinEnc    bool
	LastError      string
}

type AudioSink interface {
	WritePCM(pcm48kStereoS16 []byte) error
	Clear()
	Pause(p bool)
	QueuedBytes() uint32
	Close()
}

type sdlAudioSink struct {
	lib *sdl2.Library
	dev uint32
}

const (
	pcmBytesPerSec     = OutputSampleRate * OutputChannels * 2
	prebufferBytes     = pcmBytesPerSec * 300 / 1000 // 300ms initial jitter pre-buffer
	seekPrebufferBytes = pcmBytesPerSec * 140 / 1000 // 140ms fast post-seek pre-buffer
	rebufferBytes      = pcmBytesPerSec * 200 / 1000 // 200ms re-buffer on underrun
	maxSDLQueueBytes   = pcmBytesPerSec * 600 / 1000 // 600ms cap in SDL for tight seek/pos latency
	chunkQueueCap      = 2048                        // >40s of 20ms Opus frames — zero dropped head frames
)

type queuedChunk struct {
	chunk sendspin.AudioChunk
	gen   uint64
}

func NewSDLAudioSink(lib *sdl2.Library) (AudioSink, error) {
	if lib == nil {
		return nil, fmt.Errorf("nil SDL library")
	}
	dev, _, err := lib.OpenAudioDevice(OutputSampleRate, OutputChannels, 4096)
	if err != nil {
		return nil, err
	}
	lib.PauseAudioDevice(dev, false)
	return &sdlAudioSink{lib: lib, dev: dev}, nil
}

func (s *sdlAudioSink) WritePCM(pcm []byte) error { return s.lib.QueueAudio(s.dev, pcm) }
func (s *sdlAudioSink) Clear()                    { s.lib.ClearQueuedAudio(s.dev) }
func (s *sdlAudioSink) Pause(p bool)              { s.lib.PauseAudioDevice(s.dev, p) }
func (s *sdlAudioSink) QueuedBytes() uint32       { return s.lib.GetQueuedAudioSize(s.dev) }
func (s *sdlAudioSink) Close()                    { s.lib.CloseAudioDevice(s.dev) }

// Engine coordinates local/offline file playback, Sendspin cloud streaming (+ Auto Cache-on-Play),
// and remote Music Assistant speaker control under one unified queue & state snapshot.
type Engine struct {
	cfg      *config.Config
	store    *store.Store
	maClient *ma.Client
	volCtrl  *rocknix.VolumeController

	mu          sync.Mutex
	sink        AudioSink
	ssClient    *sendspin.Client
	streamDec   *StreamDecoder
	cacheTee    *CacheTee
	localCancel context.CancelFunc
	localSeekTo int
	chunkCh     chan queuedChunk
	stopCh      chan struct{}
	closed      bool

	buffering       bool
	bufferedBytes   int
	bufferTarget    int
	trackGen        uint64
	streamGen       uint64
	partialClearGen uint64
	clearFromUS     int64
	hasClearFrom    bool
	userStopped     bool
	awaitingStream   bool
	expectingStream  bool
	autoplayOffID    string
	repeatOffIDs     map[string]bool
	pendingResumeSec int
	seeking          bool
	seekUntil       time.Time
	lastSeekAt      time.Time
	lastChunkAt     time.Time
	lastShownPosS   int
	seekBasePosS    int
	seekSeq         uint64
	lastVolSetAt    time.Time
	volSaveTimer    *time.Timer
	localSeekTimer  *time.Timer
	volCmdCh        chan volReq

	// Authoritative Sendspin metadata timeline anchor (roles/metadata/v1)
	metaPosMS            int64
	metaServerTSUS       int64
	metaLocalAt          time.Time
	metaSpeed            int
	metaValid            bool
	lastWrittenChunkTSUS int64
	hasWrittenChunkTS    bool

	// Authoritative MA WebSocket queue/player timeline anchor
	wsElapsedS  float64
	wsUpdatedAt time.Time
	wsState     string
	wsValid     bool

	// pendingSeek lock modelled after MA frontend PlayerTimeline.vue
	pendingSeekActive bool
	pendingSeekTarget int
	pendingSeekOrigin int
	pendingSeekUntil  time.Time

	state            PlayState
	queue            []store.Track
	queueIndex       int
	playOrder        []int
	orderPos         int
	posS             int
	durS             int
	source           string
	codec            string
	volume           int
	muted            bool
	curGain          float64
	shuffle          bool
	repeatMode       string
	activePlayer     string
	playerName       string
	sleepEnd         time.Time
	ssOnline         bool
	ssEnc            bool
	resolvedPlayerID string
	lastErr          string
	playedBytes      int64
	onlineChecker    func() bool
	onChanged        func()
	onTrackCached    func(uri, path string, size int64)
	onVolChanged     func(vol int, muted bool)
}

type volReq struct {
	setVol   bool
	vol      int
	setMute  bool
	muted    bool
	remoteID string
}

func NewEngine(cfg *config.Config, st *store.Store, maCli *ma.Client, onlineChecker func() bool) *Engine {
	vc := rocknix.NewVolumeController()
	initVol := cfg.Volume
	initMuted := cfg.Muted
	if cfg.ActivePlayerID == "" && vc.HasHardwareMixer() {
		if v, m, ok := vc.Get(); ok {
			initVol = v
			initMuted = m
			cfg.Volume = v
			cfg.Muted = m
			logging.Info("AUDIO", "synced initial OS volume=%d%% muted=%v backend=%s", v, m, vc.Backend())
		}
	}
	e := &Engine{
		cfg:           cfg,
		store:         st,
		maClient:      maCli,
		volCtrl:       vc,
		chunkCh:       make(chan queuedChunk, chunkQueueCap),
		stopCh:        make(chan struct{}),
		volCmdCh:      make(chan volReq, 32),
		localSeekTo:   -1,
		repeatOffIDs:  map[string]bool{},
		state:         StateStopped,
		queueIndex:    -1,
		orderPos:      -1,
		volume:        initVol,
		muted:         initMuted,
		curGain:       PerceptualVolumeGain(initVol, initMuted),
		shuffle:       cfg.Shuffle,
		repeatMode:    cfg.RepeatMode,
		activePlayer:  cfg.ActivePlayerID,
		playerName:    cfg.ActivePlayerName,
		onlineChecker: onlineChecker,
	}
	if e.playerName == "" {
		e.playerName = "This Device"
	}
	go e.audioWorkerLoop()
	go e.bufferWatchLoop()
	go e.volWorkerLoop()
	go e.osVolumeWatchLoop()
	go e.sleepWatchLoop()
	return e
}

func (e *Engine) UsesRocknixVolume() bool {
	return e.volCtrl != nil && e.volCtrl.UsesRocknix()
}

func (e *Engine) SetVolumeChangedCallback(fn func(vol int, muted bool)) {
	e.mu.Lock()
	e.onVolChanged = fn
	e.mu.Unlock()
}

func (e *Engine) drainChunkCh() {
	for {
		select {
		case <-e.chunkCh:
		default:
			return
		}
	}
}

func (e *Engine) SetSink(s AudioSink) {
	e.mu.Lock()
	if e.sink != nil {
		e.sink.Close()
	}
	e.sink = s
	e.mu.Unlock()
}

func (e *Engine) SetCallbacks(onChanged func(), onCached func(uri, path string, size int64)) {
	e.mu.Lock()
	e.onChanged = onChanged
	e.onTrackCached = onCached
	e.mu.Unlock()
}

func (e *Engine) notify() {
	e.mu.Lock()
	fn := e.onChanged
	e.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (e *Engine) isOnline() bool {
	if e.onlineChecker != nil {
		return e.onlineChecker()
	}
	return false
}

func (e *Engine) confirmPendingSeekLocked(reportedSec int) {
	if !e.pendingSeekActive {
		return
	}
	diff := reportedSec - e.pendingSeekTarget
	dir := 0
	if e.pendingSeekTarget > e.pendingSeekOrigin {
		dir = 1
	} else if e.pendingSeekTarget < e.pendingSeekOrigin {
		dir = -1
	}
	absDiff := diff
	if absDiff < 0 {
		absDiff = -absDiff
	}
	if absDiff <= 2 || (dir > 0 && diff >= 0) || (dir < 0 && diff <= 0) {
		e.pendingSeekActive = false
		e.seeking = false
		e.lastShownPosS = reportedSec
	}
}

func (e *Engine) computeLivePosLocked() int {
	if e.state == StateLoading {
		return e.posS
	}
	if e.pendingSeekActive {
		if time.Now().Before(e.pendingSeekUntil) {
			return e.pendingSeekTarget
		}
		e.pendingSeekActive = false
		e.seeking = false
	}
	if e.seeking {
		return e.posS
	}
	clampDur := func(p int) int {
		if p < 0 {
			p = 0
		}
		if e.durS > 0 && p > e.durS {
			p = e.durS
		}
		return p
	}
	if e.source == "remote" {
		if e.wsValid {
			p := e.wsElapsedS
			if e.wsState == "playing" {
				p += time.Since(e.wsUpdatedAt).Seconds()
			}
			pos := clampDur(int(p))
			e.lastShownPosS = pos
			return pos
		}
		return e.posS
	}
	if e.source == "cloud" {
		queued := int64(0)
		queuedMS := int64(0)
		if e.sink != nil {
			queued = int64(e.sink.QueuedBytes())
			queuedMS = queued * 1000 / int64(pcmBytesPerSec)
		}
		// Live Radio stream (duration == 0): report elapsed playback without clamping to 0.
		if e.durS == 0 {
			played := e.playedBytes - queued
			if played < 0 {
				played = 0
			}
			p := e.seekBasePosS + int(played/pcmBytesPerSec)
			if e.state == StatePlaying && p < e.lastShownPosS {
				p = e.lastShownPosS
			}
			e.lastShownPosS = p
			return p
		}
		// Priority 1: Sample-accurate Chunk-Timestamp Lock (both timestamps in server clock domain!).
		if e.metaValid && e.metaServerTSUS > 0 && e.hasWrittenChunkTS && e.lastWrittenChunkTSUS > 0 {
			speed := e.metaSpeed
			if speed <= 0 {
				speed = 1000
			}
			deltaUS := e.lastWrittenChunkTSUS - e.metaServerTSUS
			calcMS := e.metaPosMS + (deltaUS*int64(speed))/1_000_000 - queuedMS
			if calcMS < 0 {
				calcMS = 0
			}
			p := clampDur(int(calcMS / 1000))
			if e.state == StatePlaying && p < e.lastShownPosS && (e.lastShownPosS-p) <= 2 {
				p = e.lastShownPosS
			}
			e.lastShownPosS = p
			return p
		}
		// Priority 2: Authoritative Sendspin metadata progress extrapolated via TimeFilter.
		if e.metaValid {
			var calcMS int64
			speed := e.metaSpeed
			if e.state != StatePlaying {
				speed = 0
			}
			if e.ssClient != nil && e.metaServerTSUS > 0 {
				if serverNow, ok := e.ssClient.ServerNowUS(); ok {
					deltaUS := serverNow - e.metaServerTSUS
					if deltaUS < 0 {
						deltaUS = 0
					}
					calcMS = e.metaPosMS + (deltaUS*int64(speed))/1_000_000
				} else {
					calcMS = e.metaPosMS + (time.Since(e.metaLocalAt).Milliseconds()*int64(speed))/1000
				}
			} else {
				calcMS = e.metaPosMS + (time.Since(e.metaLocalAt).Milliseconds()*int64(speed))/1000
			}
			calcMS -= queuedMS
			if calcMS < 0 {
				calcMS = 0
			}
			p := clampDur(int(calcMS / 1000))
			if e.state == StatePlaying && p < e.lastShownPosS && (e.lastShownPosS-p) <= 2 {
				p = e.lastShownPosS
			}
			e.lastShownPosS = p
			return p
		}
		// Priority 3: MA WebSocket queue_time_updated / queue_updated.
		if e.wsValid {
			pF := e.wsElapsedS
			if e.state == StatePlaying && e.wsState == "playing" {
				pF += time.Since(e.wsUpdatedAt).Seconds()
			}
			pF -= float64(queuedMS) / 1000.0
			if pF < 0 {
				pF = 0
			}
			p := clampDur(int(pF))
			if e.state == StatePlaying && p < e.lastShownPosS && (e.lastShownPosS-p) <= 2 {
				p = e.lastShownPosS
			}
			e.lastShownPosS = p
			return p
		}
	}
	if e.source == "cloud" || e.source == "offline" || e.source == "sd_local" {
		queued := int64(0)
		if e.sink != nil {
			queued = int64(e.sink.QueuedBytes())
		}
		played := e.playedBytes - queued
		if played < 0 {
			played = 0
		}
		p := clampDur(e.seekBasePosS + int(played/pcmBytesPerSec))
		// Never jitter backward during normal playback.
		if e.state == StatePlaying && p < e.lastShownPosS && (e.lastShownPosS-p) <= 5 {
			p = e.lastShownPosS
		}
		e.lastShownPosS = p
		return p
	}
	return e.posS
}

// HandleMAEvent ingests real-time Music Assistant /ws events (queue_time_updated,
// queue_updated, player_updated) for accurate progress & remote player state.
func (e *Engine) HandleMAEvent(ev ma.Event) {
	qid := e.currentCloudQueueID()
	if qid == "" || ev.ObjectID == "" || ev.ObjectID != qid {
		return
	}
	changed := false
	e.mu.Lock()
	switch ev.Event {
	case "queue_time_updated":
		var elapsed float64
		ok := false
		if len(ev.RawData) > 0 {
			if err := json.Unmarshal(ev.RawData, &elapsed); err == nil {
				ok = true
			}
		}
		if !ok && ev.Data != nil {
			if v, exists := ev.Data["elapsed_time"]; exists {
				if f, fok := v.(float64); fok {
					elapsed = f
					ok = true
				}
			}
		}
		if ok && elapsed >= 0 {
			e.wsElapsedS = elapsed
			e.wsUpdatedAt = time.Now()
			if e.wsState == "" && (e.state == StatePlaying || e.state == StateBuffering) {
				e.wsState = "playing"
			}
			e.wsValid = true
			e.confirmPendingSeekLocked(int(elapsed))
			changed = true
		}
	case "queue_updated", "player_updated":
		if ev.Data != nil {
			if st, ok := ev.Data["state"].(string); ok && st != "" {
				e.wsState = st
				if e.source == "remote" {
					switch st {
					case "playing":
						e.state = StatePlaying
					case "paused":
						e.state = StatePaused
					case "idle", "stopped":
						e.state = StateStopped
					}
				}
				changed = true
			} else if pst, ok := ev.Data["playback_state"].(string); ok && pst != "" {
				e.wsState = pst
				changed = true
			}
			if et, ok := ev.Data["elapsed_time"].(float64); ok && et >= 0 {
				e.wsElapsedS = et
				e.wsUpdatedAt = time.Now()
				e.wsValid = true
				e.confirmPendingSeekLocked(int(et))
				changed = true
			}
			if ci, ok := ev.Data["current_item"].(map[string]any); ok {
				if dur, ok := ci["duration"].(float64); ok && dur > 0 {
					e.durS = int(dur + 0.5)
					changed = true
				}
			}
		}
	}
	e.mu.Unlock()
	if changed {
		e.notify()
	}
}

func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.seeking && time.Now().After(e.seekUntil) {
		e.seeking = false
	}
	var tr *store.Track
	if e.queueIndex >= 0 && e.queueIndex < len(e.queue) {
		cp := e.queue[e.queueIndex]
		tr = &cp
	}
	qCopy := make([]store.Track, len(e.queue))
	copy(qCopy, e.queue)
	return Snapshot{
		State:          e.state,
		Buffering:      e.buffering,
		Seeking:        e.seeking,
		Track:          tr,
		Queue:          qCopy,
		QueueIndex:     e.queueIndex,
		PositionS:      e.computeLivePosLocked(),
		DurationS:      e.durS,
		Source:         e.source,
		Codec:          e.codec,
		Volume:         e.volume,
		Muted:          e.muted,
		Shuffle:        e.shuffle,
		RepeatMode:     e.repeatMode,
		ActivePlayer:   e.activePlayer,
		PlayerName:     e.playerName,
		SleepTimerEnd:  e.sleepEnd,
		SendspinOnline: e.ssOnline,
		SendspinEnc:    e.ssEnc,
		LastError:      e.lastErr,
	}
}

func (e *Engine) EnsureSendspin(ctx context.Context) error {
	e.mu.Lock()
	if e.ssClient != nil && e.ssClient.IsConnected() {
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()

	if !e.cfg.IsConfigured() {
		return fmt.Errorf("not connected to Music Assistant")
	}
	priv, pub, err := e.cfg.IdentityKeyBytes()
	if err != nil {
		return err
	}
	psk, err := e.cfg.PairingPSKBytes()
	if err != nil {
		return err
	}

	prof := platform.DetectForApp(e.cfg.AppDir())
	cli := sendspin.NewClient(sendspin.Config{
		ServerURL:    e.cfg.ServerURL,
		Token:        e.cfg.Token,
		SkipTLS:      e.cfg.InsecureSkipVerify,
		ClientID:     e.cfg.ClientID,
		IdentityPriv: priv,
		IdentityPub:  pub,
		PairingPSK:   psk,
		LongTermPSKs: e.cfg.LongTermPSKs,
		Name:         e.cfg.DeviceName,
		ProductName:  "MA-Sync " + prof.DisplayName,
		Quality:      e.cfg.StreamQuality,
		Volume:       e.cfg.Volume,
		Muted:        e.cfg.Muted,
		Callbacks: sendspin.Callbacks{
			OnConnected: func(enc bool, _ string) {
				e.mu.Lock()
				e.ssOnline = true
				e.ssEnc = enc
				e.mu.Unlock()
				logging.Info("SENDSPIN", "connected (encrypted=%v)", enc)
				e.notify()
			},
			OnDisconnected: func(err error) {
				e.mu.Lock()
				e.ssOnline = false
				e.resolvedPlayerID = ""
				if e.cacheTee != nil {
					e.cacheTee.Abort()
					e.cacheTee = nil
				}
				e.mu.Unlock()
				if err != nil {
					logging.Warn("SENDSPIN", "disconnected: %v", err)
				}
				e.notify()
			},
			OnStreamStart:  e.handleStreamStart,
			OnStreamClear:  e.handleStreamClear,
			OnStreamEnd:    e.handleStreamEnd,
			OnAudioChunk:   e.handleAudioChunk,
			OnMetadata:     e.handleSendspinMeta,
			OnGroupUpdate:  e.handleGroupUpdate,
			OnSetVolume:    func(v int) { e.SetVolume(v) },
			OnSetMute:      func(m bool) { e.SetMuted(m) },
		},
	})
	if err := cli.Connect(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	if e.ssClient != nil {
		e.ssClient.Close()
	}
	e.ssClient = cli
	e.mu.Unlock()
	return nil
}

func (e *Engine) handleStreamStart(fmtInfo sendspin.AudioFormat) {
	e.mu.Lock()
	src := e.source
	st := e.state
	exp := e.expectingStream
	seeking := e.seeking
	var tr store.Track
	hasTr := e.queueIndex >= 0 && e.queueIndex < len(e.queue)
	if hasTr {
		tr = e.queue[e.queueIndex]
	}
	e.mu.Unlock()
	if src != "cloud" || st == StateStopped || (!exp && !seeking) {
		logging.Debug("AUDIO", "ignoring unexpected stream/start (src=%s state=%s expecting=%v seeking=%v)", src, st, exp, seeking)
		return
	}

	dec, err := NewStreamDecoder(fmtInfo.Codec, fmtInfo.SampleRate, fmtInfo.Channels, fmtInfo.BitDepth, fmtInfo.CodecHeader)
	if err != nil {
		logging.Error("AUDIO", "stream decoder init failed (%s %dHz %dch): %v", fmtInfo.Codec, fmtInfo.SampleRate, fmtInfo.Channels, err)
		e.mu.Lock()
		e.lastErr = err.Error()
		e.mu.Unlock()
		return
	}
	logging.Info("AUDIO", "stream started codec=%s rate=%d ch=%d bits=%d (prebuffer %dms)",
		fmtInfo.Codec, fmtInfo.SampleRate, fmtInfo.Channels, fmtInfo.BitDepth, prebufferBytes*1000/pcmBytesPerSec)

	e.drainChunkCh()
	e.mu.Lock()
	if e.cacheTee != nil {
		e.cacheTee.Abort()
		e.cacheTee = nil
	}
	e.streamDec = dec
	e.codec = fmtInfo.Codec
	e.streamGen++
	e.hasClearFrom = false
	e.hasWrittenChunkTS = false
	e.lastWrittenChunkTSUS = 0
	e.playedBytes = 0
	e.awaitingStream = false
	e.userStopped = false
	e.seeking = false
	e.buffering = true
	e.bufferedBytes = 0
	e.bufferTarget = prebufferBytes
	if seeking {
		e.bufferTarget = seekPrebufferBytes
	}
	e.lastChunkAt = time.Now()
	if e.state != StatePaused && e.source == "cloud" {
		e.state = StateBuffering
	}
	if e.source == "cloud" && e.cfg.AutoCacheOnPlay && hasTr && !seeking && tr.DurationS > 0 {
		if !tr.IsLocal && (fmtInfo.Codec == "opus" || fmtInfo.Codec == "flac") {
			if tee, terr := NewCacheTeeWithDuration(e.cfg.TracksCacheDir(), tr.URI, fmtInfo.Codec, fmtInfo.SampleRate, fmtInfo.Channels, fmtInfo.CodecHeader, tr.DurationS); terr == nil {
				e.cacheTee = tee
			}
		}
	}
	sink := e.sink
	e.mu.Unlock()
	if sink != nil {
		sink.Clear()
		sink.Pause(true)
	}
	e.notify()
}

func (e *Engine) initStreamDecoderLocked(fmtInfo sendspin.AudioFormat, startCache bool) error {
	if fmtInfo.Codec == "" {
		return fmt.Errorf("empty stream codec")
	}
	dec, err := NewStreamDecoder(fmtInfo.Codec, fmtInfo.SampleRate, fmtInfo.Channels, fmtInfo.BitDepth, fmtInfo.CodecHeader)
	if err != nil {
		return err
	}
	e.streamDec = dec
	e.codec = fmtInfo.Codec
	if startCache && e.source == "cloud" && e.cfg != nil && e.cfg.AutoCacheOnPlay && !e.seeking && e.cacheTee == nil && e.queueIndex >= 0 && e.queueIndex < len(e.queue) {
		tr := e.queue[e.queueIndex]
		if !tr.IsLocal && tr.DurationS > 0 && (fmtInfo.Codec == "opus" || fmtInfo.Codec == "flac") {
			if tee, terr := NewCacheTeeWithDuration(e.cfg.TracksCacheDir(), tr.URI, fmtInfo.Codec, fmtInfo.SampleRate, fmtInfo.Channels, fmtInfo.CodecHeader, tr.DurationS); terr == nil {
				e.cacheTee = tee
			}
		}
	}
	return nil
}

func (e *Engine) handleStreamClear(fromTS int64, hasFrom bool) {
	if hasFrom {
		e.mu.Lock()
		ss := e.ssClient
		wasAwaiting := e.awaitingStream
		expecting := e.expectingStream
		src := e.source
		if wasAwaiting && expecting && src == "cloud" {
			if e.cacheTee != nil {
				e.cacheTee.Abort()
				e.cacheTee = nil
			}
			e.streamGen++
			e.hasClearFrom = false
			e.hasWrittenChunkTS = false
			e.lastWrittenChunkTSUS = 0
			e.awaitingStream = false
			e.playedBytes = 0
			e.buffering = true
			e.bufferedBytes = 0
			e.bufferTarget = seekPrebufferBytes
			e.lastChunkAt = time.Now()
			if e.state != StatePaused {
				e.state = StateBuffering
			}
			if e.streamDec == nil && ss != nil {
				if af := ss.ActiveFormat(); af.Codec != "" {
					if derr := e.initStreamDecoderLocked(af, true); derr != nil {
						logging.Error("AUDIO", "stream/clear(from=%d) decoder init failed: %v", fromTS, derr)
					}
				}
			}
			sink := e.sink
			e.mu.Unlock()
			e.drainChunkCh()
			if sink != nil {
				sink.Clear()
				sink.Pause(true)
			}
			logging.Info("AUDIO", "stream/clear(from=%d) during track switch -> ready for new track", fromTS)
			e.notify()
			return
		}
		prevGen := e.streamGen
		e.streamGen++
		e.partialClearGen = prevGen
		e.clearFromUS = fromTS
		e.hasClearFrom = true
		e.mu.Unlock()
		logging.Debug("AUDIO", "stream/clear from_timestamp=%d (drop prevGen=%d >= %d)", fromTS, prevGen, fromTS)
		return
	}
	e.drainChunkCh()
	e.mu.Lock()
	if e.cacheTee != nil {
		e.cacheTee.Abort()
		e.cacheTee = nil
	}
	ss := e.ssClient
	wasAwaiting := e.awaitingStream
	expecting := e.expectingStream
	seeking := e.seeking
	src := e.source
	e.streamGen++
	e.hasClearFrom = false
	e.hasWrittenChunkTS = false
	e.lastWrittenChunkTSUS = 0
	e.playedBytes = 0
	e.seeking = false
	e.buffering = true
	e.bufferedBytes = 0
	e.bufferTarget = seekPrebufferBytes
	e.lastChunkAt = time.Now()
	if src == "cloud" && (wasAwaiting || expecting) {
		e.awaitingStream = false
		if ss != nil {
			if af := ss.ActiveFormat(); af.Codec != "" {
				if derr := e.initStreamDecoderLocked(af, wasAwaiting && !seeking); derr != nil {
					logging.Error("AUDIO", "stream/clear decoder init failed: %v", derr)
				}
			}
		}
	}
	if e.state != StatePaused && src == "cloud" {
		e.state = StateBuffering
	}
	base := e.seekBasePosS
	sink := e.sink
	e.mu.Unlock()
	if sink != nil {
		sink.Clear()
		sink.Pause(true)
	}
	logging.Debug("AUDIO", "stream/clear (full) -> reset buffer (seekBase=%ds target=%dms awaiting=%v)", base, seekPrebufferBytes*1000/pcmBytesPerSec, wasAwaiting)
	e.notify()
}

func (e *Engine) handleStreamEnd() {
	e.mu.Lock()
	tee := e.cacheTee
	e.cacheTee = nil
	onCached := e.onTrackCached
	wasBuffering := e.buffering
	gen := e.trackGen
	src := e.source
	paused := e.state == StatePaused
	naturalEnd := src == "cloud" && !e.userStopped && !paused && !e.seeking && !e.pendingSeekActive && !e.awaitingStream && e.queueIndex >= 0
	e.buffering = false
	e.seeking = false
	e.expectingStream = false
	e.hasClearFrom = false
	if wasBuffering && !paused && src == "cloud" {
		e.state = StatePlaying
	}
	sink := e.sink
	e.mu.Unlock()
	if wasBuffering && sink != nil && !paused {
		sink.Pause(false)
	}
	if tee != nil {
		path, sz, ok, err := tee.Finalize()
		if err == nil && ok {
			uri := tee.TrackURI()
			skipSave := false
			if e.store != nil {
				if existing, gerr := e.store.GetLocalTrack(uri); gerr == nil && existing != nil && existing.SizeBytes > 0 && sz*110/100 < existing.SizeBytes {
					skipSave = true
					logging.Warn("AUDIO", "skipping smaller local_tracks overwrite for %s (%d < %d)", uri, sz, existing.SizeBytes)
				}
			}
			if !skipSave {
				_ = e.store.UpsertLocalTrack(store.LocalTrack{
					URI:        uri,
					FilePath:   path,
					Codec:      tee.Codec(),
					SampleRate: OutputSampleRate,
					Channels:   OutputChannels,
					SizeBytes:  sz,
					Source:     "ma_cache",
				})
				if e.cfg.MaxCacheMB > 0 {
					_, _, _ = e.store.EvictUnpinnedCache(int64(e.cfg.MaxCacheMB) * 1024 * 1024)
				}
				logging.Info("AUDIO", "auto-cached track %s -> %s (%d bytes)", uri, path, sz)
				if onCached != nil {
					onCached(uri, path, sz)
				}
			}
		}
	}
	if naturalEnd {
		go func() {
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				e.mu.Lock()
				same := e.trackGen == gen && e.source == "cloud" && e.state != StatePaused && !e.userStopped && !e.expectingStream
				s := e.sink
				e.mu.Unlock()
				if !same {
					return
				}
				if s == nil || s.QueuedBytes() == 0 {
					e.advanceOnTrackEnd()
					return
				}
				time.Sleep(40 * time.Millisecond)
			}
		}()
	}
	e.notify()
}

func (e *Engine) handleAudioChunk(ch sendspin.AudioChunk) {
	e.mu.Lock()
	qc := queuedChunk{chunk: ch, gen: e.streamGen}
	e.mu.Unlock()
	// Never drop head frames (causes speed-up stutter during initial burst and corrupts cache).
	select {
	case e.chunkCh <- qc:
	case <-e.stopCh:
	}
}

func (e *Engine) audioWorkerLoop() {
	for {
		select {
		case <-e.stopCh:
			return
		case qc := <-e.chunkCh:
			e.processAudioChunk(qc)
		}
	}
}

func (e *Engine) processAudioChunk(qc queuedChunk) {
	ch := qc.chunk
	e.mu.Lock()
	if e.hasClearFrom && qc.gen == e.partialClearGen {
		if ch.TimestampUS >= e.clearFromUS {
			e.mu.Unlock()
			return
		}
	} else if qc.gen != e.streamGen {
		e.mu.Unlock()
		return
	}
	dec := e.streamDec
	sink := e.sink
	tee := e.cacheTee
	paused := e.state == StatePaused
	playing := e.state == StatePlaying
	awaiting := e.awaitingStream
	seeking := e.seeking && time.Now().Before(e.seekUntil)
	if e.seeking && !seeking {
		e.seeking = false
	}
	muted := e.muted
	vol := e.volume
	startGain := e.curGain
	source := e.source
	hwMixer := e.volCtrl != nil && e.volCtrl.HasHardwareMixer() && e.activePlayer == ""
	curGen := e.streamGen
	e.mu.Unlock()

	if source != "cloud" || paused || awaiting || seeking {
		return
	}
	// Lazy decoder safety net if chunks arrive on a reused active stream without stream/start.
	if dec == nil {
		if ch.Format.Codec == "" {
			return
		}
		newDec, derr := NewStreamDecoder(ch.Format.Codec, ch.Format.SampleRate, ch.Format.Channels, ch.Format.BitDepth, ch.Format.CodecHeader)
		if derr != nil {
			logging.Error("AUDIO", "lazy stream decoder init failed (%s): %v", ch.Format.Codec, derr)
			return
		}
		e.mu.Lock()
		if e.streamGen != curGen || e.source != "cloud" || e.awaitingStream {
			e.mu.Unlock()
			return
		}
		if e.streamDec == nil {
			e.streamDec = newDec
			e.codec = ch.Format.Codec
			dec = newDec
			logging.Info("AUDIO", "lazy-initialized decoder codec=%s rate=%d ch=%d", ch.Format.Codec, ch.Format.SampleRate, ch.Format.Channels)
			if e.cacheTee == nil && e.cfg != nil && e.cfg.AutoCacheOnPlay && !e.seeking && e.queueIndex >= 0 && e.queueIndex < len(e.queue) {
				tr := e.queue[e.queueIndex]
				if !tr.IsLocal && tr.DurationS > 0 && (ch.Format.Codec == "opus" || ch.Format.Codec == "flac") {
					if ct, cerr := NewCacheTeeWithDuration(e.cfg.TracksCacheDir(), tr.URI, ch.Format.Codec, ch.Format.SampleRate, ch.Format.Channels, ch.Format.CodecHeader, tr.DurationS); cerr == nil {
						e.cacheTee = ct
						tee = ct
					}
				}
			}
		} else {
			dec = e.streamDec
			tee = e.cacheTee
		}
		e.mu.Unlock()
	}
	if tee != nil {
		_ = tee.WriteChunk(ch.Data)
	}
	pcm, err := dec.DecodeChunk(ch.Data)
	if err != nil || len(pcm) == 0 {
		return
	}
	if tee != nil {
		tee.AddDecodedSamples(uint64(len(pcm) / 4))
	}

	endGain := startGain
	if hwMixer && !muted {
		endGain = 1.0
	} else {
		targetGain := PerceptualVolumeGain(vol, muted)
		endGain = ApplyGainS16LE(pcm, startGain, targetGain)
	}

	if sink != nil {
		// Keep SDL's internal queue bounded (~600ms) so stream/clear & seek respond immediately.
		for sink.QueuedBytes() > uint32(maxSDLQueueBytes) {
			time.Sleep(15 * time.Millisecond)
			e.mu.Lock()
			abort := e.streamGen != curGen || e.state == StatePaused || e.state == StateStopped || e.source != "cloud"
			e.mu.Unlock()
			if abort {
				return
			}
		}

		e.mu.Lock()
		if e.streamGen != curGen {
			e.mu.Unlock()
			return
		}
		isBuffering := e.buffering
		playedBefore := e.playedBytes
		e.mu.Unlock()

		if !isBuffering && playing && playedBefore > int64(pcmBytesPerSec) && sink.QueuedBytes() == 0 {
			sink.Pause(true)
			e.mu.Lock()
			e.buffering = true
			e.bufferedBytes = 0
			e.bufferTarget = rebufferBytes
			if e.state != StatePaused {
				e.state = StateBuffering
			}
			e.mu.Unlock()
			logging.Warn("AUDIO", "buffer underrun -> rebuffering %dms", rebufferBytes*1000/pcmBytesPerSec)
			e.notify()
		}
		_ = sink.WritePCM(pcm)
	}

	e.mu.Lock()
	e.curGain = endGain
	e.playedBytes += int64(len(pcm))
	if ch.TimestampUS > 0 {
		e.lastWrittenChunkTSUS = ch.TimestampUS
		e.hasWrittenChunkTS = true
	}
	e.lastChunkAt = time.Now()
	e.posS = e.computeLivePosLocked()

	unpause := false
	bufMS := 0
	if e.buffering {
		e.bufferedBytes += len(pcm)
		queued := e.bufferedBytes
		if sink != nil {
			if q := int(sink.QueuedBytes()); q > queued {
				queued = q
			}
		}
		if queued >= e.bufferTarget {
			e.buffering = false
			if e.state != StatePaused {
				e.state = StatePlaying
				unpause = true
			}
			bufMS = queued * 1000 / pcmBytesPerSec
		}
	}
	e.mu.Unlock()

	if unpause && sink != nil {
		sink.Pause(false)
		logging.Debug("AUDIO", "prebuffer ready (%dms)", bufMS)
		e.notify()
	}
}

func (e *Engine) handleSendspinMeta(m sendspin.Metadata) {
	e.mu.Lock()
	if m.TrackDurS > 0 {
		e.durS = m.TrackDurS
	} else if m.TrackDurMS > 0 {
		e.durS = int((m.TrackDurMS + 500) / 1000)
	}
	if m.HasProgress && e.source == "cloud" && !e.awaitingStream {
		e.metaPosMS = m.TrackPosMS
		e.metaServerTSUS = m.TimestampUS
		e.metaLocalAt = time.Now()
		e.metaSpeed = m.PlaybackSpeed
		e.metaValid = true
		e.confirmPendingSeekLocked(int(m.TrackPosMS / 1000))
	}
	e.mu.Unlock()
	e.notify()
}

func (e *Engine) bufferWatchLoop() {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-e.stopCh:
			return
		case <-t.C:
			unpause := false
			clearSeek := false
			var sink AudioSink
			var queued uint32
			e.mu.Lock()
			sink = e.sink
			if sink != nil {
				queued = sink.QueuedBytes()
			}
			if e.source == "cloud" && e.state == StateBuffering && e.buffering && queued > 0 &&
				((e.bufferTarget > 0 && queued >= uint32(e.bufferTarget)) || (!e.lastChunkAt.IsZero() && time.Since(e.lastChunkAt) > 400*time.Millisecond)) {
				e.buffering = false
				e.state = StatePlaying
				unpause = true
			}
			if e.seeking && time.Now().After(e.seekUntil) {
				e.seeking = false
				clearSeek = true
				if e.source == "cloud" && e.buffering && queued > 0 && e.state != StatePaused {
					e.buffering = false
					e.state = StatePlaying
					unpause = true
				}
			}
			e.mu.Unlock()
			if unpause && sink != nil {
				sink.Pause(false)
				logging.Info("AUDIO", "buffer watchdog -> auto-unpause (%d bytes queued)", queued)
				e.notify()
			} else if clearSeek {
				e.notify()
			}
		}
	}
}

func (e *Engine) handleGroupUpdate(playbackState, _ string) {
	e.mu.Lock()
	if e.source == "cloud" && !e.awaitingStream && !e.seeking {
		if playbackState == "playing" {
			if e.buffering {
				e.state = StateBuffering
			} else {
				e.state = StatePlaying
			}
		} else if e.state == StatePlaying {
			e.state = StatePaused
		}
	}
	e.mu.Unlock()
	e.notify()
}

func (e *Engine) haltCurrentPlaybackLocked(abortTee bool) (prevSource string, newGen uint64) {
	e.mu.Lock()
	prevSource = e.source
	e.trackGen++
	newGen = e.trackGen
	cancel := e.localCancel
	e.localCancel = nil
	tee := e.cacheTee
	if abortTee {
		e.cacheTee = nil
	}
	e.streamDec = nil
	e.streamGen++
	e.hasClearFrom = false
	e.hasWrittenChunkTS = false
	e.lastWrittenChunkTSUS = 0
	e.metaValid = false
	e.wsValid = false
	e.pendingSeekActive = false
	e.awaitingStream = true
	e.expectingStream = false
	e.buffering = false
	e.bufferedBytes = 0
	e.seeking = false
	e.playedBytes = 0
	e.lastShownPosS = 0
	e.localSeekTo = -1
	if e.localSeekTimer != nil {
		e.localSeekTimer.Stop()
		e.localSeekTimer = nil
	}
	sink := e.sink
	e.mu.Unlock()

	e.drainChunkCh()
	if cancel != nil {
		cancel()
	}
	if abortTee && tee != nil {
		tee.Abort()
	}
	if sink != nil {
		sink.Clear()
		sink.Pause(true)
	}
	return prevSource, newGen
}

func (e *Engine) stopCloudQueueAsync() {
	qid := e.currentCloudQueueID()
	if qid == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = e.maClient.QueueStop(ctx, qid)
	}()
}

// PlayQueue starts playback of tracks starting at startIndex.
func (e *Engine) PlayQueue(tracks []store.Track, startIndex int) {
	if len(tracks) == 0 {
		return
	}
	if startIndex < 0 || startIndex >= len(tracks) {
		startIndex = 0
	}
	e.haltCurrentPlaybackLocked(true)
	e.mu.Lock()
	e.queue = make([]store.Track, len(tracks))
	copy(e.queue, tracks)
	e.queueIndex = startIndex
	e.rebuildPlayOrderLocked(true)
	e.lastErr = ""
	e.mu.Unlock()
	e.startCurrentTrack()
}

func (e *Engine) AppendToQueue(tracks ...store.Track) {
	e.mu.Lock()
	base := len(e.queue)
	e.queue = append(e.queue, tracks...)
	if len(e.playOrder) == base {
		for i := range tracks {
			e.playOrder = append(e.playOrder, base+i)
		}
	} else {
		e.rebuildPlayOrderLocked(true)
	}
	e.mu.Unlock()
	e.notify()
}

func (e *Engine) startCurrentTrack() {
	e.startCurrentTrackAt(0)
}

func (e *Engine) startCurrentTrackAt(resumeSec int) {
	prevSrc, gen := e.haltCurrentPlaybackLocked(true)
	e.mu.Lock()
	if e.queueIndex < 0 || e.queueIndex >= len(e.queue) {
		e.state = StateStopped
		e.mu.Unlock()
		e.notify()
		return
	}
	tr := e.queue[e.queueIndex]
	activePlayer := e.activePlayer
	e.state = StateLoading
	e.posS = resumeSec
	e.lastShownPosS = resumeSec
	e.seekBasePosS = resumeSec
	e.playedBytes = 0
	e.localSeekTo = -1
	e.pendingResumeSec = 0
	if resumeSec > 2 && tr.DurationS > 0 {
		e.pendingResumeSec = resumeSec
	}
	e.durS = tr.DurationS
	e.lastErr = ""
	e.mu.Unlock()
	e.notify()

	// Check local copy first (Offline-first: zero data usage if cached or on SD card!).
	if activePlayer == "" && e.store != nil {
		if lt, err := e.store.GetLocalTrack(tr.URI); err == nil && lt != nil {
			if _, serr := os.Stat(lt.FilePath); serr == nil {
				if prevSrc == "cloud" && e.isOnline() {
					e.stopCloudQueueAsync()
				}
				e.startLocalFile(tr, lt, gen)
				return
			}
		}
	}

	// Remote MA player or Cloud Sendspin streaming.
	if !e.isOnline() {
		e.mu.Lock()
		e.state = StateStopped
		e.lastErr = "Offline: track not cached locally"
		e.mu.Unlock()
		e.notify()
		return
	}
	go e.startCloudTrack(tr, activePlayer, gen)
}

func (e *Engine) startLocalFile(tr store.Track, lt *store.LocalTrack, gen uint64) {
	ctx, cancel := context.WithCancel(context.Background())

	e.mu.Lock()
	if e.trackGen != gen {
		e.mu.Unlock()
		cancel()
		return
	}
	e.localCancel = cancel
	e.source = "offline"
	if lt.Source == "sd_local" {
		e.source = "sd_local"
	}
	e.codec = lt.Codec
	e.state = StatePlaying
	e.awaitingStream = false
	resumeSeek := e.pendingResumeSec
	e.pendingResumeSec = 0
	e.posS = resumeSeek
	e.seekBasePosS = 0
	e.playedBytes = 0
	if resumeSeek > 2 {
		e.localSeekTo = resumeSeek
	} else {
		e.localSeekTo = -1
	}
	sink := e.sink
	e.mu.Unlock()
	if sink != nil {
		sink.Clear()
		sink.Pause(false)
	}
	logging.Info("PLAY", "playing local track=%q uri=%s source=%s codec=%s file=%s", tr.Name, tr.URI, e.source, lt.Codec, lt.FilePath)
	_ = e.store.TouchLocalTrackPlayed(tr.URI)
	_ = e.store.AddPlayHistory(tr.URI, tr.Name, tr.Artist, e.source)
	e.notify()

	go func() {
		defer cancel()
		r, err := OpenAudioFile(lt.FilePath)
		if err != nil {
			logging.Error("AUDIO", "open local file failed %s: %v", lt.FilePath, err)
			if lt.Source == "ma_cache" && e.store != nil {
				_, _ = e.store.DeleteLocalTrack(tr.URI)
				_ = os.Remove(lt.FilePath)
				logging.Warn("AUDIO", "removed corrupt offline cache %s", tr.URI)
			}
			e.mu.Lock()
			e.state = StateStopped
			if lt.Source == "ma_cache" {
				e.lastErr = "Corrupt offline file removed — press Play again"
			} else {
				e.lastErr = err.Error()
			}
			e.mu.Unlock()
			e.notify()
			return
		}
		defer func() {
			if r != nil {
				_ = r.Close()
			}
		}()
		if d := r.DurationS(); d > 0 {
			e.mu.Lock()
			e.durS = d
			e.mu.Unlock()
		}

		buf := make([]byte, 8192)
		var playedBytes int64
		bytesPerSec := int64(pcmBytesPerSec)
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			e.mu.Lock()
			paused := e.state == StatePaused
			seekTarget := e.localSeekTo
			e.localSeekTo = -1
			muted := e.muted
			vol := e.volume
			sink := e.sink
			startGain := e.curGain
			hwMixer := e.volCtrl != nil && e.volCtrl.HasHardwareMixer()
			e.mu.Unlock()

			if seekTarget >= 0 {
				if sink != nil {
					sink.Clear()
				}
				usedNative := false
				if actual, ok, serr := r.SeekSec(seekTarget); ok && serr == nil {
					playedBytes = int64(actual) * bytesPerSec
					usedNative = true
				}
				if !usedNative {
					targetBytes := int64(seekTarget) * bytesPerSec
					if targetBytes < playedBytes {
						_ = r.Close()
						nr, oerr := OpenAudioFile(lt.FilePath)
						if oerr != nil {
							logging.Error("AUDIO", "local seek reopen failed: %v", oerr)
							e.mu.Lock()
							e.state = StateStopped
							e.lastErr = oerr.Error()
							e.mu.Unlock()
							e.notify()
							return
						}
						r = nr
						playedBytes = 0
					}
					discard := make([]byte, 8192)
					for playedBytes < targetBytes {
						rem := targetBytes - playedBytes
						if rem > int64(len(discard)) {
							rem = int64(len(discard))
						}
						n, derr := r.Read(discard[:rem])
						if n > 0 {
							playedBytes += int64(n)
						}
						if derr != nil || n <= 0 {
							break
						}
					}
				}
				e.mu.Lock()
				e.playedBytes = playedBytes
				actualPos := int(playedBytes / bytesPerSec)
				e.posS = actualPos
				e.lastShownPosS = actualPos
				e.seekBasePosS = 0
				e.seeking = false
				e.pendingSeekActive = false
				e.mu.Unlock()
				logging.Info("PLAY", "local seek target=%ds actual=%ds native=%v", seekTarget, actualPos, usedNative)
				e.notify()
			}

			if paused {
				time.Sleep(40 * time.Millisecond)
				continue
			}

			if sink != nil {
				for sink.QueuedBytes() > uint32(bytesPerSec*2/5) {
					select {
					case <-ctx.Done():
						return
					case <-time.After(25 * time.Millisecond):
					}
					e.mu.Lock()
					p := e.state == StatePaused
					hasSeek := e.localSeekTo >= 0
					e.mu.Unlock()
					if p || hasSeek {
						break
					}
				}
			}

			n, rerr := r.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				endGain := startGain
				if hwMixer && !muted {
					endGain = 1.0
				} else {
					targetGain := PerceptualVolumeGain(vol, muted)
					endGain = ApplyGainS16LE(chunk, startGain, targetGain)
				}
				if sink != nil {
					_ = sink.WritePCM(chunk)
				}
				playedBytes += int64(n)
				e.mu.Lock()
				e.curGain = endGain
				e.playedBytes = playedBytes
				e.posS = e.computeLivePosLocked()
				e.mu.Unlock()
			}
			if rerr == io.EOF {
				if lt.Source == "ma_cache" && tr.DurationS >= 30 && playedBytes < int64(tr.DurationS)*bytesPerSec/2 {
					logging.Warn("AUDIO", "cached file ended prematurely %s (%ds / %ds), removing corrupt cache",
						tr.URI, int(playedBytes/bytesPerSec), tr.DurationS)
					if e.store != nil {
						_, _ = e.store.DeleteLocalTrack(tr.URI)
					}
					_ = os.Remove(lt.FilePath)
					e.mu.Lock()
					e.state = StateStopped
					e.lastErr = "Incomplete offline file removed — press Play again"
					e.mu.Unlock()
					e.notify()
					return
				}
				// Wait for remaining queued audio to play out.
				if sink != nil {
					for sink.QueuedBytes() > 0 {
						select {
						case <-ctx.Done():
							return
						case <-time.After(30 * time.Millisecond):
						}
					}
				}
				e.advanceOnTrackEnd()
				return
			}
			if rerr != nil {
				if lt.Source == "ma_cache" && e.store != nil {
					_, _ = e.store.DeleteLocalTrack(tr.URI)
					_ = os.Remove(lt.FilePath)
				}
				e.mu.Lock()
				e.state = StateStopped
				e.lastErr = rerr.Error()
				e.mu.Unlock()
				e.notify()
				return
			}
		}
	}()
}

func (e *Engine) currentCloudQueueID() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.activePlayer != "" {
		return e.activePlayer
	}
	return e.resolvedPlayerID
}

// ResolvedPlayerID returns the resolved Music Assistant Sendspin player_id for this device (or "").
func (e *Engine) ResolvedPlayerID() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.resolvedPlayerID
}

// IsThisDevicePlayer reports whether p represents this handheld's own Sendspin player in MA.
func (e *Engine) IsThisDevicePlayer(p ma.PlayerState) bool {
	e.mu.Lock()
	resolved := e.resolvedPlayerID
	cid := e.cfg.ClientID
	e.mu.Unlock()
	if resolved != "" && p.PlayerID == resolved {
		return true
	}
	if cid != "" {
		if p.PlayerID == cid {
			return true
		}
		if p.DeviceInfo != nil && p.DeviceInfo.Identifiers != nil && p.DeviceInfo.Identifiers["uuid"] == cid {
			return true
		}
		for _, pr := range p.Protocols {
			if pr.ProtocolID == cid {
				return true
			}
		}
	}
	return false
}

// IsStaleSelfDuplicate identifies orphaned offline MA-Sync Sendspin registrations left behind
// by earlier installs/resets of the same handheld name.
func (e *Engine) IsStaleSelfDuplicate(p ma.PlayerState) bool {
	if p.Available || !strings.EqualFold(p.Provider, "sendspin") {
		return false
	}
	if e.IsThisDevicePlayer(p) {
		return false
	}
	if p.DeviceInfo == nil || !strings.HasPrefix(p.DeviceInfo.Model, "MA-Sync") {
		return false
	}
	dev := strings.ToLower(strings.TrimSpace(e.cfg.DeviceName))
	if dev == "" {
		return false
	}
	lbl := strings.ToLower(strings.TrimSpace(p.Label()))
	return lbl == dev || strings.HasPrefix(lbl, dev+" (")
}

// ActiveSession describes a live Music Assistant player queue session.
type ActiveSession struct {
	QueueID      string
	PlayerID     string
	PlayerName   string
	IsThisDevice bool
	State        string // "playing" | "paused"
	Track        store.Track
	ElapsedS     int
	DurationS    int
	Volume       int
	Muted        bool
	Shuffle      bool
	RepeatMode   string
}

// AttachSession mirrors an already-playing Music Assistant queue onto Now Playing without stopping it.
func (e *Engine) AttachSession(sess ActiveSession) {
	e.haltCurrentPlaybackLocked(true)
	e.mu.Lock()
	if sess.IsThisDevice {
		e.activePlayer = ""
		e.playerName = "This Device"
		e.source = "cloud"
		e.cfg.ActivePlayerID = ""
		e.cfg.ActivePlayerName = "This Device"
	} else {
		e.activePlayer = sess.PlayerID
		name := sess.PlayerName
		if name == "" {
			name = sess.PlayerID
		}
		e.playerName = name
		e.source = "remote"
		e.cfg.ActivePlayerID = sess.PlayerID
		e.cfg.ActivePlayerName = name
		if sess.Volume >= 0 && sess.Volume <= 100 {
			e.volume = sess.Volume
		}
		e.muted = sess.Muted
	}
	e.queue = []store.Track{sess.Track}
	e.queueIndex = 0
	e.rebuildPlayOrderLocked(true)
	e.durS = sess.DurationS
	if e.durS == 0 {
		e.durS = sess.Track.DurationS
	}
	e.posS = sess.ElapsedS
	e.lastShownPosS = sess.ElapsedS
	e.seekBasePosS = sess.ElapsedS
	e.wsElapsedS = float64(sess.ElapsedS)
	e.wsUpdatedAt = time.Now()
	e.wsState = sess.State
	e.wsValid = true
	if sess.State == "paused" {
		e.state = StatePaused
	} else {
		e.state = StatePlaying
	}
	e.awaitingStream = false
	e.expectingStream = false
	e.userStopped = false
	e.lastErr = ""
	if sess.RepeatMode == "off" || sess.RepeatMode == "all" || sess.RepeatMode == "one" {
		e.repeatMode = sess.RepeatMode
		e.cfg.RepeatMode = sess.RepeatMode
	}
	isLocal := sess.IsThisDevice
	e.mu.Unlock()
	_ = e.cfg.Save()
	if isLocal {
		e.SyncOSVolumeNow()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = e.EnsureSendspin(ctx)
		}()
	}
	e.notify()
}

func (e *Engine) rebuildPlayOrderLocked(keepCurrent bool) {
	n := len(e.queue)
	if n == 0 {
		e.playOrder = nil
		e.orderPos = -1
		return
	}
	order := make([]int, n)
	for i := 0; i < n; i++ {
		order[i] = i
	}
	if !e.shuffle {
		e.playOrder = order
		if e.queueIndex >= 0 && e.queueIndex < n {
			e.orderPos = e.queueIndex
		} else {
			e.orderPos = 0
		}
		return
	}
	rand.Shuffle(n, func(i, j int) {
		order[i], order[j] = order[j], order[i]
	})
	if keepCurrent && e.queueIndex >= 0 && e.queueIndex < n {
		for i, v := range order {
			if v == e.queueIndex {
				order[0], order[i] = order[i], order[0]
				break
			}
		}
		e.orderPos = 0
	} else if e.orderPos < 0 || e.orderPos >= n {
		e.orderPos = 0
	}
	e.playOrder = order
}

func (e *Engine) ensurePlayOrderLocked() {
	if len(e.playOrder) != len(e.queue) {
		e.rebuildPlayOrderLocked(true)
	}
}

// SetTrackLocalCover updates LocalCover for matching tracks in the in-memory queue
// so Now Playing and Mini Player reflect freshly downloaded artwork immediately.
func (e *Engine) SetTrackLocalCover(uri, localPath string) {
	if uri == "" || localPath == "" {
		return
	}
	changed := false
	e.mu.Lock()
	for i := range e.queue {
		if e.queue[i].URI == uri && e.queue[i].LocalCover != localPath {
			e.queue[i].LocalCover = localPath
			changed = true
		}
	}
	e.mu.Unlock()
	if changed {
		e.notify()
	}
}

func (e *Engine) resolveLocalQueueID(ctx context.Context, forceRefresh bool) (string, error) {
	e.mu.Lock()
	ap := e.activePlayer
	cached := e.resolvedPlayerID
	e.mu.Unlock()
	if ap != "" {
		return ap, nil
	}
	if err := e.EnsureSendspin(ctx); err != nil {
		return "", fmt.Errorf("sendspin connect: %w", err)
	}
	e.mu.Lock()
	ss := e.ssClient
	e.mu.Unlock()
	if ss != nil {
		wctx, wcancel := context.WithTimeout(ctx, 8*time.Second)
		werr := ss.WaitReady(wctx)
		wcancel()
		if werr != nil {
			logging.Warn("SENDSPIN", "WaitReady timed out/failed: %v (proceeding to player lookup)", werr)
		}
	}
	if !forceRefresh && cached != "" {
		return cached, nil
	}
	var lastErr error
	for attempt := 0; attempt < 6; attempt++ {
		pid, err := e.maClient.ResolveSendspinPlayerID(ctx, e.cfg.ClientID, e.cfg.DeviceName)
		if err == nil && pid != "" {
			e.mu.Lock()
			e.resolvedPlayerID = pid
			needDisableAuto := e.autoplayOffID != pid
			if needDisableAuto {
				e.autoplayOffID = pid
			}
			e.mu.Unlock()
			if needDisableAuto {
				if derr := e.maClient.SetDontStopTheMusic(ctx, pid, false); derr != nil {
					logging.Debug("PLAY", "disable dont_stop_the_music on %s: %v", pid, derr)
				} else {
					logging.Info("PLAY", "disabled server dont_stop_the_music on queue_id=%s", pid)
				}
				if rerr := e.maClient.QueueRepeat(ctx, pid, "off"); rerr != nil {
					logging.Debug("PLAY", "set server repeat=off on %s: %v", pid, rerr)
				} else {
					e.mu.Lock()
					e.repeatOffIDs[pid] = true
					e.mu.Unlock()
				}
			}
			return pid, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	return "", lastErr
}

// SetTrackPinState updates Pinned/IsLocal/PinStatus in the in-memory queue immediately.
func (e *Engine) SetTrackPinState(uri string, pinned, isLocal bool, pinStatus string) {
	if uri == "" {
		return
	}
	changed := false
	e.mu.Lock()
	for i := range e.queue {
		if e.queue[i].URI == uri {
			e.queue[i].Pinned = pinned
			e.queue[i].IsLocal = isLocal
			e.queue[i].PinStatus = pinStatus
			changed = true
		}
	}
	e.mu.Unlock()
	if changed {
		e.notify()
	}
}

func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if err == context.DeadlineExceeded || err == context.Canceled {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, tok := range []string{"deadline exceeded", "connection refused", "no such host", "network is unreachable", "i/o timeout", "broken pipe", "reset by peer", "eof"} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

func formatPlayError(uri string, err error) string {
	if isNetworkError(err) {
		return "OFFLINE"
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	if strings.Contains(low, "503") || strings.Contains(low, "provider is currently unavailable") {
		return "Provider unavailable on server"
	}
	if strings.HasPrefix(uri, "filesystem_local") && (strings.Contains(low, "404") || strings.Contains(low, "not found")) {
		return "Track unavailable on server (broken provider/path)"
	}
	return msg
}

func isQueueLookupError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "queue") || strings.Contains(low, "player") || strings.Contains(low, "not registered")
}

func (e *Engine) startCloudTrack(tr store.Track, activePlayer string, gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	src := "remote"
	queueID := activePlayer
	if activePlayer == "" {
		src = "cloud"
		var err error
		queueID, err = e.resolveLocalQueueID(ctx, false)
		if err != nil {
			logging.Error("PLAY", "resolve player failed for %q (%s): %v", tr.Name, tr.URI, err)
			e.mu.Lock()
			if e.trackGen == gen {
				e.state = StateStopped
				e.lastErr = "Sendspin: " + err.Error()
			}
			e.mu.Unlock()
			e.notify()
			return
		}
	}

	e.mu.Lock()
	if e.trackGen != gen {
		e.mu.Unlock()
		return
	}
	e.source = src
	e.state = StateLoading
	e.expectingStream = true
	needRepeatOff := e.repeatMode == "off" && !e.repeatOffIDs[queueID]
	if needRepeatOff {
		e.repeatOffIDs[queueID] = true
	}
	resumeSec := e.pendingResumeSec
	e.pendingResumeSec = 0
	e.mu.Unlock()
	if needRepeatOff {
		if rerr := e.maClient.QueueRepeat(ctx, queueID, "off"); rerr != nil {
			logging.Debug("PLAY", "set server repeat=off on %s: %v", queueID, rerr)
		}
	}
	logging.Info("PLAY", "play_media source=%s queue_id=%s track=%q uri=%s", src, queueID, tr.Name, tr.URI)
	err := e.maClient.PlayMedia(ctx, queueID, tr.URI, "replace")
	if err != nil && src == "cloud" && isQueueLookupError(err) {
		logging.Warn("PLAY", "play_media failed on cached queue_id=%s (%v), re-resolving once", queueID, err)
		e.mu.Lock()
		e.resolvedPlayerID = ""
		e.mu.Unlock()
		if newQID, rerr := e.resolveLocalQueueID(ctx, true); rerr == nil && newQID != "" && newQID != queueID {
			e.mu.Lock()
			if e.trackGen != gen {
				e.mu.Unlock()
				return
			}
			e.mu.Unlock()
			queueID = newQID
			logging.Info("PLAY", "retrying play_media queue_id=%s uri=%s", queueID, tr.URI)
			err = e.maClient.PlayMedia(ctx, queueID, tr.URI, "replace")
		}
	}
	e.mu.Lock()
	if e.trackGen != gen {
		e.mu.Unlock()
		return
	}
	if err != nil {
		friendly := formatPlayError(tr.URI, err)
		e.state = StateStopped
		e.awaitingStream = false
		e.lastErr = friendly
		e.mu.Unlock()
		logging.Error("PLAY", "play_media failed queue_id=%s uri=%s: %v", queueID, tr.URI, err)
		e.stopCloudQueueAsync()
		e.notify()
		return
	}
	if src == "cloud" && e.awaitingStream {
		if e.ssClient != nil && e.ssClient.IsStreamActive() {
			if af := e.ssClient.ActiveFormat(); af.Codec != "" {
				e.awaitingStream = false
				e.buffering = true
				e.bufferedBytes = 0
				e.bufferTarget = seekPrebufferBytes
				e.state = StateBuffering
				e.lastChunkAt = time.Now()
				if e.streamDec == nil {
					if derr := e.initStreamDecoderLocked(af, true); derr != nil {
						logging.Error("AUDIO", "reuse active stream decoder init failed: %v", derr)
					} else {
						logging.Info("AUDIO", "reusing active Sendspin stream codec=%s rate=%d ch=%d", af.Codec, af.SampleRate, af.Channels)
					}
				}
			} else {
				e.state = StateBuffering
			}
		} else {
			e.state = StateBuffering
		}
	} else if src == "remote" {
		e.state = StatePlaying
	}
	e.mu.Unlock()
	if resumeSec > 2 && tr.DurationS > 0 {
		go func(qid string, pos int, g uint64) {
			time.Sleep(350 * time.Millisecond)
			e.mu.Lock()
			same := e.trackGen == g && e.state != StateStopped
			e.mu.Unlock()
			if !same {
				return
			}
			sctx, scancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer scancel()
			if serr := e.maClient.QueueSeek(sctx, qid, pos); serr != nil {
				_ = e.maClient.PlayerSeek(sctx, qid, pos)
			}
		}(queueID, resumeSec, gen)
	}
	_ = e.store.AddPlayHistory(tr.URI, tr.Name, tr.Artist, src)
	e.notify()
}

func (e *Engine) stopLocalLocked(abortTee bool) {
	e.haltCurrentPlaybackLocked(abortTee)
}

func (e *Engine) advanceOnTrackEnd() {
	e.mu.Lock()
	rep := e.repeatMode
	qLen := len(e.queue)
	if qLen == 0 {
		e.state = StateStopped
		e.mu.Unlock()
		e.notify()
		return
	}
	e.ensurePlayOrderLocked()
	switch {
	case rep == "one":
		// Keep current index / orderPos
	case e.orderPos+1 < len(e.playOrder):
		e.orderPos++
		e.queueIndex = e.playOrder[e.orderPos]
	case rep == "all":
		prevIdx := e.queueIndex
		if e.shuffle && qLen > 1 {
			e.rebuildPlayOrderLocked(false)
			if e.playOrder[0] == prevIdx {
				e.playOrder[0], e.playOrder[1] = e.playOrder[1], e.playOrder[0]
			}
		}
		e.orderPos = 0
		e.queueIndex = e.playOrder[0]
	default:
		// repeat == "off": stop cleanly once the queue / shuffle order finishes.
		e.state = StateStopped
		e.posS = 0
		e.lastShownPosS = 0
		e.mu.Unlock()
		e.notify()
		return
	}
	e.mu.Unlock()
	e.startCurrentTrack()
}

func (e *Engine) TogglePlayPause() {
	e.mu.Lock()
	st := e.state
	src := e.source
	sink := e.sink
	ap := e.activePlayer
	res := e.resolvedPlayerID
	e.mu.Unlock()

	if st == StateStopped {
		e.startCurrentTrack()
		return
	}
	newPaused := st == StatePlaying || st == StateBuffering
	if !newPaused && src == "cloud" && ap == "" && res == "" {
		// Do not send raw ClientID to MA; start/re-resolve track properly.
		e.startCurrentTrack()
		return
	}
	e.mu.Lock()
	if newPaused {
		e.state = StatePaused
	} else {
		e.state = StatePlaying
		e.userStopped = false
		if src == "cloud" {
			// MA server may send a fresh stream/start on resume after hold()/stream/end.
			e.expectingStream = true
		}
	}
	e.mu.Unlock()
	if sink != nil && (src == "offline" || src == "sd_local" || src == "cloud") {
		sink.Pause(newPaused)
	}
	if src == "cloud" || src == "remote" {
		qid := e.currentCloudQueueID()
		if qid != "" {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				if newPaused {
					_ = e.maClient.QueuePause(ctx, qid)
				} else {
					_ = e.maClient.QueuePlay(ctx, qid)
				}
			}()
		}
	}
	e.notify()
}

func (e *Engine) Stop() {
	e.stopLocalLocked(true)
	e.mu.Lock()
	src := e.source
	e.userStopped = true
	e.state = StateStopped
	e.posS = 0
	e.pendingSeekActive = false
	e.mu.Unlock()
	if src == "cloud" || src == "remote" {
		qid := e.currentCloudQueueID()
		if qid != "" {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = e.maClient.QueueStop(ctx, qid)
			}()
		}
	}
	e.notify()
}

func (e *Engine) Next() {
	e.mu.Lock()
	qLen := len(e.queue)
	if qLen == 0 {
		e.mu.Unlock()
		return
	}
	e.ensurePlayOrderLocked()
	prevIdx := e.queueIndex
	if e.orderPos+1 < len(e.playOrder) {
		e.orderPos++
	} else {
		if e.shuffle && qLen > 1 {
			e.rebuildPlayOrderLocked(false)
			if e.playOrder[0] == prevIdx {
				e.playOrder[0], e.playOrder[1] = e.playOrder[1], e.playOrder[0]
			}
		}
		e.orderPos = 0
	}
	e.queueIndex = e.playOrder[e.orderPos]
	e.mu.Unlock()
	e.startCurrentTrack()
}

func (e *Engine) Previous() {
	e.mu.Lock()
	qLen := len(e.queue)
	if qLen == 0 {
		e.mu.Unlock()
		return
	}
	e.ensurePlayOrderLocked()
	if e.orderPos > 0 {
		e.orderPos--
	} else {
		e.orderPos = len(e.playOrder) - 1
	}
	e.queueIndex = e.playOrder[e.orderPos]
	e.mu.Unlock()
	e.startCurrentTrack()
}

func (e *Engine) SeekDelta(deltaSec int) {
	e.mu.Lock()
	src := e.source
	if e.durS == 0 && (src == "cloud" || src == "remote") {
		// Live Radio streams cannot seek.
		e.mu.Unlock()
		return
	}
	if src == "cloud" && e.activePlayer == "" && e.resolvedPlayerID == "" {
		// Avoid sending raw ClientID before Sendspin player_id is resolved.
		e.mu.Unlock()
		return
	}
	basePos := e.computeLivePosLocked()
	if e.seeking {
		basePos = e.posS
	}
	target := basePos + deltaSec
	if target < 0 {
		target = 0
	}
	if e.durS > 0 && target > e.durS {
		target = e.durS
	}
	e.posS = target
	e.lastShownPosS = target
	e.seekBasePosS = target
	e.playedBytes = 0
	e.seeking = true
	e.lastSeekAt = time.Now()
	e.seekUntil = time.Now().Add(4500 * time.Millisecond)
	e.pendingSeekActive = true
	e.pendingSeekTarget = target
	e.pendingSeekOrigin = basePos
	e.pendingSeekUntil = time.Now().Add(4500 * time.Millisecond)
	e.metaValid = false
	e.wsValid = false
	e.hasWrittenChunkTS = false
	e.lastWrittenChunkTSUS = 0
	e.seekSeq++
	mySeq := e.seekSeq
	sink := e.sink
	if src == "offline" || src == "sd_local" {
		if e.localSeekTimer != nil {
			e.localSeekTimer.Stop()
		}
		e.localSeekTimer = time.AfterFunc(80*time.Millisecond, func() {
			e.mu.Lock()
			if e.seekSeq == mySeq {
				e.localSeekTo = target
			}
			e.mu.Unlock()
		})
		e.mu.Unlock()
		e.notify()
		return
	}
	if !e.isOnline() {
		e.seeking = false
		e.pendingSeekActive = false
		e.lastErr = "OFFLINE"
		e.mu.Unlock()
		e.notify()
		return
	}
	if src == "cloud" {
		e.streamGen++
		e.hasClearFrom = false
		e.expectingStream = true
		e.buffering = true
		e.bufferedBytes = 0
		e.bufferTarget = seekPrebufferBytes
		if e.state != StatePaused {
			e.state = StateBuffering
		}
	}
	e.mu.Unlock()

	if src == "cloud" {
		e.drainChunkCh()
		if sink != nil {
			sink.Clear()
			sink.Pause(true)
		}
	}
	e.notify()

	if src == "cloud" || src == "remote" {
		qid := e.currentCloudQueueID()
		if qid == "" {
			return
		}
		go func() {
			time.Sleep(100 * time.Millisecond)
			e.mu.Lock()
			stale := e.seekSeq != mySeq
			e.mu.Unlock()
			if stale {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			logging.Info("PLAY", "seek queue_id=%s pos=%ds", qid, target)
			err := e.maClient.QueueSeek(ctx, qid, target)
			if err != nil && !isNetworkError(err) {
				logging.Warn("PLAY", "player_queues/seek failed (%v), trying players/cmd/seek", err)
				err = e.maClient.PlayerSeek(ctx, qid, target)
			}
			if err != nil {
				e.mu.Lock()
				e.seeking = false
				e.pendingSeekActive = false
				if isNetworkError(err) || !e.isOnline() {
					logging.Warn("PLAY", "seek offline queue_id=%s pos=%ds: %v", qid, target, err)
					e.lastErr = "OFFLINE"
				} else {
					logging.Error("PLAY", "seek failed queue_id=%s pos=%ds: %v", qid, target, err)
					e.lastErr = "Seek failed: " + err.Error()
				}
				e.mu.Unlock()
				e.notify()
			}
		}()
	}
}

func (e *Engine) scheduleConfigSave() {
	e.mu.Lock()
	if e.volSaveTimer != nil {
		e.volSaveTimer.Stop()
	}
	e.volSaveTimer = time.AfterFunc(1*time.Second, func() {
		_ = e.cfg.Save()
	})
	e.mu.Unlock()
}

func (e *Engine) volWorkerLoop() {
	for {
		select {
		case <-e.stopCh:
			return
		case req := <-e.volCmdCh:
			if req.remoteID != "" {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				if req.setVol {
					_ = e.maClient.SetPlayerVolume(ctx, req.remoteID, req.vol)
				}
				if req.setMute {
					_ = e.maClient.SetPlayerMute(ctx, req.remoteID, req.muted)
				}
				cancel()
				continue
			}
			e.mu.Lock()
			ss := e.ssClient
			e.mu.Unlock()
			if req.setVol {
				_ = e.volCtrl.Set(req.vol)
				if ss != nil {
					ss.SetVolume(req.vol)
				}
			}
			if req.setMute {
				_ = e.volCtrl.SetMute(req.muted)
				if ss != nil {
					ss.SetMuted(req.muted)
				}
			}
		}
	}
}

func (e *Engine) SyncOSVolumeNow() bool {
	if e.volCtrl == nil || !e.volCtrl.HasHardwareMixer() {
		return false
	}
	e.mu.Lock()
	ap := e.activePlayer
	e.mu.Unlock()
	if ap != "" {
		return false
	}
	v, m, ok := e.volCtrl.Get()
	if !ok {
		return false
	}
	e.mu.Lock()
	changed := v != e.volume || m != e.muted
	if changed {
		e.volume = v
		e.muted = m
		e.cfg.Volume = v
		e.cfg.Muted = m
	}
	ss := e.ssClient
	cb := e.onVolChanged
	e.mu.Unlock()
	if changed {
		logging.Debug("AUDIO", "OS volume synced -> %d%% muted=%v", v, m)
		if ss != nil {
			ss.SetVolume(v)
			ss.SetMuted(m)
		}
		e.scheduleConfigSave()
		if cb != nil {
			cb(v, m)
		}
		e.notify()
	}
	return changed
}

func (e *Engine) osVolumeWatchLoop() {
	if e.volCtrl == nil || !e.volCtrl.HasHardwareMixer() {
		return
	}
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-e.stopCh:
			return
		case <-t.C:
			e.mu.Lock()
			recentSet := time.Since(e.lastVolSetAt) < 350*time.Millisecond
			ap := e.activePlayer
			e.mu.Unlock()
			if recentSet || ap != "" {
				continue
			}
			e.SyncOSVolumeNow()
		}
	}
}

func (e *Engine) SetVolume(vol int) {
	if vol < 0 {
		vol = 0
	}
	if vol > 100 {
		vol = 100
	}
	e.mu.Lock()
	e.volume = vol
	e.cfg.Volume = vol
	e.lastVolSetAt = time.Now()
	ap := e.activePlayer
	e.mu.Unlock()
	e.scheduleConfigSave()

	select {
	case e.volCmdCh <- volReq{setVol: true, vol: vol, remoteID: ap}:
	default:
	}
	e.notify()
}

func (e *Engine) AdjustVolume(delta int) {
	e.mu.Lock()
	v := e.volume + delta
	e.mu.Unlock()
	e.SetVolume(v)
}

func (e *Engine) SetMuted(muted bool) {
	e.mu.Lock()
	e.muted = muted
	e.cfg.Muted = muted
	e.lastVolSetAt = time.Now()
	ap := e.activePlayer
	e.mu.Unlock()
	e.scheduleConfigSave()

	select {
	case e.volCmdCh <- volReq{setMute: true, muted: muted, remoteID: ap}:
	default:
	}
	e.notify()
}

func (e *Engine) ToggleShuffle() {
	e.mu.Lock()
	e.shuffle = !e.shuffle
	e.cfg.Shuffle = e.shuffle
	e.rebuildPlayOrderLocked(true)
	e.mu.Unlock()
	_ = e.cfg.Save()
	e.notify()
}

func (e *Engine) CycleRepeat() {
	e.mu.Lock()
	switch e.repeatMode {
	case "off":
		e.repeatMode = "all"
	case "all":
		e.repeatMode = "one"
	default:
		e.repeatMode = "off"
	}
	e.cfg.RepeatMode = e.repeatMode
	mode := e.repeatMode
	e.mu.Unlock()
	_ = e.cfg.Save()
	if qid := e.currentCloudQueueID(); qid != "" && e.isOnline() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = e.maClient.QueueRepeat(ctx, qid, mode)
		}()
	}
	e.notify()
}

func (e *Engine) SetActivePlayer(playerID, name string) {
	e.SwitchPlayer(playerID, name, true)
}

// SwitchPlayer changes the active output target.
// If transfer is true and a track is currently playing, playback moves to the new target.
// If transfer is false, any remote speaker keeps playing independently and local playback resets cleanly.
func (e *Engine) SwitchPlayer(playerID, name string, transfer bool) {
	e.mu.Lock()
	// Normalize self registrations to "" ("This Device").
	if playerID != "" && (playerID == e.resolvedPlayerID || playerID == e.cfg.ClientID) {
		playerID = ""
		name = "This Device"
	}
	if playerID == "" {
		name = "This Device"
	} else if name == "" {
		name = playerID
	}
	prevActive := e.activePlayer
	prevSource := e.source
	prevQID := prevActive
	if prevQID == "" {
		prevQID = e.resolvedPlayerID
	}
	wasPlaying := e.state == StatePlaying || e.state == StateBuffering || e.state == StateLoading
	hasTrack := e.queueIndex >= 0 && e.queueIndex < len(e.queue)
	var curTrack store.Track
	if hasTrack {
		curTrack = e.queue[e.queueIndex]
	}
	resumePos := 0
	if e.durS > 0 {
		resumePos = e.computeLivePosLocked()
	}
	e.activePlayer = playerID
	e.playerName = name
	e.cfg.ActivePlayerID = playerID
	e.cfg.ActivePlayerName = name
	sameTarget := prevActive == playerID
	e.mu.Unlock()

	_ = e.cfg.Save()
	if playerID == "" {
		e.SyncOSVolumeNow()
	}
	if sameTarget {
		e.notify()
		return
	}

	if transfer && hasTrack && wasPlaying {
		_, gen := e.haltCurrentPlaybackLocked(true)
		e.mu.Lock()
		e.lastErr = ""
		e.state = StateLoading
		if playerID == "" {
			e.source = "cloud"
		} else {
			e.source = "remote"
		}
		e.mu.Unlock()
		e.notify()

		go func() {
			// If moving back to This Device and the track is cached locally, play offline immediately.
			if playerID == "" && e.store != nil {
				if lt, err := e.store.GetLocalTrack(curTrack.URI); err == nil && lt != nil {
					if _, serr := os.Stat(lt.FilePath); serr == nil {
						if (prevSource == "remote" || prevSource == "cloud") && prevQID != "" && e.isOnline() {
							ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
							_ = e.maClient.QueueStop(ctx, prevQID)
							cancel()
						}
						e.mu.Lock()
						if e.trackGen == gen {
							e.pendingResumeSec = 0
							if resumePos > 2 && curTrack.DurationS > 0 {
								e.pendingResumeSec = resumePos
							}
						}
						e.mu.Unlock()
						e.startLocalFile(curTrack, lt, gen)
						return
					}
				}
			}

			// Transfer directly via Music Assistant queue transfer when both sides are MA queues.
			if (prevSource == "remote" || prevSource == "cloud") && prevQID != "" && e.isOnline() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				targetQID := playerID
				if playerID == "" {
					var rerr error
					targetQID, rerr = e.resolveLocalQueueID(ctx, false)
					if rerr != nil || targetQID == "" {
						logging.Warn("PLAY", "transfer resolve local queue failed (%v), restarting track", rerr)
						e.startCurrentTrackAt(resumePos)
						return
					}
				}
				if targetQID != prevQID {
					e.mu.Lock()
					if e.trackGen != gen {
						e.mu.Unlock()
						return
					}
					if playerID == "" {
						e.source = "cloud"
						e.expectingStream = true
						e.awaitingStream = true
						e.state = StateBuffering
					} else {
						e.source = "remote"
						e.awaitingStream = false
						e.state = StatePlaying
					}
					e.posS = resumePos
					e.lastShownPosS = resumePos
					e.mu.Unlock()
					e.notify()

					if err := e.maClient.QueueTransfer(ctx, prevQID, targetQID, true); err == nil {
						logging.Info("PLAY", "transferred queue %s -> %s (pos=%ds)", prevQID, targetQID, resumePos)
						return
					} else {
						logging.Warn("PLAY", "QueueTransfer %s -> %s failed (%v), falling back to stop+restart", prevQID, targetQID, err)
					}
					_ = e.maClient.QueueStop(ctx, prevQID)
				}
			}
			e.startCurrentTrackAt(resumePos)
		}()
		return
	}

	// Switch Separately: leave remote speaker playing independently, stop local output cleanly.
	if prevSource == "offline" || prevSource == "sd_local" || prevSource == "cloud" {
		e.haltCurrentPlaybackLocked(true)
	}
	e.mu.Lock()
	e.state = StateStopped
	e.source = ""
	e.queue = nil
	e.queueIndex = -1
	e.playOrder = nil
	e.orderPos = -1
	e.posS = 0
	e.lastShownPosS = 0
	e.seekBasePosS = 0
	e.durS = 0
	e.lastErr = ""
	e.metaValid = false
	e.wsValid = false
	e.pendingSeekActive = false
	e.awaitingStream = false
	e.expectingStream = false
	e.mu.Unlock()
	e.notify()
}

func (e *Engine) SetSleepTimer(minutes int) {
	e.mu.Lock()
	if minutes <= 0 {
		e.sleepEnd = time.Time{}
	} else {
		e.sleepEnd = time.Now().Add(time.Duration(minutes) * time.Minute)
	}
	e.mu.Unlock()
	e.notify()
}

func (e *Engine) sleepWatchLoop() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for range t.C {
		e.mu.Lock()
		end := e.sleepEnd
		active := !end.IsZero() && time.Now().After(end)
		if active {
			e.sleepEnd = time.Time{}
		}
		e.mu.Unlock()
		if active {
			logging.Info("PLAY", "sleep timer expired — stopping playback")
			e.Stop()
		}
	}
}

func (e *Engine) Close() {
	e.stopLocalLocked(true)
	e.mu.Lock()
	if !e.closed {
		e.closed = true
		close(e.stopCh)
	}
	if e.volSaveTimer != nil {
		e.volSaveTimer.Stop()
	}
	if e.localSeekTimer != nil {
		e.localSeekTimer.Stop()
	}
	ss := e.ssClient
	e.ssClient = nil
	sink := e.sink
	e.sink = nil
	e.mu.Unlock()
	if ss != nil {
		ss.Close()
	}
	if sink != nil {
		sink.Close()
	}
}
