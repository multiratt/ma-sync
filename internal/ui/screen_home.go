package ui

import (
	"context"
	"fmt"
	"time"

	"ma-rocknix/internal/ui/gfx"
)

type homeState struct {
	cursor      int
	scroll      int
	confirmExit bool
}

type homeTile struct {
	icon  string
	title string
	sub   string
	open  func()
}

func (a *App) homeTiles() []homeTile {
	stats, _ := a.store.GetCacheStats()
	snap := a.engine.Snapshot()
	npSub := "Nothing playing"
	a.mu.Lock()
	activeCnt := len(a.activeSessions)
	a.mu.Unlock()
	if activeCnt > 1 {
		npSub = fmt.Sprintf("%d speakers playing", activeCnt)
	} else if snap.Track != nil {
		npSub = snap.Track.Name
	}
	radioSub := "Live Streams"
	if rc := a.store.CountRadios(); rc > 0 {
		radioSub = fmt.Sprintf("%d stations", rc)
	}
	podSub := "Shows & Episodes"
	if pc := a.store.CountPodcasts(); pc > 0 {
		podSub = fmt.Sprintf("%d shows", pc)
	}
	return []homeTile{
		{"nowplaying", "Now Playing", npSub, func() { a.openNowPlaying() }},
		{"search", "Search", "OSK / Phone Thai", func() { a.openSearch() }},
		{"recent", "Recently Played", "History", func() { a.openTracksView("Recently Played", trackSourceRecent, "") }},
		{"favorites", "Favorites", "Starred Tracks", func() { a.openTracksView("Favorites", trackSourceFavorites, "") }},
		{"offline", "Offline Library", fmt.Sprintf("%d cached · %d pin", stats.CacheTrackCount, stats.PinQueuedCount), func() { a.openOfflineScreen() }},
		{"tracks", "All Tracks", fmt.Sprintf("%d songs", a.store.CountAllTracks()), func() { a.openTracksView("All Tracks", trackSourceAll, "") }},
		{"playlists", "Playlists", "Library & Saved", func() { a.openLibrary(libPlaylists) }},
		{"albums", "Albums", "Browse Albums", func() { a.openLibrary(libAlbums) }},
		{"artists", "Artists", "Browse Artists", func() { a.openLibrary(libArtists) }},
		{"radio", "Radio", radioSub, func() { a.openLibrary(libRadios) }},
		{"podcasts", "Podcasts", podSub, func() { a.openLibrary(libPodcasts) }},
		{"players", "Speakers", snap.PlayerName, func() { a.openPlayers() }},
		{"sd", "SD Card Music", fmt.Sprintf("%d local files", stats.SDLocalCount), func() { a.openTracksView("SD Card Music", trackSourceSD, "") }},
		{"settings", "Settings", a.cfg.DeviceName, func() { a.openSettings() }},
	}
}

func (a *App) homeCols() int {
	if a.canvas.W*2 >= a.canvas.H*3 {
		return 4
	}
	return 3
}

func (a *App) handleHome(act Action) {
	h := a.home
	if h.confirmExit {
		if act == ActionConfirm {
			a.running = false
		} else if act == ActionBack {
			h.confirmExit = false
		}
		return
	}
	tiles := a.homeTiles()
	total := len(tiles)
	cols := a.homeCols()
	isGrid := a.cfg.HomeLayout != "list"

	if isGrid {
		switch act {
		case ActionLeft:
			if h.cursor > 0 {
				h.cursor--
			}
		case ActionRight:
			if h.cursor < total-1 {
				h.cursor++
			}
		case ActionUp:
			if h.cursor-cols >= 0 {
				h.cursor -= cols
			}
		case ActionDown:
			if h.cursor+cols < total {
				h.cursor += cols
			} else if h.cursor/cols < (total-1)/cols {
				h.cursor = total - 1
			}
		case ActionConfirm:
			tiles[h.cursor].open()
			return
		case ActionX:
			a.triggerSyncCatalog()
			return
		case ActionY:
			a.openNowPlaying()
			return
		case ActionSelect:
			a.openSettings()
			return
		case ActionBack:
			h.confirmExit = true
			return
		}
		visRows := 3
		curRow := h.cursor / cols
		totalRows := (total + cols - 1) / cols
		if curRow < h.scroll {
			h.scroll = curRow
		}
		if curRow >= h.scroll+visRows {
			h.scroll = curRow - visRows + 1
		}
		maxScroll := maxInt(0, totalRows-visRows)
		if h.scroll > maxScroll {
			h.scroll = maxScroll
		}
		if h.scroll < 0 {
			h.scroll = 0
		}
		return
	}

	switch act {
	case ActionUp:
		if h.cursor > 0 {
			h.cursor--
		}
	case ActionDown:
		if h.cursor < total-1 {
			h.cursor++
		}
	case ActionConfirm:
		tiles[h.cursor].open()
	case ActionX:
		a.triggerSyncCatalog()
	case ActionY:
		a.openNowPlaying()
	case ActionSelect:
		a.openSettings()
	case ActionBack:
		h.confirmExit = true
	}
}

