package sendspin

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/version"
)

type AudioFormat struct {
	Codec       string `json:"codec"`       // "opus" | "flac" | "pcm"
	SampleRate  int    `json:"sample_rate"`
	Channels    int    `json:"channels"`
	BitDepth    int    `json:"bit_depth"`
	CodecHeader string `json:"codec_header,omitempty"` // base64 FLAC STREAMINFO (42 bytes)
}

type AudioChunk struct {
	TimestampUS int64
	SendAheadUS uint32
	Data        []byte
	Format      AudioFormat
}

type Metadata struct {
	Title         string
	Artist        string
	Album         string
	ArtworkURL    string
	TimestampUS   int64 // server clock us when progress was measured (may be scheduled in future)
	TrackPosMS    int64 // playback position in ms at TimestampUS
	TrackDurMS    int64 // total track duration in ms
	PlaybackSpeed int   // multiplier * 1000 (1000 = normal speed, 0 = paused)
	HasProgress   bool
	TrackDurS     int
	TrackPosS     int
	Playback      string // "playing" | "stopped"
}

type Callbacks struct {
	OnConnected    func(encrypted bool, serverName string)
	OnDisconnected func(err error)
	OnStreamStart  func(fmt AudioFormat)
	OnStreamClear  func(fromTimestampUS int64, hasFrom bool)
	OnStreamEnd    func()
	OnAudioChunk   func(chunk AudioChunk)
	OnMetadata     func(meta Metadata)
	OnGroupUpdate  func(playbackState, groupName string)
	OnSetVolume    func(vol int)
	OnSetMute      func(muted bool)
	OnSaveLTPSK    func(serverID, pskB64 string)
}

type Config struct {
	ServerURL    string
	Token        string
	SkipTLS      bool
	ClientID     string
	IdentityPriv []byte
	IdentityPub  []byte
	PairingPSK   []byte
	LongTermPSKs map[string]string
	Name         string
	ProductName  string
	Quality      string // "opus_low" | "opus_high" | "flac"
	Volume       int
	Muted        bool
	Callbacks    Callbacks
}

// Client implements a Sendspin v1 player client connecting via Music Assistant's /sendspin proxy.
// Automatically negotiates encrypted Noise KKpsk2 (latest MA) and falls back to legacy unencrypted (MA 2.7.x).
type Client struct {
	cfg Config

	mu            sync.Mutex
	conn          *websocket.Conn
	noise         *NoiseSession
	encrypted     bool
	connected     bool
	closed        bool
	activeRoles   []string
	activeFmt     AudioFormat
	streamActive  bool
	volume        int
	muted         bool
	serverName    string
	serverID      string
	peerPub       []byte
	reHandshake      *ResponderHandshake
	timeFilter       *TimeFilter
	timeReplyCh      chan timeReply
	timeBurstBusy    atomic.Bool
	clockSyncStarted bool
	startMono        time.Time
	writeMu          sync.Mutex
	ready            bool
	readyCh          chan struct{}
	stopCh           chan struct{}

	// Scheduled metadata state (Sendspin roles/metadata/v1)
	metaMu            sync.Mutex
	awaitingFirstMeta bool
	pendingMeta       *Metadata
	pendingMetaTimer  *time.Timer
}

type timeReply struct {
	t1, t2, t3, t4 int64
}

func NewClient(cfg Config) *Client {
	if cfg.Name == "" {
		cfg.Name = "MA-Sync"
	}
	if cfg.Volume < 0 {
		cfg.Volume = 0
	}
	if cfg.Volume > 100 {
		cfg.Volume = 100
	}
	return &Client{
		cfg:         cfg,
		volume:      cfg.Volume,
		muted:       cfg.Muted,
		timeFilter:  NewTimeFilter(),
		timeReplyCh: make(chan timeReply, 16),
		startMono:   time.Now(),
		readyCh:     make(chan struct{}),
		stopCh:      make(chan struct{}),
	}
}

func (c *Client) markReady() {
	c.mu.Lock()
	if !c.ready {
		c.ready = true
		close(c.readyCh)
	}
	c.mu.Unlock()
}

