package tui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"legado-tui/internal/store"
)

// findText renders the current view and returns the leftmost match of want.
// Rendering also refreshes the clickable map, so a click right after this always
// resolves against what the user can see.
func (h *harness) findText(want string) (int, int) {
	h.t.Helper()
	raw := h.view()
	best := -1
	bestX, bestY := 0, 0
	for y, line := range strings.Split(raw, "\n") {
		plain := ansi.Strip(line)
		idx := strings.Index(plain, want)
		if idx < 0 {
			continue
		}
		x := ansi.StringWidth(plain[:idx])
		if best < 0 || x < bestX || (x == bestX && y < bestY) {
			best, bestX, bestY = 0, x, y
		}
	}
	if best < 0 {
		h.t.Fatalf("%q not found in view:\n%s", want, ansi.Strip(raw))
	}
	return bestX, bestY
}

func (h *harness) clickText(want string) tea.Cmd {
	h.t.Helper()
	x, y := h.findText(want)
	return h.click(x+1, y)
}

func (h *harness) click(x, y int) tea.Cmd {
	h.t.Helper()
	return h.send(tea.MouseMsg{
		Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: x, Y: y,
	})
}

// clickTarget renders, then clicks the centre of the first rectangle matching
// pred. It keeps tests readable for lists whose text also appears elsewhere.
func (h *harness) clickTarget(pred func(hitTarget) bool) tea.Cmd {
	h.t.Helper()
	h.view()
	for _, rect := range h.app.hits {
		if pred(rect.target) {
			return h.click(rect.x+rect.w/2, rect.y)
		}
	}
	h.t.Fatalf("no clickable target matched: %s", ansi.Strip(h.view()))
	return nil
}

func (h *harness) hasTarget(pred func(hitTarget) bool) bool {
	// Render first: the clickable map always describes the current screen.
	h.view()
	for _, rect := range h.app.hits {
		if pred(rect.target) {
			return true
		}
	}
	return false
}

func (h *harness) wheel(up bool) tea.Cmd {
	h.t.Helper()
	button := tea.MouseButtonWheelDown
	if up {
		button = tea.MouseButtonWheelUp
	}
	return h.send(tea.MouseMsg{Action: tea.MouseActionPress, Button: button, X: 5, Y: 5})
}

func isNav(sec sectionID) func(hitTarget) bool {
	return func(t hitTarget) bool { return t.kind == hitNav && t.index == int(sec) }
}

func TestMouseTabsAndSearchResults(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/s/search", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<div class="result"><ul>
			<li><a href="/s/book/1">第一本书</a><span class="author">作者甲</span></li>
			<li><a href="/s/book/2">第二本书</a><span class="author">作者乙</span></li>
		</ul></div>`))
	})
	for _, id := range []string{"1", "2"} {
		toc := "/s/toc/" + id
		name := "第一本书"
		if id == "2" {
			name = "第二本书"
		}
		mux.HandleFunc("/s/book/"+id, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<html><body><h1 class="name">` + name + `</h1>
				<span class="author">作者</span><p class="intro">简介</p>
				<a class="toc" href="` + toc + `">目录</a></body></html>`))
		})
		mux.HandleFunc(toc, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<ul class="chapters">
				<li><a href="/s/c/1">第一章</a></li>
				<li><a href="/s/c/2">第二章</a></li>
			</ul>`))
		})
	}
	mux.HandleFunc("/s/c/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<div id="content"><p>正文</p></div>`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "测试源")}}, nil)
	h.resize(120, 36)

	// The tab rectangles line up with the visible tab labels.
	x, y := h.findText("3 书源")
	if y != 0 {
		t.Fatalf("tab row = %d, want the header row", y)
	}
	if !h.hasTarget(isNav(secSources)) {
		t.Fatal("sources tab is not clickable")
	}
	h.click(x+1, y)
	if h.app.section != secSources {
		t.Fatalf("click on 3 书源 left section = %v", h.app.section)
	}
	h.clickText("1 找书")
	if h.app.section != secFind {
		t.Fatalf("click on 1 找书 left section = %v", h.app.section)
	}

	h.typeText("书")
	h.drainSearch(h.press("enter"))
	if h.app.find.focus != findFocusInput {
		t.Fatalf("focus after search = %v", h.app.find.focus)
	}

	// The first result is auto-selected, so clicking it opens the book at once.
	// Clicking a different row only moves the selection first.
	selected := h.app.find.selectedKey
	h.clickText("第二本书")
	if h.app.find.currentBookKey != "" {
		t.Fatalf("click on an unselected row must only select it, opened %q", h.app.find.currentBookKey)
	}
	if h.app.find.selectedKey == selected || h.app.find.selectedKey == "" {
		t.Fatal("click did not move the selection to the clicked row")
	}
	cmd := h.clickText("第二本书")
	if h.app.find.currentBookKey == "" {
		t.Fatal("second click on the selected row should open the book")
	}
	h.runTOC(cmd)
	draft := h.app.currentDraft()
	if draft == nil || !draft.Loaded {
		t.Fatalf("book did not load: %+v", draft)
	}
	if draft.Book.Name != "第二本书" {
		t.Fatalf("opened %q, want 第二本书", draft.Book.Name)
	}
}

