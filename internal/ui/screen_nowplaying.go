package ui

import (
	"context"
	"fmt"
	"time"

	"ma-rocknix/internal/audio"
	"ma-rocknix/internal/ui/gfx"
)

type nowPlayingState struct {
	showQueue bool
	qCursor   int
	qScroll   int
}

func (a *App) handleNowPlaying(act Action) {
	nps := a.np
	snap := a.engine.Snapshot()
	if nps.showQueue {
		switch act {
		case ActionBack, ActionStart:
			nps.showQueue = false
		case ActionUp:
			if nps.qCursor > 0 {
				nps.qCursor--
			}
		case ActionDown:
			if nps.qCursor < len(snap.Queue)-1 {
				nps.qCursor++
			}
		case ActionConfirm:
			if len(snap.Queue) > 0 {
				a.engine.PlayQueue(snap.Queue, nps.qCursor)
			}
			nps.showQueue = false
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
		nps.qCursor = maxInt(0, snap.QueueIndex)
	case ActionSelect:
		a.engine.CycleRepeat()
		a.showToast("Repeat: "+a.engine.Snapshot().RepeatMode, colAccent, 1200*time.Millisecond)
	}
}

func (a *App) renderNowPlaying(c *gfx.Canvas) {
	a.drawHeader("Now Playing")
	snap := a.engine.Snapshot()

	if a.np.showQueue {
		c.FillRoundRect(16, 56, c.W-32, c.H-100, 10, colPanel)
		c.StrokeRoundRect(16, 56, c.W-32, c.H-100, 10, colAccent)
		c.DrawText(30, 82, fmt.Sprintf("Play Queue (%d)", len(snap.Queue)), 15, true, colAccent)
		rowH := 36
		vis := maxInt(4, (c.H-150)/rowH)
		if a.np.qCursor < a.np.qScroll {
			a.np.qScroll = a.np.qCursor
		}
		if a.np.qCursor >= a.np.qScroll+vis {
			a.np.qScroll = a.np.qCursor - vis + 1
		}
		end := minInt(len(snap.Queue), a.np.qScroll+vis)
		for i := a.np.qScroll; i < end; i++ {
			tr := snap.Queue[i]
			y := 96 + (i-a.np.qScroll)*rowH
			bg := colCard
			if i == a.np.qCursor {
				bg = colCardSel
			}
			c.FillRoundRect(26, y, c.W-52, rowH-4, 6, bg)
			lbl := tr.Name
			if i == snap.QueueIndex {
				lbl = "▶ " + lbl
			}
			c.DrawTextClipped(38, y+21, c.W-100, lbl, 12, i == snap.QueueIndex, colText)
		}
		a.drawFooter("A: Jump  B/Start: Close Queue")
		return
	}

	if snap.Track == nil {
		c.DrawText(40, c.H/2, "Nothing playing — pick a track from Library or Search.", 14, false, colMuted)
		a.drawFooter("B: Back")
		return
	}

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

	// Progress bar
	barY := artY + artSz + 28
	frac := 0.0
	if snap.DurationS > 0 {
		frac = float64(snap.PositionS) / float64(snap.DurationS)
	}
	c.DrawProgressBar(24, barY, c.W-48, 10, frac, colCard, colAccent)
	c.DrawText(24, barY+26, formatDuration(snap.PositionS), 11.5, false, colMuted)
	durStr := formatDuration(snap.DurationS)
	dw := a.fonts.MeasureWidth(durStr, 11.5, false)
	c.DrawText(c.W-24-dw, barY+26, durStr, 11.5, false, colMuted)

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
	stTxt := fmt.Sprintf("%s   ·   Repeat: %s   ·   Shuffle: %v", stateLbl, snap.RepeatMode, snap.Shuffle)
	sw := a.fonts.MeasureWidth(stTxt, 12, true)
	c.DrawText((c.W-sw)/2, barY+52, stTxt, 12, true, stateCol)

	a.drawFooter("A: Play/Pause  L/R: Seek  L1/R1: Prev/Next  Up/Dn: Vol  X: ★Fav  Y: ⬇Pin  Start: Queue")
}
