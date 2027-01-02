package offline

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ma-rocknix/internal/audio"
	"ma-rocknix/internal/config"
	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/ma"
	"ma-rocknix/internal/sendspin"
	"ma-rocknix/internal/store"
)

// Manager handles offline catalog sync, cover caching, pending offline operations,
// explicit Pin offline queue, background silent Sendspin capture, and SD card scanning.
type PinLiveProgress struct {
	Running     bool
	CurrentURI  string
	CurrentName string
	BytesDone   int64
	CapturedSec float64
	DurationS   int
	Percent     int
	StatusText  string
}

type Manager struct {
	cfg      *config.Config
	store    *store.Store
	maClient *ma.Client

	online      atomic.Bool
	serverVer   atomic.Value // string
	syncing     atomic.Bool
	pinRunning  atomic.Bool
	pinMu       sync.Mutex
	pinCancel   context.CancelFunc
	pinProgress string
	pinLive     PinLiveProgress
}

func NewManager(cfg *config.Config, st *store.Store, maCli *ma.Client) *Manager {
	m := &Manager{
		cfg:      cfg,
		store:    st,
		maClient: maCli,
	}
	m.serverVer.Store("")
	return m
}

func (m *Manager) IsOnline() bool { return m.online.Load() }

func (m *Manager) ServerVersion() string {
	v, _ := m.serverVer.Load().(string)
	return v
}

func (m *Manager) IsPinWorkerRunning() bool { return m.pinRunning.Load() }

func (m *Manager) PinWorkerStatus() string {
	m.pinMu.Lock()
	defer m.pinMu.Unlock()
	return m.pinProgress
}

func (m *Manager) PinProgress() PinLiveProgress {
	m.pinMu.Lock()
	defer m.pinMu.Unlock()
	p := m.pinLive
	p.Running = m.pinRunning.Load()
	if p.StatusText == "" {
		p.StatusText = m.pinProgress
	}
	return p
}

func (m *Manager) RetryFailedPins() int {
	n, _ := m.store.RetryFailedPins()
	return n
}

func (m *Manager) CleanPartFiles() int {
	return audio.CleanStalePartFiles(m.cfg.TracksCacheDir())
}

