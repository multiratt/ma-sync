package ma

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strings"
)

// ServerInfo mirrors GET /info from Music Assistant.
type ServerInfo struct {
	ServerID                  string `json:"server_id"`
	ServerVersion             string `json:"server_version"`
	SchemaVersion             int    `json:"schema_version"`
	MinSupportedSchemaVersion int    `json:"min_supported_schema_version"`
	BaseURL                   string `json:"base_url"`
	ServerName                string `json:"server_name"`
}

type UserInfo struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

type MediaImage struct {
	Type               string `json:"type"`
	Path               string `json:"path"`
	Provider           string `json:"provider"`
	RemotelyAccessible bool   `json:"remotely_accessible"`
	ProxyID            string `json:"proxy_id"`
}

type MediaMetadata struct {
	Images []MediaImage `json:"images"`
}

type ProviderMapping struct {
	ItemID           string `json:"item_id"`
	ProviderDomain   string `json:"provider_domain"`
	ProviderInstance string `json:"provider_instance"`
	Available        bool   `json:"available"`
}

type ItemRef struct {
	ItemID    string        `json:"item_id"`
	Provider  string        `json:"provider"`
	Name      string        `json:"name"`
	URI       string        `json:"uri"`
	MediaType string        `json:"media_type"`
	Image     *MediaImage   `json:"image"`
	Metadata  MediaMetadata `json:"metadata"`
}

type TrackItem struct {
	ItemID           string            `json:"item_id"`
	Provider         string            `json:"provider"`
	Name             string            `json:"name"`
	Version          string            `json:"version"`
	URI              string            `json:"uri"`
	MediaType        string            `json:"media_type"`
	Duration         float64           `json:"duration"`
	Favorite         bool              `json:"favorite"`
	Artists          []ItemRef         `json:"artists"`
	Album            *ItemRef          `json:"album"`
	Image            *MediaImage       `json:"image"`
	Metadata         MediaMetadata     `json:"metadata"`
	ProviderMappings []ProviderMapping `json:"provider_mappings"`
}

func (t TrackItem) DurationSeconds() int {
	if t.Duration <= 0 || math.IsNaN(t.Duration) || math.IsInf(t.Duration, 0) {
		return 0
	}
	return int(math.Round(t.Duration))
}

func (t TrackItem) DisplayName() string {
	name := FixThaiMojibake(t.Name)
	if t.Version != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(t.Version)) {
		return name + " (" + t.Version + ")"
	}
	return name
}

func (t TrackItem) ArtistNames() string {
	if len(t.Artists) == 0 {
		return ""
	}
	names := make([]string, 0, len(t.Artists))
	for _, a := range t.Artists {
		if a.Name != "" {
			names = append(names, FixThaiMojibake(a.Name))
		}
	}
	return strings.Join(names, ", ")
}

type AlbumItem struct {
	ItemID    string        `json:"item_id"`
	Provider  string        `json:"provider"`
	Name      string        `json:"name"`
	Version   string        `json:"version"`
	URI       string        `json:"uri"`
	MediaType string        `json:"media_type"`
	Year      int           `json:"year"`
	Favorite  bool          `json:"favorite"`
	Artists   []ItemRef     `json:"artists"`
	Image     *MediaImage   `json:"image"`
	Metadata  MediaMetadata `json:"metadata"`
}

func (a AlbumItem) ArtistNames() string {
	if len(a.Artists) == 0 {
		return ""
	}
	names := make([]string, 0, len(a.Artists))
	for _, x := range a.Artists {
		if x.Name != "" {
			names = append(names, FixThaiMojibake(x.Name))
		}
	}
	return strings.Join(names, ", ")
}

type ArtistItem struct {
	ItemID    string        `json:"item_id"`
	Provider  string        `json:"provider"`
	Name      string        `json:"name"`
	URI       string        `json:"uri"`
	MediaType string        `json:"media_type"`
	Favorite  bool          `json:"favorite"`
	Image     *MediaImage   `json:"image"`
	Metadata  MediaMetadata `json:"metadata"`
}

type PlaylistItem struct {
	ItemID    string        `json:"item_id"`
	Provider  string        `json:"provider"`
	Name      string        `json:"name"`
	Owner     string        `json:"owner"`
	URI       string        `json:"uri"`
	MediaType string        `json:"media_type"`
	Favorite  bool          `json:"favorite"`
	Image     *MediaImage   `json:"image"`
	Metadata  MediaMetadata `json:"metadata"`
}

type SearchResults struct {
	Artists   []ArtistItem   `json:"artists"`
	Albums    []AlbumItem    `json:"albums"`
	Tracks    []TrackItem    `json:"tracks"`
	Playlists []PlaylistItem `json:"playlists"`
}

type PlayerDeviceInfo struct {
	Model       string            `json:"model"`
	Identifiers map[string]string `json:"identifiers"`
}

type PlayerProtocol struct {
	ProtocolID string `json:"protocol_id"`
	Domain     string `json:"domain"`
	Provider   string `json:"provider"`
	Available  bool   `json:"available"`
}

