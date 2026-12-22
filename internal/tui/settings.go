package tui

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"legado-tui/internal/config"
)

type settingKind int

const (
	settingText settingKind = iota
	settingToggle
	settingNumber
)

type settingField struct {
	key   string
	label string
	kind  settingKind
	desc  string
}

var settingFields = []settingField{
	{"outputDir", "输出目录", settingText, "下载导出文件的默认保存目录；确认面板里可以临时改单次任务。"},
	{"defaultTXT", "默认格式 TXT", settingToggle, "新任务默认勾选 TXT 格式；至少保留一种默认格式。"},
	{"defaultEPUB", "默认格式 EPUB", settingToggle, "新任务默认勾选 EPUB 3 格式；至少保留一种默认格式。"},
	{"proxy", "代理", settingText, "http/https/socks5/socks5h 代理；留空则跟随系统环境变量。"},
	{"sourceConcurrency", "每源并发数", settingNumber, "单个书源同时发出的请求数（1-8）；越大越快，也更容易被站点限流。"},
	{"httpTimeoutSec", "HTTP 超时（秒）", settingNumber, "单次网络请求的超时时间（5-180 秒）。"},
	{"chapterRetries", "章节重试次数", settingNumber, "单章遇到超时、限流、反爬或空正文时自动重试的次数（0-10）；永久错误不重试。"},
	{"requestIntervalMs", "请求间隔（毫秒）", settingNumber, "同一域名两次请求之间的基础间隔（0-5000 毫秒）；遇限流会自动放慢并在成功后恢复。"},
	{"maxBackoffSec", "最大退避（秒）", settingNumber, "单次重试/冷却等待的上限（5-120 秒）；服务端 Retry-After 也会受此限制。"},
	{"rotateUA", "轮换 User-Agent", settingToggle, "未显式设置 UA 的书源随机选择 UA，遇到反爬验证时切换；书源自定义 UA 不受影响。"},
	{"autoSwitchSource", "失败自动换源", settingToggle, "任务有失败章节时自动搜索其他启用书源，按章节标题匹配后继续下载并复用已完成缓存。"},
	{"maxSourceSwitches", "最多换源次数", settingNumber, "单个任务最多自动尝试的替代书源数量（0-5）；0 等同于关闭自动换源。"},
	{"embedImages", "嵌入正文图片", settingToggle, "EPUB 导出时把正文插图打包进去；TXT 不包含图片。"},
	{"embedCover", "嵌入封面", settingToggle, "EPUB 导出时抓取并嵌入封面图。"},
	{"txtBOM", "TXT 写入 BOM", settingToggle, "给 TXT 文件加 UTF-8 BOM，兼容一些老阅读软件。"},
	{"imageMaxMiB", "单图上限（MiB）", settingNumber, "单张图片允许的最大体积（1-64 MiB）；超过会跳过并给出警告。"},
}

type settingsModel struct {
	paths     config.Paths
	draft     config.Settings
	saved     config.Settings
	dirty     bool
	cursor    int
	cameFrom  sectionID
	errors    map[string]string
	formError string
}

func (s *settingsModel) init(saved config.Settings) {
	s.saved = saved
	s.draft = saved
	s.errors = map[string]string{}
	s.cursor = 0
	s.cameFrom = secSources
}

func (s *settingsModel) enter(saved config.Settings, cameFrom sectionID, paths config.Paths) {
	s.paths = paths
	s.cameFrom = cameFrom
	s.saved = saved
	if !s.dirty {
		s.draft = saved
	}
	if s.errors == nil {
		s.errors = map[string]string{}
	}
	if s.cursor < 0 || s.cursor >= len(settingFields) {
		s.cursor = 0
	}
}

func (s *settingsModel) markDirty() {
	s.dirty = s.draft != s.saved
}

func (s *settingsModel) clearFieldError(key string) {
	if s.errors != nil {
		delete(s.errors, key)
	}
	if s.formError != "" {
		s.formError = ""
	}
}

func (s *settingsModel) applyText(id, value string) {
	switch id {
	case "setting:outputDir":
		s.draft.OutputDir = strings.TrimSpace(value)
	case "setting:proxy":
		s.draft.Proxy = strings.TrimSpace(value)
	}
	s.clearFieldError(strings.TrimPrefix(id, "setting:"))
	s.markDirty()
}

