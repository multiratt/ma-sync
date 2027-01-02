package ui

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"ma-rocknix/internal/audio"
	"ma-rocknix/internal/config"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/offline"
	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui/sdl2"
	"ma-rocknix/internal/updater"
)

func TestRenderAllScreensAndThaiText(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default(dir)
	cfg.ServerURL = "https://ma.local"
	cfg.Token = "tok"
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_ = st.UpsertTracks([]store.Track{
		{URI: "library://track/1", ItemID: "1", Provider: "library", Name: "เพลงรักในสายฝน", Artist: "ศิลปินไทย", Album: "อัลบั้มทดสอบ", DurationS: 215, Favorite: true},
	})
	_ = st.UpsertPlaylists([]store.Playlist{
		{URI: "library://playlist/1", ItemID: "1", Provider: "library", Name: "เพลย์ลิสต์โปรด", Owner: "alice", TrackCount: 1},
	})
	_ = st.SetCollectionTracks("library://playlist/1", []store.Track{
		{URI: "library://track/1", ItemID: "1", Provider: "library", Name: "เพลงรักในสายฝน", Artist: "ศิลปินไทย", Album: "อัลบั้มทดสอบ", DurationS: 215, Favorite: true},
	})

	cli := ma.NewClient(cfg.ServerURL, cfg.Token, false)
	off := offline.NewManager(cfg, st, cli)
	eng := audio.NewEngine(cfg, st, cli, off.IsOnline)
	defer eng.Close()

	app, err := NewApp(cfg, st, cli, off, eng)
	if err != nil {
		t.Fatal(err)
	}
	defer app.stopPhoneServer()

	// Exercise rendering every screen at 640x480 without panics.
	screens := []ScreenID{ScreenHome, ScreenLibrary, ScreenTracks, ScreenNowPlaying, ScreenSearch, ScreenPlayers, ScreenOffline, ScreenSettings, ScreenSetup}
	app.openLibrary(libPlaylists)
	app.openTracksView("เพลย์ลิสต์โปรด", trackSourceCollection, "library://playlist/1")
	for _, scr := range screens {
		app.screen = scr
		app.render()
	}

	// Verify all 4 Offline Manager tabs render cleanly
	app.openOfflineScreen()
	for tab := 0; tab < 4; tab++ {
		app.offScr.tab = tab
		app.render()
	}

	// Verify all 4 Settings category tabs render cleanly
	app.openSettings()
	for tab := 0; tab < 4; tab++ {
		app.settings.tab = tab
		app.settings.cursor = 0
		app.settings.scroll = 0
		app.render()
	}
	// Verify L1/R1 tab cycling in Settings
	app.settings.tab = 0
	app.handleSettings(ActionR1)
	if app.settings.tab != 1 {
		t.Fatalf("expected R1 to move Settings tab to 1, got %d", app.settings.tab)
	}
	app.handleSettings(ActionL1)
	if app.settings.tab != 0 {
		t.Fatalf("expected L1 to move Settings tab back to 0, got %d", app.settings.tab)
	}

	// Verify Now Playing Classic + Full Cover modes (with real cover PNG) & Queue/Controls overlay
	coverPath := filepath.Join(dir, "cover.png")
	covImg := image.NewRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			covImg.SetRGBA(x, y, color.RGBA{uint8(x * 2), uint8(y * 2), 160, 255})
		}
	}
	if f, ferr := os.Create(coverPath); ferr == nil {
		_ = png.Encode(f, covImg)
		_ = f.Close()
	}
	tr := store.Track{
		URI: "library://track/1", ItemID: "1", Provider: "library",
		Name: "เพลงรักในสายฝน", Artist: "ศิลปินไทย", Album: "อัลบั้มทดสอบ",
		DurationS: 215, Favorite: true, LocalCover: coverPath,
	}
	app.engine.PlayQueue([]store.Track{tr}, 0)
	app.screen = ScreenNowPlaying
	app.cfg.NowPlayingStyle = "classic"
	app.render()
	app.cfg.NowPlayingStyle = "full_art"
	app.render()
	// Open Start Queue/Controls overlay and toggle Shuffle & Repeat
	app.handleNowPlaying(ActionStart)
	if !app.np.showQueue {
		t.Fatal("expected Start to open Queue/Controls overlay")
	}
	app.render()
	prevShuf := app.engine.Snapshot().Shuffle
	app.handleNowPlaying(ActionX)
	if app.engine.Snapshot().Shuffle == prevShuf {
		t.Fatal("expected X in overlay to toggle Shuffle")
	}
	prevRep := app.engine.Snapshot().RepeatMode
	app.handleNowPlaying(ActionY)
	if app.engine.Snapshot().RepeatMode == prevRep {
		t.Fatal("expected Y in overlay to cycle Repeat")
	}
	app.handleNowPlaying(ActionBack)

	// Verify List -> Grid switch clamps scroll immediately without blank screen
	app.screen = ScreenHome
	app.cfg.HomeLayout = "list"
	app.home.cursor = 11
	app.home.scroll = 8
	app.render()
	app.cfg.HomeLayout = "grid"
	app.render()
	if app.home.scroll*app.homeCols() >= len(app.homeTiles()) {
		t.Fatalf("expected Grid scroll clamped into valid range, got scroll=%d cols=%d total=%d", app.home.scroll, app.homeCols(), len(app.homeTiles()))
	}

	// Verify Radio & Podcasts library screens + live Radio Now Playing (classic & full_art)
	_ = st.UpsertRadios([]store.Radio{{URI: "library://radio/1", ItemID: "1", Provider: "library", Name: "Jazz FM"}})
	_ = st.UpsertPodcasts([]store.Podcast{{URI: "library://podcast/1", ItemID: "1", Provider: "library", Name: "Sample Pod", Publisher: "Host", TotalEpisodes: 5}})
	app.openLibrary(libRadios)
	app.render()
	app.openLibrary(libPodcasts)
	app.render()
	app.engine.PlayQueue([]store.Track{{URI: "library://radio/1", ItemID: "1", Provider: "library", Name: "Jazz FM", Artist: "Live Radio", DurationS: 0}}, 0)
	app.screen = ScreenNowPlaying
	app.cfg.NowPlayingStyle = "classic"
	app.render()
	app.cfg.NowPlayingStyle = "full_art"
	app.render()

	// Verify Pocket Lock overlay
	app.enterPocketLock()
	app.render()
	app.exitPocketLock()
	if app.pocketLocked {
		t.Fatal("expected pocket lock cleared")
	}

	// Verify navigation + OSK
	app.screen = ScreenSearch
	app.handleAction(ActionX)
	if app.osk == nil {
		t.Fatal("expected OSK opened")
	}
	app.osk.Handle(ActionBack)
	if app.osk != nil {
		t.Fatal("expected OSK closed")
	}
}

