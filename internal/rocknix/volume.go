package rocknix

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	rocknixVolumeScript = "/usr/bin/volume"
	batoceraAudioScript = "/usr/bin/batocera-audio"
	rocknixSystemCfg    = "/storage/.config/system/configs/system.cfg"
)

// VolumeController adjusts system audio volume using ROCKNIX's /usr/bin/volume,
// Knulli/Batocera's /usr/bin/batocera-audio, or wpctl/pactl/amixer fallback.
type VolumeController struct {
	backend string // "rocknix" | "batocera" | "wpctl" | "pactl" | "amixer" | "software"
}

func NewVolumeController() *VolumeController {
	vc := &VolumeController{backend: "software"}
	if fi, err := os.Stat(rocknixVolumeScript); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
		vc.backend = "rocknix"
	} else if fi, err := os.Stat(batoceraAudioScript); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
		vc.backend = "batocera"
	} else if _, err := exec.LookPath("wpctl"); err == nil {
		vc.backend = "wpctl"
	} else if _, err := exec.LookPath("pactl"); err == nil {
		vc.backend = "pactl"
	} else if _, err := exec.LookPath("amixer"); err == nil {
		vc.backend = "amixer"
	}
	return vc
}

func (v *VolumeController) Backend() string {
	return v.backend
}

func (v *VolumeController) HasHardwareMixer() bool {
	return v.backend != "software"
}

func (v *VolumeController) UsesRocknix() bool {
	return v.backend == "rocknix"
}

func cmdEnv() []string {
	env := os.Environ()
	hasXDG := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") && len(kv) > len("XDG_RUNTIME_DIR=") {
			hasXDG = true
			break
		}
	}
	if !hasXDG {
		if fi, err := os.Stat("/var/run/0-runtime-dir"); err == nil && fi.IsDir() {
			env = append(env, "XDG_RUNTIME_DIR=/var/run/0-runtime-dir")
		} else if fi, err := os.Stat("/run/0-runtime-dir"); err == nil && fi.IsDir() {
			env = append(env, "XDG_RUNTIME_DIR=/run/0-runtime-dir")
		}
	}
	return env
}

func runVolCmd(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = cmdEnv()
	return cmd.Output()
}

var wpctlVolRe = regexp.MustCompile(`Volume:\s*([0-9.]+)`)
var pctRe = regexp.MustCompile(`(\d{1,3})%`)

func ParseWpctlOutput(s string) (vol int, muted bool, ok bool) {
	m := wpctlVolRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0, false, false
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false, false
	}
	return clampVol(int(f*100 + 0.5)), strings.Contains(s, "MUTED"), true
}

func ParsePactlVolume(s string) (vol int, ok bool) {
	m := pctRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0, false
	}
	pv, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return clampVol(pv), true
}

func readSystemCfgVolume(path string) (int, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "audio.volume=") {
			val := strings.TrimSpace(strings.TrimPrefix(line, "audio.volume="))
			if v, err := strconv.Atoi(val); err == nil {
				return clampVol(v), true
			}
		}
	}
	return 0, false
}

// Get returns the current system volume (0..100) and muted state, or ok=false if using software fallback.
func (v *VolumeController) Get() (vol int, muted bool, ok bool) {
	switch v.backend {
	case "rocknix":
		if out, err := runVolCmd("pactl", "get-sink-volume", "@DEFAULT_SINK@"); err == nil {
			if pv, pok := ParsePactlVolume(string(out)); pok {
				muteOut, _ := runVolCmd("pactl", "get-sink-mute", "@DEFAULT_SINK@")
				muted = strings.Contains(strings.ToLower(string(muteOut)), "yes")
				return pv, muted, true
			}
		}
		if out, err := runVolCmd("wpctl", "get-volume", "@DEFAULT_AUDIO_SINK@"); err == nil {
			if wv, wm, wok := ParseWpctlOutput(string(out)); wok {
				return wv, wm, true
			}
		}
		if cv, cok := readSystemCfgVolume(rocknixSystemCfg); cok {
			return cv, false, true
		}
		return 0, false, false
	case "batocera":
		out, err := runVolCmd(batoceraAudioScript, "getSystemVolume")
		if err != nil {
			return 0, false, false
		}
		s := strings.TrimSpace(string(out))
		if v, aerr := strconv.Atoi(strings.TrimSuffix(s, "%")); aerr == nil {
			return clampVol(v), false, true
		}
		if pv, pok := ParsePactlVolume(s); pok {
			return pv, strings.Contains(strings.ToLower(s), "mute"), true
		}
		return 0, false, false
	case "wpctl":
		out, err := runVolCmd("wpctl", "get-volume", "@DEFAULT_AUDIO_SINK@")
		if err != nil {
			return 0, false, false
		}
		return ParseWpctlOutput(string(out))
	case "pactl":
		out, err := runVolCmd("pactl", "get-sink-volume", "@DEFAULT_SINK@")
		if err != nil {
			return 0, false, false
		}
		pv, pok := ParsePactlVolume(string(out))
		if !pok {
			return 0, false, false
		}
		muteOut, _ := runVolCmd("pactl", "get-sink-mute", "@DEFAULT_SINK@")
		muted = strings.Contains(strings.ToLower(string(muteOut)), "yes")
		return pv, muted, true
	case "amixer":
		out, err := runVolCmd("amixer", "sget", "Master")
		if err != nil {
			return 0, false, false
		}
		s := string(out)
		pv, pok := ParsePactlVolume(s)
		if !pok {
			return 0, false, false
		}
		muted = strings.Contains(s, "[off]")
		return pv, muted, true
	default:
		return 0, false, false
	}
}

