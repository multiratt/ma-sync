package ui

import (
	"context"
	"fmt"
	"image/color"
	"strings"
	"time"

	"ma-rocknix/internal/audio"
	"ma-rocknix/internal/ui/gfx"
)

const npQuickControlCount = 4

type nowPlayingState struct {
	showQueue bool
	qCursor   int
	qScroll   int
}

func (a *App) cycleSleepTimer() {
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
}

func (a *App) npStyleLabel() string {
	if a.cfg.NowPlayingStyle == "full_art" {
		return "Full Cover"
	}
	return "Classic"
}

func (a *App) toggleNPStyle() {
	if a.cfg.NowPlayingStyle == "full_art" {
		a.cfg.NowPlayingStyle = "classic"
	} else {
		a.cfg.NowPlayingStyle = "full_art"
	}
	_ = a.cfg.Save()
}

func (a *App) handleNowPlaying(act Action) {
	nps := a.np
	snap := a.engine.Snapshot()
	if nps.showQueue {
		totalRows := npQuickControlCount + len(snap.Queue)
		switch act {
		case ActionBack, ActionStart:
			nps.showQueue = false
		case ActionUp:
			if nps.qCursor > 0 {
				nps.qCursor--
			} else if totalRows > 0 {
				nps.qCursor = totalRows - 1
			}
		case ActionDown:
			if totalRows > 0 {
				nps.qCursor = (nps.qCursor + 1) % totalRows
			}
		case ActionX:
			a.engine.ToggleShuffle()
			lbl := "OFF"
			if a.engine.Snapshot().Shuffle {
				lbl = "ON"
			}
			a.showToast("Shuffle: "+lbl, colAccent, 1400*time.Millisecond)
		case ActionY:
			a.engine.CycleRepeat()
			a.showToast("Repeat: "+strings.ToUpper(a.engine.Snapshot().RepeatMode), colAccent, 1400*time.Millisecond)
		case ActionLeft, ActionRight, ActionConfirm:
			switch nps.qCursor {
			case 0:
				a.engine.ToggleShuffle()
			case 1:
				a.engine.CycleRepeat()
			case 2:
				a.toggleNPStyle()
			case 3:
				a.cycleSleepTimer()
			default:
				if act == ActionConfirm {
					qi := nps.qCursor - npQuickControlCount
					if qi >= 0 && qi < len(snap.Queue) {
						a.engine.PlayQueue(snap.Queue, qi)
					}
					nps.showQueue = false
				}
			}
		}
		return
	}

	switch act {
	case ActionBack:
		a.popScreen()
	case ActionConfirm:
		a.engine.TogglePlayPause()
	case ActionLeft:
		a.engine.SeekDelta(-10)
	case ActionRight:
		a.engine.SeekDelta(10)
	case ActionL1:
		a.engine.Previous()
	case ActionR1:
		a.engine.Next()
	case ActionUp:
		a.engine.AdjustVolume(5)
		a.showVolHUD()
	case ActionDown:
		a.engine.AdjustVolume(-5)
		a.showVolHUD()
	case ActionX:
		if snap.Track != nil {
			fav, queued := a.offline.ToggleFavorite(context.Background(), *snap.Track)
			if queued {
				a.showToast("Fav queued (offline)", colWarn, 2*time.Second)
			} else if fav {
				a.showToast("Favorited ★", colSuccess, 1500*time.Millisecond)
			} else {
				a.showToast("Unfavorited", colMuted, 1500*time.Millisecond)
			}
		}
	case ActionY:
		if snap.Track != nil && snap.Track.Provider != "sd_local" {
			if snap.Track.Pinned || snap.Track.PinStatus == "queued" || snap.Track.PinStatus == "caching" {
				_ = a.offline.UnpinTrack(snap.Track.URI)
				a.engine.SetTrackPinState(snap.Track.URI, false, false, "")
				a.showToast("Unpinned & removed offline", colMuted, 1800*time.Millisecond)
			} else {
				_ = a.offline.PinTrack(*snap.Track)
				a.engine.SetTrackPinState(snap.Track.URI, true, snap.Track.IsLocal, "queued")
				a.showToast("Pinned for Offline!", colSuccess, 2*time.Second)
			}
		}
	case ActionStart:
		nps.showQueue = true
		nps.qCursor = 0
		nps.qScroll = 0
	case ActionSelect:
		a.engine.CycleRepeat()
		a.showToast("Repeat: "+strings.ToUpper(a.engine.Snapshot().RepeatMode), colAccent, 1200*time.Millisecond)
	}
}

