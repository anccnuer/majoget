package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"legado-tui/internal/catalog"
	"legado-tui/internal/engine"
	"legado-tui/internal/source"
	"legado-tui/internal/sourceclient"
	"legado-tui/internal/store"
)

type findFocus int

const (
	findFocusInput findFocus = iota
	findFocusList
)

type scope struct {
	All        bool
	SourceURL  string
	SourceName string
}

type groupState string

const (
	groupRunning groupState = "running"
	groupDone    groupState = "done"
	groupFailed  groupState = "failed"
	groupStopped groupState = "stopped"
)

type searchGroup struct {
	SourceURL  string
	SourceName string
	State      groupState
	Books      []engine.Book
	Err        string
	Duration   time.Duration
}

type searchDoneMsg struct {
	gen       int
	sourceURL string
	books     []engine.Book
	err       error
	duration  time.Duration
}

type tocLoadedMsg struct {
	gen      int
	key      string
	refresh  bool
	book     engine.Book
	chapters []engine.Chapter
	err      error
}

type downloadSheet struct {
	Cursor    int
	TXT       bool
	EPUB      bool
	Cover     bool
	Images    bool
	OutputDir string
	Err       string
}

type bookDraft struct {
	Key        string
	SourceURL  string
	Book       engine.Book
	Chapters   []engine.Chapter
	Selected   map[int]bool
	Cursor     int
	Loaded     bool
	Loading    bool
	Refreshing bool
	Err        string
	Sheet      *downloadSheet
}

type findModel struct {
	focus findFocus
	input textinput.Model
	scope scope

	gen          int
	running      bool
	pending      int
	cancel       context.CancelFunc
	ch           chan searchDoneMsg
	autoFocus    bool
	queryAtStart string
	groups       []searchGroup
	selectedKey  string
	lastErr      string

	currentBookKey string
	drafts         map[string]*bookDraft
	tocGen         int
	tocCancel      context.CancelFunc
}

type findRow struct {
	groupIndex int
	bookIndex  int
	isBook     bool
	key        string
	text       string
}

func findBookKey(sourceURL, bookURL string) string {
	return sourceURL + "\x00" + bookURL
}

func (f *findModel) init() {
	input := textinput.New()
	input.Prompt = ""
	input.Placeholder = "输入书名或作者"
	input.CharLimit = 0
	input.Width = 40
	input.Focus()
	f.input = input
	f.focus = findFocusInput
	f.scope = scope{All: true}
	f.drafts = map[string]*bookDraft{}
}

func (f *findModel) onResize(width int) {
	inputWidth := width - 36
	if inputWidth < 12 {
		inputWidth = 12
	}
	if inputWidth > 60 {
		inputWidth = 60
	}
	f.input.Width = inputWidth
}

