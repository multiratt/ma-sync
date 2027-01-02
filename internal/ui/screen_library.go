package ui

import (
	"context"
	"fmt"
	"time"

	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui/gfx"
)

type libMode int

const (
	libPlaylists libMode = iota
	libAlbums
	libArtists
	libRadios
	libPodcasts
)

type trackSource int

const (
	trackSourceCollection trackSource = iota
	trackSourceAll
	trackSourceFavorites
	trackSourceRecent
	trackSourceSD
	trackSourceCached
)

type libraryState struct {
	mode      libMode
	playlists []store.Playlist
	albums    []store.Album
	artists   []store.Artist
	radios    []store.Radio
	podcasts  []store.Podcast
	cursor    int
	scroll    int
}

type tracksState struct {
	title         string
	source        trackSource
	collectionURI string
	tracks        []store.Track
	loading       bool
	loadErr       string
	cursor        int
	scroll        int
}

func (a *App) openLibrary(mode libMode) {
	ls := &libraryState{mode: mode}
	switch mode {
	case libPlaylists:
		ls.playlists, _ = a.store.ListPlaylists("", false, 300, 0)
	case libAlbums:
		ls.albums, _ = a.store.ListAlbums("", false, 400, 0)
	case libArtists:
		ls.artists, _ = a.store.ListArtists("", false, 400, 0)
	case libRadios:
		ls.radios, _ = a.store.ListRadios("", 200, 0)
	case libPodcasts:
		ls.podcasts, _ = a.store.ListPodcasts("", 200, 0)
	}
	a.library = ls
	a.pushScreen(ScreenLibrary)
}

func (a *App) openTracksView(title string, src trackSource, collURI string) {
	ts := &tracksState{title: title, source: src, collectionURI: collURI}
	a.tracks = ts
	a.reloadTracksView()
	a.pushScreen(ScreenTracks)
}

func (a *App) reloadTracksView() {
	ts := a.tracks
	switch ts.source {
	case trackSourceCollection:
		ts.tracks, _ = a.store.ListCollectionTracks(ts.collectionURI)
	case trackSourceAll:
		ts.tracks, _ = a.store.ListLibraryTracks("", 2000, 0)
	case trackSourceFavorites:
		ts.tracks, _ = a.store.ListTracks("", true, false, "", 500, 0)
	case trackSourceRecent:
		ts.tracks, _ = a.store.ListRecentPlayedTracks(50)
	case trackSourceSD:
		ts.tracks, _ = a.store.ListTracks("", false, true, "sd_local", 1000, 0)
	case trackSourceCached:
		ts.tracks, _ = a.store.ListTracks("", false, true, "ma_cache", 1000, 0)
	}
	if ts.cursor >= len(ts.tracks) {
		ts.cursor = maxInt(0, len(ts.tracks)-1)
	}
	a.markDirty()
}

func (a *App) libraryCount() int {
	switch a.library.mode {
	case libPlaylists:
		return len(a.library.playlists)
	case libAlbums:
		return len(a.library.albums)
	case libRadios:
		return len(a.library.radios)
	case libPodcasts:
		return len(a.library.podcasts)
	default:
		return len(a.library.artists)
	}
}