func TestV090UpdateModalHomeOrderSettingsSpeakersAndSessionPicker(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default(dir)
	cfg.ServerURL = "https://ma.local"
	cfg.Token = "tok"
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cli := ma.NewClient(cfg.ServerURL, cfg.Token, false)
	off := offline.NewManager(cfg, st, cli)
	eng := audio.NewEngine(cfg, st, cli, off.IsOnline)
	defer eng.Close()
	app, err := NewApp(cfg, st, cli, off, eng)
	if err != nil {
		t.Fatal(err)
	}
	defer app.stopPhoneServer()

	// 1. Home tile order: Now Playing, Search, Recently Played, Favorites
	tiles := app.homeTiles()
	if len(tiles) < 4 || tiles[0].title != "Now Playing" || tiles[1].title != "Search" || tiles[2].title != "Recently Played" || tiles[3].title != "Favorites" {
		t.Fatalf("unexpected Home tile order: %+v", tiles[:minInt(5, len(tiles))])
	}

	// 2. Settings Offline & Sync tab exposes sync_mode, manual_sync, sd_manager QR modal
	app.openSettings()
	app.settings.tab = 1
	items := app.settingsItems()
	found := map[string]bool{}
	for _, it := range items {
		found[it.id] = true
	}
	for _, need := range []string{"sync_mode", "manual_sync", "sd_manager"} {
		if !found[need] {
			t.Fatalf("missing setting %q in Offline & Sync tab: %+v", need, items)
		}
	}
	app.activateSetting("sync_mode")
	if cfg.SyncMode != "full" {
		t.Fatalf("expected sync_mode toggled to full, got %q", cfg.SyncMode)
	}
	app.activateSetting("sd_manager")
	if !app.settings.showSDManager {
		t.Fatal("expected sd_manager modal opened")
	}
	app.render()
	app.handleSettings(ActionBack)

	// 3. Global Update Modal (Download / Skip / Later)
	app.updateModal = &updateModalState{
		Info: &updater.ReleaseInfo{
			CurrentVersion: "0.8.0",
			LatestVersion:  "0.9.0",
			AssetName:      "MA-Sync-ROCKNIX-aarch64.zip",
			AssetSize:      6 * 1024 * 1024,
			ShortNotes:     []string{"Auto update modal", "Fast/Full sync"},
			HasUpdate:      true,
		},
	}
	app.render()
	app.handleAction(ActionDown) // move to Skip v0.9.0
	app.handleAction(ActionConfirm)
	if cfg.SkippedVersion != "0.9.0" || app.updateModal != nil {
		t.Fatalf("expected Skip to save skipped_version=0.9.0 and close modal, got %q modal=%v", cfg.SkippedVersion, app.updateModal)
	}

	// 4. Speakers dedupe, sorting, offline/playing badges, and transfer prompt
	entries := app.buildSpeakerEntries([]ma.PlayerState{
		{PlayerID: "pl-stale", DisplayName: cfg.DeviceName + " (Sync)", Provider: "sendspin", Available: false, DeviceInfo: &ma.PlayerDeviceInfo{Model: "MA-Sync ROCKNIX"}},
		{PlayerID: "spk-off", DisplayName: "Bedroom", Provider: "chromecast", Available: false},
		{PlayerID: "spk-play", DisplayName: "Kitchen", Provider: "chromecast", Available: true, PlaybackState: "playing"},
	}, []ma.PlayerQueue{
		{QueueID: "spk-play", State: "playing", CurrentItem: &ma.QueueItem{Name: "Track A", Duration: 180}},
	})
	if len(entries) != 3 || !entries[0].IsThisDevice || entries[1].PlayerID != "spk-play" || entries[2].PlayerID != "spk-off" {
		t.Fatalf("unexpected speaker entries after dedupe/sort: %+v", entries)
	}
	app.openPlayers()
	app.players.entries = entries
	app.render()
	// Start a fake playing session so picking another speaker opens transfer prompt.
	app.engine.AttachSession(audio.ActiveSession{QueueID: "spk-play", PlayerID: "spk-play", PlayerName: "Kitchen", State: "playing", Track: store.Track{URI: "t:1", Name: "Song"}, DurationS: 180})
	app.players.cursor = 0 // select This Device
	app.handlePlayers(ActionConfirm)
	if app.players.prompt == nil {
		t.Fatal("expected transfer vs separate prompt when switching while playing")
	}
	app.render()
	app.handlePlayers(ActionBack)

	// 5. Multi-speaker active session picker when pressing Now Playing
	app.activeSessions = []audio.ActiveSession{
		{QueueID: "spk-1", PlayerID: "spk-1", PlayerName: "Living Room", State: "playing", Track: store.Track{Name: "Song 1"}},
		{QueueID: "spk-2", PlayerID: "spk-2", PlayerName: "Kitchen", State: "playing", Track: store.Track{Name: "Song 2"}},
	}
	app.openNowPlaying()
	if app.sessionPicker == nil {
		t.Fatal("expected session picker when multiple speakers are playing")
	}
	app.render()
	app.handleAction(ActionDown)
	app.handleAction(ActionConfirm)
	if app.screen != ScreenNowPlaying || app.engine.Snapshot().PlayerName != "Kitchen" {
		t.Fatalf("expected attached Kitchen on Now Playing, got screen=%v player=%q", app.screen, app.engine.Snapshot().PlayerName)
	}
	app.cfg.NowPlayingStyle = "full_art"
	app.render()
}