func waitSearchCmd(ch <-chan searchDoneMsg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

func sourceLabel(name, url string) string {
	if strings.TrimSpace(name) != "" {
		return name
	}
	return url
}

func (f *findModel) resultRows() []findRow {
	var rows []findRow
	multi := len(f.groups) > 1
	for gi := range f.groups {
		group := &f.groups[gi]
		showHeader := multi || group.State != groupDone || len(group.Books) == 0
		if showHeader {
			rows = append(rows, findRow{groupIndex: gi})
		}
		for bi, book := range group.Books {
			text := book.Name
			if book.Author != "" {
				text += " — " + book.Author
			}
			if !showHeader && f.scope.All {
				text += "  [" + sourceLabel(group.SourceName, group.SourceURL) + "]"
			}
			rows = append(rows, findRow{
				groupIndex: gi, bookIndex: bi, isBook: true,
				key: findBookKey(group.SourceURL, book.BookURL), text: text,
			})
		}
	}
	return rows
}

func (f *findModel) selectedRowIndex(rows []findRow) int {
	if f.selectedKey != "" {
		for i, row := range rows {
			if row.isBook && row.key == f.selectedKey {
				return i
			}
		}
	}
	for i, row := range rows {
		if row.isBook {
			return i
		}
	}
	return -1
}

func (f *findModel) ensureSelection() {
	rows := f.resultRows()
	idx := f.selectedRowIndex(rows)
	if idx >= 0 && rows[idx].isBook {
		f.selectedKey = rows[idx].key
	} else {
		f.selectedKey = ""
	}
}

func (f *findModel) selectedBook() (engine.Book, bool) {
	f.ensureSelection()
	if f.selectedKey == "" {
		return engine.Book{}, false
	}
	for gi := range f.groups {
		for _, book := range f.groups[gi].Books {
			if findBookKey(f.groups[gi].SourceURL, book.BookURL) == f.selectedKey {
				return book, true
			}
		}
	}
	return engine.Book{}, false
}

func (f *findModel) moveSelection(rows []findRow, delta int) {
	if delta == 0 {
		return
	}
	idx := f.selectedRowIndex(rows)
	if idx < 0 {
		return
	}
	step := 1
	if delta < 0 {
		step = -1
		delta = -delta
	}
	for n := 0; n < delta; n++ {
		next := idx
		for {
			next += step
			if next < 0 || next >= len(rows) {
				return
			}
			if rows[next].isBook {
				break
			}
		}
		idx = next
	}
	f.selectedKey = rows[idx].key
}

func (f *findModel) searchableCount(a *App) int {
	if a.catalog == nil {
		return 0
	}
	return len(a.catalog.Searchable())
}

func (f *findModel) scopeLabel(a *App) string {
	if f.scope.All {
		return fmt.Sprintf("范围: 全部已启用（%d）", f.searchableCount(a))
	}
	return "范围: 仅《" + f.scope.SourceName + "》"
}

func (f *findModel) scopeUnavailable(a *App) bool {
	if f.scope.All {
		return false
	}
	if a.catalog == nil {
		return true
	}
	entry, ok := a.catalog.Find(f.scope.SourceURL)
	if !ok || !entry.Enabled {
		return true
	}
	return entry.Capability.Level == source.SupportUnsupported
}

func (f *findModel) groupLabel(group searchGroup) string {
	name := sourceLabel(group.SourceName, group.SourceURL)
	switch group.State {
	case groupRunning:
		return "… " + name + " · 搜索中"
	case groupFailed:
		return "✗ " + name + " · 搜索失败"
	case groupStopped:
		return "· " + name + " · 已停止"
	case groupDone:
		if len(group.Books) == 0 {
			return "✓ " + name + " · 未找到"
		}
		return fmt.Sprintf("✓ %s · 找到 %d 本", name, len(group.Books))
	default:
		return name
	}
}

func (a *App) updateFind(msg tea.KeyMsg) tea.Cmd {
	f := &a.find
	if f.currentBookKey != "" {
		return a.updateBook(msg)
	}
	if f.focus == findFocusInput {
		return a.updateFindInput(msg)
	}
	return a.updateFindList(msg)
}

func (a *App) updateFindInput(msg tea.KeyMsg) tea.Cmd {
	f := &a.find
	key := msg.String()
	if key == "ctrl+f" {
		f.openScopeOverlay(a)
		return nil
	}
	switch key {
	case "esc":
		if f.running {
			a.cancelSearch()
			return nil
		}
		f.focus = findFocusList
		f.input.Blur()
		return nil
	case "enter":
		return a.startSearch()
	case "tab", "shift+tab":
		f.focus = findFocusList
		f.input.Blur()
		return nil
	case "down":
		if len(f.resultRows()) > 0 {
			f.focus = findFocusList
			f.input.Blur()
		}
		return nil
	}
	old := f.input.Value()
	var cmd tea.Cmd
	f.input, cmd = f.input.Update(msg)
	if f.input.Value() != old {
		f.autoFocus = false
	}
	return cmd
}

func (a *App) updateFindList(msg tea.KeyMsg) tea.Cmd {
	f := &a.find
	key := msg.String()
	if key == "esc" && f.running {
		a.cancelSearch()
		return nil
	}
	rows := f.resultRows()
	switch key {
	case "ctrl+f":
		f.openScopeOverlay(a)
	case "v":
		f.openSourceStatusOverlay(a)
	case "/", "tab", "shift+tab":
		if f.searchableCount(a) == 0 {
			return nil
		}
		f.focus = findFocusInput
		return f.input.Focus()
	case "up", "k":
		f.moveSelection(rows, -1)
	case "down", "j":
		f.moveSelection(rows, 1)
	case "pgup":
		f.moveSelection(rows, -8)
	case "pgdown":
		f.moveSelection(rows, 8)
	case "home":
		f.moveSelection(rows, -len(rows))
	case "end":
		f.moveSelection(rows, len(rows))
	case "enter":
		return a.openSelectedBook()
	}
	return nil
}

func (f *findModel) openScopeOverlay(a *App) {
	choices := []string{}
	values := []string{}
	enabledCount := 0
	if a.catalog != nil {
		enabledCount = len(a.catalog.Searchable())
	}
	choices = append(choices, fmt.Sprintf("全部已启用（%d 个书源）", enabledCount))
	values = append(values, "")
	cursor := 0
	if a.catalog != nil {
		for _, entry := range a.catalog.Entries {
			if !entry.Enabled || entry.Capability.Level == source.SupportUnsupported {
				continue
			}
			label := "仅《" + entry.Source.BookSourceName + "》"
			if !entry.Manual && len(entry.Origins) > 0 {
				label += "  [" + entry.OriginLabel() + "]"
			}
			choices = append(choices, label)
			values = append(values, entry.Source.BookSourceURL)
			if !f.scope.All && entry.Source.BookSourceURL == f.scope.SourceURL {
				cursor = len(values) - 1
			}
		}
	}
	a.openChoiceOverlay("scope", "选择搜索范围", []string{"只搜索已启用且兼容的书源。更改范围后会清空旧结果。"}, choices, values, cursor, false)
}

func (a *App) applyScope(value string) tea.Cmd {
	f := &a.find
	a.resetSearchResults()
	if value == "" {
		f.scope = scope{All: true}
	} else {
		var entry catalog.Entry
		ok := false
		if a.catalog != nil {
			entry, ok = a.catalog.Find(value)
		}
		if !ok {
			f.lastErr = "所选书源已不在列表中，请按 Ctrl+F 重新选择范围。"
			return nil
		}
		f.scope = scope{SourceURL: value, SourceName: entry.Source.BookSourceName}
	}
	if strings.TrimSpace(f.input.Value()) != "" {
		return a.startSearch()
	}
	return nil
}

func (a *App) resetSearchResults() {
	f := &a.find
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	f.gen++
	f.running = false
	f.pending = 0
	f.autoFocus = false
	f.groups = nil
	f.selectedKey = ""
	f.lastErr = ""
}

func (f *findModel) openSourceStatusOverlay(a *App) {
	if len(f.groups) == 0 {
		a.openDetailOverlay("sourceStatus", "来源状态", []string{"还没有搜索记录。输入关键词并按 Enter 开始搜索。"})
		return
	}
	var lines []string
	for _, group := range f.groups {
		name := sourceLabel(group.SourceName, group.SourceURL)
		switch group.State {
		case groupRunning:
			lines = append(lines, fmt.Sprintf("… %s：仍在搜索", name))
		case groupDone:
			lines = append(lines, fmt.Sprintf("✓ %s：%d 本，用时 %s", name, len(group.Books),
				group.Duration.Round(time.Millisecond)))
		case groupStopped:
			lines = append(lines, fmt.Sprintf("· %s：已停止（保留已返回的 %d 本）", name, len(group.Books)))
		case groupFailed:
			lines = append(lines, fmt.Sprintf("✗ %s：搜索失败，用时 %s", name, group.Duration.Round(time.Millisecond)))
			lines = append(lines, wrapPrefixed("    原因: ", group.Err, 80)...)
		}
	}
	a.openDetailOverlay("sourceStatus", "来源状态", lines)
}

func (a *App) startSearch() tea.Cmd {
	f := &a.find
	key := strings.TrimSpace(f.input.Value())
	if key == "" {
		f.lastErr = "请输入书名或作者后再搜索。"
		return nil
	}
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	f.gen++
	gen := f.gen
	f.running = false
	f.pending = 0
	f.autoFocus = false
	f.lastErr = ""
	f.selectedKey = ""

	var entries []catalog.Entry
	if !f.scope.All {
		if a.catalog != nil {
			if entry, ok := a.catalog.Find(f.scope.SourceURL); ok && entry.Enabled && entry.Capability.Level != source.SupportUnsupported {
				entries = []catalog.Entry{entry}
			}
		}
		if len(entries) == 0 {
			f.groups = nil
			f.lastErr = "当前范围的书源已禁用或不可用，按 Ctrl+F 更换范围。"
			return nil
		}
	} else if a.catalog != nil {
		entries = a.catalog.Searchable()
	}
	if len(entries) == 0 {
		f.groups = nil
		f.lastErr = "没有启用的可搜索书源。按 3 去书源页启用，或把书源 JSON 放进 source 目录后重扫。"
		return nil
	}
	f.groups = make([]searchGroup, len(entries))
	for i, entry := range entries {
		f.groups[i] = searchGroup{
			SourceURL: entry.Source.BookSourceURL, SourceName: entry.Source.BookSourceName, State: groupRunning,
		}
	}
	f.running = true
	f.pending = len(entries)
	f.autoFocus = true
	f.queryAtStart = f.input.Value()
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	ch := make(chan searchDoneMsg, len(entries))
	f.ch = ch
	settings := a.savedSettings
	st := a.st
	for _, entry := range entries {
		src := entry.Source
		url := src.BookSourceURL
		go func() {
			start := time.Now()
			var books []engine.Book
			bundle, err := sourceclient.Open(src, st, settings)
			if err == nil {
				books, err = bundle.Session.Search(ctx, key)
				bundle.Persist()
				bundle.Close()
			}
			if err != nil && errors.Is(ctx.Err(), context.Canceled) {
				err = context.Canceled
			}
			ch <- searchDoneMsg{gen: gen, sourceURL: url, books: books, err: err, duration: time.Since(start)}
		}()
	}
	a.setNotice("", "")
	return waitSearchCmd(ch)
}

func (a *App) cancelSearch() {
	f := &a.find
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	f.gen++
	f.running = false
	f.pending = 0
	f.autoFocus = false
	for i := range f.groups {
		if f.groups[i].State == groupRunning {
			f.groups[i].State = groupStopped
		}
	}
	a.setNotice("warn", "已停止等待剩余书源，已经返回的结果已保留")
}

func (a *App) onSearchDone(msg searchDoneMsg) tea.Cmd {
	f := &a.find
	if msg.gen != f.gen || !f.running {
		return nil
	}
	foundNew := false
	for i := range f.groups {
		group := &f.groups[i]
		if group.SourceURL != msg.sourceURL {
			continue
		}
		group.Duration = msg.duration
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				group.State = groupStopped
			} else {
				group.State = groupFailed
				group.Err = msg.err.Error()
			}
			break
		}
		group.State = groupDone
		group.Books = msg.books
		group.Err = ""
		if len(msg.books) > 0 {
			foundNew = true
		}
		break
	}
	if foundNew && f.autoFocus && a.section == secFind && f.currentBookKey == "" &&
		f.focus == findFocusInput && f.input.Value() == f.queryAtStart {
		f.focus = findFocusList
		f.input.Blur()
		f.autoFocus = false
	}
	f.ensureSelection()
	f.pending--
	if f.pending < 0 {
		f.pending = 0
	}
	if f.pending == 0 {
		f.running = false
		f.autoFocus = false
		if f.cancel != nil {
			f.cancel()
			f.cancel = nil
		}
		return nil
	}
	return waitSearchCmd(f.ch)
}

