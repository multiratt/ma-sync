package ui

import (
	"fmt"
	"image"
	"image/color"
	"path/filepath"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"

	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui/gfx"
	"ma-rocknix/internal/ui/sdl2"
	"ma-rocknix/internal/version"
)

var settingsTabNames = []string{"Playback", "Offline & Sync", "Display & Input", "Account & Logs"}

type settingsState struct {
	tab              int
	cursor           int
	scroll           int
	showHistory      bool
	history          []store.SyncHistoryEntry
	showLogs           bool
	showSDManager      bool
	showButtonBind     bool
	bindCursor         int
	bindScroll         int
	captureActionKey   string
	captureActionLabel string
	captureDeadline    time.Time
	testingButtons     bool
	lastTestRaw        string
	lastTestMapped     string
	lastTestAt         time.Time
	confirmResetBinds  time.Time
	sdQR               image.Image
	sdURL            string
	logLines         []string
	logTotalBytes    int64
	logScroll        int
	logFilter        int // 0=ALL, 1=ERR/WARN, 2=NET/API, 3=PLAY/AUDIO, 4=SYNC/COVER
	confirmClearLogs bool
	confirmLogout    time.Time
}

type settingItem struct {
	id    string
	label string
	val   string
	warn  bool
}

func (a *App) openSettings() {
	a.settings = &settingsState{}
	a.pushScreen(ScreenSettings)
}

func (a *App) settingsVisibleRows() int {
	return maxInt(4, (a.canvas.H-144-a.bottomInset())/36)
}

func (a *App) logVisibleRows() int {
	return maxInt(8, (a.canvas.H-118)/18)
}

func (a *App) loadLogViewerLines() {
	s := a.settings
	logPath := filepath.Join(a.cfg.LogsDir(), "app.log")
	raw, total, err := logging.ReadTailLines(logPath, 500)
	if err != nil {
		s.logLines = []string{"Failed to read log: " + err.Error()}
		s.logTotalBytes = 0
		s.logScroll = 0
		return
	}
	var filtered []string
	for _, line := range raw {
		if logMatchesFilter(line, s.logFilter) {
			filtered = append(filtered, line)
		}
	}
	s.logLines = filtered
	s.logTotalBytes = total
	visible := a.logVisibleRows()
	if len(filtered) > visible {
		s.logScroll = len(filtered) - visible
	} else {
		s.logScroll = 0
	}
}

func logFilterLabel(filter int) string {
	switch filter {
	case 1:
		return "ERR/WARN"
	case 2:
		return "NET/API"
	case 3:
		return "PLAY/AUDIO"
	case 4:
		return "SYNC/COVER"
	default:
		return "ALL"
	}
}

func logMatchesFilter(line string, filter int) bool {
	if filter == 0 {
		return true
	}
	u := strings.ToUpper(line)
	switch filter {
	case 1:
		return strings.Contains(u, "[ERROR]") || strings.Contains(u, "[WARN]") ||
			strings.Contains(u, "ERROR") || strings.Contains(u, "FAIL") || strings.Contains(u, "WARN")
	case 2:
		return strings.Contains(u, "[API]") || strings.Contains(u, "[WS]") || strings.Contains(u, "[NET]")
	case 3:
		return strings.Contains(u, "[PLAY]") || strings.Contains(u, "[SENDSPIN]") ||
			strings.Contains(u, "[AUDIO]") || strings.Contains(u, "[PIN]")
	case 4:
		return strings.Contains(u, "[SYNC]") || strings.Contains(u, "[COVER]") || strings.Contains(u, "[UI]")
	default:
		return true
	}
}

func logLineColor(line string) color.RGBA {
	u := strings.ToUpper(line)
	switch {
	case strings.Contains(u, "[ERROR]") || strings.Contains(u, "FAIL"):
		return colDanger
	case strings.Contains(u, "[WARN]"):
		return colWarn
	case strings.Contains(u, "[PLAY]") || strings.Contains(u, "[SENDSPIN]") || strings.Contains(u, "[AUDIO]"):
		return colAccent
	case strings.Contains(u, "CONNECTED") || strings.Contains(u, "SYNCED") || strings.Contains(u, "AUTO-CACHED") || strings.Contains(u, " OK"):
		return colSuccess
	case strings.Contains(u, "[DEBUG]"):
		return colMuted
	default:
		return colText
	}
}

