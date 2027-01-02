package config

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ma-rocknix/internal/platform"
)

const (
	DefaultMusicDir       = "/storage/music"
	DefaultDeviceName     = "ROCKNIX Handheld"
	DefaultStreamQuality  = "opus_high" // "opus_low" | "opus_high" | "flac"
	DefaultCacheMaxMB     = 4096        // 0 = unlimited
	DefaultLogMaxSizeKB   = 512
	DefaultLogLevel       = "normal"
	DefaultHomeLayout       = "grid"
	DefaultNowPlayingStyle  = "classic"
	DefaultAutoScreenOffS   = 0 // 0 = off
)

// Config holds MA-Sync persistent settings stored in config.json.
type Config struct {
	ServerURL          string `json:"server_url"`
	Token              string `json:"token,omitempty"`
	Username           string `json:"username,omitempty"`
	UserDisplayName    string `json:"user_display_name,omitempty"`
	DeviceName         string `json:"device_name"`
	ClientID           string `json:"client_id"`            // Sendspin base64url(Curve25519 pubkey), 43 chars
	IdentityPrivKey    string `json:"identity_priv_key"`    // base64url(Curve25519 privkey)
	PairingPSK         string `json:"pairing_psk"`          // base64url(32 bytes)
	LongTermPSKs       map[string]string `json:"long_term_psks,omitempty"` // server_id -> base64url(32 bytes)
	InsecureSkipVerify bool   `json:"insecure_skip_verify"`

	MusicDir          string `json:"music_dir"`
	StreamQuality     string `json:"stream_quality"` // "opus_low" | "opus_high" | "flac"
	AutoCacheOnPlay   bool   `json:"auto_cache_on_play"`
	MaxCacheMB        int    `json:"max_cache_mb"` // 0 = unlimited
	AutoSyncOnStartup bool   `json:"auto_sync_on_startup"`
	AutoSyncReconnect bool   `json:"auto_sync_on_reconnect"`
	SyncMode          string `json:"sync_mode,omitempty"` // "fast" | "full"
	Volume            int    `json:"volume"` // 0..100
	Muted             bool   `json:"muted"`
	Shuffle           bool   `json:"shuffle"`
	RepeatMode        string `json:"repeat_mode"` // "off" | "all" | "one"
	ActivePlayerID    string `json:"active_player_id,omitempty"` // "" = This Device (Sendspin)
	ActivePlayerName  string `json:"active_player_name,omitempty"`

	HomeLayout        string `json:"home_layout"`         // "grid" | "list"
	NowPlayingStyle   string `json:"now_playing_style,omitempty"` // "classic" | "full_art"
	ButtonLayout      string            `json:"button_layout"`              // "auto" | "nintendo" | "xbox"
	ButtonBindings    map[string]string `json:"button_bindings,omitempty"`  // actionKey -> token ("gc:b", "joy:2", "key:102", ...)
	CustomMenuKeycode int               `json:"custom_menu_keycode"`        // 0 = Auto all special keys
	ShowHeaderClock   bool   `json:"show_header_clock"`
	ShowHeaderBattery bool   `json:"show_header_battery"`
	AutoScreenOffSec  int    `json:"auto_screen_off_sec"` // 0, 30, 60, 120
	PocketSkipL1R1    bool   `json:"pocket_skip_l1r1"`
	LogMaxSizeKB      int    `json:"log_max_size_kb"`
	LogLevel          string `json:"log_level"`
	UpdateRepo        string `json:"update_repo,omitempty"`
	SkippedVersion    string `json:"skipped_version,omitempty"`

	appDir string
}

