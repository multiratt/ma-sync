package rocknix

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const DefaultBacklightDir = "/sys/class/backlight"

// Backlight controls screen brightness via Linux sysfs for Pocket / Screen-Off mode.
// Always call Restore() on exit (defer + signal handlers) so the screen is never left dark.
type Backlight struct {
	dir         string
	mu          sync.Mutex
	devicePath  string
	savedVal    int
	maxVal      int
	isOff       bool
	initialized bool
}

func NewBacklight() *Backlight {
	return NewBacklightFrom(DefaultBacklightDir)
}

func NewBacklightFrom(dir string) *Backlight {
	return &Backlight{dir: dir}
}

func (b *Backlight) discoverLocked() bool {
	if b.initialized {
		return b.devicePath != ""
	}
	b.initialized = true
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		p := filepath.Join(b.dir, e.Name())
		brPath := filepath.Join(p, "brightness")
		if _, err := os.Stat(brPath); err == nil {
			b.devicePath = p
			if maxStr, err := readSysfsString(filepath.Join(p, "max_brightness")); err == nil {
				if mv, err := strconv.Atoi(maxStr); err == nil && mv > 0 {
					b.maxVal = mv
				}
			}
			return true
		}
	}
	return false
}

func (b *Backlight) Available() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.discoverLocked()
}

func (b *Backlight) IsOff() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.isOff
}

// Off saves the current brightness and sets brightness to 0 (and bl_power=4 if available).
func (b *Backlight) Off() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.discoverLocked() {
		b.isOff = true
		return nil
	}
	if !b.isOff {
		curStr, err := readSysfsString(filepath.Join(b.devicePath, "brightness"))
		if err == nil {
			if cv, err := strconv.Atoi(curStr); err == nil && cv > 0 {
				b.savedVal = cv
			}
		}
		if b.savedVal <= 0 {
			if b.maxVal > 0 {
				b.savedVal = b.maxVal * 70 / 100
				if b.savedVal < 1 {
					b.savedVal = 1
				}
			} else {
				b.savedVal = 128
			}
		}
	}
	b.isOff = true
	brPath := filepath.Join(b.devicePath, "brightness")
	if err := os.WriteFile(brPath, []byte("0\n"), 0o644); err != nil {
		return fmt.Errorf("write backlight off: %w", err)
	}
	blPower := filepath.Join(b.devicePath, "bl_power")
	if _, err := os.Stat(blPower); err == nil {
		_ = os.WriteFile(blPower, []byte("4\n"), 0o644)
	}
	return nil
}

// Restore turns the backlight back on to the saved brightness.
func (b *Backlight) Restore() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.isOff {
		return nil
	}
	b.isOff = false
	if !b.discoverLocked() {
		return nil
	}
	val := b.savedVal
	if val <= 0 {
		if b.maxVal > 0 {
			val = b.maxVal * 70 / 100
		} else {
			val = 128
		}
	}
	blPower := filepath.Join(b.devicePath, "bl_power")
	if _, err := os.Stat(blPower); err == nil {
		_ = os.WriteFile(blPower, []byte("0\n"), 0o644)
	}
	brPath := filepath.Join(b.devicePath, "brightness")
	if err := os.WriteFile(brPath, []byte(strings.TrimSpace(strconv.Itoa(val))+"\n"), 0o644); err != nil {
		return fmt.Errorf("restore backlight: %w", err)
	}
	return nil
}
