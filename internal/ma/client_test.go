package ma

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestClientHTTPAndWS(t *testing.T) {
	eventCh := make(chan Event, 1)
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/info":
			_ = json.NewEncoder(w).Encode(ServerInfo{ServerID: "srv-1", ServerVersion: "2.8.0", SchemaVersion: 30, ServerName: "Home MA"})
		case "/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"token":   "tok-xyz",
				"user":    map[string]any{"user_id": "u1", "username": "alice", "display_name": "Alice"},
			})
		case "/auth/me":
			if r.Header.Get("Authorization") != "Bearer tok-xyz" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(UserInfo{UserID: "u1", Username: "alice", DisplayName: "Alice"})
		case "/api":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["command"] == "music/tracks/library_items" {
				_ = json.NewEncoder(w).Encode([]TrackItem{{ItemID: "1", Provider: "library", Name: "Song HTTP", URI: "library://track/1"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/imageproxy/abc":
			_, _ = w.Write([]byte("fake-png-data"))
		case "/ws":
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.WriteJSON(map[string]any{"server_version": "2.8.0"})
			var auth map[string]any
			if err := conn.ReadJSON(&auth); err != nil {
				return
			}
			_ = conn.WriteJSON(map[string]any{"message_id": auth["message_id"], "result": map[string]any{"authenticated": true}})
			// Send an async event.
			_ = conn.WriteJSON(map[string]any{"event": "player_updated", "object_id": "p1", "data": map[string]any{"state": "playing"}})
			for {
				var cmd map[string]any
				if err := conn.ReadJSON(&cmd); err != nil {
					return
				}
				switch cmd["command"] {
				case "music/playlists/library_items":
					_ = conn.WriteJSON(map[string]any{
						"message_id": cmd["message_id"],
						"result":     []PlaylistItem{{ItemID: "pl1", Provider: "library", Name: "เพลงโปรด", URI: "library://playlist/pl1"}},
					})
				default:
					_ = conn.WriteJSON(map[string]any{"message_id": cmd["message_id"], "result": map[string]any{"ok": true}})
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cli := NewClient(srv.URL, "", false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	info, err := cli.GetInfo(ctx)
	if err != nil || info.ServerVersion != "2.8.0" {
		t.Fatalf("GetInfo failed: %v %+v", err, info)
	}
	tok, u, err := cli.Login(ctx, "alice", "secret", "Test")
	if err != nil || tok != "tok-xyz" || u.DisplayName != "Alice" {
		t.Fatalf("Login failed: %v %q %+v", err, tok, u)
	}
	cli.SetToken(tok)

	// HTTP fallback test before WS attach
	tracks, err := cli.ListTracks(ctx, 10, 0, "", nil)
	if err != nil || len(tracks) != 1 || tracks[0].Name != "Song HTTP" {
		t.Fatalf("ListTracks HTTP failed: %v %+v", err, tracks)
	}

	// WS connect + RPC + event
	ws := NewWSClient(srv.URL, tok, false, func(ev Event) { eventCh <- ev })
	defer ws.Close()
	if err := ws.Connect(ctx); err != nil {
		t.Fatalf("WS Connect failed: %v", err)
	}
	cli.AttachWS(ws)

	pls, err := cli.ListPlaylists(ctx, 10, 0, "", nil)
	if err != nil || len(pls) != 1 || pls[0].Name != "เพลงโปรด" {
		t.Fatalf("ListPlaylists WS failed: %v %+v", err, pls)
	}
	select {
	case ev := <-eventCh:
		if ev.Event != "player_updated" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for WS event")
	}

	// Image resolve & download
	resolved := BestImageURL(srv.URL, &MediaImage{Path: "/imageproxy/abc?size=300", Provider: "library"}, MediaMetadata{})
	if !strings.HasPrefix(resolved, srv.URL+"/imageproxy/abc") {
		t.Fatalf("unexpected resolved URL: %q", resolved)
	}
	dest := filepath.Join(t.TempDir(), "cover.png")
	if err := cli.DownloadImage(ctx, srv.URL+"/imageproxy/abc", dest); err != nil {
		t.Fatalf("DownloadImage failed: %v", err)
	}
	b, _ := os.ReadFile(dest)
	if string(b) != "fake-png-data" {
		t.Fatalf("unexpected image bytes: %q", b)
	}
}

func TestMA211FloatDurationAndProxyID(t *testing.T) {
	raw := `[
		{
			"item_id": "310",
			"provider": "library",
			"name": "1 To 10",
			"uri": "library://track/310",
			"duration": 175.2,
			"artists": [{"item_id": "1", "name": "TWICE"}],
			"album": {
				"item_id": "10",
				"name": "Eyes wide open",
				"uri": "library://album/10",
				"image": {
					"type": "thumb",
					"path": "SampleArtist/cover.jpg",
					"provider": "filesystem_smb--mock0001",
					"proxy_id": "aaaa1111bbbb2222cccc3333dddd4444eeee5555ffff6666"
				}
			}
		},
		{
			"item_id": "332",
			"provider": "library",
			"name": "21:29",
			"uri": "library://track/332",
			"duration": 231.546667,
			"metadata": {
				"images": [{
					"type": "thumb",
					"path": "playlists/random_tracks.png",
					"provider": "builtin",
					"proxy_id": "1111222233334444555566667777888899990000aaaabbbb"
				}]
			}
		}
	]`
	var tracks []TrackItem
	if err := json.Unmarshal([]byte(raw), &tracks); err != nil {
		t.Fatalf("decode float duration tracks failed: %v", err)
	}
	if tracks[0].DurationSeconds() != 175 || tracks[1].DurationSeconds() != 232 {
		t.Fatalf("unexpected rounded durations: %d, %d", tracks[0].DurationSeconds(), tracks[1].DurationSeconds())
	}
	u1 := BestImageURL("https://ma.example.com", tracks[0].Album.Image, MediaMetadata{})
	if u1 != "https://ma.example.com/imageproxy/aaaa1111bbbb2222cccc3333dddd4444eeee5555ffff6666?size=512" {
		t.Fatalf("unexpected proxy_id URL: %q", u1)
	}
	u2 := BestImageURL("https://ma.example.com", nil, tracks[1].Metadata)
	if u2 != "https://ma.example.com/imageproxy/1111222233334444555566667777888899990000aaaabbbb?size=512" {
		t.Fatalf("unexpected metadata proxy_id URL: %q", u2)
	}
	// Legacy fallback without proxy_id must still use allowed size=512
	u3 := BestImageURL("https://ma.example.com", &MediaImage{Path: "a/b.jpg", Provider: "builtin"}, MediaMetadata{})
	if !strings.Contains(u3, "size=512") || strings.Contains(u3, "size=300") {
		t.Fatalf("unexpected legacy URL: %q", u3)
	}
}

func TestResolveSendspinPlayerID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]PlayerState{
			{
				PlayerID:  "chromecast-1",
				Provider:  "chromecast",
				Name:      "Living Room",
				Available: true,
			},
			{
				PlayerID:  "pl001122334455",
				Provider:  "sendspin",
				Name:      "Handheld Player",
				Available: true,
				DeviceInfo: &PlayerDeviceInfo{
					Model:       "MA-Sync ROCKNIX",
					Identifiers: map[string]string{"uuid": "MockClientID_0123456789abcdef0123456789abcd"},
				},
				Protocols: []PlayerProtocol{
					{ProtocolID: "MockClientID_0123456789abcdef0123456789abcd", Domain: "sendspin", Available: true},
				},
			},
		})
	}))
	defer srv.Close()

	cli := NewClient(srv.URL, "tok", false)
	pid, err := cli.ResolveSendspinPlayerID(context.Background(), "MockClientID_0123456789abcdef0123456789abcd", "Handheld Player")
	if err != nil {
		t.Fatalf("ResolveSendspinPlayerID failed: %v", err)
	}
	if pid != "pl001122334455" {
		t.Fatalf("expected pl001122334455, got %q", pid)
	}
	// Protocol-only match
	pid2, err := cli.ResolveSendspinPlayerID(context.Background(), "MockClientID_0123456789abcdef0123456789abcd", "Other")
	if err != nil || pid2 != "pl001122334455" {
		t.Fatalf("expected pl001122334455 on protocol match, got %q err=%v", pid2, err)
	}
}

