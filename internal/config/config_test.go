package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsAndOlderConfigFormats(t *testing.T) {
	paths := Paths{
		ConfigFile:       filepath.Join(t.TempDir(), "config.json"),
		DefaultOutputDir: filepath.Join(t.TempDir(), "out"),
	}
	defaults := Defaults(paths)
	if !defaults.DefaultTXT || !defaults.DefaultEPUB {
		t.Fatalf("default formats = %+v", defaults)
	}
	// A config written before DefaultTXT/DefaultEPUB existed must keep both on.
	legacy, _ := json.Marshal(map[string]any{"outputDir": paths.DefaultOutputDir, "sourceConcurrency": 3, "httpTimeoutSec": 15})
	if err := os.WriteFile(paths.ConfigFile, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(paths)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.DefaultTXT || !loaded.DefaultEPUB || loaded.SourceConcurrency != 3 {
		t.Fatalf("legacy config = %+v", loaded)
	}
	// Saving with both formats unchecked normalizes to TXT on.
	loaded.DefaultTXT, loaded.DefaultEPUB = false, false
	if err := Save(paths, loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(paths)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.DefaultTXT || reloaded.DefaultEPUB {
		t.Fatalf("normalized formats = TXT:%v EPUB:%v", reloaded.DefaultTXT, reloaded.DefaultEPUB)
	}
}

func TestResilienceSettingsDefaultsClampAndRoundTrip(t *testing.T) {
	paths := Paths{
		ConfigFile:       filepath.Join(t.TempDir(), "config.json"),
		DefaultOutputDir: filepath.Join(t.TempDir(), "out"),
	}
	defaults := Defaults(paths)
	if defaults.ChapterRetries != 2 || defaults.RequestIntervalMs != 200 || defaults.MaxBackoffSec != 30 ||
		!defaults.RotateUA || !defaults.AutoSwitchSource || defaults.MaxSourceSwitches != 3 {
		t.Fatalf("resilience defaults = %+v", defaults)
	}
	// Old config without new fields keeps defaults.
	legacy, _ := json.Marshal(map[string]any{"outputDir": paths.DefaultOutputDir})
	if err := os.WriteFile(paths.ConfigFile, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(paths)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ChapterRetries != 2 || loaded.RequestIntervalMs != 200 || !loaded.RotateUA || !loaded.AutoSwitchSource || loaded.MaxSourceSwitches != 3 {
		t.Fatalf("legacy load lost resilience defaults: %+v", loaded)
	}
	loaded.ChapterRetries = -3
	loaded.RequestIntervalMs = 99999
	loaded.MaxBackoffSec = 1
	loaded.MaxSourceSwitches = 99
	loaded.RotateUA = false
	loaded.AutoSwitchSource = false
	if err := Save(paths, loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(paths)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ChapterRetries != 0 || reloaded.RequestIntervalMs != 5000 || reloaded.MaxBackoffSec != 5 ||
		reloaded.MaxSourceSwitches != 5 || reloaded.RotateUA || reloaded.AutoSwitchSource {
		t.Fatalf("clamped settings = %+v", reloaded)
	}
}

func TestDefaultOutputDirIsBesideExecutable(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	want := filepath.Join(filepath.Dir(executable), "download")

	dir, err := DefaultOutputDir()
	if err != nil {
		t.Fatal(err)
	}
	if dir != want {
		t.Fatalf("DefaultOutputDir = %q, want %q", dir, want)
	}

	paths, err := DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	if paths.DefaultOutputDir != want {
		t.Fatalf("DefaultPaths().DefaultOutputDir = %q, want %q", paths.DefaultOutputDir, want)
	}
	if got := Defaults(paths).OutputDir; got != want {
		t.Fatalf("Defaults().OutputDir = %q, want %q", got, want)
	}
}

func TestLegacyOutputDirUpgradeAndCustomPreserved(t *testing.T) {
	// Isolate the legacy defaults so the host machine's real home never leaks in.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	legacyHome := t.TempDir()
	t.Setenv("LEGADO_TUI_HOME", legacyHome)

	configFile := filepath.Join(t.TempDir(), "config.json")
	newOut := filepath.Join(t.TempDir(), "download")
	paths := Paths{ConfigFile: configFile, DefaultOutputDir: newOut}

	for _, legacy := range []string{
		filepath.Join(home, "Downloads", "legado-tui"),
		filepath.Join(legacyHome, "downloads"),
	} {
		data, _ := json.Marshal(map[string]any{"outputDir": legacy})
		if err := os.WriteFile(configFile, data, 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(paths)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.OutputDir != newOut {
			t.Fatalf("legacy %q not upgraded: got %q", legacy, loaded.OutputDir)
		}
	}

	custom := filepath.Join(t.TempDir(), "my-books")
	data, _ := json.Marshal(map[string]any{"outputDir": custom})
	if err := os.WriteFile(configFile, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(paths)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.OutputDir != custom {
		t.Fatalf("custom output dir overwritten: got %q, want %q", loaded.OutputDir, custom)
	}
}