func (a *App) handleLibrary(act Action) {
	ls := a.library
	n := a.libraryCount()
	switch act {
	case ActionBack:
		a.popScreen()
	case ActionUp:
		if ls.cursor > 0 {
			ls.cursor--
		}
	case ActionDown:
		if ls.cursor < n-1 {
			ls.cursor++
		}
	case ActionL1:
		ls.cursor = maxInt(0, ls.cursor-6)
	case ActionR1:
		ls.cursor = minInt(maxInt(0, n-1), ls.cursor+6)
	case ActionY:
		a.triggerSyncCatalog()
	case ActionConfirm:
		if n == 0 {
			return
		}
		switch ls.mode {
		case libPlaylists:
			p := ls.playlists[ls.cursor]
			a.openTracksView(p.Name, trackSourceCollection, p.URI)
			if a.offline.IsOnline() && len(a.tracks.tracks) == 0 {
				a.tracks.loading = true
				go a.fetchCollectionOnline("playlist", p.ItemID, p.Provider, p.URI)
			}
		case libAlbums:
			al := ls.albums[ls.cursor]
			a.openTracksView(al.Name, trackSourceCollection, al.URI)
			if a.offline.IsOnline() && len(a.tracks.tracks) == 0 {
				a.tracks.loading = true
				go a.fetchCollectionOnline("album", al.ItemID, al.Provider, al.URI)
			}
		case libArtists:
			ar := ls.artists[ls.cursor]
			a.openTracksView(ar.Name, trackSourceCollection, ar.URI)
			if a.offline.IsOnline() && len(a.tracks.tracks) == 0 {
				a.tracks.loading = true
				go a.fetchCollectionOnline("artist", ar.ItemID, ar.Provider, ar.URI)
			}
		case libRadios:
			r := ls.radios[ls.cursor]
			tr := store.Track{
				URI:        r.URI,
				ItemID:     r.ItemID,
				Provider:   r.Provider,
				Name:       r.Name,
				Artist:     "Live Radio",
				Album:      "Radio",
				DurationS:  0,
				ImageURL:   r.ImageURL,
				LocalCover: r.LocalCover,
				Favorite:   r.Favorite,
			}
			a.engine.PlayQueue([]store.Track{tr}, 0)
			a.pushScreen(ScreenNowPlaying)
		case libPodcasts:
			pod := ls.podcasts[ls.cursor]
			a.openTracksView(pod.Name, trackSourceCollection, pod.URI)
			if a.offline.IsOnline() && len(a.tracks.tracks) == 0 {
				a.tracks.loading = true
				go a.fetchCollectionOnline("podcast", pod.ItemID, pod.Provider, pod.URI)
			}
		}
	}
}

func (a *App) fetchCollectionOnline(kind, itemID, provider, collURI string) {
	logging.Info("UI", "fetching %s tracks item_id=%s provider=%s uri=%s", kind, itemID, provider, collURI)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var err error
	var items []store.Track
	switch kind {
	case "playlist":
		raw, e := a.maClient.GetPlaylistTracks(ctx, itemID, provider)
		err = e
		for _, t := range raw {
			items = append(items, a.offline.TrackFromMA(t))
		}
	case "album":
		raw, e := a.maClient.GetAlbumTracks(ctx, itemID, provider)
		err = e
		for _, t := range raw {
			items = append(items, a.offline.TrackFromMA(t))
		}
	case "artist":
		raw, e := a.maClient.GetArtistTracks(ctx, itemID, provider)
		err = e
		for _, t := range raw {
			items = append(items, a.offline.TrackFromMA(t))
		}
	case "podcast":
		podName, podImg := collURI, ""
		if a.library != nil {
			for _, p := range a.library.podcasts {
				if p.URI == collURI {
					podName = p.Name
					podImg = p.ImageURL
					break
				}
			}
		}
		raw, e := a.maClient.GetPodcastEpisodes(ctx, itemID, provider)
		err = e
		for _, ep := range raw {
			items = append(items, a.offline.PodcastEpisodeTrackFromMA(ep, podName, collURI, podImg))
		}
	}
	a.mu.Lock()
	ts := a.tracks
	a.mu.Unlock()
	if err != nil {
		logging.Error("UI", "fetch %s tracks failed (%s): %v", kind, collURI, err)
		if ts != nil && ts.collectionURI == collURI {
			ts.loading = false
			ts.loadErr = "Load failed: " + err.Error()
		}
		a.showToast("Failed to load tracks: "+err.Error(), colDanger, 3*time.Second)
		a.markDirty()
		return
	}
	logging.Info("UI", "fetched %d %s track(s) for %s", len(items), kind, collURI)
	if len(items) > 0 {
		_ = a.store.SetCollectionTracks(collURI, items)
	}
	if ts != nil && ts.collectionURI == collURI {
		ts.loading = false
		ts.loadErr = ""
		a.reloadTracksView()
	}
	a.markDirty()
}

