package websetup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ma-rocknix/internal/config"
	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/store"
)

const DefaultPort = 8766

type SavedResult struct {
	ServerURL          string
	InsecureSkipVerify bool
	DeviceName         string
	Token              string
	Username           string
	UserDisplayName    string
	StreamQuality      string
	AutoCacheOnPlay    bool
	MaxCacheMB         int
}

type CompanionHooks struct {
	Search      func(ctx context.Context, query string) ([]store.Track, error)
	PlayTrack   func(tr store.Track)
	AppendTrack func(tr store.Track)
	PinTrack    func(tr store.Track)
	NowPlaying  func() map[string]any
	Control     func(action string)
	SDMusicDir  string
	OnSDChanged func() (int, error)
}

type Server struct {
	cfg      *config.Config
	listener net.Listener
	httpSrv  *http.Server
	localIP  string
	port     int
	token    string
	onStatus func(string)
	onSaved  func(SavedResult)
	comp     CompanionHooks

	mu      sync.Mutex
	stopped bool
}

func DetectLocalIP() string {
	if conn, err := net.DialTimeout("udp4", "1.1.1.1:80", 200*time.Millisecond); err == nil {
		if la, ok := conn.LocalAddr().(*net.UDPAddr); ok && la.IP != nil && !la.IP.IsLoopback() {
			ip := la.IP.To4()
			_ = conn.Close()
			if ip != nil {
				return ip.String()
			}
		}
		_ = conn.Close()
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLinkLocalUnicast() {
				continue
			}
			if strings.HasPrefix(iface.Name, "wlan") || strings.HasPrefix(iface.Name, "eth") || strings.HasPrefix(iface.Name, "en") {
				return v4.String()
			}
			if fallback == "" {
				fallback = v4.String()
			}
		}
	}
	return fallback
}

func randomToken() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func Start(cfg *config.Config, onStatus func(string), onSaved func(SavedResult), comp CompanionHooks) (*Server, error) {
	return startWithAddr(cfg, fmt.Sprintf("0.0.0.0:%d", DefaultPort), onStatus, onSaved, comp)
}

func startWithAddr(cfg *config.Config, addr string, onStatus func(string), onSaved func(SavedResult), comp CompanionHooks) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil && addr != "0.0.0.0:0" {
		ln, err = net.Listen("tcp", "0.0.0.0:0")
	}
	if err != nil {
		return nil, fmt.Errorf("listen websetup: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	s := &Server{
		cfg:      cfg,
		listener: ln,
		localIP:  DetectLocalIP(),
		port:     port,
		token:    randomToken(),
		onStatus: onStatus,
		onSaved:  onSaved,
		comp:     comp,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.requireToken(s.handleIndex))
	mux.HandleFunc("POST /api/test", s.requireToken(s.handleTest))
	mux.HandleFunc("POST /api/save", s.requireToken(s.handleSave))
	mux.HandleFunc("POST /api/search", s.requireToken(s.handleSearch))
	mux.HandleFunc("POST /api/play", s.requireToken(s.handlePlay))
	mux.HandleFunc("POST /api/pin", s.requireToken(s.handlePin))
	mux.HandleFunc("GET /api/nowplaying", s.requireToken(s.handleNowPlaying))
	mux.HandleFunc("POST /api/control", s.requireToken(s.handleControl))
	mux.HandleFunc("GET /api/logs", s.requireToken(s.handleLogsAPI))
	mux.HandleFunc("GET /logs", s.requireToken(s.handleLogsPage))
	mux.HandleFunc("GET /sd", s.requireToken(s.handleSDPage))
	mux.HandleFunc("GET /api/sd/list", s.requireToken(s.handleSDList))
	mux.HandleFunc("POST /api/sd/mkdir", s.requireToken(s.handleSDMkdir))
	mux.HandleFunc("POST /api/sd/upload", s.requireToken(s.handleSDUpload))
	mux.HandleFunc("POST /api/sd/rename", s.requireToken(s.handleSDRename))
	mux.HandleFunc("POST /api/sd/delete", s.requireToken(s.handleSDDelete))
	mux.HandleFunc("POST /api/sd/rescan", s.requireToken(s.handleSDRescan))

	s.httpSrv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.httpSrv.Serve(ln) }()
	return s, nil
}