func TestCustomButtonBindingSwapTriggersAndCaptureUI(t *testing.T) {
	// 1. Smart Auto-Swap on X <-> Y and Confirm <-> Back
	binds := map[string]string{}
	sw := ApplyBindingWithSwap(binds, "x", "gc:y", false, false)
	if sw != "y" || binds["x"] != "gc:y" || binds["y"] != "gc:x" {
		t.Fatalf("expected X<->Y swap, got swapped=%q binds=%+v", sw, binds)
	}
	sw2 := ApplyBindingWithSwap(binds, "confirm", "gc:b", false, false)
	if sw2 != "back" || binds["confirm"] != "gc:b" || binds["back"] != "gc:a" {
		t.Fatalf("expected Confirm<->Back swap, got swapped=%q binds=%+v", sw2, binds)
	}

	// 2. InputMapper honours custom GC, L2/R2 trigger edges, raw joy, hat, and keyboard bindings
	m := InputMapper{}
	binds["l1"] = "gc:l2"
	binds["r1"] = "gc:r2"
	binds["guide"] = "joy:9"
	binds["up"] = "hat:up"
	binds["start"] = "key:107" // 'k'
	m.SetBindings(binds)

	if got := m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERBUTTONDOWN, Button: sdl2.CONTROLLER_BUTTON_B}, 10, true); got != ActionConfirm {
		t.Fatalf("expected custom gc:b -> ActionConfirm, got %v", got)
	}
	// Trigger fires once on pull, not repeated until released < 8000
	if got := m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERAXISMOTION, Axis: sdl2.CONTROLLER_AXIS_TRIGGERLEFT, Value: 24000}, 20, true); got != ActionL1 {
		t.Fatalf("expected L2 pull -> ActionL1, got %v", got)
	}
	if got := m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERAXISMOTION, Axis: sdl2.CONTROLLER_AXIS_TRIGGERLEFT, Value: 26000}, 30, true); got != ActionNone {
		t.Fatalf("expected held L2 not to re-fire, got %v", got)
	}
	_ = m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERAXISMOTION, Axis: sdl2.CONTROLLER_AXIS_TRIGGERLEFT, Value: 0}, 40, true)
	if got := m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERAXISMOTION, Axis: sdl2.CONTROLLER_AXIS_TRIGGERLEFT, Value: 24000}, 50, true); got != ActionL1 {
		t.Fatalf("expected L2 pull after release -> ActionL1, got %v", got)
	}
	if got := m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERAXISMOTION, Axis: sdl2.CONTROLLER_AXIS_TRIGGERRIGHT, Value: 24000}, 60, true); got != ActionR1 {
		t.Fatalf("expected R2 pull -> ActionR1, got %v", got)
	}
	if got := m.MapEvent(sdl2.Event{Type: sdl2.JOYBUTTONDOWN, Button: 9}, 70, false); got != ActionGuide {
		t.Fatalf("expected custom joy:9 -> ActionGuide, got %v", got)
	}
	if got := m.MapEvent(sdl2.Event{Type: sdl2.JOYHATMOTION, Value: int16(sdl2.HAT_UP)}, 80, false); got != ActionUp {
		t.Fatalf("expected custom hat:up -> ActionUp, got %v", got)
	}
	if got := m.MapEvent(sdl2.Event{Type: sdl2.KEYDOWN, Sym: 107}, 90, true); got != ActionStart {
		t.Fatalf("expected custom key:107 -> ActionStart, got %v", got)
	}

	// 3. Settings UI: open Button Mapping, capture, render capture/tester, reset single & all
	dir := t.TempDir()
	cfg := config.Default(dir)
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cli := ma.NewClient("", "", false)
	off := offline.NewManager(cfg, st, cli)
	eng := audio.NewEngine(cfg, st, cli, off.IsOnline)
	defer eng.Close()
	app, err := NewApp(cfg, st, cli, off, eng)
	if err != nil {
		t.Fatal(err)
	}
	defer app.stopPhoneServer()

	app.openSettings()
	app.settings.tab = 2
	found := false
	for _, it := range app.settingsItems() {
		if it.id == "button_bind" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("missing button_bind item in Display & Input settings tab")
	}
	app.activateSetting("button_bind")
	if !app.settings.showButtonBind {
		t.Fatal("expected showButtonBind=true")
	}
	app.render()

	// Capture Action X -> SDL Y (auto-swaps X<->Y)
	app.settings.bindCursor = 2 // x
	app.handleSettings(ActionConfirm)
	if app.settings.captureActionKey != "x" {
		t.Fatalf("expected captureActionKey=x, got %q", app.settings.captureActionKey)
	}
	app.render()
	// Release event must be ignored during capture
	_ = app.interceptButtonBindSDLEvent(sdl2.Event{Type: sdl2.CONTROLLERBUTTONUP, Button: sdl2.CONTROLLER_BUTTON_A})
	if app.settings.captureActionKey != "x" {
		t.Fatal("button release event should not finish capture")
	}
	// Press SDL Y -> completes bind and swaps
	_ = app.interceptButtonBindSDLEvent(sdl2.Event{Type: sdl2.CONTROLLERBUTTONDOWN, Button: sdl2.CONTROLLER_BUTTON_Y})
	if app.settings.captureActionKey != "" || cfg.ButtonBindings["x"] != "gc:y" {
		t.Fatalf("capture failed: key=%q binds=%+v", app.settings.captureActionKey, cfg.ButtonBindings)
	}

	// Button tester overlay
	app.handleSettings(ActionY)
	if !app.settings.testingButtons {
		t.Fatal("expected testingButtons=true")
	}
	_ = app.interceptButtonBindSDLEvent(sdl2.Event{Type: sdl2.CONTROLLERBUTTONDOWN, Button: sdl2.CONTROLLER_BUTTON_X})
	app.render()
	_ = app.interceptButtonBindSDLEvent(sdl2.Event{Type: sdl2.KEYDOWN, Sym: sdl2.K_ESCAPE})
	if app.settings.testingButtons {
		t.Fatal("expected Esc to exit button tester")
	}

	// Reset single item (ActionX)
	app.handleSettings(ActionX)
	if _, exists := cfg.ButtonBindings["x"]; exists {
		t.Fatalf("expected ActionX to reset selected item binding, got %+v", cfg.ButtonBindings)
	}

	// Reset all (ActionStart twice)
	app.handleSettings(ActionStart)
	app.handleSettings(ActionStart)
	if len(cfg.ButtonBindings) != 0 {
		t.Fatalf("expected double Start to clear all bindings, got %+v", cfg.ButtonBindings)
	}
}

