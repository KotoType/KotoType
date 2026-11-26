package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMoveLocation(t *testing.T) {
	tmp := t.TempDir()
	appDir := filepath.Join(tmp, "appdata")
	exeDir := filepath.Join(tmp, "exe")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origUser, origExe := userConfigDir, executable
	t.Cleanup(func() {
		mu.Lock()
		userConfigDir, executable, location = origUser, origExe, ""
		mu.Unlock()
	})
	userConfigDir = func() (string, error) { return appDir, nil }
	executable = func() (string, error) { return filepath.Join(exeDir, "kototype.exe"), nil }
	location = ""

	if got := CurrentLocation(); got != LocationAppData {
		t.Fatalf("initial location = %q, want %q", got, LocationAppData)
	}
	cfg := Config{Hotkey: "ctrl+alt+h", BarWidth: 320, BarHeight: 120}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	appFile := filepath.Join(appDir, "kototype", "config.json")
	portFile := filepath.Join(exeDir, "config.json")

	// Move to portable directory.
	if err := Move(LocationPortable, cfg, false); err != nil {
		t.Fatalf("Move to portable: %v", err)
	}
	if got := CurrentLocation(); got != LocationPortable {
		t.Fatalf("location after move = %q, want %q", got, LocationPortable)
	}
	if _, err := os.Stat(portFile); err != nil {
		t.Fatalf("portable file missing: %v", err)
	}
	if _, err := os.Stat(appFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("appdata file should have been removed, err=%v", err)
	}

	// Place a conflicting file in appdata and verify ErrExists guard.
	if err := os.MkdirAll(filepath.Dir(appFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(appFile, []byte(`{"hotkey":"old"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Move(LocationAppData, cfg, false); !errors.Is(err, ErrExists) {
		t.Fatalf("Move without overwrite = %v, want ErrExists", err)
	}
	if got := CurrentLocation(); got != LocationPortable {
		t.Fatalf("location changed after refused overwrite: %q", got)
	}

	// Confirm overwrite and verify reload picks up appdata.
	if err := Move(LocationAppData, cfg, true); err != nil {
		t.Fatalf("Move with overwrite: %v", err)
	}
	if _, err := os.Stat(portFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("portable file should have been removed, err=%v", err)
	}
	location = "" // Simulate fresh startup.
	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, cfg) || CurrentLocation() != LocationAppData {
		t.Fatalf("reloaded = %+v (%q), want %+v (%q)", loaded, CurrentLocation(), cfg, LocationAppData)
	}
}

func TestConfigSemanticHelpers(t *testing.T) {
	var zero Config
	if !zero.EchoCancelEnabled() || zero.DuckVolumeEnabled() || !zero.SoundEnabled() || zero.AutostartEnabled() || zero.MiniBar() {
		t.Fatalf("unexpected zero defaults: %+v", zero)
	}
	if got := zero.HideDelayMs(); got != DefaultHideDelayMs {
		t.Fatalf("zero HideDelayMs = %d, want %d", got, DefaultHideDelayMs)
	}
	custom := Config{
		EchoCancel: "off",
		DuckVolume: "on",
		Sound:      "off",
		Autostart:  "on",
		BarStyle:   "mini",
		HideDelay:  "0",
	}
	if custom.EchoCancelEnabled() || !custom.DuckVolumeEnabled() || custom.SoundEnabled() || !custom.AutostartEnabled() || !custom.MiniBar() {
		t.Fatalf("unexpected toggled flags: %+v", custom)
	}
	if got := custom.HideDelayMs(); got != 0 {
		t.Fatalf("HideDelayMs(0) = %d, want 0", got)
	}
	if got := (Config{HideDelay: "99999"}).HideDelayMs(); got != 3600_000 {
		t.Fatalf("clamped HideDelayMs = %d, want 3600000", got)
	}
	if got := (Config{HideDelay: "-1"}).HideDelayMs(); got != DefaultHideDelayMs {
		t.Fatalf("negative HideDelayMs = %d, want %d", got, DefaultHideDelayMs)
	}
}

func TestLoadCorruptConfigBacksUpAndErrors(t *testing.T) {
	tmp := t.TempDir()
	appDir := filepath.Join(tmp, "appdata")
	exeDir := filepath.Join(tmp, "exe")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origUser, origExe := userConfigDir, executable
	t.Cleanup(func() {
		mu.Lock()
		userConfigDir, executable, location = origUser, origExe, ""
		mu.Unlock()
	})
	userConfigDir = func() (string, error) { return appDir, nil }
	executable = func() (string, error) { return filepath.Join(exeDir, "kototype.exe"), nil }
	location = ""

	cfgFile := filepath.Join(appDir, "kototype", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfgFile), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"hotkey":"ctrl+alt+a", corrupt}`)
	if err := os.WriteFile(cfgFile, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := Load()
	if err == nil {
		t.Fatal("Load() on corrupt JSON returned nil error, want error")
	}
	if !strings.Contains(err.Error(), "config.json.corrupt") {
		t.Fatalf("error = %q, want mention of config.json.corrupt", err.Error())
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("error %v does not wrap *json.SyntaxError", err)
	}
	if !reflect.DeepEqual(got, Config{}) {
		t.Fatalf("Load() on corrupt JSON returned non-zero Config: %+v", got)
	}

	backupData, err := os.ReadFile(cfgFile + ".corrupt")
	if err != nil {
		t.Fatalf("backup file not created: %v", err)
	}
	if string(backupData) != string(raw) {
		t.Fatalf("backup content = %q, want %q", backupData, raw)
	}

	// Saving a fresh config must not remove the preserved .corrupt backup.
	if err := Save(Config{Hotkey: "ctrl+alt+z"}); err != nil {
		t.Fatalf("Save after corrupt load: %v", err)
	}
	if backupData, err = os.ReadFile(cfgFile + ".corrupt"); err != nil || string(backupData) != string(raw) {
		t.Fatalf("backup altered after Save: err=%v data=%q", err, backupData)
	}
}
