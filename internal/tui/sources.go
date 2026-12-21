package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"legado-tui/internal/catalog"
	"legado-tui/internal/config"
	"legado-tui/internal/source"
	"legado-tui/internal/sourcefetch"
)

type sourcesModel struct {
	selectedURL string
	filter      string
	filtering   bool

	testing     bool
	testGen     int
	testCh      chan sourceTestMsg
	testCancel  context.CancelFunc
	testTotal   int
	testDone    int
	testResults []sourceTestResult
}

func (s *sourcesModel) init() {}

func (s *sourcesModel) sync(cat *catalog.Catalog) {
	if cat == nil || len(cat.Entries) == 0 {
		s.selectedURL = ""
		return
	}
	for _, entry := range cat.Entries {
		if entry.Source.BookSourceURL == s.selectedURL {
			return
		}
	}
	s.selectedURL = cat.Entries[0].Source.BookSourceURL
}

type importDoneMsg struct {
	input       string
	origin      string
	fromNetwork bool
	bytes       int
	parsed      []source.ParsedSource
	issues      []source.Issue
	err         error
}

func sourceIssueText(issue source.Issue) string {
	prefix := ""
	if issue.File != "" {
		prefix = issue.File
		if issue.Index >= 0 {
			prefix += fmt.Sprintf("[%d]", issue.Index)
		}
		prefix += ": "
	} else if issue.URL != "" {
		prefix = issue.URL + ": "
	}
	kind := ""
	if issue.Kind != "" {
		kind = "[" + issue.Kind + "] "
	}
	return prefix + kind + issue.Message
}

func (a *App) sourceIssueLines() []string {
	if len(a.catalog.Issues) == 0 {
		return []string{"没有书源问题。"}
	}
	lines := []string{fmt.Sprintf("共 %d 个问题：", len(a.catalog.Issues)), ""}
	for _, issue := range a.catalog.Issues {
		prefix := "! "
		if issue.Blocking {
			prefix = "✗ "
		}
		lines = append(lines, prefix+sourceIssueText(issue))
	}
	return lines
}

func sourceMatchesFilter(entry catalog.Entry, filter string) bool {
	needle := strings.ToLower(strings.TrimSpace(filter))
	if needle == "" {
		return true
	}
	state := "启用"
	if !entry.Enabled {
		state = "禁用"
	}
	origin := "目录 source 文件"
	if entry.Manual {
		origin = "手动 手动导入"
	}
	haystack := strings.Join([]string{
		entry.Source.BookSourceName, entry.Source.BookSourceURL, entry.Source.BookSourceGroup,
		string(entry.Capability.Level), strings.Join(entry.Capability.Reasons, " "), state, origin,
	}, " ")
	return strings.Contains(strings.ToLower(haystack), needle)
}

// filteredSourceIndices returns catalog indexes that match the current filter.
func (s *sourcesModel) filteredSourceIndices(a *App) []int {
	if a.catalog == nil {
		return nil
	}
	out := make([]int, 0, len(a.catalog.Entries))
	for i, entry := range a.catalog.Entries {
		if sourceMatchesFilter(entry, s.filter) {
			out = append(out, i)
		}
	}
	return out
}

func (a *App) selectedSource() (int, bool) {
	s := &a.sources
	if a.catalog == nil || len(a.catalog.Entries) == 0 {
		return -1, false
	}
	visible := s.filteredSourceIndices(a)
	if len(visible) == 0 {
		return -1, false
	}
	for _, i := range visible {
		if a.catalog.Entries[i].Source.BookSourceURL == s.selectedURL {
			return i, true
		}
	}
	s.selectedURL = a.catalog.Entries[visible[0]].Source.BookSourceURL
	return visible[0], true
}

func (a *App) setSourceEnabled(url string, enabled bool) error {
	value := enabled
	if err := a.st.SetSourceEnabled(url, &value); err != nil {
		return err
	}
	return a.reloadCatalog()
}

func (a *App) deleteManualSource(url string) error {
	if err := a.st.DeleteManualSource(url); err != nil {
		return err
	}
	if err := a.reloadCatalog(); err != nil {
		return err
	}
	if a.catalog != nil {
		a.sources.sync(a.catalog)
	}
	a.setNotice("ok", "已删除手动导入的书源；source 目录里的文件没有改动")
	return nil
}