// WaitReady waits until server/activate + initial client/state have completed (or disconnect/ctx cancel).
func (c *Client) WaitReady(ctx context.Context) error {
	c.mu.Lock()
	if c.ready {
		c.mu.Unlock()
		return nil
	}
	if !c.connected || c.closed {
		c.mu.Unlock()
		return fmt.Errorf("sendspin not connected")
	}
	rch := c.readyCh
	c.mu.Unlock()
	select {
	case <-rch:
		return nil
	case <-c.stopCh:
		return fmt.Errorf("sendspin closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) monoUS() int64 {
	return time.Since(c.startMono).Microseconds()
}

// MonoNowUS returns the client's monotonic clock in microseconds.
func (c *Client) MonoNowUS() int64 {
	return c.monoUS()
}

// ServerNowUS maps the current local monotonic time to server clock microseconds.
func (c *Client) ServerNowUS() (int64, bool) {
	if c.timeFilter.Count() == 0 {
		return 0, false
	}
	return c.timeFilter.ComputeServerTime(c.monoUS()), true
}

// ClientTimeUS maps a server timestamp (microseconds) to local monotonic clock (microseconds).
func (c *Client) ClientTimeUS(serverTS int64) int64 {
	return c.timeFilter.ComputeClientTime(serverTS)
}

func bufferCapacityForQuality(q string) int {
	switch q {
	case "flac":
		return 524288 // 512 KB (~4.5s FLAC)
	case "opus_low":
		return 65536 // 64 KB (~8s @ 64kbps ≈ 400 Opus frames)
	default: // opus_high
		return 131072 // 128 KB (~8s @ 128kbps ≈ 400 Opus frames)
	}
}

func (c *Client) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected && c.conn != nil
}

func (c *Client) IsEncrypted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.encrypted
}

func (c *Client) ActiveFormat() AudioFormat {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.activeFmt
}

func (c *Client) IsStreamActive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.streamActive && c.connected
}

func (c *Client) SetVolume(vol int) {
	if vol < 0 {
		vol = 0
	}
	if vol > 100 {
		vol = 100
	}
	c.mu.Lock()
	c.volume = vol
	c.mu.Unlock()
	_ = c.sendClientState(true)
}

func (c *Client) SetMuted(muted bool) {
	c.mu.Lock()
	c.muted = muted
	c.mu.Unlock()
	_ = c.sendClientState(true)
}

func (c *Client) SetQuality(quality string) {
	c.mu.Lock()
	c.cfg.Quality = quality
	c.mu.Unlock()
}

func (c *Client) sendspinURL() (string, error) {
	u, err := url.Parse(strings.TrimSpace(c.cfg.ServerURL))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	default:
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/sendspin"
	return u.String(), nil
}

func supportedFormatsForQuality(q string) []AudioFormat {
	opus48 := AudioFormat{Codec: "opus", Channels: 2, SampleRate: 48000, BitDepth: 16}
	flac48 := AudioFormat{Codec: "flac", Channels: 2, SampleRate: 48000, BitDepth: 16}
	flac44 := AudioFormat{Codec: "flac", Channels: 2, SampleRate: 44100, BitDepth: 16}
	pcm48 := AudioFormat{Codec: "pcm", Channels: 2, SampleRate: 48000, BitDepth: 16}
	pcm44 := AudioFormat{Codec: "pcm", Channels: 2, SampleRate: 44100, BitDepth: 16}
	switch q {
	case "flac":
		return []AudioFormat{flac48, flac44, opus48, pcm48, pcm44}
	case "opus_low":
		return []AudioFormat{opus48, pcm48, pcm44, flac44}
	default: // opus_high
		return []AudioFormat{opus48, flac48, flac44, pcm48, pcm44}
	}
}

