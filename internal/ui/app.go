package ui

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"ma-rocknix/internal/audio"
	"ma-rocknix/internal/config"
	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/offline"
	"ma-rocknix/internal/platform"
	"ma-rocknix/internal/rocknix"
	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui/gfx"
	"ma-rocknix/internal/ui/sdl2"
	"ma-rocknix/internal/updater"
	"ma-rocknix/internal/version"
	"ma-rocknix/internal/websetup"
)

const (
	DefaultScreenW = 640
	DefaultScreenH = 480
)

var (
	colBg       = color.RGBA{13, 17, 23, 255}
	colPanel    = color.RGBA{22, 27, 36, 255}
	colCard     = color.RGBA{33, 40, 52, 255}
	colCardSel  = color.RGBA{46, 64, 92, 255}
	colBorder   = color.RGBA{56, 68, 88, 255}
	colAccent   = color.RGBA{88, 196, 221, 255}
	colSuccess  = color.RGBA{46, 160, 102, 255}
	colWarn     = color.RGBA{227, 165, 58, 255}
	colWarnDim  = color.RGBA{120, 72, 42, 255}
	colDanger   = color.RGBA{218, 79, 73, 255}
	colText     = color.RGBA{235, 240, 246, 255}
	colMuted    = color.RGBA{142, 155, 174, 255}
	colOverlay  = color.RGBA{0, 0, 0, 200}
	colHeaderBg = color.RGBA{18, 23, 31, 255}
)

type ScreenID int

const (
	ScreenSetup ScreenID = iota
	ScreenHome
	ScreenLibrary
	ScreenTracks
	ScreenNowPlaying
	ScreenSearch
	ScreenPlayers
	ScreenOffline
	ScreenSettings
)

type App struct {
	cfg       *config.Config
	profile   platform.Profile
	store     *store.Store
	maClient  *ma.Client
	wsClient  *ma.WSClient
	offline   *offline.Manager
	engine    *audio.Engine
	backlight *rocknix.Backlight
	logWriter *logging.RotatingFileWriter

	display *sdl2.Display
	canvas  *gfx.Canvas
	fonts   *gfx.FontBank
	input   InputMapper
	battery *rocknix.BatteryMonitor

	screen  ScreenID
	stack   []ScreenID
	osk     *OSK
	running bool

	mu             sync.Mutex
	busy           bool
	busyTitle      string
	busyDetail     string
	toastText      string
	toastUntil     time.Time
	toastColor     color.RGBA
	volHUDUntil    time.Time
	lastActivity   time.Time
	pocketLocked   bool
	imgCache       map[string]image.Image
	inFlightCover  map[string]bool
	failedCover    map[string]time.Time
	coverSem       chan struct{}
	lastProbe       time.Time
	lastStatusTick  time.Time
	lastUpdateCheck time.Time
	updateInfo      *updater.ReleaseInfo
	updateModal     *updateModalState
	updateChecking  bool
	updateDL        bool
	updateDLBytes   int64
	updateDLTotal   int64
	updateDLErr     string
	relaunchBin     string
	lastLayoutSig   string
	activeSessions  []audio.ActiveSession
	sessionPicker   *sessionPickerState
	dirty           bool

	// Screens state
	setup    *setupState
	home     *homeState
	library  *libraryState
	tracks   *tracksState
	np       *nowPlayingState
	search   *searchState
	players  *playersState
	offScr   *offlineState
	settings *settingsState

	// Shared companion server (used by Setup + Thai Search QR)
	webSrv *websetup.Server
}

func NewApp(cfg *config.Config, st *store.Store, cli *ma.Client, offMgr *offline.Manager, eng *audio.Engine) (*App, error) {
	fonts, err := gfx.LoadEmbeddedFonts()
	if err != nil {
		return nil, err
	}
	a := &App{
		cfg:           cfg,
		profile:       platform.DetectForApp(cfg.AppDir()),
		store:         st,
		maClient:      cli,
		offline:       offMgr,
		engine:        eng,
		backlight:     rocknix.NewBacklight(),
		fonts:         fonts,
		canvas:        gfx.NewCanvas(DefaultScreenW, DefaultScreenH, fonts),
		battery:       rocknix.NewBatteryMonitor(10 * time.Second),
		imgCache:      map[string]image.Image{},
		inFlightCover: map[string]bool{},
		failedCover:   map[string]time.Time{},
		coverSem:      make(chan struct{}, 2),
		lastActivity:  time.Now(),
		dirty:         true,
		setup:         newSetupState(cfg),
		home:          &homeState{},
		library:       &libraryState{},
		tracks:        &tracksState{},
		np:            &nowPlayingState{},
		search:        &searchState{},
		players:       &playersState{},
		offScr:        &offlineState{},
		settings:      &settingsState{},
	}
	eng.SetCallbacks(func() { a.markDirty() }, func(uri, path string, size int64) {
		a.showToast("Cached offline: "+shortStr(uri, 24), colSuccess, 2*time.Second)
		a.markDirty()
	})
	eng.SetVolumeChangedCallback(func(_ int, _ bool) {
		a.showVolHUD()
	})

	if cfg.IsConfigured() {
		a.screen = ScreenHome
		a.startWSClient()
	} else {
		a.screen = ScreenSetup
		a.startPhoneServer()
	}
	return a, nil
}

func (a *App) SetLogWriter(w *logging.RotatingFileWriter) {
	a.mu.Lock()
	a.logWriter = w
	a.mu.Unlock()
}