func (s *Server) LocalIP() string { return s.localIP }
func (s *Server) Port() int       { return s.port }
func (s *Server) Token() string   { return s.token }

func (s *Server) URL() string {
	if s.localIP == "" {
		return ""
	}
	return fmt.Sprintf("http://%s:%d/?t=%s", s.localIP, s.port, s.token)
}

func (s *Server) CompanionURL() string {
	if s.localIP == "" {
		return ""
	}
	return fmt.Sprintf("http://%s:%d/?t=%s#companion", s.localIP, s.port, s.token)
}

func (s *Server) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.httpSrv.Shutdown(ctx)
}

func (s *Server) emitStatus(msg string) {
	if s.onStatus != nil {
		s.onStatus(msg)
	}
}

func (s *Server) requireToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := r.URL.Query().Get("t")
		if tok == "" {
			tok = r.Header.Get("X-Setup-Token")
		}
		if tok != s.token {
			http.Error(w, "Invalid setup token. Rescan QR code on your handheld.", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	s.emitStatus("Phone connected!")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := strings.ReplaceAll(htmlTemplate, "__TOKEN__", s.token)
	page = strings.ReplaceAll(page, "__SERVER_URL__", htmlEsc(s.cfg.ServerURL))
	page = strings.ReplaceAll(page, "__DEVICE_NAME__", htmlEsc(s.cfg.DeviceName))
	page = strings.ReplaceAll(page, "__USERNAME__", htmlEsc(s.cfg.Username))
	page = strings.ReplaceAll(page, "__SKIP_TLS__", checked(s.cfg.InsecureSkipVerify))
	page = strings.ReplaceAll(page, "__AUTO_CACHE__", checked(s.cfg.AutoCacheOnPlay))
	page = strings.ReplaceAll(page, "__MAX_CACHE__", fmt.Sprintf("%d", s.cfg.MaxCacheMB))
	page = strings.ReplaceAll(page, "__Q_OPUS_LOW__", selected(s.cfg.StreamQuality == "opus_low"))
	page = strings.ReplaceAll(page, "__Q_OPUS_HIGH__", selected(s.cfg.StreamQuality == "opus_high"))
	page = strings.ReplaceAll(page, "__Q_FLAC__", selected(s.cfg.StreamQuality == "flac"))
	_, _ = w.Write([]byte(page))
}

func (s *Server) handleTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServerURL          string `json:"server_url"`
		InsecureSkipVerify bool   `json:"insecure_skip_verify"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid JSON"})
		return
	}
	u := strings.TrimRight(strings.TrimSpace(req.ServerURL), "/")
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "URL must start with http:// or https://"})
		return
	}
	cli := ma.NewClient(u, "", req.InsecureSkipVerify)
	info, err := cli.GetInfo(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": info.ServerVersion, "name": info.ServerName})
}

func (s *Server) handleSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServerURL          string `json:"server_url"`
		InsecureSkipVerify bool   `json:"insecure_skip_verify"`
		DeviceName         string `json:"device_name"`
		AuthMethod         string `json:"auth_method"` // "password" | "token"
		Username           string `json:"username"`
		Password           string `json:"password"`
		Token              string `json:"token"`
		StreamQuality      string `json:"stream_quality"`
		AutoCacheOnPlay    bool   `json:"auto_cache_on_play"`
		MaxCacheMB         int    `json:"max_cache_mb"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid JSON"})
		return
	}
	u := strings.TrimRight(strings.TrimSpace(req.ServerURL), "/")
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "Server URL must start with http:// or https://"})
		return
	}
	dev := strings.TrimSpace(req.DeviceName)
	if dev == "" {
		dev = config.DefaultDeviceName
	}

	s.emitStatus("Verifying Music Assistant login...")
	cli := ma.NewClient(u, "", req.InsecureSkipVerify)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	res := SavedResult{
		ServerURL:          u,
		InsecureSkipVerify: req.InsecureSkipVerify,
		DeviceName:         dev,
		StreamQuality:      req.StreamQuality,
		AutoCacheOnPlay:    req.AutoCacheOnPlay,
		MaxCacheMB:         req.MaxCacheMB,
	}

	if req.AuthMethod == "token" {
		tok := strings.TrimSpace(req.Token)
		if tok == "" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "Token is required"})
			return
		}
		cli.SetToken(tok)
		me, err := cli.GetMe(ctx)
		if err != nil {
			s.emitStatus("Token check failed: " + err.Error())
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "Token rejected: " + err.Error()})
			return
		}
		res.Token = tok
		res.Username = me.Username
		res.UserDisplayName = me.DisplayName
	} else {
		if strings.TrimSpace(req.Username) == "" || req.Password == "" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "Enter both username and password"})
			return
		}
		tok, user, err := cli.Login(ctx, strings.TrimSpace(req.Username), req.Password, dev)
		if err != nil {
			s.emitStatus("Login failed: " + err.Error())
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		res.Token = tok
		res.Username = strings.TrimSpace(req.Username)
		if user != nil {
			res.UserDisplayName = user.DisplayName
		}
	}

	s.emitStatus("Connected! Syncing library...")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": res.Username})
	if s.onSaved != nil {
		go s.onSaved(res)
	}
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid JSON"})
		return
	}
	if s.comp.Search == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tracks": []store.Track{}})
		return
	}
	tracks, err := s.comp.Search(r.Context(), strings.TrimSpace(req.Query))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tracks": tracks})
}