func (c *Client) dialAndProxyAuth(ctx context.Context) (*websocket.Conn, error) {
	target, err := c.sendspinURL()
	if err != nil {
		return nil, err
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: 12 * time.Second,
		TLSClientConfig:  &tls.Config{InsecureSkipVerify: c.cfg.SkipTLS},
	}
	hdr := http.Header{}
	hdr.Set("User-Agent", "MA-Sync/"+version.AppVersion)
	logging.Debug("SENDSPIN", "dialing %s (clientID=%s)", target, c.cfg.ClientID)
	conn, _, err := dialer.DialContext(ctx, target, hdr)
	if err != nil {
		logging.Error("SENDSPIN", "dial %s failed: %v", target, err)
		return nil, fmt.Errorf("sendspin dial %s: %w", target, err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	authReq := map[string]any{
		"type":      "auth",
		"token":     c.cfg.Token,
		"client_id": c.cfg.ClientID,
	}
	if err := conn.WriteJSON(authReq); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("sendspin proxy auth write: %w", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("sendspin proxy auth read: %w", err)
	}
	var authResp struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &authResp); err != nil || authResp.Type != "auth_ok" {
		_ = conn.Close()
		return nil, fmt.Errorf("sendspin proxy auth rejected: %s", string(raw))
	}
	return conn, nil
}

// Connect establishes the Sendspin connection (Noise v1 primary, legacy unencrypted fallback).
func (c *Client) Connect(ctx context.Context) error {
	if len(c.cfg.IdentityPriv) == 32 && len(c.cfg.IdentityPub) == 32 && len(c.cfg.ClientID) == 43 {
		err := c.connectEncrypted(ctx)
		if err == nil {
			return nil
		}
		logging.Warn("SENDSPIN", "encrypted v1 handshake failed (%v), trying legacy fallback...", err)
	}
	return c.connectLegacy(ctx)
}

func (c *Client) connectEncrypted(ctx context.Context) error {
	conn, err := c.dialAndProxyAuth(ctx)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = conn.Close()
		}
	}()

	// 1. Send client/init (keep exact raw bytes for Noise prologue).
	initObj := map[string]any{
		"type": "client/init",
		"payload": map[string]any{
			"client_id": c.cfg.ClientID,
			"version":   1,
			"suite":     NoiseSuiteChaCha,
		},
	}
	rawClientInit, err := json.Marshal(initObj)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, rawClientInit); err != nil {
		return fmt.Errorf("write client/init: %w", err)
	}

	// 2. Read server/init (keep exact raw bytes for Noise prologue).
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	msgType, rawServerInit, err := conn.ReadMessage()
	if err != nil {
		return fmt.Errorf("read server/init: %w", err)
	}
	if msgType != websocket.TextMessage {
		return fmt.Errorf("expected text server/init, got type %d", msgType)
	}
	var srvEnv struct {
		Type    string `json:"type"`
		Payload struct {
			ServerID string `json:"server_id"`
			Version  int    `json:"version"`
			Reason   string `json:"reason"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(rawServerInit, &srvEnv); err != nil {
		return fmt.Errorf("parse server/init: %w", err)
	}
	if srvEnv.Type == "server/error" {
		return fmt.Errorf("server/error: %s", srvEnv.Payload.Reason)
	}
	if srvEnv.Type != "server/init" || srvEnv.Payload.Version != 1 {
		return fmt.Errorf("unexpected server/init: type=%q version=%d", srvEnv.Type, srvEnv.Payload.Version)
	}
	peerPub, err := base64.RawURLEncoding.DecodeString(srvEnv.Payload.ServerID)
	if err != nil || len(peerPub) != 32 {
		return fmt.Errorf("invalid server_id")
	}

	// 3. Read noise/handshake message 1.
	_, rawMsg1, err := conn.ReadMessage()
	if err != nil {
		return fmt.Errorf("read noise msg1: %w", err)
	}
	var hs1Env struct {
		Type    string `json:"type"`
		Payload struct {
			Data string `json:"data"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(rawMsg1, &hs1Env); err != nil || hs1Env.Type != "noise/handshake" {
		return fmt.Errorf("expected noise/handshake msg1")
	}
	msg1Bytes, err := base64.RawURLEncoding.DecodeString(hs1Env.Payload.Data)
	if err != nil {
		return fmt.Errorf("decode noise msg1: %w", err)
	}

	prologue := make([]byte, 0, len(rawClientInit)+len(rawServerInit))
	prologue = append(prologue, rawClientInit...)
	prologue = append(prologue, rawServerInit...)

	rh, err := NewResponderHandshake(c.cfg.IdentityPriv, c.cfg.IdentityPub, peerPub, prologue, srvEnv.Payload.ServerID, c.cfg.PairingPSK, c.cfg.LongTermPSKs)
	if err != nil {
		return err
	}
	if _, err := rh.ProcessMessage1(msg1Bytes); err != nil {
		return err
	}
	msg2Bytes, sendCS, recvCS, hsHash, err := rh.BuildMessage2()
	if err != nil {
		return err
	}

	hs2Env := map[string]any{
		"type": "noise/handshake",
		"payload": map[string]any{
			"data": base64.RawURLEncoding.EncodeToString(msg2Bytes),
		},
	}
	if err := conn.WriteJSON(hs2Env); err != nil {
		return fmt.Errorf("write noise msg2: %w", err)
	}

	_ = conn.SetReadDeadline(time.Time{})
	_ = conn.SetWriteDeadline(time.Time{})

	ns := NewNoiseSession(sendCS, recvCS, hsHash)
	c.mu.Lock()
	c.conn = conn
	c.noise = ns
	c.encrypted = true
	c.connected = true
	c.serverID = srvEnv.Payload.ServerID
	c.peerPub = peerPub
	c.ready = false
	c.clockSyncStarted = false
	c.readyCh = make(chan struct{})
	c.mu.Unlock()
	cleanup = false
	logging.Info("SENDSPIN", "encrypted Noise handshake OK (server_id=%s)", srvEnv.Payload.ServerID)

	go c.readLoop(conn)
	return nil
}

func (c *Client) connectLegacy(ctx context.Context) error {
	conn, err := c.dialAndProxyAuth(ctx)
	if err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Time{})
	_ = conn.SetWriteDeadline(time.Time{})

	c.mu.Lock()
	c.conn = conn
	c.noise = nil
	c.encrypted = false
	c.connected = true
	c.ready = false
	c.clockSyncStarted = false
	c.readyCh = make(chan struct{})
	c.activeRoles = []string{"player@v1", "metadata@v1"}
	c.mu.Unlock()

	if err := c.sendClientHello(); err != nil {
		_ = conn.Close()
		c.mu.Lock()
		c.conn = nil
		c.connected = false
		c.mu.Unlock()
		return err
	}
	if c.cfg.Callbacks.OnConnected != nil {
		c.cfg.Callbacks.OnConnected(false, c.serverName)
	}
	c.mu.Lock()
	startClock := !c.clockSyncStarted
	c.clockSyncStarted = true
	c.mu.Unlock()
	if startClock {
		go c.startClockSyncLoop(conn)
	}
	go c.readLoop(conn)
	return nil
}

