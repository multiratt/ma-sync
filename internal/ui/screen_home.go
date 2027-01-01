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
	if snap.Track != nil {
		npSub = snap.Track.Name
	}
	return []homeTile{
		{"nowplaying", "Now Playing", npSub, func() { a.pushScreen(ScreenNowPlaying) }},
		{"search", "Search", "OSK / Phone Thai", func() { a.openSearch() }},
		{"offline", "Offline Library", fmt.Sprintf("%d cached · %d pin", stats.CacheTrackCount, stats.PinQueuedCount), func() { a.openOfflineScreen() }},
		{"tracks", "All Tracks", fmt.Sprintf("%d songs", a.store.CountAllTracks()), func() { a.openTracksView("All Tracks", trackSourceAll, "") }},
		{"playlists", "Playlists", "Library & Saved", func() { a.openLibrary(libPlaylists) }},
		{"albums", "Albums", "Browse Albums", func() { a.openLibrary(libAlbums) }},
		{"artists", "Artists", "Browse Artists", func() { a.openLibrary(libArtists) }},
		{"favorites", "Favorites", "Starred Tracks", func() { a.openTracksView("Favorites", trackSourceFavorites, "") }},
		{"recent", "Recently Played", "History", func() { a.openTracksView("Recently Played", trackSourceRecent, "") }},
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
			a.pushScreen(ScreenNowPlaying)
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
		if curRow < h.scroll {
			h.scroll = curRow
		}
		if curRow >= h.scroll+visRows {
			h.scroll = curRow - visRows + 1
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
		a.pushScreen(ScreenNowPlaying)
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

	if a.cfg.HomeLayout != "list" {
		cols := a.homeCols()
		visRows := 3
		padX, gap := 14, 10
		topY := 52
		availH := c.H - topY - bot - 8
		cardH := maxInt(76, (availH-(visRows-1)*gap)/visRows)
		cardW := (c.W - padX*2 - (cols-1)*gap) / cols
		iconSz := minInt(cardH-46, 56)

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
		rowH := 44
		vis := maxInt(4, (c.H-52-bot)/rowH)
		if h.cursor < h.scroll {
			h.scroll = h.cursor
		}
		if h.cursor >= h.scroll+vis {
			h.scroll = h.cursor - vis + 1
		}
		end := minInt(len(tiles), h.scroll+vis)
		for i := h.scroll; i < end; i++ {
			t := tiles[i]
			y := 52 + (i-h.scroll)*rowH
			sel := i == h.cursor
			bg := colCard
			if sel {
				bg = colCardSel
			}
			c.FillRoundRect(14, y, c.W-28, rowH-4, 8, bg)
			if sel {
				c.StrokeRoundRect(14, y, c.W-28, rowH-4, 8, colAccent)
			}
			gfx.DrawMusicIcon(c, t.icon, 22, y+5, 30)
			c.DrawTextClipped(62, y+18, c.W-90, t.title, 13.5, true, colText)
			c.DrawTextClipped(62, y+33, c.W-90, t.sub, 10.5, false, colMuted)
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
