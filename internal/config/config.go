package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type Paths struct {
	ConfigFile       string
	DBFile           string
	CacheDir         string
	DefaultOutputDir string
}

type Settings struct {
	OutputDir         string `json:"outputDir"`
	SourceConcurrency int    `json:"sourceConcurrency"`
	HTTPTimeoutSec    int    `json:"httpTimeoutSec"`
	Proxy             string `json:"proxy,omitempty"`
	EmbedImages       bool   `json:"embedImages"`
	EmbedCover        bool   `json:"embedCover"`
	TXTBOM            bool   `json:"txtBom"`
	ImageMaxMiB       int    `json:"imageMaxMiB"`
	DefaultTXT        bool   `json:"defaultTxt"`
	DefaultEPUB       bool   `json:"defaultEpub"`
}

func DefaultPaths() (Paths, error) {
	if home := strings.TrimSpace(os.Getenv("LEGADO_TUI_HOME")); home != "" {
		absolute, err := filepath.Abs(home)
		if err != nil {
			return Paths{}, err
		}
		return Paths{
			ConfigFile:       filepath.Join(absolute, "config.json"),
			DBFile:           filepath.Join(absolute, "state.db"),
			CacheDir:         filepath.Join(absolute, "cache"),
			DefaultOutputDir: filepath.Join(absolute, "downloads"),
		}, nil
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return Paths{}, err
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil || cacheDir == "" {
		cacheDir = configDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = configDir
	}
	appConfig := filepath.Join(configDir, "legado-tui")
	return Paths{
		ConfigFile:       filepath.Join(appConfig, "config.json"),
		DBFile:           filepath.Join(appConfig, "state.db"),
		CacheDir:         filepath.Join(cacheDir, "legado-tui", "cache"),
		DefaultOutputDir: filepath.Join(home, "Downloads", "legado-tui"),
	}, nil
}

func Defaults(paths Paths) Settings {
	return Settings{
		OutputDir:         paths.DefaultOutputDir,
		SourceConcurrency: 2,
		HTTPTimeoutSec:    20,
		EmbedImages:       true,
		EmbedCover:        true,
		ImageMaxMiB:       8,
		DefaultTXT:        true,
		DefaultEPUB:       true,
	}
}

func Load(paths Paths) (Settings, error) {
	settings := Defaults(paths)
	data, err := os.ReadFile(paths.ConfigFile)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return Defaults(paths), err
	}
	settings = normalize(settings, paths)
	return settings, nil
}

func normalize(settings Settings, paths Paths) Settings {
	if settings.OutputDir == "" {
		settings.OutputDir = paths.DefaultOutputDir
	}
	if settings.SourceConcurrency < 1 {
		settings.SourceConcurrency = 1
	}
	if settings.SourceConcurrency > 8 {
		settings.SourceConcurrency = 8
	}
	if settings.HTTPTimeoutSec < 5 {
		settings.HTTPTimeoutSec = 5
	}
	if settings.HTTPTimeoutSec > 180 {
		settings.HTTPTimeoutSec = 180
	}
	if settings.ImageMaxMiB < 1 {
		settings.ImageMaxMiB = 1
	}
	if settings.ImageMaxMiB > 64 {
		settings.ImageMaxMiB = 64
	}
	if !settings.DefaultTXT && !settings.DefaultEPUB {
		settings.DefaultTXT = true
	}
	return settings
}

func Save(paths Paths, settings Settings) error {
	settings = normalize(settings, paths)
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(paths.ConfigFile), 0o755); err != nil {
		return err
	}
	temp := paths.ConfigFile + ".tmp"
	if err := os.WriteFile(temp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(temp, paths.ConfigFile); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}