func (s *settingsModel) toggle() {
	field := settingFields[s.cursor]
	key := field.key
	switch key {
	case "defaultTXT":
		if s.draft.DefaultTXT && !s.draft.DefaultEPUB {
			s.errors[key] = "至少保留一种默认格式"
			return
		}
		s.draft.DefaultTXT = !s.draft.DefaultTXT
	case "defaultEPUB":
		if s.draft.DefaultEPUB && !s.draft.DefaultTXT {
			s.errors[key] = "至少保留一种默认格式"
			return
		}
		s.draft.DefaultEPUB = !s.draft.DefaultEPUB
	case "embedImages":
		s.draft.EmbedImages = !s.draft.EmbedImages
	case "embedCover":
		s.draft.EmbedCover = !s.draft.EmbedCover
	case "txtBOM":
		s.draft.TXTBOM = !s.draft.TXTBOM
	case "rotateUA":
		s.draft.RotateUA = !s.draft.RotateUA
	case "autoSwitchSource":
		s.draft.AutoSwitchSource = !s.draft.AutoSwitchSource
	}
	s.clearFieldError(key)
	s.markDirty()
}

func (s *settingsModel) adjustNumber(delta int) {
	field := settingFields[s.cursor]
	if field.kind != settingNumber {
		return
	}
	switch field.key {
	case "sourceConcurrency":
		next := s.draft.SourceConcurrency + delta
		if next < 1 {
			next = 1
		}
		if next > 8 {
			next = 8
		}
		s.draft.SourceConcurrency = next
	case "httpTimeoutSec":
		next := s.draft.HTTPTimeoutSec + delta*5
		if next < 5 {
			next = 5
		}
		if next > 180 {
			next = 180
		}
		s.draft.HTTPTimeoutSec = next
	case "imageMaxMiB":
		next := s.draft.ImageMaxMiB + delta
		if next < 1 {
			next = 1
		}
		if next > 64 {
			next = 64
		}
		s.draft.ImageMaxMiB = next
	case "chapterRetries":
		next := s.draft.ChapterRetries + delta
		if next < 0 {
			next = 0
		}
		if next > 10 {
			next = 10
		}
		s.draft.ChapterRetries = next
	case "requestIntervalMs":
		next := s.draft.RequestIntervalMs + delta*50
		if next < 0 {
			next = 0
		}
		if next > 5000 {
			next = 5000
		}
		s.draft.RequestIntervalMs = next
	case "maxBackoffSec":
		next := s.draft.MaxBackoffSec + delta*5
		if next < 5 {
			next = 5
		}
		if next > 120 {
			next = 120
		}
		s.draft.MaxBackoffSec = next
	case "maxSourceSwitches":
		next := s.draft.MaxSourceSwitches + delta
		if next < 0 {
			next = 0
		}
		if next > 5 {
			next = 5
		}
		s.draft.MaxSourceSwitches = next
	}
	s.clearFieldError(field.key)
	s.markDirty()
}

// applyNumberText sets a numeric field from typed text and validates the
// same range as the +/- controls.
func (s *settingsModel) applyNumberText(key, value string) error {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("请输入整数")
	}
	switch key {
	case "sourceConcurrency":
		if n < 1 || n > 8 {
			return fmt.Errorf("每源并发数必须在 1 到 8 之间")
		}
		s.draft.SourceConcurrency = n
	case "httpTimeoutSec":
		if n < 5 || n > 180 {
			return fmt.Errorf("HTTP 超时必须在 5 到 180 秒之间")
		}
		s.draft.HTTPTimeoutSec = n
	case "imageMaxMiB":
		if n < 1 || n > 64 {
			return fmt.Errorf("单图上限必须在 1 到 64 MiB 之间")
		}
		s.draft.ImageMaxMiB = n
	case "chapterRetries":
		if n < 0 || n > 10 {
			return fmt.Errorf("章节重试次数必须在 0 到 10 之间")
		}
		s.draft.ChapterRetries = n
	case "requestIntervalMs":
		if n < 0 || n > 5000 {
			return fmt.Errorf("请求间隔必须在 0 到 5000 毫秒之间")
		}
		s.draft.RequestIntervalMs = n
	case "maxBackoffSec":
		if n < 5 || n > 120 {
			return fmt.Errorf("最大退避必须在 5 到 120 秒之间")
		}
		s.draft.MaxBackoffSec = n
	case "maxSourceSwitches":
		if n < 0 || n > 5 {
			return fmt.Errorf("最多换源次数必须在 0 到 5 之间")
		}
		s.draft.MaxSourceSwitches = n
	default:
		return fmt.Errorf("未知数值字段")
	}
	s.clearFieldError(key)
	s.markDirty()
	return nil
}