func (v *VolumeController) Set(vol int) bool {
	vol = clampVol(vol)
	switch v.backend {
	case "rocknix":
		_, err := runVolCmd(rocknixVolumeScript, strconv.Itoa(vol))
		return err == nil
	case "batocera":
		_, err := runVolCmd(batoceraAudioScript, "setSystemVolume", strconv.Itoa(vol))
		return err == nil
	case "wpctl":
		_, err := runVolCmd("wpctl", "set-volume", "@DEFAULT_AUDIO_SINK@", fmt.Sprintf("%.2f", float64(vol)/100.0))
		return err == nil
	case "pactl":
		_, err := runVolCmd("pactl", "set-sink-volume", "@DEFAULT_SINK@", fmt.Sprintf("%d%%", vol))
		return err == nil
	case "amixer":
		_, err := runVolCmd("amixer", "sset", "Master", fmt.Sprintf("%d%%", vol))
		return err == nil
	default:
		return false
	}
}

func (v *VolumeController) SetMute(muted bool) bool {
	switch v.backend {
	case "rocknix", "pactl":
		arg := "0"
		if muted {
			arg = "1"
		}
		_, err := runVolCmd("pactl", "set-sink-mute", "@DEFAULT_SINK@", arg)
		return err == nil
	case "batocera":
		arg := "unmute"
		if muted {
			arg = "mute"
		}
		_, err := runVolCmd(batoceraAudioScript, "setSystemVolume", arg)
		return err == nil
	case "wpctl":
		arg := "0"
		if muted {
			arg = "1"
		}
		_, err := runVolCmd("wpctl", "set-mute", "@DEFAULT_AUDIO_SINK@", arg)
		return err == nil
	case "amixer":
		arg := "unmute"
		if muted {
			arg = "mute"
		}
		_, err := runVolCmd("amixer", "sset", "Master", arg)
		return err == nil
	default:
		return false
	}
}

func clampVol(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// ensureMakoDNDConfig ensures mako's config hides notifications in do-not-disturb mode.
// Returns modified=true only when it actually created or updated the file.
func ensureMakoDNDConfig(configPath string) (bool, error) {
	data, err := os.ReadFile(configPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return false, err
		}
		if mkErr := os.MkdirAll(filepath.Dir(configPath), 0o755); mkErr != nil {
			return false, mkErr
		}
		content := "[mode=do-not-disturb]\ninvisible=1\n"
		return true, os.WriteFile(configPath, []byte(content), 0o644)
	}
	if strings.Contains(strings.ToLower(string(data)), "[mode=do-not-disturb]") {
		return false, nil
	}
	var sb strings.Builder
	sb.Write(data)
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		sb.WriteByte('\n')
	}
	sb.WriteString("\n[mode=do-not-disturb]\ninvisible=1\n")
	return true, os.WriteFile(configPath, []byte(sb.String()), 0o644)
}

func makoConfigPath() string {
	const rocknixMakoCfg = "/storage/.config/mako/config"
	if fi, err := os.Stat(rocknixMakoCfg); err == nil && !fi.IsDir() {
		return rocknixMakoCfg
	}
	if fi, err := os.Stat("/storage/.config"); err == nil && fi.IsDir() {
		return rocknixMakoCfg
	}
	if home := os.Getenv("HOME"); home != "" {
		return filepath.Join(home, ".config", "mako", "config")
	}
	return rocknixMakoCfg
}

// SuppressOSNotifications hides or restores ROCKNIX mako OS notification popups
// (such as input_sense's mako-notify "Volume: XX%") while MA-Sync is active.
func SuppressOSNotifications(suppress bool) bool {
	makoPath := "/usr/bin/makoctl"
	if fi, err := os.Stat(makoPath); err != nil || fi.IsDir() {
		p, lerr := exec.LookPath("makoctl")
		if lerr != nil {
			return false
		}
		makoPath = p
	}
	if suppress {
		if mod, err := ensureMakoDNDConfig(makoConfigPath()); err == nil && mod {
			_, _ = runVolCmd(makoPath, "reload")
		}
		_, _ = runVolCmd(makoPath, "dismiss", "--all")
		_, err := runVolCmd(makoPath, "mode", "-a", "do-not-disturb")
		return err == nil
	}
	_, err := runVolCmd(makoPath, "mode", "-r", "do-not-disturb")
	return err == nil
}
