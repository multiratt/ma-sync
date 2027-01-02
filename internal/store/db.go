package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store persists the offline Music Assistant catalog, local cached & SD card tracks,
// pin queue, offline pending operations, and playback/sync history.
type Store struct {
	db *sql.DB
}

type Track struct {
	URI        string `json:"uri"`
	ItemID     string `json:"item_id"`
	Provider   string `json:"provider"`
	Name       string `json:"name"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	AlbumURI   string `json:"album_uri"`
	DurationS  int    `json:"duration_s"`
	ImageURL   string `json:"image_url"`
	LocalCover string `json:"local_cover"`
	Favorite   bool   `json:"favorite"`
	UpdatedAt  string `json:"updated_at"`

	// Joined from local_tracks / pin_queue
	IsLocal     bool   `json:"is_local,omitempty"`
	LocalPath   string `json:"local_path,omitempty"`
	LocalCodec  string `json:"local_codec,omitempty"`
	LocalSource string `json:"local_source,omitempty"` // "ma_cache" | "sd_local"
	FileSize    int64  `json:"file_size,omitempty"`
	Pinned      bool   `json:"pinned,omitempty"`
	PinStatus   string `json:"pin_status,omitempty"` // "" | "queued" | "caching" | "done" | "error"
}

type Album struct {
	URI        string `json:"uri"`
	ItemID     string `json:"item_id"`
	Provider   string `json:"provider"`
	Name       string `json:"name"`
	Artist     string `json:"artist"`
	Year       int    `json:"year"`
	ImageURL   string `json:"image_url"`
	LocalCover string `json:"local_cover"`
	Favorite   bool   `json:"favorite"`
	TrackCount int    `json:"track_count"`
	UpdatedAt  string `json:"updated_at"`
}

type Artist struct {
	URI        string `json:"uri"`
	ItemID     string `json:"item_id"`
	Provider   string `json:"provider"`
	Name       string `json:"name"`
	ImageURL   string `json:"image_url"`
	LocalCover string `json:"local_cover"`
	Favorite   bool   `json:"favorite"`
	UpdatedAt  string `json:"updated_at"`
}

type Playlist struct {
	URI        string `json:"uri"`
	ItemID     string `json:"item_id"`
	Provider   string `json:"provider"`
	Name       string `json:"name"`
	Owner      string `json:"owner"`
	ImageURL   string `json:"image_url"`
	LocalCover string `json:"local_cover"`
	Favorite   bool   `json:"favorite"`
	TrackCount int    `json:"track_count"`
	UpdatedAt  string `json:"updated_at"`
}

type Radio struct {
	URI        string `json:"uri"`
	ItemID     string `json:"item_id"`
	Provider   string `json:"provider"`
	Name       string `json:"name"`
	ImageURL   string `json:"image_url"`
	LocalCover string `json:"local_cover"`
	Favorite   bool   `json:"favorite"`
	UpdatedAt  string `json:"updated_at"`
}

type Podcast struct {
	URI           string `json:"uri"`
	ItemID        string `json:"item_id"`
	Provider      string `json:"provider"`
	Name          string `json:"name"`
	Publisher     string `json:"publisher"`
	TotalEpisodes int    `json:"total_episodes"`
	ImageURL      string `json:"image_url"`
	LocalCover    string `json:"local_cover"`
	Favorite      bool   `json:"favorite"`
	UpdatedAt     string `json:"updated_at"`
}

type LocalTrack struct {
	URI          string
	FilePath     string
	Codec        string // "opus" | "flac" | "mp3" | "vorbis" | "wav" | "m4a"
	BitrateKbps  int
	SampleRate   int
	Channels     int
	SizeBytes    int64
	Source       string // "ma_cache" | "sd_local"
	Pinned       bool
	CachedAt     string
	LastPlayedAt string
}

type PinQueueItem struct {
	TrackURI  string
	Status    string // "queued" | "caching" | "done" | "error"
	Attempts  int
	LastError string
	CreatedAt string
	UpdatedAt string
}

type PinQueueEntry struct {
	TrackURI  string
	Name      string
	Artist    string
	DurationS int
	Status    string // "caching" | "queued" | "error" | "done"
	Attempts  int
	LastError string
	SizeBytes int64
	IsLocal   bool
	Codec     string
}

type PendingOp struct {
	ID        int64
	Kind      string // "favorite_add" | "favorite_remove" | "mark_played"
	ItemURI   string
	Payload   string
	CreatedAt string
	Attempts  int
	LastError string
}

type PlayHistoryEntry struct {
	ID       int64
	TrackURI string
	Title    string
	Artist   string
	PlayedAt string
	Source   string // "cloud" | "offline" | "sd_local"
}

type SyncHistoryEntry struct {
	ID     int64
	TS     string
	Kind   string
	Detail string
	OK     bool
}

type CacheStats struct {
	CacheTrackCount int
	CacheBytes      int64
	PinnedCount     int
	PinnedBytes     int64
	SDLocalCount    int
	SDLocalBytes    int64
	PinQueuedCount  int
	PendingOpsCount int
}

// Open opens (and migrates) the SQLite database safely for ROCKNIX exFAT SD cards.
func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir db dir: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	// Single connection keeps SQLite safe and lock-free on exFAT SD cards.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	// CRITICAL: Never use WAL mode on ROCKNIX exFAT SD cards.
	pragmas := []string{
		"PRAGMA journal_mode=DELETE;",
		"PRAGMA synchronous=FULL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("exec %s: %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func nowISO() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS tracks (
	uri TEXT PRIMARY KEY,
	item_id TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	artist TEXT NOT NULL DEFAULT '',
	album TEXT NOT NULL DEFAULT '',
	album_uri TEXT NOT NULL DEFAULT '',
	duration_s INTEGER NOT NULL DEFAULT 0,
	image_url TEXT NOT NULL DEFAULT '',
	local_cover TEXT NOT NULL DEFAULT '',
	favorite INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_tracks_name ON tracks(name);
CREATE INDEX IF NOT EXISTS idx_tracks_artist ON tracks(artist);
CREATE INDEX IF NOT EXISTS idx_tracks_album_uri ON tracks(album_uri);

CREATE TABLE IF NOT EXISTS albums (
	uri TEXT PRIMARY KEY,
	item_id TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	artist TEXT NOT NULL DEFAULT '',
	year INTEGER NOT NULL DEFAULT 0,
	image_url TEXT NOT NULL DEFAULT '',
	local_cover TEXT NOT NULL DEFAULT '',
	favorite INTEGER NOT NULL DEFAULT 0,
	track_count INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_albums_name ON albums(name);

CREATE TABLE IF NOT EXISTS artists (
	uri TEXT PRIMARY KEY,
	item_id TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	image_url TEXT NOT NULL DEFAULT '',
	local_cover TEXT NOT NULL DEFAULT '',
	favorite INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_artists_name ON artists(name);

CREATE TABLE IF NOT EXISTS playlists (
	uri TEXT PRIMARY KEY,
	item_id TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	owner TEXT NOT NULL DEFAULT '',
	image_url TEXT NOT NULL DEFAULT '',
	local_cover TEXT NOT NULL DEFAULT '',
	favorite INTEGER NOT NULL DEFAULT 0,
	track_count INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_playlists_name ON playlists(name);

CREATE TABLE IF NOT EXISTS radios (
	uri TEXT PRIMARY KEY,
	item_id TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	image_url TEXT NOT NULL DEFAULT '',
	local_cover TEXT NOT NULL DEFAULT '',
	favorite INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_radios_name ON radios(name);

CREATE TABLE IF NOT EXISTS podcasts (
	uri TEXT PRIMARY KEY,
	item_id TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	publisher TEXT NOT NULL DEFAULT '',
	total_episodes INTEGER NOT NULL DEFAULT 0,
	image_url TEXT NOT NULL DEFAULT '',
	local_cover TEXT NOT NULL DEFAULT '',
	favorite INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_podcasts_name ON podcasts(name);

CREATE TABLE IF NOT EXISTS collection_tracks (
	collection_uri TEXT NOT NULL,
	track_uri TEXT NOT NULL,
	position INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (collection_uri, position)
);
CREATE INDEX IF NOT EXISTS idx_ct_collection ON collection_tracks(collection_uri);
CREATE INDEX IF NOT EXISTS idx_ct_track ON collection_tracks(track_uri);

CREATE TABLE IF NOT EXISTS local_tracks (
	uri TEXT PRIMARY KEY,
	file_path TEXT NOT NULL,
	codec TEXT NOT NULL,
	bitrate_kbps INTEGER NOT NULL DEFAULT 0,
	sample_rate INTEGER NOT NULL DEFAULT 48000,
	channels INTEGER NOT NULL DEFAULT 2,
	size_bytes INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT 'ma_cache',
	pinned INTEGER NOT NULL DEFAULT 0,
	cached_at TEXT NOT NULL,
	last_played_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_local_source ON local_tracks(source, pinned, last_played_at);

CREATE TABLE IF NOT EXISTS pin_queue (
	track_uri TEXT PRIMARY KEY,
	status TEXT NOT NULL DEFAULT 'queued',
	attempts INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS pending_ops (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	kind TEXT NOT NULL,
	item_uri TEXT NOT NULL,
	payload TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS play_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	track_uri TEXT NOT NULL,
	title TEXT NOT NULL,
	artist TEXT NOT NULL DEFAULT '',
	played_at TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT 'cloud'
);

CREATE TABLE IF NOT EXISTS sync_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	kind TEXT NOT NULL,
	detail TEXT NOT NULL,
	ok INTEGER NOT NULL DEFAULT 1
);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("migrate sqlite schema: %w", err)
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// --- Tracks ---

func (s *Store) UpsertTracks(tracks []Track) error {
	if len(tracks) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
INSERT INTO tracks (
	uri, item_id, provider, name, artist, album, album_uri,
	duration_s, image_url, local_cover, favorite, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(uri) DO UPDATE SET
	item_id=excluded.item_id,
	provider=excluded.provider,
	name=excluded.name,
	artist=excluded.artist,
	album=excluded.album,
	album_uri=CASE WHEN excluded.album_uri != '' THEN excluded.album_uri ELSE tracks.album_uri END,
	duration_s=CASE WHEN excluded.duration_s > 0 THEN excluded.duration_s ELSE tracks.duration_s END,
	image_url=CASE WHEN excluded.image_url != '' THEN excluded.image_url ELSE tracks.image_url END,
	local_cover=CASE
		WHEN excluded.local_cover != '' THEN excluded.local_cover
		WHEN excluded.image_url != '' AND excluded.image_url != tracks.image_url THEN ''
		ELSE tracks.local_cover
	END,
	favorite=excluded.favorite,
	updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := nowISO()
	for _, t := range tracks {
		if t.URI == "" {
			continue
		}
		upd := t.UpdatedAt
		if upd == "" {
			upd = now
		}
		if _, err := stmt.Exec(
			t.URI, t.ItemID, t.Provider, t.Name, t.Artist, t.Album, t.AlbumURI,
			t.DurationS, t.ImageURL, t.LocalCover, boolInt(t.Favorite), upd,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const trackSelectCols = `
SELECT t.uri, t.item_id, t.provider, t.name, t.artist, t.album, t.album_uri,
       t.duration_s, t.image_url, t.local_cover, t.favorite, t.updated_at,
       lt.uri IS NOT NULL,
       COALESCE(lt.file_path, ''),
       COALESCE(lt.codec, ''),
       COALESCE(lt.source, ''),
       COALESCE(lt.size_bytes, 0),
       COALESCE(lt.pinned, 0),
       COALESCE(pq.status, '')
FROM tracks t
LEFT JOIN local_tracks lt ON lt.uri = t.uri
LEFT JOIN pin_queue pq ON pq.track_uri = t.uri
`

func scanTrack(row interface{ Scan(...any) error }) (Track, error) {
	var t Track
	var fav, isLocal, pinned int
	err := row.Scan(
		&t.URI, &t.ItemID, &t.Provider, &t.Name, &t.Artist, &t.Album, &t.AlbumURI,
		&t.DurationS, &t.ImageURL, &t.LocalCover, &fav, &t.UpdatedAt,
		&isLocal, &t.LocalPath, &t.LocalCodec, &t.LocalSource, &t.FileSize, &pinned, &t.PinStatus,
	)
	t.Favorite = fav != 0
	t.IsLocal = isLocal != 0
	t.Pinned = pinned != 0
	return t, err
}

func (s *Store) GetTrack(uri string) (*Track, error) {
	row := s.db.QueryRow(trackSelectCols+`WHERE t.uri = ?`, uri)
	t, err := scanTrack(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) ListTracks(search string, favOnly, localOnly bool, sourceFilter string, limit, offset int) ([]Track, error) {
	var clauses []string
	var args []any
	if favOnly {
		clauses = append(clauses, "t.favorite = 1")
	}
	if localOnly {
		clauses = append(clauses, "lt.uri IS NOT NULL")
	}
	if sourceFilter != "" {
		clauses = append(clauses, "lt.source = ?")
		args = append(args, sourceFilter)
	}
	if q := strings.TrimSpace(search); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		clauses = append(clauses, "(LOWER(t.name) LIKE ? OR LOWER(t.artist) LIKE ? OR LOWER(t.album) LIKE ?)")
		args = append(args, like, like, like)
	}
	q := trackSelectCols
	if len(clauses) > 0 {
		q += "WHERE " + strings.Join(clauses, " AND ") + "\n"
	}
	q += "ORDER BY LOWER(t.name) ASC"
	if limit > 0 {
		q += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Track
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SetTrackFavorite(uri string, fav bool) error {
	_, err := s.db.Exec(`UPDATE tracks SET favorite = ?, updated_at = ? WHERE uri = ?`, boolInt(fav), nowISO(), uri)
	return err
}

func (s *Store) SetTrackLocalCover(uri, path string) error {
	_, err := s.db.Exec(`UPDATE tracks SET local_cover = ? WHERE uri = ?`, path, uri)
	return err
}

func (s *Store) CountAllTracks() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM tracks t LEFT JOIN local_tracks lt ON lt.uri = t.uri WHERE t.provider = 'library' OR lt.uri IS NOT NULL`).Scan(&n)
	return n
}