func (a *App) renderNowPlaying(c *gfx.Canvas) {
	snap := a.engine.Snapshot()

	if snap.Track == nil {
		a.drawHeader("Now Playing")
		c.DrawText(40, c.H/2, "Nothing playing — pick a track from Library or Search.", 14, false, colMuted)
		a.drawFooter("B: Back")
		return
	}

	if a.cfg.NowPlayingStyle == "full_art" {
		a.renderNowPlayingFullArt(c, snap)
	} else {
		a.renderNowPlayingClassic(c, snap)
	}

	if a.np.showQueue {
		a.renderQueueOverlay(c, snap)
	}
}

func (a *App) renderQueueOverlay(c *gfx.Canvas, snap audio.Snapshot) {
	c.FillRect(0, 0, c.W, c.H, colOverlay)
	c.FillRoundRect(16, 46, c.W-32, c.H-88, 10, colPanel)
	c.StrokeRoundRect(16, 46, c.W-32, c.H-88, 10, colAccent)
	c.DrawText(30, 72, fmt.Sprintf("Controls & Play Queue (%d)", len(snap.Queue)), 15, true, colAccent)

	shuffleVal := "OFF"
	if snap.Shuffle {
		shuffleVal = "ON"
	}
	type overlayRow struct {
		isCtrl  bool
		label   string
		val     string
		playing bool
	}
	rows := make([]overlayRow, 0, npQuickControlCount+len(snap.Queue))
	rows = append(rows,
		overlayRow{isCtrl: true, label: "Shuffle", val: shuffleVal},
		overlayRow{isCtrl: true, label: "Repeat Mode", val: strings.ToUpper(snap.RepeatMode)},
		overlayRow{isCtrl: true, label: "Now Playing Style", val: a.npStyleLabel()},
		overlayRow{isCtrl: true, label: "Sleep Timer", val: a.sleepTimerLabel()},
	)
	for i, tr := range snap.Queue {
		lbl := tr.Name
		if i == snap.QueueIndex {
			lbl = "▶ " + lbl
		}
		rows = append(rows, overlayRow{label: lbl, val: tr.Artist, playing: i == snap.QueueIndex})
	}

	rowH := 34
	vis := maxInt(4, (c.H-148)/rowH)
	if a.np.qCursor >= len(rows) {
		a.np.qCursor = maxInt(0, len(rows)-1)
	}
	if a.np.qCursor < a.np.qScroll {
		a.np.qScroll = a.np.qCursor
	}
	if a.np.qCursor >= a.np.qScroll+vis {
		a.np.qScroll = a.np.qCursor - vis + 1
	}
	end := minInt(len(rows), a.np.qScroll+vis)
	for i := a.np.qScroll; i < end; i++ {
		r := rows[i]
		y := 86 + (i-a.np.qScroll)*rowH
		bg := colCard
		if i == a.np.qCursor {
			bg = colCardSel
		}
		c.FillRoundRect(26, y, c.W-52, rowH-4, 6, bg)
		if i == a.np.qCursor {
			c.StrokeRoundRect(26, y, c.W-52, rowH-4, 6, colAccent)
		}
		if r.isCtrl {
			c.DrawTextClipped(38, y+20, c.W-200, r.label, 12, true, colText)
			tw := a.fonts.MeasureWidth(r.val, 11.5, true)
			c.DrawText(c.W-38-tw, y+20, r.val, 11.5, true, colAccent)
		} else {
			tc := colText
			if r.playing {
				tc = colAccent
			}
			c.DrawTextClipped(38, y+20, c.W-220, r.label, 12, r.playing, tc)
			if r.val != "" {
				c.DrawTextClipped(c.W-200, y+20, 160, r.val, 10.5, false, colMuted)
			}
		}
	}
	a.drawFooter("A/L/R: Toggle/Jump  X: Shuffle  Y: Repeat  B/Start: Close")
}