func (c *Client) sendJSON(msgType string, payload any) error {
	env := map[string]any{
		"type":    msgType,
		"payload": payload,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}

	c.mu.Lock()
	conn := c.conn
	ns := c.noise
	enc := c.encrypted
	c.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("sendspin not connected")
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if enc && ns != nil {
		frames, err := ns.EncryptFrames(BinaryTypeJSON, raw)
		if err != nil {
			return err
		}
		for _, f := range frames {
			if err := conn.WriteMessage(websocket.BinaryMessage, f); err != nil {
				return err
			}
		}
		return nil
	}
	return conn.WriteMessage(websocket.TextMessage, raw)
}

func (c *Client) sendClientHello() error {
	c.mu.Lock()
	quality := c.cfg.Quality
	enc := c.encrypted
	c.mu.Unlock()

	prodName := strings.TrimSpace(c.cfg.ProductName)
	if prodName == "" {
		prodName = "MA-Sync"
	}
	fmts := supportedFormatsForQuality(quality)
	bufCap := bufferCapacityForQuality(quality)
	payload := map[string]any{
		"name": c.cfg.Name,
		"device_info": map[string]any{
			"product_name":     prodName,
			"manufacturer":     "MA-Sync",
			"software_version": version.AppVersion,
		},
		"supported_roles": []string{"player@v1", "controller@v1", "metadata@v1"},
		"player@v1_support": map[string]any{
			"supported_formats": fmts,
			"buffer_capacity":   bufCap,
		},
	}
	if enc {
		payload["supported_pair_methods"] = map[string]any{
			"pairing_psk": map[string]any{},
		}
		payload["unpaired_access"] = map[string]any{
			"enabled": true,
		}
	} else {
		payload["client_id"] = c.cfg.ClientID
		payload["version"] = 1
		payload["player_support"] = map[string]any{
			"supported_formats":  fmts,
			"buffer_capacity":    bufCap,
			"supported_commands": []string{"volume", "mute"},
		}
	}
	return c.sendJSON("client/hello", payload)
}

