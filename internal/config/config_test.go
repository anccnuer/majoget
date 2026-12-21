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