func (a *App) renderNowPlayingFullArt(c *gfx.Canvas, snap audio.Snapshot) {
	tr := snap.Track
	if img := a.cachedImage(tr.LocalCover); img != nil {
		c.BlitImageCover(img, 0, 0, c.W, c.H)
	} else {
		c.Clear(colBg)
		iconSz := minInt(220, c.H-160)
		gfx.DrawMusicIcon(c, "nowplaying", (c.W-iconSz)/2, (c.H-iconSz)/2-24, iconSz)
		if tr.ImageURL != "" {
			uri := tr.URI
			a.ensureCoverAsync(tr.ImageURL, func(lp string) {
				_ = a.store.SetTrackLocalCover(uri, lp)
				a.engine.SetTrackLocalCover(uri, lp)
			})
		}
	}

	// Subtle top & bottom gradient scrims for crisp legibility (no header/footer/progress bar).
	c.FillVerticalGradient(0, 0, c.W, 56, color.RGBA{0, 0, 0, 150}, color.RGBA{0, 0, 0, 0})
	c.FillVerticalGradient(0, c.H-160, c.W, 160, color.RGBA{0, 0, 0, 0}, color.RGBA{0, 0, 0, 230})

	// Minimal top-right badges only when relevant.
	pillBg := color.RGBA{12, 16, 22, 185}
	px := c.W - 16
	drawRightPill := func(label string, bg, fg color.RGBA) {
		pw := a.fonts.MeasureWidth(label, 10, true) + 14
		px -= pw
		c.DrawPill(px, 14, label, bg, fg, 10)
		px -= 6
	}
	switch {
	case snap.LastError == "OFFLINE" || (!a.offline.IsOnline() && snap.Source == "cloud"):
		drawRightPill("OFFLINE", colWarnDim, colWarn)
	case snap.Seeking:
		drawRightPill("SEEKING...", colWarnDim, colWarn)
	case snap.State == audio.StateLoading:
		drawRightPill("LOADING...", pillBg, colAccent)
	case snap.State == audio.StateBuffering || snap.Buffering:
		drawRightPill("BUFFERING...", colWarnDim, colWarn)
	case snap.State == audio.StatePaused:
		drawRightPill("PAUSED", pillBg, colText)
	}
	if snap.RepeatMode == "one" {
		drawRightPill("RPT:1", pillBg, colAccent)
	} else if snap.RepeatMode == "all" {
		drawRightPill("RPT:ALL", pillBg, colAccent)
	}
	if snap.Shuffle {
		drawRightPill("SHF", pillBg, colAccent)
	}
	if tr.Pinned || tr.PinStatus == "queued" || tr.PinStatus == "caching" {
		drawRightPill("⬇", pillBg, colSuccess)
	}
	if tr.Favorite {
		drawRightPill("★", pillBg, colWarn)
	}
	spkName := strings.TrimSpace(snap.PlayerName)
	if spkName == "" {
		spkName = "This Device"
	}
	maxSpkW := maxInt(80, px-26)
	spkLbl := a.fonts.Truncate("♪ "+spkName, 10.5, true, maxSpkW-14)
	c.DrawPill(16, 14, spkLbl, pillBg, colText, 10.5)

	// Bottom info: Track Title, Artist Name, and Numeric Time ONLY (zero seek/progress bar).
	timeStr := fmt.Sprintf("%s / %s", formatDuration(snap.PositionS), formatDuration(snap.DurationS))
	if snap.DurationS == 0 && (snap.Source == "cloud" || snap.Source == "remote") {
		timeStr = "LIVE · " + formatDuration(snap.PositionS)
	}
	timeW := a.fonts.MeasureWidth(timeStr, 14, true)
	c.DrawText(c.W-22-timeW, c.H-24, timeStr, 14, true, colText)
	c.DrawTextClipped(22, c.H-24, maxInt(100, c.W-60-timeW), tr.Artist, 14, false, colAccent)

	titleLines := a.fonts.Wrap(tr.Name, 20, true, c.W-44, 2)
	titleY := c.H - 54
	if len(titleLines) > 1 {
		titleY = c.H - 80
	}
	for i, line := range titleLines {
		c.DrawText(22, titleY+i*26, line, 20, true, colText)
	}
}