func (c *Client) sendClientState(available bool) error {
	c.mu.Lock()
	vol := c.volume
	muted := c.muted
	enc := c.encrypted
	active := c.streamActive
	c.mu.Unlock()

	leadMS := 250
	if active {
		// Per Sendspin roles/player/v1: lower lead time on a warm pipeline so seeks restart faster.
		leadMS = 120
	}
	playerObj := map[string]any{
		"volume":                vol,
		"muted":                 muted,
		"output_delay_ms":       0,
		"required_lead_time_ms": leadMS,
		"min_buffer_ms":         150,
		"supported_commands":    []string{"volume", "mute"},
	}
	if enc {
		return c.sendJSON("client/state", map[string]any{
			"available": available,
			"player":    playerObj,
		})
	}
	return c.sendJSON("client/state", map[string]any{
		"state": "synchronized",
		"player": map[string]any{
			"volume": vol,
			"muted":  muted,
		},
	})
}

// SendControllerCommand sends a Sendspin controller command (play/pause/next/previous/volume/seek).
func (c *Client) SendControllerCommand(cmd string, args map[string]any) error {
	ctrl := map[string]any{"command": cmd}
	for k, v := range args {
		ctrl[k] = v
	}
	return c.sendJSON("client/command", map[string]any{"controller": ctrl})
}

func (c *Client) startClockSyncLoop(conn *websocket.Conn) {
	// Initial burst immediately so client/state can go out.
	c.runTimeBurst(conn, true)

	ticker := time.NewTicker(6 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			c.mu.Lock()
			same := c.conn == conn && c.connected
			c.mu.Unlock()
			if !same {
				return
			}
			c.runTimeBurst(conn, false)
		}
	}
}

func (c *Client) runTimeBurst(conn *websocket.Conn, sendInitialState bool) {
	if !c.timeBurstBusy.CompareAndSwap(false, true) {
		return
	}
	defer c.timeBurstBusy.Store(false)

	var best timeReply
	bestErr := int64(1 << 60)
	valid := true
	const burstLen = 8
	for i := 0; i < burstLen; i++ {
		t1 := c.monoUS()
		if err := c.sendJSON("client/time", map[string]any{"client_transmitted": t1}); err != nil {
			valid = false
			break
		}
		select {
		case rep := <-c.timeReplyCh:
			maxErr := ((rep.t4 - rep.t1) - (rep.t3 - rep.t2)) / 2
			if maxErr > 0 && maxErr < bestErr {
				bestErr = maxErr
				best = rep
			}
		case <-time.After(1500 * time.Millisecond):
			valid = false
		case <-c.stopCh:
			return
		}
		if !valid {
			break
		}
	}
	if valid && bestErr < (1<<60) {
		c.timeFilter.Update(best.t1, best.t2, best.t3, best.t4)
	} else if c.timeFilter.Count() == 0 {
		// Fallback seed so initial client/state is not blocked on high-jitter links.
		now := c.monoUS()
		c.timeFilter.Update(now-1000, now, now+100, now+1000)
	}
	if sendInitialState {
		if err := c.sendClientState(true); err != nil {
			logging.Warn("SENDSPIN", "initial client/state failed: %v", err)
		} else {
			logging.Info("SENDSPIN", "initial client/state sent (vol=%d muted=%v)", c.volume, c.muted)
		}
		c.markReady()
	}
}