func (a *App) startWSClient() {
	if a.wsClient != nil {
		a.wsClient.Close()
	}
	if !a.cfg.IsConfigured() {
		return
	}
	ws := ma.NewWSClient(a.cfg.ServerURL, a.cfg.Token, a.cfg.InsecureSkipVerify, func(ev ma.Event) {
		a.engine.HandleMAEvent(ev)
		a.markDirty()
	})
	a.wsClient = ws
	a.maClient.AttachWS(ws)
	ws.StartAutoReconnect(context.Background())
}

func (a *App) companionHooks() websetup.CompanionHooks {
	return websetup.CompanionHooks{
		Search: func(ctx context.Context, q string) ([]store.Track, error) {
			if q == "" {
				return nil, nil
			}
			var out []store.Track
			seen := map[string]bool{}
			if local, err := a.store.ListTracks(q, false, false, "", 20, 0); err == nil {
				for _, t := range local {
					seen[t.URI] = true
					out = append(out, t)
				}
			}
			if a.offline.IsOnline() {
				if res, err := a.maClient.Search(ctx, q, 20); err == nil {
					for _, mt := range res.Tracks {
						tr := a.offline.TrackFromMA(mt)
						if !seen[tr.URI] {
							seen[tr.URI] = true
							out = append(out, tr)
						}
					}
				}
			}
			return out, nil
		},
		PlayTrack: func(tr store.Track) {
			_ = a.store.UpsertTracks([]store.Track{tr})
			a.engine.PlayQueue([]store.Track{tr}, 0)
			a.showToast("Playing from Phone: "+shortStr(tr.Name, 22), colAccent, 2*time.Second)
		},
		AppendTrack: func(tr store.Track) {
			_ = a.store.UpsertTracks([]store.Track{tr})
			a.engine.AppendToQueue(tr)
			a.showToast("Queued from Phone: "+shortStr(tr.Name, 22), colAccent, 2*time.Second)
		},
		PinTrack: func(tr store.Track) {
			_ = a.offline.PinTrack(tr)
			a.showToast("Pinned offline: "+shortStr(tr.Name, 22), colSuccess, 2*time.Second)
		},
		NowPlaying: func() map[string]any {
			snap := a.engine.Snapshot()
			m := map[string]any{
				"state":      string(snap.State),
				"position_s": snap.PositionS,
				"duration_s": snap.DurationS,
				"source":     snap.Source,
				"volume":     snap.Volume,
			}
			if snap.Track != nil {
				m["title"] = snap.Track.Name
				m["artist"] = snap.Track.Artist
				m["album"] = snap.Track.Album
			}
			return m
		},
		Control: func(action string) {
			switch action {
			case "toggle":
				a.engine.TogglePlayPause()
			case "next":
				a.engine.Next()
			case "prev":
				a.engine.Previous()
			case "stop":
				a.engine.Stop()
			case "volup":
				a.engine.AdjustVolume(5)
			case "voldown":
				a.engine.AdjustVolume(-5)
			}
		},
		SDMusicDir:  a.cfg.MusicDir,
		OnSDChanged: func() (int, error) {
			n, err := a.offline.ScanSDMusic()
			a.markDirty()
			return n, err
		},
	}
}

func (a *App) openDisplayAndAudio() (*sdl2.Display, error) {
	if os.Getenv("SDL_GAMECONTROLLERCONFIG_FILE") == "" && a.profile.ControllerDB != "" {
		if _, err := os.Stat(a.profile.ControllerDB); err == nil {
			_ = os.Setenv("SDL_GAMECONTROLLERCONFIG_FILE", a.profile.ControllerDB)
		}
	}
	windowed := os.Getenv("MA_WINDOWED") == "1"
	disp, err := sdl2.OpenDisplay("MA-Sync", DefaultScreenW, DefaultScreenH, windowed)
	if err != nil {
		return nil, err
	}
	lw, lh := int(disp.Width), int(disp.Height)
	if a.canvas == nil || a.canvas.W != lw || a.canvas.H != lh {
		a.canvas = gfx.NewCanvas(lw, lh, a.fonts)
	}
	a.display = disp
	if sink, aerr := audio.NewSDLAudioSink(disp.Lib); aerr == nil {
		a.engine.SetSink(sink)
	} else {
		log.Printf("WARN: failed to open SDL audio device: %v", aerr)
	}
	a.refreshInputLayout()
	return disp, nil
}

func (a *App) refreshInputLayout() {
	var names, mappings []string
	if a.display != nil {
		names = a.display.ControllerNames
		mappings = a.display.ControllerMappings
	}
	swapAB, swapXY := ResolveFaceSwap(a.cfg.ButtonLayout, a.cfg.DeviceName, names, mappings)
	a.input.SwapAB, a.input.SwapXY = swapAB, swapXY
	a.input.SetBindings(a.cfg.ButtonBindings)
	sig := fmt.Sprintf("%s|%s|%v|%v|%v|%v|%d", a.cfg.ButtonLayout, a.cfg.DeviceName, names, mappings, swapAB, swapXY, len(a.cfg.ButtonBindings))
	if sig != a.lastLayoutSig {
		a.lastLayoutSig = sig
		logging.Info("UI", "input layout mode=%s device=%q controllers=%v mappings=%v swapAB=%v swapXY=%v customBinds=%d",
			a.cfg.ButtonLayout, a.cfg.DeviceName, names, mappings, a.input.SwapAB, a.input.SwapXY, len(a.cfg.ButtonBindings))
	}
}