func TestMouseTabsWinOverTypingFocus(t *testing.T) {
	h := newHarness(t, []sourceFile{{"a.json", minimalSourceJSON("https://a.test", "甲源")}}, nil)
	h.resize(60, 18)
	if h.app.find.focus != findFocusInput {
		t.Fatalf("expected the keyword box to start focused: %v", h.app.find.focus)
	}
	// Clicking a tab switches pages even though the keyword box has focus
	// (typing "3" there would be text instead).
	x, y := h.findText("3 书源")
	h.click(x+1, y)
	if h.app.section != secSources {
		t.Fatalf("header click left section = %v", h.app.section)
	}
	if got := h.app.find.input.Value(); got != "" {
		t.Fatalf("tab click typed into the keyword box: %q", got)
	}
	// Right click is a universal back.
	cmd := h.send(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonRight, X: 3, Y: 3})
	if cmd != nil {
		t.Fatalf("right click on a plain page should not return a command")
	}
}

func TestMouseChapterCheckboxAndActionBar(t *testing.T) {
	site := newFakeBookSite(t, false)
	h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, nil)
	h.resize(120, 36)
	searchAndOpenBook(t, h, "测试书")
	draft := h.app.currentDraft()
	if draft == nil || selectedCount(draft) != 5 {
		t.Fatalf("draft = %+v", draft)
	}

	// Clicking the leading checkbox column toggles; clicking the title area
	// only moves the cursor.
	h.view()
	var row hitRect
	for _, rect := range h.app.hits {
		if rect.target.kind == hitChapterToggle && rect.target.index == 1 {
			row = rect
		}
	}
	if row.w == 0 {
		t.Fatal("chapter checkbox is not clickable")
	}
	h.click(1, row.y)
	if selectedCount(draft) != 4 || draft.Selected[1] {
		t.Fatalf("checkbox click did not uncheck 第一章: selected=%d", selectedCount(draft))
	}
	h.click(row.x+8, row.y)
	if selectedCount(draft) != 4 {
		t.Fatalf("title click changed the selection: %d", selectedCount(draft))
	}
	if draft.Cursor != 1 {
		t.Fatalf("title click did not move the cursor: %d", draft.Cursor)
	}

	// The breadcrumb works as a back button.
	h.clickText("找书 › 《测试书》")
	if h.app.find.currentBookKey != "" {
		t.Fatal("breadcrumb click did not return to the results")
	}
	// The row is still selected, so a single click reopens the cached draft
	// without reloading the table of contents.
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitFindBook })
	if h.app.currentDraft() != draft {
		t.Fatal("reopening after the breadcrumb click lost the draft")
	}

	// The action bar mirrors shortcuts: 全选 and 开始下载.
	h.clickText("[a 全选]")
	if selectedCount(draft) != 5 {
		t.Fatalf("全选 button selected %d", selectedCount(draft))
	}
	h.clickText("[Enter 开始下载]")
	if h.app.overlay == nil || h.app.overlay.kind != overlayDownload {
		t.Fatalf("开始下载 button did not open the sheet: %+v", h.app.overlay)
	}

	// Options are clickable: turn EPUB off, which also disables the image rows.
	h.clickText("[x] EPUB")
	if draft.Sheet == nil || !draft.Sheet.TXT || draft.Sheet.EPUB {
		t.Fatalf("EPUB option click did not toggle: %+v", draft.Sheet)
	}
	assertContains(t, h.plainView(), "需 EPUB")

	// A click on a disabled option explains itself instead of doing nothing.
	h.clickText("嵌入封面")
	if draft.Sheet.Err == "" {
		t.Fatal("disabled option click should explain why it is unavailable")
	}
	h.clickText("[ ] EPUB")
	if !draft.Sheet.EPUB || draft.Sheet.Err != "" {
		t.Fatalf("re-enabling EPUB failed: %+v", draft.Sheet)
	}

	// Clicking the dialog's 开始下载 button creates the task.
	h.clickText("[Enter 开始下载]")
	if h.app.overlay != nil || draft.Sheet != nil {
		t.Fatalf("sheet not closed after click: overlay=%+v", h.app.overlay)
	}
	if h.app.section != secDownloads || len(h.app.tasks) != 1 {
		t.Fatalf("task not created: section=%v tasks=%d", h.app.section, len(h.app.tasks))
	}
}