func (a *App) triggerSyncCatalog() {
	if !a.offline.IsOnline() {
		a.showToast("Offline: using cached catalog", colWarn, 2*time.Second)
		return
	}
	a.runTask("Sync Library", "Refreshing Music Assistant catalog...", func(say func(string)) {
		if err := a.offline.SyncCatalog(context.Background(), say); err != nil {
			a.showToast("Sync failed: "+err.Error(), colDanger, 3*time.Second)
			return
		}
		a.showToast("Library synced!", colSuccess, 2*time.Second)
	})
}

func (a *App) renderHome(c *gfx.Canvas) {
	a.drawHeader("MA-Sync")
	tiles := a.homeTiles()
	h := a.home
	bot := a.bottomInset()
	if len(tiles) == 0 {
		a.drawFooter("A: Open  X: Sync  Y: Player  M/F/P: Pocket Lock  Sel: Settings  B: Quit")
		return
	}
	if h.cursor >= len(tiles) {
		h.cursor = len(tiles) - 1
	}
	if h.cursor < 0 {
		h.cursor = 0
	}

	if a.cfg.HomeLayout != "list" {
		cols := a.homeCols()
		visRows := 3
		padX, gap := 14, 10
		topY := 52
		availH := c.H - topY - bot - 8
		cardH := maxInt(76, (availH-(visRows-1)*gap)/visRows)
		cardW := (c.W - padX*2 - (cols-1)*gap) / cols
		iconSz := minInt(cardH-46, 56)

		// Always clamp scroll & cursor visibility so List -> Grid never renders blank.
		totalRows := (len(tiles) + cols - 1) / cols
		curRow := h.cursor / cols
		if curRow < h.scroll {
			h.scroll = curRow
		}
		if curRow >= h.scroll+visRows {
			h.scroll = curRow - visRows + 1
		}
		maxScroll := maxInt(0, totalRows-visRows)
		if h.scroll > maxScroll {
			h.scroll = maxScroll
		}
		if h.scroll < 0 {
			h.scroll = 0
		}

		start := h.scroll * cols
		end := minInt(len(tiles), start+visRows*cols)
		for idx := start; idx < end; idx++ {
			t := tiles[idx]
			rel := idx - start
			r, col := rel/cols, rel%cols
			x := padX + col*(cardW+gap)
			y := topY + r*(cardH+gap)
			sel := idx == h.cursor
			bg := colCard
			if sel {
				bg = colCardSel
			}
			c.FillRoundRect(x, y, cardW, cardH, 10, bg)
			c.FillRect(x+10, y+2, cardW-20, 3, gfx.TileAccentColor(t.icon))
			if sel {
				c.StrokeRoundRect(x, y, cardW, cardH, 10, colAccent)
			}
			gfx.DrawMusicIcon(c, t.icon, x+(cardW-iconSz)/2, y+10, iconSz)
			tw := a.fonts.MeasureWidth(a.fonts.Truncate(t.title, 12, true, cardW-12), 12, true)
			c.DrawTextClipped(x+(cardW-tw)/2, y+cardH-22, cardW-12, t.title, 12, true, colText)
			sw := a.fonts.MeasureWidth(a.fonts.Truncate(t.sub, 9.5, false, cardW-12), 9.5, false)
			c.DrawTextClipped(x+(cardW-sw)/2, y+cardH-8, cardW-12, t.sub, 9.5, false, colMuted)
		}
	} else {
		topY := 52
		availH := c.H - topY - bot - 4
		vis := maxInt(4, availH/44)
		rowH := availH / vis
		if h.cursor < h.scroll {
			h.scroll = h.cursor
		}
		if h.cursor >= h.scroll+vis {
			h.scroll = h.cursor - vis + 1
		}
		maxScroll := maxInt(0, len(tiles)-vis)
		if h.scroll > maxScroll {
			h.scroll = maxScroll
		}
		if h.scroll < 0 {
			h.scroll = 0
		}
		end := minInt(len(tiles), h.scroll+vis)
		for i := h.scroll; i < end; i++ {
			t := tiles[i]
			y := topY + (i-h.scroll)*rowH
			boxH := rowH - 4
			sel := i == h.cursor
			bg := colCard
			if sel {
				bg = colCardSel
			}
			c.FillRoundRect(14, y, c.W-28, boxH, 8, bg)
			if sel {
				c.StrokeRoundRect(14, y, c.W-28, boxH, 8, colAccent)
			}
			iconSz := minInt(32, maxInt(24, boxH-10))
			gfx.DrawMusicIcon(c, t.icon, 22, y+(boxH-iconSz)/2, iconSz)
			midY := y + boxH/2
			c.DrawTextClipped(22+iconSz+12, midY-2, c.W-90, t.title, 13.5, true, colText)
			c.DrawTextClipped(22+iconSz+12, midY+13, c.W-90, t.sub, 10.5, false, colMuted)
		}
	}

	if h.confirmExit {
		c.FillRect(0, 0, c.W, c.H, colOverlay)
		mw, mh := minInt(380, c.W-48), 120
		mx, my := (c.W-mw)/2, (c.H-mh)/2
		c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
		c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)
		c.DrawText(mx+22, my+36, "Exit MA-Sync?", 17, true, colText)
		c.DrawText(mx+22, my+64, "Playback will stop.", 12, false, colMuted)
		c.DrawText(mx+22, my+98, "A: Exit    B: Cancel", 12.5, true, colAccent)
	}

	a.drawFooter("A: Open  X: Sync  Y: Player  M/F/P: Pocket Lock  Sel: Settings  B: Quit")
}
