package platform

import "testing"

func TestDetectWithEnvOverrideAllCFWs(t *testing.T) {
	cases := []struct {
		envVal   string
		wantID   string
		wantKey  string
		wantName string
	}{
		{"rocknix", IDROCKNIX, "rocknix", "ROCKNIX"},
		{"knulli", IDKnulli, "knulli", "Knulli"},
		{"batocera", IDBatocera, "knulli", "Batocera"},
		{"arkos", IDArkOS, "arkos", "ArkOS"},
		{"darkos", IDArkOS, "arkos", "ArkOS"},
		{"muos", IDMuOS, "muos", "muOS"},
		{"mustardos", IDMuOS, "muos", "muOS"},
		{"nextui", IDNextUI, "nextui", "NextUI / TrimUI"},
		{"trimui", IDNextUI, "nextui", "NextUI / TrimUI"},
		{"anbernic", IDAnbernicStock, "anbernic", "Anbernic Stock OS"},
		{"onion", IDOnion, "onion", "Onion OS"},
		{"allium", IDAllium, "onion", "Allium"},
		{"minui", IDMinUI, "onion", "MinUI"},
		{"spruce", IDSpruce, "onion", "spruce"},
		{"koriki", IDKoriki, "onion", "Koriki"},
	}
	for _, tc := range cases {
		p := DetectWith(Env{
			Getenv: func(k string) string {
				if k == "MA_PLATFORM" {
					return tc.envVal
				}
				return ""
			},
		})
		if p.ID != tc.wantID || p.AssetKey != tc.wantKey || p.DisplayName != tc.wantName {
			t.Errorf("MA_PLATFORM=%q -> got (%s, %s, %s), want (%s, %s, %s)",
				tc.envVal, p.ID, p.AssetKey, p.DisplayName, tc.wantID, tc.wantKey, tc.wantName)
		}
		if len(p.MusicDirs) == 0 {
			t.Errorf("MA_PLATFORM=%q has empty MusicDirs", tc.envVal)
		}
	}
}

func TestDetectWithOSReleaseAndSignaturesAndDualSD(t *testing.T) {
	// /etc/os-release
	p := DetectWith(Env{
		ReadFile: func(path string) string {
			if path == "/etc/os-release" {
				return "NAME=\"MustardOS\"\nID=muos\n"
			}
			return ""
		},
		AppDir: "/mnt/sdcard/MUOS/application/MA-Sync",
	})
	if p.ID != IDMuOS || p.MusicDirs[0] != "/mnt/sdcard/MUSIC" {
		t.Fatalf("expected muOS dual-SD /mnt/sdcard/MUSIC, got id=%s dirs=%v", p.ID, p.MusicDirs)
	}

	// ArkOS dual-SD signature
	p2 := DetectWith(Env{
		AppDir: "/roms2/ports/MA-Sync",
		Stat: func(path string) bool {
			return path == "/home/ark/.config/retroarch" || path == "/roms2/ports/PortMaster/gamecontrollerdb.txt"
		},
	})
	if p2.ID != IDArkOS || p2.MusicDirs[0] != "/roms2/music" || p2.ControllerDB != "/roms2/ports/PortMaster/gamecontrollerdb.txt" {
		t.Fatalf("unexpected ArkOS dual-SD profile: %+v", p2)
	}

	// Knulli vs Batocera signature
	p3 := DetectWith(Env{
		Stat: func(path string) bool { return path == "/userdata/system/batocera.conf" },
		ReadFile: func(path string) string {
			if path == "/boot/boot.conf" {
				return "distro=knulli"
			}
			return ""
		},
	})
	if p3.ID != IDKnulli {
		t.Fatalf("expected knulli, got %s", p3.ID)
	}

	// ROCKNIX dual-SD + mako OSD
	p4 := DetectWith(Env{
		AppDir: "/games-external/roms/ports/MA-Sync",
		Stat: func(path string) bool {
			return path == "/usr/bin/runemu.sh" || path == "/games-external/music"
		},
	})
	if p4.ID != IDROCKNIX || p4.OSDType != "mako" || p4.MusicDirs[0] != "/games-external/music" {
		t.Fatalf("unexpected ROCKNIX profile: %+v", p4)
	}

	// Onion signature
	p5 := DetectWith(Env{
		Stat: func(path string) bool { return path == "/mnt/SDCARD/.tmp_update/onion" },
	})
	if p5.ID != IDOnion || p5.AssetKey != "onion" {
		t.Fatalf("expected onion, got %+v", p5)
	}

	// Fallback to ROCKNIX
	p6 := DetectWith(Env{})
	if p6.ID != IDROCKNIX {
		t.Fatalf("expected fallback rocknix, got %s", p6.ID)
	}
}