func (a *App) settingsItems() []settingItem {
	onoff := func(b bool) string {
		if b {
			return "ON"
		}
		return "OFF"
	}
	snap := a.engine.Snapshot()
	tab := 0
	if a.settings != nil {
		tab = a.settings.tab
	}
	switch tab {
	case 1: // Offline & Sync
		cacheStr := "Unlimited"
		if a.cfg.MaxCacheMB > 0 {
			cacheStr = fmt.Sprintf("%d MB", a.cfg.MaxCacheMB)
		}
		syncModeVal := "Fast (Diff)"
		manualVal := "Fast"
		if a.cfg.SyncMode == "full" {
			syncModeVal = "Full (All)"
			manualVal = "Full"
		}
		if !a.offline.IsOnline() {
			manualVal = "Offline"
		}
		return []settingItem{
			{id: "auto_cache", label: "Auto Cache-on-Play", val: onoff(a.cfg.AutoCacheOnPlay)},
			{id: "max_cache", label: "Max Unpinned Cache", val: cacheStr},
			{id: "auto_sync", label: "Auto-Sync on Startup", val: onoff(a.cfg.AutoSyncOnStartup)},
			{id: "sync_mode", label: "Sync Mode", val: syncModeVal},
			{id: "manual_sync", label: "Sync Library Now", val: manualVal},
			{id: "sd_manager", label: "SD Card Music Manager (QR)", val: "Open QR"},
			{id: "sync_history", label: "View Sync History", val: "Open"},
		}
	case 2: // Display & Input
		scrOff := "OFF"
		if a.cfg.AutoScreenOffSec > 0 {
			scrOff = fmt.Sprintf("%ds", a.cfg.AutoScreenOffSec)
		}
		homeVal := "Grid"
		if a.cfg.HomeLayout == "list" {
			homeVal = "List"
		}
		btnVal := "Auto"
		switch a.cfg.ButtonLayout {
		case "nintendo":
			btnVal = "Nintendo"
		case "xbox":
			btnVal = "Xbox / PS"
		}
		bindVal := "Auto"
		if n := len(a.cfg.ButtonBindings); n > 0 {
			bindVal = fmt.Sprintf("%d custom", n)
		}
		return []settingItem{
			{id: "np_style", label: "Now Playing Style", val: a.npStyleLabel()},
			{id: "home_layout", label: "Home Screen Layout", val: homeVal},
			{id: "button_layout", label: "Button Layout (A/B)", val: btnVal},
			{id: "button_bind", label: "Button Mapping (Bind)", val: bindVal},
			{id: "screen_off", label: "Auto Pocket Screen-Off", val: scrOff},
			{id: "pocket_skip", label: "L1/R1 Skip in Pocket Lock", val: onoff(a.cfg.PocketSkipL1R1)},
			{id: "header_clock", label: "Show Header Clock", val: onoff(a.cfg.ShowHeaderClock)},
			{id: "header_battery", label: "Show Header Battery", val: onoff(a.cfg.ShowHeaderBattery)},
			{id: "cfw_profile", label: "Detected CFW Profile", val: a.profile.DisplayName},
		}
	case 3: // Account & Logs
		logLevelVal := "Normal"
		if a.cfg.LogLevel == "verbose" {
			logLevelVal = "Verbose"
		}
		logSizeVal := fmt.Sprintf("%d KB", a.cfg.LogMaxSizeKB)
		if a.cfg.LogMaxSizeKB >= 1024 {
			logSizeVal = fmt.Sprintf("%d MB", a.cfg.LogMaxSizeKB/1024)
		}
		viewLogVal := fmt.Sprintf("%s / %s", formatBytes(logging.TotalLogBytes(a.cfg.LogsDir())), logSizeVal)
		updateVal := "v" + version.AppVersion
		a.mu.Lock()
		if a.updateChecking {
			updateVal = "Checking..."
		} else if a.updateInfo != nil && a.updateInfo.HasUpdate {
			updateVal = "Update v" + a.updateInfo.LatestVersion + "!"
		}
		a.mu.Unlock()
		logout := "Keep offline cache"
		if a.settings != nil && !a.settings.confirmLogout.IsZero() && time.Since(a.settings.confirmLogout) < 3*time.Second {
			logout = "Press A Again!"
		}
		return []settingItem{
			{id: "setup", label: "Server & Phone Setup (QR)", val: "Open Setup"},
			{id: "check_update", label: "Check for App Update", val: updateVal},
			{id: "log_level", label: "Debug Log Level", val: logLevelVal},
			{id: "log_size", label: "Log Size Limit", val: logSizeVal},
			{id: "view_logs", label: "View App & Debug Logs", val: viewLogVal},
			{id: "logout", label: "Logout from Server", val: logout, warn: true},
		}
	default: // Playback
		return []settingItem{
			{id: "quality", label: "Stream Quality (Sendspin)", val: a.cfg.StreamQuality},
			{id: "shuffle", label: "Shuffle", val: onoff(snap.Shuffle)},
			{id: "repeat", label: "Repeat Mode", val: strings.ToUpper(snap.RepeatMode)},
			{id: "sleep", label: "Sleep Timer (+15m / Off)", val: a.sleepTimerLabel()},
		}
	}
}