func (a *App) enterScopedSearch(sourceURL string) {
	if a.catalog == nil {
		a.setNotice("err", "书源列表尚未加载")
		return
	}
	entry, ok := a.catalog.Find(sourceURL)
	if !ok {
		a.setNotice("err", "书源已不在列表中")
		return
	}
	if !entry.Enabled {
		a.setNotice("err", "书源尚未启用")
		return
	}
	if entry.Capability.Level == source.SupportUnsupported {
		a.setNotice("err", "书源不受支持: "+strings.Join(entry.Capability.Reasons, "；"))
		return
	}
	if a.section != secFind {
		a.prevSection = a.section
	}
	a.find.beginScoped(a, sourceURL)
	a.section = secFind
	a.setNotice("", fmt.Sprintf("搜索范围已设为仅《%s》；输入关键词后按 Enter", entry.Source.BookSourceName))
}

func (a *App) rescanSources() {
	if err := a.reloadCatalog(); err != nil {
		a.setNotice("err", "重新扫描失败: "+err.Error())
		return
	}
	if len(a.catalog.Issues) > 0 {
		a.setNotice("warn", fmt.Sprintf("已重扫 source 目录：%d 条书源，%d 个问题可按 v 查看", len(a.catalog.Entries), len(a.catalog.Issues)))
	} else {
		a.setNotice("ok", fmt.Sprintf("已重扫 source 目录：%d 条书源", len(a.catalog.Entries)))
	}
}

func (a *App) openSourceDir() {
	if err := a.openPath(a.sourceDir); err != nil {
		a.setNotice("err", "无法打开书源目录: "+err.Error()+"；路径: "+a.sourceDir)
		return
	}
	a.setNotice("ok", "已请求打开书源目录: "+a.sourceDir)
}

func (a *App) updateSources(msg tea.KeyMsg) tea.Cmd {
	s := &a.sources
	key := msg.String()
	if key == "esc" && s.testing {
		a.cancelSourceTest()
		return nil
	}
	// Inline filter editing: / starts it, Enter keeps the filter, Esc clears it.
	if s.filtering {
		switch msg.Type {
		case tea.KeyEsc:
			s.filter = ""
			s.filtering = false
			return nil
		case tea.KeyEnter:
			s.filtering = false
			return nil
		case tea.KeyBackspace:
			runes := []rune(s.filter)
			if len(runes) > 0 {
				runes = runes[:len(runes)-1]
			}
			s.filter = string(runes)
			if s.filter == "" {
				s.filtering = false
			}
			return nil
		case tea.KeyRunes:
			if !msg.Alt {
				s.filter += string(msg.Runes)
			}
			return nil
		case tea.KeySpace:
			s.filter += " "
			return nil
		}
		if key == "ctrl+u" {
			s.filter = ""
			s.filtering = false
		}
		return nil
	}
	if key == "/" {
		s.filtering = true
		return nil
	}
	idx, ok := a.selectedSource()
	if !ok {
		switch key {
		case "i":
			a.openInputOverlay("import", "导入书源", "本地路径或 http(s) 链接:", "", false)
		case "r":
			a.rescanSources()
		case "o":
			a.openSourceDir()
		case "v":
			a.openDetailOverlay("sourceIssues", "书源问题", a.sourceIssueLines())
		case "esc":
			if s.filter != "" {
				s.filter = ""
				return nil
			}
			a.switchSection(secFind)
		}
		return nil
	}
	entry := a.catalog.Entries[idx]
	visible := s.filteredSourceIndices(a)
	pos := 0
	for i, entryIdx := range visible {
		if entryIdx == idx {
			pos = i
			break
		}
	}
	switch key {
	case "up", "k":
		if pos > 0 {
			s.selectedURL = a.catalog.Entries[visible[pos-1]].Source.BookSourceURL
		}
	case "down", "j":
		if pos < len(visible)-1 {
			s.selectedURL = a.catalog.Entries[visible[pos+1]].Source.BookSourceURL
		}
	case "pgup":
		pos -= 8
		if pos < 0 {
			pos = 0
		}
		s.selectedURL = a.catalog.Entries[visible[pos]].Source.BookSourceURL
	case "pgdown":
		pos += 8
		if pos >= len(visible) {
			pos = len(visible) - 1
		}
		s.selectedURL = a.catalog.Entries[visible[pos]].Source.BookSourceURL
	case "home":
		s.selectedURL = a.catalog.Entries[visible[0]].Source.BookSourceURL
	case "end":
		s.selectedURL = a.catalog.Entries[visible[len(visible)-1]].Source.BookSourceURL
	case "y":
		a.copyValue("书源地址", entry.Source.BookSourceURL)
	case "enter":
		if entry.Capability.Level == source.SupportUnsupported {
			a.setNotice("err", fmt.Sprintf("《%s》暂不支持: %s", entry.Source.BookSourceName, strings.Join(entry.Capability.Reasons, "；")))
			return nil
		}
		if !entry.Enabled {
			a.openConfirmOverlay("enableSearch", "启用并搜索", []string{
				fmt.Sprintf("书源《%s》当前已禁用。", entry.Source.BookSourceName),
				"启用它并把搜索范围设为仅此源吗？",
				"之后的搜索结果只来自这个书源，不会混用其他书源的章节。",
			}, entry.Source.BookSourceURL, 0, false)
			return nil
		}
		a.enterScopedSearch(entry.Source.BookSourceURL)
	case " ":
		enabled := !entry.Enabled
		if err := a.setSourceEnabled(entry.Source.BookSourceURL, enabled); err != nil {
			a.setNotice("err", "保存启用状态失败: "+err.Error())
			return nil
		}
		if enabled {
			a.setNotice("ok", "已启用《"+entry.Source.BookSourceName+"》")
		} else {
			a.setNotice("", "已禁用《"+entry.Source.BookSourceName+"》")
		}
	case "t":
		a.confirmSourceTest()
	case "i":
		a.openInputOverlay("import", "导入书源", "本地路径或 http(s) 链接:", "", false)
	case "r":
		a.rescanSources()
	case "v":
		a.openDetailOverlay("sourceIssues", "书源问题", a.sourceIssueLines())
	case "o":
		a.openSourceDir()
	case "x":
		if !entry.Manual {
			return nil
		}
		a.openDangerConfirmOverlay("deleteSource", "删除手动书源", []string{
			fmt.Sprintf("删除手动导入的书源《%s》？", entry.Source.BookSourceName),
			entry.Source.BookSourceURL,
			"",
			"只删除手动导入的副本；启用状态会保留，重新导入同一书源时继续沿用。不会修改 source 目录里的 JSON 文件。",
		}, entry.Source.BookSourceURL, 0, false)
	case "esc":
		if s.filter != "" {
			s.filter = ""
			return nil
		}
		a.switchSection(secFind)
	}
	return nil
}