func (a *App) renderLibrary(c *gfx.Canvas) {
	title := "Playlists"
	iconKey := "playlists"
	switch a.library.mode {
	case libAlbums:
		title, iconKey = "Albums", "albums"
	case libArtists:
		title, iconKey = "Artists", "artists"
	case libRadios:
		title, iconKey = "Radio", "radio"
	case libPodcasts:
		title, iconKey = "Podcasts", "podcasts"
	}
	a.drawHeader(title)

	ls := a.library
	n := a.libraryCount()
	bot := a.bottomInset()
	topY := 52
	availH := c.H - topY - bot - 4
	vis := maxInt(4, availH/48)
	rowH := availH / vis
	if ls.cursor < ls.scroll {
		ls.scroll = ls.cursor
	}
	if ls.cursor >= ls.scroll+vis {
		ls.scroll = ls.cursor - vis + 1
	}
	maxScroll := maxInt(0, n-vis)
	if ls.scroll > maxScroll {
		ls.scroll = maxScroll
	}
	if ls.scroll < 0 {
		ls.scroll = 0
	}

	if n == 0 {
		c.DrawWrappedText(24, 140, c.W-48, 3, "No items cached yet. Press Y to sync from Music Assistant.", 13, false, colMuted)
	} else {
		end := minInt(n, ls.scroll+vis)
		for i := ls.scroll; i < end; i++ {
			y := topY + (i-ls.scroll)*rowH
			boxH := rowH - 4
			sel := i == ls.cursor
			bg := colCard
			if sel {
				bg = colCardSel
			}
			c.FillRoundRect(14, y, c.W-28, boxH, 8, bg)
			if sel {
				c.StrokeRoundRect(14, y, c.W-28, boxH, 8, colAccent)
			}
			var name, sub, localCover, imgURL string
			var setCover func(string)
			switch ls.mode {
			case libPlaylists:
				p := ls.playlists[i]
				name, sub = p.Name, fmt.Sprintf("%d tracks · %s", p.TrackCount, p.Owner)
				localCover, imgURL = p.LocalCover, p.ImageURL
				setCover = func(lp string) { _ = a.store.SetPlaylistLocalCover(p.URI, lp); ls.playlists[i].LocalCover = lp }
			case libAlbums:
				al := ls.albums[i]
				name, sub = al.Name, fmt.Sprintf("%s · %d", al.Artist, al.Year)
				localCover, imgURL = al.LocalCover, al.ImageURL
				setCover = func(lp string) { _ = a.store.SetAlbumLocalCover(al.URI, lp); ls.albums[i].LocalCover = lp }
			case libArtists:
				ar := ls.artists[i]
				name, sub = ar.Name, ar.Provider
				localCover, imgURL = ar.LocalCover, ar.ImageURL
				setCover = func(lp string) { _ = a.store.SetArtistLocalCover(ar.URI, lp); ls.artists[i].LocalCover = lp }
			case libRadios:
				r := ls.radios[i]
				name, sub = r.Name, "Live Radio · "+r.Provider
				localCover, imgURL = r.LocalCover, r.ImageURL
				setCover = func(lp string) { _ = a.store.SetRadioLocalCover(r.URI, lp); ls.radios[i].LocalCover = lp }
			case libPodcasts:
				pod := ls.podcasts[i]
				sub = pod.Publisher
				if pod.TotalEpisodes > 0 {
					if sub != "" {
						sub += fmt.Sprintf(" · %d episodes", pod.TotalEpisodes)
					} else {
						sub = fmt.Sprintf("%d episodes", pod.TotalEpisodes)
					}
				}
				name = pod.Name
				localCover, imgURL = pod.LocalCover, pod.ImageURL
				setCover = func(lp string) { _ = a.store.SetPodcastLocalCover(pod.URI, lp); ls.podcasts[i].LocalCover = lp }
			}
			iconSz := minInt(36, maxInt(28, boxH-10))
			if img := a.cachedImage(localCover); img != nil {
				c.BlitImageFit(img, 20, y+(boxH-iconSz)/2, iconSz, iconSz)
			} else {
				gfx.DrawMusicIcon(c, iconKey, 20, y+(boxH-iconSz)/2, iconSz)
				if localCover == "" && imgURL != "" {
					a.ensureCoverAsync(imgURL, setCover)
				}
			}
			midY := y + boxH/2
			c.DrawTextClipped(20+iconSz+10, midY-2, c.W-92, name, 13.5, true, colText)
			c.DrawTextClipped(20+iconSz+10, midY+13, c.W-92, sub, 10.5, false, colMuted)
		}
	}
	legend := "A: Open  L1/R1: Page  Y: Sync Library  B: Back"
	if ls.mode == libRadios {
		legend = "A: Play Live  L1/R1: Page  Y: Sync Library  B: Back"
	}
	a.drawFooter(legend)
}