func (a *App) sleepTimerLabel() string {
	end := a.engine.Snapshot().SleepTimerEnd
	if end.IsZero() {
		return "OFF"
	}
	rem := int(time.Until(end).Minutes()) + 1
	if rem < 1 {
		rem = 1
	}
	return fmt.Sprintf("%dm left", rem)
}

func (a *App) openSDManagerModal() {
	a.startPhoneServer()
	url := ""
	var qr image.Image
	if a.webSrv != nil {
		url = a.webSrv.SDManagerURL()
		if url != "" {
			if q, err := qrcode.New(url, qrcode.Medium); err == nil {
				qr = q.Image(180)
			}
		}
	}
	a.settings.sdURL = url
	a.settings.sdQR = qr
	a.settings.showSDManager = true
}

func customIsSet(v string) bool {
	return strings.TrimSpace(v) != ""
}

func (a *App) interceptButtonBindSDLEvent(ev sdl2.Event) bool {
	s := a.settings
	if s == nil || !s.showButtonBind {
		return false
	}
	hasGC := a.display != nil && len(a.display.Controllers) > 0
	if s.captureActionKey != "" {
		if ev.Type == sdl2.KEYDOWN && ev.Sym == sdl2.K_ESCAPE {
			s.captureActionKey = ""
			s.captureActionLabel = ""
			a.showToast("Bind cancelled", colMuted, 1500*time.Millisecond)
			return true
		}
		tok, pressed, _ := EventToToken(ev, hasGC)
		if !pressed || tok == "" {
			return true
		}
		if a.cfg.ButtonBindings == nil {
			a.cfg.ButtonBindings = map[string]string{}
		}
		key := s.captureActionKey
		lbl := s.captureActionLabel
		s.captureActionKey = ""
		s.captureActionLabel = ""
		swapped := ApplyBindingWithSwap(a.cfg.ButtonBindings, key, tok, a.input.SwapAB, a.input.SwapXY)
		a.refreshInputLayout()
		_ = a.cfg.Save()
		if swapped != "" {
			swLbl := swapped
			if sp, ok := BindSpecByKey(swapped); ok {
				swLbl = sp.Label
			}
			a.showToast(fmt.Sprintf("Swapped %s <-> %s", lbl, swLbl), colAccent, 2500*time.Millisecond)
		} else {
			a.showToast(fmt.Sprintf("Bound %s -> %s", lbl, HumanTokenLabel(tok)), colSuccess, 2*time.Second)
		}
		return true
	}
	if s.testingButtons {
		if ev.Type == sdl2.KEYDOWN && ev.Sym == sdl2.K_ESCAPE {
			s.testingButtons = false
			return true
		}
		tok, pressed, _ := EventToToken(ev, hasGC)
		if !pressed || tok == "" {
			return true
		}
		mapped := a.input.MapEvent(ev, 0, hasGC)
		mappedName := ActionDisplayName(mapped)
		if mapped == ActionBack && time.Since(s.lastTestAt) < 500*time.Millisecond && s.lastTestMapped == "Back (B)" {
			s.testingButtons = false
			return true
		}
		s.lastTestRaw = HumanTokenLabel(tok) + " [" + tok + "]"
		s.lastTestMapped = mappedName
		s.lastTestAt = time.Now()
		return true
	}
	return false
}