func importCmd(input string, settings config.Settings) tea.Cmd {
	return func() tea.Msg {
		result, err := sourcefetch.Load(context.Background(), input, sourcefetch.Options{
			Timeout: time.Duration(settings.HTTPTimeoutSec) * time.Second,
			Proxy:   settings.Proxy,
		})
		if err != nil {
			return importDoneMsg{input: input, err: err}
		}
		parsed, issues := source.ParseDocument(result.Data)
		return importDoneMsg{
			input: input, origin: result.Origin, fromNetwork: result.FromNetwork,
			bytes: result.Bytes, parsed: parsed, issues: issues,
		}
	}
}

func (a *App) onImportDone(msg importDoneMsg) tea.Cmd {
	if msg.err != nil {
		failed := wrapPrefixed("读取失败: ", msg.err.Error(), 84)
		failed = append(failed, "", "输入: "+msg.input, "请检查本地路径或网络链接后重试；网络导入会使用设置里的代理和超时。读取书源不会执行任何脚本。")
		a.openDetailOverlay("importResult", "导入书源结果", failed)
		return nil
	}
	lines := []string{}
	if msg.fromNetwork {
		lines = append(lines, wrapPrefixed("下载: ", msg.origin, 84)...)
		lines = append(lines, "大小: "+sourcefetch.SizeText(msg.bytes))
	} else if msg.origin != "" {
		lines = append(lines, wrapPrefixed("读取: ", msg.origin, 84)...)
	}
	savedURLs := make([]string, 0)
	var saveErr error
	for _, parsed := range msg.parsed {
		if err := a.st.SaveManualSource(parsed.Raw, parsed.Source); err != nil {
			saveErr = err
			break
		}
		savedURLs = append(savedURLs, parsed.Source.BookSourceURL)
	}
	if err := a.reloadCatalog(); err != nil {
		lines = append(lines, "保存后刷新书源列表失败: "+err.Error())
	} else {
		lines = append(lines, fmt.Sprintf("成功导入 %d 条文本书源。", len(savedURLs)))
	}
	if saveErr != nil {
		lines = append(lines, "保存失败: "+saveErr.Error())
	}
	if len(savedURLs) > 0 {
		lines = append(lines, "", "已保存：")
		for _, url := range savedURLs {
			name := ""
			if a.catalog != nil {
				if entry, ok := a.catalog.Find(url); ok {
					name = entry.Source.BookSourceName
				}
			}
			if name != "" {
				lines = append(lines, "  + "+name+"  ("+url+")")
			} else {
				lines = append(lines, "  + "+url+"（已有同名目录定义，以目录版本为准）")
			}
		}
	}
	if len(msg.issues) > 0 {
		if len(savedURLs) > 0 || msg.fromNetwork {
			lines = append(lines, "")
		}
		lines = append(lines, fmt.Sprintf("跳过 %d 条：", len(msg.issues)))
		for _, issue := range msg.issues {
			lines = append(lines, wrapPrefixed("  - ", sourceIssueText(issue), 84)...)
		}
	}
	lines = append(lines, "", "手动导入的书源保存在本机；同 URL 的 source 目录定义优先。")
	a.openDetailOverlay("importResult", "导入书源结果", lines)
	if len(savedURLs) > 0 {
		a.sources.selectedURL = savedURLs[0]
		a.setNotice("ok", fmt.Sprintf("已导入 %d 条书源；被跳过的条目见弹层说明", len(savedURLs)))
	} else {
		a.setNotice("warn", "没有导入有效的文本书源；原因见弹层")
	}
	return nil
}