// CheckOnline probes GET /info and reports (isOnline, transitionedOfflineToOnline).
func (m *Manager) CheckOnline(ctx context.Context) (online bool, transitioned bool) {
	if !m.cfg.IsConfigured() {
		m.online.Store(false)
		return false, false
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	info, err := m.maClient.GetInfo(pctx)
	prev := m.online.Load()
	if err != nil {
		m.online.Store(false)
		return false, false
	}
	m.serverVer.Store(info.ServerVersion)
	m.online.Store(true)
	return true, !prev
}

func (m *Manager) TrackFromMA(t ma.TrackItem) store.Track {
	albumName, albumURI := "", ""
	if t.Album != nil {
		albumName = ma.FixThaiMojibake(t.Album.Name)
		albumURI = t.Album.URI
	}
	imgURL := ma.BestImageURL(m.cfg.ServerURL, t.Image, t.Metadata)
	if imgURL == "" && t.Album != nil {
		imgURL = ma.BestImageURL(m.cfg.ServerURL, t.Album.Image, t.Album.Metadata)
	}
	cleanName, cleanArtist := ma.CleanTrackDisplay(t.DisplayName(), t.ArtistNames(), t.ProviderMappings)
	return store.Track{
		URI:       t.URI,
		ItemID:    t.ItemID,
		Provider:  t.Provider,
		Name:      cleanName,
		Artist:    cleanArtist,
		Album:     albumName,
		AlbumURI:  albumURI,
		DurationS: t.DurationSeconds(),
		ImageURL:  imgURL,
		Favorite:  t.Favorite,
	}
}

func (m *Manager) AlbumFromMA(a ma.AlbumItem) store.Album {
	return store.Album{
		URI:      a.URI,
		ItemID:   a.ItemID,
		Provider: a.Provider,
		Name:     ma.FixThaiMojibake(a.Name),
		Artist:   a.ArtistNames(),
		Year:     a.Year,
		ImageURL: ma.BestImageURL(m.cfg.ServerURL, a.Image, a.Metadata),
		Favorite: a.Favorite,
	}
}

func (m *Manager) ArtistFromMA(a ma.ArtistItem) store.Artist {
	return store.Artist{
		URI:      a.URI,
		ItemID:   a.ItemID,
		Provider: a.Provider,
		Name:     ma.FixThaiMojibake(a.Name),
		ImageURL: ma.BestImageURL(m.cfg.ServerURL, a.Image, a.Metadata),
		Favorite: a.Favorite,
	}
}

func (m *Manager) PlaylistFromMA(p ma.PlaylistItem) store.Playlist {
	return store.Playlist{
		URI:      p.URI,
		ItemID:   p.ItemID,
		Provider: p.Provider,
		Name:     ma.FixThaiMojibake(p.Name),
		Owner:    p.Owner,
		ImageURL: ma.BestImageURL(m.cfg.ServerURL, p.Image, p.Metadata),
		Favorite: p.Favorite,
	}
}

func (m *Manager) RadioFromMA(r ma.RadioItem) store.Radio {
	return store.Radio{
		URI:      r.URI,
		ItemID:   r.ItemID,
		Provider: r.Provider,
		Name:     ma.FixThaiMojibake(r.Name),
		ImageURL: ma.BestImageURL(m.cfg.ServerURL, r.Image, r.Metadata),
		Favorite: r.Favorite,
	}
}

func (m *Manager) PodcastFromMA(p ma.PodcastItem) store.Podcast {
	return store.Podcast{
		URI:           p.URI,
		ItemID:        p.ItemID,
		Provider:      p.Provider,
		Name:          ma.FixThaiMojibake(p.Name),
		Publisher:     ma.FixThaiMojibake(p.Publisher),
		TotalEpisodes: p.TotalEpisodes,
		ImageURL:      ma.BestImageURL(m.cfg.ServerURL, p.Image, p.Metadata),
		Favorite:      p.Favorite,
	}
}

func (m *Manager) PodcastEpisodeTrackFromMA(ep ma.PodcastEpisodeItem, podcastName, podcastURI, podcastImg string) store.Track {
	imgURL := ma.BestImageURL(m.cfg.ServerURL, ep.Image, ep.Metadata)
	if imgURL == "" {
		imgURL = podcastImg
	}
	return store.Track{
		URI:       ep.URI,
		ItemID:    ep.ItemID,
		Provider:  ep.Provider,
		Name:      ma.FixThaiMojibake(ep.Name),
		Artist:    podcastName,
		Album:     podcastName,
		AlbumURI:  podcastURI,
		DurationS: ep.DurationSeconds(),
		ImageURL:  imgURL,
		Favorite:  ep.Favorite,
	}
}

// SyncCatalog refreshes the catalog from MA using the configured SyncMode ("fast" or "full").
func (m *Manager) SyncCatalog(ctx context.Context, progress func(msg string)) error {
	return m.SyncCatalogWithMode(ctx, m.cfg.SyncMode, progress)
}

// SyncCatalogWithMode refreshes Music Assistant catalog items in either "fast" (diff) or "full" mode.
func (m *Manager) SyncCatalogWithMode(ctx context.Context, mode string, progress func(msg string)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !m.syncing.CompareAndSwap(false, true) {
		return nil
	}
	defer m.syncing.Store(false)

	full := mode == "full" || m.store.CountAllTracks() == 0
	effectiveMode := "fast"
	if full {
		effectiveMode = "full"
	}

	say := func(s string) {
		if progress != nil {
			progress(s)
		}
	}
	start := time.Now()
	warnCnt := 0
	logging.Info("SYNC", "starting catalog sync (mode=%s) from %s", effectiveMode, m.cfg.ServerURL)

	say("Syncing playlists...")
	pls, err := m.maClient.ListPlaylists(ctx, 200, 0, "", nil)
	if err != nil {
		logging.Error("SYNC", "ListPlaylists failed: %v", err)
		_ = m.store.AddSyncHistory("catalog", "Playlists failed: "+err.Error(), false)
		return err
	}
	storePls := make([]store.Playlist, 0, len(pls))
	for _, p := range pls {
		storePls = append(storePls, m.PlaylistFromMA(p))
	}
	_ = m.store.UpsertPlaylists(storePls)
	logging.Info("SYNC", "playlists fetched=%d", len(pls))
	for i, p := range pls {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if i < 50 {
			if !full {
				if existing, lerr := m.store.ListCollectionTracks(p.URI); lerr == nil && len(existing) > 0 {
					continue
				}
			}
			pts, perr := m.maClient.GetPlaylistTracks(ctx, p.ItemID, p.Provider)
			if perr != nil {
				warnCnt++
				logging.Warn("SYNC", "playlist_tracks(%s %q) failed: %v", p.ItemID, p.Name, perr)
				continue
			}
			trList := make([]store.Track, 0, len(pts))
			for _, t := range pts {
				trList = append(trList, m.TrackFromMA(t))
			}
			_ = m.store.SetCollectionTracks(p.URI, trList)
			logging.Debug("SYNC", "playlist %q (%s) -> %d track(s)", p.Name, p.URI, len(trList))
		}
	}

	var allAlbs []ma.AlbumItem
	var allArts []ma.ArtistItem
	if full {
		say("Syncing albums...")
		const albPage = 300
		for offset := 0; offset < 3000; offset += albPage {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			batch, aerr := m.maClient.ListAlbums(ctx, albPage, offset, "", nil)
			if aerr != nil {
				if offset == 0 {
					logging.Error("SYNC", "ListAlbums failed: %v", aerr)
					_ = m.store.AddSyncHistory("catalog", "Albums failed: "+aerr.Error(), false)
					return aerr
				}
				warnCnt++
				logging.Warn("SYNC", "ListAlbums offset=%d failed: %v", offset, aerr)
				break
			}
			allAlbs = append(allAlbs, batch...)
			if len(batch) < albPage {
				break
			}
		}
		storeAlbs := make([]store.Album, 0, len(allAlbs))
		for _, a := range allAlbs {
			storeAlbs = append(storeAlbs, m.AlbumFromMA(a))
		}
		_ = m.store.UpsertAlbums(storeAlbs)
		logging.Info("SYNC", "albums fetched=%d", len(allAlbs))

		say("Syncing artists...")
		const artPage = 300
		for offset := 0; offset < 3000; offset += artPage {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			batch, rerr := m.maClient.ListArtists(ctx, artPage, offset, "", nil)
			if rerr != nil {
				warnCnt++
				logging.Warn("SYNC", "ListArtists offset=%d failed: %v", offset, rerr)
				break
			}
			allArts = append(allArts, batch...)
			if len(batch) < artPage {
				break
			}
		}
		storeArts := make([]store.Artist, 0, len(allArts))
		for _, a := range allArts {
			storeArts = append(storeArts, m.ArtistFromMA(a))
		}
		_ = m.store.UpsertArtists(storeArts)
		logging.Info("SYNC", "artists fetched=%d", len(allArts))
	}

	radioCount := 0
	say("Syncing radio stations...")
	if radios, rerr := m.maClient.ListRadios(ctx, 200, 0); rerr != nil {
		warnCnt++
		logging.Warn("SYNC", "ListRadios failed: %v", rerr)
	} else {
		list := make([]store.Radio, 0, len(radios))
		for _, r := range radios {
			list = append(list, m.RadioFromMA(r))
		}
		_ = m.store.UpsertRadios(list)
		radioCount = len(radios)
		logging.Info("SYNC", "radios fetched=%d", radioCount)
	}

	podCount := 0
	say("Syncing podcasts...")
	if pods, perr := m.maClient.ListPodcasts(ctx, 200, 0); perr != nil {
		warnCnt++
		logging.Warn("SYNC", "ListPodcasts failed: %v", perr)
	} else {
		list := make([]store.Podcast, 0, len(pods))
		for _, p := range pods {
			list = append(list, m.PodcastFromMA(p))
		}
		_ = m.store.UpsertPodcasts(list)
		podCount = len(pods)
		logging.Info("SYNC", "podcasts fetched=%d", podCount)
	}

	say("Syncing favorite tracks...")
	favTrue := true
	if favTracks, ferr := m.maClient.ListTracks(ctx, 500, 0, "", &favTrue); ferr != nil {
		warnCnt++
		logging.Warn("SYNC", "ListTracks(favorite=true) failed: %v", ferr)
	} else {
		list := make([]store.Track, 0, len(favTracks))
		for _, t := range favTracks {
			list = append(list, m.TrackFromMA(t))
		}
		_ = m.store.UpsertTracks(list)
		logging.Info("SYNC", "favorite tracks fetched=%d", len(favTracks))
	}

	totalTracks := 0
	if full {
		const trPage = 500
		for offset := 0; offset < 5000; offset += trPage {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			say(fmt.Sprintf("Syncing library tracks (%d+)...", offset))
			libTracks, terr := m.maClient.ListTracks(ctx, trPage, offset, "", nil)
			if terr != nil {
				warnCnt++
				logging.Error("SYNC", "ListTracks offset=%d failed: %v", offset, terr)
				break
			}
			list := make([]store.Track, 0, len(libTracks))
			for _, t := range libTracks {
				list = append(list, m.TrackFromMA(t))
			}
			_ = m.store.UpsertTracks(list)
			totalTracks += len(libTracks)
			logging.Info("SYNC", "tracks batch offset=%d count=%d (total=%d)", offset, len(libTracks), totalTracks)
			if len(libTracks) < trPage {
				break
			}
		}
	} else {
		say("Fast syncing recent library tracks...")
		if libTracks, terr := m.maClient.ListTracks(ctx, 200, 0, "", nil); terr != nil {
			warnCnt++
			logging.Error("SYNC", "ListTracks(fast) failed: %v", terr)
		} else {
			list := make([]store.Track, 0, len(libTracks))
			for _, t := range libTracks {
				list = append(list, m.TrackFromMA(t))
			}
			_ = m.store.UpsertTracks(list)
			totalTracks = len(libTracks)
			logging.Info("SYNC", "tracks fast fetched=%d", totalTracks)
		}
	}

	say("Syncing recently played...")
	if recent, rerr := m.maClient.RecentlyPlayed(ctx, 30); rerr != nil {
		warnCnt++
		logging.Warn("SYNC", "RecentlyPlayed failed: %v", rerr)
	} else {
		list := make([]store.Track, 0, len(recent))
		for _, t := range recent {
			list = append(list, m.TrackFromMA(t))
		}
		_ = m.store.UpsertTracks(list)
		logging.Debug("SYNC", "recently played fetched=%d", len(recent))
	}

	if full {
		_, _ = m.ScanSDMusic()
	}

	summary := fmt.Sprintf("Synced (%s) %d tracks, %d playlists, %d albums, %d artists, %d radios, %d podcasts",
		effectiveMode, totalTracks, len(pls), len(allAlbs), len(allArts), radioCount, podCount)
	if warnCnt > 0 {
		summary += fmt.Sprintf(" (%d warn)", warnCnt)
	}
	logging.Info("SYNC", "%s in %dms", summary, time.Since(start).Milliseconds())
	_ = m.store.AddSyncHistory("catalog_"+effectiveMode, summary, warnCnt == 0)
	say(summary)
	return nil
}

// ToggleFavorite updates SQLite immediately (offline-safe) and sends to MA or queues in pending_ops.
func (m *Manager) ToggleFavorite(ctx context.Context, tr store.Track) (newFav bool, queued bool) {
	newFav = !tr.Favorite
	_ = m.store.SetTrackFavorite(tr.URI, newFav)
	if tr.Provider == "sd_local" {
		return newFav, false
	}
	if m.IsOnline() {
		var err error
		if newFav {
			err = m.maClient.AddFavorite(ctx, tr.URI)
		} else {
			err = m.maClient.RemoveFavorite(ctx, "track", tr.ItemID)
		}
		if err == nil {
			return newFav, false
		}
		logging.Warn("SYNC", "favorite sync failed, queueing: %v", err)
	}
	kind := "favorite_remove"
	if newFav {
		kind = "favorite_add"
	}
	payload, _ := json.Marshal(map[string]string{"item_id": tr.ItemID, "media_type": "track"})
	_ = m.store.EnqueuePendingOp(kind, tr.URI, string(payload))
	return newFav, true
}

// FlushPendingOps replays queued offline favorites & play history to Music Assistant.
func (m *Manager) FlushPendingOps(ctx context.Context) (flushed int, failed int) {
	if !m.IsOnline() {
		return 0, 0
	}
	ops, err := m.store.ListPendingOps()
	if err != nil || len(ops) == 0 {
		return 0, 0
	}
	for _, op := range ops {
		if ctx.Err() != nil {
			break
		}
		var err error
		switch op.Kind {
		case "favorite_add":
			err = m.maClient.AddFavorite(ctx, op.ItemURI)
		case "favorite_remove":
			var p map[string]string
			_ = json.Unmarshal([]byte(op.Payload), &p)
			err = m.maClient.RemoveFavorite(ctx, "track", p["item_id"])
		case "mark_played":
			err = m.maClient.MarkPlayed(ctx, op.ItemURI)
		}
		if err != nil {
			_ = m.store.MarkPendingOpError(op.ID, err.Error())
			failed++
			continue
		}
		_ = m.store.DeletePendingOp(op.ID)
		flushed++
	}
	if flushed > 0 {
		_ = m.store.AddSyncHistory("queue", fmt.Sprintf("Flushed %d offline action(s)", flushed), failed == 0)
	}
	return flushed, failed
}

// EnsureCover caches a remote image URL locally under cache/covers/ and returns the local path.
func (m *Manager) EnsureCover(ctx context.Context, imgURL string) (string, error) {
	if imgURL == "" {
		return "", fmt.Errorf("empty image url")
	}
	sum := sha1.Sum([]byte(imgURL))
	ext := ".jpg"
	clean := strings.ToLower(strings.Split(imgURL, "?")[0])
	switch {
	case strings.HasSuffix(clean, ".png"):
		ext = ".png"
	case strings.HasSuffix(clean, ".webp"):
		ext = ".webp"
	}
	dest := filepath.Join(m.cfg.CoversCacheDir(), hex.EncodeToString(sum[:12])+ext)
	if fi, err := os.Stat(dest); err == nil && fi.Size() > 0 {
		return dest, nil
	}
	if !m.IsOnline() {
		return "", fmt.Errorf("offline")
	}
	if err := m.maClient.DownloadImage(ctx, imgURL, dest); err != nil {
		logging.Warn("COVER", "EnsureCover failed for %s: %v", imgURL, err)
		return "", err
	}
	logging.Debug("COVER", "cached cover -> %s", filepath.Base(dest))
	return dest, nil
}

// --- Pin / Unpin & Cache Management ---

func (m *Manager) PinTrack(tr store.Track) error {
	if tr.URI == "" {
		return nil
	}
	_ = m.store.UpsertTracks([]store.Track{tr})
	if lt, err := m.store.GetLocalTrack(tr.URI); err == nil && lt != nil {
		return m.store.SetLocalTrackPinned(tr.URI, true)
	}
	return m.store.EnqueuePin(tr.URI)
}

func (m *Manager) UnpinTrack(uri string) error {
	_ = m.store.DeletePin(uri)
	lt, err := m.store.GetLocalTrack(uri)
	if err != nil || lt == nil {
		return err
	}
	if lt.Source == "sd_local" {
		return m.store.SetLocalTrackPinned(uri, false)
	}
	path, derr := m.store.DeleteLocalTrack(uri)
	if path != "" {
		_ = os.Remove(path)
	}
	logging.Info("PIN", "unpinned & removed offline cache for %s", uri)
	return derr
}

func (m *Manager) PinTracks(tracks []store.Track) int {
	n := 0
	for _, t := range tracks {
		if t.Provider == "sd_local" {
			continue
		}
		if err := m.PinTrack(t); err == nil {
			n++
		}
	}
	return n
}

func (m *Manager) ClearUnpinnedCache() (int, int64, error) {
	return m.store.EvictUnpinnedCache(1) // evict everything unpinned (keep 0 bytes would skip)
}

func (m *Manager) DeleteCachedTrack(uri string) error {
	path, err := m.store.DeleteLocalTrack(uri)
	if err != nil {
		return err
	}
	if path != "" {
		_ = os.Remove(path)
	}
	_ = m.store.DeletePin(uri)
	return nil
}

// StartPinWorker runs a background muted Sendspin session to capture uncached pinned tracks.
func (m *Manager) StartPinWorker(onUpdate func(msg string)) bool {
	if !m.pinRunning.CompareAndSwap(false, true) {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.pinMu.Lock()
	m.pinCancel = cancel
	m.pinProgress = "Starting pin sync..."
	m.pinMu.Unlock()

	setStatus := func(msg string) {
		m.pinMu.Lock()
		m.pinProgress = msg
		m.pinMu.Unlock()
		if onUpdate != nil {
			onUpdate(msg)
		}
	}

	go func() {
		defer func() {
			cancel()
			m.pinRunning.Store(false)
			m.pinMu.Lock()
			m.pinCancel = nil
			m.pinLive = PinLiveProgress{StatusText: m.pinProgress}
			m.pinMu.Unlock()
		}()

		for {
			if ctx.Err() != nil {
				setStatus("Pin sync cancelled")
				return
			}
			if !m.IsOnline() {
				setStatus("Waiting for network...")
				select {
				case <-ctx.Done():
					return
				case <-time.After(3 * time.Second):
				}
				continue
			}
			item, err := m.store.NextQueuedPin()
			if err != nil || item == nil {
				setStatus("All pinned tracks synced")
				return
			}
			tr, _ := m.store.GetTrack(item.TrackURI)
			if tr == nil {
				_ = m.store.SetPinStatus(item.TrackURI, "error", "track metadata missing")
				continue
			}
			if lt, _ := m.store.GetLocalTrack(item.TrackURI); lt != nil {
				_ = m.store.SetLocalTrackPinned(item.TrackURI, true)
				_ = m.store.SetPinStatus(item.TrackURI, "done", "")
				continue
			}
			_ = m.store.SetPinStatus(item.TrackURI, "caching", "")
			m.pinMu.Lock()
			m.pinLive = PinLiveProgress{
				Running:     true,
				CurrentURI:  tr.URI,
				CurrentName: tr.Name,
				DurationS:   tr.DurationS,
				StatusText:  "Caching: " + tr.Name,
			}
			m.pinMu.Unlock()
			setStatus("Caching: " + tr.Name)
			if err := m.captureTrackSilent(ctx, *tr, onUpdate); err != nil {
				if ctx.Err() != nil {
					_ = m.store.SetPinStatus(item.TrackURI, "queued", "")
					setStatus("Pin sync paused")
					return
				}
				_ = m.store.SetPinStatus(item.TrackURI, "error", err.Error())
				_ = m.store.AddSyncHistory("pin", "Failed "+tr.Name+": "+err.Error(), false)
				continue
			}
			_ = m.store.SetPinStatus(item.TrackURI, "done", "")
			_ = m.store.AddSyncHistory("pin", "Cached "+tr.Name, true)
		}
	}()
	return true
}

func (m *Manager) StopPinWorker() {
	m.pinMu.Lock()
	c := m.pinCancel
	m.pinMu.Unlock()
	if c != nil {
		c()
	}
}

func (m *Manager) captureTrackSilent(ctx context.Context, tr store.Track, onUpdate func(string)) error {
	// Derive a dedicated Sendspin client identity for silent background capture so it
	// doesn't collide with the main foreground player queue.
	priv, pub, err := config.GenerateIdentity()
	if err != nil {
		return err
	}
	psk, err := m.cfg.PairingPSKBytes()
	if err != nil {
		return err
	}
	privBytes, pubBytes, _ := decodePair(priv, pub)
	var teeMu sync.Mutex
	var tee *audio.CacheTee
	var lastEmit time.Time
	doneCh := make(chan error, 1)
	readyCh := make(chan struct{}, 1)

	cli := sendspin.NewClient(sendspin.Config{
		ServerURL:    m.cfg.ServerURL,
		Token:        m.cfg.Token,
		SkipTLS:      m.cfg.InsecureSkipVerify,
		ClientID:     pub,
		IdentityPriv: privBytes,
		IdentityPub:  pubBytes,
		PairingPSK:   psk,
		LongTermPSKs: m.cfg.LongTermPSKs,
		Name:         m.cfg.DeviceName + " (Sync)",
		Quality:      m.cfg.StreamQuality,
		Volume:       0,
		Muted:        true,
		Callbacks: sendspin.Callbacks{
			OnConnected: func(_ bool, _ string) {
				select {
				case readyCh <- struct{}{}:
				default:
				}
			},
			OnStreamStart: func(f sendspin.AudioFormat) {
				if f.Codec != "opus" && f.Codec != "flac" {
					return
				}
				t, err := audio.NewCacheTeeWithDuration(m.cfg.TracksCacheDir(), tr.URI, f.Codec, f.SampleRate, f.Channels, f.CodecHeader, tr.DurationS)
				if err != nil {
					select {
					case doneCh <- err:
					default:
					}
					return
				}
				teeMu.Lock()
				if tee != nil {
					tee.Abort()
				}
				tee = t
				teeMu.Unlock()
			},
			OnAudioChunk: func(ch sendspin.AudioChunk) {
				teeMu.Lock()
				t := tee
				if t != nil {
					_ = t.WriteChunk(ch.Data)
				}
				teeMu.Unlock()
				if t != nil && time.Since(lastEmit) >= 250*time.Millisecond {
					lastEmit = time.Now()
					b, sec, pct := t.Progress()
					m.pinMu.Lock()
					m.pinLive.BytesDone = b
					m.pinLive.CapturedSec = sec
					m.pinLive.Percent = pct
					m.pinLive.StatusText = fmt.Sprintf("Caching %s (%d%%)", tr.Name, pct)
					m.pinMu.Unlock()
					if onUpdate != nil {
						onUpdate(fmt.Sprintf("Caching %s (%d%%)", tr.Name, pct))
					}
				}
			},
			OnStreamEnd: func() {
				teeMu.Lock()
				t := tee
				tee = nil
				teeMu.Unlock()
				if t == nil {
					return
				}
				path, sz, ok, err := t.Finalize()
				if err != nil || !ok {
					select {
					case doneCh <- fmt.Errorf("incomplete capture: %v", err):
					default:
					}
					return
				}
				_ = m.store.UpsertLocalTrack(store.LocalTrack{
					URI:        tr.URI,
					FilePath:   path,
					Codec:      t.Codec(),
					SampleRate: audio.OutputSampleRate,
					Channels:   audio.OutputChannels,
					SizeBytes:  sz,
					Source:     "ma_cache",
					Pinned:     true,
				})
				select {
				case doneCh <- nil:
				default:
				}
			},
			OnDisconnected: func(err error) {
				teeMu.Lock()
				if tee != nil {
					tee.Abort()
					tee = nil
				}
				teeMu.Unlock()
				if err != nil {
					select {
					case doneCh <- err:
					default:
					}
				}
			},
		},
	})
	defer cli.Close()

	if err := cli.Connect(ctx); err != nil {
		return err
	}
	select {
	case <-readyCh:
	case <-time.After(10 * time.Second):
		return fmt.Errorf("pin worker connect timeout")
	case <-ctx.Done():
		return ctx.Err()
	}
	wctx, wcancel := context.WithTimeout(ctx, 8*time.Second)
	_ = cli.WaitReady(wctx)
	wcancel()

	syncName := m.cfg.DeviceName + " (Sync)"
	queueID := ""
	for attempt := 0; attempt < 6; attempt++ {
		if pid, perr := m.maClient.ResolveSendspinPlayerID(ctx, pub, syncName); perr == nil && pid != "" {
			queueID = pid
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	if queueID == "" {
		return fmt.Errorf("pin worker player not registered on server")
	}
	_ = m.maClient.SetDontStopTheMusic(ctx, queueID, false)
	logging.Info("PIN", "capturing %q via queue_id=%s", tr.Name, queueID)

	if err := m.maClient.PlayMedia(ctx, queueID, tr.URI, "replace"); err != nil {
		return err
	}

	timeout := time.Duration(tr.DurationS+120) * time.Second
	if tr.DurationS <= 0 {
		timeout = 12 * time.Minute
	}
	select {
	case err := <-doneCh:
		return err
	case <-time.After(timeout):
		return fmt.Errorf("capture timed out")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func decodePair(privB64, pubB64 string) ([]byte, []byte, error) {
	cfg := config.Config{IdentityPrivKey: privB64, ClientID: pubB64}
	return cfg.IdentityKeyBytes()
}

func (m *Manager) ScanSDMusic() (int, error) {
	return ScanLocalMusic(m.store, m.cfg.MusicDir)
}