func (a *App) handleSettings(act Action) {
	s := a.settings
	if s.showButtonBind {
		if s.captureActionKey != "" || s.testingButtons {
			return
		}
		total := len(BindActionSpecs)
		switch act {
		case ActionBack:
			_ = a.cfg.Save()
			s.showButtonBind = false
		case ActionUp:
			if total > 0 {
				s.bindCursor = (s.bindCursor + total - 1) % total
			}
		case ActionDown:
			if total > 0 {
				s.bindCursor = (s.bindCursor + 1) % total
			}
		case ActionConfirm:
			if s.bindCursor >= 0 && s.bindCursor < total {
				spec := BindActionSpecs[s.bindCursor]
				s.captureActionKey = spec.Key
				s.captureActionLabel = spec.Label
				s.captureDeadline = time.Now().Add(5 * time.Second)
			}
		case ActionX:
			if s.bindCursor >= 0 && s.bindCursor < total {
				spec := BindActionSpecs[s.bindCursor]
				delete(a.cfg.ButtonBindings, spec.Key)
				a.refreshInputLayout()
				_ = a.cfg.Save()
				a.showToast("Reset "+spec.Label+" to Auto", colMuted, 1800*time.Millisecond)
			}
		case ActionY:
			s.testingButtons = true
			s.lastTestRaw = ""
			s.lastTestMapped = ""
			s.lastTestAt = time.Time{}
		case ActionStart:
			if !s.confirmResetBinds.IsZero() && time.Since(s.confirmResetBinds) < 3*time.Second {
				a.cfg.ButtonBindings = map[string]string{}
				s.confirmResetBinds = time.Time{}
				a.refreshInputLayout()
				_ = a.cfg.Save()
				a.showToast("All buttons reset to Auto", colSuccess, 2*time.Second)
			} else {
				s.confirmResetBinds = time.Now()
				a.showToast("Press Start again to reset all to Auto", colWarn, 2500*time.Millisecond)
			}
		}
		return
	}
	if s.showSDManager {
		switch act {
		case ActionBack:
			s.showSDManager = false
		case ActionY:
			a.runTask("Scan SD Card", "Scanning local music directory...", func(say func(string)) {
				n, err := a.offline.ScanSDMusic()
				if err != nil {
					a.showToast("SD scan failed: "+err.Error(), colDanger, 3*time.Second)
					return
				}
				a.showToast(fmt.Sprintf("SD Card: %d local track(s)", n), colSuccess, 2*time.Second)
			})
		}
		return
	}
	if s.showLogs {
		if s.confirmClearLogs {
			switch act {
			case ActionBack:
				s.confirmClearLogs = false
			case ActionConfirm:
				s.confirmClearLogs = false
				a.mu.Lock()
				lw := a.logWriter
				a.mu.Unlock()
				var err error
				if lw != nil {
					err = lw.Clear()
				} else {
					err = logging.ClearLogs(a.cfg.LogsDir())
				}
				if err != nil {
					a.showToast("Clear logs failed: "+err.Error(), colDanger, 3*time.Second)
				} else {
					a.showToast("Logs cleared", colSuccess, 2*time.Second)
				}
				a.loadLogViewerLines()
			}
			return
		}
		visible := a.logVisibleRows()
		maxScroll := maxInt(0, len(s.logLines)-visible)
		switch act {
		case ActionBack:
			s.showLogs = false
		case ActionUp:
			if s.logScroll > 0 {
				s.logScroll--
			}
		case ActionDown:
			if s.logScroll < maxScroll {
				s.logScroll++
			}
		case ActionL1:
			s.logScroll = maxInt(0, s.logScroll-visible)
		case ActionR1:
			s.logScroll = minInt(maxScroll, s.logScroll+visible)
		case ActionY:
			s.logFilter = (s.logFilter + 1) % 5
			a.loadLogViewerLines()
		case ActionX:
			s.confirmClearLogs = true
		case ActionConfirm:
			a.loadLogViewerLines()
		}
		return
	}
	if s.showHistory {
		if act == ActionBack || act == ActionConfirm {
			s.showHistory = false
		}
		return
	}
	items := a.settingsItems()
	switch act {
	case ActionBack:
		_ = a.cfg.Save()
		a.popScreen()
	case ActionL1:
		s.tab = (s.tab + len(settingsTabNames) - 1) % len(settingsTabNames)
		s.cursor = 0
		s.scroll = 0
	case ActionR1:
		s.tab = (s.tab + 1) % len(settingsTabNames)
		s.cursor = 0
		s.scroll = 0
	case ActionUp:
		if len(items) > 0 {
			s.cursor = (s.cursor + len(items) - 1) % len(items)
		}
	case ActionDown:
		if len(items) > 0 {
			s.cursor = (s.cursor + 1) % len(items)
		}
	case ActionLeft, ActionRight, ActionConfirm:
		if s.cursor >= 0 && s.cursor < len(items) {
			a.activateSetting(items[s.cursor].id)
		}
	}
}