func (a *App) openSelectedBook() tea.Cmd {
	f := &a.find
	book, ok := f.selectedBook()
	if !ok || f.selectedKey == "" {
		return nil
	}
	key := f.selectedKey
	sourceURL := strings.SplitN(key, "\x00", 2)[0]
	if book.SourceURL == "" {
		book.SourceURL = sourceURL
	}
	f.currentBookKey = key
	if draft, exists := f.drafts[key]; exists {
		if draft.Loaded || draft.Loading {
			if draft.Loaded {
				a.setNotice("", "")
			}
			return nil
		}
		// A previous load failed or was canceled: retry when it is reopened.
		return a.loadBookDraft(draft, false)
	}
	draft := &bookDraft{
		Key: key, SourceURL: sourceURL, Book: book,
		Selected: map[int]bool{},
	}
	f.drafts[key] = draft
	return a.loadBookDraft(draft, false)
}

func (a *App) loadBookDraft(draft *bookDraft, refresh bool) tea.Cmd {
	f := &a.find
	if draft == nil {
		return nil
	}
	if f.tocCancel != nil {
		f.tocCancel()
	}
	f.tocGen++
	gen := f.tocGen
	draft.Loading = true
	draft.Refreshing = refresh
	if !refresh {
		draft.Loaded = false
		draft.Err = ""
	}
	if a.catalog == nil {
		draft.Loading = false
		draft.Refreshing = false
		draft.Err = "书源列表尚未加载"
		return nil
	}
	entry, ok := a.catalog.Find(draft.SourceURL)
	if !ok {
		draft.Loading = false
		draft.Refreshing = false
		draft.Err = "书源已不在列表中，按 Esc 返回搜索结果"
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	f.tocCancel = cancel
	settings := a.savedSettings
	st := a.st
	src := entry.Source
	key := draft.Key
	seed := draft.Book
	a.setNotice("", "正在加载《"+valueOr(seed.Name, "未命名")+"》的目录…")
	return func() tea.Msg {
		defer cancel()
		bundle, err := sourceclient.Open(src, st, settings)
		if err != nil {
			return tocLoadedMsg{gen: gen, key: key, refresh: refresh, err: err}
		}
		defer bundle.Close()
		detailed, body, bodyURL, infoErr := bundle.Session.BookInfo(ctx, seed, "", "")
		var chapters []engine.Chapter
		if infoErr == nil {
			chapters, infoErr = bundle.Session.TOC(ctx, &detailed, body, bodyURL)
		}
		bundle.Persist()
		return tocLoadedMsg{gen: gen, key: key, refresh: refresh, book: detailed, chapters: chapters, err: infoErr}
	}
}

func (a *App) onTOCLoaded(msg tocLoadedMsg) tea.Cmd {
	f := &a.find
	if msg.gen != f.tocGen {
		return nil
	}
	draft, ok := f.drafts[msg.key]
	if !ok {
		return nil
	}
	draft.Loading = false
	wasRefresh := draft.Refreshing
	draft.Refreshing = false
	if msg.err != nil {
		if wasRefresh && draft.Loaded {
			a.setNotice("err", "刷新目录失败，保留原目录: "+msg.err.Error())
		} else {
			draft.Err = "加载目录失败: " + msg.err.Error()
			draft.Loaded = false
			a.setNotice("err", draft.Err)
		}
		return nil
	}
	if strings.TrimSpace(msg.book.Name) == "" {
		msg.book.Name = draft.Book.Name
	}
	if strings.TrimSpace(msg.book.Author) == "" {
		msg.book.Author = draft.Book.Author
	}
	oldChapters := draft.Chapters
	oldSelected := draft.Selected
	hadSelection := draft.Loaded

	draft.Book = msg.book
	draft.Chapters = msg.chapters
	if draft.SourceURL == "" {
		draft.SourceURL = msg.book.SourceURL
	}
	if wasRefresh && hadSelection {
		selected, dropped := preserveSelection(oldChapters, oldSelected, msg.chapters)
		draft.Selected = selected
		if dropped > 0 {
			a.setNotice("warn", fmt.Sprintf("目录已刷新；%d 个已选章节已不存在，已从选择中移除", dropped))
		} else {
			a.setNotice("ok", "目录已刷新，已选章节保持不变")
		}
	} else {
		draft.Selected = map[int]bool{}
		for _, chapter := range msg.chapters {
			if !chapter.IsVolume && chapter.URL != "" {
				draft.Selected[chapter.Index] = true
			}
		}
		a.setNotice("ok", fmt.Sprintf("已加载《%s》目录，共 %d 项；Enter 打开下载选项", valueOr(draft.Book.Name, "未命名"), len(msg.chapters)))
	}
	if draft.Cursor >= len(draft.Chapters) {
		draft.Cursor = len(draft.Chapters) - 1
	}
	if draft.Cursor < 0 {
		draft.Cursor = 0
	}
	draft.Loaded = true
	draft.Err = ""
	return nil
}

func (a *App) leaveBook() {
	f := &a.find
	if f.currentBookKey == "" {
		return
	}
	draft := f.drafts[f.currentBookKey]
	if draft != nil && draft.Loading {
		f.tocGen++
		if f.tocCancel != nil {
			f.tocCancel()
			f.tocCancel = nil
		}
		draft.Loading = false
		draft.Refreshing = false
	}
	if draft != nil {
		draft.Sheet = nil
	}
	f.currentBookKey = ""
	a.setNotice("", "")
}

func (a *App) currentDraft() *bookDraft {
	f := &a.find
	if f.currentBookKey == "" {
		return nil
	}
	return f.drafts[f.currentBookKey]
}

func chapterMatchKey(signature string, occurrence map[string]int, chapter engine.Chapter) string {
	base := chapter.URL + "\x00" + chapter.Title
	n := occurrence[base]
	occurrence[base] = n + 1
	return signature + "\x00" + base + "\x00" + strconv.Itoa(n)
}

// preserveSelection keeps chapters selected across a TOC refresh by matching
// URL + title (with occurrence order for chapters that share the same URL).
func preserveSelection(oldChapters []engine.Chapter, oldSelected map[int]bool, newChapters []engine.Chapter) (map[int]bool, int) {
	selectedSignatures := map[string]bool{}
	occurrence := map[string]int{}
	selectedCountOld := 0
	for _, chapter := range oldChapters {
		key := chapterMatchKey("", occurrence, chapter)
		if oldSelected[chapter.Index] {
			selectedSignatures[key] = true
			selectedCountOld++
		}
	}
	selected := map[int]bool{}
	occurrence = map[string]int{}
	for _, chapter := range newChapters {
		key := chapterMatchKey("", occurrence, chapter)
		if selectedSignatures[key] && !chapter.IsVolume && chapter.URL != "" {
			selected[chapter.Index] = true
		}
	}
	return selected, selectedCountOld - len(selected)
}

func downloadableCount(chapters []engine.Chapter) int {
	count := 0
	for _, chapter := range chapters {
		if !chapter.IsVolume && chapter.URL != "" {
			count++
		}
	}
	return count
}

func selectedCount(draft *bookDraft) int {
	if draft == nil {
		return 0
	}
	count := 0
	for _, chapter := range draft.Chapters {
		if draft.Selected[chapter.Index] && !chapter.IsVolume && chapter.URL != "" {
			count++
		}
	}
	return count
}

func nextChapterURL(chapters []engine.Chapter, position int) string {
	for j := position + 1; j < len(chapters); j++ {
		if !chapters[j].IsVolume && chapters[j].URL != "" {
			return chapters[j].URL
		}
	}
	return ""
}

func (a *App) updateBook(msg tea.KeyMsg) tea.Cmd {
	f := &a.find
	draft := a.currentDraft()
	if draft == nil {
		f.currentBookKey = ""
		return nil
	}
	key := msg.String()
	if draft.Loading && !draft.Refreshing {
		if key == "esc" {
			a.leaveBook()
			return nil
		}
		return nil
	}
	if draft.Err != "" && !draft.Loaded {
		switch key {
		case "esc":
			a.leaveBook()
		case "ctrl+r":
			return a.loadBookDraft(draft, false)
		}
		return nil
	}
	switch key {
	case "esc":
		a.leaveBook()
	case "ctrl+r":
		if draft.Loading {
			return nil
		}
		return a.loadBookDraft(draft, true)
	case "up", "k":
		if draft.Cursor > 0 {
			draft.Cursor--
		}
	case "down", "j":
		if draft.Cursor < len(draft.Chapters)-1 {
			draft.Cursor++
		}
	case "pgup":
		draft.Cursor -= 12
		if draft.Cursor < 0 {
			draft.Cursor = 0
		}
	case "pgdown":
		draft.Cursor += 12
		if draft.Cursor >= len(draft.Chapters) {
			draft.Cursor = len(draft.Chapters) - 1
		}
		if draft.Cursor < 0 {
			draft.Cursor = 0
		}
	case "home":
		draft.Cursor = 0
	case "end":
		if len(draft.Chapters) > 0 {
			draft.Cursor = len(draft.Chapters) - 1
		}
	case " ":
		if draft.Cursor < 0 || draft.Cursor >= len(draft.Chapters) {
			return nil
		}
		chapter := draft.Chapters[draft.Cursor]
		if chapter.IsVolume || chapter.URL == "" {
			a.setNotice("warn", "卷标题不能下载，请选择具体章节")
			return nil
		}
		if draft.Selected[chapter.Index] {
			delete(draft.Selected, chapter.Index)
		} else {
			draft.Selected[chapter.Index] = true
		}
	case "a":
		for _, chapter := range draft.Chapters {
			if !chapter.IsVolume && chapter.URL != "" {
				draft.Selected[chapter.Index] = true
			}
		}
	case "n":
		draft.Selected = map[int]bool{}
	case "r":
		a.openInputOverlay("range", "按序号选择章节", "区间（例如 1-50,80-），只替换当前选择：", "", false)
	case "g":
		a.openInputOverlay("jump", "跳转章节", "输入序号或标题片段：", "", false)
	case "enter", "d":
		a.openDownloadSheet()
	}
	return nil
}

func parseChapterSpec(spec string, total int) (map[int]bool, error) {
	spec = strings.TrimSpace(strings.ToLower(spec))
	if spec == "" {
		return nil, fmt.Errorf("请输入章节序号或区间")
	}
	selected := map[int]bool{}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		start, end := 0, 0
		if left, right, ok := strings.Cut(part, "-"); ok {
			left, right = strings.TrimSpace(left), strings.TrimSpace(right)
			l := 1
			r := total
			if left != "" {
				value, err := strconv.Atoi(left)
				if err != nil {
					return nil, fmt.Errorf("区间 %q 无效，应类似 1-50 或 80-", part)
				}
				l = value
			}
			if right != "" {
				value, err := strconv.Atoi(right)
				if err != nil {
					return nil, fmt.Errorf("区间 %q 无效，应类似 1-50 或 80-", part)
				}
				r = value
			}
			if l < 1 || r < l {
				return nil, fmt.Errorf("区间 %q 无效，应类似 1-50 或 80-", part)
			}
			if r > total {
				r = total
			}
			if l > total {
				return nil, fmt.Errorf("章节 %d 超出范围（当前共 %d 项）", l, total)
			}
			start, end = l, r
		} else {
			n, err := strconv.Atoi(part)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("序号 %q 无效", part)
			}
			if n > total {
				return nil, fmt.Errorf("章节 %d 超出范围（当前共 %d 项）", n, total)
			}
			start, end = n, n
		}
		for n := start; n <= end; n++ {
			selected[n-1] = true
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("没有有效的章节序号")
	}
	return selected, nil
}