func (s *Server) handlePlay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Track store.Track `json:"track"`
		Queue bool        `json:"queue"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false})
		return
	}
	if req.Queue && s.comp.AppendTrack != nil {
		s.comp.AppendTrack(req.Track)
	} else if s.comp.PlayTrack != nil {
		s.comp.PlayTrack(req.Track)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Track store.Track `json:"track"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false})
		return
	}
	if s.comp.PinTrack != nil {
		s.comp.PinTrack(req.Track)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleNowPlaying(w http.ResponseWriter, r *http.Request) {
	if s.comp.NowPlaying == nil {
		writeJSON(w, http.StatusOK, map[string]any{"state": "stopped"})
		return
	}
	writeJSON(w, http.StatusOK, s.comp.NowPlaying())
}

func (s *Server) handleControl(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false})
		return
	}
	if s.comp.Control != nil {
		s.comp.Control(req.Action)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogsAPI(w http.ResponseWriter, r *http.Request) {
	filter := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("filter")))
	logPath := filepath.Join(s.cfg.LogsDir(), "app.log")
	raw, total, err := logging.ReadTailLines(logPath, 400)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "lines": []string{}})
		return
	}
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		if filter == "" || filter == "ALL" {
			out = append(out, line)
			continue
		}
		u := strings.ToUpper(line)
		switch filter {
		case "ERR":
			if strings.Contains(u, "[ERROR]") || strings.Contains(u, "[WARN]") || strings.Contains(u, "FAIL") {
				out = append(out, line)
			}
		case "NET":
			if strings.Contains(u, "[API]") || strings.Contains(u, "[WS]") || strings.Contains(u, "[NET]") {
				out = append(out, line)
			}
		case "PLAY":
			if strings.Contains(u, "[PLAY]") || strings.Contains(u, "[SENDSPIN]") || strings.Contains(u, "[AUDIO]") || strings.Contains(u, "[PIN]") {
				out = append(out, line)
			}
		case "SYNC":
			if strings.Contains(u, "[SYNC]") || strings.Contains(u, "[COVER]") || strings.Contains(u, "[UI]") {
				out = append(out, line)
			}
		default:
			if strings.Contains(u, filter) {
				out = append(out, line)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "total_bytes": total, "lines": out})
}

