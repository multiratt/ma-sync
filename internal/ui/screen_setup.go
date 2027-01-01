package ui

import (
	"context"
	"image"
	"log"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"

	"ma-rocknix/internal/config"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/ui/gfx"
	"ma-rocknix/internal/websetup"
)

type setupState struct {
	manualMode  bool
	serverURL   string
	skipTLS     bool
	token       string
	cursor      int
	statusMsg   string
	phoneURL    string
	phoneQR     image.Image
	phoneStatus string
	backOnceAt  time.Time
}

func newSetupState(cfg *config.Config) *setupState {
	u := cfg.ServerURL
	if u == "" {
		u = "https://"
	}
	return &setupState{
		serverURL:   u,
		skipTLS:     cfg.InsecureSkipVerify,
		token:       cfg.Token,
		statusMsg:   "Enter MA Server URL & Access Token",
		phoneStatus: "Scan QR code with your phone to set up",
	}
}

func (a *App) openSetup() {
	a.setup = newSetupState(a.cfg)
	a.startPhoneServer()
	a.pushScreen(ScreenSetup)
}

func (a *App) startPhoneServer() {
	a.stopPhoneServer()
	srv, err := websetup.Start(
		a.cfg,
		func(msg string) {
			a.mu.Lock()
			a.setup.phoneStatus = msg
			a.dirty = true
			a.mu.Unlock()
		},
		func(res websetup.SavedResult) {
			a.applySavedSetup(res)
		},
		a.companionHooks(),
	)
	if err != nil {
		log.Printf("websetup start error: %v", err)
		a.mu.Lock()
		a.setup.phoneStatus = "Failed: " + err.Error()
		a.dirty = true
		a.mu.Unlock()
		return
	}
	url := srv.URL()
	var qr image.Image
	if url != "" {
		if q, qerr := qrcode.New(url, qrcode.Medium); qerr == nil {
			qr = q.Image(220)
		}
	}
	a.mu.Lock()
	a.webSrv = srv
	a.setup.phoneURL = url
	a.setup.phoneQR = qr
	if url == "" {
		a.setup.phoneStatus = "No Wi-Fi IP — connect Wi-Fi & press Y"
	} else {
		a.setup.phoneStatus = "Waiting for phone on same Wi-Fi..."
	}
	a.dirty = true
	a.mu.Unlock()
}

func (a *App) stopPhoneServer() {
	a.mu.Lock()
	srv := a.webSrv
	a.webSrv = nil
	a.mu.Unlock()
	if srv != nil {
		srv.Stop()
	}
}

func (a *App) applySavedSetup(res websetup.SavedResult) {
	a.cfg.ServerURL = strings.TrimRight(res.ServerURL, "/")
	a.cfg.InsecureSkipVerify = res.InsecureSkipVerify
	if res.DeviceName != "" {
		a.cfg.DeviceName = res.DeviceName
	}
	a.cfg.Token = res.Token
	a.cfg.Username = res.Username
	a.cfg.UserDisplayName = res.UserDisplayName
	if res.StreamQuality != "" {
		a.cfg.StreamQuality = res.StreamQuality
	}
	a.cfg.AutoCacheOnPlay = res.AutoCacheOnPlay
	a.cfg.MaxCacheMB = res.MaxCacheMB
	_ = a.cfg.Save()

	a.maClient.SetBaseURL(a.cfg.ServerURL)
	a.maClient.SetToken(a.cfg.Token)
	a.maClient.SetSkipTLS(a.cfg.InsecureSkipVerify)
	a.startWSClient()

	ctx := context.Background()
	_, _ = a.offline.CheckOnline(ctx)
	_ = a.offline.SyncCatalog(ctx, nil)

	a.mu.Lock()
	a.stack = nil
	a.screen = ScreenHome
	a.dirty = true
	a.mu.Unlock()
	a.showToast("Connected to Music Assistant!", colSuccess, 3*time.Second)
}

func (a *App) handleSetup(act Action) {
	s := a.setup
	if !s.manualMode {
		switch act {
		case ActionX:
			s.manualMode = true
			s.cursor = 0
		case ActionY:
			a.startPhoneServer()
			a.showToast("QR refreshed", colAccent, 1500*time.Millisecond)
		case ActionBack:
			if a.cfg.IsConfigured() {
				a.popScreen()
			} else if time.Since(s.backOnceAt) < 2*time.Second {
				a.running = false
			} else {
				s.backOnceAt = time.Now()
				a.showToast("Press B again to quit", colWarn, 2*time.Second)
			}
		}
		return
	}
	switch act {
	case ActionBack:
		s.manualMode = false
		if a.webSrv == nil {
			a.startPhoneServer()
		}
	case ActionUp:
		s.cursor = (s.cursor + 3) % 4
	case ActionDown:
		s.cursor = (s.cursor + 1) % 4
	case ActionConfirm:
		switch s.cursor {
		case 0:
			a.openOSK("MA Server URL", s.serverURL, false, func(v string) {
				s.serverURL = strings.TrimRight(strings.TrimSpace(v), "/")
			})
		case 1:
			s.skipTLS = !s.skipTLS
		case 2:
			a.openOSK("Access Token", s.token, true, func(v string) {
				s.token = strings.TrimSpace(v)
			})
		case 3:
			a.connectManualToken()
		}
	}
}

