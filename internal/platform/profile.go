package platform

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	IDROCKNIX       = "rocknix"
	IDKnulli        = "knulli"
	IDBatocera      = "batocera"
	IDArkOS         = "arkos"
	IDMuOS          = "muos"
	IDNextUI        = "nextui"
	IDOnion         = "onion"
	IDAllium        = "allium"
	IDMinUI         = "minui"
	IDSpruce        = "spruce"
	IDKoriki        = "koriki"
	IDAnbernicStock = "anbernic"
)

// Profile describes host handheld CFW paths, controller DB, OSD suppression, and updater asset matching.
type Profile struct {
	ID           string
	DisplayName  string
	AssetKey     string
	MusicDirs    []string
	ControllerDB string
	OSDType      string // "mako" | ""
}

// Env abstracts host filesystem/env probing so detection rules are unit-testable.
type Env struct {
	AppDir   string
	Getenv   func(string) string
	Stat     func(string) bool
	ReadFile func(string) string
}

func defaultEnv(appDir string) Env {
	return Env{
		AppDir: appDir,
		Getenv: os.Getenv,
		Stat: func(p string) bool {
			_, err := os.Stat(p)
			return err == nil
		},
		ReadFile: func(p string) string {
			b, err := os.ReadFile(p)
			if err != nil {
				return ""
			}
			return string(b)
		},
	}
}

// Detect returns the detected CFW profile for the current host.
func Detect() Profile {
	return DetectForApp(os.Getenv("MA_APP_DIR"))
}

// DetectForApp returns the detected CFW profile using appDir as a dual-SD placement hint.
func DetectForApp(appDir string) Profile {
	return DetectWith(defaultEnv(appDir))
}

