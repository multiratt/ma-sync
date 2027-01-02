package rocknix

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatteryReadFrom(t *testing.T) {
	dir := t.TempDir()
	bat := filepath.Join(dir, "BAT0")
	_ = os.MkdirAll(bat, 0o755)
	_ = os.WriteFile(filepath.Join(bat, "type"), []byte("Battery\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bat, "present"), []byte("1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bat, "capacity"), []byte("73\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bat, "status"), []byte("Charging\n"), 0o644)

	info := ReadBatteryFrom(dir)
	if !info.Present || info.Capacity != 73 || !info.Charging {
		t.Fatalf("unexpected battery info: %+v", info)
	}
}

func TestBacklightOffAndRestore(t *testing.T) {
	dir := t.TempDir()
	bl := filepath.Join(dir, "backlight0")
	_ = os.MkdirAll(bl, 0o755)
	_ = os.WriteFile(filepath.Join(bl, "max_brightness"), []byte("255\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bl, "brightness"), []byte("180\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bl, "bl_power"), []byte("0\n"), 0o644)

	b := NewBacklightFrom(dir)
	if !b.Available() {
		t.Fatal("expected backlight available")
	}
	if err := b.Off(); err != nil {
		t.Fatal(err)
	}
	if !b.IsOff() {
		t.Fatal("expected IsOff=true")
	}
	got, _ := os.ReadFile(filepath.Join(bl, "brightness"))
	if strings.TrimSpace(string(got)) != "0" {
		t.Fatalf("expected brightness 0, got %q", got)
	}
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	if b.IsOff() {
		t.Fatal("expected IsOff=false after restore")
	}
	got, _ = os.ReadFile(filepath.Join(bl, "brightness"))
	if strings.TrimSpace(string(got)) != "180" {
		t.Fatalf("expected restored brightness 180, got %q", got)
	}
}

func TestParseGamepadEventPaths(t *testing.T) {
	proc := `
I: Bus=0019 Vendor=0001 Product=0001 Version=0100
N: Name="Anbernic H700 Gamepad"
H: Handlers=event2 js0

I: Bus=0019 Vendor=0001 Product=0001 Version=0100
N: Name="rk805 pwrkey"
H: Handlers=kbd event0

I: Bus=0019 Vendor=0001 Product=0001 Version=0100
N: Name="gpio-keys-vol"
H: Handlers=kbd event3
`
	paths := ParseGamepadEventPaths(proc)
	if len(paths) != 2 || paths[0] != "/dev/input/event2" || paths[1] != "/dev/input/event3" {
		t.Fatalf("unexpected paths: %v", paths)
	}
}

func TestMenuButtonLabelAndTrigger(t *testing.T) {
	if got := MenuButtonLabelForModel("Anbernic RG35XX SP", 0); got != "M" {
		t.Fatalf("expected M, got %s", got)
	}
	if got := MenuButtonLabelForModel("Anbernic RG353V", 0); got != "F" {
		t.Fatalf("expected F, got %s", got)
	}
}

func TestWriteFileAtomicAndBackup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "sample.txt")
	if err := WriteFileAtomic(target, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	bak, err := BackupFile(target, filepath.Join(dir, ".backup"), 2)
	if err != nil || bak == "" {
		t.Fatalf("backup failed: bak=%q err=%v", bak, err)
	}
}

func TestVolumeParsingAndSystemCfg(t *testing.T) {
	v, m, ok := ParseWpctlOutput("Volume: 0.50 [MUTED]\n")
	if !ok || v != 50 || !m {
		t.Fatalf("ParseWpctlOutput got v=%d m=%v ok=%v", v, m, ok)
	}
	v2, ok2 := ParsePactlVolume("Volume: front-left: 22937 /  35% / -27.35 dB,   front-right: 22937 /  35% / -27.35 dB\n")
	if !ok2 || v2 != 35 {
		t.Fatalf("ParsePactlVolume got v=%d ok=%v", v2, ok2)
	}
	cfgPath := filepath.Join(t.TempDir(), "system.cfg")
	_ = os.WriteFile(cfgPath, []byte("audio.device=speakers\naudio.volume=42\n"), 0o644)
	cv, cok := readSystemCfgVolume(cfgPath)
	if !cok || cv != 42 {
		t.Fatalf("readSystemCfgVolume got v=%d ok=%v", cv, cok)
	}
}

func TestEnsureMakoDNDConfigIdempotent(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mako", "config")
	mod, err := ensureMakoDNDConfig(cfgPath)
	if err != nil || !mod {
		t.Fatalf("expected initial create mod=true err=nil, got mod=%v err=%v", mod, err)
	}
	b, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(b), "[mode=do-not-disturb]") || !strings.Contains(string(b), "invisible=1") {
		t.Fatalf("unexpected mako config content: %q", string(b))
	}
	mod2, err2 := ensureMakoDNDConfig(cfgPath)
	if err2 != nil || mod2 {
		t.Fatalf("expected second run mod=false err=nil, got mod=%v err=%v", mod2, err2)
	}

	// Existing config without DND block gets appended cleanly once.
	cfg2 := filepath.Join(dir, "existing")
	_ = os.WriteFile(cfg2, []byte("layer=overlay\nanchor=top-center"), 0o644)
	mod3, err3 := ensureMakoDNDConfig(cfg2)
	if err3 != nil || !mod3 {
		t.Fatalf("expected append mod=true err=nil, got mod=%v err=%v", mod3, err3)
	}
	b2, _ := os.ReadFile(cfg2)
	if strings.Count(string(b2), "[mode=do-not-disturb]") != 1 {
		t.Fatalf("expected exactly one DND block, got: %q", string(b2))
	}
	mod4, err4 := ensureMakoDNDConfig(cfg2)
	if err4 != nil || mod4 {
		t.Fatalf("expected idempotent mod=false, got mod=%v err=%v", mod4, err4)
	}
}