func (s *settingsModel) fieldValue(key string) string {
	value := settingValueText(s.draft, key)
	if value == "（未设置，使用系统环境）" {
		return ""
	}
	return value
}

// ensureWritableDir makes sure the configured output directory can actually be
// created and written before saving settings.
func ensureWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("路径不是目录")
	}
	file, err := os.CreateTemp(dir, ".legado-write-test-*")
	if err != nil {
		return err
	}
	name := file.Name()
	_ = file.Close()
	_ = os.Remove(name)
	return nil
}

func validateSettings(draft config.Settings) (string, error) {
	if strings.TrimSpace(draft.OutputDir) == "" {
		return "outputDir", fmt.Errorf("输出目录不能为空")
	}
	if !draft.DefaultTXT && !draft.DefaultEPUB {
		return "defaultTXT", fmt.Errorf("至少选择一种默认格式")
	}
	if proxy := strings.TrimSpace(draft.Proxy); proxy != "" {
		parsed, err := url.Parse(proxy)
		if err != nil || parsed.Host == "" {
			return "proxy", fmt.Errorf("代理地址无效，应类似 http://127.0.0.1:7890 或 socks5://127.0.0.1:1080")
		}
		switch strings.ToLower(parsed.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			return "proxy", fmt.Errorf("代理只支持 http、https、socks5 或 socks5h")
		}
	}
	if draft.SourceConcurrency < 1 || draft.SourceConcurrency > 8 {
		return "sourceConcurrency", fmt.Errorf("每源并发数必须在 1 到 8 之间")
	}
	if draft.HTTPTimeoutSec < 5 || draft.HTTPTimeoutSec > 180 {
		return "httpTimeoutSec", fmt.Errorf("HTTP 超时必须在 5 到 180 秒之间")
	}
	if draft.ImageMaxMiB < 1 || draft.ImageMaxMiB > 64 {
		return "imageMaxMiB", fmt.Errorf("单图上限必须在 1 到 64 MiB 之间")
	}
	if draft.ChapterRetries < 0 || draft.ChapterRetries > 10 {
		return "chapterRetries", fmt.Errorf("章节重试次数必须在 0 到 10 之间")
	}
	if draft.RequestIntervalMs < 0 || draft.RequestIntervalMs > 5000 {
		return "requestIntervalMs", fmt.Errorf("请求间隔必须在 0 到 5000 毫秒之间")
	}
	if draft.MaxBackoffSec < 5 || draft.MaxBackoffSec > 120 {
		return "maxBackoffSec", fmt.Errorf("最大退避必须在 5 到 120 秒之间")
	}
	if draft.MaxSourceSwitches < 0 || draft.MaxSourceSwitches > 5 {
		return "maxSourceSwitches", fmt.Errorf("最多换源次数必须在 0 到 5 之间")
	}
	return "", nil
}

func (s *settingsModel) validate() error {
	key, err := validateSettings(s.draft)
	if err != nil {
		return err
	}
	_ = key
	return nil
}

// save validates and persists the draft, then makes it the default for new
// searches and tasks. Existing queued tasks keep their frozen export options.
func (s *settingsModel) save(a *App) error {
	field, err := validateSettings(s.draft)
	if err != nil {
		s.errors[field] = err.Error()
		s.formError = err.Error()
		return err
	}
	if err := ensureWritableDir(strings.TrimSpace(s.draft.OutputDir)); err != nil {
		s.errors["outputDir"] = "输出目录不可写: " + err.Error()
		s.formError = s.errors["outputDir"]
		return fmt.Errorf("%s", s.formError)
	}
	if err := config.Save(a.paths, s.draft); err != nil {
		s.formError = "保存配置文件失败: " + err.Error()
		return err
	}
	a.manager.SetSettings(s.draft)
	a.savedSettings = s.draft
	s.saved = s.draft
	s.draft = s.saved
	s.dirty = false
	s.errors = map[string]string{}
	s.formError = ""
	a.setNotice("ok", "设置已保存；新任务和之后的搜索会使用新设置，已入队任务保持原导出参数")
	return nil
}

func (s *settingsModel) discard() {
	s.draft = s.saved
	s.dirty = false
	s.errors = map[string]string{}
	s.formError = ""
}