func (a *App) handleTracks(act Action) {
	ts := a.tracks
	n := len(ts.tracks)
	switch act {
	case ActionBack:
		a.popScreen()
	case ActionUp:
		if ts.cursor > 0 {
			ts.cursor--
		}
	case ActionDown:
		if ts.cursor < n-1 {
			ts.cursor++
		}
	case ActionL1:
		ts.cursor = maxInt(0, ts.cursor-6)
	case ActionR1:
		ts.cursor = minInt(maxInt(0, n-1), ts.cursor+6)
	case ActionConfirm:
		if n == 0 {
			return
		}
		a.engine.PlayQueue(ts.tracks, ts.cursor)
		a.pushScreen(ScreenNowPlaying)
	case ActionX:
		if n == 0 {
			return
		}
		tr := ts.tracks[ts.cursor]
		fav, queued := a.offline.ToggleFavorite(context.Background(), tr)
		ts.tracks[ts.cursor].Favorite = fav
		if queued {
			a.showToast("Favorite queued (offline)", colWarn, 2*time.Second)
		} else if fav {
			a.showToast("Added to Favorites", colSuccess, 1500*time.Millisecond)
		} else {
			a.showToast("Removed from Favorites", colMuted, 1500*time.Millisecond)
		}
	case ActionY:
		if n == 0 {
			return
		}
		tr := ts.tracks[ts.cursor]
		if ts.source == trackSourceCached {
			_ = a.offline.DeleteCachedTrack(tr.URI)
			a.reloadTracksView()
			a.showToast("Removed from Offline", colMuted, 1500*time.Millisecond)
			return
		}
		if tr.Pinned || tr.PinStatus == "queued" || tr.PinStatus == "caching" {
			_ = a.offline.UnpinTrack(tr.URI)
			ts.tracks[ts.cursor].Pinned = false
			ts.tracks[ts.cursor].IsLocal = false
			ts.tracks[ts.cursor].PinStatus = ""
			a.showToast("Unpinned & removed offline", colMuted, 1800*time.Millisecond)
		} else if tr.Provider != "sd_local" {
			_ = a.offline.PinTrack(tr)
			ts.tracks[ts.cursor].Pinned = true
			ts.tracks[ts.cursor].PinStatus = "queued"
			a.showToast("Pinned for Offline!", colSuccess, 2*time.Second)
		}
	case ActionStart:
		if n == 0 || ts.source != trackSourceCollection {
			return
		}
		cnt := a.offline.PinTracks(ts.tracks)
		a.reloadTracksView()
		a.showToast(fmt.Sprintf("Pinned %d track(s) for offline", cnt), colSuccess, 2500*time.Millisecond)
	}
}

