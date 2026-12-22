package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

	ChapterRetries    int  `json:"chapterRetries"`
	RequestIntervalMs int  `json:"requestIntervalMs"`
	MaxBackoffSec     int  `json:"maxBackoffSec"`
	RotateUA          bool `json:"rotateUA"`
	AutoSwitchSource  bool `json:"autoSwitchSource"`
	MaxSourceSwitches int  `json:"maxSourceSwitches"`
}

// DefaultOutputDir is the export directory used when the user has not chosen
// one: a "download" folder beside the executable. Like the source directory it
// never depends on the process working directory.
func DefaultOutputDir() (string, error) {
	dir, err := executableDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "download"), nil
}

func executableDir() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("无法定位程序自身: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	absolute, err := filepath.Abs(executable)
	if err != nil {
		return "", fmt.Errorf("无法解析程序路径: %w", err)
	}
	return filepath.Dir(absolute), nil
}

// legacyOutputDirs lists the export directories earlier versions used as
// defaults. A stored setting that still points at one of them was never
// customised, so it is upgraded to the directory beside the executable.
func legacyOutputDirs() []string {
	dirs := make([]string, 0, 2)
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		dirs = append(dirs, filepath.Join(home, "Downloads", "legado-tui"))
	}
	if home := strings.TrimSpace(os.Getenv("LEGADO_TUI_HOME")); home != "" {
		if absolute, err := filepath.Abs(home); err == nil {
			dirs = append(dirs, filepath.Join(absolute, "downloads"))
		}
	}
	return dirs
}

func isLegacyOutputDir(dir string) bool {
	dir = filepath.Clean(strings.TrimSpace(dir))
	for _, legacy := range legacyOutputDirs() {
		if samePath(dir, filepath.Clean(legacy)) {
			return true
		}
	}
	return false
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func DefaultPaths() (Paths, error) {
	outputDir, err := DefaultOutputDir()
	if err != nil {
		return Paths{}, err
	}
	if home := strings.TrimSpace(os.Getenv("LEGADO_TUI_HOME")); home != "" {
		absolute, err := filepath.Abs(home)
		if err != nil {
			return Paths{}, err
		}
		return Paths{
			ConfigFile:       filepath.Join(absolute, "config.json"),
			DBFile:           filepath.Join(absolute, "state.db"),
			CacheDir:         filepath.Join(absolute, "cache"),
			DefaultOutputDir: outputDir,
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
	appConfig := filepath.Join(configDir, "legado-tui")
	return Paths{
		ConfigFile:       filepath.Join(appConfig, "config.json"),
		DBFile:           filepath.Join(appConfig, "state.db"),
		CacheDir:         filepath.Join(cacheDir, "legado-tui", "cache"),
		DefaultOutputDir: outputDir,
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
		ChapterRetries:    2,
		RequestIntervalMs: 200,
		MaxBackoffSec:     30,
		RotateUA:          true,
		AutoSwitchSource:  true,
		MaxSourceSwitches: 3,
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
	if settings.OutputDir == "" || isLegacyOutputDir(settings.OutputDir) {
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
	if settings.ChapterRetries < 0 {
		settings.ChapterRetries = 0
	}
	if settings.ChapterRetries > 10 {
		settings.ChapterRetries = 10
	}
	if settings.RequestIntervalMs < 0 {
		settings.RequestIntervalMs = 0
	}
	if settings.RequestIntervalMs > 5000 {
		settings.RequestIntervalMs = 5000
	}
	if settings.MaxBackoffSec < 5 {
		settings.MaxBackoffSec = 5
	}
	if settings.MaxBackoffSec > 120 {
		settings.MaxBackoffSec = 120
	}
	if settings.MaxSourceSwitches < 0 {
		settings.MaxSourceSwitches = 0
	}
	if settings.MaxSourceSwitches > 5 {
		settings.MaxSourceSwitches = 5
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