func (s *sourcesModel) view(a *App, width, bodyHeight int) []string {
	total, enabled, unsupported := a.catalog.Counts()
	issues := len(a.catalog.Issues)
	head := styleHead.Render("书源") + styleDim.Render(fmt.Sprintf("  %d 条 · 启用 %d · 不兼容 %d", total, enabled, unsupported))
	visible := s.filteredSourceIndices(a)
	var info string
	switch {
	case s.testing:
		info = styleWarn.Render(fmt.Sprintf("  正在测试书源 %d/%d…  按 Esc 停止", s.testDone, s.testTotal))
	case s.filtering:
		info = styleFocusLabel.Render(fmt.Sprintf("  过滤: %s_  （匹配 %d/%d）", s.filter, len(visible), len(a.catalog.Entries))) + styleDim.Render("  Enter 保留  Esc 清除")
	case s.filter != "":
		info = styleWarn.Render(fmt.Sprintf("  过滤: %s  （匹配 %d/%d）", s.filter, len(visible), len(a.catalog.Entries)))
		info += styleDim.Render("  / 修改  Esc 清除")
		if issues > 0 {
			info += styleWarn.Render(fmt.Sprintf("  · %d 个问题", issues))
		}
	case issues > 0:
		info = styleWarn.Render(fmt.Sprintf("  ! %d 个书源问题 · 按 v 查看完整原因 · 目录: %s", issues, a.sourceDir))
	default:
		info = styleDim.Render("  source: " + a.sourceDir + "  ·  / 过滤  ·  Enter 用选中的书源搜索")
	}
	lines := []string{truncate(head, width), truncate(info, width)}
	if len(a.catalog.Entries) == 0 {
		lines = append(lines, "",
			"source 目录里还没有可用的书源文件。",
			"",
			"  • 把 Legado 书源 JSON（单个对象或数组）放进 source 目录，然后按 r 重扫。",
			"  • 也可以按 i 从本地文件或 http(s) 网络链接手动导入。",
			"  • 按 o 可以直接打开 source 目录；只有测试书源时才会按结果清理其中的文件。",
			"",
			"  书源目录: "+a.sourceDir,
		)
		lines = append(lines, "", a.renderBar([]barButton{
			{label: "导入书源", hint: "i", action: "i", primary: true},
			{label: "重扫目录", hint: "r", action: "r"},
			{label: "打开目录", hint: "o", action: "o"},
		}, len(lines)+1, width))
		return clipLines(lines, width, bodyHeight)
	}
	if len(visible) == 0 {
		lines = append(lines, "", fmt.Sprintf("没有匹配过滤条件“%s”的书源。", s.filter), "", "按 / 修改过滤词，按 Esc 清除过滤。")
		lines = append(lines, "", a.renderBar([]barButton{
			{label: "修改过滤", hint: "/", action: "/", primary: true},
			{label: "清除过滤", hint: "Esc", action: "esc"},
			{label: "导入书源", hint: "i", action: "i"},
		}, len(lines)+1, width))
		return clipLines(lines, width, bodyHeight)
	}
	idx, ok := a.selectedSource()
	if !ok {
		return clipLines(lines, width, bodyHeight)
	}
	entry := a.catalog.Entries[idx]
	stateText := "启用"
	if !entry.Enabled {
		stateText = "禁用"
	}
	origin := "source 文件"
	if entry.Manual {
		origin = "手动导入"
	}
	capability := "兼容性: " + string(entry.Capability.Level)
	if len(entry.Capability.Reasons) > 0 {
		capability += " — " + strings.Join(entry.Capability.Reasons, "；")
	} else {
		capability += " — 无已知限制"
	}
	detail := []string{
		fmt.Sprintf("%s  ·  %s  ·  来源: %s", entry.Source.BookSourceName, stateText, origin),
		"URL: " + entry.Source.BookSourceURL,
		capability,
	}
	if entry.Manual {
		detail = append(detail, "手动导入的副本可按 x 删除；目录书源由 source/ 文件管理，不能在这里删除。")
	} else {
		detail = append(detail, "由 source/ 文件管理，不能在这里删除；修改文件后按 r 重扫。")
	}
	rowFor := func(i, rowWidth int, selected bool) string {
		item := a.catalog.Entries[i]
		mark := "●"
		if !item.Enabled {
			mark = "○"
		}
		originLabel := "目录"
		if item.Manual {
			originLabel = "手动"
		}
		label := fmt.Sprintf("%s [%s] %s  · %s", mark, originLabel, item.Source.BookSourceName, string(item.Capability.Level))
		if item.Source.BookSourceGroup != "" {
			label += "  (" + item.Source.BookSourceGroup + ")"
		}
		if selected {
			return fillSelected(rowPrefix(true)+label, true, rowWidth)
		}
		if !item.Enabled {
			return styleDim.Render(truncate(rowPrefix(false)+label, rowWidth))
		}
		return fillSelected(rowPrefix(false)+label, false, rowWidth)
	}
	wrappedDetail := func(colWidth int) []string {
		var out []string
		for _, line := range detail {
			for _, wrapped := range wrapPlain(line, colWidth) {
				out = append(out, styleDim.Render(wrapped))
			}
		}
		return out
	}
	// The clickable action bar is always the last body row.
	bar := func(row int) string {
		entry := a.catalog.Entries[idx]
		var buttons []barButton
		if entry.Capability.Level != source.SupportUnsupported {
			if entry.Enabled {
				buttons = append(buttons, barButton{label: "搜索", hint: "Enter", action: "enter", primary: true})
			} else {
				buttons = append(buttons, barButton{label: "启用并搜索", hint: "Enter", action: "enter", primary: true})
			}
		}
		if entry.Enabled {
			buttons = append(buttons, barButton{label: "禁用", hint: "Space", action: "space"})
		} else {
			buttons = append(buttons, barButton{label: "启用", hint: "Space", action: "space"})
		}
		buttons = append(buttons, barButton{label: "测试书源", hint: "t", action: "t"})
		if entry.Manual {
			buttons = append(buttons, barButton{label: "删除", hint: "x", action: "x"})
		}
		buttons = append(buttons,
			barButton{label: "导入", hint: "i", action: "i"},
			barButton{label: "重扫", hint: "r", action: "r"},
			barButton{label: "目录", hint: "o", action: "o"},
			barButton{label: "复制URL", hint: "y", action: "y"},
		)
		if len(a.catalog.Issues) > 0 {
			buttons = append(buttons, barButton{label: "问题", hint: "v", action: "v"})
		}
		return a.renderBar(buttons, row, width)
	}
	// Wide terminals show the source list and the selected source's details
	// side by side; narrower layouts stack details below the list.
	if width >= 109 {
		rightWidth := width * 42 / 100
		if rightWidth < 30 {
			rightWidth = 30
		}
		leftWidth := width - rightWidth - 3
		if leftWidth < 20 {
			leftWidth = 20
		}
		rowsHeight := bodyHeight - len(lines) - 1 // reserve the action bar
		if rowsHeight < 1 {
			rowsHeight = 1
		}
		pos := 0
		for i, entryIdx := range visible {
			if entryIdx == idx {
				pos = i
				break
			}
		}
		start, end := window(len(visible), pos, rowsHeight)
		if len(visible) > rowsHeight {
			pos := fmt.Sprintf("  · 显示 %d-%d / %d", start+1, end, len(visible))
			lines[0] = truncate(head, maxInt(1, width-displayWidth(pos))) + styleDim.Render(pos)
		}
		leftLines := make([]string, 0, rowsHeight)
		for i := start; i < end; i++ {
			entryIdx := visible[i]
			leftLines = append(leftLines, rowFor(entryIdx, leftWidth, entryIdx == idx))
		}
		for len(leftLines) < rowsHeight {
			leftLines = append(leftLines, "")
		}
		rightLines := wrappedDetail(rightWidth)
		base := len(lines)
		for i := 0; i < rowsHeight; i++ {
			if i < end-start {
				entryIdx := visible[start+i]
				a.markHit(0, base+i, leftWidth, hitTarget{kind: hitSource, key: a.catalog.Entries[entryIdx].Source.BookSourceURL})
			}
			rightPart := strings.Repeat(" ", rightWidth)
			if i < len(rightLines) {
				rightPart = padRight(rightLines[i], rightWidth)
			}
			lines = append(lines, padRight(leftLines[i], leftWidth)+" │ "+rightPart)
		}
		lines = append(lines, bar(len(lines)))
		return clipLines(lines, width, bodyHeight)
	}
	detailLines := wrappedDetail(width)
	listHeight := bodyHeight - len(lines) - 1 - len(detailLines) - 2 // blank, detail, bar
	if listHeight < 1 {
		listHeight = 1
	}
	pos := 0
	for i, entryIdx := range visible {
		if entryIdx == idx {
			pos = i
			break
		}
	}
	start, end := window(len(visible), pos, listHeight)
	if len(visible) > listHeight {
		pos := fmt.Sprintf("  · 显示 %d-%d / %d", start+1, end, len(visible))
		lines[0] = truncate(head, maxInt(1, width-displayWidth(pos))) + styleDim.Render(pos)
	}
	for i := start; i < end; i++ {
		entryIdx := visible[i]
		a.markHit(0, len(lines), width, hitTarget{kind: hitSource, key: a.catalog.Entries[entryIdx].Source.BookSourceURL})
		lines = append(lines, rowFor(entryIdx, width, entryIdx == idx))
	}
	for len(lines) < 2+listHeight {
		lines = append(lines, "")
	}
	lines = append(lines, "")
	lines = append(lines, detailLines...)
	lines = append(lines, bar(len(lines)))
	return clipLines(lines, width, bodyHeight)
}