func (a *App) submitRange(value string) error {
	draft := a.currentDraft()
	if draft == nil {
		return fmt.Errorf("没有打开的书籍")
	}
	chosen, err := parseChapterSpec(value, len(draft.Chapters))
	if err != nil {
		return err
	}
	next := map[int]bool{}
	chosenCount, volumeCount := 0, 0
	for i, chapter := range draft.Chapters {
		if !chosen[i] {
			continue
		}
		if chapter.IsVolume || chapter.URL == "" {
			volumeCount++
			continue
		}
		next[chapter.Index] = true
		chosenCount++
	}
	if chosenCount == 0 {
		return fmt.Errorf("所选范围只包含卷标题，没有可下载章节")
	}
	draft.Selected = next
	if volumeCount > 0 {
		a.setNotice("", fmt.Sprintf("已选择 %d 章，跳过 %d 个卷标题", chosenCount, volumeCount))
	} else {
		a.setNotice("", fmt.Sprintf("已选择 %d 章", chosenCount))
	}
	return nil
}

func (a *App) submitJump(value string) error {
	draft := a.currentDraft()
	if draft == nil || len(draft.Chapters) == 0 {
		return fmt.Errorf("当前没有章节可跳转")
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("请输入章节序号或标题片段")
	}
	if n, err := strconv.Atoi(value); err == nil {
		if n < 1 || n > len(draft.Chapters) {
			return fmt.Errorf("序号 %d 超出范围（1-%d）", n, len(draft.Chapters))
		}
		draft.Cursor = n - 1
		return nil
	}
	needle := strings.ToLower(value)
	// Search after the cursor first, wrapping around, so repeated jumps advance.
	for offset := 1; offset <= len(draft.Chapters); offset++ {
		i := (draft.Cursor + offset) % len(draft.Chapters)
		if strings.Contains(strings.ToLower(draft.Chapters[i].Title), needle) {
			draft.Cursor = i
			return nil
		}
	}
	return fmt.Errorf("没有找到标题包含 %q 的章节", value)
}