// DetectWith selects a CFW profile deterministically using explicit env override,
// /etc/os-release metadata, and CFW signature files/directories.
func DetectWith(env Env) Profile {
	if env.Getenv == nil {
		env.Getenv = func(string) string { return "" }
	}
	if env.Stat == nil {
		env.Stat = func(string) bool { return false }
	}
	if env.ReadFile == nil {
		env.ReadFile = func(string) string { return "" }
	}

	// 1. Explicit override (also set by each CFW launcher script).
	switch normalizeID(env.Getenv("MA_PLATFORM")) {
	case IDOnion:
		return onionFamilyProfile(IDOnion, "Onion OS")
	case IDAllium:
		return onionFamilyProfile(IDAllium, "Allium")
	case IDMinUI:
		return onionFamilyProfile(IDMinUI, "MinUI")
	case IDSpruce:
		return onionFamilyProfile(IDSpruce, "spruce")
	case IDKoriki:
		return onionFamilyProfile(IDKoriki, "Koriki")
	case IDAnbernicStock:
		return anbernicStockProfile(env)
	case IDNextUI:
		return nextUIProfile()
	case IDMuOS:
		return muOSProfile(env)
	case IDKnulli:
		return knulliProfile(IDKnulli, "Knulli")
	case IDBatocera:
		return knulliProfile(IDBatocera, "Batocera")
	case IDArkOS:
		return arkOSProfile(env)
	case IDROCKNIX:
		return rocknixProfile(env)
	}

	// 2. /etc/os-release identification.
	osRel := strings.ToLower(env.ReadFile("/etc/os-release"))
	if strings.Contains(osRel, "onion") {
		return onionFamilyProfile(IDOnion, "Onion OS")
	}
	if strings.Contains(osRel, "allium") {
		return onionFamilyProfile(IDAllium, "Allium")
	}
	if strings.Contains(osRel, "spruce") {
		return onionFamilyProfile(IDSpruce, "spruce")
	}
	if strings.Contains(osRel, "koriki") {
		return onionFamilyProfile(IDKoriki, "Koriki")
	}
	if strings.Contains(osRel, "nextui") || strings.Contains(osRel, "trimui") {
		return nextUIProfile()
	}
	if strings.Contains(osRel, "muos") || strings.Contains(osRel, "mustardos") {
		return muOSProfile(env)
	}
	if strings.Contains(osRel, "knulli") {
		return knulliProfile(IDKnulli, "Knulli")
	}
	if strings.Contains(osRel, "batocera") {
		return knulliProfile(IDBatocera, "Batocera")
	}
	if strings.Contains(osRel, "arkos") || strings.Contains(osRel, "darkos") {
		return arkOSProfile(env)
	}
	if strings.Contains(osRel, "rocknix") {
		return rocknixProfile(env)
	}

	// 3. Filesystem signatures.
	if env.Stat("/mnt/SDCARD/.tmp_update/onion") || env.Stat("/mnt/SDCARD/RetroArch/.retroarch") {
		return onionFamilyProfile(IDOnion, "Onion OS")
	}
	if env.Stat("/mnt/SDCARD/.allium") {
		return onionFamilyProfile(IDAllium, "Allium")
	}
	if env.Stat("/mnt/mmc/anbernic") || (env.Stat("/mnt/mmc/Roms") && !env.Stat("/mnt/mmc/MUOS")) {
		return anbernicStockProfile(env)
	}
	if env.Stat("/mnt/SDCARD/.system") || env.Stat("/usr/trimui") {
		return nextUIProfile()
	}
	if env.Stat("/opt/muos") || env.Stat("/mnt/mmc/MUOS") {
		return muOSProfile(env)
	}
	if env.Stat("/usr/share/knulli") || env.Stat("/etc/knulli-version") {
		return knulliProfile(IDKnulli, "Knulli")
	}
	if env.Stat("/userdata/system/batocera.conf") || env.Stat("/usr/share/batocera") {
		if strings.Contains(strings.ToLower(env.ReadFile("/boot/boot.conf")), "knulli") {
			return knulliProfile(IDKnulli, "Knulli")
		}
		return knulliProfile(IDBatocera, "Batocera")
	}
	if env.Stat("/home/ark/.config/retroarch") || env.Stat("/usr/local/bin/perfmax") {
		return arkOSProfile(env)
	}
	if env.Stat("/usr/bin/runemu.sh") || env.Stat("/storage/.config/system/configs/system.cfg") {
		return rocknixProfile(env)
	}

	// 4. Safe default preserving backward compatibility with existing ROCKNIX installs.
	return rocknixProfile(env)
}

func normalizeID(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "rocknix":
		return IDROCKNIX
	case "knulli":
		return IDKnulli
	case "batocera":
		return IDBatocera
	case "arkos", "darkos":
		return IDArkOS
	case "muos", "mustardos":
		return IDMuOS
	case "nextui", "trimui":
		return IDNextUI
	case "onion", "onionos":
		return IDOnion
	case "allium":
		return IDAllium
	case "minui":
		return IDMinUI
	case "spruce", "sprigui", "twigui":
		return IDSpruce
	case "koriki":
		return IDKoriki
	case "anbernic", "stock":
		return IDAnbernicStock
	default:
		return ""
	}
}

func rocknixProfile(env Env) Profile {
	musicDirs := []string{"/storage/music", "/storage/roms/music", "/games-external/music", "/games-internal/music"}
	appSlash := filepath.ToSlash(env.AppDir)
	if strings.HasPrefix(appSlash, "/games-external/") && env.Stat("/games-external/music") {
		musicDirs = []string{"/games-external/music", "/storage/music", "/storage/roms/music", "/games-internal/music"}
	} else if strings.HasPrefix(appSlash, "/games-internal/") && env.Stat("/games-internal/music") {
		musicDirs = []string{"/games-internal/music", "/storage/music", "/storage/roms/music", "/games-external/music"}
	}
	return Profile{
		ID:           IDROCKNIX,
		DisplayName:  "ROCKNIX",
		AssetKey:     "rocknix",
		MusicDirs:    musicDirs,
		ControllerDB: "/storage/.config/SDL-GameControllerDB/gamecontrollerdb.txt",
		OSDType:      "mako",
	}
}