func (s *Server) handleLogsPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := strings.ReplaceAll(logsHTMLTemplate, "__TOKEN__", s.token)
	_, _ = w.Write([]byte(page))
}

func htmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(s)
}
func checked(b bool) string {
	if b {
		return "checked"
	}
	return ""
}
func selected(b bool) string {
	if b {
		return "selected"
	}
	return ""
}

const htmlTemplate = `<!doctype html>
<html lang="th">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1">
<title>MA-Sync Setup &amp; Companion</title>
<style>
  :root { --bg:#0d1117; --card:#161b24; --in:#0b0f16; --bd:#2f3a4f; --ac:#58c4dd; --ok:#2ea066; --err:#da4f49; --tx:#ebf0f6; --mu:#8e9bae; }
  * { box-sizing:border-box; }
  body { margin:0; padding:14px; background:var(--bg); color:var(--tx); font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif; }
  .wrap { max-width:480px; margin:0 auto; }
  h1 { font-size:20px; margin:2px 0 4px; color:var(--ac); }
  p.sub { margin:0 0 12px; font-size:13px; color:var(--mu); }
  .nav { display:grid; grid-template-columns:1fr 1fr; gap:8px; margin-bottom:12px; }
  .nav button { padding:10px; border-radius:9px; border:1px solid var(--bd); background:var(--card); color:var(--mu); font-weight:700; cursor:pointer; }
  .nav button.active { background:var(--ac); color:#0b0f16; border-color:var(--ac); }
  .card { background:var(--card); border:1px solid var(--bd); border-radius:12px; padding:14px; margin-bottom:12px; }
  label { display:block; font-size:12px; color:var(--mu); margin:8px 0 4px; font-weight:600; }
  input[type=text], input[type=url], input[type=password], input[type=number], select {
    width:100%; padding:10px 12px; border-radius:8px; border:1px solid var(--bd); background:var(--in); color:var(--tx); font-size:15px;
  }
  .check { display:flex; align-items:center; gap:8px; margin:10px 0; font-size:14px; }
  .check input { width:18px; height:18px; accent-color:var(--ac); }
  .btn { width:100%; padding:12px; border:0; border-radius:10px; font-size:15px; font-weight:700; cursor:pointer; background:var(--ac); color:#0b0f16; margin-top:8px; }
  .btn.sec { background:#273244; color:var(--tx); padding:9px; font-size:13px; }
  .tabs { display:grid; grid-template-columns:1fr 1fr; gap:6px; margin-bottom:8px; }
  .tab { padding:8px; border-radius:8px; border:1px solid var(--bd); background:var(--in); color:var(--mu); font-size:13px; font-weight:600; cursor:pointer; }
  .tab.active { background:var(--ac); color:#0b0f16; border-color:var(--ac); }
  .msg { padding:9px 11px; border-radius:8px; font-size:13px; margin-top:8px; display:none; }
  .msg.ok { display:block; background:#143826; color:#7de2ad; border:1px solid var(--ok); }
  .msg.err { display:block; background:#3d1d1c; color:#f79a96; border:1px solid var(--err); }
  .msg.info { display:block; background:#162d3a; color:#9de0f0; border:1px solid var(--ac); }
  .hidden { display:none; }
  .track { padding:10px; border-radius:8px; background:var(--in); border:1px solid var(--bd); margin-top:8px; display:flex; justify-content:space-between; align-items:center; gap:8px; }
  .tmeta { min-width:0; flex:1; }
  .tname { font-size:14px; font-weight:700; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; }
  .tsub { font-size:12px; color:var(--mu); white-space:nowrap; overflow:hidden; text-overflow:ellipsis; }
  .tacts { display:flex; gap:6px; }
  .tacts button { border:0; border-radius:7px; padding:7px 10px; font-size:12px; font-weight:700; cursor:pointer; background:#273244; color:var(--tx); }
  .tacts button.play { background:var(--ac); color:#0b0f16; }
  .ctrl { display:grid; grid-template-columns:repeat(4,1fr); gap:6px; margin-top:10px; }
  .ctrl button { padding:10px; border:0; border-radius:8px; background:#273244; color:var(--tx); font-weight:700; }
</style>
</head>
<body>
<div class="wrap">
  <h1>MA-Sync</h1>
  <p class="sub">Music Assistant Cloud &amp; Offline Handheld</p>
  <div class="nav" style="grid-template-columns:1fr 1fr 1fr">
    <button id="nav_setup" class="active" onclick="showTab('setup')">Server Setup</button>
    <button id="nav_comp" onclick="showTab('companion')">Search &amp; Remote</button>
    <button onclick="location.href='/logs?t='+encodeURIComponent(TOKEN)">Live Logs</button>
  </div>

  <div id="view_setup">
    <div class="card">
      <label>Music Assistant Server URL (LAN or HTTPS Cloud)</label>
      <input id="server_url" type="url" placeholder="https://music.example.com" value="__SERVER_URL__" autocapitalize="none">
      <label>Device Name</label>
      <input id="device_name" type="text" value="__DEVICE_NAME__">
      <label class="check"><input id="skip_tls" type="checkbox" __SKIP_TLS__> Skip TLS Verification (Self-Signed)</label>
      <button class="btn sec" type="button" onclick="testConn()">Test Connection</button>
      <div id="test_msg" class="msg"></div>
    </div>

    <div class="card">
      <div class="tabs">
        <button class="tab active" id="t_pw" type="button" onclick="setAuth('password')">User / Password</button>
        <button class="tab" id="t_tok" type="button" onclick="setAuth('token')">Long-Lived Token</button>
      </div>
      <div id="pane_pw">
        <label>Username</label>
        <input id="username" type="text" value="__USERNAME__" autocapitalize="none">
        <label>Password</label>
        <input id="password" type="password" placeholder="MA password">
      </div>
      <div id="pane_tok" class="hidden">
        <label>Access Token (Settings &rarr; Profile &rarr; Security)</label>
        <input id="token" type="text" placeholder="Paste token" autocapitalize="none">
      </div>
    </div>

    <div class="card">
      <label>Stream Quality</label>
      <select id="quality">
        <option value="opus_high" __Q_OPUS_HIGH__>Opus 48kHz (Balanced Cloud)</option>
        <option value="opus_low" __Q_OPUS_LOW__>Opus Low Data (Mobile)</option>
        <option value="flac" __Q_FLAC__>FLAC Lossless (Wi-Fi)</option>
      </select>
      <label class="check"><input id="auto_cache" type="checkbox" __AUTO_CACHE__> Auto Cache-on-Play (Save Offline)</label>
      <label>Max Unpinned Cache (MB, 0 = Unlimited)</label>
      <input id="max_cache" type="number" value="__MAX_CACHE__">
      <button class="btn" id="btn_save" type="button" onclick="saveCfg()">Save &amp; Connect</button>
      <div id="save_msg" class="msg"></div>
    </div>
  </div>

  <div id="view_companion" class="hidden">
    <div class="card">
      <div class="tname" id="np_title">Stopped</div>
      <div class="tsub" id="np_sub">—</div>
      <div class="ctrl">
        <button onclick="ctl('prev')">&laquo; Prev</button>
        <button onclick="ctl('toggle')">Play/Pause</button>
        <button onclick="ctl('next')">Next &raquo;</button>
        <button onclick="ctl('voldown')">Vol -</button>
      </div>
      <div class="ctrl" style="grid-template-columns:1fr 1fr">
        <button onclick="ctl('volup')">Vol +</button>
        <button onclick="ctl('stop')">Stop</button>
      </div>
    </div>
    <div class="card">
      <label style="margin-top:0">ค้นหาเพลง (ภาษาไทย / English)</label>
      <input id="q" type="text" placeholder="ชื่อเพลง ศิลปิน อัลบั้ม...">
      <button class="btn" type="button" onclick="doSearch()">Search</button>
      <div id="results"></div>
    </div>
  </div>
</div>
<script>
const TOKEN = "__TOKEN__";
let authMethod = "password";
function qs(id){ return document.getElementById(id); }
function show(el, cls, txt){ el.className = "msg " + cls; el.textContent = txt; }
async function req(method, path, body){
  const opt = { method, headers: { "X-Setup-Token": TOKEN, "Content-Type": "application/json" } };
  if (body) opt.body = JSON.stringify(body);
  const r = await fetch(path + "?t=" + encodeURIComponent(TOKEN), opt);
  return await r.json();
}
function showTab(t){
  qs("view_setup").classList.toggle("hidden", t !== "setup");
  qs("view_companion").classList.toggle("hidden", t !== "companion");
  qs("nav_setup").classList.toggle("active", t === "setup");
  qs("nav_comp").classList.toggle("active", t === "companion");
  if (t === "companion") pollNP();
}
function setAuth(m){
  authMethod = m;
  qs("t_pw").classList.toggle("active", m === "password");
  qs("t_tok").classList.toggle("active", m === "token");
  qs("pane_pw").classList.toggle("hidden", m !== "password");
  qs("pane_tok").classList.toggle("hidden", m !== "token");
}
async function testConn(){
  show(qs("test_msg"), "info", "Testing...");
  const r = await req("POST", "/api/test", { server_url: qs("server_url").value, insecure_skip_verify: qs("skip_tls").checked });
  if (r.ok) show(qs("test_msg"), "ok", "OK! " + (r.name || "MA") + " v" + (r.version || "?"));
  else show(qs("test_msg"), "err", r.error || "Failed");
}
async function saveCfg(){
  show(qs("save_msg"), "info", "Saving...");
  const r = await req("POST", "/api/save", {
    server_url: qs("server_url").value,
    insecure_skip_verify: qs("skip_tls").checked,
    device_name: qs("device_name").value,
    auth_method: authMethod,
    username: qs("username").value,
    password: qs("password").value,
    token: qs("token").value,
    stream_quality: qs("quality").value,
    auto_cache_on_play: qs("auto_cache").checked,
    max_cache_mb: parseInt(qs("max_cache").value || "4096", 10)
  });
  if (r.ok) show(qs("save_msg"), "ok", "Connected as " + (r.username || "user") + "!");
  else show(qs("save_msg"), "err", r.error || "Failed");
}
let lastTracks = [];
async function doSearch(){
  const r = await req("POST", "/api/search", { query: qs("q").value });
  const box = qs("results");
  box.innerHTML = "";
  lastTracks = r.tracks || [];
  lastTracks.forEach((tr, i) => {
    const d = document.createElement("div"); d.className = "track";
    d.innerHTML = '<div class="tmeta"><div class="tname"></div><div class="tsub"></div></div><div class="tacts"><button class="play" onclick="playIdx('+i+',false)">Play</button><button onclick="pinIdx('+i+')">Pin</button></div>';
    d.querySelector(".tname").textContent = tr.name;
    d.querySelector(".tsub").textContent = (tr.artist || "") + (tr.is_local ? " · OFFLINE" : "");
    box.appendChild(d);
  });
}
async function playIdx(i, q){ await req("POST", "/api/play", { track: lastTracks[i], queue: q }); pollNP(); }
async function pinIdx(i){ await req("POST", "/api/pin", { track: lastTracks[i] }); }
async function ctl(a){ await req("POST", "/api/control", { action: a }); setTimeout(pollNP, 250); }
async function pollNP(){
  try {
    const np = await req("GET", "/api/nowplaying");
    qs("np_title").textContent = np.title || "Stopped";
    qs("np_sub").textContent = (np.artist || "") + " · " + (np.state || "stopped").toUpperCase();
  } catch (e) {}
}
if (location.hash === "#companion") showTab("companion");
</script>
</body>
</html>
`