func TestResolveFaceSwapRG353VDualSense(t *testing.T) {
	// Test exact SDL gamecontrollerdb mapping from Anbernic RG353V on ROCKNIX InputPlumber
	swapAB, swapXY := ResolveFaceSwap(
		"auto",
		"Anbernic RG353V",
		[]string{"InputPlumber GameController"},
		[]string{"0300fd574c050000e60c000011810000,InputPlumber GameController,platform:Linux,x:b3,a:b0,b:b1,y:b2,back:b8,guide:b10,start:b9,"},
	)
	if !swapAB || !swapXY {
		t.Fatalf("expected swapAB=true swapXY=true for RG353V + InputPlumber, got swapAB=%v swapXY=%v", swapAB, swapXY)
	}
	m := InputMapper{SwapAB: swapAB, SwapXY: swapXY}
	// DualSense sends CONTROLLER_BUTTON_Y for physical North button (printed X on RG353V)
	if got := m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERBUTTONDOWN, Button: sdl2.CONTROLLER_BUTTON_Y}, 10, true); got != ActionX {
		t.Fatalf("expected physical North (SDL Y) -> ActionX, got %v", got)
	}
	// DualSense sends CONTROLLER_BUTTON_X for physical West button (printed Y on RG353V)
	if got := m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERBUTTONDOWN, Button: sdl2.CONTROLLER_BUTTON_X}, 20, true); got != ActionY {
		t.Fatalf("expected physical West (SDL X) -> ActionY, got %v", got)
	}
	// DualSense sends CONTROLLER_BUTTON_B for physical East button (printed A on RG353V)
	if got := m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERBUTTONDOWN, Button: sdl2.CONTROLLER_BUTTON_B}, 30, true); got != ActionConfirm {
		t.Fatalf("expected physical East (SDL B) -> ActionConfirm, got %v", got)
	}
	// DualSense sends CONTROLLER_BUTTON_A for physical South button (printed B on RG353V)
	if got := m.MapEvent(sdl2.Event{Type: sdl2.CONTROLLERBUTTONDOWN, Button: sdl2.CONTROLLER_BUTTON_A}, 40, true); got != ActionBack {
		t.Fatalf("expected physical South (SDL A) -> ActionBack, got %v", got)
	}
}
