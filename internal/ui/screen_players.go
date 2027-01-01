package ui

import (
	"context"
	"fmt"
	"time"

	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/ui/gfx"
)

type playersState struct {
	list   []ma.PlayerState
	cursor int
	scroll int
}

func (a *App) openPlayers() {
	a.players = &playersState{}
	a.pushScreen(ScreenPlayers)
	go a.refreshPlayers()
}

func (a *App) refreshPlayers() {
	if !a.offline.IsOnline() {
		a.showToast("Offline: using This Device", colWarn, 2*time.Second)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	list, err := a.maClient.ListPlayers(ctx)
	if err != nil {
		a.showToast("Players error: "+err.Error(), colDanger, 3*time.Second)
		return
	}
	a.mu.Lock()
	a.players.list = list
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) handlePlayers(act Action) {
	ps := a.players
	total := 1 + len(ps.list) // index 0 = This Device (Sendspin)
	switch act {
	case ActionBack:
		a.popScreen()
	case ActionUp:
		if ps.cursor > 0 {
			ps.cursor--
		}
	case ActionDown:
		if ps.cursor < total-1 {
			ps.cursor++
		}
	case ActionY:
		go a.refreshPlayers()
	case ActionConfirm:
		if ps.cursor == 0 {
			a.engine.SetActivePlayer("", "This Device")
			a.showToast("Output: This Device (Sendspin)", colSuccess, 2*time.Second)
		} else {
			p := ps.list[ps.cursor-1]
			a.engine.SetActivePlayer(p.PlayerID, p.Label())
			a.showToast("Output: "+p.Label(), colAccent, 2*time.Second)
		}
		a.popScreen()
	}
}

func (a *App) renderPlayers(c *gfx.Canvas) {
	a.drawHeader("Speakers / Output Target")
	ps := a.players
	curID := a.engine.Snapshot().ActivePlayer
	bot := a.bottomInset()
	rowH := 48
	vis := maxInt(4, (c.H-54-bot)/rowH)
	if ps.cursor < ps.scroll {
		ps.scroll = ps.cursor
	}
	if ps.cursor >= ps.scroll+vis {
		ps.scroll = ps.cursor - vis + 1
	}

	total := 1 + len(ps.list)
	end := minInt(total, ps.scroll+vis)
	for i := ps.scroll; i < end; i++ {
		y := 54 + (i-ps.scroll)*rowH
		sel := i == ps.cursor
		bg := colCard
		if sel {
			bg = colCardSel
		}
		c.FillRoundRect(14, y, c.W-28, rowH-4, 8, bg)
		if sel {
			c.StrokeRoundRect(14, y, c.W-28, rowH-4, 8, colAccent)
		}
		if i == 0 {
			c.DrawText(28, y+19, "This Device (Handheld Sendspin + Offline)", 13.5, true, colText)
			c.DrawText(28, y+35, "Cloud stream via Opus/FLAC + Auto Cache-on-Play", 10.5, false, colMuted)
			if curID == "" {
				c.DrawPill(c.W-94, y+12, "ACTIVE", colSuccess, colText, 10)
			}
			continue
		}
		p := ps.list[i-1]
		c.DrawTextClipped(28, y+19, c.W-150, p.Label(), 13.5, true, colText)
		c.DrawTextClipped(28, y+35, c.W-150, fmt.Sprintf("%s · %s · Vol %d%%", p.Provider, p.PlaybackState, p.VolumeLevel), 10.5, false, colMuted)
		if p.PlayerID == curID {
			c.DrawPill(c.W-94, y+12, "ACTIVE", colSuccess, colText, 10)
		} else if !p.Available {
			c.DrawPill(c.W-108, y+12, "OFFLINE", colWarnDim, colWarn, 10)
		}
	}
	a.drawFooter("A: Select Speaker  Y: Refresh  B: Back")
}
