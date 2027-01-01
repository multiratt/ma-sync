package ui

import (
	"context"
	"image"
	"time"

	"github.com/skip2/go-qrcode"

	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui/gfx"
)

type searchState struct {
	query     string
	results   []store.Track
	cursor    int
	scroll    int
	showPhone bool
	phoneQR   image.Image
	phoneURL  string
}

func (a *App) openSearch() {
	a.search = &searchState{}
	a.pushScreen(ScreenSearch)
}

func (a *App) openPhoneThaiSearch() {
	if a.webSrv == nil {
		a.startPhoneServer()
	}
	if a.webSrv != nil {
		u := a.webSrv.CompanionURL()
		var qr image.Image
		if u != "" {
			if q, err := qrcode.New(u, qrcode.Medium); err == nil {
				qr = q.Image(200)
			}
		}
		a.search.phoneURL = u
		a.search.phoneQR = qr
	}
	a.search.showPhone = true
	a.markDirty()
}

func (a *App) runSearchQuery(q string) {
	a.search.query = q
	a.search.cursor = 0
	a.search.scroll = 0
	local, _ := a.store.ListTracks(q, false, false, "", 50, 0)
	a.search.results = local
	a.markDirty()
	if !a.offline.IsOnline() || q == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, err := a.maClient.Search(ctx, q, 30)
		if err != nil {
			return
		}
		seen := map[string]bool{}
		merged := append([]store.Track(nil), local...)
		for _, t := range merged {
			seen[t.URI] = true
		}
		for _, mt := range res.Tracks {
			tr := a.offline.TrackFromMA(mt)
			if !seen[tr.URI] {
				seen[tr.URI] = true
				merged = append(merged, tr)
			}
		}
		a.mu.Lock()
		a.search.results = merged
		a.dirty = true
		a.mu.Unlock()
	}()
}

func (a *App) handleSearch(act Action) {
	ss := a.search
	if ss.showPhone {
		if act == ActionBack || act == ActionConfirm || act == ActionY {
			ss.showPhone = false
		}
		return
	}
	switch act {
	case ActionBack:
		a.popScreen()
	case ActionX:
		a.openOSK("Search Tracks / Artists", ss.query, false, func(v string) {
			a.runSearchQuery(v)
		})
	case ActionY:
		a.openPhoneThaiSearch()
	case ActionUp:
		if ss.cursor > 0 {
			ss.cursor--
		}
	case ActionDown:
		if ss.cursor < len(ss.results)-1 {
			ss.cursor++
		}
	case ActionConfirm:
		if len(ss.results) == 0 {
			a.openOSK("Search Tracks / Artists", ss.query, false, func(v string) {
				a.runSearchQuery(v)
			})
			return
		}
		_ = a.store.UpsertTracks(ss.results)
		a.engine.PlayQueue(ss.results, ss.cursor)
		a.pushScreen(ScreenNowPlaying)
	}
}

func (a *App) renderSearch(c *gfx.Canvas) {
	a.drawHeader("Search Music")
	ss := a.search
	c.FillRoundRect(14, 52, c.W-28, 34, 8, colPanel)
	c.StrokeRect(14, 52, c.W-28, 34, 1, colBorder)
	qText := ss.query
	if qText == "" {
		qText = "Press X for Keyboard · Press Y for Phone Thai Search QR"
	}
	c.DrawTextClipped(26, 73, c.W-52, qText, 12, false, colAccent)

	bot := a.bottomInset()
	rowH := 44
	vis := maxInt(3, (c.H-96-bot)/rowH)
	if ss.cursor < ss.scroll {
		ss.scroll = ss.cursor
	}
	if ss.cursor >= ss.scroll+vis {
		ss.scroll = ss.cursor - vis + 1
	}
	end := minInt(len(ss.results), ss.scroll+vis)
	for i := ss.scroll; i < end; i++ {
		tr := ss.results[i]
		y := 96 + (i-ss.scroll)*rowH
		bg := colCard
		if i == ss.cursor {
			bg = colCardSel
		}
		c.FillRoundRect(14, y, c.W-28, rowH-4, 8, bg)
		if i == ss.cursor {
			c.StrokeRoundRect(14, y, c.W-28, rowH-4, 8, colAccent)
		}
		c.DrawTextClipped(26, y+18, c.W-120, tr.Name, 12.5, true, colText)
		c.DrawTextClipped(26, y+33, c.W-120, tr.Artist, 10, false, colMuted)
		if tr.IsLocal {
			c.DrawPill(c.W-84, y+11, "LOCAL", colSuccess, colText, 9.5)
		}
	}

	if ss.showPhone {
		c.FillRect(0, 0, c.W, c.H, colOverlay)
		mw, mh := minInt(420, c.W-40), 300
		mx, my := (c.W-mw)/2, (c.H-mh)/2
		c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
		c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)
		c.DrawText(mx+20, my+30, "Phone Thai Search Companion", 15, true, colAccent)
		if ss.phoneQR != nil {
			qi := 180
			qx := mx + (mw-qi)/2
			c.FillRoundRect(qx, my+44, qi, qi, 8, colText)
			c.BlitImageFit(ss.phoneQR, qx+4, my+48, qi-8, qi-8)
		}
		c.DrawTextClipped(mx+18, my+248, mw-36, ss.phoneURL, 10.5, false, colMuted)
		c.DrawText(mx+20, my+278, "Scan on phone to search Thai & Play  (B: Close)", 11.5, true, colText)
	}
	a.drawFooter("A: Play  X: Keyboard  Y: Phone Thai Search QR  B: Back")
}
