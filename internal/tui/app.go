package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"legado-tui/internal/catalog"
	"legado-tui/internal/config"
	"legado-tui/internal/jobs"
	"legado-tui/internal/netx"
	"legado-tui/internal/source"
	"legado-tui/internal/store"
)

type sectionID int

const (
	secFind sectionID = iota
	secDownloads
	secSources
	secSettings
)

type notice struct {
	kind string
	text string
}

type noticeEntry struct {
	at   time.Time
	kind string
	text string
}

// noticeTTL keeps transient feedback from piling up: a stale "saved" or error
// line is worse than no line at all. Errors stay longer because they may need
// to be read carefully.
func (n notice) ttl() time.Duration {
	switch n.kind {
	case "err":
		return 20 * time.Second
	case "warn":
		return 12 * time.Second
	}
	return 8 * time.Second
}

type tickMsg time.Time

// App is the root Bubble Tea model: four stable sections, one overlay at a
// time, and page state that survives switching sections.
type App struct {
	st            *store.Store
	manager       *jobs.Manager
	limiter       *netx.Limiter
	paths         config.Paths
	sourceDir     string
	openPath      func(string) error
	copyText      func(string) error
	savedSettings config.Settings
	checkSource   sourceCheckFunc

	width  int
	height int

	section     sectionID
	prevSection sectionID

	catalog *catalog.Catalog
	tasks   []store.Task
	overlay *overlay
	notice  notice
	// noticeAt timestamps the notice so the tick can expire it.
	noticeAt  time.Time
	noticeLog []noticeEntry

	// hits is the clickable map produced by the last View(); views record
	// rectangles into pendingHits, which View translates into screen space.
	hits        []hitRect
	pendingHits []hitRect

	find      findModel
	downloads downloadsModel
	sources   sourcesModel
	settings  settingsModel
}

func New(st *store.Store, manager *jobs.Manager, paths config.Paths, settings config.Settings, sourceDir string, limiter *netx.Limiter, opener func(string) error) (*App, error) {
	if opener == nil {
		opener = func(string) error { return fmt.Errorf("当前环境不支持打开文件夹") }
	}
	a := &App{
		st: st, manager: manager, limiter: limiter, paths: paths, sourceDir: sourceDir, openPath: opener,
		savedSettings: settings, section: secFind, prevSection: secFind,
		width: 100, height: 30,
	}
	a.find.init()
	a.downloads.init()
	a.sources.init()
	a.settings.init(settings)
	a.checkSource = func(ctx context.Context, src *source.BookSource, st *store.Store, settings config.Settings) sourceCheckResult {
		return defaultSourceCheckWithLimiter(ctx, src, st, settings, a.limiter)
	}
	a.copyText = copyToClipboard
	if err := a.reloadCatalog(); err != nil {
		return nil, err
	}
	if history, err := st.SearchHistory(50); err == nil {
		a.find.history = history
	}
	a.syncFindFocus()
	a.refreshTasks()
	return a, nil
}

func (a *App) Init() tea.Cmd {
	return tickCmd()
}

func tickCmd() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (a *App) reloadCatalog() error {
	cat, err := catalog.Load(a.st, a.sourceDir)
	if err != nil {
		return err
	}
	a.catalog = cat
	a.sources.sync(cat)
	return nil
}

func (a *App) refreshTasks() {
	tasks, err := a.st.ListTasks()
	if err != nil {
		a.setNotice("err", "读取任务列表失败: "+err.Error())
		return
	}
	a.tasks = tasks
	a.downloads.sync(tasks)
}

func (a *App) setNotice(kind, text string) {
	a.notice = notice{kind: kind, text: text}
	a.noticeAt = time.Now()
	if text != "" {
		a.noticeLog = append(a.noticeLog, noticeEntry{at: a.noticeAt, kind: kind, text: text})
		if len(a.noticeLog) > 100 {
			a.noticeLog = a.noticeLog[len(a.noticeLog)-100:]
		}
	}
}

func (a *App) expireNotice(now time.Time) {
	if a.notice.text == "" {
		return
	}
	if now.Sub(a.noticeAt) > a.notice.ttl() {
		a.notice = notice{}
	}
}

func (a *App) activeTaskCount() int {
	count := 0
	for _, task := range a.tasks {
		if task.Status == store.TaskQueued || task.Status == store.TaskRunning {
			count++
		}
	}
	return count
}

func (a *App) failedTaskCount() int {
	count := 0
	for _, task := range a.tasks {
		if task.Status == store.TaskFailed {
			count++
		}
	}
	return count
}

func (a *App) maxWidth() int {
	if a.width <= 0 {
		return 100
	}
	return a.width
}

