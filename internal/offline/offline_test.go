package offline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"ma-rocknix/internal/config"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/store"
)

func TestScanLocalMusic(t *testing.T) {
	dir := t.TempDir()
	musicDir := filepath.Join(dir, "music", "BodySlam", "Save My Life")
	_ = os.MkdirAll(musicDir, 0o755)
	_ = os.WriteFile(filepath.Join(musicDir, "ยาพิษ.flac"), []byte("fakeflac"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "music", "Artist X - Midnight.mp3"), []byte("fakemp3"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "music", ".hidden.mp3"), []byte("skip"), 0o644)

	st, err := store.Open(filepath.Join(dir, "ma.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	n, err := ScanLocalMusic(st, filepath.Join(dir, "music"))
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("expected 2 scanned tracks, got %d", n)
	}
	list, err := st.ListTracks("", false, true, "sd_local", 50, 0)
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 sd_local tracks, got %+v err=%v", list, err)
	}
}

func TestSyncCatalogAndOfflineFavoriteQueue(t *testing.T) {
	dir := t.TempDir()
	favAdded := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/info":
			_ = json.NewEncoder(w).Encode(ma.ServerInfo{ServerVersion: "2.8.0"})
		case "/api":
			var req struct {
				Command string `json:"command"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch req.Command {
			case "music/playlists/library_items":
				_ = json.NewEncoder(w).Encode([]ma.PlaylistItem{{ItemID: "p1", Provider: "library", Name: "Chill", URI: "library://playlist/p1"}})
			case "music/playlists/playlist_tracks":
				_ = json.NewEncoder(w).Encode([]ma.TrackItem{{ItemID: "t1", Provider: "library", Name: "เพลงโปรด", URI: "library://track/t1", Duration: 180}})
			case "music/albums/library_items":
				_ = json.NewEncoder(w).Encode([]ma.AlbumItem{{ItemID: "a1", Provider: "library", Name: "Album 1", URI: "library://album/a1"}})
			case "music/artists/library_items":
				_ = json.NewEncoder(w).Encode([]ma.ArtistItem{{ItemID: "ar1", Provider: "library", Name: "Artist 1", URI: "library://artist/ar1"}})
			case "music/favorites/add_item":
				favAdded = true
				_ = json.NewEncoder(w).Encode(map[string]any{})
			default:
				_ = json.NewEncoder(w).Encode([]any{})
			}
		}
	}))
	defer srv.Close()

	cfg := config.Default(dir)
	cfg.ServerURL = srv.URL
	cfg.Token = "tok"
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cli := ma.NewClient(srv.URL, "tok", false)
	mgr := NewManager(cfg, st, cli)

	online, trans := mgr.CheckOnline(context.Background())
	if !online || !trans {
		t.Fatalf("expected online+transitioned, got %v %v", online, trans)
	}
	if err := mgr.SyncCatalog(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	pts, err := st.ListCollectionTracks("library://playlist/p1")
	if err != nil || len(pts) != 1 || pts[0].Name != "เพลงโปรด" {
		t.Fatalf("playlist tracks sync failed: err=%v pts=%+v", err, pts)
	}

	// Simulate offline favorite toggle -> queued -> flush when back online
	mgr.online.Store(false)
	newFav, queued := mgr.ToggleFavorite(context.Background(), pts[0])
	if !newFav || !queued {
		t.Fatalf("expected offline fav queued: newFav=%v queued=%v", newFav, queued)
	}
	mgr.online.Store(true)
	flushed, failed := mgr.FlushPendingOps(context.Background())
	if flushed != 1 || failed != 0 || !favAdded {
		t.Fatalf("flush failed: flushed=%d failed=%d favAdded=%v", flushed, failed, favAdded)
	}
}

func TestUnpinTrackRemovesOfflineCacheFile(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default(dir)
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mgr := NewManager(cfg, st, ma.NewClient("", "", false))

	uri := "library://track/777"
	cacheFile := filepath.Join(cfg.TracksCacheDir(), "track777.ogg")
	_ = os.MkdirAll(filepath.Dir(cacheFile), 0o755)
	_ = os.WriteFile(cacheFile, []byte("fakeogg"), 0o644)
	_ = st.UpsertTracks([]store.Track{{URI: uri, ItemID: "777", Provider: "library", Name: "Cached Song"}})
	_ = st.UpsertLocalTrack(store.LocalTrack{URI: uri, FilePath: cacheFile, Codec: "opus", SizeBytes: 7, Source: "ma_cache", Pinned: true})
	_ = st.EnqueuePin(uri)

	if err := mgr.UnpinTrack(uri); err != nil {
		t.Fatalf("UnpinTrack failed: %v", err)
	}
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Fatalf("expected cached file removed on unpin, stat err=%v", err)
	}
	if lt, _ := st.GetLocalTrack(uri); lt != nil {
		t.Fatalf("expected local_tracks row removed on unpin, got %+v", lt)
	}
	if pq, _ := st.ListPinQueue(); len(pq) != 0 {
		t.Fatalf("expected pin_queue cleared on unpin, got %+v", pq)
	}
}

func TestScanLocalMusicPrunesDeletedFiles(t *testing.T) {
	dir := t.TempDir()
	musicDir := filepath.Join(dir, "music")
	_ = os.MkdirAll(musicDir, 0o755)
	f1 := filepath.Join(musicDir, "Keep - Song1.mp3")
	f2 := filepath.Join(musicDir, "Delete - Song2.flac")
	_ = os.WriteFile(f1, []byte("mp3"), 0o644)
	_ = os.WriteFile(f2, []byte("flac"), 0o644)

	st, err := store.Open(filepath.Join(dir, "ma.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	n, err := ScanLocalMusic(st, musicDir)
	if err != nil || n != 2 {
		t.Fatalf("initial scan got n=%d err=%v", n, err)
	}
	_ = os.Remove(f2)
	n2, err := ScanLocalMusic(st, musicDir)
	if err != nil || n2 != 1 {
		t.Fatalf("rescan after delete got n=%d err=%v", n2, err)
	}
	list, _ := st.ListTracks("", false, true, "sd_local", 50, 0)
	if len(list) != 1 || list[0].Name != "Song1" {
		t.Fatalf("expected pruned sd_local list with only Song1, got %+v", list)
	}
}

func TestFastVsFullSyncCatalog(t *testing.T) {
	dir := t.TempDir()
	counts := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Command string `json:"command"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		counts[req.Command]++
		switch req.Command {
		case "music/playlists/library_items":
			_ = json.NewEncoder(w).Encode([]ma.PlaylistItem{{ItemID: "p1", Provider: "library", Name: "PL1", URI: "library://playlist/p1"}})
		case "music/playlists/playlist_tracks":
			_ = json.NewEncoder(w).Encode([]ma.TrackItem{{ItemID: "t1", Provider: "library", Name: "T1", URI: "library://track/t1", Duration: 100}})
		case "music/albums/library_items":
			_ = json.NewEncoder(w).Encode([]ma.AlbumItem{{ItemID: "a1", Provider: "library", Name: "A1", URI: "library://album/a1"}})
		case "music/artists/library_items":
			_ = json.NewEncoder(w).Encode([]ma.ArtistItem{{ItemID: "ar1", Provider: "library", Name: "AR1", URI: "library://artist/ar1"}})
		case "music/tracks/library_items":
			_ = json.NewEncoder(w).Encode([]ma.TrackItem{{ItemID: "t1", Provider: "library", Name: "T1", URI: "library://track/t1", Duration: 100}})
		default:
			_ = json.NewEncoder(w).Encode([]any{})
		}
	}))
	defer srv.Close()

	cfg := config.Default(dir)
	cfg.ServerURL = srv.URL
	cfg.Token = "tok"
	cfg.SyncMode = "fast"
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mgr := NewManager(cfg, st, ma.NewClient(srv.URL, "tok", false))

	// First sync on empty DB promotes automatically to full sync.
	if err := mgr.SyncCatalog(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if counts["music/albums/library_items"] != 1 || counts["music/artists/library_items"] != 1 {
		t.Fatalf("expected full sync on empty DB, counts=%+v", counts)
	}

	// Second sync in fast mode skips albums, artists, and already-populated playlist tracks.
	counts = map[string]int{}
	if err := mgr.SyncCatalog(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if counts["music/albums/library_items"] != 0 || counts["music/artists/library_items"] != 0 || counts["music/playlists/playlist_tracks"] != 0 {
		t.Fatalf("expected fast sync to skip albums/artists/populated playlist tracks, counts=%+v", counts)
	}
}
