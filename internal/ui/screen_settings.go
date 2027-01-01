package ui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"strings"
	"time"

	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui/gfx"
	"ma-rocknix/internal/version"
)

type settingsState struct {
	cursor           int
	scroll           int
	showHistory      bool
	history          []store.SyncHistoryEntry
	showLogs         bool
	showUpdate       bool
	logLines         []string
	logTotalBytes    int64
	logScroll        int
	logFilter        int // 0=ALL, 1=ERR/WARN, 2=NET/API, 3=PLAY/AUDIO, 4=SYNC/COVER
	confirmClearLogs bool
	confirmLogout    time.Time
}

func (a *App) openSettings() {
	a.settings = &settingsState{}
	a.pushScreen(ScreenSettings)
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

func (a *App) settingsItems() []struct {
	l, v string
	warn bool
} {
	onoff := func(b bool) string {
		if b {
			return "ON"
		}
		return "OFF"
	}
	cacheStr := "Unlimited"
	if a.cfg.MaxCacheMB > 0 {
		cacheStr = fmt.Sprintf("%d MB", a.cfg.MaxCacheMB)
	}
	scrOff := "OFF"
	if a.cfg.AutoScreenOffSec > 0 {
		scrOff = fmt.Sprintf("%ds", a.cfg.AutoScreenOffSec)
	}
	logLevelVal := "Normal"
	if a.cfg.LogLevel == "verbose" {
		logLevelVal = "Verbose"
	}
	logSizeVal := fmt.Sprintf("%d KB", a.cfg.LogMaxSizeKB)
	if a.cfg.LogMaxSizeKB >= 1024 {
		logSizeVal = fmt.Sprintf("%d MB", a.cfg.LogMaxSizeKB/1024)
	}
	viewLogVal := fmt.Sprintf("%s / %s", formatBytes(logging.TotalLogBytes(a.cfg.LogsDir())), logSizeVal)
	logout := "Keep offline cache"
	if !a.settings.confirmLogout.IsZero() && time.Since(a.settings.confirmLogout) < 3*time.Second {
		logout = "Press A Again!"
	}
	updateVal := "v" + version.AppVersion
	a.mu.Lock()
	if a.updateChecking {
		updateVal = "Checking..."
	} else if a.updateInfo != nil && a.updateInfo.HasUpdate {
		updateVal = "Update v" + a.updateInfo.LatestVersion + "!"
	}
	a.mu.Unlock()
	return []struct {
		l, v string
		warn bool
	}{
		{"Stream Quality (Sendspin)", a.cfg.StreamQuality, false},
		{"Auto Cache-on-Play", onoff(a.cfg.AutoCacheOnPlay), false},
		{"Max Unpinned Cache", cacheStr, false},
		{"Auto-Sync on Startup", onoff(a.cfg.AutoSyncOnStartup), false},
		{"Home Screen Layout", a.cfg.HomeLayout, false},
		{"Button Layout (A/B)", a.cfg.ButtonLayout, false},
		{"Auto Pocket Screen-Off", scrOff, false},
		{"L1/R1 Skip in Pocket Lock", onoff(a.cfg.PocketSkipL1R1), false},
		{"Sleep Timer (+15m / Off)", a.sleepTimerLabel(), false},
		{"Show Header Clock", onoff(a.cfg.ShowHeaderClock), false},
		{"Show Header Battery", onoff(a.cfg.ShowHeaderBattery), false},
		{"Debug Log Level", logLevelVal, false},
		{"Log Size Limit", logSizeVal, false},
		{"View App & Debug Logs", viewLogVal, false},
		{"View Sync History", "Open", false},
		{"Detected CFW Profile", a.profile.DisplayName, false},
		{"Check for App Update", updateVal, false},
		{"Server & Phone Setup (QR)", "Open Setup", false},
		{"Logout from Server", logout, true},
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

func (a *App) handleSettings(act Action) {
	s := a.settings
	if s.showUpdate {
		a.mu.Lock()
		dl := a.updateDL
		info := a.updateInfo
		a.mu.Unlock()
		if dl {
			return
		}
		switch act {
		case ActionBack:
			s.showUpdate = false
		case ActionX:
			if info != nil && info.LatestVersion != "" {
				a.cfg.SkippedVersion = info.LatestVersion
				_ = a.cfg.Save()
				s.showUpdate = false
				a.showToast("Skipped v"+info.LatestVersion, colMuted, 2*time.Second)
			}
		case ActionConfirm:
			if info != nil && info.HasUpdate {
				a.startInstallUpdate()
			} else {
				s.showUpdate = false
			}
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
	case ActionUp:
		s.cursor = (s.cursor + len(items) - 1) % len(items)
	case ActionDown:
		s.cursor = (s.cursor + 1) % len(items)
	case ActionLeft, ActionRight, ActionConfirm:
		a.activateSetting(s.cursor)
	}
}

func (a *App) activateSetting(idx int) {
	switch idx {
	case 0:
		switch a.cfg.StreamQuality {
		case "opus_low":
			a.cfg.StreamQuality = "opus_high"
		case "opus_high":
			a.cfg.StreamQuality = "flac"
		default:
			a.cfg.StreamQuality = "opus_low"
		}
	case 1:
		a.cfg.AutoCacheOnPlay = !a.cfg.AutoCacheOnPlay
	case 2:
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
	case 3:
		a.cfg.AutoSyncOnStartup = !a.cfg.AutoSyncOnStartup
	case 4:
		if a.cfg.HomeLayout == "list" {
			a.cfg.HomeLayout = "grid"
		} else {
			a.cfg.HomeLayout = "list"
		}
	case 5:
		switch a.cfg.ButtonLayout {
		case "auto":
			a.cfg.ButtonLayout = "nintendo"
		case "nintendo":
			a.cfg.ButtonLayout = "xbox"
		default:
			a.cfg.ButtonLayout = "auto"
		}
		a.refreshInputLayout()
	case 6:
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
	case 7:
		a.cfg.PocketSkipL1R1 = !a.cfg.PocketSkipL1R1
	case 8:
		end := a.engine.Snapshot().SleepTimerEnd
		if end.IsZero() {
			a.engine.SetSleepTimer(15)
		} else if time.Until(end) < 20*time.Minute {
			a.engine.SetSleepTimer(30)
		} else if time.Until(end) < 40*time.Minute {
			a.engine.SetSleepTimer(60)
		} else {
			a.engine.SetSleepTimer(0)
		}
		return
	case 9:
		a.cfg.ShowHeaderClock = !a.cfg.ShowHeaderClock
	case 10:
		a.cfg.ShowHeaderBattery = !a.cfg.ShowHeaderBattery
	case 11:
		if a.cfg.LogLevel == "verbose" {
			a.cfg.LogLevel = "normal"
		} else {
			a.cfg.LogLevel = "verbose"
		}
		logging.SetVerbose(a.cfg.LogLevel == "verbose")
		logging.Info("UI", "log level changed to %s", a.cfg.LogLevel)
	case 12:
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
	case 13:
		a.settings.logFilter = 0
		a.settings.showLogs = true
		a.loadLogViewerLines()
		return
	case 14:
		a.settings.history, _ = a.store.ListSyncHistory(20)
		a.settings.showHistory = true
		return
	case 15:
		a.showToast("CFW: "+a.profile.DisplayName+" ("+a.profile.AssetKey+")", colAccent, 2*time.Second)
		return
	case 16:
		a.mu.Lock()
		hasUpd := a.updateInfo != nil && a.updateInfo.HasUpdate
		a.mu.Unlock()
		if hasUpd {
			a.settings.showUpdate = true
		} else {
			a.checkForUpdateAsync(true)
		}
		return
	case 17:
		a.openSetup()
		return
	case 18:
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
	if s.showUpdate {
		a.renderUpdateModal(c)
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

	a.drawHeader("Settings & Account")
	items := a.settingsItems()
	bot := a.bottomInset()
	rowH := 35
	vis := maxInt(4, (c.H-52-bot)/rowH)
	if s.cursor < s.scroll {
		s.scroll = s.cursor
	}
	if s.cursor >= s.scroll+vis {
		s.scroll = s.cursor - vis + 1
	}
	end := minInt(len(items), s.scroll+vis)
	for i := s.scroll; i < end; i++ {
		it := items[i]
		y := 52 + (i-s.scroll)*rowH
		bg := colCard
		if i == s.cursor {
			bg = colCardSel
		}
		c.FillRoundRect(16, y, c.W-32, rowH-4, 6, bg)
		if i == s.cursor {
			b := colAccent
			if it.warn {
				b = colDanger
			}
			c.StrokeRoundRect(16, y, c.W-32, rowH-4, 6, b)
		}
		lc := colText
		if it.warn {
			lc = colDanger
		}
		c.DrawTextClipped(28, y+20, c.W-180, it.l, 12.5, true, lc)
		tw := a.fonts.MeasureWidth(it.v, 11.5, false)
		c.DrawText(c.W-28-tw, y+20, it.v, 11.5, false, colAccent)
	}
	a.drawFooter("A/Left/Right: Change  B: Back")
}

func (a *App) renderUpdateModal(c *gfx.Canvas) {
	a.drawHeader("App Update")
	a.mu.Lock()
	info := a.updateInfo
	dl := a.updateDL
	doneB := a.updateDLBytes
	totB := a.updateDLTotal
	dlErr := a.updateDLErr
	a.mu.Unlock()

	mw := minInt(520, c.W-40)
	mh := minInt(300, c.H-100)
	mx := (c.W - mw) / 2
	my := (c.H - mh) / 2
	c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
	c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)

	if info == nil {
		c.DrawText(mx+22, my+44, "No update info loaded.", 14, true, colMuted)
		a.drawFooter("B: Back")
		return
	}
	c.DrawTextClipped(mx+22, my+36, mw-44, fmt.Sprintf("v%s  ->  v%s", info.CurrentVersion, info.LatestVersion), 17, true, colAccent)
	c.DrawTextClipped(mx+22, my+60, mw-44, fmt.Sprintf("Asset: %s (%s)", info.AssetName, formatBytes(info.AssetSize)), 11, false, colMuted)

	ny := my + 86
	if len(info.ShortNotes) > 0 {
		for _, n := range info.ShortNotes {
			if ny > my+mh-82 {
				break
			}
			c.DrawTextClipped(mx+24, ny, mw-48, "• "+n, 11.5, false, colText)
			ny += 20
		}
	} else {
		c.DrawTextClipped(mx+24, ny, mw-48, "New release ready to download and install.", 11.5, false, colText)
	}

	if dl {
		pct := 0.0
		if totB > 0 {
			pct = float64(doneB) / float64(totB)
		}
		c.DrawTextClipped(mx+22, my+mh-54, mw-44, fmt.Sprintf("Downloading... %s / %s (%.0f%%)", formatBytes(doneB), formatBytes(totB), pct*100), 11.5, true, colAccent)
		c.DrawProgressBar(mx+22, my+mh-38, mw-44, 14, pct, colCard, colAccent)
		a.drawFooter("Downloading update — please wait...")
		return
	}
	if dlErr != "" {
		c.DrawTextClipped(mx+22, my+mh-34, mw-44, "Error: "+dlErr, 11.5, true, colDanger)
		a.drawFooter("A: Retry  X: Skip Version  B: Back")
		return
	}
	a.drawFooter("A: Download & Install  X: Skip Version  B: Later")
}