func (a *App) openDownloadSheet() {
	draft := a.currentDraft()
	if draft == nil || !draft.Loaded || (draft.Loading && !draft.Refreshing) {
		return
	}
	settings := a.savedSettings
	draft.Sheet = &downloadSheet{
		TXT: settings.DefaultTXT, EPUB: settings.DefaultEPUB,
		Cover: settings.EmbedCover, Images: settings.EmbedImages,
		OutputDir: settings.OutputDir,
	}
	a.overlay = &overlay{kind: overlayDownload, id: "download"}
}

func (s *downloadSheet) enabled(cursor int) bool {
	if cursor == 2 || cursor == 3 {
		return s.EPUB
	}
	return true
}

func (s *downloadSheet) moveCursor(delta int) {
	for step := 0; step < 4; step++ {
		next := (s.Cursor + delta + 4) % 4
		if s.enabled(next) {
			s.Cursor = next
			return
		}
		s.Cursor = next
	}
}

func (a *App) updateDownloadOverlay(msg tea.KeyMsg) tea.Cmd {
	draft := a.currentDraft()
	if draft == nil || draft.Sheet == nil {
		a.closeOverlay()
		return nil
	}
	sheet := draft.Sheet
	switch msg.String() {
	case "esc":
		draft.Sheet = nil
		a.closeOverlay()
	case "tab", "right", "l", "down", "j":
		sheet.moveCursor(1)
		sheet.Err = ""
	case "shift+tab", "left", "h", "up", "k":
		sheet.moveCursor(-1)
		sheet.Err = ""
	case " ":
		sheet.Err = ""
		switch sheet.Cursor {
		case 0:
			sheet.TXT = !sheet.TXT
		case 1:
			sheet.EPUB = !sheet.EPUB
		case 2:
			if !sheet.EPUB {
				sheet.Err = "先勾选 EPUB 才能设置封面选项"
				return nil
			}
			sheet.Cover = !sheet.Cover
		case 3:
			if !sheet.EPUB {
				sheet.Err = "先勾选 EPUB 才能设置正文图片选项"
				return nil
			}
			sheet.Images = !sheet.Images
		}
	case "enter":
		return a.confirmDownloadSheet()
	}
	return nil
}