func (s *settingsModel) resetDraft(paths config.Paths) {
	s.draft = config.Defaults(paths)
	s.errors = map[string]string{}
	s.formError = ""
	s.markDirty()
}

func (a *App) updateSettings(msg tea.KeyMsg) tea.Cmd {
	s := &a.settings
	key := msg.String()
	field := settingFields[s.cursor]
	switch key {
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < len(settingFields)-1 {
			s.cursor++
		}
	case "enter", " ":
		if field.kind == settingText {
			initial := ""
			label := ""
			switch field.key {
			case "outputDir":
				initial = s.draft.OutputDir
				label = "输出目录（不能为空）:"
			case "proxy":
				initial = s.draft.Proxy
				label = "代理地址（http://、https:// 或 socks5://；留空使用系统环境）:"
			}
			a.openInputOverlay("setting:"+field.key, "编辑"+field.label, label, initial, false)
		} else if field.kind == settingToggle {
			s.toggle()
		} else if field.kind == settingNumber {
			label := field.label
			switch field.key {
			case "sourceConcurrency":
				label = "每源并发数（1-8）:"
			case "httpTimeoutSec":
				label = "HTTP 超时秒数（5-180）:"
			case "imageMaxMiB":
				label = "单图上限 MiB（1-64）:"
			case "chapterRetries":
				label = "章节重试次数（0-10）:"
			case "requestIntervalMs":
				label = "请求间隔毫秒（0-5000）:"
			case "maxBackoffSec":
				label = "最大退避秒数（5-120）:"
			case "maxSourceSwitches":
				label = "最多换源次数（0-5）:"
			}
			a.openInputOverlay("setting:number:"+field.key, "编辑"+field.label, label, s.fieldValue(field.key), false)
		}
	case "left", "-", "_":
		if field.kind == settingNumber {
			s.adjustNumber(-1)
		}
	case "right", "+", "=":
		if field.kind == settingNumber {
			s.adjustNumber(1)
		}
	case "s":
		if err := s.save(a); err != nil {
			a.setNotice("err", "设置校验失败: "+err.Error())
		}
	case "R":
		a.openDangerConfirmOverlay("resetSettings", "恢复默认设置", []string{
			"把所有设置字段恢复为默认值？",
			"这只会修改当前草稿；按 s 保存后才会写入配置。",
		}, "", 0, false)
	case "y":
		label := field.label
		a.copyValue(label, s.fieldValue(field.key))
	case "O":
		if err := a.openPath(strings.TrimSpace(s.draft.OutputDir)); err != nil {
			a.setNotice("err", "无法打开输出目录: "+err.Error()+"；路径: "+s.draft.OutputDir)
		} else {
			a.setNotice("ok", "已请求打开输出目录: "+s.draft.OutputDir)
		}
	case "o":
		if err := a.openPath(a.sourceDir); err != nil {
			a.setNotice("err", "无法打开书源目录: "+err.Error()+"；路径: "+a.sourceDir)
		} else {
			a.setNotice("ok", "已请求打开书源目录: "+a.sourceDir)
		}
	case "esc":
		if s.dirty {
			a.openSettingsDirtyOverlay(false)
			return nil
		}
		target := s.cameFrom
		if target == secSettings {
			target = secSources
		}
		a.switchSection(target)
	}
	return nil
}

func settingValueText(settings config.Settings, key string) string {
	switch key {
	case "outputDir":
		return settings.OutputDir
	case "proxy":
		if strings.TrimSpace(settings.Proxy) == "" {
			return "（未设置，使用系统环境）"
		}
		return settings.Proxy
	case "sourceConcurrency":
		return fmt.Sprintf("%d", settings.SourceConcurrency)
	case "httpTimeoutSec":
		return fmt.Sprintf("%d", settings.HTTPTimeoutSec)
	case "imageMaxMiB":
		return fmt.Sprintf("%d", settings.ImageMaxMiB)
	case "chapterRetries":
		return fmt.Sprintf("%d", settings.ChapterRetries)
	case "requestIntervalMs":
		return fmt.Sprintf("%d", settings.RequestIntervalMs)
	case "maxBackoffSec":
		return fmt.Sprintf("%d", settings.MaxBackoffSec)
	case "maxSourceSwitches":
		return fmt.Sprintf("%d", settings.MaxSourceSwitches)
	case "defaultTXT", "defaultEPUB", "embedImages", "embedCover", "txtBOM", "rotateUA", "autoSwitchSource":
		value := false
		switch key {
		case "defaultTXT":
			value = settings.DefaultTXT
		case "defaultEPUB":
			value = settings.DefaultEPUB
		case "embedImages":
			value = settings.EmbedImages
		case "embedCover":
			value = settings.EmbedCover
		case "txtBOM":
			value = settings.TXTBOM
		case "rotateUA":
			value = settings.RotateUA
		case "autoSwitchSource":
			value = settings.AutoSwitchSource
		}
		if value {
			return "[开]"
		}
		return "[关]"
	}
	return ""
}