func (a *App) bodyHeight() int {
	h := a.height
	if h <= 0 {
		h = 30
	}
	body := h - 3
	if body < 1 {
		body = 1
	}
	return body
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		a.find.onResize(a.width)
		return a, nil
	case tickMsg:
		// Only poll the database while something is actually queued or running;
		// idle windows still tick for notice expiry but do not touch SQLite.
		if a.activeTaskCount() > 0 {
			a.refreshTasks()
		}
		a.expireNotice(time.Time(msg))
		return a, tickCmd()
	case tea.MouseMsg:
		return a, a.handleMouse(msg)
	case searchDoneMsg:
		return a, a.onSearchDone(msg)
	case tocLoadedMsg:
		return a, a.onTOCLoaded(msg)
	case importDoneMsg:
		return a, a.onImportDone(msg)
	case sourceTestMsg:
		return a, a.onSourceTestMsg(msg)
	case sourceTestFinishedMsg:
		return a, a.onSourceTestFinished(msg)
	case tea.KeyMsg:
		return a.handleKey(msg)
	}
	return a, nil
}

func (a *App) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return a, tea.Quit
	}
	if a.overlay != nil {
		cmd := a.updateOverlay(msg)
		return a, cmd
	}
	a.syncFindFocus()
	if !a.textInputFocused() {
		switch msg.String() {
		case "1":
			a.switchSection(secFind)
			return a, nil
		case "2":
			a.switchSection(secDownloads)
			return a, nil
		case "3":
			a.switchSection(secSources)
			return a, nil
		case "4":
			a.switchSection(secSettings)
			return a, nil
		case "?":
			a.openHelpOverlay()
			return a, nil
		case "!":
			a.openNoticeLogOverlay()
			return a, nil
		case "q":
			return a, a.requestQuit()
		}
	}
	switch a.section {
	case secFind:
		return a, a.updateFind(msg)
	case secDownloads:
		return a, a.updateDownloads(msg)
	case secSources:
		return a, a.updateSources(msg)
	case secSettings:
		return a, a.updateSettings(msg)
	}
	return a, nil
}

// syncFindFocus prevents typing into a hidden search bar when there are no
// usable sources and the onboarding card is shown instead.
func (a *App) syncFindFocus() {
	if a.section == secFind && a.find.currentBookKey == "" && a.find.focus == findFocusInput && a.find.searchableCount(a) == 0 {
		a.find.focus = findFocusList
		a.find.input.Blur()
	}
}

// textInputFocused reports whether printable global shortcuts must be treated
// as text. Inputs inside overlays are handled before this check.
func (a *App) textInputFocused() bool {
	return a.section == secFind && a.find.currentBookKey == "" && a.find.focus == findFocusInput
}

func (a *App) switchSection(target sectionID) {
	if target == a.section {
		if target == secFind && a.find.currentBookKey != "" {
			a.leaveBook()
		}
		return
	}
	from := a.section
	if target == secSettings {
		a.settings.enter(a.savedSettings, from, a.paths)
	}
	if target == secDownloads {
		a.refreshTasks()
	}
	a.section = target
	if target == secFind {
		a.syncFindFocus()
	}
	if target != secSettings {
		a.prevSection = target
	}
}

func (a *App) requestQuit() tea.Cmd {
	if a.settings.dirty {
		a.openChoiceOverlay("settingsDirty", "有未保存的设置",
			[]string{"退出前如何处理设置修改？"},
			[]string{"保存修改并退出", "放弃修改并退出", "继续编辑"}, nil, 0, true)
		return nil
	}
	active := a.activeTaskCount()
	if active > 0 {
		failed := a.failedTaskCount()
		lines := []string{
			fmt.Sprintf("有 %d 个运行或排队中的任务。", active),
			"退出会暂停当前任务并保留已完成的章节缓存，下次启动后可在“下载”页继续。",
		}
		if failed > 0 {
			lines = append(lines, fmt.Sprintf("另有 %d 个失败任务，记录会被保留。", failed))
		}
		lines = append(lines, "如果进程被强制结束，下次启动时也会把中断的任务恢复为暂停。")
		a.openConfirmOverlay("quit", "确认退出", lines, "", 0, false)
		return nil
	}
	return tea.Quit
}

