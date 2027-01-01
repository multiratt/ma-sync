package ui

import (
	"fmt"
	"strings"
	"time"

	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui/gfx"
)

const (
	offTabQueue  = 0
	offTabCached = 1
	offTabSD     = 2
	offTabManage = 3
)

type offlineState struct {
	tab    int
	cursor int
	scroll int

	queue  []store.PinQueueEntry
	cached []store.Track
	sd     []store.Track
}

func (a *App) openOfflineScreen() {
	a.offScr = &offlineState{tab: offTabQueue}
	a.reloadOfflineData()
	a.pushScreen(ScreenOffline)
}

func (a *App) reloadOfflineData() {
	if a.offScr == nil {
		return
	}
	a.offScr.queue, _ = a.store.ListPinQueueDetailed()
	a.offScr.cached, _ = a.store.ListTracks("", false, true, "ma_cache", 1000, 0)
	a.offScr.sd, _ = a.store.ListTracks("", false, true, "sd_local", 1000, 0)
	a.clampOfflineCursor()
}

func (a *App) offlineTabCount(tab int) int {
	switch tab {
	case offTabQueue:
		return len(a.offScr.queue)
	case offTabCached:
		return len(a.offScr.cached)
	case offTabSD:
		return len(a.offScr.sd)
	default:
		return 5 // Manage actions
	}
}

func (a *App) clampOfflineCursor() {
	n := a.offlineTabCount(a.offScr.tab)
	if n <= 0 {
		a.offScr.cursor = 0
		a.offScr.scroll = 0
		return
	}
	if a.offScr.cursor >= n {
		a.offScr.cursor = n - 1
	}
	if a.offScr.cursor < 0 {
		a.offScr.cursor = 0
	}
}

func (a *App) offlineManageItems() []struct{ l, v string } {
	_, _, errCnt, _ := a.store.CountPinQueueByStatus()
	pinAction := "Start Background Pin Sync"
	if a.offline.IsPinWorkerRunning() {
		pinAction = "Stop Background Pin Sync"
	}
	limitStr := "Unlimited"
	if a.cfg.MaxCacheMB > 0 {
		limitStr = fmt.Sprintf("%d MB", a.cfg.MaxCacheMB)
	}
	return []struct{ l, v string }{
		{pinAction, shortStr(a.offline.PinWorkerStatus(), 22)},
		{"Retry Failed Downloads", fmt.Sprintf("%d failed", errCnt)},
		{"Clear Unpinned Auto-Cache", "Max: " + limitStr},
		{"Clean Incomplete .part Files", "Free temp"},
		{"Rescan SD Card Music", a.cfg.MusicDir},
	}
}