func (a *App) Run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Guarantee backlight and OS notifications are restored on SIGINT/SIGTERM or normal exit.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		_ = a.backlight.Restore()
		rocknix.SuppressOSNotifications(false)
		a.running = false
	}()
	defer func() {
		signal.Stop(sigCh)
		_ = a.backlight.Restore()
		rocknix.SuppressOSNotifications(false)
		a.stopPhoneServer()
		a.engine.Close()
		if a.wsClient != nil {
			a.wsClient.Close()
		}
		if a.display != nil {
			a.display.Close()
			a.display = nil
		}
	}()

	disp, err := a.openDisplayAndAudio()
	if err != nil {
		return err
	}
	if a.profile.OSDType == "mako" && rocknix.SuppressOSNotifications(true) {
		logging.Info("UI", "suppressed ROCKNIX mako OS notifications while running")
	}
	a.display = disp
	a.running = true

	a.render()
	_ = a.display.Present(a.canvas.Img)
	a.dirty = false

	if a.cfg.IsConfigured() {
		go a.probeAndMaybeSync(true)
	}
	// Check for GitHub Releases update shortly after launch (non-blocking).
	go func() {
		time.Sleep(4 * time.Second)
		if a.running {
			a.checkForUpdateAsync(false)
		}
	}()
	// Always scan local SD card music asynchronously on startup.
	go func() {
		if n, err := a.offline.ScanSDMusic(); err == nil && n > 0 {
			log.Printf("scanned %d local SD card tracks", n)
			a.markDirty()
		}
	}()

	for a.running {
		if a.cfg.IsConfigured() && time.Since(a.lastProbe) >= 15*time.Second && !a.isBusy() {
			a.lastProbe = time.Now()
			go a.probeAndMaybeSync(false)
		}
		if !a.lastUpdateCheck.IsZero() && time.Since(a.lastUpdateCheck) >= 15*time.Minute && !a.updateChecking && !a.updateDL && a.updateModal == nil {
			a.checkForUpdateAsync(false)
		}
		if a.settings != nil && a.settings.captureActionKey != "" && time.Now().After(a.settings.captureDeadline) {
			a.settings.captureActionKey = ""
			a.settings.captureActionLabel = ""
			a.showToast("Bind timed out", colMuted, 2*time.Second)
			a.markDirty()
		}
		if time.Since(a.lastStatusTick) >= 1*time.Second {
			a.lastStatusTick = time.Now()
			snap := a.engine.Snapshot()
			if snap.State == audio.StatePlaying || snap.State == audio.StateBuffering || snap.State == audio.StateLoading || snap.Seeking || a.screen == ScreenNowPlaying || a.pocketLocked {
				a.markDirty()
			}
			// Auto screen-off / pocket lock timer
			if !a.pocketLocked && a.cfg.AutoScreenOffSec > 0 && time.Since(a.lastActivity) >= time.Duration(a.cfg.AutoScreenOffSec)*time.Second {
				a.enterPocketLock()
			}
		}

		now := a.display.Lib.GetTicks()
		ev, ok := a.display.Lib.WaitEventTimeout(33)
		if ok {
			a.processSDLEvent(ev, now)
			for {
				nev, nok := a.display.Lib.PollEvent()
				if !nok {
					break
				}
				a.processSDLEvent(nev, a.display.Lib.GetTicks())
			}
		} else if !a.pocketLocked {
			if act := a.input.PollRepeat(now); act != ActionNone {
				a.handleAction(act)
				a.dirty = true
			}
		}

		a.mu.Lock()
		if a.toastText != "" && time.Now().After(a.toastUntil) {
			a.toastText = ""
			a.dirty = true
		}
		if !a.volHUDUntil.IsZero() && time.Now().After(a.volHUDUntil) {
			a.volHUDUntil = time.Time{}
			a.dirty = true
		}
		needDraw := (a.dirty || a.busy) && !a.pocketLocked
		a.dirty = false
		a.mu.Unlock()

		if needDraw {
			a.render()
			_ = a.display.Present(a.canvas.Img)
		}
	}
	if a.relaunchBin != "" {
		bin := a.relaunchBin
		_ = a.backlight.Restore()
		rocknix.SuppressOSNotifications(false)
		a.stopPhoneServer()
		a.engine.Close()
		if a.wsClient != nil {
			a.wsClient.Close()
		}
		if a.display != nil {
			a.display.Close()
			a.display = nil
		}
		logging.Info("UPDATE", "relaunching updated binary: %s", bin)
		return syscall.Exec(bin, os.Args, os.Environ())
	}
	return nil
}

func (a *App) checkForUpdateAsync(manual bool) {
	a.mu.Lock()
	if a.updateChecking || a.updateDL {
		a.mu.Unlock()
		return
	}
	a.updateChecking = true
	a.lastUpdateCheck = time.Now()
	a.updateDLErr = ""
	a.mu.Unlock()
	a.markDirty()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		info, err := updater.CheckLatest(ctx, a.cfg.UpdateRepo, version.AppVersion, a.profile.AssetKey, a.cfg.SkippedVersion)
		a.mu.Lock()
		a.updateChecking = false
		if err == nil && info != nil {
			a.updateInfo = info
		}
		a.mu.Unlock()
		if err != nil {
			logging.Warn("UPDATE", "check failed: %v", err)
			if !manual {
				// Retry in ~60s after transient boot/DNS error instead of waiting 15m.
				a.mu.Lock()
				a.lastUpdateCheck = time.Now().Add(-14 * time.Minute)
				a.mu.Unlock()
			} else {
				a.showToast("Update check failed: "+shortStr(err.Error(), 36), colWarn, 3*time.Second)
			}
			a.markDirty()
			return
		}
		if info.HasUpdate && (manual || !info.Skipped) {
			logging.Info("UPDATE", "new release available: %s -> %s (%s)", version.AppVersion, info.LatestVersion, info.AssetName)
			a.mu.Lock()
			if a.screen != ScreenSetup {
				a.updateModal = &updateModalState{Info: info, Cursor: 0}
			}
			a.mu.Unlock()
		} else if manual {
			if info.HasUpdate && info.Skipped {
				a.mu.Lock()
				a.updateModal = &updateModalState{Info: info, Cursor: 0}
				a.mu.Unlock()
			} else {
				a.showToast("Up to date (v"+version.AppVersion+")", colSuccess, 2500*time.Millisecond)
			}
		}
		a.markDirty()
	}()
}