func TestThaiMojibakeAndURISanitizer(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"½Ñ¹ ", "ฝัน"},
		{" ¤¹àËÁ×Í¹¡Ñ¹", "คนเหมือนกัน"},
		{"à¹×éÍ¤Ùè", "เนื้อคู่"},
		{"เวลาเธอยิ้ม", "เวลาเธอยิ้ม"},
		{"1, 3, 2 (JEONGYEON, MINA, TZUYU)", "1, 3, 2 (JEONGYEON, MINA, TZUYU)"},
		{"【真栗】在《香格里拉》寻找内心的平静", "【真栗】在《香格里拉》寻找内心的平静"},
	}
	for _, tc := range cases {
		got := FixThaiMojibake(tc.in)
		if got != tc.want {
			t.Errorf("FixThaiMojibake(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	name, artist := CleanTrackDisplay(
		"filesystem_local--mock0001://track/Sample Playlist/040 เพลงตัวอย่าง - Artist A, Artist B.mp3",
		"",
		nil,
	)
	if name != "เพลงตัวอย่าง" || artist != "Artist A, Artist B" {
		t.Fatalf("CleanTrackDisplay got name=%q artist=%q", name, artist)
	}
	name2, _ := CleanTrackDisplay("½Ñ¹ ", "", []ProviderMapping{{ItemID: "Sample Artist/04 ฝัน.wav"}})
	if name2 != "ฝัน" {
		t.Fatalf("CleanTrackDisplay mojibake got %q, want ฝัน", name2)
	}
}

func TestRadiosAndPodcastsAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Command string `json:"command"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Command {
		case "music/radios/library_items":
			_ = json.NewEncoder(w).Encode([]RadioItem{{ItemID: "r1", Provider: "library", Name: "Chill Radio", URI: "library://radio/r1"}})
		case "music/podcasts/library_items":
			_ = json.NewEncoder(w).Encode([]PodcastItem{{ItemID: "p1", Provider: "library", Name: "Go Show", URI: "library://podcast/p1", TotalEpisodes: 3}})
		case "music/podcasts/podcast_episodes":
			_ = json.NewEncoder(w).Encode([]PodcastEpisodeItem{{ItemID: "e1", Provider: "library", Name: "Ep 1", URI: "library://podcast_episode/e1", Duration: 1800.4}})
		default:
			http.Error(w, "unknown command", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	cli := NewClient(srv.URL, "tok", false)
	radios, err := cli.ListRadios(context.Background(), 50, 0)
	if err != nil || len(radios) != 1 || radios[0].Name != "Chill Radio" {
		t.Fatalf("ListRadios failed: %+v err=%v", radios, err)
	}
	pods, err := cli.ListPodcasts(context.Background(), 50, 0)
	if err != nil || len(pods) != 1 || pods[0].TotalEpisodes != 3 {
		t.Fatalf("ListPodcasts failed: %+v err=%v", pods, err)
	}
	eps, err := cli.GetPodcastEpisodes(context.Background(), "p1", "library")
	if err != nil || len(eps) != 1 || eps[0].DurationSeconds() != 1800 {
		t.Fatalf("GetPodcastEpisodes failed: %+v err=%v", eps, err)
	}
}

func TestWSRPCErrorDoesNotFallbackToHTTP(t *testing.T) {
	httpCalls := 0
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" {
			httpCalls++
			http.Error(w, "should not fallback", http.StatusInternalServerError)
			return
		}
		if r.URL.Path == "/ws" {
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.WriteJSON(map[string]any{"server_version": "2.11.0"})
			var auth map[string]any
			_ = conn.ReadJSON(&auth)
			_ = conn.WriteJSON(map[string]any{"message_id": auth["message_id"], "result": map[string]any{"authenticated": true}})
			var req map[string]any
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			_ = conn.WriteJSON(map[string]any{
				"message_id": req["message_id"],
				"error_code": 10,
				"details":    "The player is not available.",
			})
		}
	}))
	defer srv.Close()

	cli := NewClient(srv.URL, "tok", false)
	ws := NewWSClient(srv.URL, "tok", false, nil)
	if err := ws.Connect(context.Background()); err != nil {
		t.Fatalf("ws connect: %v", err)
	}
	defer ws.Close()
	cli.AttachWS(ws)

	err := cli.QueuePlay(context.Background(), "missing-player")
	if err == nil || !strings.Contains(err.Error(), "ma error 10") {
		t.Fatalf("expected RPCError ma error 10, got %v", err)
	}
	if httpCalls != 0 {
		t.Fatalf("expected 0 HTTP fallback calls on RPCError, got %d", httpCalls)
	}
}

func TestQueueTransferAPI(t *testing.T) {
	var gotCmd string
	var gotArgs map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Command string         `json:"command"`
			Args    map[string]any `json:"args"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotCmd = req.Command
		gotArgs = req.Args
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	defer srv.Close()

	cli := NewClient(srv.URL, "tok", false)
	if err := cli.QueueTransfer(context.Background(), "src-q", "dst-q", true); err != nil {
		t.Fatalf("QueueTransfer failed: %v", err)
	}
	if gotCmd != "player_queues/transfer" || gotArgs["source_queue_id"] != "src-q" || gotArgs["target_queue_id"] != "dst-q" || gotArgs["auto_play"] != true {
		t.Fatalf("unexpected transfer payload: cmd=%q args=%+v", gotCmd, gotArgs)
	}
}
