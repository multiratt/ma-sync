package ui

import (
	"context"
	"fmt"
	"image/color"
	"sort"
	"strings"
	"time"

	"ma-rocknix/internal/audio"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/store"
	"ma-rocknix/internal/ui/gfx"
)

type speakerEntry struct {
	PlayerID     string // "" for This Device
	Label        string
	Provider     string
	Available    bool
	State        string // "playing" | "paused" | "idle"
	Volume       int
	Muted        bool
	IsThisDevice bool
	Session      *audio.ActiveSession
}

type transferPromptState struct {
	Target speakerEntry
	Cursor int // 0: Transfer Playback, 1: Switch Separately (Keep Playing)
}

type playersState struct {
	entries []speakerEntry
	cursor  int
	scroll  int
	prompt  *transferPromptState
}

func (a *App) openPlayers() {
	a.players = &playersState{}
	a.pushScreen(ScreenPlayers)
	go a.refreshPlayers()
}

func (a *App) buildSpeakerEntries(players []ma.PlayerState, queues []ma.PlayerQueue) []speakerEntry {
	qmap := make(map[string]ma.PlayerQueue, len(queues))
	for _, q := range queues {
		qmap[q.QueueID] = q
	}
	snap := a.engine.Snapshot()
	selfEntry := speakerEntry{
		PlayerID:     "",
		Label:        "This Device",
		Provider:     "sendspin + offline",
		Available:    true,
		State:        "idle",
		Volume:       snap.Volume,
		Muted:        snap.Muted,
		IsThisDevice: true,
	}
	if snap.ActivePlayer == "" {
		switch snap.State {
		case audio.StatePlaying, audio.StateBuffering, audio.StateLoading:
			selfEntry.State = "playing"
		case audio.StatePaused:
			selfEntry.State = "paused"
		}
	}

	var remotes []speakerEntry
	for _, p := range players {
		if a.engine.IsStaleSelfDuplicate(p) {
			continue
		}
		if a.engine.IsThisDevicePlayer(p) {
			if q, ok := qmap[p.PlayerID]; ok && selfEntry.State == "idle" {
				if strings.EqualFold(q.State, "playing") {
					selfEntry.State = "playing"
				} else if strings.EqualFold(q.State, "paused") {
					selfEntry.State = "paused"
				}
			}
			continue
		}
		st := strings.ToLower(strings.TrimSpace(p.PlaybackState))
		if st == "" {
			st = strings.ToLower(strings.TrimSpace(p.State))
		}
		var sess *audio.ActiveSession
		if q, ok := qmap[p.PlayerID]; ok {
			qs := strings.ToLower(strings.TrimSpace(q.State))
			if qs == "playing" || qs == "paused" {
				st = qs
			}
			if q.CurrentItem != nil && (qs == "playing" || qs == "paused") {
				durS := int(q.CurrentItem.Duration + 0.5)
				var tr store.Track
				if q.CurrentItem.MediaItem != nil {
					tr = a.offline.TrackFromMA(*q.CurrentItem.MediaItem)
					if durS == 0 {
						durS = tr.DurationS
					}
				} else {
					name, artist := ma.CleanTrackDisplay(q.CurrentItem.Name, "", nil)
					imgURL := ma.BestImageURL(a.cfg.ServerURL, q.CurrentItem.Image, ma.MediaMetadata{})
					tr = store.Track{
						URI:       q.CurrentItem.URI,
						Name:      name,
						Artist:    artist,
						DurationS: durS,
						ImageURL:  imgURL,
					}
				}
				if tr.Name != "" {
					sess = &audio.ActiveSession{
						QueueID:    q.QueueID,
						PlayerID:   p.PlayerID,
						PlayerName: p.Label(),
						State:      qs,
						Track:      tr,
						ElapsedS:   int(q.ElapsedTime),
						DurationS:  durS,
						Volume:     p.VolumeLevel,
						Muted:      p.VolumeMuted,
						Shuffle:    q.Shuffle,
						RepeatMode: q.RepeatMode,
					}
				}
			}
		}
		if st == "" {
			st = "idle"
		}
		remotes = append(remotes, speakerEntry{
			PlayerID:  p.PlayerID,
			Label:     p.Label(),
			Provider:  p.Provider,
			Available: p.Available,
			State:     st,
			Volume:    p.VolumeLevel,
			Muted:     p.VolumeMuted,
			Session:   sess,
		})
	}
	sort.SliceStable(remotes, func(i, j int) bool {
		rank := func(e speakerEntry) int {
			if e.State == "playing" {
				return 0
			}
			if e.State == "paused" && e.Available {
				return 1
			}
			if e.Available {
				return 2
			}
			return 3
		}
		ri, rj := rank(remotes[i]), rank(remotes[j])
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(remotes[i].Label) < strings.ToLower(remotes[j].Label)
	})
	return append([]speakerEntry{selfEntry}, remotes...)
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
	queues, _ := a.maClient.ListQueues(ctx)
	entries := a.buildSpeakerEntries(list, queues)
	a.mu.Lock()
	a.players.entries = entries
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) handlePlayers(act Action) {
	ps := a.players
	if ps.prompt != nil {
		switch act {
		case ActionBack:
			ps.prompt = nil
		case ActionUp, ActionDown:
			ps.prompt.Cursor = 1 - ps.prompt.Cursor
		case ActionConfirm:
			tgt := ps.prompt.Target
			transfer := ps.prompt.Cursor == 0
			ps.prompt = nil
			a.applySpeakerSelection(tgt, transfer)
		}
		return
	}

	entries := ps.entries
	if len(entries) == 0 {
		entries = a.buildSpeakerEntries(nil, nil)
	}
	total := len(entries)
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
		if ps.cursor < 0 || ps.cursor >= total {
			return
		}
		tgt := entries[ps.cursor]
		snap := a.engine.Snapshot()
		if tgt.PlayerID == snap.ActivePlayer {
			a.popScreen()
			return
		}
		playing := snap.Track != nil && (snap.State == audio.StatePlaying || snap.State == audio.StateBuffering || snap.State == audio.StateLoading)
		if playing {
			ps.prompt = &transferPromptState{Target: tgt, Cursor: 0}
			return
		}
		a.applySpeakerSelection(tgt, false)
	}
}