const logsHTMLTemplate = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>MA-Sync Live Logs</title>
<style>
  body { margin:0; padding:12px; background:#0d1117; color:#ebf0f6; font-family:ui-monospace,SFMono-Regular,Menlo,monospace; }
  .bar { display:flex; flex-wrap:wrap; gap:6px; align-items:center; margin-bottom:10px; }
  button, a { background:#222a38; color:#ebf0f6; border:1px solid #384458; border-radius:7px; padding:7px 10px; font-size:12px; text-decoration:none; cursor:pointer; }
  button.active { background:#58c4dd; color:#0d1117; border-color:#58c4dd; font-weight:700; }
  pre { background:#11161f; border:1px solid #2f3a4f; border-radius:10px; padding:10px; font-size:11.5px; line-height:1.45; overflow:auto; max-height:78vh; white-space:pre-wrap; word-break:break-word; }
  .err { color:#f79a96; } .warn { color:#f0c36d; } .play { color:#58c4dd; } .ok { color:#7de2ad; } .dbg { color:#8e9bae; }
  .meta { font-size:12px; color:#8e9bae; margin-left:auto; }
</style>
</head>
<body>
  <div class="bar">
    <a href="/?t=__TOKEN__">&larr; Back</a>
    <button class="active" data-f="ALL" onclick="setF('ALL',this)">ALL</button>
    <button data-f="ERR" onclick="setF('ERR',this)">ERR/WARN</button>
    <button data-f="NET" onclick="setF('NET',this)">NET/API</button>
    <button data-f="PLAY" onclick="setF('PLAY',this)">PLAY/AUDIO</button>
    <button data-f="SYNC" onclick="setF('SYNC',this)">SYNC/COVER</button>
    <button onclick="loadLogs()">Refresh</button>
    <button onclick="copyLogs()">Copy</button>
    <span class="meta" id="meta"></span>
  </div>
  <pre id="out">Loading...</pre>
<script>
const TOKEN="__TOKEN__";
let curF="ALL", rawText="";
function setF(f,btn){ curF=f; document.querySelectorAll('.bar button[data-f]').forEach(b=>b.classList.remove('active')); btn.classList.add('active'); loadLogs(); }
function esc(s){ return s.replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;'); }
async function loadLogs(){
  const r = await fetch('/api/logs?t='+encodeURIComponent(TOKEN)+'&filter='+encodeURIComponent(curF));
  const j = await r.json();
  const lines = j.lines || [];
  rawText = lines.join('\n');
  document.getElementById('meta').textContent = lines.length + ' lines · ' + Math.round((j.total_bytes||0)/1024) + ' KB';
  const html = lines.map(l => {
    let cls='';
    if (l.includes('[ERROR]') || l.includes('FAIL')) cls='err';
    else if (l.includes('[WARN]')) cls='warn';
    else if (l.includes('[PLAY]') || l.includes('[SENDSPIN]') || l.includes('[AUDIO]')) cls='play';
    else if (l.includes(' OK') || l.includes('connected') || l.includes('Synced')) cls='ok';
    else if (l.includes('[DEBUG]')) cls='dbg';
    return '<span class="'+cls+'">'+esc(l)+'</span>';
  }).join('\n');
  const out = document.getElementById('out');
  out.innerHTML = html || '(empty)';
  out.scrollTop = out.scrollHeight;
}
function copyLogs(){ navigator.clipboard?.writeText(rawText); }
loadLogs();
setInterval(loadLogs, 4000);
</script>
</body>
</html>
`