type updateModalState struct {
	Info   *updater.ReleaseInfo
	Cursor int // 0: Download & Install, 1: Skip this version, 2: Later
}

type sessionPickerState struct {
	Sessions []audio.ActiveSession
	Cursor   int
}

func (a *App) handleUpdateModal(act Action) {
	a.mu.Lock()
	um := a.updateModal
	dl := a.updateDL
	a.mu.Unlock()
	if dl || um == nil || um.Info == nil {
		return
	}
	switch act {
	case ActionUp:
		if um.Cursor > 0 {
			um.Cursor--
		}
	case ActionDown:
		if um.Cursor < 2 {
			um.Cursor++
		}
	case ActionBack:
		a.mu.Lock()
		a.updateModal = nil
		a.updateDLErr = ""
		a.mu.Unlock()
	case ActionConfirm:
		info := um.Info
		switch um.Cursor {
		case 0:
			a.startInstallUpdate()
		case 1:
			a.cfg.SkippedVersion = info.LatestVersion
			_ = a.cfg.Save()
			a.mu.Lock()
			a.updateModal = nil
			a.updateDLErr = ""
			a.mu.Unlock()
			a.showToast("Skipped v"+info.LatestVersion, colMuted, 2*time.Second)
		case 2:
			a.mu.Lock()
			a.updateModal = nil
			a.updateDLErr = ""
			a.mu.Unlock()
		}
	}
}

func (a *App) renderGlobalUpdateModal(c *gfx.Canvas) {
	a.mu.Lock()
	um := a.updateModal
	info := a.updateInfo
	if um != nil && um.Info != nil {
		info = um.Info
	}
	dl := a.updateDL
	doneB := a.updateDLBytes
	totB := a.updateDLTotal
	dlErr := a.updateDLErr
	cursor := 0
	if um != nil {
		cursor = um.Cursor
	}
	a.mu.Unlock()
	if info == nil {
		return
	}

	opts := []string{"Download & Install", "Skip v" + info.LatestVersion, "Later"}
	c.FillRect(0, 0, c.W, c.H, colOverlay)
	mw := minInt(500, c.W-36)
	mh := 162 + len(opts)*34 + 14
	if dl {
		mh = 186
	}
	mx := (c.W - mw) / 2
	my := (c.H - mh) / 2
	c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
	c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)
	c.DrawTextClipped(mx+20, my+30, mw-40, fmt.Sprintf("Update Available: v%s -> v%s", info.CurrentVersion, info.LatestVersion), 15.5, true, colAccent)
	c.DrawTextClipped(mx+20, my+49, mw-40, fmt.Sprintf("%s (%s)", info.AssetName, formatBytes(info.AssetSize)), 10.5, false, colMuted)

	ny := my + 70
	if len(info.ShortNotes) > 0 {
		for i := 0; i < len(info.ShortNotes) && i < 4; i++ {
			c.DrawTextClipped(mx+22, ny, mw-44, "• "+info.ShortNotes[i], 11, false, colText)
			ny += 18
		}
	} else {
		c.DrawTextClipped(mx+22, ny, mw-44, "New release ready to download and install.", 11, false, colText)
	}

	if dl {
		pct := 0.0
		if totB > 0 {
			pct = float64(doneB) / float64(totB)
		}
		c.DrawTextClipped(mx+20, my+mh-44, mw-40, fmt.Sprintf("Downloading v%s... %s / %s (%.0f%%)", info.LatestVersion, formatBytes(doneB), formatBytes(totB), pct*100), 11.5, true, colAccent)
		c.DrawProgressBar(mx+20, my+mh-28, mw-40, 14, pct, colCard, colAccent)
		return
	}
	if dlErr != "" {
		c.DrawTextClipped(mx+20, my+138, mw-40, "Error: "+dlErr, 10.5, true, colDanger)
	}
	baseY := my + 150
	for i, opt := range opts {
		oy := baseY + i*34
		bg := colCard
		fg := colText
		if i == cursor {
			bg = colCardSel
			fg = colAccent
		}
		c.FillRoundRect(mx+16, oy, mw-32, 28, 6, bg)
		if i == cursor {
			c.StrokeRoundRect(mx+16, oy, mw-32, 28, 6, colAccent)
		}
		c.DrawTextClipped(mx+28, oy+19, mw-56, opt, 12, i == cursor, fg)
	}
}

