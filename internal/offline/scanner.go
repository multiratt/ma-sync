package offline

import (
	"crypto/sha1"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"ma-rocknix/internal/store"
)

var supportedAudioExts = map[string]string{
	".mp3":  "mp3",
	".flac": "flac",
	".ogg":  "vorbis",
	".opus": "opus",
	".wav":  "wav",
	".m4a":  "m4a",
	".aac":  "aac",
}

// ScanLocalMusic walks musicDir (e.g. /storage/music) and registers audio files
// in SQLite as source='sd_local' (never evicted by cache LRU).
func ScanLocalMusic(st *store.Store, musicDir string) (int, error) {
	if musicDir == "" {
		return 0, nil
	}
	if _, err := os.Stat(musicDir); err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}

	var tracks []store.Track
	var locals []store.LocalTrack
	seenURIs := map[string]bool{}

	err := filepath.WalkDir(musicDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		codec, ok := supportedAudioExts[ext]
		if !ok {
			return nil
		}
		fi, serr := d.Info()
		if serr != nil || fi.Size() == 0 {
			return nil
		}
		sum := sha1.Sum([]byte(path))
		uri := "sd://track/" + hex.EncodeToString(sum[:8])
		seenURIs[uri] = true

		title, artist, album := parseMetadataFromPath(musicDir, path)
		tracks = append(tracks, store.Track{
			URI:      uri,
			ItemID:   hex.EncodeToString(sum[:8]),
			Provider: "sd_local",
			Name:     title,
			Artist:   artist,
			Album:    album,
		})
		locals = append(locals, store.LocalTrack{
			URI:       uri,
			FilePath:  path,
			Codec:     codec,
			SizeBytes: fi.Size(),
			Source:    "sd_local",
			Pinned:    true,
		})
		return nil
	})
	if err != nil {
		return 0, err
	}
	if err := st.UpsertTracks(tracks); err != nil {
		return 0, err
	}
	for _, lt := range locals {
		if err := st.UpsertLocalTrack(lt); err != nil {
			return len(locals), err
		}
	}
	// Prune deleted SD card files from SQLite.
	if existing, lerr := st.ListLocalTracksBySource("sd_local"); lerr == nil {
		for _, lt := range existing {
			if !seenURIs[lt.URI] {
				_ = st.DeleteSDTrack(lt.URI)
			}
		}
	}
	_ = st.AddSyncHistory("sd_scan", "Scanned local music directory", true)
	return len(locals), nil
}

func parseMetadataFromPath(root, fullPath string) (title, artist, album string) {
	rel, err := filepath.Rel(root, fullPath)
	if err != nil {
		rel = filepath.Base(fullPath)
	}
	base := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
	dir := filepath.Dir(rel)

	// Support "Artist - Title.ext" naming convention.
	if parts := strings.SplitN(base, " - ", 2); len(parts) == 2 {
		artist = strings.TrimSpace(parts[0])
		title = strings.TrimSpace(parts[1])
	} else {
		title = strings.TrimSpace(base)
	}
	if dir != "." && dir != "" {
		segs := strings.Split(filepath.ToSlash(dir), "/")
		if len(segs) >= 2 {
			if artist == "" {
				artist = segs[len(segs)-2]
			}
			album = segs[len(segs)-1]
		} else if len(segs) == 1 {
			if artist == "" {
				artist = segs[0]
			} else {
				album = segs[0]
			}
		}
	}
	if artist == "" {
		artist = "Local Artist"
	}
	if album == "" {
		album = "SD Card"
	}
	return title, artist, album
}
