package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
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

// bookMatch is one source's copy of a book. Duration is that source's total
// search time, which is the only speed signal available before downloading.
type bookMatch struct {
	SourceURL  string
	SourceName string
	Book       engine.Book
	Duration   time.Duration
	// Rank is the 0-based position of this copy in its source's result list.
	Rank int
}

// bookEntry merges every source that returned the same title + author. The
// list the user reads is made of these, so one book never appears twice.
type bookEntry struct {
	Key     string
	Title   string
	Author  string
	Matches []bookMatch
}

// fastest returns the match from the source that answered fastest. Ties keep
// the earlier source, so the choice is deterministic.
func (e bookEntry) fastest() bookMatch {
	best := e.Matches[0]
	for _, match := range e.Matches[1:] {
		if match.Duration > 0 && (best.Duration <= 0 || match.Duration < best.Duration) {
			best = match
		}
	}
	return best
}

func (e bookEntry) matchFor(sourceURL string) (bookMatch, bool) {
	for _, match := range e.Matches {
		if match.SourceURL == sourceURL {
			return match, true
		}
	}
	return bookMatch{}, false
}

// bookIdentity is the merge key: same title and same author mean one book.
// Case and surrounding spaces are ignored so that sources that decorate the
// author differently still merge.
func bookIdentity(name, author string) string {
	return strings.ToLower(strings.TrimSpace(name)) + "\x00" + strings.ToLower(strings.TrimSpace(author))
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
	// SwitchFrom holds the previous source URL while a source switch is being
	// loaded, so the chapter selection can be matched by title afterwards.
	SwitchFrom string
}

type findModel struct {
	focus findFocus
	input textinput.Model
	scope scope

	// exact keeps only books whose title or author equals the keyword.
	// It is applied to results already fetched, so toggling it never triggers
	// another network request.
	exact bool
	// expanded opens the whole deduplicated list beyond the preview cap.
	expanded bool

	gen     int
	running bool
	pending int
	cancel  context.CancelFunc
	ch      chan searchDoneMsg
	// history stores recent search keywords, newest first. historyIdx == -1
	// means the input is showing the live draft rather than a history entry.
	history      []string
	historyIdx   int
	historyDraft string
	// activeQuery is the keyword the current groups were fetched with; the
	// exact filter compares against it rather than against half-typed text.
	activeQuery string
	// groups holds one entry per source (search state and raw results).
	groups []searchGroup
	// books is the deduplicated list derived from groups.
	books       []bookEntry
	selectedKey string
	lastErr     string

	currentBookKey string
	drafts         map[string]*bookDraft
	tocGen         int
	tocCancel      context.CancelFunc
}

type findRow struct {
	// bookIndex indexes the visible (filtered) book list.
	bookIndex int
	isBook    bool
	// isMore is the "N more books" row at the end of the capped list.
	isMore bool
	hidden int
	key    string
	text   string
}

// bookPreviewLimit caps how many books are listed at once. A source returning
// hundreds of results therefore cannot flood the page; the folded row expands
// the whole list by key or by click.
const bookPreviewLimit = 30

// matchesExact reports whether a book is an exact match for the keyword. A
// book counts when its title or its author equals the keyword exactly
// (case-insensitive, surrounding spaces ignored).
func matchesExact(title, author, keyword string) bool {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(title), keyword) ||
		strings.EqualFold(strings.TrimSpace(author), keyword)
}

// exactKeyword is the term the current results were produced with.
func (f *findModel) exactKeyword() string {
	if strings.TrimSpace(f.activeQuery) != "" {
		return strings.TrimSpace(f.activeQuery)
	}
	return strings.TrimSpace(f.input.Value())
}

// rebuildBooks merges the per-source results into one entry per title+author.
// Sources keep their fixed order and each source keeps its result order, so the
// merged list is deterministic no matter which source answers first.
func (f *findModel) rebuildBooks() {
	f.books = make([]bookEntry, 0, len(f.books))
	index := make(map[string]int)
	for gi := range f.groups {
		group := &f.groups[gi]
		if group.State == groupRunning || group.State == groupFailed {
			continue
		}
		for rank, book := range group.Books {
			if strings.TrimSpace(book.Name) == "" {
				continue
			}
			match := bookMatch{
				SourceURL: group.SourceURL, SourceName: group.SourceName,
				Book: book, Duration: group.Duration, Rank: rank,
			}
			key := bookIdentity(book.Name, book.Author)
			if i, ok := index[key]; ok {
				f.books[i].Matches = append(f.books[i].Matches, match)
				continue
			}
			index[key] = len(f.books)
			f.books = append(f.books, bookEntry{
				Key: key, Title: book.Name, Author: book.Author,
				Matches: []bookMatch{match},
			})
		}
	}
}

// visibleEntries applies the exact filter. The merged list is untouched, so
// toggling the filter is instant and lossless.
func (f *findModel) visibleEntries() []bookEntry {
	if !f.exact {
		return f.books
	}
	keyword := f.exactKeyword()
	if keyword == "" {
		return f.books
	}
	visible := make([]bookEntry, 0, len(f.books))
	for _, entry := range f.books {
		if matchesExact(entry.Title, entry.Author, keyword) {
			visible = append(visible, entry)
		}
	}
	return visible
}

// foldedCount is how many books are hidden behind the preview cap right now.
func (f *findModel) foldedCount() int {
	visible := len(f.visibleEntries())
	if f.expanded || visible <= bookPreviewLimit {
		return 0
	}
	return visible - bookPreviewLimit
}

