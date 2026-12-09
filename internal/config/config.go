// Package config holds the user's settings and persists them as JSON under
// either the OS config directory or alongside the executable (portable mode).
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Choice is one value a setting can take, with its display name. The first
// choice of every setting has Value "" and is the default, so the zero Config
// is the default configuration and old files keep working as settings grow.
type Choice struct{ Value, Name string }

// ReplaceRule replaces occurrences of From with To in recognized text.
// When Pinyin is true, From is matched homophonically by Mandarin pinyin
// syllables (accepting either Chinese characters or ASCII pinyin).
type ReplaceRule struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Pinyin bool   `json:"pinyin,omitempty"`
}

const (
	LocationAppData  = "appdata"
	LocationPortable = "portable"
)

// ErrExists is returned by Move when overwrite is false and a config file
// already exists at the destination.
var ErrExists = errors.New("目标位置已存在配置文件")

// Config stores the chosen Value of each setting; the package that implements
// a setting also lists its choices.
type Config struct {
	Microphone        string                       `json:"microphone,omitempty"`         // Device ID; empty is the system default.
	EchoCancel        string                       `json:"echo_cancel,omitempty"`        // "" enables Windows AEC, "off" disables it.
	DuckVolume        string                       `json:"duck_volume,omitempty"`        // "on" lowers system volume while dictating.
	Provider          string                       `json:"provider,omitempty"`           // Active ASR provider ID; empty picks first available.
	ProviderOptions   map[string]map[string]string `json:"provider_options,omitempty"`   // Per-provider option values.
	Typing            string                       `json:"typing,omitempty"`             // session.Typings
	Punctuation       string                       `json:"punctuation,omitempty"`        // session.Punctuations
	AutoStop          string                       `json:"auto_stop,omitempty"`          // session.AutoStops
	HideDelay         string                       `json:"hide_delay,omitempty"`         // Seconds before hiding the bar after dictation; "" defaults to 3, "0" hides immediately.
	BarStyle          string                       `json:"bar_style,omitempty"`          // "" is the default bar, "mini" shows only a compact microphone icon.
	Hotkey            string                       `json:"hotkey,omitempty"`             // e.g. "ctrl+alt+space"; see desktop.SetHotkey
	Sound             string                       `json:"sound,omitempty"`              // "" plays chimes, "off" is silent.
	ListeningSound    string                       `json:"listening_sound,omitempty"`    // "", "pulse", "tick", or "ambient" continuous cue while listening.
	ListeningVolume   string                       `json:"listening_volume,omitempty"`   // Listening cue volume percentage (1-100); "" defaults to 25.
	ListeningInterval string                       `json:"listening_interval,omitempty"` // Listening cue interval in seconds (0.2-10); "" defaults to 1.
	Autostart         string                       `json:"autostart,omitempty"`          // "on" launches at sign-in.
	Replacements      []ReplaceRule                `json:"replacements,omitempty"`       // Keyword replacement rules applied to recognized text.
	BarWidth          int                          `json:"bar_width,omitempty"`          // Floating bar width in 96-DPI DIPs; 0 uses default.
	BarHeight         int                          `json:"bar_height,omitempty"`         // Floating bar height in 96-DPI DIPs; 0 uses default.
}

const DefaultHideDelayMs = 3000

func (c Config) EchoCancelEnabled() bool { return c.EchoCancel != "off" }
func (c Config) DuckVolumeEnabled() bool { return c.DuckVolume == "on" }
func (c Config) SoundEnabled() bool      { return c.Sound != "off" }
func (c Config) AutostartEnabled() bool  { return c.Autostart == "on" }
func (c Config) MiniBar() bool           { return c.BarStyle == "mini" }

// ListeningVolumeScale returns the listening cue volume as a 0.01..1.0 scale,
// defaulting to 0.25 (25%) when empty or invalid.
func (c Config) ListeningVolumeScale() float64 {
	s := strings.TrimSpace(c.ListeningVolume)
	if s == "" {
		return 0.25
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0.25
	}
	return max(1, min(v, 100)) / 100
}

// ListeningIntervalSec returns the listening cue repeat/breath interval in
// seconds (0.2..10), defaulting to 1.0 when empty or invalid.
func (c Config) ListeningIntervalSec() float64 {
	s := strings.TrimSpace(c.ListeningInterval)
	if s == "" {
		return 1.0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 1.0
	}
	return max(0.2, min(v, 10))
}