func (s *settingsModel) view(a *App, width, bodyHeight int) []string {
	title := styleHead.Render("设置")
	if s.dirty {
		title += styleWarn.Render("   有未保存修改（按 s 保存）")
	} else {
		title += styleDim.Render("   已保存")
	}
	lines := []string{title, ""}
	fieldRows := bodyHeight - 9 // title, blank, desc, blank, path footer (4), action bar
	if fieldRows < 2 {
		fieldRows = 2
	}
	start, end := window(len(settingFields), s.cursor, fieldRows)
	for i := start; i < end; i++ {
		field := settingFields[i]
		prefix := "  "
		if i == s.cursor {
			prefix = "▶ "
		}
		value := settingValueText(s.draft, field.key)
		if field.kind == settingNumber {
			value += "  (←→ 调整)"
		}
		row := prefix + padRight(field.label, 20) + "  " + value
		if message := s.errors[field.key]; message != "" {
			row += "   ! " + message
		}
		a.markHit(0, len(lines), width, hitTarget{kind: hitSetting, index: i})
		if i == s.cursor {
			lines = append(lines, fillSelected(row, true, width))
		} else {
			lines = append(lines, truncate(row, width))
		}
	}
	for len(lines) < 2+fieldRows {
		lines = append(lines, "")
	}
	desc := ""
	if s.cursor >= 0 && s.cursor < len(settingFields) {
		desc = settingFields[s.cursor].desc
	}
	if desc != "" {
		lines = append(lines, styleHelp.Render(truncate("说明: "+desc, width)))
	}
	lines = append(lines, "")
	footer := []string{"书源目录: " + a.sourceDir, "配置文件: " + a.paths.ConfigFile, "数据文件: " + a.paths.DBFile, "缓存目录: " + a.paths.CacheDir}
	pathValues := []string{a.sourceDir, a.paths.ConfigFile, a.paths.DBFile, a.paths.CacheDir}
	if s.formError != "" {
		footer[0] = "! " + s.formError
		lines = append(lines, styleErr.Render(truncate(footer[0], width)))
		for i, line := range []string{"书源目录: " + a.sourceDir, "数据文件: " + a.paths.DBFile, "缓存目录: " + a.paths.CacheDir} {
			row := len(lines)
			lines = append(lines, styleDim.Render(truncate(line, width)))
			value := pathValues[i+1]
			if value != "" {
				a.markHit(0, row, width, hitTarget{kind: hitCopyPath, key: value})
			}
		}
	} else {
		for i, line := range footer {
			row := len(lines)
			lines = append(lines, styleDim.Render(truncate(line, width)))
			value := pathValues[i]
			if value != "" {
				a.markHit(0, row, width, hitTarget{kind: hitCopyPath, key: value})
			}
		}
	}
	// Footer paths may exceed the body by one line on very small terminals;
	// clipLines in the root view normalizes the final height.
	lines = append(lines, a.renderBar([]barButton{
		{label: "编辑 / 切换", hint: "Enter", action: "enter", primary: true},
		{label: "保存", hint: "s", action: "s"},
		{label: "复制值", hint: "y", action: "y"},
		{label: "恢复默认", hint: "R", action: "R"},
		{label: "书源目录", hint: "o", action: "o"},
		{label: "返回", hint: "Esc", action: "esc"},
	}, len(lines), width))
	return clipLines(lines, width, bodyHeight)
}

func (s *settingsModel) hints(a *App) (string, string) {
	return "↑↓ 选择字段   Enter 编辑/切换   ←→ 调整数值   s 保存   R 恢复默认   y 复制值   o 打开书源目录   O 打开输出目录   Esc 返回   ? 帮助",
		"Enter 编辑   s 保存   R 默认   y 复制   Esc 返回   ? 帮助"
}