func (a *App) renderTracks(c *gfx.Canvas) {
	ts := a.tracks
	a.drawHeader(ts.title)
	bot := a.bottomInset()
	topY := 52
	availH := c.H - topY - bot - 4
	vis := maxInt(4, availH/48)
	rowH := availH / vis
	if ts.cursor < ts.scroll {
		ts.scroll = ts.cursor
	}
	if ts.cursor >= ts.scroll+vis {
		ts.scroll = ts.cursor - vis + 1
	}
	maxScroll := maxInt(0, len(ts.tracks)-vis)
	if ts.scroll > maxScroll {
		ts.scroll = maxScroll
	}
	if ts.scroll < 0 {
		ts.scroll = 0
	}

	if len(ts.tracks) == 0 {
		if ts.loading {
			c.DrawWrappedText(24, 140, c.W-48, 3, "Loading tracks from Music Assistant...", 13, false, colAccent)
		} else if ts.loadErr != "" {
			c.DrawWrappedText(24, 140, c.W-48, 3, ts.loadErr, 13, false, colDanger)
		} else {
			c.DrawWrappedText(24, 140, c.W-48, 3, "No tracks in this view yet.", 13, false, colMuted)
		}
	} else {
		end := minInt(len(ts.tracks), ts.scroll+vis)
		for i := ts.scroll; i < end; i++ {
			tr := ts.tracks[i]
			y := topY + (i-ts.scroll)*rowH
			boxH := rowH - 4
			sel := i == ts.cursor
			bg := colCard
			if sel {
				bg = colCardSel
			}
			c.FillRoundRect(14, y, c.W-28, boxH, 8, bg)
			if sel {
				c.StrokeRoundRect(14, y, c.W-28, boxH, 8, colAccent)
			}
			iconSz := minInt(36, maxInt(28, boxH-10))
			if img := a.cachedImage(tr.LocalCover); img != nil {
				c.BlitImageFit(img, 20, y+(boxH-iconSz)/2, iconSz, iconSz)
			} else {
				gfx.DrawMusicIcon(c, "nowplaying", 20, y+(boxH-iconSz)/2, iconSz)
				if tr.LocalCover == "" && tr.ImageURL != "" {
					idx := i
					uri := tr.URI
					a.ensureCoverAsync(tr.ImageURL, func(lp string) {
						_ = a.store.SetTrackLocalCover(uri, lp)
						if a.tracks == ts && idx < len(ts.tracks) && ts.tracks[idx].URI == uri {
							ts.tracks[idx].LocalCover = lp
						}
					})
				}
			}
			prefix := ""
			if tr.Favorite {
				prefix = "★ "
			}
			midY := y + boxH/2
			c.DrawTextClipped(20+iconSz+10, midY-2, c.W-188, prefix+tr.Name, 13, true, colText)
			sub := tr.Artist
			if tr.Album != "" {
				if sub != "" {
					sub += " — " + tr.Album
				} else {
					sub = tr.Album
				}
			}
			c.DrawTextClipped(20+iconSz+10, midY+13, c.W-188, sub, 10.5, false, colMuted)

			badge, bbg, bfg := "CLOUD", colPanel, colAccent
			switch {
			case tr.LocalSource == "sd_local":
				badge, bbg, bfg = "SD LOCAL", colCard, colWarn
			case tr.IsLocal && tr.Pinned:
				badge, bbg, bfg = "PINNED", colSuccess, colText
			case tr.IsLocal:
				badge, bbg, bfg = "OFFLINE", colSuccess, colText
			case tr.PinStatus == "caching":
				badge, bbg, bfg = "CACHING", colWarnDim, colWarn
			case tr.PinStatus == "queued":
				badge, bbg, bfg = "QUEUED", colWarnDim, colWarn
			}
			bw := a.fonts.MeasureWidth(badge, 9.5, true) + 14
			c.DrawPill(c.W-24-bw, y+(boxH-18)/2, badge, bbg, bfg, 9.5)
		}
	}
	legend := "A: Play  X: ★Fav  Y: ⬇Pin/Unpin  L1/R1: Page  B: Back"
	if ts.source == trackSourceCached {
		legend = "A: Play  X: ★Fav  Y: Remove Offline  L1/R1: Page  B: Back"
	} else if ts.source == trackSourceCollection {
		legend = "A: Play  X: ★Fav  Y: ⬇Pin/Unpin  Start: Pin All  B: Back"
	}
	a.drawFooter(legend)
}
