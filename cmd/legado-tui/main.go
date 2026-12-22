package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"legado-tui/internal/config"
	"legado-tui/internal/jobs"
	"legado-tui/internal/source"
	"legado-tui/internal/sourceclient"
	"legado-tui/internal/store"
	"legado-tui/internal/tui"
)

// version is stamped at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	sourceOverride := flag.String("source-dir", "", "书源目录（默认是可执行文件旁的 source 目录）")
	showVersion := flag.Bool("version", false, "显示版本")
	themeMode := flag.String("theme", "auto", "配色主题：auto、dark 或 light")
	noColor := flag.Bool("no-color", false, "禁用颜色输出（也支持 NO_COLOR 环境变量）")
	flag.Parse()
	if *showVersion {
		fmt.Println("legado-tui", version)
		return
	}
	tui.SetTheme(*themeMode)
	if *noColor || strings.TrimSpace(os.Getenv("NO_COLOR")) != "" {
		lipgloss.SetColorProfile(termenv.Ascii)
	}
	if err := run(*sourceOverride); err != nil {
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		os.Exit(1)
	}
}

func run(sourceOverride string) error {
	paths, err := config.DefaultPaths()
	if err != nil {
		return fmt.Errorf("无法确定配置目录: %w", err)
	}
	settings, loadErr := config.Load(paths)
	if loadErr != nil {
		fmt.Fprintln(os.Stderr, "配置文件读取失败，已使用默认设置:", loadErr)
	}
	// Best effort: make the default export directory (beside the executable)
	// visible before the first download. Export itself retries and reports any
	// real failure, so a read-only location is not fatal here.
	if dir := settings.OutputDir; dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "无法创建输出目录 %s: %v\n", dir, err)
		}
	}
	sourceDir, err := source.ResolveDir(sourceOverride)
	if err != nil {
		return fmt.Errorf("无法确定书源目录: %w", err)
	}
	st, err := store.Open(paths.DBFile)
	if err != nil {
		return err
	}
	defer st.Close()

	if recovered, err := st.RecoverInterrupted(); err != nil {
		return fmt.Errorf("恢复中断任务失败: %w", err)
	} else if recovered > 0 {
		fmt.Fprintf(os.Stderr, "已将 %d 个上次中断的任务标记为暂停，可在“下载”页继续。\n", recovered)
	}

	limiter := sourceclient.NewLimiter(settings)
	manager := jobs.NewManager(st, paths.CacheDir, sourceDir, settings, limiter)
	manager.Start()
	defer manager.Close()

	model, err := tui.New(st, manager, paths, settings, sourceDir, limiter, openPath)
	if err != nil {
		return err
	}
	// Cell-motion mouse reporting powers clickable tabs, rows and dialog
	// buttons; wheel events scroll lists and dialogs.
	program := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := program.Run(); err != nil {
		return err
	}
	fmt.Println("已退出。未完成的下载任务已保存，可在下次启动后继续。")
	return nil
}

// openPath opens a folder in the platform file manager using fixed arguments,
// never through a shell. Explorer returns a non-zero exit code even on success,
// so only starting the process is reported as an error.
func openPath(path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("路径不存在: %s", path)
	}
	var command string
	var args []string
	switch runtime.GOOS {
	case "windows":
		command, args = "explorer.exe", []string{path}
	case "darwin":
		command, args = "open", []string{path}
	case "linux", "freebsd":
		command, args = "xdg-open", []string{path}
	default:
		return fmt.Errorf("当前系统不支持自动打开文件夹，请手动前往: %s", path)
	}
	cmd := exec.Command(command, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