// HideDelayMs returns the configured auto-hide delay in milliseconds, defaulting
// to DefaultHideDelayMs when empty or invalid and clamping to 3600 seconds.
func (c Config) HideDelayMs() uintptr {
	s := strings.TrimSpace(c.HideDelay)
	if s == "" {
		return DefaultHideDelayMs
	}
	sec, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
		return DefaultHideDelayMs
	}
	if sec > 3600 {
		sec = 3600
	}
	return uintptr(math.Round(sec * 1000))
}

// ProviderOption returns the stored option value for a provider field.
func (c *Config) ProviderOption(providerID, key string) string {
	if c.ProviderOptions == nil {
		return ""
	}
	return c.ProviderOptions[providerID][key]
}

// SetProviderOption stores an option value for a provider field.
func (c *Config) SetProviderOption(providerID, key, value string) {
	if c.ProviderOptions == nil {
		c.ProviderOptions = map[string]map[string]string{}
	}
	if c.ProviderOptions[providerID] == nil {
		c.ProviderOptions[providerID] = map[string]string{}
	}
	if value == "" {
		delete(c.ProviderOptions[providerID], key)
	} else {
		c.ProviderOptions[providerID][key] = value
	}
}

// ProviderOptionMap returns a shallow copy of providerID's options.
func (c Config) ProviderOptionMap(providerID string) map[string]string {
	src := c.ProviderOptions[providerID]
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

var (
	mu       sync.Mutex
	location string // Active location once detected or switched.
	// Overridable in tests.
	userConfigDir = os.UserConfigDir
	executable    = os.Executable
)

func pathFor(loc string) (string, error) {
	if loc == LocationPortable {
		exe, err := executable()
		if err != nil {
			return "", err
		}
		return filepath.Join(filepath.Dir(exe), "config.json"), nil
	}
	dir, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "kototype", "config.json"), nil
}

func detectLocationLocked() string {
	if location != "" {
		return location
	}
	if p, err := pathFor(LocationPortable); err == nil {
		if _, err := os.Stat(p); err == nil {
			location = LocationPortable
			return location
		}
	}
	location = LocationAppData
	return location
}

// CurrentLocation returns LocationPortable when using the file next to the
// executable, or LocationAppData otherwise.
func CurrentLocation() string {
	mu.Lock()
	defer mu.Unlock()
	return detectLocationLocked()
}

// PathFor returns the full config file path for loc (LocationAppData or
// LocationPortable).
func PathFor(loc string) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	return pathFor(loc)
}

// FilePath returns the full path of the active config file.
func FilePath() (string, error) {
	mu.Lock()
	defer mu.Unlock()
	return pathFor(detectLocationLocked())
}

func writeFile(p string, c Config) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

// Load reads from the active config file, returning defaults when absent.
func Load() (Config, error) {
	mu.Lock()
	defer mu.Unlock()
	var c Config
	p, err := pathFor(detectLocationLocked())
	if err != nil {
		return c, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		backup := p + ".corrupt"
		if os.WriteFile(backup, data, 0o644) == nil {
			return Config{}, fmt.Errorf("配置文件格式损坏，已备份为 %s：%w", filepath.Base(backup), err)
		}
		return Config{}, fmt.Errorf("配置文件格式损坏：%w", err)
	}
	return c, nil
}

func Save(c Config) error {
	mu.Lock()
	defer mu.Unlock()
	p, err := pathFor(detectLocationLocked())
	if err != nil {
		return err
	}
	return writeFile(p, c)
}

// Move relocates the active config file to target (LocationAppData or
// LocationPortable), persisting c there and removing the previous file.
// If a file already exists at target and overwrite is false, Move returns
// ErrExists without modifying either file.
func Move(target string, c Config, overwrite bool) error {
	mu.Lock()
	defer mu.Unlock()
	cur := detectLocationLocked()
	if target == cur {
		return nil
	}
	src, err := pathFor(cur)
	if err != nil {
		return err
	}
	dst, err := pathFor(target)
	if err != nil {
		return err
	}
	if strings.EqualFold(filepath.Clean(src), filepath.Clean(dst)) {
		location = target
		return nil
	}
	if _, err := os.Stat(dst); err == nil && !overwrite {
		return ErrExists
	}
	if err := writeFile(dst, c); err != nil {
		return err
	}
	if err := os.Remove(src); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if cur == LocationAppData {
		_ = os.Remove(filepath.Dir(src)) // Remove now-empty %AppData%\kototype if possible.
	}
	location = target
	return nil
}