func (c *Client) readLoop(conn *websocket.Conn) {
	var loopErr error
	defer func() {
		_ = conn.Close()
		c.mu.Lock()
		wasCurrent := c.conn == conn
		if wasCurrent {
			c.conn = nil
			c.connected = false
			c.streamActive = false
			c.ready = false
			c.clockSyncStarted = false
		}
		c.mu.Unlock()
		if wasCurrent {
			if loopErr != nil {
				logging.Warn("SENDSPIN", "disconnected: %v", loopErr)
			}
			if c.cfg.Callbacks.OnDisconnected != nil {
				c.cfg.Callbacks.OnDisconnected(loopErr)
			}
		}
	}()

	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			loopErr = err
			return
		}
		recvUS := c.monoUS()

		c.mu.Lock()
		enc := c.encrypted
		ns := c.noise
		c.mu.Unlock()

		if enc && ns != nil {
			if mt != websocket.BinaryMessage {
				loopErr = fmt.Errorf("received cleartext frame in encrypted mode")
				return
			}
			bType, payload, complete, derr := ns.DecryptFrame(data)
			if derr != nil {
				loopErr = derr
				return
			}
			if !complete {
				continue
			}
			switch bType {
			case BinaryTypeJSON:
				c.handleJSON(conn, payload, recvUS)
			case BinaryTypeAudio:
				c.handleAudioChunk(payload, true)
			}
			continue
		}

		// Legacy unencrypted mode
		if mt == websocket.TextMessage {
			c.handleJSON(conn, data, recvUS)
		} else if mt == websocket.BinaryMessage && len(data) > 0 {
			if data[0] == BinaryTypeAudio {
				c.handleAudioChunk(data[1:], false)
			}
		}
	}
}

