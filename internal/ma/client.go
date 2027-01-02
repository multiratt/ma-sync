package ma

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ma-rocknix/internal/logging"
)

const DefaultUserAgent = "MA-Sync/0.2.0"

func truncateForLog(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " "))
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func (c *Client) newRequest(ctx context.Context, method, url string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUserAgent)
	return req, nil
}

// Client communicates with a Music Assistant server over HTTP (/info, /auth/*, /api, /imageproxy)
// and optionally keeps a persistent WebSocket (/ws) connection for real-time events & low-latency RPC.
type Client struct {
	mu      sync.RWMutex
	baseURL string
	token   string
	skipTLS bool
	httpCli *http.Client
	ws      *WSClient
	msgSeq  atomic.Uint64
}

func NewClient(baseURL, token string, skipTLS bool) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		skipTLS: skipTLS,
		httpCli: buildHTTPClient(skipTLS, 25*time.Second),
	}
}

func buildHTTPClient(skipTLS bool, timeout time.Duration) *http.Client {
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: skipTLS},
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

func (c *Client) SetBaseURL(baseURL string) {
	c.mu.Lock()
	c.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	c.mu.Unlock()
}

func (c *Client) BaseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.baseURL
}

func (c *Client) SetToken(token string) {
	c.mu.Lock()
	c.token = strings.TrimSpace(token)
	c.mu.Unlock()
}

func (c *Client) Token() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token
}

func (c *Client) SetSkipTLS(skip bool) {
	c.mu.Lock()
	c.skipTLS = skip
	c.httpCli = buildHTTPClient(skip, 25*time.Second)
	c.mu.Unlock()
}

func (c *Client) SkipTLS() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.skipTLS
}