func (a *App) buildActiveSessions(ctx context.Context) []audio.ActiveSession {
	if !a.offline.IsOnline() {
		return nil
	}
	players, err := a.maClient.ListPlayers(ctx)
	if err != nil {
		return nil
	}
	queues, err := a.maClient.ListQueues(ctx)
	if err != nil {
		return nil
	}
	pmap := make(map[string]ma.PlayerState, len(players))
	for _, p := range players {
		pmap[p.PlayerID] = p
	}
	var out []audio.ActiveSession
	for _, q := range queues {
		if !strings.EqualFold(q.State, "playing") || q.CurrentItem == nil {
			continue
		}
		p, ok := pmap[q.QueueID]
		if ok && a.engine.IsStaleSelfDuplicate(p) {
			continue
		}
		isSelf := ok && a.engine.IsThisDevicePlayer(p)
		var tr store.Track
		durS := int(q.CurrentItem.Duration + 0.5)
		if q.CurrentItem.MediaItem != nil {
			tr = a.offline.TrackFromMA(*q.CurrentItem.MediaItem)
			if durS == 0 {
				durS = tr.DurationS
			}
		} else {
			name, artist := ma.CleanTrackDisplay(q.CurrentItem.Name, "", nil)
			imgURL := ma.BestImageURL(a.cfg.ServerURL, q.CurrentItem.Image, ma.MediaMetadata{})
			tr = store.Track{
				URI:       q.CurrentItem.URI,
				Name:      name,
				Artist:    artist,
				DurationS: durS,
				ImageURL:  imgURL,
			}
		}
		if tr.Name == "" {
			continue
		}
		pName := q.DisplayName
		vol, muted := a.engine.Snapshot().Volume, a.engine.Snapshot().Muted
		if ok {
			pName = p.Label()
			vol = p.VolumeLevel
			muted = p.VolumeMuted
		}
		if isSelf {
			pName = "This Device"
		}
		out = append(out, audio.ActiveSession{
			QueueID:      q.QueueID,
			PlayerID:     q.QueueID,
			PlayerName:   pName,
			IsThisDevice: isSelf,
			State:        "playing",
			Track:        tr,
			ElapsedS:     int(q.ElapsedTime),
			DurationS:    durS,
			Volume:       vol,
			Muted:        muted,
			Shuffle:      q.Shuffle,
			RepeatMode:   q.RepeatMode,
		})
	}
	return out
}

func (a *App) detectActiveSessions(ctx context.Context, autoAttach bool) {
	sessions := a.buildActiveSessions(ctx)
	a.mu.Lock()
	a.activeSessions = sessions
	a.mu.Unlock()
	if autoAttach && len(sessions) == 1 && a.engine.Snapshot().Track == nil {
		logging.Info("PLAY", "auto-attached active MA session on %q: %s", sessions[0].PlayerName, sessions[0].Track.Name)
		a.engine.AttachSession(sessions[0])
	}
	a.markDirty()
}

func (a *App) openNowPlaying() {
	a.mu.Lock()
	sessions := append([]audio.ActiveSession(nil), a.activeSessions...)
	a.mu.Unlock()
	if len(sessions) > 1 {
		a.mu.Lock()
		a.sessionPicker = &sessionPickerState{Sessions: sessions, Cursor: 0}
		a.dirty = true
		a.mu.Unlock()
		return
	}
	if len(sessions) == 1 && a.engine.Snapshot().Track == nil {
		a.engine.AttachSession(sessions[0])
	}
	a.pushScreen(ScreenNowPlaying)
}

func (a *App) handleSessionPicker(act Action) {
	a.mu.Lock()
	sp := a.sessionPicker
	a.mu.Unlock()
	if sp == nil {
		return
	}
	switch act {
	case ActionBack:
		a.mu.Lock()
		a.sessionPicker = nil
		a.mu.Unlock()
	case ActionUp:
		if sp.Cursor > 0 {
			sp.Cursor--
		} else {
			sp.Cursor = len(sp.Sessions) - 1
		}
	case ActionDown:
		sp.Cursor = (sp.Cursor + 1) % len(sp.Sessions)
	case ActionConfirm:
		sess := sp.Sessions[sp.Cursor]
		a.mu.Lock()
		a.sessionPicker = nil
		a.mu.Unlock()
		a.engine.AttachSession(sess)
		a.pushScreen(ScreenNowPlaying)
	}
}

func (a *App) renderSessionPicker(c *gfx.Canvas) {
	a.mu.Lock()
	sp := a.sessionPicker
	a.mu.Unlock()
	if sp == nil {
		return
	}
	c.FillRect(0, 0, c.W, c.H, colOverlay)
	mw := minInt(520, c.W-36)
	rowH := 44
	mh := minInt(c.H-60, 86+len(sp.Sessions)*rowH)
	mx := (c.W - mw) / 2
	my := (c.H - mh) / 2
	c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
	c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)
	c.DrawTextClipped(mx+20, my+30, mw-40, fmt.Sprintf("Multiple Speakers Playing (%d)", len(sp.Sessions)), 15.5, true, colAccent)
	c.DrawTextClipped(mx+20, my+48, mw-40, "Choose which speaker to open in Now Playing:", 11, false, colMuted)
	for i, s := range sp.Sessions {
		ry := my + 64 + i*rowH
		if ry+rowH > my+mh-12 {
			break
		}
		bg := colCard
		if i == sp.Cursor {
			bg = colCardSel
		}
		c.FillRoundRect(mx+16, ry, mw-32, rowH-6, 7, bg)
		if i == sp.Cursor {
			c.StrokeRoundRect(mx+16, ry, mw-32, rowH-6, 7, colAccent)
		}
		c.DrawTextClipped(mx+28, ry+17, mw-120, s.PlayerName, 12.5, true, colText)
		c.DrawTextClipped(mx+28, ry+32, mw-70, s.Track.Name, 10.5, false, colAccent)
		c.DrawPill(mx+mw-84, ry+10, "PLAYING", colSuccess, colText, 9.5)
	}
}