func (c *Client) handleJSON(conn *websocket.Conn, raw []byte, recvUS int64) {
	var env struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}
	switch env.Type {
	case "server/hello":
		var p struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(env.Payload, &p)
		c.mu.Lock()
		c.serverName = p.Name
		c.mu.Unlock()
		logging.Info("SENDSPIN", "server/hello from %q (encrypted=%v)", p.Name, c.IsEncrypted())
		if err := c.sendClientHello(); err != nil {
			logging.Error("SENDSPIN", "send client/hello failed: %v", err)
		}
		if c.cfg.Callbacks.OnConnected != nil {
			c.cfg.Callbacks.OnConnected(c.IsEncrypted(), p.Name)
		}

	case "server/activate":
		var p struct {
			Activities  []string `json:"activities"`
			ActiveRoles []string `json:"active_roles"`
		}
		_ = json.Unmarshal(env.Payload, &p)
		c.mu.Lock()
		if p.ActiveRoles != nil {
			c.activeRoles = p.ActiveRoles
		}
		startClock := !c.clockSyncStarted
		if startClock {
			c.clockSyncStarted = true
		}
		c.mu.Unlock()
		c.metaMu.Lock()
		c.awaitingFirstMeta = true
		c.metaMu.Unlock()
		logging.Info("SENDSPIN", "server/activate roles=%v (startClock=%v)", p.ActiveRoles, startClock)
		if startClock {
			go c.startClockSyncLoop(conn)
		} else {
			c.markReady()
		}

	case "noise/handshake":
		// In-band re-handshake (Spec §7.8)
		c.handleInBandRehandshake(env.Payload)

	case "server/time":
		var p struct {
			ClientTransmitted int64 `json:"client_transmitted"`
			ServerReceived    int64 `json:"server_received"`
			ServerTransmitted int64 `json:"server_transmitted"`
		}
		if err := json.Unmarshal(env.Payload, &p); err == nil {
			select {
			case c.timeReplyCh <- timeReply{t1: p.ClientTransmitted, t2: p.ServerReceived, t3: p.ServerTransmitted, t4: recvUS}:
			default:
			}
		}

	case "stream/start":
		var p struct {
			Player *AudioFormat `json:"player"`
		}
		if err := json.Unmarshal(env.Payload, &p); err == nil && p.Player != nil {
			c.mu.Lock()
			wasActive := c.streamActive
			c.activeFmt = *p.Player
			c.streamActive = true
			enc := c.encrypted
			c.mu.Unlock()
			if enc && !wasActive {
				go func() { _ = c.sendClientState(true) }()
			}
			logging.Info("SENDSPIN", "stream/start codec=%s rate=%d ch=%d bits=%d", p.Player.Codec, p.Player.SampleRate, p.Player.Channels, p.Player.BitDepth)
			if c.cfg.Callbacks.OnStreamStart != nil {
				c.cfg.Callbacks.OnStreamStart(*p.Player)
			}
		}

	case "stream/clear":
		var p struct {
			FromTimestamp *int64   `json:"from_timestamp"`
			Roles         []string `json:"roles"`
		}
		_ = json.Unmarshal(env.Payload, &p)
		applies := len(p.Roles) == 0
		for _, r := range p.Roles {
			if r == "player" {
				applies = true
			}
		}
		if applies {
			if p.FromTimestamp == nil {
				c.cancelPendingMeta()
			}
			if c.cfg.Callbacks.OnStreamClear != nil {
				if p.FromTimestamp != nil {
					c.cfg.Callbacks.OnStreamClear(*p.FromTimestamp, true)
				} else {
					c.cfg.Callbacks.OnStreamClear(0, false)
				}
			}
		}

	case "stream/end":
		var p struct {
			Roles []string `json:"roles"`
		}
		_ = json.Unmarshal(env.Payload, &p)
		applies := len(p.Roles) == 0
		for _, r := range p.Roles {
			if r == "player" {
				applies = true
			}
		}
		if applies {
			c.cancelPendingMeta()
			c.mu.Lock()
			wasActive := c.streamActive
			c.streamActive = false
			enc := c.encrypted
			c.mu.Unlock()
			if enc && wasActive {
				go func() { _ = c.sendClientState(true) }()
			}
			if c.cfg.Callbacks.OnStreamEnd != nil {
				c.cfg.Callbacks.OnStreamEnd()
			}
		}

	case "server/state":
		var p struct {
			Metadata *struct {
				Timestamp  int64  `json:"timestamp"`
				Title      string `json:"title"`
				Artist     string `json:"artist"`
				Album      string `json:"album"`
				ArtworkURL string `json:"artwork_url"`
				Progress   *struct {
					TrackProgress int64 `json:"track_progress"`
					TrackDuration int64 `json:"track_duration"`
					PlaybackSpeed *int  `json:"playback_speed"`
				} `json:"progress"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(env.Payload, &p); err == nil && p.Metadata != nil && c.cfg.Callbacks.OnMetadata != nil {
			m := Metadata{
				Title:       p.Metadata.Title,
				Artist:      p.Metadata.Artist,
				Album:       p.Metadata.Album,
				ArtworkURL:  p.Metadata.ArtworkURL,
				TimestampUS: p.Metadata.Timestamp,
			}
			if p.Metadata.Progress != nil {
				m.HasProgress = true
				m.TrackPosMS = p.Metadata.Progress.TrackProgress
				m.TrackDurMS = p.Metadata.Progress.TrackDuration
				m.TrackPosS = int(p.Metadata.Progress.TrackProgress / 1000)
				m.TrackDurS = int(p.Metadata.Progress.TrackDuration / 1000)
				if p.Metadata.Progress.PlaybackSpeed != nil {
					m.PlaybackSpeed = *p.Metadata.Progress.PlaybackSpeed
				} else {
					m.PlaybackSpeed = 1000
				}
			}
			c.scheduleMetadata(m)
		}

	case "group/update":
		var p struct {
			PlaybackState string `json:"playback_state"`
			GroupName     string `json:"group_name"`
		}
		if err := json.Unmarshal(env.Payload, &p); err == nil && c.cfg.Callbacks.OnGroupUpdate != nil {
			c.cfg.Callbacks.OnGroupUpdate(p.PlaybackState, p.GroupName)
		}

	case "server/command":
		var p struct {
			Player *struct {
				Command string `json:"command"`
				Volume  *int   `json:"volume"`
				Mute    *bool  `json:"mute"`
			} `json:"player"`
		}
		if err := json.Unmarshal(env.Payload, &p); err == nil && p.Player != nil {
			switch p.Player.Command {
			case "volume":
				if p.Player.Volume != nil {
					c.mu.Lock()
					c.volume = *p.Player.Volume
					c.mu.Unlock()
					if c.cfg.Callbacks.OnSetVolume != nil {
						c.cfg.Callbacks.OnSetVolume(*p.Player.Volume)
					}
					_ = c.sendClientState(true)
				}
			case "mute":
				if p.Player.Mute != nil {
					c.mu.Lock()
					c.muted = *p.Player.Mute
					c.mu.Unlock()
					if c.cfg.Callbacks.OnSetMute != nil {
						c.cfg.Callbacks.OnSetMute(*p.Player.Mute)
					}
					_ = c.sendClientState(true)
				}
			}
		}
	}
}

func (c *Client) handleInBandRehandshake(rawPayload json.RawMessage) {
	var p struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(rawPayload, &p); err != nil || p.Data == "" {
		return
	}
	msg1, err := base64.RawURLEncoding.DecodeString(p.Data)
	if err != nil {
		return
	}
	c.mu.Lock()
	ns := c.noise
	peerPub := c.peerPub
	serverID := c.serverID
	c.mu.Unlock()
	if ns == nil || len(peerPub) != 32 {
		return
	}
	rh, err := NewResponderHandshake(c.cfg.IdentityPriv, c.cfg.IdentityPub, peerPub, ns.HandshakeHash(), serverID, c.cfg.PairingPSK, c.cfg.LongTermPSKs)
	if err != nil {
		return
	}
	if _, err := rh.ProcessMessage1(msg1); err != nil {
		logging.Warn("SENDSPIN", "re-handshake msg1 failed: %v", err)
		return
	}
	msg2, sendCS, recvCS, hsHash, err := rh.BuildMessage2()
	if err != nil {
		return
	}
	if err := c.sendJSON("noise/handshake", map[string]any{
		"data": base64.RawURLEncoding.EncodeToString(msg2),
	}); err != nil {
		return
	}
	ns.UpdateKeys(sendCS, recvCS, hsHash)
}

func (c *Client) handleAudioChunk(body []byte, encryptedV1 bool) {
	if c.cfg.Callbacks.OnAudioChunk == nil {
		return
	}
	var chunk AudioChunk
	if encryptedV1 {
		if len(body) < 12 {
			return
		}
		chunk.TimestampUS = int64(binary.BigEndian.Uint64(body[0:8]))
		chunk.SendAheadUS = binary.BigEndian.Uint32(body[8:12])
		chunk.Data = body[12:]
	} else {
		if len(body) < 8 {
			return
		}
		chunk.TimestampUS = int64(binary.BigEndian.Uint64(body[0:8]))
		chunk.Data = body[8:]
	}
	c.mu.Lock()
	chunk.Format = c.activeFmt
	c.mu.Unlock()
	cp := make([]byte, len(chunk.Data))
	copy(cp, chunk.Data)
	chunk.Data = cp
	c.cfg.Callbacks.OnAudioChunk(chunk)
}

func (c *Client) cancelPendingMeta() {
	c.metaMu.Lock()
	if c.pendingMetaTimer != nil {
		c.pendingMetaTimer.Stop()
		c.pendingMetaTimer = nil
	}
	c.pendingMeta = nil
	c.metaMu.Unlock()
}

// scheduleMetadata implements Sendspin roles/metadata/v1 scheduled metadata updates:
// future-timestamped metadata is held until its translated local clock time arrives.
func (c *Client) scheduleMetadata(m Metadata) {
	c.metaMu.Lock()
	isFirst := c.awaitingFirstMeta
	c.awaitingFirstMeta = false
	if !isFirst && m.TimestampUS > 0 && c.timeFilter.Count() > 0 {
		delayUS := c.timeFilter.ComputeClientTime(m.TimestampUS) - c.monoUS()
		if delayUS > 50_000 && delayUS < 25_000_000 {
			if c.pendingMetaTimer != nil {
				c.pendingMetaTimer.Stop()
			}
			cp := m
			c.pendingMeta = &cp
			c.pendingMetaTimer = time.AfterFunc(time.Duration(delayUS)*time.Microsecond, func() {
				c.metaMu.Lock()
				pm := c.pendingMeta
				c.pendingMeta = nil
				c.pendingMetaTimer = nil
				c.metaMu.Unlock()
				if pm != nil && c.cfg.Callbacks.OnMetadata != nil {
					c.cfg.Callbacks.OnMetadata(*pm)
				}
			})
			c.metaMu.Unlock()
			return
		}
	}
	if c.pendingMetaTimer != nil {
		c.pendingMetaTimer.Stop()
		c.pendingMetaTimer = nil
	}
	c.pendingMeta = nil
	c.metaMu.Unlock()
	if c.cfg.Callbacks.OnMetadata != nil {
		c.cfg.Callbacks.OnMetadata(m)
	}
}

func (c *Client) Close() {
	c.cancelPendingMeta()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	close(c.stopCh)
	conn := c.conn
	c.conn = nil
	c.connected = false
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}