func (a *App) activateSetting(id string) {
	switch id {
	case "quality":
		switch a.cfg.StreamQuality {
		case "opus_low":
			a.cfg.StreamQuality = "opus_high"
		case "opus_high":
			a.cfg.StreamQuality = "flac"
		default:
			a.cfg.StreamQuality = "opus_low"
		}
	case "shuffle":
		a.engine.ToggleShuffle()
		return
	case "repeat":
		a.engine.CycleRepeat()
		return
	case "sleep":
		a.cycleSleepTimer()
		return
	case "auto_cache":
		a.cfg.AutoCacheOnPlay = !a.cfg.AutoCacheOnPlay
	case "max_cache":
		switch a.cfg.MaxCacheMB {
		case 1024:
			a.cfg.MaxCacheMB = 2048
		case 2048:
			a.cfg.MaxCacheMB = 4096
		case 4096:
			a.cfg.MaxCacheMB = 10240
		case 10240:
			a.cfg.MaxCacheMB = 0
		default:
			a.cfg.MaxCacheMB = 1024
		}
	case "auto_sync":
		a.cfg.AutoSyncOnStartup = !a.cfg.AutoSyncOnStartup
	case "sync_mode":
		if a.cfg.SyncMode == "full" {
			a.cfg.SyncMode = "fast"
		} else {
			a.cfg.SyncMode = "full"
		}
	case "manual_sync":
		a.triggerSyncCatalog()
		return
	case "sd_manager":
		a.openSDManagerModal()
		return
	case "sync_history":
		a.settings.history, _ = a.store.ListSyncHistory(20)
		a.settings.showHistory = true
		return
	case "np_style":
		a.toggleNPStyle()
		return
	case "home_layout":
		if a.cfg.HomeLayout == "list" {
			a.cfg.HomeLayout = "grid"
		} else {
			a.cfg.HomeLayout = "list"
		}
		if a.home != nil {
			a.home.scroll = 0
		}
	case "button_layout":
		switch a.cfg.ButtonLayout {
		case "auto":
			a.cfg.ButtonLayout = "nintendo"
		case "nintendo":
			a.cfg.ButtonLayout = "xbox"
		default:
			a.cfg.ButtonLayout = "auto"
		}
		a.refreshInputLayout()
	case "button_bind":
		s := a.settings
		s.showButtonBind = true
		s.bindCursor = 0
		s.bindScroll = 0
		s.captureActionKey = ""
		s.captureActionLabel = ""
		s.testingButtons = false
		s.confirmResetBinds = time.Time{}
		return
	case "screen_off":
		switch a.cfg.AutoScreenOffSec {
		case 0:
			a.cfg.AutoScreenOffSec = 30
		case 30:
			a.cfg.AutoScreenOffSec = 60
		case 60:
			a.cfg.AutoScreenOffSec = 120
		default:
			a.cfg.AutoScreenOffSec = 0
		}
	case "pocket_skip":
		a.cfg.PocketSkipL1R1 = !a.cfg.PocketSkipL1R1
	case "header_clock":
		a.cfg.ShowHeaderClock = !a.cfg.ShowHeaderClock
	case "header_battery":
		a.cfg.ShowHeaderBattery = !a.cfg.ShowHeaderBattery
	case "cfw_profile":
		a.showToast("CFW: "+a.profile.DisplayName+" ("+a.profile.AssetKey+")", colAccent, 2*time.Second)
		return
	case "setup":
		a.openSetup()
		return
	case "check_update":
		a.mu.Lock()
		info := a.updateInfo
		a.mu.Unlock()
		if info != nil && info.HasUpdate {
			a.mu.Lock()
			a.updateModal = &updateModalState{Info: info, Cursor: 0}
			a.mu.Unlock()
		} else {
			a.checkForUpdateAsync(true)
		}
		return
	case "log_level":
		if a.cfg.LogLevel == "verbose" {
			a.cfg.LogLevel = "normal"
		} else {
			a.cfg.LogLevel = "verbose"
		}
		logging.SetVerbose(a.cfg.LogLevel == "verbose")
		logging.Info("UI", "log level changed to %s", a.cfg.LogLevel)
	case "log_size":
		switch a.cfg.LogMaxSizeKB {
		case 256:
			a.cfg.LogMaxSizeKB = 512
		case 512:
			a.cfg.LogMaxSizeKB = 1024
		case 1024:
			a.cfg.LogMaxSizeKB = 2048
		default:
			a.cfg.LogMaxSizeKB = 256
		}
		a.mu.Lock()
		lw := a.logWriter
		a.mu.Unlock()
		if lw != nil {
			lw.SetMaxBytes(int64(a.cfg.LogMaxSizeKB) * 1024)
		}
	case "view_logs":
		a.settings.logFilter = 0
		a.settings.showLogs = true
		a.loadLogViewerLines()
		return
	case "logout":
		if !a.settings.confirmLogout.IsZero() && time.Since(a.settings.confirmLogout) < 3*time.Second {
			a.cfg.ClearAuth()
			_ = a.cfg.Save()
			a.maClient.SetToken("")
			a.stack = nil
			a.settings.confirmLogout = time.Time{}
			a.setup = newSetupState(a.cfg)
			a.startPhoneServer()
			a.screen = ScreenSetup
			a.showToast("Logged out (offline cache kept)", colWarn, 3*time.Second)
			return
		}
		a.settings.confirmLogout = time.Now()
		a.showToast("Press A again to logout", colWarn, 2*time.Second)
		return
	}
	_ = a.cfg.Save()
}