func (a *App) startInstallUpdate() {
	a.mu.Lock()
	info := a.updateInfo
	if info == nil || !info.HasUpdate || a.updateDL {
		a.mu.Unlock()
		return
	}
	a.updateDL = true
	a.updateDLBytes = 0
	a.updateDLTotal = info.AssetSize
	a.updateDLErr = ""
	a.mu.Unlock()
	a.markDirty()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		dlDir := filepath.Join(a.cfg.AppDir(), "updates")
		dest := filepath.Join(dlDir, info.AssetName)
		err := updater.DownloadAsset(ctx, info, dest, func(done, total int64) {
			a.mu.Lock()
			a.updateDLBytes = done
			a.updateDLTotal = total
			a.mu.Unlock()
			a.markDirty()
		})
		if err != nil {
			a.mu.Lock()
			a.updateDL = false
			a.updateDLErr = err.Error()
			a.mu.Unlock()
			logging.Error("UPDATE", "download failed: %v", err)
			a.markDirty()
			return
		}
		binPath, aerr := updater.ApplyZipUpdate(dest, a.cfg.AppDir())
		_ = os.Remove(dest)
		if aerr != nil {
			a.mu.Lock()
			a.updateDL = false
			a.updateDLErr = aerr.Error()
			a.mu.Unlock()
			logging.Error("UPDATE", "apply failed: %v", aerr)
			a.markDirty()
			return
		}
		logging.Info("UPDATE", "installed v%s -> %s", info.LatestVersion, binPath)
		a.cfg.SkippedVersion = ""
		_ = a.cfg.Save()
		a.mu.Lock()
		a.updateDL = false
		a.updateModal = nil
		a.relaunchBin = binPath
		a.mu.Unlock()
		a.running = false
	}()
}

func (a *App) processSDLEvent(ev sdl2.Event, now uint32) {
	switch ev.Type {
	case sdl2.WINDOWEVENT:
		a.dirty = true
	case sdl2.CONTROLLERDEVICEADDED, sdl2.CONTROLLERDEVICEREMOVED:
		a.display.OpenAllControllers()
		a.refreshInputLayout()
	}
	if a.screen == ScreenSettings && a.settings != nil && a.settings.showButtonBind {
		if a.interceptButtonBindSDLEvent(ev) {
			a.dirty = true
			return
		}
	}
	hasGC := a.display != nil && len(a.display.Controllers) > 0
	act := a.input.MapEvent(ev, now, hasGC)
	if act != ActionNone {
		a.handleAction(act)
		a.dirty = true
	}
}

func (a *App) probeAndMaybeSync(startup bool) {
	ctx := context.Background()
	online, transitioned := a.offline.CheckOnline(ctx)
	a.markDirty()
	if !online {
		return
	}
	// Always flush queued offline actions on reconnect and refresh active MA sessions.
	if transitioned || startup {
		if f, _ := a.offline.FlushPendingOps(ctx); f > 0 {
			a.showToast(fmt.Sprintf("Synced %d offline action(s)", f), colSuccess, 2*time.Second)
		}
		go a.detectActiveSessions(ctx, startup)
	}
	if startup && a.cfg.AutoSyncOnStartup {
		a.runTask("Syncing Library", "Fetching Music Assistant catalog...", func(say func(string)) {
			if err := a.offline.SyncCatalog(ctx, say); err != nil {
				a.showToast("Sync error: "+err.Error(), colDanger, 3*time.Second)
				return
			}
			a.showToast("Library synced", colSuccess, 2*time.Second)
		})
	}
}

func (a *App) isBusy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy
}

func (a *App) markDirty() {
	a.mu.Lock()
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) showToast(msg string, col color.RGBA, dur time.Duration) {
	a.mu.Lock()
	a.toastText = msg
	a.toastColor = col
	a.toastUntil = time.Now().Add(dur)
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) showVolHUD() {
	a.mu.Lock()
	a.volHUDUntil = time.Now().Add(1500 * time.Millisecond)
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) runTask(title, detail string, fn func(progress func(string))) {
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return
	}
	a.busy = true
	a.busyTitle = title
	a.busyDetail = detail
	a.dirty = true
	a.mu.Unlock()

	go func() {
		defer func() {
			a.mu.Lock()
			a.busy = false
			a.dirty = true
			a.mu.Unlock()
		}()
		fn(func(msg string) {
			a.mu.Lock()
			a.busyDetail = msg
			a.dirty = true
			a.mu.Unlock()
		})
	}()
}

func (a *App) pushScreen(id ScreenID) {
	a.stack = append(a.stack, a.screen)
	a.screen = id
	a.dirty = true
}

func (a *App) popScreen() {
	if len(a.stack) == 0 {
		a.running = false
		return
	}
	a.screen = a.stack[len(a.stack)-1]
	a.stack = a.stack[:len(a.stack)-1]
	a.dirty = true
}

func (a *App) openOSK(title, initial string, mask bool, onDone func(string)) {
	a.osk = &OSK{
		Title:    title,
		Value:    initial,
		Mask:     mask,
		OnDone:   func(v string) { a.osk = nil; onDone(v); a.dirty = true },
		OnCancel: func() { a.osk = nil; a.dirty = true },
	}
	a.dirty = true
}

