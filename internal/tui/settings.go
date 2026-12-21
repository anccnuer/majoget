package tui

import (
	"fmt"
	"net/url"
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
}

var settingFields = []settingField{
	{"outputDir", "输出目录", settingText},
	{"defaultTXT", "默认格式 TXT", settingToggle},
	{"defaultEPUB", "默认格式 EPUB", settingToggle},
	{"proxy", "代理", settingText},
	{"sourceConcurrency", "每源并发数", settingNumber},
	{"httpTimeoutSec", "HTTP 超时（秒）", settingNumber},
	{"embedImages", "嵌入正文图片", settingToggle},
	{"embedCover", "嵌入封面", settingToggle},
	{"txtBOM", "TXT 写入 BOM", settingToggle},
	{"imageMaxMiB", "单图上限（MiB）", settingNumber},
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
	}
	s.clearFieldError(field.key)
	s.markDirty()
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
		a.openConfirmOverlay("resetSettings", "恢复默认设置", []string{
			"把所有设置字段恢复为默认值？",
			"这只会修改当前草稿；按 s 保存后才会写入配置。",
		}, "", 0, false)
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
	case "defaultTXT", "defaultEPUB", "embedImages", "embedCover", "txtBOM":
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
	fieldRows := bodyHeight - 8 // title, blank, blank, path footer (4), action bar
	if fieldRows < 3 {
		fieldRows = 3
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
	lines = append(lines, "")
	footer := []string{"书源目录: " + a.sourceDir, "配置文件: " + a.paths.ConfigFile, "数据文件: " + a.paths.DBFile, "缓存目录: " + a.paths.CacheDir}
	if s.formError != "" {
		footer[0] = "! " + s.formError
		lines = append(lines, styleErr.Render(truncate(footer[0], width)))
		lines = append(lines, styleDim.Render(truncate("书源目录: "+a.sourceDir, width)))
		lines = append(lines, styleDim.Render(truncate("数据文件: "+a.paths.DBFile, width)))
		lines = append(lines, styleDim.Render(truncate("缓存目录: "+a.paths.CacheDir, width)))
	} else {
		for _, line := range footer {
			lines = append(lines, styleDim.Render(truncate(line, width)))
		}
	}
	// Footer paths may exceed the body by one line on very small terminals;
	// clipLines in the root view normalizes the final height.
	lines = append(lines, a.renderBar([]barButton{
		{label: "编辑 / 切换", hint: "Enter", action: "enter", primary: true},
		{label: "保存", hint: "s", action: "s"},
		{label: "恢复默认", hint: "R", action: "R"},
		{label: "书源目录", hint: "o", action: "o"},
		{label: "返回", hint: "Esc", action: "esc"},
	}, len(lines), width))
	return clipLines(lines, width, bodyHeight)
}

func (s *settingsModel) hints(a *App) (string, string) {
	return "↑↓ 选择字段   Enter 编辑/切换   ←→ 调整数值   s 保存   R 恢复默认   o 打开书源目录   Esc 返回   ? 帮助",
		"Enter 编辑   s 保存   R 默认   Esc 返回   ? 帮助"
}