func (a *App) renderSettings(c *gfx.Canvas) {
	s := a.settings
	if s.showButtonBind {
		a.drawHeader("Button Mapping (Bind)")
		ctrlName := "Keyboard / Default"
		if a.display != nil && len(a.display.ControllerNames) > 0 {
			ctrlName = strings.Join(a.display.ControllerNames, ", ")
		}
		c.FillRoundRect(16, 50, c.W-32, 34, 7, colPanel)
		c.StrokeRoundRect(16, 50, c.W-32, 34, 7, colBorder)
		c.DrawTextClipped(26, 72, c.W-52, fmt.Sprintf("Pad: %s  |  Layout: %s  |  Custom: %d", ctrlName, strings.ToUpper(a.cfg.ButtonLayout), len(a.cfg.ButtonBindings)), 11, false, colAccent)

		bot := a.bottomInset()
		topY := 92
		availH := c.H - topY - bot - 6
		vis := maxInt(4, availH/34)
		rowH := availH / vis
		if s.bindCursor < s.bindScroll {
			s.bindScroll = s.bindCursor
		}
		if s.bindCursor >= s.bindScroll+vis {
			s.bindScroll = s.bindCursor - vis + 1
		}
		end := minInt(len(BindActionSpecs), s.bindScroll+vis)
		for i := s.bindScroll; i < end; i++ {
			spec := BindActionSpecs[i]
			y := topY + (i-s.bindScroll)*rowH
			sel := i == s.bindCursor
			bg := colCard
			if sel {
				bg = colCardSel
			}
			c.FillRoundRect(16, y, c.W-32, rowH-4, 6, bg)
			if sel {
				c.StrokeRoundRect(16, y, c.W-32, rowH-4, 6, colAccent)
			}
			c.DrawTextClipped(28, y+rowH/2+3, c.W-240, spec.Label, 12, true, colText)
			valCol := colMuted
			valTxt := "Auto (" + HumanTokenLabel(DefaultTokenForAction(spec.Key, a.input.SwapAB, a.input.SwapXY)) + ")"
			if custom := strings.TrimSpace(a.cfg.ButtonBindings[spec.Key]); custom != "" {
				valTxt = "Custom: " + HumanTokenLabel(custom)
				valCol = colAccent
			}
			tw := a.fonts.MeasureWidth(valTxt, 11.5, customIsSet(a.cfg.ButtonBindings[spec.Key]))
			c.DrawText(c.W-28-tw, y+rowH/2+3, valTxt, 11.5, customIsSet(a.cfg.ButtonBindings[spec.Key]), valCol)
		}

		if s.captureActionKey != "" {
			c.FillRect(0, 0, c.W, c.H, colOverlay)
			mw := minInt(460, c.W-40)
			mh := 148
			mx := (c.W - mw) / 2
			my := (c.H - mh) / 2
			rem := int(time.Until(s.captureDeadline).Seconds()) + 1
			if rem < 1 {
				rem = 1
			}
			c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
			c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)
			c.DrawTextClipped(mx+20, my+34, mw-40, "Bind Button: "+s.captureActionLabel, 15.5, true, colAccent)
			c.DrawTextClipped(mx+20, my+68, mw-40, "Press the physical button you want to use...", 12, false, colText)
			c.DrawTextClipped(mx+20, my+98, mw-40, fmt.Sprintf("Auto-swaps if already assigned  ·  Timeout: %ds", rem), 11, false, colWarn)
			c.DrawTextClipped(mx+20, my+126, mw-40, "Wait 5s or press Esc to cancel", 10.5, false, colMuted)
		} else if s.testingButtons {
			c.FillRect(0, 0, c.W, c.H, colOverlay)
			mw := minInt(460, c.W-40)
			mh := 156
			mx := (c.W - mw) / 2
			my := (c.H - mh) / 2
			c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
			c.StrokeRoundRect(mx, my, mw, mh, 12, colSuccess)
			c.DrawTextClipped(mx+20, my+34, mw-40, "Button Tester", 16, true, colSuccess)
			raw := s.lastTestRaw
			mapped := s.lastTestMapped
			if raw == "" {
				raw = "Press any button on your handheld..."
				mapped = "-"
			}
			c.DrawTextClipped(mx+20, my+72, mw-40, "Raw Input: "+raw, 12, true, colText)
			c.DrawTextClipped(mx+20, my+100, mw-40, "Mapped Action: "+mapped, 12, true, colAccent)
			c.DrawTextClipped(mx+20, my+132, mw-40, "Double-press Back (B) or Esc to exit", 10.5, false, colMuted)
		}
		a.drawFooter("A: Bind  X: Reset Item  Y: Test Buttons  Start: Reset All  B: Save & Back")
		return
	}
	if s.showSDManager {
		a.drawHeader("SD Card Music Manager")
		stats, _ := a.store.GetCacheStats()
		mw := minInt(560, c.W-32)
		mh := minInt(300, c.H-100)
		mx := (c.W - mw) / 2
		my := (c.H - mh) / 2
		c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
		c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)
		qi := minInt(172, mh-52)
		qx := mx + 20
		qy := my + (mh-qi)/2
		if s.sdQR != nil {
			c.FillRoundRect(qx-4, qy-4, qi+8, qi+8, 8, color.RGBA{255, 255, 255, 255})
			c.BlitImageFit(s.sdQR, qx, qy, qi, qi)
		} else {
			c.FillRoundRect(qx, qy, qi, qi, 8, colCard)
			c.DrawTextClipped(qx+12, qy+qi/2, qi-24, "No LAN IP", 12, true, colWarn)
		}
		rx := qx + qi + 22
		rw := mx + mw - rx - 18
		c.DrawTextClipped(rx, my+42, rw, "Upload / Manage SD Card Music", 14.5, true, colAccent)
		c.DrawTextClipped(rx, my+68, rw, "1. Connect phone/PC to same Wi-Fi", 11.5, false, colText)
		c.DrawTextClipped(rx, my+90, rw, "2. Scan QR or open URL:", 11.5, false, colMuted)
		urlTxt := s.sdURL
		if urlTxt == "" {
			urlTxt = "(Waiting for Wi-Fi / LAN IP)"
		}
		c.DrawWrappedText(rx, my+114, rw, 3, urlTxt, 11, true, colAccent)
		c.DrawTextClipped(rx, my+mh-58, rw, "Folder: "+a.cfg.MusicDir, 10.5, false, colMuted)
		c.DrawTextClipped(rx, my+mh-38, rw, fmt.Sprintf("Local tracks indexed: %d", stats.SDLocalCount), 11, false, colSuccess)
		c.DrawTextClipped(rx, my+mh-18, rw, "Local play — does not use MA server", 10, false, colMuted)
		a.drawFooter("Y: Rescan SD Now  B: Back")
		return
	}
	if s.showLogs {
		a.drawHeader("App & Debug Logs")
		fLabel := "Filter: " + logFilterLabel(s.logFilter)
		c.DrawPill(16, 50, fLabel, colCardSel, colAccent, 10)
		info := fmt.Sprintf("Size: %s / %d KB   Lines: %d", formatBytes(s.logTotalBytes), a.cfg.LogMaxSizeKB, len(s.logLines))
		iw := a.fonts.MeasureWidth(info, 10.5, false)
		c.DrawText(c.W-16-iw, 63, info, 10.5, false, colMuted)

		top := 76
		boxH := c.H - top - 38
		c.FillRoundRect(12, top, c.W-24, boxH, 8, colPanel)
		c.StrokeRoundRect(12, top, c.W-24, boxH, 8, colBorder)
		visible := a.logVisibleRows()
		if len(s.logLines) == 0 {
			c.DrawText(24, top+36, "No matching log entries.", 12.5, false, colMuted)
		} else {
			end := minInt(len(s.logLines), s.logScroll+visible)
			for i := s.logScroll; i < end; i++ {
				line := s.logLines[i]
				y := top + 18 + (i-s.logScroll)*18
				if y+4 > top+boxH {
					break
				}
				c.DrawTextClipped(20, y, c.W-40, line, 10, false, logLineColor(line))
			}
		}

		if s.confirmClearLogs {
			c.FillRect(0, 0, c.W, c.H, colOverlay)
			mw := minInt(420, c.W-48)
			mh := 124
			mx := (c.W - mw) / 2
			my := (c.H - mh) / 2
			c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
			c.StrokeRoundRect(mx, my, mw, mh, 12, colDanger)
			c.DrawTextClipped(mx+22, my+34, mw-44, "Clear App Logs?", 16, true, colDanger)
			c.DrawTextClipped(mx+22, my+62, mw-44, "Delete app.log and rotated backup app.log.1.", 12, false, colText)
			c.DrawTextClipped(mx+22, my+102, mw-44, "A: Confirm Clear    B: Cancel", 12, true, colAccent)
		}

		a.drawFooter("Up/Dn/L1/R1: Scroll  Y: Filter  X: Clear  A: Refresh  B: Back")
		return
	}
	if s.showHistory {
		a.drawHeader("Sync History")
		for i, h := range s.history {
			y := 58 + i*24
			if y > c.H-44 {
				break
			}
			col := colSuccess
			if !h.OK {
				col = colDanger
			}
			c.DrawTextClipped(16, y+14, c.W-32, fmt.Sprintf("%s [%s] %s", shortStr(h.TS, 16), h.Kind, h.Detail), 11, false, col)
		}
		a.drawFooter("A/B: Back")
		return
	}

	a.drawHeader("Settings")

	// Account & CFW info banner (modelled after romm-sync)
	c.FillRoundRect(16, 52, c.W-32, 46, 8, colPanel)
	c.StrokeRoundRect(16, 52, c.W-32, 46, 8, colBorder)
	srv := a.cfg.ServerURL
	if srv == "" {
		srv = "(not configured)"
	}
	user := a.cfg.Username
	if user == "" {
		user = "token-auth"
	}
	c.DrawTextClipped(28, 72, c.W-60, fmt.Sprintf("Server: %s", srv), 12, true, colAccent)
	c.DrawTextClipped(28, 90, c.W-60, fmt.Sprintf("User: %s  |  Device: %s  |  CFW: %s", user, a.cfg.DeviceName, a.profile.DisplayName), 11, false, colMuted)

	// 4 Category Tab Bar (L1 / R1)
	tabY := 104
	tabH := 28
	tx := 16
	tabGap := 6
	totalGap := tabGap * (len(settingsTabNames) - 1)
	tabW := (c.W - 32 - totalGap) / len(settingsTabNames)
	for ti, name := range settingsTabNames {
		active := ti == s.tab
		bg := colCard
		fg := colMuted
		if active {
			bg = colCardSel
			fg = colAccent
		}
		c.FillRoundRect(tx, tabY, tabW, tabH, 6, bg)
		if active {
			c.StrokeRoundRect(tx, tabY, tabW, tabH, 6, colAccent)
		}
		tw := a.fonts.MeasureWidth(name, 11.5, true)
		textX := tx + (tabW-tw)/2
		if textX < tx+4 {
			textX = tx + 4
		}
		c.DrawTextClipped(textX, tabY+19, tabW-8, name, 11.5, true, fg)
		tx += tabW + tabGap
	}

	items := a.settingsItems()
	vis := a.settingsVisibleRows()
	if s.cursor < s.scroll {
		s.scroll = s.cursor
	}
	if s.cursor >= s.scroll+vis {
		s.scroll = s.cursor - vis + 1
	}
	if s.cursor >= len(items) && len(items) > 0 {
		s.cursor = len(items) - 1
	}
	end := minInt(len(items), s.scroll+vis)
	for i := s.scroll; i < end; i++ {
		it := items[i]
		y := 142 + (i-s.scroll)*36
		sel := i == s.cursor
		bg := colCard
		if sel {
			bg = colCardSel
		}
		c.FillRoundRect(16, y, c.W-32, 32, 6, bg)
		if sel {
			b := colAccent
			if it.warn {
				b = colDanger
			}
			c.StrokeRoundRect(16, y, c.W-32, 32, 6, b)
		}
		lc := colText
		if it.warn {
			lc = colDanger
		}
		c.DrawTextClipped(28, y+21, c.W-200, it.label, 12.5, true, lc)
		tw := a.fonts.MeasureWidth(it.val, 11.5, false)
		c.DrawText(c.W-28-tw, y+21, it.val, 11.5, false, colAccent)
	}
	a.drawFooter("L1/R1: Category  Up/Dn: Move  A/L/R: Change  B: Back")
}