func (f *findModel) sheetLines(width int) []string {
	draft := f.drafts[f.currentBookKey]
	if draft == nil || draft.Sheet == nil {
		return []string{"没有打开的下载面板"}
	}
	sheet := draft.Sheet
	name := valueOr(draft.Book.Name, "未命名")
	lines := []string{
		styleHead.Render(truncate("下载《"+name+"》", width)),
		"",
		fmt.Sprintf("已选        %d / 可下载 %d 章（卷标题不下载）", selectedCount(draft), downloadableCount(draft.Chapters)),
	}
	option := func(index int, checked bool, label string, disabled bool) string {
		mark := "[ ]"
		if checked && !disabled {
			mark = "[x]"
		}
		focus := "  "
		text := focus + mark + " " + label
		if disabled {
			text += "（需 EPUB）"
			return styleDim.Render(truncate(text, width))
		}
		if index == sheet.Cursor {
			return styleSelected.Render(truncate("▶ "+mark+" "+label, width))
		}
		return "  " + mark + " " + label
	}
	lines = append(lines, "格式        "+option(0, sheet.TXT, "TXT", false)+"   "+option(1, sheet.EPUB, "EPUB", false))
	lines = append(lines, "EPUB        "+option(2, sheet.Cover, "嵌入封面", !sheet.EPUB)+"   "+option(3, sheet.Images, "嵌入正文图片", !sheet.EPUB))
	// Show the full output directory by wrapping instead of truncating the tail.
	lines = append(lines, wrapPrefixed("输出目录    ", valueOr(sheet.OutputDir, "（未设置）"), width)...)
	lines = append(lines, styleDim.Render(truncate("说明        完成后在“下载”页查看进度；失败章节不会生成半成品。", width)))
	lines = append(lines, styleDim.Render(truncate("            默认值来自设置页，本次改动只作用于这个任务。", width)))
	if sheet.Err != "" {
		lines = append(lines, "", styleErr.Render(truncate("✗ "+sheet.Err, width)))
	}
	return lines
}

func (a *App) confirmDownloadSheet() tea.Cmd {
	draft := a.currentDraft()
	if draft == nil || draft.Sheet == nil {
		a.closeOverlay()
		return nil
	}
	sheet := draft.Sheet
	if selectedCount(draft) == 0 {
		sheet.Err = "至少勾选一个可下载章节，按 Esc 返回目录勾选"
		return nil
	}
	if !sheet.TXT && !sheet.EPUB {
		sheet.Err = "至少选择一种导出格式（TXT 或 EPUB）"
		return nil
	}
	if a.catalog == nil {
		sheet.Err = "书源列表尚未加载"
		return nil
	}
	entry, ok := a.catalog.Find(draft.SourceURL)
	if !ok {
		sheet.Err = "书源已不在列表中，无法创建任务"
		return nil
	}
	sourceJSON, err := json.Marshal(entry.Source)
	if err != nil {
		sheet.Err = "冻结书源失败: " + err.Error()
		return nil
	}
	var chapters []store.TaskChapter
	for i, chapter := range draft.Chapters {
		if !draft.Selected[chapter.Index] || chapter.IsVolume || chapter.URL == "" {
			continue
		}
		chapters = append(chapters, store.TaskChapter{
			Index: chapter.Index, Title: chapter.Title, URL: chapter.URL,
			NextURL: nextChapterURL(draft.Chapters, i),
		})
	}
	book := draft.Book
	if book.SourceURL == "" {
		book.SourceURL = entry.Source.BookSourceURL
	}
	if book.SourceName == "" {
		book.SourceName = entry.Source.BookSourceName
	}
	settings := a.savedSettings
	options := &store.ExportOptions{
		OutputDir: settings.OutputDir, TXTBOM: settings.TXTBOM,
		EmbedImages: settings.EmbedImages && sheet.EPUB && sheet.Images,
		EmbedCover:  settings.EmbedCover && sheet.EPUB && sheet.Cover,
		ImageMaxMiB: settings.ImageMaxMiB,
	}
	task := &store.Task{
		SourceURL: entry.Source.BookSourceURL, SourceJSON: sourceJSON, Book: book,
		Chapters: chapters, Formats: store.Formats{TXT: sheet.TXT, EPUB: sheet.EPUB},
		ExportOptions: options,
	}
	if err := a.st.InsertTask(task); err != nil {
		sheet.Err = "创建任务失败: " + err.Error()
		return nil
	}
	if err := a.manager.Enqueue(task.ID); err != nil {
		// Remove the just-inserted queued record so retrying the panel never
		// leaves duplicate tasks behind.
		_ = a.st.DeleteTask(task.ID)
		sheet.Err = "创建任务失败: 未能加入下载队列: " + err.Error()
		return nil
	}
	draft.Sheet = nil
	a.closeOverlay()
	a.refreshTasks()
	a.downloads.selectTask(task.ID)
	a.section = secDownloads
	a.setNotice("ok", fmt.Sprintf("已创建下载任务 #%d：%d 章，%s", task.ID, len(chapters), formatLabel(task.Formats)))
	return nil
}

func formatLabel(formats store.Formats) string {
	var parts []string
	if formats.TXT {
		parts = append(parts, "TXT")
	}
	if formats.EPUB {
		parts = append(parts, "EPUB")
	}
	if len(parts) == 0 {
		return "未选格式"
	}
	return strings.Join(parts, "+")
}