func DefaultAppDir() string {
	if env := os.Getenv("MA_APP_DIR"); env != "" {
		return env
	}
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		if dir != "" && dir != "." {
			return dir
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return "/storage/roms/ports/MA-Sync"
}

func DetectDeviceName() string {
	if data, err := os.ReadFile("/sys/firmware/devicetree/base/model"); err == nil {
		model := strings.TrimSpace(strings.TrimRight(string(data), "\x00\r\n"))
		if model != "" {
			return model
		}
	}
	if host, err := os.Hostname(); err == nil {
		host = strings.TrimSpace(host)
		if host != "" && host != "localhost" {
			return host
		}
	}
	return DefaultDeviceName
}

func GenerateIdentity() (privB64, pubB64 string, err error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("generate x25519 key: %w", err)
	}
	privB64 = base64.RawURLEncoding.EncodeToString(priv.Bytes())
	pubB64 = base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	return privB64, pubB64, nil
}

func GeneratePSK() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func detectDefaultMusicDir(appDir string) string {
	prof := platform.DetectForApp(appDir)
	for _, dir := range prof.MusicDirs {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return dir
		}
	}
	if len(prof.MusicDirs) > 0 {
		return prof.MusicDirs[0]
	}
	return DefaultMusicDir
}

func Default(appDir string) *Config {
	if appDir == "" {
		appDir = DefaultAppDir()
	}
	priv, pub, _ := GenerateIdentity()
	psk, _ := GeneratePSK()
	cfg := &Config{
		DeviceName:        DetectDeviceName(),
		ClientID:          pub,
		IdentityPrivKey:   priv,
		PairingPSK:        psk,
		LongTermPSKs:      map[string]string{},
		MusicDir:          detectDefaultMusicDir(appDir),
		StreamQuality:     DefaultStreamQuality,
		AutoCacheOnPlay:   true,
		MaxCacheMB:        DefaultCacheMaxMB,
		AutoSyncOnStartup: true,
		AutoSyncReconnect: true,
		SyncMode:          "fast",
		Volume:            80,
		Muted:             false,
		Shuffle:           false,
		RepeatMode:        "off",
		HomeLayout:        "grid",
		NowPlayingStyle:   DefaultNowPlayingStyle,
		ButtonLayout:      "auto",
		ButtonBindings:    map[string]string{},
		CustomMenuKeycode: 0,
		ShowHeaderClock:   true,
		ShowHeaderBattery: true,
		AutoScreenOffSec:  DefaultAutoScreenOffS,
		PocketSkipL1R1:    true,
		LogMaxSizeKB:      DefaultLogMaxSizeKB,
		LogLevel:          DefaultLogLevel,
		appDir:            appDir,
	}
	cfg.applyEnvOverrides()
	return cfg
}

func Load(appDir string) (*Config, error) {
	if appDir == "" {
		appDir = DefaultAppDir()
	}
	cfg := Default(appDir)
	path := cfg.ConfigPath()

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.appDir = appDir
	cfg.normalize()
	cfg.applyEnvOverrides()
	return cfg, nil
}