func (a *App) applySpeakerSelection(tgt speakerEntry, transfer bool) {
	if transfer {
		a.engine.SwitchPlayer(tgt.PlayerID, tgt.Label, true)
		a.showToast("Transferred to: "+tgt.Label, colAccent, 2*time.Second)
	} else {
		a.engine.SwitchPlayer(tgt.PlayerID, tgt.Label, false)
		if tgt.Session != nil {
			a.engine.AttachSession(*tgt.Session)
			a.showToast("Viewing: "+tgt.Label, colAccent, 2*time.Second)
		} else if tgt.IsThisDevice {
			a.showToast("Output: This Device (Sendspin)", colSuccess, 2*time.Second)
		} else {
			a.showToast("Output: "+tgt.Label, colAccent, 2*time.Second)
		}
	}
	a.popScreen()
}

func (a *App) renderPlayers(c *gfx.Canvas) {
	a.drawHeader("Speakers / Output Target")
	ps := a.players
	entries := ps.entries
	if len(entries) == 0 {
		entries = a.buildSpeakerEntries(nil, nil)
	}
	curID := a.engine.Snapshot().ActivePlayer
	bot := a.bottomInset()
	availH := c.H - 54 - bot
	vis := maxInt(4, availH/48)
	rowH := availH / vis
	if ps.cursor >= len(entries) {
		ps.cursor = maxInt(0, len(entries)-1)
	}
	if ps.cursor < ps.scroll {
		ps.scroll = ps.cursor
	}
	if ps.cursor >= ps.scroll+vis {
		ps.scroll = ps.cursor - vis + 1
	}

	end := minInt(len(entries), ps.scroll+vis)
	for i := ps.scroll; i < end; i++ {
		e := entries[i]
		y := 54 + (i-ps.scroll)*rowH
		sel := i == ps.cursor
		isActive := e.PlayerID == curID
		bg := colCard
		if sel {
			bg = colCardSel
		}
		c.FillRoundRect(14, y, c.W-28, rowH-4, 8, bg)
		if sel {
			c.StrokeRoundRect(14, y, c.W-28, rowH-4, 8, colAccent)
		} else if isActive {
			c.StrokeRoundRect(14, y, c.W-28, rowH-4, 8, colSuccess)
		}

		// Right-aligned dynamic badges (never overlap ACTIVE and status badges).
		px := c.W - 24
		drawBadge := func(lbl string, bgC, fgC color.RGBA) {
			bw := a.fonts.MeasureWidth(lbl, 9.5, true) + 14
			px -= bw
			c.DrawPill(px, y+(rowH-22)/2, lbl, bgC, fgC, 9.5)
			px -= 6
		}
		switch {
		case !e.Available:
			drawBadge("OFFLINE", colWarnDim, colWarn)
		case e.State == "playing":
			drawBadge("PLAYING", colSuccess, colText)
		case e.State == "paused":
			drawBadge("PAUSED", colCardSel, colAccent)
		default:
			drawBadge("ONLINE", colPanel, colSuccess)
		}
		if isActive {
			drawBadge("ACTIVE", colAccent, colBg)
		}

		maxTextW := maxInt(120, px-34)
		title := e.Label
		sub := fmt.Sprintf("%s · %s · Vol %d%%", e.Provider, strings.ToUpper(e.State), e.Volume)
		if e.IsThisDevice {
			title = "This Device (Handheld Sendspin + Offline)"
			sub = fmt.Sprintf("Cloud stream + Auto Cache-on-Play · Vol %d%%", e.Volume)
		}
		c.DrawTextClipped(28, y+rowH/2-4, maxTextW, title, 13, true, colText)
		c.DrawTextClipped(28, y+rowH/2+12, maxTextW, sub, 10.5, false, colMuted)
	}

	if ps.prompt != nil {
		c.FillRect(0, 0, c.W, c.H, colOverlay)
		mw := minInt(480, c.W-40)
		mh := 178
		mx := (c.W - mw) / 2
		my := (c.H - mh) / 2
		c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
		c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)
		c.DrawTextClipped(mx+20, my+30, mw-40, "Switch to "+ps.prompt.Target.Label, 15.5, true, colAccent)
		c.DrawTextClipped(mx+20, my+52, mw-40, "Music is currently playing. What would you like to do?", 11.5, false, colMuted)
		opts := []string{"Transfer Playback (Move current track)", "Switch Separately (Keep playing)"}
		for i, opt := range opts {
			oy := my + 74 + i*38
			bg := colCard
			fg := colText
			if i == ps.prompt.Cursor {
				bg = colCardSel
				fg = colAccent
			}
			c.FillRoundRect(mx+18, oy, mw-36, 30, 6, bg)
			if i == ps.prompt.Cursor {
				c.StrokeRoundRect(mx+18, oy, mw-36, 30, 6, colAccent)
			}
			c.DrawTextClipped(mx+30, oy+20, mw-60, opt, 12, i == ps.prompt.Cursor, fg)
		}
		c.DrawTextClipped(mx+20, my+mh-14, mw-40, "A: Confirm    B: Cancel", 10.5, false, colMuted)
	}

	a.drawFooter("A: Select Speaker  Y: Refresh  B: Back")
}