func (a *App) renderNowPlayingClassic(c *gfx.Canvas, snap audio.Snapshot) {
	a.drawHeader("Now Playing")
	tr := snap.Track
	artSz := minInt(190, c.H-180)
	artX, artY := 24, 66
	c.FillRoundRect(artX, artY, artSz, artSz, 12, colPanel)
	c.StrokeRoundRect(artX, artY, artSz, artSz, 12, colBorder)
	if img := a.cachedImage(tr.LocalCover); img != nil {
		c.BlitImageFit(img, artX+4, artY+4, artSz-8, artSz-8)
	} else {
		gfx.DrawMusicIcon(c, "nowplaying", artX+18, artY+18, artSz-36)
		if tr.ImageURL != "" {
			uri := tr.URI
			a.ensureCoverAsync(tr.ImageURL, func(lp string) {
				_ = a.store.SetTrackLocalCover(uri, lp)
				a.engine.SetTrackLocalCover(uri, lp)
			})
		}
	}

	rx := artX + artSz + 22
	rw := c.W - rx - 24
	badge := snap.Source
	if badge == "" {
		badge = "cloud"
	}
	if snap.Codec != "" {
		badge += " · " + snap.Codec
	}
	bw := c.DrawPill(rx, artY+4, badge, colCardSel, colAccent, 10.5)
	switch {
	case snap.Seeking:
		c.DrawPill(rx+bw+8, artY+4, "SEEKING...", colWarnDim, colWarn, 10.5)
	case snap.State == audio.StateLoading:
		c.DrawPill(rx+bw+8, artY+4, "LOADING...", colCardSel, colAccent, 10.5)
	case snap.State == audio.StateBuffering || snap.Buffering:
		c.DrawPill(rx+bw+8, artY+4, "BUFFERING...", colWarnDim, colWarn, 10.5)
	}
	c.DrawWrappedText(rx, artY+52, rw, 2, tr.Name, 19, true, colText)
	c.DrawTextClipped(rx, artY+108, rw, tr.Artist, 14, false, colAccent)
	c.DrawTextClipped(rx, artY+132, rw, tr.Album, 12, false, colMuted)
	c.DrawTextClipped(rx, artY+160, rw, fmt.Sprintf("Output: %s  |  Vol: %d%%", snap.PlayerName, snap.Volume), 11, false, colMuted)

	if snap.LastError == "OFFLINE" || (!a.offline.IsOnline() && snap.Source == "cloud") {
		c.DrawTextClipped(rx, artY+182, rw, "OFFLINE — Network unavailable", 11, true, colWarn)
	} else if snap.LastError != "" {
		c.DrawTextClipped(rx, artY+182, rw, "Err: "+snap.LastError, 11, true, colDanger)
	}

	// Progress bar (or LIVE indicator for duration-less Radio)
	barY := artY + artSz + 28
	if snap.DurationS == 0 && (snap.Source == "cloud" || snap.Source == "remote") {
		pw := c.DrawPill(24, barY-4, "LIVE", colDanger, colText, 11)
		c.DrawText(24+pw+12, barY+10, formatDuration(snap.PositionS)+" elapsed", 12, true, colText)
	} else {
		frac := 0.0
		if snap.DurationS > 0 {
			frac = float64(snap.PositionS) / float64(snap.DurationS)
		}
		c.DrawProgressBar(24, barY, c.W-48, 10, frac, colCard, colAccent)
		c.DrawText(24, barY+26, formatDuration(snap.PositionS), 11.5, false, colMuted)
		durStr := formatDuration(snap.DurationS)
		dw := a.fonts.MeasureWidth(durStr, 11.5, false)
		c.DrawText(c.W-24-dw, barY+26, durStr, 11.5, false, colMuted)
	}

	stateLbl := "STOPPED"
	stateCol := colMuted
	switch {
	case snap.Seeking:
		stateLbl = "SEEKING..."
		stateCol = colWarn
	case snap.State == audio.StateLoading:
		stateLbl = "LOADING..."
		stateCol = colAccent
	case snap.State == audio.StateBuffering || snap.Buffering:
		stateLbl = "BUFFERING..."
		stateCol = colWarn
	case snap.State == audio.StatePlaying:
		stateLbl = "PLAYING"
		stateCol = colSuccess
	case snap.State == audio.StatePaused:
		stateLbl = "PAUSED"
		stateCol = colMuted
	}
	shfTxt := "OFF"
	if snap.Shuffle {
		shfTxt = "ON"
	}
	stTxt := fmt.Sprintf("%s   ·   Repeat: %s   ·   Shuffle: %s", stateLbl, strings.ToUpper(snap.RepeatMode), shfTxt)
	sw := a.fonts.MeasureWidth(stTxt, 12, true)
	c.DrawText((c.W-sw)/2, barY+52, stTxt, 12, true, stateCol)

	a.drawFooter("A: Play/Pause  L/R: Seek  L1/R1: Prev/Next  X: ★Fav  Y: ⬇Pin  Sel: Repeat  Start: Queue/Shuffle")
}