type PlayerState struct {
	PlayerID      string            `json:"player_id"`
	Name          string            `json:"name"`
	DisplayName   string            `json:"display_name"`
	Available     bool              `json:"available"`
	Enabled       bool              `json:"enabled"`
	Powered       bool              `json:"powered"`
	PlaybackState string            `json:"playback_state"` // "idle" | "playing" | "paused"
	State         string            `json:"state"`
	VolumeLevel   int               `json:"volume_level"`
	VolumeMuted   bool              `json:"volume_muted"`
	ActiveQueue   string            `json:"active_source"`
	Provider      string            `json:"provider"`
	DeviceInfo    *PlayerDeviceInfo `json:"device_info"`
	Protocols     []PlayerProtocol  `json:"protocols"`
}

func (p PlayerState) Label() string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	if p.Name != "" {
		return p.Name
	}
	return p.PlayerID
}

type QueueItem struct {
	QueueItemID string      `json:"queue_item_id"`
	URI         string      `json:"uri"`
	Name        string      `json:"name"`
	Duration    float64     `json:"duration"`
	MediaItem   *TrackItem  `json:"media_item"`
	Image       *MediaImage `json:"image"`
}

type PlayerQueue struct {
	QueueID      string     `json:"queue_id"`
	DisplayName  string     `json:"display_name"`
	Active       bool       `json:"active"`
	Available    bool       `json:"available"`
	State        string     `json:"state"`
	Shuffle      bool       `json:"shuffle_enabled"`
	RepeatMode   string     `json:"repeat_mode"`
	CurrentIndex int        `json:"current_index"`
	ElapsedTime  float64    `json:"elapsed_time"`
	CurrentItem  *QueueItem `json:"current_item"`
}

// Event is pushed asynchronously from Music Assistant over /ws.
type Event struct {
	Event    string          `json:"event"`
	ObjectID string          `json:"object_id"`
	Data     map[string]any  `json:"data"`
	RawData  json.RawMessage `json:"-"`
}

// RadioItem mirrors a Music Assistant Radio station.
type RadioItem struct {
	ItemID           string            `json:"item_id"`
	Provider         string            `json:"provider"`
	Name             string            `json:"name"`
	URI              string            `json:"uri"`
	Favorite         bool              `json:"favorite"`
	Metadata         MediaMetadata     `json:"metadata"`
	Image            *MediaImage       `json:"image"`
	ProviderMappings []ProviderMapping `json:"provider_mappings"`
}

// PodcastItem mirrors a Music Assistant Podcast show.
type PodcastItem struct {
	ItemID           string            `json:"item_id"`
	Provider         string            `json:"provider"`
	Name             string            `json:"name"`
	URI              string            `json:"uri"`
	Publisher        string            `json:"publisher"`
	TotalEpisodes    int               `json:"total_episodes"`
	Favorite         bool              `json:"favorite"`
	Metadata         MediaMetadata     `json:"metadata"`
	Image            *MediaImage       `json:"image"`
	ProviderMappings []ProviderMapping `json:"provider_mappings"`
}

// PodcastEpisodeItem mirrors a Music Assistant Podcast episode.
type PodcastEpisodeItem struct {
	ItemID           string            `json:"item_id"`
	Provider         string            `json:"provider"`
	Name             string            `json:"name"`
	URI              string            `json:"uri"`
	Duration         float64           `json:"duration"`
	Position         int               `json:"position"`
	FullyPlayed      bool              `json:"fully_played"`
	Favorite         bool              `json:"favorite"`
	Metadata         MediaMetadata     `json:"metadata"`
	Image            *MediaImage       `json:"image"`
	ProviderMappings []ProviderMapping `json:"provider_mappings"`
}

func (e PodcastEpisodeItem) DurationSeconds() int {
	if e.Duration <= 0 || math.IsNaN(e.Duration) || math.IsInf(e.Duration, 0) {
		return 0
	}
	return int(math.Round(e.Duration))
}

// BestImageURL resolves the best cover URL usable via the Music Assistant webserver.
// MA 2.11+ requires /imageproxy/<proxy_id>?size=512 (only 0, 80, 160, 256, 512, 1024 are allowed).
func BestImageURL(baseURL string, direct *MediaImage, meta MediaMetadata) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	pick := func(img *MediaImage) string {
		if img == nil {
			return ""
		}
		if pid := strings.TrimSpace(img.ProxyID); pid != "" && baseURL != "" {
			return fmt.Sprintf("%s/imageproxy/%s?size=512", baseURL, url.PathEscape(pid))
		}
		p := strings.TrimSpace(img.Path)
		if p == "" {
			return ""
		}
		if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
			if img.RemotelyAccessible {
				return p
			}
			if baseURL != "" && img.Provider != "" {
				return fmt.Sprintf("%s/imageproxy?path=%s&provider=%s&size=512",
					baseURL, url.QueryEscape(p), url.QueryEscape(img.Provider))
			}
			return p
		}
		if strings.HasPrefix(p, "/imageproxy") {
			if baseURL != "" {
				return baseURL + p
			}
			return p
		}
		if baseURL != "" && img.Provider != "" {
			return fmt.Sprintf("%s/imageproxy?path=%s&provider=%s&size=512",
				baseURL, url.QueryEscape(p), url.QueryEscape(img.Provider))
		}
		return ""
	}
	if u := pick(direct); u != "" {
		return u
	}
	for i := range meta.Images {
		if meta.Images[i].Type == "thumb" || meta.Images[i].Type == "landscape" {
			if u := pick(&meta.Images[i]); u != "" {
				return u
			}
		}
	}
	for i := range meta.Images {
		if u := pick(&meta.Images[i]); u != "" {
			return u
		}
	}
	return ""
}