func TestMouseDialogsAndOutsideClick(t *testing.T) {
	h := newHarness(t, []sourceFile{{"a.json", minimalSourceJSON("https://a.test", "甲源")}}, nil)
	h.resize(100, 30)

	// Choice dialog: click a row to pick it.
	h.clickText("[Ctrl+F 来源范围]")
	if h.app.overlay == nil || h.app.overlay.id != "scope" {
		t.Fatalf("scope dialog missing: %+v", h.app.overlay)
	}
	h.clickText("全部已启用")
	if h.app.overlay != nil {
		t.Fatalf("click on a choice did not close the dialog: %+v", h.app.overlay)
	}

	// While a dialog is open the header has no live targets, so a stray click
	// cannot change pages; it only dismisses the dialog.
	h.press("ctrl+f")
	if h.app.overlay == nil {
		t.Fatal("scope dialog missing on second open")
	}
	if h.hasTarget(isNav(secSources)) {
		t.Fatal("tabs must not be clickable while a dialog is open")
	}
	h.click(0, 0)
	if h.app.overlay != nil || h.app.section != secFind {
		t.Fatalf("header click: overlay=%v section=%v", h.app.overlay, h.app.section)
	}

	// Confirm dialog buttons (the reset-settings confirmation).
	h.press("esc")
	h.press("4")
	h.press("R")
	if h.app.overlay == nil || h.app.overlay.id != "resetSettings" {
		t.Fatalf("reset dialog missing: %+v", h.app.overlay)
	}
	h.clickText("[Esc 取消]")
	if h.app.overlay != nil {
		t.Fatalf("取消 button did not close the dialog: %+v", h.app.overlay)
	}
	h.press("1")
	h.press("?")
	if h.app.overlay == nil || h.app.overlay.id != "help" {
		t.Fatalf("help dialog missing: %+v", h.app.overlay)
	}
	// Detail dialogs scroll with the wheel and close when clicked outside.
	h.view()
	before := h.app.overlay.scroll
	h.wheel(false)
	if h.app.overlay.scroll <= before {
		t.Fatalf("wheel did not scroll the detail dialog: %d -> %d", before, h.app.overlay.scroll)
	}
	h.wheel(true)
	h.click(1, 1)
	if h.app.overlay != nil {
		t.Fatalf("outside click did not close the detail dialog: %+v", h.app.overlay)
	}
}