func (a *App) headerLine(width int) string {
	find := "1 找书"
	if a.find.running {
		find += "…"
	}
	downloads := "2 下载"
	if active := a.activeTaskCount(); active > 0 {
		downloads += fmt.Sprintf(" (%d)", active)
	}
	if a.failedTaskCount() > 0 {
		downloads += "!"
	}
	items := []struct {
		sec   sectionID
		label string
	}{
		{secFind, find}, {secDownloads, downloads}, {secSources, "3 书源"}, {secSettings, "4 设置"},
	}
	styleFor := func(sec sectionID) lipgloss.Style {
		if sec == a.section {
			return styleNavActive
		}
		return styleNav
	}
	// Tabs are clickable. While a dialog is open the header deliberately has no
	// live targets, so a stray click cannot change pages behind the dialog.
	clickable := a.overlay == nil
	fullParts := []string{styleTitle.Render("Legado 下载器")}
	for _, item := range items {
		fullParts = append(fullParts, styleFor(item.sec).Render(" "+item.label+" "))
	}
	full := strings.Join(fullParts, " ")
	if displayWidth(full) <= width {
		if clickable {
			x := displayWidth(fullParts[0]) + 1
			for i, item := range items {
				cell := fullParts[i+1]
				a.markHitAbs(x, 0, displayWidth(cell), hitTarget{kind: hitNav, index: int(item.sec)})
				x += displayWidth(cell) + 1
			}
		}
		return full
	}
	// Drop the title and extra spacing when the window is narrow so all four
	// destinations and their badges stay visible.
	compactParts := make([]string, 0, len(items))
	for _, item := range items {
		compactParts = append(compactParts, styleFor(item.sec).Render(item.label))
	}
	if clickable {
		x := 0
		for i, item := range items {
			cell := compactParts[i]
			a.markHitAbs(x, 0, displayWidth(cell), hitTarget{kind: hitNav, index: int(item.sec)})
			x += displayWidth(cell) + 1
		}
	}
	return strings.Join(compactParts, " ")
}

func (a *App) statusLine(width int) string {
	if a.overlay != nil {
		return ""
	}
	if a.notice.text == "" {
		return ""
	}
	style := styleDim
	prefix := "· "
	switch a.notice.kind {
	case "ok":
		style = styleOK
		prefix = "✓ "
	case "warn":
		style = styleWarn
		prefix = "! "
	case "err":
		style = styleErr
		prefix = "✗ "
	}
	suffix := "  [! 记录]"
	textWidth := width - 1 - displayWidth(suffix)
	if textWidth < 8 {
		return style.Render(truncate(prefix+a.notice.text, width-1))
	}
	return style.Render(truncate(prefix+a.notice.text, textWidth)) + styleDim.Render(suffix)
}

func (a *App) openNoticeLogOverlay() {
	if len(a.noticeLog) == 0 {
		a.openDetailOverlay("noticeLog", "消息记录", []string{"还没有消息记录。"})
		return
	}
	lines := make([]string, 0, len(a.noticeLog)+1)
	lines = append(lines, "最近的提示、警告和错误（新消息在前）。按 y 复制全部内容。", "")
	for i := len(a.noticeLog) - 1; i >= 0; i-- {
		entry := a.noticeLog[i]
		prefix := "·"
		switch entry.kind {
		case "ok":
			prefix = "✓"
		case "warn":
			prefix = "!"
		case "err":
			prefix = "✗"
		}
		lines = append(lines, fmt.Sprintf("%s %s %s", entry.at.Format("15:04:05"), prefix, entry.text))
	}
	a.openDetailOverlay("noticeLog", "消息记录", lines)
}

func (a *App) footerLine(width int) string {
	if a.overlay != nil {
		return styleFooter.Render(fitHints(width, a.overlayHints(width), ""))
	}
	var full, compact string
	switch a.section {
	case secFind:
		full, compact = a.find.hints(a)
	case secDownloads:
		full, compact = a.downloads.hints(a)
	case secSources:
		full, compact = a.sources.hints(a)
	case secSettings:
		full, compact = a.settings.hints(a)
	}
	return styleFooter.Render(fitHints(width, full, compact))
}

func (a *App) View() string {
	width := a.maxWidth()
	a.resetHits()
	if a.width > 0 && (a.width < minTerminalWidth || a.height < minTerminalHeight) {
		return strings.Join([]string{
			"终端窗口过小",
			fmt.Sprintf("当前 %d×%d，至少需要 %d×%d。请放大窗口，所有任务和输入都已保留。", a.width, a.height, minTerminalWidth, minTerminalHeight),
		}, "\n")
	}
	bodyHeight := a.bodyHeight()
	header := truncate(a.headerLine(width-1), width-1)
	var body []string
	baseX, baseY := 0, 1
	if a.overlay != nil {
		body, baseX, baseY = a.viewOverlay()
	} else {
		switch a.section {
		case secFind:
			body = a.find.view(a, width-1, bodyHeight)
		case secDownloads:
			body = a.downloads.view(a, width-1, bodyHeight)
		case secSources:
			body = a.sources.view(a, width-1, bodyHeight)
		case secSettings:
			body = a.settings.view(a, width-1, bodyHeight)
		}
	}
	a.finishHits(baseX, baseY)
	if a.overlay == nil && a.notice.text != "" {
		a.markHitAbs(0, 1+bodyHeight, width-1, hitTarget{kind: hitButton, key: "!"})
	}
	lines := make([]string, 0, bodyHeight+3)
	lines = append(lines, header)
	lines = append(lines, clipLines(body, width-1, bodyHeight)...)
	lines = append(lines, truncate(a.statusLine(width), width-1))
	lines = append(lines, a.footerLine(width))
	return strings.Join(lines, "\n")
}