func (f *findModel) view(a *App, width, bodyHeight int) []string {
	if f.currentBookKey != "" {
		return f.viewBook(a, width, bodyHeight)
	}
	return f.viewResults(a, width, bodyHeight)
}

func (f *findModel) viewResults(a *App, width, bodyHeight int) []string {
	downloadable := f.searchableCount(a)
	if downloadable == 0 {
		lines := []string{
			styleHead.Render("找书"),
			"",
			"还没有可搜索的书源。",
			"",
			"  按 3 打开书源页：启用已有书源、检查问题，或按 i 导入文件/URL。",
			"  也可以把 Legado 书源 JSON 放进下面的 source 目录，再到书源页按 r 重扫：",
			"    " + a.sourceDir,
		}
		if total, enabled, unsupported := a.catalog.Counts(); total > 0 {
			lines = append(lines, "",
				fmt.Sprintf("  当前共有 %d 条书源：启用 %d 条，不兼容 %d 条。禁用或不支持的书源不会进入搜索。", total, enabled, unsupported))
		}
		if len(a.catalog.Issues) > 0 {
			lines = append(lines, "", fmt.Sprintf("  ! 书源目录有 %d 个问题，按 3 到书源页查看详情。", len(a.catalog.Issues)))
		}
		return clipLines(lines, width, bodyHeight)
	}

	// width is the usable content width (terminal width minus one column).
	split := width >= 109
	previewBelow := width >= 79 && !split
	leftWidth := width
	rightWidth := 0
	if split {
		leftWidth = width * 58 / 100
		rightWidth = width - leftWidth - 3
		f.input.Width = maxInt(10, leftWidth-displayWidth("▶ 关键词 ")-2)
	} else {
		f.input.Width = maxInt(10, width-displayWidth("▶ 关键词 ")-2)
	}

	// Search bar and scope line.
	var searchLine string
	if f.focus == findFocusInput {
		searchLine = styleFocusLabel.Render("▶ 关键词 ") + f.input.View()
	} else {
		value := f.input.Value()
		if value == "" {
			value = "（未输入，按 / 编辑）"
		}
		searchLine = styleDim.Render("  关键词: " + value)
	}
	scopeLine := styleDim.Render(f.scopeLabel(a) + "   Ctrl+F 更换")
	if f.scopeUnavailable(a) {
		scopeLine = styleErr.Render("  " + f.scopeLabel(a) + " 已禁用或不可用   Ctrl+F 更换范围")
	}
	header := []string{truncate(searchLine, width), truncate(scopeLine, width)}

	rows := f.resultRows()
	selectedIdx := f.selectedRowIndex(rows)
	if f.lastErr != "" && len(rows) > 0 {
		header = append(header, styleWarn.Render(truncate("! "+f.lastErr, width)))
	}

	// Helper to render a row as plain/styled text of a given width.
	renderRow := func(i int, rowWidth int, selected bool) string {
		row := rows[i]
		if !row.isBook {
			group := f.groups[row.groupIndex]
			label := f.groupLabel(group)
			switch group.State {
			case groupFailed:
				return styleErr.Render(truncate("  "+label, rowWidth))
			case groupDone:
				return styleHead.Render(truncate("  "+label, rowWidth))
			case groupStopped:
				return styleWarn.Render(truncate("  "+label, rowWidth))
			default:
				return styleDim.Render(truncate("  "+label, rowWidth))
			}
		}
		return fillSelected("    "+row.text, selected, rowWidth)
	}

	var emptyReason string
	emptyStyle := styleDim
	if f.lastErr != "" {
		emptyReason = f.lastErr
		emptyStyle = styleWarn
	} else if !f.running && len(f.groups) == 0 {
		emptyReason = "输入书名或作者后按 Enter 搜索；搜索完成后可用 ↓ 或 Tab 选择结果。"
	}

	previewRows := 0
	if split {
		previewRows = bodyHeight
	} else if previewBelow {
		previewRows = 4
		if bodyHeight < 12 {
			previewRows = 1
		}
	}
	var listHeight int
	switch {
	case split:
		listHeight = bodyHeight - len(header)
	case previewBelow:
		listHeight = bodyHeight - len(header) - 1 - previewRows
	default:
		listHeight = bodyHeight - len(header)
	}
	if listHeight < 1 {
		listHeight = 1
	}

	var listLines []string
	start, end := window(len(rows), maxInt(selectedIdx, 0), listHeight)
	if selectedIdx < 0 {
		start, end = 0, 0
	}
	for i := start; i < end; i++ {
		listLines = append(listLines, renderRow(i, leftWidth, rows[i].isBook && i == selectedIdx))
	}
	for len(listLines) < listHeight {
		listLines = append(listLines, "")
	}
	if len(rows) == 0 && listHeight > 0 {
		lines := wrapPrefixed("  ", emptyReason, leftWidth)
		if emptyReason == "" {
			lines = []string{""}
		}
		for i := 0; i < listHeight && i < len(lines); i++ {
			listLines[i] = emptyStyle.Render(truncate(lines[i], leftWidth))
		}
	}

	book, hasBook := f.selectedBook()

	if split {
		left := append(append([]string{}, header...), listLines...)
		right := buildPreview(book, hasBook, previewRows, rightWidth, true)
		for i := range right {
			right[i] = padRight(right[i], rightWidth)
		}
		lines := make([]string, 0, bodyHeight)
		for i := 0; i < len(left); i++ {
			rightPart := ""
			if i < len(right) {
				rightPart = right[i]
			} else {
				rightPart = strings.Repeat(" ", rightWidth)
			}
			lines = append(lines, padRight(left[i], leftWidth)+" │ "+rightPart)
		}
		return lines
	}

	lines := append(append([]string{}, header...), listLines...)
	if previewBelow {
		sep := make([]string, 0, 1+previewRows)
		sep = append(sep, "")
		sep = append(sep, buildPreview(book, hasBook, previewRows, width, false)...)
		lines = append(lines, sep...)
	}
	return lines
}