func TestMouseDownloadsSourcesSettings(t *testing.T) {
	h := newHarness(t, []sourceFile{
		{"a.json", minimalSourceJSON("https://a.test", "甲源")},
		{"b.json", minimalSourceJSON("https://b.test", "乙源")},
	}, nil)
	h.resize(120, 36)
	h.press("esc")

	queued := insertTestTask(t, h, "排队书", store.TaskQueued, nil)
	done := insertTestTask(t, h, "完成书", store.TaskDone, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterDone
	})

	h.press("2")
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitTask && t.id == done.ID })
	if h.app.downloads.selectedID != done.ID {
		t.Fatalf("click selected task %d, want %d", h.app.downloads.selectedID, done.ID)
	}
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitTask && t.id == done.ID })
	if h.app.overlay == nil || h.app.overlay.id != "taskDetail" {
		t.Fatalf("second click should open the task detail: %+v", h.app.overlay)
	}
	h.press("esc")

	// Wheel moves the task selection.
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitTask && t.id == queued.ID })
	if h.app.downloads.selectedID != queued.ID {
		t.Fatalf("selected = %d, want %d", h.app.downloads.selectedID, queued.ID)
	}
	h.wheel(false)
	if h.app.downloads.selectedID == queued.ID {
		t.Fatal("wheel did not move the task selection")
	}

	// The pause button acts on the selected task.
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitTask && t.id == queued.ID })
	h.clickText("[p 暂停]")
	stored, err := h.st.GetTask(queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != store.TaskPaused {
		t.Fatalf("pause button left status %s", stored.Status)
	}

	// Sources: click selects, second click starts a scoped search.
	h.press("3")
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitSource && t.key == "https://b.test" })
	if h.app.sources.selectedURL != "https://b.test" {
		t.Fatalf("source click selected %q", h.app.sources.selectedURL)
	}
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitSource && t.key == "https://b.test" })
	if h.app.section != secFind {
		t.Fatalf("second click on a source should start a scoped search: %v", h.app.section)
	}
	assertContains(t, h.plainView(), "范围: 仅《乙源》")

	// Settings: click selects a field, second click activates it.
	h.press("esc")
	h.press("4")
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitSetting && t.index == 2 })
	if h.app.settings.cursor != 2 {
		t.Fatalf("setting click cursor = %d, want 2", h.app.settings.cursor)
	}
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitSetting && t.index == 2 })
	if !h.app.settings.dirty {
		t.Fatal("second click on a toggle field should flip it")
	}
}

func TestMouseInputDialogSurvivesOutsideClick(t *testing.T) {
	h := newHarness(t, []sourceFile{{"a.json", minimalSourceJSON("https://a.test", "甲源")}}, nil)
	h.resize(100, 30)
	h.press("esc")
	h.press("3")
	h.press("i")
	if h.app.overlay == nil || h.app.overlay.id != "import" {
		t.Fatalf("import dialog missing: %+v", h.app.overlay)
	}
	// An input dialog holds typed data, so a stray outside click must not
	// discard it; only Esc or the buttons do.
	h.click(1, 1)
	if h.app.overlay == nil {
		t.Fatal("outside click must not discard a text input dialog")
	}
	h.typeText("sources.json")
	h.press("enter")
	if h.app.overlay != nil {
		t.Fatalf("Enter did not submit the import dialog: %+v", h.app.overlay)
	}
}

func TestNoticeExpires(t *testing.T) {
	h := newHarness(t, []sourceFile{{"a.json", minimalSourceJSON("https://a.test", "甲源")}}, nil)
	h.resize(80, 24)
	h.app.setNotice("ok", "已保存")
	if h.app.statusLine(80) == "" {
		t.Fatal("notice should be visible right after it is set")
	}
	h.send(tickMsg(time.Now().Add(9 * time.Second)))
	if h.app.notice.text != "" {
		t.Fatalf("notice did not expire: %+v", h.app.notice)
	}
	// Errors stay longer than success messages.
	h.app.setNotice("err", "失败了")
	h.send(tickMsg(time.Now().Add(9 * time.Second)))
	if h.app.notice.text == "" {
		t.Fatal("error notice expired too early")
	}
	h.send(tickMsg(time.Now().Add(30 * time.Second)))
	if h.app.notice.text != "" {
		t.Fatalf("error notice never expired: %+v", h.app.notice)
	}
}
