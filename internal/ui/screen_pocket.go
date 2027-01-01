package ui

import (
	"fmt"
	"time"

	"ma-rocknix/internal/ui/gfx"
)

func (a *App) enterPocketLock() {
	a.pocketLocked = true
	if err := a.backlight.Off(); err != nil {
		// Still stay logically locked even if sysfs backlight isn't writable.
	}
	a.markDirty()
}

func (a *App) exitPocketLock() {
	a.pocketLocked = false
	a.lastActivity = time.Now()
	_ = a.backlight.Restore()
	a.showToast("Unlocked", colSuccess, 1200*time.Millisecond)
	a.markDirty()
}

func (a *App) handlePocketAction(act Action) {
	switch act {
	case ActionGuide, ActionStart:
		a.exitPocketLock()
	case ActionVolUp:
		a.engine.AdjustVolume(5)
	case ActionVolDown:
		a.engine.AdjustVolume(-5)
	case ActionMute:
		snap := a.engine.Snapshot()
		a.engine.SetMuted(!snap.Muted)
	case ActionL1:
		if a.cfg.PocketSkipL1R1 {
			a.engine.Previous()
		}
	case ActionR1:
		if a.cfg.PocketSkipL1R1 {
			a.engine.Next()
		}
	}
}

func (a *App) renderPocketOverlay(c *gfx.Canvas) {
	c.Clear(colBg)
	snap := a.engine.Snapshot()
	title := "Pocket Mode (Locked)"
	tw := a.fonts.MeasureWidth(title, 18, true)
	c.DrawText((c.W-tw)/2, c.H/2-40, title, 18, true, colAccent)
	if snap.Track != nil {
		c.DrawTextClipped(40, c.H/2, c.W-80, snap.Track.Name, 14, true, colText)
		c.DrawTextClipped(40, c.H/2+24, c.W-80, fmt.Sprintf("%s · %s / %s · Vol %d%%", snap.Track.Artist, formatDuration(snap.PositionS), formatDuration(snap.DurationS), snap.Volume), 12, false, colMuted)
	}
	hint := "Press M / F / P / Start to Unlock"
	hw := a.fonts.MeasureWidth(hint, 12, true)
	c.DrawText((c.W-hw)/2, c.H/2+68, hint, 12, true, colWarn)
}