func (a *App) cachedImage(path string) image.Image {
	if path == "" {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	key := fmt.Sprintf("%s|%d", path, fi.ModTime().UnixNano())
	a.mu.Lock()
	img, ok := a.imgCache[key]
	a.mu.Unlock()
	if ok {
		return img
	}
	loaded, err := gfx.LoadImage(path)
	if err != nil {
		return nil
	}
	a.mu.Lock()
	if len(a.imgCache) > 80 {
		a.imgCache = map[string]image.Image{}
	}
	a.imgCache[key] = loaded
	a.mu.Unlock()
	return loaded
}

func (a *App) ensureCoverAsync(url string, onReady func(localPath string)) {
	if url == "" || !a.offline.IsOnline() {
		return
	}
	a.mu.Lock()
	if a.inFlightCover[url] {
		a.mu.Unlock()
		return
	}
	if failAt, ok := a.failedCover[url]; ok && time.Since(failAt) < 60*time.Second {
		a.mu.Unlock()
		return
	}
	a.inFlightCover[url] = true
	a.mu.Unlock()
	go func() {
		a.coverSem <- struct{}{}
		defer func() {
			<-a.coverSem
			a.mu.Lock()
			delete(a.inFlightCover, url)
			a.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		path, err := a.offline.EnsureCover(ctx, url)
		if err != nil {
			a.mu.Lock()
			a.failedCover[url] = time.Now()
			a.mu.Unlock()
			logging.Warn("COVER", "async cover failed %s: %v", url, err)
			return
		}
		a.mu.Lock()
		delete(a.failedCover, url)
		a.mu.Unlock()
		if onReady != nil {
			onReady(path)
		}
		a.markDirty()
	}()
}

func (a *App) handleAction(act Action) {
	if act == ActionQuit {
		a.running = false
		return
	}
	// Pocket lock intercepts all actions except unlock, volume, and optional L1/R1 skip.
	if a.pocketLocked {
		a.handlePocketAction(act)
		return
	}
	a.lastActivity = time.Now()

	switch act {
	case ActionVolUp:
		if a.engine.UsesRocknixVolume() {
			if !a.engine.SyncOSVolumeNow() {
				a.engine.AdjustVolume(5)
			}
		} else {
			a.engine.AdjustVolume(5)
		}
		a.showVolHUD()
		return
	case ActionVolDown:
		if a.engine.UsesRocknixVolume() {
			if !a.engine.SyncOSVolumeNow() {
				a.engine.AdjustVolume(-5)
			}
		} else {
			a.engine.AdjustVolume(-5)
		}
		a.showVolHUD()
		return
	case ActionMute:
		snap := a.engine.Snapshot()
		a.engine.SetMuted(!snap.Muted)
		a.showVolHUD()
		return
	case ActionGuide:
		if a.screen != ScreenSetup && a.osk == nil {
			a.enterPocketLock()
			return
		}
	}

	if a.isBusy() {
		return
	}
	a.mu.Lock()
	hasUpdModal := a.updateModal != nil || a.updateDL
	hasSessPicker := a.sessionPicker != nil
	a.mu.Unlock()
	if hasUpdModal {
		a.handleUpdateModal(act)
		return
	}
	if hasSessPicker {
		a.handleSessionPicker(act)
		return
	}
	if a.osk != nil {
		a.osk.Handle(act)
		return
	}

	switch a.screen {
	case ScreenSetup:
		a.handleSetup(act)
	case ScreenHome:
		a.handleHome(act)
	case ScreenLibrary:
		a.handleLibrary(act)
	case ScreenTracks:
		a.handleTracks(act)
	case ScreenNowPlaying:
		a.handleNowPlaying(act)
	case ScreenSearch:
		a.handleSearch(act)
	case ScreenPlayers:
		a.handlePlayers(act)
	case ScreenOffline:
		a.handleOffline(act)
	case ScreenSettings:
		a.handleSettings(act)
	}
}

func (a *App) hasMiniPlayer() bool {
	if a.screen == ScreenNowPlaying || a.screen == ScreenSetup {
		return false
	}
	return a.engine.Snapshot().Track != nil
}

func (a *App) bottomInset() int {
	if a.hasMiniPlayer() {
		return 34 + 44
	}
	return 34
}

func (a *App) drawHeader(title string) {
	c := a.canvas
	c.FillRect(0, 0, c.W, 44, colHeaderBg)
	c.FillRect(0, 43, c.W, 1, colBorder)
	x := c.W - 12
	if a.cfg.ShowHeaderClock {
		nowStr := time.Now().Local().Format("15:04")
		tw := a.fonts.MeasureWidth(nowStr, 12, true)
		x -= tw
		c.DrawText(x, 27, nowStr, 12, true, colText)
		x -= 10
	}
	if a.cfg.ShowHeaderBattery {
		info := a.battery.Read()
		if info.Present {
			txt := fmt.Sprintf("%d%%", info.Capacity)
			if info.Charging {
				txt = "+" + txt
			}
			col := colSuccess
			if info.Charging {
				col = colAccent
			} else if info.Capacity < 20 {
				col = colDanger
			} else if info.Capacity <= 40 {
				col = colWarn
			}
			tw := a.fonts.MeasureWidth(txt, 11, true)
			x -= tw
			c.DrawText(x, 27, txt, 11, true, col)
			x -= 10
		}
	}
	if a.cfg.IsConfigured() {
		label, bg, fg := "OFFLINE", colWarnDim, colWarn
		if a.offline.IsOnline() {
			label, bg, fg = "CLOUD", colSuccess, colText
		}
		tw := a.fonts.MeasureWidth(label, 10.5, true) + 14
		x -= tw
		c.DrawPill(x, 12, label, bg, fg, 10.5)
		x -= 8
	}
	c.DrawTextClipped(14, 29, maxInt(100, x-20), title, 17, true, colText)
}

func (a *App) drawMiniPlayer() {
	if !a.hasMiniPlayer() {
		return
	}
	c := a.canvas
	snap := a.engine.Snapshot()
	if snap.Track == nil {
		return
	}
	y := c.H - 34 - 44
	c.FillRect(0, y, c.W, 44, colPanel)
	c.FillRect(0, y, c.W, 1, colAccent)
	// Cover or icon
	if img := a.cachedImage(snap.Track.LocalCover); img != nil {
		c.BlitImageFit(img, 10, y+5, 34, 34)
	} else {
		gfx.DrawMusicIcon(c, "nowplaying", 10, y+5, 34)
		if snap.Track.ImageURL != "" {
			uri := snap.Track.URI
			a.ensureCoverAsync(snap.Track.ImageURL, func(lp string) {
				_ = a.store.SetTrackLocalCover(uri, lp)
				a.engine.SetTrackLocalCover(uri, lp)
			})
		}
	}
	stateTxt := "▶"
	switch {
	case snap.State == audio.StatePaused:
		stateTxt = "❚❚"
	case snap.Seeking || snap.State == audio.StateLoading || snap.State == audio.StateBuffering || snap.Buffering:
		stateTxt = "…"
	}
	c.DrawTextClipped(52, y+19, c.W-170, snap.Track.Name, 12.5, true, colText)
	c.DrawTextClipped(52, y+35, c.W-170, snap.Track.Artist, 10.5, false, colMuted)
	badge := strings.ToUpper(snap.Source)
	switch {
	case snap.Seeking:
		badge = "SEEKING"
	case snap.State == audio.StateLoading:
		badge = "LOADING"
	case snap.State == audio.StateBuffering || snap.Buffering:
		badge = "BUFFERING"
	default:
		if snap.Codec != "" {
			badge += " · " + strings.ToUpper(snap.Codec)
		}
	}
	bw := a.fonts.MeasureWidth(badge, 9.5, true) + 14
	c.DrawPill(c.W-bw-38, y+11, badge, colCardSel, colAccent, 9.5)
	c.DrawText(c.W-26, y+27, stateTxt, 14, true, colAccent)
}

func (a *App) drawFooter(legend string) {
	c := a.canvas
	c.FillRect(0, c.H-34, c.W, 34, colHeaderBg)
	c.FillRect(0, c.H-34, c.W, 1, colBorder)
	c.DrawTextClipped(14, c.H-12, c.W-28, legend, 11, false, colMuted)
}

func (a *App) render() {
	c := a.canvas
	c.Clear(colBg)
	switch a.screen {
	case ScreenSetup:
		a.renderSetup(c)
	case ScreenHome:
		a.renderHome(c)
	case ScreenLibrary:
		a.renderLibrary(c)
	case ScreenTracks:
		a.renderTracks(c)
	case ScreenNowPlaying:
		a.renderNowPlaying(c)
	case ScreenSearch:
		a.renderSearch(c)
	case ScreenPlayers:
		a.renderPlayers(c)
	case ScreenOffline:
		a.renderOffline(c)
	case ScreenSettings:
		a.renderSettings(c)
	}
	a.drawMiniPlayer()

	if a.osk != nil {
		a.osk.Render(c)
	}
	a.mu.Lock()
	showSessPicker := a.sessionPicker != nil
	showUpdModal := a.updateModal != nil || a.updateDL
	a.mu.Unlock()
	if showSessPicker {
		a.renderSessionPicker(c)
	}
	if showUpdModal {
		a.renderGlobalUpdateModal(c)
	}

	a.mu.Lock()
	busy, bt, bd := a.busy, a.busyTitle, a.busyDetail
	toast, tc := a.toastText, a.toastColor
	volHUD := !a.volHUDUntil.IsZero() && time.Now().Before(a.volHUDUntil)
	a.mu.Unlock()

	if volHUD {
		snap := a.engine.Snapshot()
		vw := 210
		vx := (c.W - vw) / 2
		vy := 54
		c.FillRoundRect(vx, vy, vw, 42, 10, colPanel)
		c.StrokeRoundRect(vx, vy, vw, 42, 10, colAccent)
		lbl := fmt.Sprintf("Volume %d%%", snap.Volume)
		if snap.Muted {
			lbl = "MUTED"
		}
		c.DrawText(vx+14, vy+18, lbl, 11.5, true, colText)
		c.DrawProgressBar(vx+14, vy+26, vw-28, 8, float64(snap.Volume)/100.0, colCard, colAccent)
	}
	if toast != "" && !busy {
		tw := minInt(c.W-40, a.fonts.MeasureWidth(toast, 12.5, true)+28)
		tx := (c.W - tw) / 2
		ty := c.H - a.bottomInset() - 36
		c.FillRoundRect(tx, ty, tw, 28, 8, tc)
		c.DrawTextClipped(tx+14, ty+19, tw-28, toast, 12.5, true, colBg)
	}
	if busy {
		c.FillRect(0, 0, c.W, c.H, colOverlay)
		mw := minInt(440, c.W-48)
		mh := 116
		mx, my := (c.W-mw)/2, (c.H-mh)/2
		c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
		c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)
		c.DrawTextClipped(mx+20, my+32, mw-40, bt, 16, true, colText)
		c.DrawTextClipped(mx+20, my+58, mw-40, bd, 12, false, colMuted)
		pulse := float64(time.Now().UnixMilli()%1200) / 1200.0
		c.DrawProgressBar(mx+20, my+78, mw-40, 12, pulse, colCard, colAccent)
	}
	if a.pocketLocked {
		a.renderPocketOverlay(c)
	}
}

func formatDuration(sec int) string {
	if sec < 0 {
		sec = 0
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

func formatBytes(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func shortStr(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
