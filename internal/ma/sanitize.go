package ma

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var (
	reLeadingTrackNum = regexp.MustCompile(`^\s*\d{1,3}\s*[-._]?\s+`)
	audioExts         = map[string]bool{
		".mp3":  true,
		".flac": true,
		".wav":  true,
		".ogg":  true,
		".m4a":  true,
		".opus": true,
		".aac":  true,
		".wma":  true,
	}
)

// isThaiMojibake checks whether s looks like Windows-874/TIS-620 Thai bytes
// mis-decoded as Latin-1 (e.g. "½Ñ¹ " -> "ฝัน", "¤¹àËÁ×Í¹¡Ñ¹" -> "คนเหมือนกัน").
func isThaiMojibake(s string) bool {
	if s == "" {
		return false
	}
	highCount := 0
	for _, r := range s {
		if unicode.In(r, unicode.Thai) {
			return false
		}
		if r >= 0x80 {
			if r >= 0xA1 && r <= 0xFB && !(r >= 0xDB && r <= 0xDE) {
				highCount++
				continue
			}
			return false
		}
	}
	return highCount >= 2 || (highCount == 1 && len([]rune(strings.TrimSpace(s))) <= 6)
}

// FixThaiMojibake converts Latin-1 mis-decoded Windows-874/TIS-620 Thai text back to UTF-8 Thai.
func FixThaiMojibake(s string) string {
	trimmed := strings.TrimSpace(s)
	if !isThaiMojibake(trimmed) {
		return s
	}
	var b strings.Builder
	b.Grow(len(trimmed) * 2)
	hasThaiConsonant := false
	for _, r := range trimmed {
		switch {
		case r >= 0xA1 && r <= 0xDA:
			tr := rune(0x0E01 + (r - 0xA1))
			if tr >= 0x0E01 && tr <= 0x0E2E {
				hasThaiConsonant = true
			}
			b.WriteRune(tr)
		case r >= 0xDF && r <= 0xFB:
			b.WriteRune(rune(0x0E3F + (r - 0xDF)))
		case r < 0x80:
			b.WriteRune(r)
		default:
			return s
		}
	}
	if !hasThaiConsonant {
		return s
	}
	return strings.TrimSpace(b.String())
}

func looksLikeURIOrPath(s string) bool {
	if strings.Contains(s, "://") || strings.HasPrefix(s, "/") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(s)))
	return audioExts[ext]
}

func parseFilenameTitleArtist(raw string) (title, artist string) {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
	}
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	if idx := strings.LastIndex(s, `\`); idx >= 0 {
		s = s[idx+1:]
	}
	ext := strings.ToLower(filepath.Ext(s))
	if audioExts[ext] {
		s = strings.TrimSuffix(s, filepath.Ext(s))
	}
	s = strings.TrimSpace(reLeadingTrackNum.ReplaceAllString(s, ""))
	if idx := strings.LastIndex(s, " - "); idx > 0 {
		left := strings.TrimSpace(s[:idx])
		right := strings.TrimSpace(s[idx+3:])
		if left != "" && right != "" {
			return left, right
		}
	}
	return s, ""
}

// CleanTrackDisplay sanitizes raw URI/path track names and fixes Windows-874 Thai mojibake.
func CleanTrackDisplay(name, artist string, providerMappings []ProviderMapping) (cleanName, cleanArtist string) {
	cleanName = strings.TrimSpace(name)
	cleanArtist = strings.TrimSpace(FixThaiMojibake(artist))

	if looksLikeURIOrPath(cleanName) {
		t, a := parseFilenameTitleArtist(cleanName)
		cleanName = t
		if cleanArtist == "" && a != "" {
			cleanArtist = a
		}
	}

	// Fix Windows-874 mojibake if present.
	fixed := FixThaiMojibake(cleanName)
	cleanName = strings.TrimSpace(fixed)

	// If still empty or looks corrupted and we have a clean provider_mapping filename, use it.
	if (cleanName == "" || isThaiMojibake(cleanName)) && len(providerMappings) > 0 && providerMappings[0].ItemID != "" {
		t, a := parseFilenameTitleArtist(providerMappings[0].ItemID)
		if t != "" {
			cleanName = t
		}
		if cleanArtist == "" && a != "" {
			cleanArtist = a
		}
	}
	return cleanName, cleanArtist
}