func (a *App) connectManualToken() {
	s := a.setup
	if s.serverURL == "" || s.token == "" {
		s.statusMsg = "Enter both URL and Token"
		return
	}
	a.runTask("Connecting", "Verifying token with Music Assistant...", func(_ func(string)) {
		cli := ma.NewClient(s.serverURL, s.token, s.skipTLS)
		me, err := cli.GetMe(context.Background())
		if err != nil {
			a.mu.Lock()
			s.statusMsg = "Failed: " + err.Error()
			a.dirty = true
			a.mu.Unlock()
			return
		}
		a.applySavedSetup(websetup.SavedResult{
			ServerURL:          s.serverURL,
			InsecureSkipVerify: s.skipTLS,
			DeviceName:         a.cfg.DeviceName,
			Token:              s.token,
			Username:           me.Username,
			UserDisplayName:    me.DisplayName,
			StreamQuality:      a.cfg.StreamQuality,
			AutoCacheOnPlay:    a.cfg.AutoCacheOnPlay,
			MaxCacheMB:         a.cfg.MaxCacheMB,
		})
	})
}

func (a *App) renderSetup(c *gfx.Canvas) {
	s := a.setup
	if !s.manualMode {
		a.drawHeader("MA-Sync — Phone QR Setup")
		pad := 18
		cardY := 62
		cardH := c.H - 62 - 50
		qrW := minInt(240, (c.W-pad*3)*46/100)
		rx := pad + qrW + pad
		rw := c.W - rx - pad

		c.FillRoundRect(pad, cardY, qrW, cardH, 12, colPanel)
		c.StrokeRoundRect(pad, cardY, qrW, cardH, 12, colAccent)
		qi := minInt(qrW-24, cardH-74)
		qx := pad + (qrW-qi)/2
		if s.phoneQR != nil {
			c.FillRoundRect(qx, cardY+14, qi, qi, 8, colText)
			c.BlitImageFit(s.phoneQR, qx+4, cardY+18, qi-8, qi-8)
			t := "Scan with Phone"
			tw := a.fonts.MeasureWidth(t, 12.5, true)
			c.DrawText(pad+(qrW-tw)/2, cardY+qi+38, t, 12.5, true, colAccent)
		} else {
			c.DrawTextClipped(pad+18, cardY+cardH/2, qrW-36, "NO WI-FI IP", 14, true, colWarn)
		}

		c.FillRoundRect(rx, cardY, rw, cardH, 12, colPanel)
		c.StrokeRoundRect(rx, cardY, rw, cardH, 12, colBorder)
		c.DrawTextClipped(rx+16, cardY+32, rw-32, "Music Assistant Setup", 17, true, colText)
		c.DrawTextClipped(rx+16, cardY+60, rw-32, "1. Connect phone to same Wi-Fi", 12, false, colMuted)
		c.DrawTextClipped(rx+16, cardY+82, rw-32, "2. Scan QR or open URL:", 12, false, colMuted)
		c.FillRoundRect(rx+14, cardY+96, rw-28, 46, 8, colBg)
		c.DrawWrappedText(rx+22, cardY+116, rw-44, 2, s.phoneURL, 10.5, true, colAccent)
		c.DrawTextClipped(rx+16, cardY+166, rw-32, "3. Enter MA URL + Login / Token", 12, false, colMuted)
		c.DrawTextClipped(rx+16, cardY+188, rw-32, "4. Also supports Thai Search!", 12, false, colAccent)

		c.FillRoundRect(rx+14, cardY+cardH-60, rw-28, 46, 8, colCard)
		c.DrawText(rx+24, cardY+cardH-40, "Status:", 10.5, true, colMuted)
		c.DrawTextClipped(rx+24, cardY+cardH-22, rw-48, s.phoneStatus, 11.5, true, colSuccess)

		a.drawFooter("X: Manual Token Setup  Y: Refresh QR  B: Back/Quit")
		return
	}

	a.drawHeader("MA-Sync Manual Setup")
	tlsTxt := "OFF"
	if s.skipTLS {
		tlsTxt = "ON (Self-Signed)"
	}
	tokDisp := "(press A to type)"
	if s.token != "" {
		tokDisp = strings.Repeat("*", minInt(24, len(s.token)))
	}
	rows := []struct{ l, v string }{
		{"Server URL", s.serverURL},
		{"Skip TLS Verify", tlsTxt},
		{"Long-Lived Token", tokDisp},
		{"Action", "Connect Now"},
	}
	for i, r := range rows {
		y := 70 + i*58
		bg := colCard
		if i == s.cursor {
			bg = colCardSel
		}
		c.FillRoundRect(20, y, c.W-40, 48, 8, bg)
		if i == s.cursor {
			c.StrokeRoundRect(20, y, c.W-40, 48, 8, colAccent)
		}
		c.DrawText(34, y+18, r.l, 11, true, colMuted)
		c.DrawTextClipped(34, y+38, c.W-80, r.v, 13.5, false, colText)
	}
	c.DrawTextClipped(20, c.H-50, c.W-40, s.statusMsg, 12, false, colAccent)
	a.drawFooter("A: Edit/Connect  B: Back to Phone QR")
}