// hasFolded reports whether the list currently hides books behind the cap.
func (f *findModel) hasFolded() bool {
	return f.foldedCount() > 0 || (f.expanded && len(f.visibleEntries()) > bookPreviewLimit)
}

// entryByKey looks up a merged book by its identity key.
func (f *findModel) entryByKey(key string) (bookEntry, bool) {
	for _, entry := range f.books {
		if entry.Key == key {
			return entry, true
		}
	}
	return bookEntry{}, false
}

// sourceStats summarises the per-source search state for the page header.
func (f *findModel) sourceStats() (done, running, failed, stopped int) {
	for _, group := range f.groups {
		switch group.State {
		case groupDone:
			done++
		case groupRunning:
			running++
		case groupFailed:
			failed++
		case groupStopped:
			stopped++
		}
	}
	return
}

// rawResultCount is how many rows the sources returned before merging.
func (f *findModel) rawResultCount() int {
	total := 0
	for _, group := range f.groups {
		total += len(group.Books)
	}
	return total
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
	f.drafts = make(map[string]*bookDraft)
	f.historyIdx = -1
}

// cycleHistory moves through saved search keywords. delta < 0 goes to older
// entries (Up), delta > 0 returns towards the live draft (Down).
func (f *findModel) cycleHistory(delta int) bool {
	if len(f.history) == 0 {
		return false
	}
	if f.historyIdx == -1 {
		f.historyDraft = f.input.Value()
	}
	if delta < 0 {
		if f.historyIdx < len(f.history)-1 {
			f.historyIdx++
		}
	} else {
		if f.historyIdx > 0 {
			f.historyIdx--
		} else if f.historyIdx == 0 {
			f.historyIdx = -1
		}
	}
	if f.historyIdx == -1 {
		f.input.SetValue(f.historyDraft)
	} else {
		f.input.SetValue(f.history[f.historyIdx])
	}
	f.input.CursorEnd()
	return true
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
	entries := f.visibleEntries()
	limit := len(entries)
	if f.foldedCount() > 0 {
		limit = bookPreviewLimit
	}
	rows := make([]findRow, 0, limit+1)
	for bi := 0; bi < limit; bi++ {
		entry := entries[bi]
		text := entry.Title
		if strings.TrimSpace(entry.Author) != "" {
			text += " — " + entry.Author
		}
		// Show how many sources carry this book, and which one answered
		// fastest, so the choice ahead is visible before opening anything.
		if len(entry.Matches) > 1 {
			text += fmt.Sprintf("  [%d 个源]", len(entry.Matches))
		} else if f.scope.All && len(f.groups) > 1 {
			text += "  [" + sourceLabel(entry.Matches[0].SourceName, entry.Matches[0].SourceURL) + "]"
		}
		rows = append(rows, findRow{
			bookIndex: bi, isBook: true,
			key: entry.Key, text: text,
		})
	}
	if len(entries) > bookPreviewLimit {
		if f.expanded {
			rows = append(rows, findRow{isMore: true, text: "… 收起列表（按 x 或点这一行）"})
		} else {
			hidden := len(entries) - limit
			rows = append(rows, findRow{isMore: true, hidden: hidden,
				text: fmt.Sprintf("… 还有 %d 本未显示（按 x 或点这一行展开）", hidden)})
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

// selectedEntry returns the merged book under the cursor.
func (f *findModel) selectedEntry() (bookEntry, bool) {
	f.ensureSelection()
	if f.selectedKey == "" {
		return bookEntry{}, false
	}
	return f.entryByKey(f.selectedKey)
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
		next := idx + step
		for next >= 0 && next < len(rows) && !rows[next].isBook {
			next += step
		}
		if next < 0 || next >= len(rows) {
			break // keep the furthest row reached, e.g. End before a fold row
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
	label := ""
	if f.scope.All {
		label = fmt.Sprintf("范围: 全部已启用（%d）", f.searchableCount(a))
	} else {
		label = "范围: 仅《" + f.scope.SourceName + "》"
	}
	if f.exact {
		label += " · 精准: 开"
	}
	return label
}

// summaryLine reports the outcome of the search in one line, replacing the
// per-source group headers the list used to carry.
func (f *findModel) summaryLine() string {
	if len(f.groups) == 0 && !f.running {
		return ""
	}
	done, running, failed, stopped := f.sourceStats()
	raw := f.rawResultCount()
	visible := len(f.visibleEntries())
	var parts []string
	if f.exact {
		if filtered := len(f.books) - visible; filtered > 0 {
			parts = append(parts, fmt.Sprintf("%d 条结果 · 精准匹配 %d 本（过滤 %d 本）", raw, visible, filtered))
		} else {
			parts = append(parts, fmt.Sprintf("%d 条结果 · 精准匹配 %d 本", raw, visible))
		}
	} else {
		parts = append(parts, fmt.Sprintf("%d 条结果合并为 %d 本书", raw, visible))
	}
	total := len(f.groups)
	switch {
	case running > 0:
		parts = append(parts, fmt.Sprintf("搜索中 %d/%d 个书源", running, total))
	case done > 0:
		parts = append(parts, fmt.Sprintf("来自 %d 个书源", done))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d 个书源失败，按 v 查看", failed))
	}
	if stopped > 0 {
		parts = append(parts, fmt.Sprintf("%d 个已停止", stopped))
	}
	switch {
	case f.foldedCount() > 0:
		parts = append(parts, fmt.Sprintf("已折叠 %d 本，按 x 展开", f.foldedCount()))
	case f.expanded && len(f.visibleEntries()) > bookPreviewLimit:
		parts = append(parts, "已展开全部，按 x 收起")
	}
	return strings.Join(parts, " · ")
}

// toggleExactSearch switches the exact-title/author filter. Results are already
// in memory, so this re-filters instantly and restores everything when turned
// off; nothing is refetched.
func (a *App) toggleExactSearch() {
	f := &a.find
	f.exact = !f.exact
	f.ensureSelection()
	if !f.exact {
		a.setNotice("", fmt.Sprintf("精准匹配已关闭：显示合并后的全部 %d 本书", len(f.books)))
		return
	}
	keyword := f.exactKeyword()
	if keyword == "" {
		a.setNotice("", "精准匹配已开启：只显示书名或作者与关键词完全一致的结果")
		return
	}
	matched, total := len(f.visibleEntries()), len(f.books)
	a.setNotice("", fmt.Sprintf("精准匹配已开启：%d 本书中 %d 本与“%s”完全一致", total, matched, keyword))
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
	if key == "ctrl+e" {
		a.toggleExactSearch()
		return nil
	}
	if key == "ctrl+t" {
		return a.retryFailedSources()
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
		// If the box still holds the query the current results were fetched
		// with, Enter opens the selected book instead of re-running the same
		// search. Editing the keyword makes Enter search again.
		if !f.running && !f.scopeUnavailable(a) && len(f.visibleEntries()) > 0 &&
			strings.TrimSpace(f.input.Value()) == strings.TrimSpace(f.activeQuery) {
			return a.openSelectedBook()
		}
		return a.startSearch()
	case "tab", "shift+tab":
		f.focus = findFocusList
		f.input.Blur()
		return nil
	case "up":
		if f.cycleHistory(-1) {
			return nil
		}
	case "down":
		if f.historyIdx >= 0 && f.cycleHistory(1) {
			return nil
		}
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
		f.historyIdx = -1
	}
	return cmd
}

func (a *App) updateFindList(msg tea.KeyMsg) tea.Cmd {
	f := &a.find
	key := msg.String()
	if key == "esc" {
		if f.running {
			a.cancelSearch()
			return nil
		}
		// Esc from the result list returns to the keyword box, matching the
		// "universal back" behavior on the other pages.
		if f.searchableCount(a) > 0 && len(f.resultRows()) > 0 {
			f.focus = findFocusInput
			return f.input.Focus()
		}
		return nil
	}
	// Any printable key that is not a shortcut starts a fresh search from the
	// list, so users do not have to press / before typing.
	if msg.Type == tea.KeyRunes && !msg.Alt && len(msg.Runes) == 1 && key != "/" && key != "x" && key != "v" && key != "t" && key != "y" && key != "j" && key != "k" {
		if f.searchableCount(a) == 0 {
			return nil
		}
		f.focus = findFocusInput
		f.historyIdx = -1
		f.input.SetValue(string(msg.Runes))
		f.input.CursorEnd()
		return f.input.Focus()
	}
	rows := f.resultRows()
	switch key {
	case "ctrl+f":
		f.openScopeOverlay(a)
	case "ctrl+e":
		a.toggleExactSearch()
	case "x":
		if len(f.visibleEntries()) > bookPreviewLimit {
			f.expanded = !f.expanded
			f.ensureSelection()
		}
	case "v":
		f.openSourceStatusOverlay(a)
	case "t":
		return a.retryFailedSources()
	case "y":
		if entry, ok := f.selectedEntry(); ok {
			match := entry.fastest()
			label := "书籍地址"
			value := strings.TrimSpace(match.Book.BookURL)
			if value == "" {
				label = "书源地址"
				value = match.SourceURL
			}
			if value == "" {
				label = "书名"
				value = entry.Title
			}
			a.copyValue(label, value)
		}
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
	f.groups = nil
	f.books = nil
	f.selectedKey = ""
	f.lastErr = ""
	f.activeQuery = ""
	f.expanded = false
}

func (f *findModel) openSourceStatusOverlay(a *App) {
	if len(f.groups) == 0 {
		a.openDetailOverlay("sourceStatus", "来源状态", []string{"还没有搜索记录。输入关键词并按 Enter 开始搜索。"})
		return
	}
	lines := []string{
		fmt.Sprintf("合并后 %d 本书（书源共返回 %d 条结果）", len(f.books), f.rawResultCount()),
		"",
	}
	for _, group := range f.groups {
		name := sourceLabel(group.SourceName, group.SourceURL)
		switch group.State {
		case groupRunning:
			lines = append(lines, fmt.Sprintf("… %s：仍在搜索", name))
		case groupDone:
			lines = append(lines, fmt.Sprintf("✓ %s：%d 条结果，用时 %s", name, len(group.Books),
				shortDuration(group.Duration)))
		case groupStopped:
			lines = append(lines, fmt.Sprintf("· %s：已停止（保留已返回的 %d 本）", name, len(group.Books)))
		case groupFailed:
			lines = append(lines, fmt.Sprintf("✗ %s：搜索失败，用时 %s", name, shortDuration(group.Duration)))
			lines = append(lines, wrapPrefixed("    原因: ", group.Err, 80)...)
		}
	}
	if f.exact {
		lines = append(lines, "", "精准匹配：开（只保留书名或作者与关键词完全一致的结果）")
	}
	if _, _, failed, stopped := f.sourceStats(); failed+stopped > 0 {
		lines = append(lines, "", "未完成的失败源可按 t 重试，已完成的结果会保留。")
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
	f.lastErr = ""
	f.selectedKey = ""
	f.activeQuery = key
	a.rememberQuery(key)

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
	f.books = nil
	f.expanded = false
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	ch := make(chan searchDoneMsg, len(entries))
	f.ch = ch
	a.launchSearchRequests(ctx, entries, key, gen, ch)
	a.setNotice("", "")
	return waitSearchCmd(ch)
}

// rememberQuery records a successful/attempted search in both the session
// history and the store so it survives restarts.
func (f *findModel) rememberQuery(query string) {
	query = strings.TrimSpace(query)
	if query == "" {
		return
	}
	next := []string{query}
	for _, item := range f.history {
		if item != query {
			next = append(next, item)
		}
	}
	if len(next) > 50 {
		next = next[:50]
	}
	f.history = next
	f.historyIdx = -1
}

func (a *App) rememberQuery(query string) {
	a.find.rememberQuery(query)
	if a.st != nil {
		_ = a.st.AddSearchHistory(query)
	}
}

func (a *App) launchSearchRequests(ctx context.Context, entries []catalog.Entry, key string, gen int, ch chan<- searchDoneMsg) {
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
}

// retryFailedSources re-runs only the sources that failed or were stopped,
// keeping already-returned results intact.
func (a *App) retryFailedSources() tea.Cmd {
	f := &a.find
	if f.running {
		a.setNotice("warn", "搜索仍在进行中；按 Esc 停止后再重试失败书源")
		return nil
	}
	key := strings.TrimSpace(f.activeQuery)
	if key == "" {
		key = strings.TrimSpace(f.input.Value())
	}
	if key == "" {
		a.setNotice("warn", "还没有可重试的搜索")
		return nil
	}
	var entries []catalog.Entry
	retried := 0
	for i := range f.groups {
		group := &f.groups[i]
		if group.State != groupFailed && group.State != groupStopped {
			continue
		}
		retried++
		group.State = groupRunning
		group.Err = ""
		group.Books = nil
		group.Duration = 0
		if a.catalog != nil {
			if entry, ok := a.catalog.Find(group.SourceURL); ok && entry.Enabled && entry.Capability.Level != source.SupportUnsupported {
				entries = append(entries, entry)
			}
		}
	}
	if retried == 0 {
		a.setNotice("", "没有失败或已停止的书源需要重试")
		return nil
	}
	if len(entries) == 0 {
		for i := range f.groups {
			if f.groups[i].State == groupRunning {
				f.groups[i].State = groupFailed
				f.groups[i].Err = "书源已禁用或从列表中移除"
			}
		}
		a.setNotice("warn", "失败的书源已不存在或已禁用，无法重试")
		return nil
	}
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	f.gen++
	gen := f.gen
	f.running = true
	f.pending = len(entries)
	f.lastErr = ""
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	ch := make(chan searchDoneMsg, len(entries))
	f.ch = ch
	f.rebuildBooks()
	a.launchSearchRequests(ctx, entries, key, gen, ch)
	a.setNotice("", fmt.Sprintf("正在重试 %d 个失败/已停止的书源…", len(entries)))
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
		break
	}
	f.rebuildBooks()
	f.ensureSelection()
	f.pending--
	if f.pending < 0 {
		f.pending = 0
	}
	if f.pending == 0 {
		f.running = false
		if f.cancel != nil {
			f.cancel()
			f.cancel = nil
		}
		return nil
	}
	return waitSearchCmd(f.ch)
}

// openSelectedBook decides how to reach the chapter list for the highlighted
// book: directly when only one source has it, through a source picker when
// several do, and instantly when a draft for it is already loaded.
func (a *App) openSelectedBook() tea.Cmd {
	f := &a.find
	entry, ok := f.selectedEntry()
	if !ok {
		return nil
	}
	if draft, exists := f.drafts[entry.Key]; exists && (draft.Loaded || draft.Loading) {
		f.currentBookKey = entry.Key
		if draft.Loaded {
			a.setNotice("", "")
		}
		return nil
	}
	f.currentBookKey = entry.Key
	if len(entry.Matches) == 1 {
		return a.openBookSource(entry, entry.Matches[0])
	}
	// Several sources have this book: let the user pick before any chapter is
	// fetched. The picker lists the fastest source first.
	a.openBookSourcePicker(entry, "")
	return nil
}

// openBookSource loads (or reloads) the chapter list of a book from one source.
// Switching source on an already loaded draft keeps the chapter selection where
// the titles still match.
func (a *App) openBookSource(entry bookEntry, match bookMatch) tea.Cmd {
	f := &a.find
	f.currentBookKey = entry.Key
	draft, exists := f.drafts[entry.Key]
	if !exists {
		draft = &bookDraft{Key: entry.Key, Selected: map[int]bool{}}
		f.drafts[entry.Key] = draft
	}
	if draft.Loaded && draft.SourceURL == match.SourceURL {
		// Same source already loaded: nothing to refetch.
		return nil
	}
	if draft.Loaded && draft.SourceURL != "" && draft.SourceURL != match.SourceURL {
		// Different source: keep the selection by chapter title where possible.
		draft.SwitchFrom = draft.SourceURL
	}
	book := match.Book
	if book.SourceURL == "" {
		book.SourceURL = match.SourceURL
	}
	if book.SourceName == "" {
		book.SourceName = match.SourceName
	}
	draft.SourceURL = match.SourceURL
	draft.Book = book
	return a.loadBookDraft(draft, false)
}

// openBookSourcePicker shows the sources that carry a book, fastest first, with
// their search time and result position.
func (a *App) openBookSourcePicker(entry bookEntry, current string) {
	matches := append([]bookMatch(nil), entry.Matches...)
	sort.SliceStable(matches, func(i, j int) bool {
		di, dj := matches[i].Duration, matches[j].Duration
		if di <= 0 {
			di = 1 << 62
		}
		if dj <= 0 {
			dj = 1 << 62
		}
		return di < dj
	})
	choices := make([]string, 0, len(matches))
	values := make([]string, 0, len(matches))
	cursor := 0
	for i, match := range matches {
		label := sourceLabel(match.SourceName, match.SourceURL)
		if i == 0 && match.Duration > 0 {
			label += "  ★ 最快"
		}
		label += fmt.Sprintf("  · 搜索 %s · 第 %d 条结果", shortDuration(match.Duration), match.Rank+1)
		if current != "" && match.SourceURL == current {
			label += "  ● 当前"
			cursor = i
		}
		choices = append(choices, label)
		values = append(values, match.SourceURL)
	}
	lines := []string{
		fmt.Sprintf("《%s》有 %d 个书源可下载，选择其中一个：", entry.Title, len(matches)),
		"按搜索用时从快到慢排列；不同书源的目录和正文可能不同。",
	}
	a.openChoiceOverlay("bookSource", "选择下载来源", lines, choices, values, cursor, false)
	if a.overlay != nil {
		a.overlay.payload = entry.Key
	}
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
	switching := draft.SwitchFrom != ""
	draft.SwitchFrom = ""

	draft.Book = msg.book
	draft.Chapters = msg.chapters
	if draft.SourceURL == "" {
		draft.SourceURL = msg.book.SourceURL
	}
	if switching {
		// Chapter URLs differ between sources, so match by title.
		selected, kept := preserveSelectionByTitle(oldChapters, oldSelected, msg.chapters)
		if len(selected) == 0 {
			for _, chapter := range msg.chapters {
				if !chapter.IsVolume && chapter.URL != "" {
					selected[chapter.Index] = true
				}
			}
			kept = len(selected)
		}
		draft.Selected = selected
		a.setNotice("ok", fmt.Sprintf("已切换到《%s》，共 %d 项；按标题保留 %d 个已选章节",
			sourceLabel(draft.Book.SourceName, draft.SourceURL), len(msg.chapters), kept))
	} else if wasRefresh && hadSelection {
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

// preserveSelectionByTitle keeps the selection across sources, where chapter
// URLs differ but titles usually do not.
func preserveSelectionByTitle(oldChapters []engine.Chapter, oldSelected map[int]bool, newChapters []engine.Chapter) (map[int]bool, int) {
	selectedTitles := map[string]bool{}
	for _, chapter := range oldChapters {
		if oldSelected[chapter.Index] && strings.TrimSpace(chapter.Title) != "" {
			selectedTitles[strings.ToLower(strings.TrimSpace(chapter.Title))] = true
		}
	}
	selected := map[int]bool{}
	for _, chapter := range newChapters {
		if chapter.IsVolume || chapter.URL == "" {
			continue
		}
		if selectedTitles[strings.ToLower(strings.TrimSpace(chapter.Title))] {
			selected[chapter.Index] = true
		}
	}
	return selected, len(selected)
}

// shortDuration renders a search duration compactly for inline labels.
func shortDuration(d time.Duration) string {
	switch {
	case d <= 0:
		return "未知"
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < 10*time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	default:
		return fmt.Sprintf("%.0fs", d.Seconds())
	}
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
	case "y":
		label := "书籍地址"
		value := strings.TrimSpace(draft.Book.BookURL)
		if value == "" {
			label = "书源地址"
			value = draft.SourceURL
		}
		a.copyValue(label, value)
	case "enter", "d":
		a.openDownloadSheet()
	case "s":
		// Change the source for this book without losing the chapter draft.
		if entry, ok := f.entryByKey(f.currentBookKey); ok && len(entry.Matches) > 1 {
			a.openBookSourcePicker(entry, draft.SourceURL)
		} else if ok {
			a.setNotice("", "这本书只有一个书源可用")
		}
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
	for step := 0; step < 5; step++ {
		next := (s.Cursor + delta + 5) % 5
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
		case 4:
			a.openInputOverlay("sheet:outputDir", "编辑输出目录", "输出目录（不能为空；只作用于本次任务）:", sheet.OutputDir, false)
		}
	case "enter":
		return a.confirmDownloadSheet()
	}
	return nil
}

type sheetOption struct {
	index    int
	checked  bool
	label    string
	disabled bool
}

func (f *findModel) sheetLines(a *App, width int) []string {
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
	renderOption := func(option sheetOption) (string, int) {
		mark := "[ ]"
		if option.checked && !option.disabled {
			mark = "[x]"
		}
		plain := mark + " " + option.label
		if option.disabled {
			plain += "（需 EPUB）"
			return styleDim.Render(truncate(plain, width)), displayWidth(plain)
		}
		if option.index == sheet.Cursor {
			text := "▶ " + plain
			return styleSelected.Render(truncate(text, width)), displayWidth(text)
		}
		return "  " + plain, displayWidth(plain) + 2
	}
	writeRow := func(prefix string, options []sheetOption) string {
		row := len(lines)
		line := prefix
		x := displayWidth(prefix)
		for i, option := range options {
			if i > 0 {
				line += "   "
				x += 3
			}
			if x >= width {
				break
			}
			text, w := renderOption(option)
			if x+w > width {
				w = width - x
				text = truncate(text, w)
			}
			// Every option is clickable, including disabled ones: clicking them
			// explains why they are unavailable instead of doing nothing.
			a.markHit(x, row, w, hitTarget{kind: hitSheetOption, index: option.index})
			line += text
			x += w
		}
		return line
	}
	lines = append(lines, writeRow("格式        ", []sheetOption{
		{index: 0, checked: sheet.TXT, label: "TXT"},
		{index: 1, checked: sheet.EPUB, label: "EPUB"},
	}))
	lines = append(lines, writeRow("EPUB        ", []sheetOption{
		{index: 2, checked: sheet.Cover, label: "嵌入封面", disabled: !sheet.EPUB},
		{index: 3, checked: sheet.Images, label: "嵌入正文图片", disabled: !sheet.EPUB},
	}))
	// Show the full output directory by wrapping instead of truncating the tail.
	// It is a real editable option: Space (or a click) opens the path editor.
	outputPrefix := rowPrefix(sheet.Cursor == 4) + "输出目录    "
	outputLines := wrapPrefixed(outputPrefix, valueOr(sheet.OutputDir, "（未设置）"), width)
	for _, line := range outputLines {
		a.markHit(0, len(lines), width, hitTarget{kind: hitSheetOption, index: 4})
		if sheet.Cursor == 4 {
			line = styleSelected.Render(truncate(line, width))
		}
		lines = append(lines, line)
	}
	lines = append(lines, styleDim.Render(truncate("说明        完成后在“下载”页查看进度；失败章节不会生成半成品。", width)))
	lines = append(lines, styleDim.Render(truncate("            默认值来自设置页，本次改动只作用于这个任务；输出目录按 Space 编辑。", width)))
	if sheet.Err != "" {
		lines = append(lines, "", styleErr.Render(truncate("✗ "+sheet.Err, width)))
	}
	lines = append(lines, "", renderDialogButtons(a, []dialogButton{
		{label: "开始下载", hint: "Enter", kind: hitDialogConfirm, primary: true},
		{label: "返回", hint: "Esc", kind: hitDialogCancel},
	}, len(lines)+1, width))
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
	outputDir := strings.TrimSpace(sheet.OutputDir)
	if outputDir == "" {
		sheet.Err = "输出目录不能为空；按 Space 编辑输出目录"
		return nil
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		sheet.Err = "无法创建输出目录: " + err.Error()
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
		OutputDir: outputDir, TXTBOM: settings.TXTBOM,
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
		lines = append(lines, "", a.renderBar([]barButton{
			{label: "打开书源页", hint: "3", action: "3", primary: true},
			{label: "帮助", hint: "?", action: "?"},
		}, len(lines)+1, width))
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
	// Clicking the search or scope line is a shortcut for / and Ctrl+F.
	a.markHit(0, 0, width, hitTarget{kind: hitButton, key: "/"})
	a.markHit(0, 1, width, hitTarget{kind: hitButton, key: "ctrl+f"})
	// One line replaces the old per-source group headers: how many rows the
	// sources returned, how many books that became, and what is still running.
	if summary := f.summaryLine(); summary != "" {
		header = append(header, styleDim.Render(truncate(summary, width)))
	}

	rows := f.resultRows()
	selectedIdx := f.selectedRowIndex(rows)
	if f.lastErr != "" && len(rows) > 0 {
		header = append(header, styleWarn.Render(truncate("! "+f.lastErr, width)))
	}

	// Helper to render a row as plain/styled text of a given width.
	renderRow := func(i int, rowWidth int, selected bool) string {
		row := rows[i]
		if row.isMore {
			return styleDim.Render(truncate("  "+row.text, rowWidth))
		}
		return fillSelected("  "+rowPrefix(selected)+row.text, selected, rowWidth)
	}

	var emptyReason string
	emptyStyle := styleDim
	switch {
	case f.lastErr != "":
		emptyReason = f.lastErr
		emptyStyle = styleWarn
	case f.exact && len(f.books) > 0:
		emptyReason = fmt.Sprintf("没有书名或作者与“%s”完全一致的书；按 Ctrl+E 关闭精准匹配即可看到全部 %d 本。",
			f.exactKeyword(), len(f.books))
		emptyStyle = styleWarn
	case !f.running && len(f.groups) == 0:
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
	// One row is always reserved for the clickable action bar.
	var listHeight int
	switch {
	case split:
		listHeight = bodyHeight - len(header) - 1
	case previewBelow:
		listHeight = bodyHeight - len(header) - 1 - previewRows - 1
	default:
		listHeight = bodyHeight - len(header) - 1
	}
	if listHeight < 1 {
		listHeight = 1
	}

	var listLines []string
	start, end := 0, 0
	switch {
	case selectedIdx >= 0:
		start, end = window(len(rows), selectedIdx, listHeight)
	case len(rows) > 0:
		// Nothing selectable (for example every source reported "not found",
		// or the exact filter removed everything): still show the status rows
		// so the page explains itself instead of looking blank.
		end = len(rows)
		if end > listHeight {
			end = listHeight
		}
	}
	for i := start; i < end; i++ {
		row := rows[i]
		switch {
		case row.isBook:
			a.markHit(0, len(header)+len(listLines), leftWidth, hitTarget{kind: hitFindBook, key: row.key})
		case row.isMore:
			a.markHit(0, len(header)+len(listLines), leftWidth, hitTarget{kind: hitMoreRow})
		}
		listLines = append(listLines, renderRow(i, leftWidth, row.isBook && i == selectedIdx))
	}
	// The side-by-side layout needs both columns to be equally tall; the stacked
	// layout lets the preview sit right under the last result instead of being
	// pushed to the bottom of the screen.
	if split {
		for len(listLines) < listHeight {
			listLines = append(listLines, "")
		}
	}
	if len(rows) > 0 && len(rows) > listHeight && len(header) > 0 {
		pos := fmt.Sprintf("  显示 %d-%d / %d", start+1, end, len(rows))
		if selectedIdx < 0 {
			pos = fmt.Sprintf("  显示 1-%d / %d", end, len(rows))
		}
		// Put the window position on the scope line so the summary line keeps
		// its fold/source counts intact.
		lineIdx := 1
		if len(header) <= lineIdx {
			lineIdx = len(header) - 1
		}
		last := header[lineIdx]
		last = truncate(last, maxInt(1, leftWidth-displayWidth(pos))) + styleDim.Render(pos)
		header[lineIdx] = last
	}
	if len(rows) == 0 && listHeight > 0 {
		empty := wrapPrefixed("  ", emptyReason, leftWidth)
		if emptyReason == "" {
			empty = []string{""}
		}
		listLines = listLines[:0]
		for i := 0; i < len(empty) && i < listHeight; i++ {
			listLines = append(listLines, emptyStyle.Render(truncate(empty[i], leftWidth)))
		}
		if split {
			for len(listLines) < listHeight {
				listLines = append(listLines, "")
			}
		}
	}

	entry, hasEntry := f.selectedEntry()

	bar := func(row int) string {
		exactLabel := "精准"
		if f.exact {
			exactLabel = "精准:开"
		} else {
			exactLabel = "精准:关"
		}
		// The bar follows the focus: while the keyword box is active, Enter
		// searches; once focus is on the results, Enter opens the selected book.
		if f.focus == findFocusInput {
			primary := barButton{label: "搜索", hint: "Enter", action: "search", primary: true}
			if !f.running && !f.scopeUnavailable(a) && len(f.visibleEntries()) > 0 &&
				strings.TrimSpace(f.input.Value()) == strings.TrimSpace(f.activeQuery) {
				primary = barButton{label: "打开选中", hint: "Enter", action: "enter", primary: true}
			}
			buttons := []barButton{primary}
			if f.hasFolded() {
				buttons = append(buttons, barButton{label: "展开/收起", hint: "x", action: "x"})
			}
			buttons = append(buttons,
				barButton{label: exactLabel, hint: "Ctrl+E", action: "ctrl+e"},
				barButton{label: "来源范围", hint: "Ctrl+F", action: "ctrl+f"},
			)
			if len(f.resultRows()) > 0 {
				buttons = append(buttons, barButton{label: "到结果", hint: "Tab", action: "tab"})
			}
			if f.running {
				buttons = append(buttons, barButton{label: "停止搜索", hint: "Esc", action: "esc"})
			}
			return a.renderBar(buttons, row, width)
		}
		buttons := []barButton{
			{label: "改关键词", hint: "/", action: "/"},
			{label: "打开", hint: "Enter", action: "enter", primary: true},
		}
		// Folding is contextual, so it sits next to the primary action where it
		// stays visible even on a 60-column terminal.
		if f.hasFolded() {
			buttons = append(buttons, barButton{label: "展开/收起", hint: "x", action: "x"})
		}
		buttons = append(buttons,
			barButton{label: exactLabel, hint: "Ctrl+E", action: "ctrl+e"},
			barButton{label: "来源范围", hint: "Ctrl+F", action: "ctrl+f"},
		)
		if len(f.groups) > 0 {
			buttons = append(buttons, barButton{label: "来源状态", hint: "v", action: "v"})
		}
		if _, _, failed, stopped := f.sourceStats(); failed+stopped > 0 {
			buttons = append(buttons, barButton{label: "重试失败", hint: "t", action: "t"})
		}
		buttons = append(buttons, barButton{label: "复制地址", hint: "y", action: "y"})
		if f.running {
			buttons = append(buttons, barButton{label: "停止搜索", hint: "Esc", action: "esc"})
		}
		return a.renderBar(buttons, row, width)
	}

	if split {
		left := append(append([]string{}, header...), listLines...)
		right := buildPreview(entry, hasEntry, previewRows, rightWidth, true)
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
		if len(lines) < bodyHeight {
			lines = append(lines, bar(len(lines)))
		}
		return lines
	}

	lines := append(append([]string{}, header...), listLines...)
	if previewBelow {
		sep := make([]string, 0, 1+previewRows)
		sep = append(sep, "")
		sep = append(sep, buildPreview(entry, hasEntry, previewRows, width, false)...)
		lines = append(lines, sep...)
	}
	lines = append(lines, bar(len(lines)))
	return lines
}

// buildPreview renders the detail pane for one merged book: which sources have
// it, which is fastest, and the intro from the first source that returned it.
func buildPreview(entry bookEntry, hasEntry bool, rows, width int, expanded bool) []string {
	if rows <= 0 {
		return nil
	}
	if !hasEntry {
		lines := []string{styleDim.Render(truncate("选中一本书后在这里查看详情。", width))}
		return clipLines(lines, width, rows)
	}
	if width < 8 {
		return clipLines(nil, width, rows)
	}
	primary := entry.fastest()
	book := primary.Book
	sourceLine := "来源: " + sourceLabel(primary.SourceName, primary.SourceURL) + "（最快）"
	if len(entry.Matches) > 1 {
		sourceLine = fmt.Sprintf("来源: %d 个（最快 %s · %s）", len(entry.Matches),
			sourceLabel(primary.SourceName, primary.SourceURL), shortDuration(primary.Duration))
	}
	lines := []string{
		styleHead.Render(truncate(entry.Title, width)),
		styleDim.Render(truncate("作者: "+valueOr(entry.Author, "未知")+" · 分类: "+valueOr(book.Kind, "未分类"), width)),
		styleDim.Render(truncate(sourceLine, width)),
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
	if expanded && len(entry.Matches) > 1 {
		lines = append(lines, "", styleDim.Render("可用的书源（快→慢）："))
		matches := append([]bookMatch(nil), entry.Matches...)
		sort.SliceStable(matches, func(i, j int) bool {
			di, dj := matches[i].Duration, matches[j].Duration
			if di <= 0 {
				di = 1 << 62
			}
			if dj <= 0 {
				dj = 1 << 62
			}
			return di < dj
		})
		for _, match := range matches {
			lines = append(lines, styleDim.Render(truncate(fmt.Sprintf("  · %s  %s  第 %d 条",
				sourceLabel(match.SourceName, match.SourceURL), shortDuration(match.Duration), match.Rank+1), width)))
		}
	}
	lines = append(lines, "", styleDim.Render("Enter 选择书源并打开目录；书籍页按 s 可换源。"))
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
	// The breadcrumb doubles as a back button.
	a.markHit(0, 0, width, hitTarget{kind: hitButton, key: "esc"})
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

	listHeight := bodyHeight - 4 // breadcrumb, meta, summary, action bar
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
		row := fmt.Sprintf("%s%s %4d  %s", rowPrefix(i == draft.Cursor), check, i+1, chapter.Title)
		if chapter.IsVIP {
			row += "  [VIP]"
		}
		// Clicking the checkbox column toggles; clicking elsewhere only moves
		// the cursor, so a mis-aimed click never silently changes the selection.
		bodyRow := len(lines)
		if !chapter.IsVolume && chapter.URL != "" {
			a.markHit(0, bodyRow, 5, hitTarget{kind: hitChapterToggle, index: i})
		}
		a.markHit(5, bodyRow, maxInt(width-5, 1), hitTarget{kind: hitChapter, index: i})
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
	if len(draft.Chapters) > 0 {
		summary += fmt.Sprintf("   显示 %d-%d / %d", start+1, end, len(draft.Chapters))
	}
	if draft.Refreshing || (draft.Loading && draft.Refreshing) {
		summary += " · 正在刷新目录…"
	}
	style := styleHead
	if selectedCount(draft) == 0 {
		style = styleWarn
	}
	lines = append(lines, style.Render(truncate(summary, width)))
	buttons := []barButton{
		{label: "开始下载", hint: "Enter", action: "enter", primary: true},
	}
	if entry, ok := f.entryByKey(f.currentBookKey); ok && len(entry.Matches) > 1 {
		buttons = append(buttons, barButton{label: "换源", hint: "s", action: "s"})
	}
	buttons = append(buttons,
		barButton{label: "勾选", hint: "Space", action: "space"},
		barButton{label: "全选", hint: "a", action: "a"},
		barButton{label: "清空", hint: "n", action: "n"},
		barButton{label: "区间", hint: "r", action: "r"},
		barButton{label: "跳转", hint: "g", action: "g"},
		barButton{label: "复制", hint: "y", action: "y"},
		barButton{label: "刷新目录", hint: "Ctrl+R", action: "ctrl+r"},
		barButton{label: "返回", hint: "Esc", action: "esc"},
	)
	lines = append(lines, a.renderBar(buttons, len(lines), width))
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
		full := "Space 勾选   a 全选   n 清空   r 区间   g 跳转   Enter 下载选项   Ctrl+R 刷新   y 复制地址"
		short := "Enter 下载选项   r 区间   y 复制"
		if entry, ok := f.entryByKey(f.currentBookKey); ok && len(entry.Matches) > 1 {
			full += "   s 换源"
			short += "   s 换源"
		}
		return full + "   Esc 返回   ? 帮助", short + "   Esc 返回   ? 帮助"
	}
	if f.searchableCount(a) == 0 {
		return "3 书源：添加、启用或导入   ? 帮助", "3 书源   ? 帮助"
	}
	if f.focus == findFocusInput {
		if f.running {
			return "Enter 重新搜索   Tab 到结果   Ctrl+E 精准匹配   Ctrl+F 来源范围   Esc 停止搜索   ? 帮助",
				"Enter 搜索   Tab 结果   Ctrl+E 精准   Esc 停止   ? 帮助"
		}
		return "Enter 搜索/打开   ↑ 历史   Tab 到结果   Ctrl+E 精准匹配   Ctrl+F 来源范围   Esc 离开输入框   ? 帮助",
			"Enter 搜索   ↑ 历史   Tab 结果   Ctrl+E 精准   Esc 离开   ? 帮助"
	}
	full := "↑↓ 选择结果   Enter 查看目录   / 修改关键词   y 复制地址   Ctrl+E 精准匹配   Ctrl+F 来源范围"
	short := "Enter 看目录   / 搜索   y 复制   Ctrl+E 精准"
	if f.hasFolded() {
		full += "   x 展开/收起"
		short += "   x 展开"
	}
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