func (c *Config) normalize() {
	c.ServerURL = strings.TrimRight(strings.TrimSpace(c.ServerURL), "/")
	if c.DeviceName == "" {
		c.DeviceName = DefaultDeviceName
	}
	if !isValidKeyB64(c.IdentityPrivKey) || !isValidKeyB64(c.ClientID) {
		if priv, pub, err := GenerateIdentity(); err == nil {
			c.IdentityPrivKey = priv
			c.ClientID = pub
		}
	}
	if !isValidKeyB64(c.PairingPSK) {
		if psk, err := GeneratePSK(); err == nil {
			c.PairingPSK = psk
		}
	}
	if c.LongTermPSKs == nil {
		c.LongTermPSKs = map[string]string{}
	}
	if c.MusicDir == "" {
		c.MusicDir = DefaultMusicDir
	}
	switch c.StreamQuality {
	case "opus_low", "opus_high", "flac":
	default:
		c.StreamQuality = DefaultStreamQuality
	}
	if c.SyncMode != "full" {
		c.SyncMode = "fast"
	}
	if c.MaxCacheMB < 0 {
		c.MaxCacheMB = 0
	}
	if c.Volume < 0 {
		c.Volume = 0
	}
	if c.Volume > 100 {
		c.Volume = 100
	}
	switch c.RepeatMode {
	case "off", "all", "one":
	default:
		c.RepeatMode = "off"
	}
	if c.HomeLayout != "list" {
		c.HomeLayout = "grid"
	}
	if c.NowPlayingStyle != "full_art" {
		c.NowPlayingStyle = DefaultNowPlayingStyle
	}
	switch c.ButtonLayout {
	case "nintendo", "xbox":
	default:
		c.ButtonLayout = "auto"
	}
	if c.ButtonBindings == nil {
		c.ButtonBindings = map[string]string{}
	} else {
		cleaned := make(map[string]string, len(c.ButtonBindings))
		for k, v := range c.ButtonBindings {
			nk := strings.ToLower(strings.TrimSpace(k))
			nv := strings.ToLower(strings.TrimSpace(v))
			if nk != "" && nv != "" {
				cleaned[nk] = nv
			}
		}
		c.ButtonBindings = cleaned
	}
	if c.CustomMenuKeycode < 0 {
		c.CustomMenuKeycode = 0
	}
	if c.AutoScreenOffSec < 0 {
		c.AutoScreenOffSec = 0
	}
	if c.LogMaxSizeKB < 64 {
		c.LogMaxSizeKB = DefaultLogMaxSizeKB
	}
	if c.LogLevel != "verbose" {
		c.LogLevel = DefaultLogLevel
	}
}

func (c *Config) applyEnvOverrides() {
	if v := os.Getenv("MA_MUSIC_DIR"); v != "" {
		c.MusicDir = v
	}
	if v := os.Getenv("MA_SERVER_URL"); v != "" {
		c.ServerURL = strings.TrimRight(strings.TrimSpace(v), "/")
	}
	if v := os.Getenv("MA_TOKEN"); v != "" {
		c.Token = strings.TrimSpace(v)
	}
}

func isValidKeyB64(s string) bool {
	if len(s) != 43 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(b) == 32
}

func (c *Config) IdentityKeyBytes() (priv, pub []byte, err error) {
	priv, err = base64.RawURLEncoding.DecodeString(c.IdentityPrivKey)
	if err != nil || len(priv) != 32 {
		return nil, nil, fmt.Errorf("invalid identity private key")
	}
	pub, err = base64.RawURLEncoding.DecodeString(c.ClientID)
	if err != nil || len(pub) != 32 {
		return nil, nil, fmt.Errorf("invalid identity public key")
	}
	return priv, pub, nil
}

func (c *Config) PairingPSKBytes() ([]byte, error) {
	b, err := base64.RawURLEncoding.DecodeString(c.PairingPSK)
	if err != nil || len(b) != 32 {
		return nil, fmt.Errorf("invalid pairing PSK")
	}
	return b, nil
}

func (c *Config) AppDir() string {
	if c.appDir == "" {
		return DefaultAppDir()
	}
	return c.appDir
}

func (c *Config) ConfigPath() string {
	return filepath.Join(c.AppDir(), "config.json")
}

func (c *Config) DBPath() string {
	return filepath.Join(c.AppDir(), "ma-sync.db")
}

func (c *Config) CacheDir() string {
	return filepath.Join(c.AppDir(), "cache")
}

func (c *Config) CoversCacheDir() string {
	return filepath.Join(c.CacheDir(), "covers")
}

func (c *Config) TracksCacheDir() string {
	return filepath.Join(c.CacheDir(), "tracks")
}

func (c *Config) LogsDir() string {
	return filepath.Join(c.AppDir(), "logs")
}

func (c *Config) ClearAuth() {
	c.Token = ""
	c.Username = ""
	c.UserDisplayName = ""
}

func (c *Config) IsConfigured() bool {
	return strings.TrimSpace(c.ServerURL) != "" && strings.TrimSpace(c.Token) != ""
}

func (c *Config) Save() error {
	c.normalize()
	dir := c.AppDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')

	target := c.ConfigPath()
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if f, err := os.Open(tmp); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}

// NewUUID generates a random UUIDv4 string.
func NewUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:])
}