func buildPreview(book engine.Book, hasBook bool, rows, width int, expanded bool) []string {
	if rows <= 0 {
		return nil
	}
	if !hasBook {
		lines := []string{styleDim.Render(truncate("选中一本书后在这里查看详情。", width))}
		return clipLines(lines, width, rows)
	}
	if width < 8 {
		return clipLines(nil, width, rows)
	}
	lines := []string{
		styleHead.Render(truncate(book.Name, width)),
		styleDim.Render(truncate("作者: "+valueOr(book.Author, "未知")+" · 分类: "+valueOr(book.Kind, "未分类"), width)),
		styleDim.Render(truncate("来源: "+valueOr(book.SourceName, "未知"), width)),
		styleDim.Render(truncate("最新: "+valueOr(book.LastChapter, "未知"), width)),
	}
	if rows <= 4 {
		return clipLines(lines, width, rows)
	}
	lines = append(lines, "")
	intro := valueOr(strings.TrimSpace(book.Intro), "（无简介）")
	introLines := wrapPrefixed("简介: ", intro, width)
	maxIntro := len(introLines)
	if !expanded && maxIntro > 2 {
		maxIntro = 2
	}
	lines = append(lines, introLines[:maxIntro]...)
	if !expanded && len(introLines) > maxIntro {
		lines = append(lines, styleDim.Render("…"))
	}
	lines = append(lines, "", styleDim.Render("进入书籍页后按 Enter 打开下载选项；有些书源较慢，可按 Esc 停止等待。"))
	if expanded && strings.TrimSpace(book.BookURL) != "" {
		lines = append(lines, "", styleDim.Render("地址: "+book.BookURL))
	}
	return clipLines(lines, width, rows)
}

func (f *findModel) viewBook(a *App, width, bodyHeight int) []string {
	draft := a.currentDraft()
	if draft == nil {
		return []string{"没有打开的书籍", "按 Esc 返回搜索结果"}
	}
	name := valueOr(draft.Book.Name, "未命名")
	breadcrumb := styleHead.Render(truncate("找书 › 《"+name+"》", width))
	sourceName := valueOr(draft.Book.SourceName, sourceLabel("", draft.SourceURL))
	metaText := fmt.Sprintf("作者: %s · 来源: %s · 目录 %d 项", valueOr(draft.Book.Author, "未知"), sourceName, len(draft.Chapters))
	meta := styleDim.Render(truncate(metaText, width))

	if draft.Loading && !draft.Refreshing && !draft.Loaded {
		return clipLines([]string{
			breadcrumb, meta, "",
			styleHead.Render("正在加载目录…"),
			styleDim.Render("Esc 取消并返回搜索结果。书源较慢时可以等待片刻。"),
		}, width, bodyHeight)
	}
	if draft.Err != "" && !draft.Loaded {
		lines := []string{breadcrumb, meta, ""}
		for _, line := range wrapPrefixed("✗ ", draft.Err, width) {
			lines = append(lines, styleErr.Render(line))
		}
		lines = append(lines, "", "按 Ctrl+R 重试，Esc 返回搜索结果。")
		return clipLines(lines, width, bodyHeight)
	}

	listHeight := bodyHeight - 3
	if listHeight < 1 {
		listHeight = 1
	}
	lines := []string{breadcrumb, meta}
	start, end := window(len(draft.Chapters), draft.Cursor, listHeight)
	for i := start; i < end; i++ {
		chapter := draft.Chapters[i]
		check := "[ ]"
		if chapter.IsVolume {
			check = "[卷]"
		} else if draft.Selected[chapter.Index] {
			check = "[x]"
		}
		row := fmt.Sprintf("%s %4d  %s", check, i+1, chapter.Title)
		if chapter.IsVIP {
			row += "  [VIP]"
		}
		if chapter.IsVolume {
			row = styleDim.Render(truncate(row, width))
			lines = append(lines, fillSelected(row, i == draft.Cursor, width))
			continue
		}
		lines = append(lines, fillSelected(row, i == draft.Cursor, width))
	}
	for len(lines) < 2+listHeight {
		lines = append(lines, "")
	}
	summary := fmt.Sprintf("已选 %d / 可下载 %d 章", selectedCount(draft), downloadableCount(draft.Chapters))
	if draft.Refreshing || (draft.Loading && draft.Refreshing) {
		summary += " · 正在刷新目录…"
	}
	style := styleHead
	if selectedCount(draft) == 0 {
		style = styleWarn
	}
	lines = append(lines, style.Render(truncate(summary, width)))
	return clipLines(lines, width, bodyHeight)
}

func (f *findModel) hints(a *App) (string, string) {
	if f.currentBookKey != "" {
		draft := a.currentDraft()
		if draft == nil {
			return "Esc 返回搜索结果   2 下载   ? 帮助", "Esc 返回   ? 帮助"
		}
		if draft.Loading && !draft.Refreshing && !draft.Loaded {
			return "Esc 取消加载   2 下载   ? 帮助", "Esc 取消   ? 帮助"
		}
		if draft.Err != "" && !draft.Loaded {
			return "Ctrl+R 重试   Esc 返回搜索结果   2 下载   ? 帮助", "Ctrl+R 重试   Esc 返回   ? 帮助"
		}
		return "Space 勾选   a 全选   n 清空   r 区间   g 跳转   Enter 下载选项   Ctrl+R 刷新   Esc 返回   ? 帮助",
			"Enter 下载选项   r 区间   Esc 返回   ? 帮助"
	}
	if f.searchableCount(a) == 0 {
		return "3 书源：添加、启用或导入   ? 帮助", "3 书源   ? 帮助"
	}
	if f.focus == findFocusInput {
		if f.running {
			return "Enter 重新搜索   Tab 到结果   Ctrl+F 来源范围   Esc 停止搜索",
				"Enter 搜索   Tab 结果   Ctrl+F 范围   Esc 停止"
		}
		return "Enter 搜索   Tab 到结果   Ctrl+F 来源范围   Esc 离开输入框",
			"Enter 搜索   Tab 结果   Ctrl+F 范围   Esc 离开输入"
	}
	full := "↑↓ 选择结果   Enter 查看目录   / 修改关键词   Ctrl+F 来源范围"
	short := "Enter 看目录   / 搜索   Ctrl+F 范围"
	if len(f.groups) > 0 {
		full += "   v 来源状态"
		short += "   v 状态"
	}
	if f.running {
		full += "   Esc 停止搜索"
	}
	full += "   1-4 切换   ? 帮助"
	short += "   ? 帮助"
	return full, short
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