func (c *Client) GetInfo(ctx context.Context) (*ServerInfo, error) {
	base := c.BaseURL()
	if base == "" {
		return nil, fmt.Errorf("server URL is empty")
	}
	req, err := c.newRequest(ctx, http.MethodGet, base+"/info", nil)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	resp, err := c.httpCli.Do(req)
	if err != nil {
		logging.Error("NET", "GET /info failed (%dms): %v", time.Since(start).Milliseconds(), err)
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		logging.Error("API", "GET /info status %d (%dms): %s", resp.StatusCode, time.Since(start).Milliseconds(), truncateForLog(string(b), 200))
		return nil, fmt.Errorf("GET /info status %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var info ServerInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		logging.Error("API", "decode /info failed: %v", err)
		return nil, fmt.Errorf("decode /info: %w", err)
	}
	logging.Debug("API", "GET /info OK v%s schema=%d (%dms)", info.ServerVersion, info.SchemaVersion, time.Since(start).Milliseconds())
	return &info, nil
}

type loginResp struct {
	Success bool      `json:"success"`
	Token   string    `json:"token"`
	Error   string    `json:"error"`
	User    *UserInfo `json:"user"`
}

func (c *Client) Login(ctx context.Context, username, password, deviceName string) (string, *UserInfo, error) {
	base := c.BaseURL()
	if base == "" {
		return "", nil, fmt.Errorf("server URL is empty")
	}
	if deviceName == "" {
		deviceName = "MA-Sync ROCKNIX"
	}
	payload := map[string]any{
		"provider_id": "builtin",
		"credentials": map[string]string{
			"username": username,
			"password": password,
		},
		"device_name": deviceName,
	}
	body, _ := json.Marshal(payload)
	req, err := c.newRequest(ctx, http.MethodPost, base+"/auth/login", bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpCli.Do(req)
	if err != nil {
		logging.Error("API", "POST /auth/login failed: %v", err)
		return "", nil, err
	}
	defer resp.Body.Close()
	var lr loginResp
	if err := json.NewDecoder(resp.Body).Decode(&lr); err != nil {
		logging.Error("API", "decode /auth/login status %d failed: %v", resp.StatusCode, err)
		return "", nil, fmt.Errorf("decode /auth/login (status %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || !lr.Success || lr.Token == "" {
		logging.Error("API", "POST /auth/login rejected status=%d err=%s", resp.StatusCode, lr.Error)
		if lr.Error != "" {
			return "", nil, fmt.Errorf("login failed: %s", lr.Error)
		}
		return "", nil, fmt.Errorf("login failed (status %d)", resp.StatusCode)
	}
	logging.Info("API", "login OK for user=%s", username)
	return lr.Token, lr.User, nil
}

func (c *Client) GetMe(ctx context.Context) (*UserInfo, error) {
	base := c.BaseURL()
	tok := c.Token()
	req, err := c.newRequest(ctx, http.MethodGet, base+"/auth/me", nil)
	if err != nil {
		return nil, err
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.httpCli.Do(req)
	if err != nil {
		logging.Error("API", "GET /auth/me failed: %v", err)
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		logging.Error("API", "GET /auth/me status %d", resp.StatusCode)
		return nil, fmt.Errorf("GET /auth/me status %d", resp.StatusCode)
	}
	var u UserInfo
	if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
		logging.Error("API", "decode /auth/me failed: %v", err)
		return nil, err
	}
	return &u, nil
}

// Call executes a Music Assistant command via the live WebSocket if connected,
// falling back cleanly to POST /api with Bearer auth.
func (c *Client) Call(ctx context.Context, command string, args map[string]any, out any) error {
	c.mu.RLock()
	ws := c.ws
	c.mu.RUnlock()
	if ws != nil && ws.IsConnected() {
		start := time.Now()
		raw, err := ws.Call(ctx, command, args)
		if err == nil {
			if out != nil && len(raw) > 0 && string(raw) != "null" {
				if derr := json.Unmarshal(raw, out); derr != nil {
					logging.Error("WS", "decode %s failed (%dms): %v body=%s", command, time.Since(start).Milliseconds(), derr, truncateForLog(string(raw), 240))
					return fmt.Errorf("decode %s: %w", command, derr)
				}
			}
			logging.Debug("WS", "rpc %s OK (%dms, %d bytes)", command, time.Since(start).Milliseconds(), len(raw))
			return nil
		}
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) {
			return err
		}
		logging.Warn("API", "ws %s failed (%v), falling back to HTTP", command, err)
	}
	return c.CallHTTP(ctx, command, args, out)
}

func (c *Client) CallHTTP(ctx context.Context, command string, args map[string]any, out any) error {
	base := c.BaseURL()
	tok := c.Token()
	if base == "" {
		return fmt.Errorf("server URL is empty")
	}
	msgID := fmt.Sprintf("%d", c.msgSeq.Add(1))
	payload := map[string]any{
		"message_id": msgID,
		"command":    command,
		"args":       args,
	}
	if args == nil {
		payload["args"] = map[string]any{}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := c.newRequest(ctx, http.MethodPost, base+"/api", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	start := time.Now()
	resp, err := c.httpCli.Do(req)
	if err != nil {
		logging.Error("API", "HTTP %s failed (%dms): %v", command, time.Since(start).Milliseconds(), err)
		return err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		logging.Error("API", "HTTP %s read body failed: %v", command, err)
		return err
	}
	if resp.StatusCode != http.StatusOK {
		logging.Error("API", "HTTP %s status %d (%dms): %s", command, resp.StatusCode, time.Since(start).Milliseconds(), truncateForLog(string(respBody), 240))
		return fmt.Errorf("api %s status %d: %s", command, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if out != nil && len(respBody) > 0 && string(bytes.TrimSpace(respBody)) != "null" {
		if err := json.Unmarshal(respBody, out); err != nil {
			logging.Error("API", "HTTP decode %s failed (%dms): %v body=%s", command, time.Since(start).Milliseconds(), err, truncateForLog(string(respBody), 240))
			return fmt.Errorf("decode %s: %w", command, err)
		}
	}
	logging.Debug("API", "HTTP %s OK (%dms, %d bytes)", command, time.Since(start).Milliseconds(), len(respBody))
	return nil
}

// DownloadImage fetches an artwork image (attaching Bearer token for server-hosted URLs)
// and writes it atomically to destPath.
func (c *Client) DownloadImage(ctx context.Context, imgURL, destPath string) error {
	if strings.TrimSpace(imgURL) == "" {
		return fmt.Errorf("empty image URL")
	}
	if strings.HasPrefix(imgURL, "/") {
		imgURL = c.BaseURL() + imgURL
	}
	req, err := c.newRequest(ctx, http.MethodGet, imgURL, nil)
	if err != nil {
		return err
	}
	if base := c.BaseURL(); base != "" && strings.HasPrefix(imgURL, base) {
		if tok := c.Token(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	start := time.Now()
	resp, err := c.httpCli.Do(req)
	if err != nil {
		logging.Warn("COVER", "download failed %s: %v", truncateForLog(imgURL, 120), err)
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		logging.Warn("COVER", "download status %d %s: %s", resp.StatusCode, truncateForLog(imgURL, 120), truncateForLog(string(b), 120))
		return fmt.Errorf("image status %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	tmp := destPath + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, 4*1024*1024))
	_ = f.Sync()
	_ = f.Close()
	if err != nil || n == 0 {
		_ = os.Remove(tmp)
		if err != nil {
			logging.Warn("COVER", "save failed %s: %v", truncateForLog(imgURL, 120), err)
			return err
		}
		logging.Warn("COVER", "empty image response %s", truncateForLog(imgURL, 120))
		return fmt.Errorf("empty image response")
	}
	if err := os.Rename(tmp, destPath); err != nil {
		return err
	}
	logging.Debug("COVER", "downloaded %s (%d bytes, %dms)", filepath.Base(destPath), n, time.Since(start).Milliseconds())
	return nil
}

// --- Typed Library Commands ---

func (c *Client) ListPlaylists(ctx context.Context, limit, offset int, search string, favOnly *bool) ([]PlaylistItem, error) {
	args := map[string]any{"limit": limit, "offset": offset}
	if search != "" {
		args["search"] = search
	}
	if favOnly != nil {
		args["favorite"] = *favOnly
	}
	var out []PlaylistItem
	if err := c.Call(ctx, "music/playlists/library_items", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetPlaylistTracks(ctx context.Context, itemID, provider string) ([]TrackItem, error) {
	var out []TrackItem
	args := map[string]any{
		"item_id":                    itemID,
		"provider_instance_id_or_domain": provider,
	}
	if err := c.Call(ctx, "music/playlists/playlist_tracks", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) ListAlbums(ctx context.Context, limit, offset int, search string, favOnly *bool) ([]AlbumItem, error) {
	args := map[string]any{"limit": limit, "offset": offset}
	if search != "" {
		args["search"] = search
	}
	if favOnly != nil {
		args["favorite"] = *favOnly
	}
	var out []AlbumItem
	if err := c.Call(ctx, "music/albums/library_items", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetAlbumTracks(ctx context.Context, itemID, provider string) ([]TrackItem, error) {
	var out []TrackItem
	args := map[string]any{
		"item_id":                    itemID,
		"provider_instance_id_or_domain": provider,
	}
	if err := c.Call(ctx, "music/albums/album_tracks", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) ListArtists(ctx context.Context, limit, offset int, search string, favOnly *bool) ([]ArtistItem, error) {
	args := map[string]any{"limit": limit, "offset": offset}
	if search != "" {
		args["search"] = search
	}
	if favOnly != nil {
		args["favorite"] = *favOnly
	}
	var out []ArtistItem
	if err := c.Call(ctx, "music/artists/library_items", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetArtistAlbums(ctx context.Context, itemID, provider string) ([]AlbumItem, error) {
	var out []AlbumItem
	args := map[string]any{
		"item_id":                    itemID,
		"provider_instance_id_or_domain": provider,
	}
	if err := c.Call(ctx, "music/artists/artist_albums", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetArtistTracks(ctx context.Context, itemID, provider string) ([]TrackItem, error) {
	var out []TrackItem
	args := map[string]any{
		"item_id":                    itemID,
		"provider_instance_id_or_domain": provider,
	}
	if err := c.Call(ctx, "music/artists/artist_tracks", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) ListTracks(ctx context.Context, limit, offset int, search string, favOnly *bool) ([]TrackItem, error) {
	args := map[string]any{"limit": limit, "offset": offset}
	if search != "" {
		args["search"] = search
	}
	if favOnly != nil {
		args["favorite"] = *favOnly
	}
	var out []TrackItem
	if err := c.Call(ctx, "music/tracks/library_items", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) ListRadios(ctx context.Context, limit, offset int) ([]RadioItem, error) {
	if limit <= 0 {
		limit = 200
	}
	args := map[string]any{"limit": limit, "offset": offset}
	var out []RadioItem
	if err := c.Call(ctx, "music/radios/library_items", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) ListPodcasts(ctx context.Context, limit, offset int) ([]PodcastItem, error) {
	if limit <= 0 {
		limit = 200
	}
	args := map[string]any{"limit": limit, "offset": offset}
	var out []PodcastItem
	if err := c.Call(ctx, "music/podcasts/library_items", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetPodcastEpisodes(ctx context.Context, itemID, provider string) ([]PodcastEpisodeItem, error) {
	var out []PodcastEpisodeItem
	args := map[string]any{
		"item_id":                        itemID,
		"provider_instance_id_or_domain": provider,
	}
	if err := c.Call(ctx, "music/podcasts/podcast_episodes", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) RecentlyPlayed(ctx context.Context, limit int) ([]TrackItem, error) {
	if limit <= 0 {
		limit = 25
	}
	var out []TrackItem
	args := map[string]any{
		"limit":       limit,
		"media_types": []string{"track"},
	}
	if err := c.Call(ctx, "music/recently_played_items", args, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) Search(ctx context.Context, query string, limit int) (*SearchResults, error) {
	if limit <= 0 {
		limit = 25
	}
	var out SearchResults
	args := map[string]any{
		"search_query": query,
		"limit":        limit,
	}
	if err := c.Call(ctx, "music/search", args, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) AddFavorite(ctx context.Context, uri string) error {
	return c.Call(ctx, "music/favorites/add_item", map[string]any{"item": uri}, nil)
}

func (c *Client) RemoveFavorite(ctx context.Context, mediaType, itemID string) error {
	return c.Call(ctx, "music/favorites/remove_item", map[string]any{
		"media_type":      mediaType,
		"library_item_id": itemID,
	}, nil)
}

func (c *Client) MarkPlayed(ctx context.Context, uri string) error {
	return c.Call(ctx, "music/mark_played", map[string]any{
		"media_item":   uri,
		"fully_played": true,
	}, nil)
}

// --- Players & Queues Commands ---

func (c *Client) ListPlayers(ctx context.Context) ([]PlayerState, error) {
	var out []PlayerState
	if err := c.Call(ctx, "players/all", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ResolveSendspinPlayerID finds the MA-assigned player_id (e.g. "pl001122334455" in MA 2.11+)
// matching this client's Sendspin identity clientID or deviceName.
func (c *Client) ResolveSendspinPlayerID(ctx context.Context, clientID, deviceName string) (string, error) {
	players, err := c.ListPlayers(ctx)
	if err != nil {
		return "", fmt.Errorf("list players: %w", err)
	}
	// 1. Direct player_id match (legacy MA 2.7.x)
	for _, p := range players {
		if clientID != "" && p.PlayerID == clientID {
			logging.Info("SENDSPIN", "resolved player_id=%s (direct match, name=%q avail=%v)", p.PlayerID, p.Name, p.Available)
			return p.PlayerID, nil
		}
	}
	// 2. device_info.identifiers.uuid match (MA 2.11+)
	for _, p := range players {
		if clientID != "" && p.DeviceInfo != nil && p.DeviceInfo.Identifiers["uuid"] == clientID {
			logging.Info("SENDSPIN", "resolved player_id=%s (uuid match, name=%q avail=%v)", p.PlayerID, p.Name, p.Available)
			return p.PlayerID, nil
		}
	}
	// 3. protocols[].protocol_id match (MA 2.11+)
	for _, p := range players {
		for _, pr := range p.Protocols {
			if clientID != "" && pr.ProtocolID == clientID {
				logging.Info("SENDSPIN", "resolved player_id=%s (protocol_id match, name=%q avail=%v)", p.PlayerID, p.Name, p.Available)
				return p.PlayerID, nil
			}
		}
	}
	// 4. Fallback: available sendspin player matching device name
	var seenSendspin []string
	for _, p := range players {
		if p.Provider == "sendspin" {
			seenSendspin = append(seenSendspin, fmt.Sprintf("%s(%q,avail=%v)", p.PlayerID, p.Name, p.Available))
			if p.Available && deviceName != "" && strings.EqualFold(p.Name, deviceName) {
				logging.Info("SENDSPIN", "resolved player_id=%s (name match, name=%q)", p.PlayerID, p.Name)
				return p.PlayerID, nil
			}
		}
	}
	logging.Warn("SENDSPIN", "no player matched clientID=%s device=%q; sendspin players seen: %v", clientID, deviceName, seenSendspin)
	return "", fmt.Errorf("sendspin player not registered on server yet (seen %d sendspin players)", len(seenSendspin))
}

func (c *Client) SetPlayerVolume(ctx context.Context, playerID string, vol int) error {
	return c.Call(ctx, "players/cmd/volume_set", map[string]any{
		"player_id":    playerID,
		"volume_level": vol,
	}, nil)
}

func (c *Client) SetPlayerMute(ctx context.Context, playerID string, muted bool) error {
	return c.Call(ctx, "players/cmd/volume_mute", map[string]any{
		"player_id": playerID,
		"muted":     muted,
	}, nil)
}

func (c *Client) ListQueues(ctx context.Context) ([]PlayerQueue, error) {
	var out []PlayerQueue
	if err := c.Call(ctx, "player_queues/all", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) GetQueueItems(ctx context.Context, queueID string, limit int) ([]QueueItem, error) {
	if limit <= 0 {
		limit = 100
	}
	var out []QueueItem
	if err := c.Call(ctx, "player_queues/items", map[string]any{
		"queue_id": queueID,
		"limit":    limit,
		"offset":   0,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) PlayMedia(ctx context.Context, queueID string, media any, option string) error {
	args := map[string]any{
		"queue_id":   queueID,
		"media":      media,
		"radio_mode": false,
	}
	if option != "" {
		args["option"] = option
	}
	return c.Call(ctx, "player_queues/play_media", args, nil)
}

func (c *Client) SetDontStopTheMusic(ctx context.Context, queueID string, enabled bool) error {
	return c.Call(ctx, "player_queues/dont_stop_the_music", map[string]any{
		"queue_id":                    queueID,
		"dont_stop_the_music_enabled": enabled,
	}, nil)
}

func (c *Client) ClearQueue(ctx context.Context, queueID string) error {
	return c.Call(ctx, "player_queues/clear", map[string]any{
		"queue_id": queueID,
	}, nil)
}

func (c *Client) QueuePlay(ctx context.Context, queueID string) error {
	return c.Call(ctx, "player_queues/play", map[string]any{"queue_id": queueID}, nil)
}

func (c *Client) QueuePause(ctx context.Context, queueID string) error {
	return c.Call(ctx, "player_queues/pause", map[string]any{"queue_id": queueID}, nil)
}

func (c *Client) QueuePlayPause(ctx context.Context, queueID string) error {
	return c.Call(ctx, "player_queues/play_pause", map[string]any{"queue_id": queueID}, nil)
}

func (c *Client) QueueStop(ctx context.Context, queueID string) error {
	return c.Call(ctx, "player_queues/stop", map[string]any{"queue_id": queueID}, nil)
}

func (c *Client) QueueNext(ctx context.Context, queueID string) error {
	return c.Call(ctx, "player_queues/next", map[string]any{"queue_id": queueID}, nil)
}

func (c *Client) QueuePrevious(ctx context.Context, queueID string) error {
	return c.Call(ctx, "player_queues/previous", map[string]any{"queue_id": queueID}, nil)
}

func (c *Client) QueueSeek(ctx context.Context, queueID string, posSec int) error {
	return c.Call(ctx, "player_queues/seek", map[string]any{
		"queue_id": queueID,
		"position": posSec,
	}, nil)
}

func (c *Client) PlayerSeek(ctx context.Context, playerID string, posSec int) error {
	return c.Call(ctx, "players/cmd/seek", map[string]any{
		"player_id": playerID,
		"position":  posSec,
	}, nil)
}

func (c *Client) QueueShuffle(ctx context.Context, queueID string, enabled bool) error {
	return c.Call(ctx, "player_queues/shuffle", map[string]any{
		"queue_id":        queueID,
		"shuffle_enabled": enabled,
	}, nil)
}

func (c *Client) QueueRepeat(ctx context.Context, queueID, mode string) error {
	return c.Call(ctx, "player_queues/repeat", map[string]any{
		"queue_id":    queueID,
		"repeat_mode": mode,
	}, nil)
}

func (c *Client) QueuePlayIndex(ctx context.Context, queueID string, index int) error {
	return c.Call(ctx, "player_queues/play_index", map[string]any{
		"queue_id": queueID,
		"index":    index,
	}, nil)
}

func (c *Client) QueueTransfer(ctx context.Context, sourceQueueID, targetQueueID string, autoPlay bool) error {
	return c.Call(ctx, "player_queues/transfer", map[string]any{
		"source_queue_id": sourceQueueID,
		"target_queue_id": targetQueueID,
		"auto_play":       autoPlay,
	}, nil)
}

func (c *Client) AttachWS(ws *WSClient) {
	c.mu.Lock()
	c.ws = ws
	c.mu.Unlock()
}