// ListLibraryTracks returns main library tracks (provider='library') plus any local/cached tracks,
// hiding dangling playlist entries from removed providers (e.g. unavailable filesystem_local providers).
func (s *Store) ListLibraryTracks(search string, limit, offset int) ([]Track, error) {
	var clauses = []string{"(t.provider = 'library' OR lt.uri IS NOT NULL)"}
	var args []any
	if q := strings.TrimSpace(search); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		clauses = append(clauses, "(LOWER(t.name) LIKE ? OR LOWER(t.artist) LIKE ? OR LOWER(t.album) LIKE ?)")
		args = append(args, like, like, like)
	}
	q := trackSelectCols + "WHERE " + strings.Join(clauses, " AND ") + "\nORDER BY LOWER(t.name) ASC"
	if limit > 0 {
		q += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Track
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// --- Albums ---

func (s *Store) UpsertAlbums(albums []Album) error {
	if len(albums) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`
INSERT INTO albums (uri, item_id, provider, name, artist, year, image_url, local_cover, favorite, track_count, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(uri) DO UPDATE SET
	item_id=excluded.item_id,
	provider=excluded.provider,
	name=excluded.name,
	artist=excluded.artist,
	year=CASE WHEN excluded.year > 0 THEN excluded.year ELSE albums.year END,
	image_url=CASE WHEN excluded.image_url != '' THEN excluded.image_url ELSE albums.image_url END,
	local_cover=CASE
		WHEN excluded.local_cover != '' THEN excluded.local_cover
		WHEN excluded.image_url != '' AND excluded.image_url != albums.image_url THEN ''
		ELSE albums.local_cover
	END,
	favorite=excluded.favorite,
	track_count=CASE WHEN excluded.track_count > 0 THEN excluded.track_count ELSE albums.track_count END,
	updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := nowISO()
	for _, a := range albums {
		if a.URI == "" {
			continue
		}
		upd := a.UpdatedAt
		if upd == "" {
			upd = now
		}
		if _, err := stmt.Exec(a.URI, a.ItemID, a.Provider, a.Name, a.Artist, a.Year, a.ImageURL, a.LocalCover, boolInt(a.Favorite), a.TrackCount, upd); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListAlbums(search string, favOnly bool, limit, offset int) ([]Album, error) {
	var clauses []string
	var args []any
	if favOnly {
		clauses = append(clauses, "favorite = 1")
	}
	if q := strings.TrimSpace(search); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		clauses = append(clauses, "(LOWER(name) LIKE ? OR LOWER(artist) LIKE ?)")
		args = append(args, like, like)
	}
	q := `SELECT uri, item_id, provider, name, artist, year, image_url, local_cover, favorite, track_count, updated_at FROM albums`
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
	q += " ORDER BY LOWER(name) ASC"
	if limit > 0 {
		q += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Album
	for rows.Next() {
		var a Album
		var fav int
		if err := rows.Scan(&a.URI, &a.ItemID, &a.Provider, &a.Name, &a.Artist, &a.Year, &a.ImageURL, &a.LocalCover, &fav, &a.TrackCount, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.Favorite = fav != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) SetAlbumLocalCover(uri, path string) error {
	_, err := s.db.Exec(`UPDATE albums SET local_cover = ? WHERE uri = ?`, path, uri)
	return err
}

// --- Artists ---

func (s *Store) UpsertArtists(artists []Artist) error {
	if len(artists) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`
INSERT INTO artists (uri, item_id, provider, name, image_url, local_cover, favorite, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(uri) DO UPDATE SET
	item_id=excluded.item_id,
	provider=excluded.provider,
	name=excluded.name,
	image_url=CASE WHEN excluded.image_url != '' THEN excluded.image_url ELSE artists.image_url END,
	local_cover=CASE
		WHEN excluded.local_cover != '' THEN excluded.local_cover
		WHEN excluded.image_url != '' AND excluded.image_url != artists.image_url THEN ''
		ELSE artists.local_cover
	END,
	favorite=excluded.favorite,
	updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := nowISO()
	for _, a := range artists {
		if a.URI == "" {
			continue
		}
		upd := a.UpdatedAt
		if upd == "" {
			upd = now
		}
		if _, err := stmt.Exec(a.URI, a.ItemID, a.Provider, a.Name, a.ImageURL, a.LocalCover, boolInt(a.Favorite), upd); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListArtists(search string, favOnly bool, limit, offset int) ([]Artist, error) {
	var clauses []string
	var args []any
	if favOnly {
		clauses = append(clauses, "favorite = 1")
	}
	if q := strings.TrimSpace(search); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		clauses = append(clauses, "LOWER(name) LIKE ?")
		args = append(args, like)
	}
	q := `SELECT uri, item_id, provider, name, image_url, local_cover, favorite, updated_at FROM artists`
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
	q += " ORDER BY LOWER(name) ASC"
	if limit > 0 {
		q += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artist
	for rows.Next() {
		var a Artist
		var fav int
		if err := rows.Scan(&a.URI, &a.ItemID, &a.Provider, &a.Name, &a.ImageURL, &a.LocalCover, &fav, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.Favorite = fav != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) SetArtistLocalCover(uri, path string) error {
	_, err := s.db.Exec(`UPDATE artists SET local_cover = ? WHERE uri = ?`, path, uri)
	return err
}

// --- Playlists ---

func (s *Store) UpsertPlaylists(playlists []Playlist) error {
	if len(playlists) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`
INSERT INTO playlists (uri, item_id, provider, name, owner, image_url, local_cover, favorite, track_count, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(uri) DO UPDATE SET
	item_id=excluded.item_id,
	provider=excluded.provider,
	name=excluded.name,
	owner=excluded.owner,
	image_url=CASE WHEN excluded.image_url != '' THEN excluded.image_url ELSE playlists.image_url END,
	local_cover=CASE
		WHEN excluded.local_cover != '' THEN excluded.local_cover
		WHEN excluded.image_url != '' AND excluded.image_url != playlists.image_url THEN ''
		ELSE playlists.local_cover
	END,
	favorite=excluded.favorite,
	track_count=CASE WHEN excluded.track_count > 0 THEN excluded.track_count ELSE playlists.track_count END,
	updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := nowISO()
	for _, p := range playlists {
		if p.URI == "" {
			continue
		}
		upd := p.UpdatedAt
		if upd == "" {
			upd = now
		}
		if _, err := stmt.Exec(p.URI, p.ItemID, p.Provider, p.Name, p.Owner, p.ImageURL, p.LocalCover, boolInt(p.Favorite), p.TrackCount, upd); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListPlaylists(search string, favOnly bool, limit, offset int) ([]Playlist, error) {
	var clauses []string
	var args []any
	if favOnly {
		clauses = append(clauses, "favorite = 1")
	}
	if q := strings.TrimSpace(search); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		clauses = append(clauses, "(LOWER(name) LIKE ? OR LOWER(owner) LIKE ?)")
		args = append(args, like, like)
	}
	q := `SELECT uri, item_id, provider, name, owner, image_url, local_cover, favorite, track_count, updated_at FROM playlists`
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
	q += " ORDER BY LOWER(name) ASC"
	if limit > 0 {
		q += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Playlist
	for rows.Next() {
		var p Playlist
		var fav int
		if err := rows.Scan(&p.URI, &p.ItemID, &p.Provider, &p.Name, &p.Owner, &p.ImageURL, &p.LocalCover, &fav, &p.TrackCount, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Favorite = fav != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) SetPlaylistLocalCover(uri, path string) error {
	_, err := s.db.Exec(`UPDATE playlists SET local_cover = ? WHERE uri = ?`, path, uri)
	return err
}

// --- Collection tracks (albums / playlists / artist top tracks) ---

func (s *Store) SetCollectionTracks(collectionURI string, tracks []Track) error {
	if err := s.UpsertTracks(tracks); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM collection_tracks WHERE collection_uri = ?`, collectionURI); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO collection_tracks (collection_uri, track_uri, position) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, t := range tracks {
		if t.URI == "" {
			continue
		}
		if _, err := stmt.Exec(collectionURI, t.URI, i); err != nil {
			return err
		}
	}
	// Update cached track_count on album/playlist if present.
	_, _ = tx.Exec(`UPDATE albums SET track_count = ? WHERE uri = ?`, len(tracks), collectionURI)
	_, _ = tx.Exec(`UPDATE playlists SET track_count = ? WHERE uri = ?`, len(tracks), collectionURI)
	return tx.Commit()
}

func (s *Store) ListCollectionTracks(collectionURI string) ([]Track, error) {
	q := trackSelectCols + `
JOIN collection_tracks ct ON ct.track_uri = t.uri
WHERE ct.collection_uri = ?
ORDER BY ct.position ASC`
	rows, err := s.db.Query(q, collectionURI)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Track
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// --- Local tracks (cache & SD card) ---

func (s *Store) UpsertLocalTrack(lt LocalTrack) error {
	if lt.CachedAt == "" {
		lt.CachedAt = nowISO()
	}
	if lt.LastPlayedAt == "" {
		lt.LastPlayedAt = lt.CachedAt
	}
	if lt.Source == "" {
		lt.Source = "ma_cache"
	}
	_, err := s.db.Exec(`
INSERT INTO local_tracks (uri, file_path, codec, bitrate_kbps, sample_rate, channels, size_bytes, source, pinned, cached_at, last_played_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(uri) DO UPDATE SET
	file_path=excluded.file_path,
	codec=excluded.codec,
	bitrate_kbps=excluded.bitrate_kbps,
	sample_rate=excluded.sample_rate,
	channels=excluded.channels,
	size_bytes=excluded.size_bytes,
	source=excluded.source,
	pinned=CASE WHEN excluded.pinned = 1 THEN 1 ELSE local_tracks.pinned END,
	cached_at=excluded.cached_at,
	last_played_at=excluded.last_played_at`,
		lt.URI, lt.FilePath, lt.Codec, lt.BitrateKbps, lt.SampleRate, lt.Channels,
		lt.SizeBytes, lt.Source, boolInt(lt.Pinned), lt.CachedAt, lt.LastPlayedAt,
	)
	return err
}

func (s *Store) GetLocalTrack(uri string) (*LocalTrack, error) {
	var lt LocalTrack
	var pinned int
	err := s.db.QueryRow(`
SELECT uri, file_path, codec, bitrate_kbps, sample_rate, channels, size_bytes, source, pinned, cached_at, last_played_at
FROM local_tracks WHERE uri = ?`, uri).Scan(
		&lt.URI, &lt.FilePath, &lt.Codec, &lt.BitrateKbps, &lt.SampleRate, &lt.Channels,
		&lt.SizeBytes, &lt.Source, &pinned, &lt.CachedAt, &lt.LastPlayedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lt.Pinned = pinned != 0
	return &lt, nil
}

func (s *Store) SetLocalTrackPinned(uri string, pinned bool) error {
	_, err := s.db.Exec(`UPDATE local_tracks SET pinned = ? WHERE uri = ?`, boolInt(pinned), uri)
	return err
}

func (s *Store) TouchLocalTrackPlayed(uri string) error {
	_, err := s.db.Exec(`UPDATE local_tracks SET last_played_at = ? WHERE uri = ?`, nowISO(), uri)
	return err
}

func (s *Store) DeleteLocalTrack(uri string) (string, error) {
	lt, err := s.GetLocalTrack(uri)
	if err != nil || lt == nil {
		return "", err
	}
	if _, err := s.db.Exec(`DELETE FROM local_tracks WHERE uri = ?`, uri); err != nil {
		return "", err
	}
	return lt.FilePath, nil
}

// DeleteSDTrack removes a deleted SD card track entry from both local_tracks and tracks tables.
func (s *Store) DeleteSDTrack(uri string) error {
	if _, err := s.db.Exec(`DELETE FROM local_tracks WHERE uri = ? AND source = 'sd_local'`, uri); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM tracks WHERE uri = ? AND provider = 'sd_local'`, uri)
	return err
}

func (s *Store) ListLocalTracksBySource(source string) ([]LocalTrack, error) {
	rows, err := s.db.Query(`
SELECT uri, file_path, codec, bitrate_kbps, sample_rate, channels, size_bytes, source, pinned, cached_at, last_played_at
FROM local_tracks WHERE source = ? ORDER BY last_played_at ASC`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LocalTrack
	for rows.Next() {
		var lt LocalTrack
		var pinned int
		if err := rows.Scan(
			&lt.URI, &lt.FilePath, &lt.Codec, &lt.BitrateKbps, &lt.SampleRate, &lt.Channels,
			&lt.SizeBytes, &lt.Source, &pinned, &lt.CachedAt, &lt.LastPlayedAt,
		); err != nil {
			return nil, err
		}
		lt.Pinned = pinned != 0
		out = append(out, lt)
	}
	return out, rows.Err()
}

// EvictUnpinnedCache removes oldest unpinned ma_cache entries (and files on disk)
// until total ma_cache bytes <= maxBytes. Never touches pinned=1 or sd_local tracks.
func (s *Store) EvictUnpinnedCache(maxBytes int64) (evictedCount int, freedBytes int64, err error) {
	if maxBytes <= 0 {
		return 0, 0, nil
	}
	var totalBytes int64
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0) FROM local_tracks WHERE source = 'ma_cache'`).Scan(&totalBytes); err != nil {
		return 0, 0, err
	}
	if totalBytes <= maxBytes {
		return 0, 0, nil
	}
	rows, err := s.db.Query(`
SELECT uri, file_path, size_bytes FROM local_tracks
WHERE source = 'ma_cache' AND pinned = 0
ORDER BY last_played_at ASC, cached_at ASC`)
	if err != nil {
		return 0, 0, err
	}
	type candidate struct {
		uri  string
		path string
		size int64
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.uri, &c.path, &c.size); err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		cands = append(cands, c)
	}
	_ = rows.Close()

	for _, c := range cands {
		if totalBytes <= maxBytes {
			break
		}
		if c.path != "" {
			_ = os.Remove(c.path)
		}
		if _, derr := s.db.Exec(`DELETE FROM local_tracks WHERE uri = ?`, c.uri); derr == nil {
			totalBytes -= c.size
			freedBytes += c.size
			evictedCount++
		}
	}
	return evictedCount, freedBytes, nil
}

// --- Pin Queue ---

func (s *Store) EnqueuePin(trackURI string) error {
	now := nowISO()
	_, err := s.db.Exec(`
INSERT INTO pin_queue (track_uri, status, attempts, last_error, created_at, updated_at)
VALUES (?, 'queued', 0, '', ?, ?)
ON CONFLICT(track_uri) DO UPDATE SET
	status=CASE WHEN pin_queue.status = 'done' THEN 'done' ELSE 'queued' END,
	last_error='',
	updated_at=excluded.updated_at`, trackURI, now, now)
	return err
}

func (s *Store) SetPinStatus(trackURI, status, lastErr string) error {
	_, err := s.db.Exec(`
UPDATE pin_queue SET status = ?, last_error = ?, attempts = attempts + CASE WHEN ? = 'error' THEN 1 ELSE 0 END, updated_at = ?
WHERE track_uri = ?`, status, lastErr, status, nowISO(), trackURI)
	return err
}

func (s *Store) DeletePin(trackURI string) error {
	_, err := s.db.Exec(`DELETE FROM pin_queue WHERE track_uri = ?`, trackURI)
	return err
}

func (s *Store) ListPinQueue() ([]PinQueueItem, error) {
	rows, err := s.db.Query(`
SELECT track_uri, status, attempts, last_error, created_at, updated_at
FROM pin_queue ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PinQueueItem
	for rows.Next() {
		var it PinQueueItem
		if err := rows.Scan(&it.TrackURI, &it.Status, &it.Attempts, &it.LastError, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) ListPinQueueDetailed() ([]PinQueueEntry, error) {
	rows, err := s.db.Query(`
SELECT pq.track_uri,
       COALESCE(t.name, pq.track_uri),
       COALESCE(t.artist, ''),
       COALESCE(t.duration_s, 0),
       pq.status,
       pq.attempts,
       pq.last_error,
       COALESCE(lt.size_bytes, 0),
       lt.uri IS NOT NULL,
       COALESCE(lt.codec, '')
FROM pin_queue pq
LEFT JOIN tracks t ON t.uri = pq.track_uri
LEFT JOIN local_tracks lt ON lt.uri = pq.track_uri
ORDER BY
	CASE pq.status
		WHEN 'caching' THEN 0
		WHEN 'queued' THEN 1
		WHEN 'error' THEN 2
		ELSE 3
	END,
	pq.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PinQueueEntry
	for rows.Next() {
		var e PinQueueEntry
		var isLocal int
		if err := rows.Scan(&e.TrackURI, &e.Name, &e.Artist, &e.DurationS, &e.Status, &e.Attempts, &e.LastError, &e.SizeBytes, &isLocal, &e.Codec); err != nil {
			return nil, err
		}
		e.IsLocal = isLocal != 0
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) RetryFailedPins() (int, error) {
	res, err := s.db.Exec(`UPDATE pin_queue SET status = 'queued', last_error = '', updated_at = ? WHERE status = 'error'`, nowISO())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) CountPinQueueByStatus() (caching, queued, errCnt, done int) {
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM pin_queue GROUP BY status`)
	if err != nil {
		return 0, 0, 0, 0
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err != nil {
			continue
		}
		switch st {
		case "caching":
			caching = cnt
		case "queued":
			queued = cnt
		case "error":
			errCnt = cnt
		case "done":
			done = cnt
		}
	}
	return caching, queued, errCnt, done
}

func (s *Store) NextQueuedPin() (*PinQueueItem, error) {
	var it PinQueueItem
	err := s.db.QueryRow(`
SELECT track_uri, status, attempts, last_error, created_at, updated_at
FROM pin_queue WHERE status = 'queued' ORDER BY created_at ASC LIMIT 1`).Scan(
		&it.TrackURI, &it.Status, &it.Attempts, &it.LastError, &it.CreatedAt, &it.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

// --- Pending offline ops ---

func (s *Store) EnqueuePendingOp(kind, itemURI, payload string) error {
	_, err := s.db.Exec(`
INSERT INTO pending_ops (kind, item_uri, payload, created_at, attempts, last_error)
VALUES (?, ?, ?, ?, 0, '')`, kind, itemURI, payload, nowISO())
	return err
}

func (s *Store) ListPendingOps() ([]PendingOp, error) {
	rows, err := s.db.Query(`
SELECT id, kind, item_uri, payload, created_at, attempts, last_error
FROM pending_ops ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingOp
	for rows.Next() {
		var op PendingOp
		if err := rows.Scan(&op.ID, &op.Kind, &op.ItemURI, &op.Payload, &op.CreatedAt, &op.Attempts, &op.LastError); err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

func (s *Store) DeletePendingOp(id int64) error {
	_, err := s.db.Exec(`DELETE FROM pending_ops WHERE id = ?`, id)
	return err
}

func (s *Store) MarkPendingOpError(id int64, msg string) error {
	_, err := s.db.Exec(`UPDATE pending_ops SET attempts = attempts + 1, last_error = ? WHERE id = ?`, msg, id)
	return err
}

func (s *Store) CountPendingOps() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM pending_ops`).Scan(&n)
	return n, err
}

// --- History ---

func (s *Store) AddPlayHistory(trackURI, title, artist, source string) error {
	_, err := s.db.Exec(`
INSERT INTO play_history (track_uri, title, artist, played_at, source)
VALUES (?, ?, ?, ?, ?)`, trackURI, title, artist, nowISO(), source)
	return err
}

func (s *Store) ListRecentPlayedTracks(limit int) ([]Track, error) {
	if limit <= 0 {
		limit = 50
	}
	q := `
SELECT t.uri, t.item_id, t.provider, t.name, t.artist, t.album, t.album_uri,
       t.duration_s, t.image_url, t.local_cover, t.favorite, t.updated_at,
       lt.uri IS NOT NULL,
       COALESCE(lt.file_path, ''),
       COALESCE(lt.codec, ''),
       COALESCE(lt.source, ''),
       COALESCE(lt.size_bytes, 0),
       COALESCE(lt.pinned, 0),
       COALESCE(pq.status, '')
FROM (
	SELECT track_uri, MAX(id) AS max_id FROM play_history GROUP BY track_uri ORDER BY max_id DESC LIMIT ?
) rh
JOIN tracks t ON t.uri = rh.track_uri
LEFT JOIN local_tracks lt ON lt.uri = t.uri
LEFT JOIN pin_queue pq ON pq.track_uri = t.uri
ORDER BY rh.max_id DESC`
	rows, err := s.db.Query(q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Track
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) AddSyncHistory(kind, detail string, ok bool) error {
	if _, err := s.db.Exec(`INSERT INTO sync_history (ts, kind, detail, ok) VALUES (?, ?, ?, ?)`, nowISO(), kind, detail, boolInt(ok)); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM sync_history WHERE id NOT IN (SELECT id FROM sync_history ORDER BY id DESC LIMIT 100)`)
	return nil
}

func (s *Store) ListSyncHistory(limit int) ([]SyncHistoryEntry, error) {
	if limit <= 0 {
		limit = 25
	}
	rows, err := s.db.Query(`SELECT id, ts, kind, detail, ok FROM sync_history ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncHistoryEntry
	for rows.Next() {
		var h SyncHistoryEntry
		var ok int
		if err := rows.Scan(&h.ID, &h.TS, &h.Kind, &h.Detail, &ok); err != nil {
			return nil, err
		}
		h.OK = ok != 0
		out = append(out, h)
	}
	return out, rows.Err()
}

// --- Stats ---

func (s *Store) GetCacheStats() (CacheStats, error) {
	var st CacheStats
	_ = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM local_tracks WHERE source = 'ma_cache'`).Scan(&st.CacheTrackCount, &st.CacheBytes)
	_ = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM local_tracks WHERE source = 'ma_cache' AND pinned = 1`).Scan(&st.PinnedCount, &st.PinnedBytes)
	_ = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM local_tracks WHERE source = 'sd_local'`).Scan(&st.SDLocalCount, &st.SDLocalBytes)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM pin_queue WHERE status IN ('queued', 'caching')`).Scan(&st.PinQueuedCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM pending_ops`).Scan(&st.PendingOpsCount)
	return st, nil
}

// --- Radios & Podcasts ---

func (s *Store) UpsertRadios(items []Radio) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`
INSERT INTO radios (uri, item_id, provider, name, image_url, local_cover, favorite, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(uri) DO UPDATE SET
	item_id=excluded.item_id,
	provider=excluded.provider,
	name=excluded.name,
	image_url=CASE WHEN excluded.image_url != '' THEN excluded.image_url ELSE radios.image_url END,
	local_cover=CASE WHEN excluded.local_cover != '' THEN excluded.local_cover ELSE radios.local_cover END,
	favorite=excluded.favorite,
	updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	ts := nowISO()
	for _, r := range items {
		if r.URI == "" {
			continue
		}
		if _, err := stmt.Exec(r.URI, r.ItemID, r.Provider, r.Name, r.ImageURL, r.LocalCover, boolInt(r.Favorite), ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListRadios(search string, limit, offset int) ([]Radio, error) {
	if limit <= 0 {
		limit = 200
	}
	q := `SELECT uri, item_id, provider, name, image_url, local_cover, favorite, updated_at FROM radios`
	var args []any
	if strings.TrimSpace(search) != "" {
		q += ` WHERE name LIKE ?`
		args = append(args, "%"+strings.TrimSpace(search)+"%")
	}
	q += ` ORDER BY favorite DESC, name COLLATE NOCASE ASC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Radio
	for rows.Next() {
		var r Radio
		var fav int
		if err := rows.Scan(&r.URI, &r.ItemID, &r.Provider, &r.Name, &r.ImageURL, &r.LocalCover, &fav, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Favorite = fav != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SetRadioLocalCover(uri, localPath string) error {
	_, err := s.db.Exec(`UPDATE radios SET local_cover = ? WHERE uri = ?`, localPath, uri)
	return err
}

func (s *Store) CountRadios() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM radios`).Scan(&n)
	return n
}

func (s *Store) UpsertPodcasts(items []Podcast) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`
INSERT INTO podcasts (uri, item_id, provider, name, publisher, total_episodes, image_url, local_cover, favorite, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(uri) DO UPDATE SET
	item_id=excluded.item_id,
	provider=excluded.provider,
	name=excluded.name,
	publisher=excluded.publisher,
	total_episodes=excluded.total_episodes,
	image_url=CASE WHEN excluded.image_url != '' THEN excluded.image_url ELSE podcasts.image_url END,
	local_cover=CASE WHEN excluded.local_cover != '' THEN excluded.local_cover ELSE podcasts.local_cover END,
	favorite=excluded.favorite,
	updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	ts := nowISO()
	for _, p := range items {
		if p.URI == "" {
			continue
		}
		if _, err := stmt.Exec(p.URI, p.ItemID, p.Provider, p.Name, p.Publisher, p.TotalEpisodes, p.ImageURL, p.LocalCover, boolInt(p.Favorite), ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListPodcasts(search string, limit, offset int) ([]Podcast, error) {
	if limit <= 0 {
		limit = 200
	}
	q := `SELECT uri, item_id, provider, name, publisher, total_episodes, image_url, local_cover, favorite, updated_at FROM podcasts`
	var args []any
	if strings.TrimSpace(search) != "" {
		q += ` WHERE name LIKE ? OR publisher LIKE ?`
		pat := "%" + strings.TrimSpace(search) + "%"
		args = append(args, pat, pat)
	}
	q += ` ORDER BY favorite DESC, name COLLATE NOCASE ASC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Podcast
	for rows.Next() {
		var p Podcast
		var fav int
		if err := rows.Scan(&p.URI, &p.ItemID, &p.Provider, &p.Name, &p.Publisher, &p.TotalEpisodes, &p.ImageURL, &p.LocalCover, &fav, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Favorite = fav != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) SetPodcastLocalCover(uri, localPath string) error {
	_, err := s.db.Exec(`UPDATE podcasts SET local_cover = ? WHERE uri = ?`, localPath, uri)
	return err
}

func (s *Store) CountPodcasts() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM podcasts`).Scan(&n)
	return n
}