func (s *sourcesModel) hints(a *App) (string, string) {
	if a.sources.filtering {
		return "输入过滤词   Enter 保留过滤   Esc 清除过滤", "Enter 保留   Esc 清除"
	}
	if a.sources.filter != "" {
		return "/ 修改过滤   Esc 清除过滤   i 导入   r 重扫   ? 帮助", "/ 过滤   Esc 清除   ? 帮助"
	}
	idx, ok := a.selectedSource()
	if !ok {
		full := "/ 过滤   i 导入书源   r 重扫   o 打开目录"
		short := "/ 过滤   i 导入   r 重扫"
		if len(a.catalog.Issues) > 0 {
			full += "   v 问题"
			short += "   v 问题"
		}
		return full + "   1-4 切换   ? 帮助", short + "   ? 帮助"
	}
	entry := a.catalog.Entries[idx]
	var full, compact []string
	add := func(f, c string) {
		full = append(full, f)
		compact = append(compact, c)
	}
	if entry.Capability.Level != source.SupportUnsupported {
		if entry.Enabled {
			add("Enter 搜索", "Enter 搜索")
		} else {
			add("Enter 启用并搜索", "Enter 启用")
		}
	}
	if entry.Enabled {
		add("Space 禁用", "Space 禁用")
	} else {
		add("Space 启用", "Space 启用")
	}
	add("t 测试书源", "t 测试")
	add("y 复制 URL", "y 复制")
	add("i 导入", "i 导入")
	add("r 重扫", "r 重扫")
	if entry.Manual {
		add("x 删除", "x 删除")
	}
	add("/ 过滤", "/ 过滤")
	add("o 打开目录", "")
	if len(a.catalog.Issues) > 0 {
		add("v 问题", "v 问题")
	}
	add("1-4 切换", "")
	add("? 帮助", "? 帮助")
	return strings.Join(full, "   "), strings.Join(compact, "   ")
}
