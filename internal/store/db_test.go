package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreJournalModeDeleteAndCatalog(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "ma-sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var mode string
	if err := st.db.QueryRow("PRAGMA journal_mode;").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "delete" {
		t.Fatalf("expected exFAT-safe journal_mode=delete, got %q", mode)
	}

	tracks := []Track{
		{URI: "library://track/1", ItemID: "1", Provider: "library", Name: "เพลงรักในสายฝน", Artist: "ศิลปินไทย", Album: "อัลบั้ม 1", DurationS: 210, Favorite: true},
		{URI: "library://track/2", ItemID: "2", Provider: "library", Name: "Midnight Drive", Artist: "Synthwave", Album: "Neon", DurationS: 195},
	}
	if err := st.UpsertTracks(tracks); err != nil {
		t.Fatal(err)
	}
	// Thai search
	found, err := st.ListTracks("สายฝน", false, false, "", 20, 0)
	if err != nil || len(found) != 1 || found[0].URI != "library://track/1" {
		t.Fatalf("Thai search failed: err=%v found=%+v", err, found)
	}
	// Favorites filter
	favs, err := st.ListTracks("", true, false, "", 20, 0)
	if err != nil || len(favs) != 1 {
		t.Fatalf("fav filter failed: err=%v len=%d", err, len(favs))
	}

	// Playlist collection ordering
	if err := st.UpsertPlaylists([]Playlist{{URI: "library://playlist/1", Name: "Chill"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetCollectionTracks("library://playlist/1", []Track{tracks[1], tracks[0]}); err != nil {
		t.Fatal(err)
	}
	pt, err := st.ListCollectionTracks("library://playlist/1")
	if err != nil || len(pt) != 2 || pt[0].URI != "library://track/2" {
		t.Fatalf("collection ordering failed: err=%v pt=%+v", err, pt)
	}
}

func TestStoreEvictPreservesPinnedAndSDLocal(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "ma-sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	makeFile := func(name string, size int) string {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, make([]byte, size), 0o644)
		return p
	}
	pOld := makeFile("old.ogg", 100)
	pPin := makeFile("pin.ogg", 100)
	pNew := makeFile("new.ogg", 100)
	pSD := makeFile("sd.mp3", 100)

	_ = st.UpsertLocalTrack(LocalTrack{URI: "t:old", FilePath: pOld, Codec: "opus", SizeBytes: 100, Source: "ma_cache", Pinned: false, LastPlayedAt: "2026-01-01T00:00:00Z"})
	_ = st.UpsertLocalTrack(LocalTrack{URI: "t:pin", FilePath: pPin, Codec: "opus", SizeBytes: 100, Source: "ma_cache", Pinned: true, LastPlayedAt: "2025-01-01T00:00:00Z"})
	_ = st.UpsertLocalTrack(LocalTrack{URI: "t:new", FilePath: pNew, Codec: "opus", SizeBytes: 100, Source: "ma_cache", Pinned: false, LastPlayedAt: "2026-06-01T00:00:00Z"})
	_ = st.UpsertLocalTrack(LocalTrack{URI: "sd:1", FilePath: pSD, Codec: "mp3", SizeBytes: 100, Source: "sd_local", Pinned: false, LastPlayedAt: "2024-01-01T00:00:00Z"})

	evicted, freed, err := st.EvictUnpinnedCache(200)
	if err != nil {
		t.Fatal(err)
	}
	if evicted != 1 || freed != 100 {
		t.Fatalf("expected 1 evicted / 100 freed, got %d / %d", evicted, freed)
	}
	if _, err := os.Stat(pOld); !os.IsNotExist(err) {
		t.Fatal("expected old unpinned file removed")
	}
	for _, keep := range []string{pPin, pNew, pSD} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s preserved: %v", keep, err)
		}
	}

	stats, err := st.GetCacheStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.CacheTrackCount != 2 || stats.PinnedCount != 1 || stats.SDLocalCount != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestStoreRadiosAndPodcasts(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "radio_pod.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.UpsertRadios([]Radio{
		{URI: "library://radio/1", ItemID: "1", Provider: "library", Name: "Lofi Beats FM", Favorite: true},
	}); err != nil {
		t.Fatal(err)
	}
	radios, err := st.ListRadios("", 50, 0)
	if err != nil || len(radios) != 1 || st.CountRadios() != 1 {
		t.Fatalf("unexpected radios: len=%d count=%d err=%v", len(radios), st.CountRadios(), err)
	}

	if err := st.UpsertPodcasts([]Podcast{
		{URI: "library://podcast/1", ItemID: "1", Provider: "library", Name: "Tech Talk", Publisher: "Studio", TotalEpisodes: 12},
	}); err != nil {
		t.Fatal(err)
	}
	pods, err := st.ListPodcasts("Tech", 50, 0)
	if err != nil || len(pods) != 1 || st.CountPodcasts() != 1 || pods[0].TotalEpisodes != 12 {
		t.Fatalf("unexpected podcasts: %+v count=%d err=%v", pods, st.CountPodcasts(), err)
	}
}
