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
	updateChecking  bool
	updateDL        bool
	updateDLBytes   int64
	updateDLTotal   int64
	updateDLErr     string
	relaunchBin     string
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
	a.input.SwapAB, a.input.SwapXY = ResolveFaceSwap(a.cfg.ButtonLayout, a.cfg.DeviceName, names, mappings)
	logging.Info("UI", "input layout mode=%s device=%q controllers=%v mappings=%v swapAB=%v swapXY=%v",
		a.cfg.ButtonLayout, a.cfg.DeviceName, names, mappings, a.input.SwapAB, a.input.SwapXY)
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
		time.Sleep(5 * time.Second)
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
		if !a.lastUpdateCheck.IsZero() && time.Since(a.lastUpdateCheck) >= 30*time.Minute && !a.updateChecking && !a.updateDL {
			a.checkForUpdateAsync(false)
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
			if manual {
				a.showToast("Update check failed: "+shortStr(err.Error(), 36), colWarn, 3*time.Second)
			}
			a.markDirty()
			return
		}
		if info.HasUpdate && !info.Skipped {
			logging.Info("UPDATE", "new release available: %s -> %s (%s)", version.AppVersion, info.LatestVersion, info.AssetName)
			a.showToast("Update v"+info.LatestVersion+" available (Settings)", colAccent, 4*time.Second)
			if manual && a.settings != nil {
				a.settings.showUpdate = true
			}
		} else if manual {
			if info.HasUpdate && info.Skipped && a.settings != nil {
				a.settings.showUpdate = true
			} else {
				a.showToast("Up to date (v"+version.AppVersion+")", colSuccess, 2500*time.Millisecond)
			}
		}
		a.markDirty()
	}()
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
		a.mu.Lock()
		a.updateDL = false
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
	// Always flush queued offline actions on reconnect.
	if transitioned || startup {
		if f, _ := a.offline.FlushPendingOps(ctx); f > 0 {
			a.showToast(fmt.Sprintf("Synced %d offline action(s)", f), colSuccess, 2*time.Second)
		}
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