func (a *App) handleOffline(act Action) {
	oscr := a.offScr
	switch act {
	case ActionBack:
		a.popScreen()
		return
	case ActionL1:
		oscr.tab = (oscr.tab + 3) % 4
		oscr.cursor = 0
		oscr.scroll = 0
		a.reloadOfflineData()
		return
	case ActionR1:
		oscr.tab = (oscr.tab + 1) % 4
		oscr.cursor = 0
		oscr.scroll = 0
		a.reloadOfflineData()
		return
	case ActionStart:
		if a.offline.IsPinWorkerRunning() {
			a.offline.StopPinWorker()
			a.showToast("Pin sync stopping...", colWarn, 2*time.Second)
		} else {
			a.offline.StartPinWorker(func(_ string) { a.markDirty() })
			a.showToast("Pin sync started", colSuccess, 2*time.Second)
		}
		return
	}

	n := a.offlineTabCount(oscr.tab)
	switch act {
	case ActionUp:
		if n > 0 {
			oscr.cursor = (oscr.cursor + n - 1) % n
		}
	case ActionDown:
		if n > 0 {
			oscr.cursor = (oscr.cursor + 1) % n
		}
	case ActionX:
		if oscr.tab == offTabSD {
			a.runTask("Scanning SD Card", a.cfg.MusicDir, func(_ func(string)) {
				cnt, err := a.offline.ScanSDMusic()
				if err != nil {
					a.showToast("Scan failed: "+err.Error(), colDanger, 3*time.Second)
					return
				}
				a.reloadOfflineData()
				a.showToast(fmt.Sprintf("Found %d SD track(s)", cnt), colSuccess, 2*time.Second)
			})
		} else if oscr.tab == offTabQueue {
			cnt := a.offline.RetryFailedPins()
			if cnt > 0 {
				a.offline.StartPinWorker(func(_ string) { a.markDirty() })
				a.reloadOfflineData()
				a.showToast(fmt.Sprintf("Retrying %d failed track(s)", cnt), colAccent, 2*time.Second)
			}
		}
	case ActionY:
		if n == 0 {
			return
		}
		switch oscr.tab {
		case offTabQueue:
			entry := oscr.queue[oscr.cursor]
			_ = a.offline.UnpinTrack(entry.TrackURI)
			a.reloadOfflineData()
			a.showToast("Removed from Queue & Offline", colMuted, 1800*time.Millisecond)
		case offTabCached:
			tr := oscr.cached[oscr.cursor]
			_ = a.offline.DeleteCachedTrack(tr.URI)
			a.reloadOfflineData()
			a.showToast("Removed from Offline", colMuted, 1800*time.Millisecond)
		}
	case ActionConfirm:
		switch oscr.tab {
		case offTabQueue:
			if n == 0 {
				return
			}
			entry := oscr.queue[oscr.cursor]
			if entry.IsLocal && entry.Status == "done" {
				if tr, _ := a.store.GetTrack(entry.TrackURI); tr != nil {
					a.engine.PlayQueue([]store.Track{*tr}, 0)
					a.pushScreen(ScreenNowPlaying)
				}
			} else if entry.Status == "error" {
				_ = a.store.SetPinStatus(entry.TrackURI, "queued", "")
				a.offline.StartPinWorker(func(_ string) { a.markDirty() })
				a.reloadOfflineData()
				a.showToast("Retrying: "+shortStr(entry.Name, 20), colAccent, 2*time.Second)
			} else {
				a.offline.StartPinWorker(func(_ string) { a.markDirty() })
				a.showToast("Download worker running", colSuccess, 1800*time.Millisecond)
			}
		case offTabCached:
			if n == 0 {
				return
			}
			a.engine.PlayQueue(oscr.cached, oscr.cursor)
			a.pushScreen(ScreenNowPlaying)
		case offTabSD:
			if n == 0 {
				return
			}
			a.engine.PlayQueue(oscr.sd, oscr.cursor)
			a.pushScreen(ScreenNowPlaying)
		case offTabManage:
			switch oscr.cursor {
			case 0:
				if a.offline.IsPinWorkerRunning() {
					a.offline.StopPinWorker()
					a.showToast("Pin sync stopping...", colWarn, 2*time.Second)
				} else {
					a.offline.StartPinWorker(func(_ string) { a.markDirty() })
					a.showToast("Pin sync started", colSuccess, 2*time.Second)
				}
			case 1:
				cnt := a.offline.RetryFailedPins()
				a.reloadOfflineData()
				if cnt > 0 {
					a.offline.StartPinWorker(func(_ string) { a.markDirty() })
					a.showToast(fmt.Sprintf("Queued %d failed track(s)", cnt), colSuccess, 2*time.Second)
				} else {
					a.showToast("No failed downloads", colMuted, 1500*time.Millisecond)
				}
			case 2:
				cnt, freed, err := a.offline.ClearUnpinnedCache()
				a.reloadOfflineData()
				if err != nil {
					a.showToast("Clear failed: "+err.Error(), colDanger, 3*time.Second)
				} else {
					a.showToast(fmt.Sprintf("Cleared %d track(s) (%s)", cnt, formatBytes(freed)), colSuccess, 2500*time.Millisecond)
				}
			case 3:
				cnt := a.offline.CleanPartFiles()
				a.showToast(fmt.Sprintf("Removed %d .part file(s)", cnt), colSuccess, 2*time.Second)
			case 4:
				a.runTask("Scanning SD Card", a.cfg.MusicDir, func(_ func(string)) {
					cnt, err := a.offline.ScanSDMusic()
					if err != nil {
						a.showToast("Scan failed: "+err.Error(), colDanger, 3*time.Second)
						return
					}
					a.reloadOfflineData()
					a.showToast(fmt.Sprintf("Found %d SD track(s)", cnt), colSuccess, 2*time.Second)
				})
			}
		}
	}
}