func knulliProfile(id, displayName string) Profile {
	return Profile{
		ID:           id,
		DisplayName:  displayName,
		AssetKey:     "knulli",
		MusicDirs:    []string{"/userdata/music", "/userdata/roms/music"},
		ControllerDB: "/userdata/system/configs/SDL-GameControllerDB/gamecontrollerdb.txt",
	}
}

func arkOSProfile(env Env) Profile {
	musicDirs := []string{"/roms/music", "/roms2/music"}
	ctrlDB := "/roms/ports/PortMaster/gamecontrollerdb.txt"
	appSlash := filepath.ToSlash(env.AppDir)
	if strings.HasPrefix(appSlash, "/roms2/") || (env.Stat("/roms2/ports") && !strings.HasPrefix(appSlash, "/roms/")) {
		musicDirs = []string{"/roms2/music", "/roms/music"}
		if env.Stat("/roms2/ports/PortMaster/gamecontrollerdb.txt") {
			ctrlDB = "/roms2/ports/PortMaster/gamecontrollerdb.txt"
		}
	}
	return Profile{
		ID:           IDArkOS,
		DisplayName:  "ArkOS",
		AssetKey:     "arkos",
		MusicDirs:    musicDirs,
		ControllerDB: ctrlDB,
	}
}

func muOSProfile(env Env) Profile {
	musicDirs := []string{"/mnt/mmc/MUSIC", "/mnt/sdcard/MUSIC"}
	appSlash := filepath.ToSlash(env.AppDir)
	if strings.HasPrefix(appSlash, "/mnt/sdcard/") || (env.Stat("/mnt/sdcard/MUSIC") && !strings.HasPrefix(appSlash, "/mnt/mmc/")) {
		musicDirs = []string{"/mnt/sdcard/MUSIC", "/mnt/mmc/MUSIC"}
	}
	return Profile{
		ID:           IDMuOS,
		DisplayName:  "muOS",
		AssetKey:     "muos",
		MusicDirs:    musicDirs,
		ControllerDB: "/opt/muos/device/current/control/gamecontrollerdb.txt",
	}
}

func nextUIProfile() Profile {
	return Profile{
		ID:           IDNextUI,
		DisplayName:  "NextUI / TrimUI",
		AssetKey:     "nextui",
		MusicDirs:    []string{"/mnt/SDCARD/Media/Music", "/mnt/SDCARD/Music"},
		ControllerDB: "/mnt/SDCARD/Tools/gamecontrollerdb.txt",
	}
}

func onionFamilyProfile(id, displayName string) Profile {
	return Profile{
		ID:           id,
		DisplayName:  displayName,
		AssetKey:     "onion",
		MusicDirs:    []string{"/mnt/SDCARD/Media/Music", "/mnt/SDCARD/Music"},
		ControllerDB: "/mnt/SDCARD/RetroArch/.retroarch/gamecontrollerdb.txt",
	}
}

func anbernicStockProfile(env Env) Profile {
	musicDirs := []string{"/mnt/mmc/Music", "/mnt/sdcard/Music"}
	ctrlDB := "/mnt/mmc/Roms/APPS/gamecontrollerdb.txt"
	appSlash := filepath.ToSlash(env.AppDir)
	if strings.HasPrefix(appSlash, "/mnt/sdcard/") || (env.Stat("/mnt/sdcard/Music") && !strings.HasPrefix(appSlash, "/mnt/mmc/")) {
		musicDirs = []string{"/mnt/sdcard/Music", "/mnt/mmc/Music"}
	}
	return Profile{
		ID:           IDAnbernicStock,
		DisplayName:  "Anbernic Stock OS",
		AssetKey:     "anbernic",
		MusicDirs:    musicDirs,
		ControllerDB: ctrlDB,
	}
}