func (a *App) renderOffline(c *gfx.Canvas) {
	a.drawHeader("Offline Library & Downloads")
	oscr := a.offScr
	// Refresh live DB snapshots softly on draw when worker is active.
	stats, _ := a.store.GetCacheStats()
	caching, queued, errCnt, doneCnt := a.store.CountPinQueueByStatus()
	live := a.offline.PinProgress()
	if live.Running {
		oscr.queue, _ = a.store.ListPinQueueDetailed()
	}

	// Summary Card
	c.FillRoundRect(14, 50, c.W-28, 56, 8, colPanel)
	c.StrokeRoundRect(14, 50, c.W-28, 56, 8, colBorder)
	maxBytes := int64(a.cfg.MaxCacheMB) * 1024 * 1024
	frac := 0.0
	if maxBytes > 0 {
		frac = float64(stats.CacheBytes) / float64(maxBytes)
	}
	limitTxt := "Unlimited"
	if a.cfg.MaxCacheMB > 0 {
		limitTxt = fmt.Sprintf("%d MB", a.cfg.MaxCacheMB)
	}
	c.DrawText(24, 68, fmt.Sprintf("Storage: %s / %s", formatBytes(stats.CacheBytes), limitTxt), 11.5, true, colText)
	wBadge, wbg, wfg := "IDLE", colCard, colMuted
	if !a.offline.IsOnline() {
		wBadge, wbg, wfg = "OFFLINE", colWarnDim, colWarn
	} else if live.Running {
		wBadge, wbg, wfg = fmt.Sprintf("SYNCING %d%%", live.Percent), colCardSel, colAccent
	} else if queued > 0 {
		wBadge, wbg, wfg = fmt.Sprintf("%d PENDING", queued), colWarnDim, colWarn
	}
	bw := a.fonts.MeasureWidth(wBadge, 9.5, true) + 14
	c.DrawPill(c.W-24-bw, 55, wBadge, wbg, wfg, 9.5)
	c.DrawProgressBar(24, 75, c.W-48, 7, frac, colCard, colSuccess)
	summary := fmt.Sprintf("Ready: %d   Pending: %d   Active: %d   Errors: %d   SD: %d   Pin Done: %d",
		stats.CacheTrackCount, queued, caching, errCnt, stats.SDLocalCount, doneCnt)
	c.DrawTextClipped(24, 99, c.W-48, summary, 10, false, colMuted)

	// Tab Bar
	tabs := []string{
		fmt.Sprintf("Queue (%d)", len(oscr.queue)),
		fmt.Sprintf("Cached (%d)", len(oscr.cached)),
		fmt.Sprintf("SD (%d)", len(oscr.sd)),
		"Manage",
	}
	tabY := 112
	gap := 6
	tabW := (c.W - 28 - gap*3) / 4
	for i, lbl := range tabs {
		tx := 14 + i*(tabW+gap)
		bg, fg := colCard, colMuted
		if i == oscr.tab {
			bg, fg = colCardSel, colAccent
		}
		c.FillRoundRect(tx, tabY, tabW, 28, 7, bg)
		if i == oscr.tab {
			c.StrokeRoundRect(tx, tabY, tabW, 28, 7, colAccent)
		}
		tw := a.fonts.MeasureWidth(lbl, 10.5, true)
		c.DrawTextClipped(tx+(tabW-tw)/2, tabY+18, tabW-8, lbl, 10.5, true, fg)
	}

	// Tab Content
	listTop := 146
	bot := a.bottomInset()
	rowH := 46
	vis := maxInt(3, (c.H-listTop-bot)/rowH)
	if oscr.cursor < oscr.scroll {
		oscr.scroll = oscr.cursor
	}
	if oscr.cursor >= oscr.scroll+vis {
		oscr.scroll = oscr.cursor - vis + 1
	}

	switch oscr.tab {
	case offTabQueue:
		if len(oscr.queue) == 0 {
			c.DrawWrappedText(24, listTop+30, c.W-48, 3, "Pin queue is empty. Press Y (Pin) on any track or Start (Pin All) on a playlist/album to download for offline listening.", 12.5, false, colMuted)
		} else {
			end := minInt(len(oscr.queue), oscr.scroll+vis)
			for i := oscr.scroll; i < end; i++ {
				it := oscr.queue[i]
				y := listTop + (i-oscr.scroll)*rowH
				bg := colCard
				if i == oscr.cursor {
					bg = colCardSel
				}
				c.FillRoundRect(14, y, c.W-28, rowH-5, 8, bg)
				if i == oscr.cursor {
					c.StrokeRoundRect(14, y, c.W-28, rowH-5, 8, colAccent)
				}
				c.DrawTextClipped(24, y+18, c.W-180, it.Name, 12.5, true, colText)
				sub := it.Artist
				if it.Status == "error" && it.LastError != "" {
					sub = "Err: " + it.LastError
				} else if it.Status == "caching" && live.CurrentURI == it.TrackURI {
					sub = fmt.Sprintf("%s · %s downloaded", formatBytes(live.BytesDone), formatDuration(int(live.CapturedSec)))
				} else if it.SizeBytes > 0 {
					sub = fmt.Sprintf("%s · %s", it.Artist, formatBytes(it.SizeBytes))
				}
				c.DrawTextClipped(24, y+34, c.W-180, sub, 10, false, colMuted)

				badge, bbg, bfg := "PENDING", colWarnDim, colWarn
				pct := 0.0
				showBar := false
				switch it.Status {
				case "caching":
					p := live.Percent
					if live.CurrentURI != it.TrackURI {
						p = 0
					}
					badge, bbg, bfg = fmt.Sprintf("%d%%", p), colCardSel, colAccent
					pct = float64(p) / 100.0
					showBar = true
				case "error":
					badge, bbg, bfg = "ERROR", colPanel, colDanger
				case "done":
					badge, bbg, bfg = "DONE", colSuccess, colText
					if it.SizeBytes > 0 {
						badge = "DONE · " + formatBytes(it.SizeBytes)
					}
				}
				pw := a.fonts.MeasureWidth(badge, 9.5, true) + 14
				c.DrawPill(c.W-24-pw, y+10, badge, bbg, bfg, 9.5)
				if showBar {
					c.DrawProgressBar(c.W-150, y+30, 126, 5, pct, colPanel, colAccent)
				}
			}
		}
		a.drawFooter("L1/R1: Tab  A: Play/Retry  Y: Remove  X: Retry Failed  Start: Sync/Pause  B: Back")

	case offTabCached:
		if len(oscr.cached) == 0 {
			c.DrawWrappedText(24, listTop+30, c.W-48, 3, "No offline MA tracks cached yet.", 12.5, false, colMuted)
		} else {
			end := minInt(len(oscr.cached), oscr.scroll+vis)
			for i := oscr.scroll; i < end; i++ {
				tr := oscr.cached[i]
				y := listTop + (i-oscr.scroll)*rowH
				bg := colCard
				if i == oscr.cursor {
					bg = colCardSel
				}
				c.FillRoundRect(14, y, c.W-28, rowH-5, 8, bg)
				if i == oscr.cursor {
					c.StrokeRoundRect(14, y, c.W-28, rowH-5, 8, colAccent)
				}
				c.DrawTextClipped(24, y+18, c.W-170, tr.Name, 12.5, true, colText)
				sub := fmt.Sprintf("%s · %s · %s", tr.Artist, strings.ToUpper(tr.LocalCodec), formatBytes(tr.FileSize))
				c.DrawTextClipped(24, y+34, c.W-170, sub, 10, false, colMuted)
				badge, bbg, bfg := "AUTO", colPanel, colAccent
				if tr.Pinned {
					badge, bbg, bfg = "PINNED", colSuccess, colText
				}
				pw := a.fonts.MeasureWidth(badge, 9.5, true) + 14
				c.DrawPill(c.W-24-pw, y+12, badge, bbg, bfg, 9.5)
			}
		}
		a.drawFooter("L1/R1: Tab  A: Play  Y: Remove Offline  B: Back")

	case offTabSD:
		if len(oscr.sd) == 0 {
			c.DrawWrappedText(24, listTop+30, c.W-48, 3, "No SD card tracks found in "+a.cfg.MusicDir+". Press X to rescan.", 12.5, false, colMuted)
		} else {
			end := minInt(len(oscr.sd), oscr.scroll+vis)
			for i := oscr.scroll; i < end; i++ {
				tr := oscr.sd[i]
				y := listTop + (i-oscr.scroll)*rowH
				bg := colCard
				if i == oscr.cursor {
					bg = colCardSel
				}
				c.FillRoundRect(14, y, c.W-28, rowH-5, 8, bg)
				if i == oscr.cursor {
					c.StrokeRoundRect(14, y, c.W-28, rowH-5, 8, colAccent)
				}
				c.DrawTextClipped(24, y+18, c.W-140, tr.Name, 12.5, true, colText)
				c.DrawTextClipped(24, y+34, c.W-140, fmt.Sprintf("%s · %s", tr.Artist, formatBytes(tr.FileSize)), 10, false, colMuted)
				pw := a.fonts.MeasureWidth("SD LOCAL", 9.5, true) + 14
				c.DrawPill(c.W-24-pw, y+12, "SD LOCAL", colPanel, colWarn, 9.5)
			}
		}
		a.drawFooter("L1/R1: Tab  A: Play  X: Rescan SD  B: Back")

	default: // offTabManage
		items := a.offlineManageItems()
		for i, it := range items {
			y := listTop + i*42
			bg := colCard
			if i == oscr.cursor {
				bg = colCardSel
			}
			c.FillRoundRect(14, y, c.W-28, 36, 8, bg)
			if i == oscr.cursor {
				c.StrokeRoundRect(14, y, c.W-28, 36, 8, colAccent)
			}
			c.DrawTextClipped(26, y+22, c.W-210, it.l, 12.5, true, colText)
			if it.v != "" {
				tw := a.fonts.MeasureWidth(it.v, 11, false)
				c.DrawTextClipped(c.W-26-tw, y+22, 190, it.v, 11, false, colAccent)
			}
		}
		a.drawFooter("L1/R1: Tab  A: Execute  B: Back")
	}
}
