package tui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"legado-tui/internal/engine"
	"legado-tui/internal/store"
)

func TestCopyActionsNoticeLogAndPathClicks(t *testing.T) {
	site := newFakeBookSite(t, false)
	h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, nil)
	h.resize(120, 36)
	var copied []string
	h.app.copyText = func(text string) error {
		copied = append(copied, text)
		return nil
	}

	// Copy the selected book's detail URL from the result list.
	h.typeText("测试书")
	h.drainSearch(h.press("enter"))
	h.press("esc") // move focus to the result list (results exist)
	h.press("y")
	if len(copied) == 0 || !strings.Contains(copied[len(copied)-1], "/s/book/1") {
		t.Fatalf("book URL was not copied: %v", copied)
	}
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "已复制") {
		t.Fatalf("copy notice = %+v", h.app.notice)
	}

	// The status line advertises the message log, and ! opens it with the full
	// history even after the transient notice expires.
	h.view()
	if !h.hasTarget(func(target hitTarget) bool { return target.kind == hitButton && target.key == "!" }) {
		t.Fatal("status line is not clickable for the message log")
	}
	h.app.expireNotice(time.Now().Add(time.Hour))
	h.press("!")
	if h.app.overlay == nil || h.app.overlay.id != "noticeLog" {
		t.Fatalf("message log overlay missing: %+v", h.app.overlay)
	}
	assertContains(t, h.plainView(), "已复制书籍地址")
	// Detail overlays support filtering and copying all content.
	h.press("/")
	h.typeText("书籍")
	h.press("enter")
	assertContains(t, h.plainView(), "过滤: 书籍")
	assertNotContains(t, h.plainView(), "还没有消息记录")
	h.press("y")
	if len(copied) == 0 || !strings.Contains(copied[len(copied)-1], "已复制书籍地址") {
		t.Fatalf("detail copy did not copy full lines: %v", copied)
	}
	h.press("esc") // clear filter
	h.press("esc") // close

	// Settings footer paths are clickable to copy.
	h.press("4")
	h.view()
	cmd := h.clickTarget(func(target hitTarget) bool {
		return target.kind == hitCopyPath && target.key == h.paths.ConfigFile
	})
	if cmd != nil {
		t.Fatalf("copy path click returned a command: %T", cmd)
	}
	if len(copied) == 0 || copied[len(copied)-1] != h.paths.ConfigFile {
		t.Fatalf("clicked path was not copied: %v", copied)
	}
	// y copies the selected field value.
	h.press("y")
	if len(copied) == 0 || copied[len(copied)-1] != h.app.settings.draft.OutputDir {
		t.Fatalf("settings field copy = %v", copied)
	}
}

func TestDownloadSheetOutputDirEditableAndValidated(t *testing.T) {
	site := newFakeBookSite(t, false)
	newDir := filepath.Join(t.TempDir(), "per-task")
	h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, nil)
	h.resize(120, 36)
	searchAndOpenBook(t, h, "测试书")
	draft := h.app.currentDraft()

	h.press("enter")
	// Output directory is the fifth option; Up wraps from TXT to it.
	h.press("up")
	if draft.Sheet.Cursor != 4 {
		t.Fatalf("cursor = %d, want output directory row", draft.Sheet.Cursor)
	}
	h.press("space")
	if h.app.overlay == nil || h.app.overlay.id != "sheet:outputDir" {
		t.Fatalf("output directory editor missing: %+v", h.app.overlay)
	}
	h.press("ctrl+u")
	h.press("enter") // empty is rejected in place
	if h.app.overlay == nil || h.app.overlay.errorText == "" {
		t.Fatal("empty output directory should keep the editor open with an error")
	}
	h.typeText(newDir)
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.kind != overlayDownload {
		t.Fatalf("editor did not return to the sheet: %+v", h.app.overlay)
	}
	if draft.Sheet.OutputDir != newDir {
		t.Fatalf("sheet output dir = %q, want %q", draft.Sheet.OutputDir, newDir)
	}
	h.press("enter") // confirm sheet
	if h.app.overlay != nil || len(h.app.tasks) != 1 {
		t.Fatalf("confirm failed: overlay=%v tasks=%d", h.app.overlay, len(h.app.tasks))
	}
	if got := h.app.tasks[0].ExportOptions.OutputDir; got != newDir {
		t.Fatalf("task output dir = %q, want %q", got, newDir)
	}
	if h.app.savedSettings.OutputDir == newDir {
		t.Fatal("per-task output dir leaked into saved settings")
	}
}

func TestChoiceAndDetailFiltering(t *testing.T) {
	h := newHarness(t, []sourceFile{
		{"a.json", minimalSourceJSON("https://a.test", "甲源")},
		{"b.json", minimalSourceJSON("https://b.test", "乙源")},
		{"c.json", minimalSourceJSON("https://c.test", "丙源")},
	}, nil)
	h.resize(100, 30)
	h.press("ctrl+f")
	o := h.app.overlay
	if o == nil || o.id != "scope" {
		t.Fatalf("scope overlay missing: %+v", o)
	}
	h.press("/")
	h.typeText("乙")
	view := h.plainView()
	assertContains(t, view, "过滤: 乙")
	assertContains(t, view, "仅《乙源》")
	assertNotContains(t, view, "仅《甲源》")
	// Enter selects the first matching choice even though the original cursor
	// pointed at "全部已启用".
	h.press("enter")
	if h.app.overlay != nil || h.app.find.scope.SourceName != "乙源" {
		t.Fatalf("filtered choice selected wrong scope: overlay=%v scope=%+v", h.app.overlay, h.app.find.scope)
	}
	h.press("esc") // leave the keyword box before using global shortcuts

	// Detail overlay filtering: "/" filters lines, Enter keeps the filter, Esc
	// clears it, and a second Esc closes the dialog.
	h.press("?")
	if h.app.overlay == nil || h.app.overlay.id != "help" {
		t.Fatalf("help overlay missing: %+v", h.app.overlay)
	}
	h.press("/")
	h.typeText("下载")
	h.press("enter")
	assertContains(t, h.plainView(), "过滤: 下载")
	assertContains(t, h.plainView(), "下载")
	h.press("esc")
	if h.app.overlay == nil || h.app.overlay.filter != "" {
		t.Fatalf("first Esc should clear the filter and keep the dialog: %+v", h.app.overlay)
	}
	h.press("esc")
	if h.app.overlay != nil {
		t.Fatalf("second Esc should close the dialog: %+v", h.app.overlay)
	}
}

func TestSourcesFilterAndEscNavigation(t *testing.T) {
	h := newHarness(t, []sourceFile{
		{"a.json", minimalSourceJSON("https://a.test", "甲源")},
		{"b.json", minimalSourceJSON("https://b.test", "乙源")},
		{"c.json", minimalSourceJSON("https://c.test", "丙源")},
	}, nil)
	h.resize(100, 30)
	var copied string
	h.app.copyText = func(text string) error { copied = text; return nil }
	h.press("esc")
	h.press("3")
	h.press("/")
	h.typeText("乙")
	view := h.plainView()
	assertContains(t, view, "过滤: 乙")
	assertContains(t, view, "匹配 1/3")
	assertContains(t, view, "乙源")
	assertNotContains(t, view, "甲源")
	h.press("enter") // keep filter
	if h.app.sources.filtering || h.app.sources.filter != "乙" {
		t.Fatalf("filter state = %q filtering=%v", h.app.sources.filter, h.app.sources.filtering)
	}
	h.press("y")
	if copied != "https://b.test" {
		t.Fatalf("copied source URL = %q, want https://b.test", copied)
	}
	h.press("esc") // clear filter first
	if h.app.sources.filter != "" || h.app.section != secSources {
		t.Fatalf("first Esc should clear the filter: filter=%q section=%v", h.app.sources.filter, h.app.section)
	}
	h.press("esc") // then return to find
	if h.app.section != secFind {
		t.Fatalf("second Esc should return to find, got %v", h.app.section)
	}
}

func TestSearchHistoryAndTypeToSearch(t *testing.T) {
	server := newResultServer(t, [][2]string{{"甲书", "作者甲"}})
	h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "甲源")}}, nil)
	h.resize(100, 30)
	h.typeText("甲")
	h.drainSearch(h.press("enter"))
	h.press("ctrl+u")
	h.typeText("乙")
	h.drainSearch(h.press("enter"))
	f := &h.app.find
	if len(f.history) < 2 || f.history[0] != "乙" || f.history[1] != "甲" {
		t.Fatalf("history = %v, want 乙 then 甲", f.history)
	}
	persisted, err := h.st.SearchHistory(10)
	if err != nil || len(persisted) < 2 || persisted[0] != "乙" {
		t.Fatalf("persisted history = %v err=%v", persisted, err)
	}
	h.press("up")
	if got := f.input.Value(); got != "乙" {
		t.Fatalf("up once = %q, want 乙", got)
	}
	h.press("up")
	if got := f.input.Value(); got != "甲" {
		t.Fatalf("up twice = %q, want 甲", got)
	}
	h.press("down")
	if got := f.input.Value(); got != "乙" {
		t.Fatalf("down = %q, want 乙", got)
	}
	// Esc from results returns to the keyword box; Esc again moves to the list,
	// where typing a non-shortcut character starts a new search.
	h.press("esc")
	if f.focus != findFocusList {
		t.Fatalf("Esc should move focus to the result list: %v", f.focus)
	}
	h.typeText("新")
	if f.focus != findFocusInput || f.input.Value() != "新" {
		t.Fatalf("type-to-search = focus %v value %q", f.focus, f.input.Value())
	}
}

func TestRetryFailedSourcesKeepsCompletedResults(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`<div class="result"><ul><li><a href="/s/book/1">重试书</a><span class="author">作者</span></li></ul></div>`))
	}))
	defer server.Close()
	h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "重试源")}}, nil)
	h.resize(100, 30)
	h.typeText("重试书")
	h.drainSearch(h.press("enter"))
	f := &h.app.find
	if len(f.groups) != 1 || f.groups[0].State != groupFailed {
		t.Fatalf("initial group = %+v", f.groups)
	}
	fail.Store(false)
	// Ctrl+T works while the keyword box is focused.
	cmd := h.press("ctrl+t")
	if cmd == nil {
		t.Fatal("retry did not start a search")
	}
	h.drainSearch(cmd)
	if f.groups[0].State != groupDone || len(f.groups[0].Books) != 1 {
		t.Fatalf("retried group = %+v", f.groups[0])
	}
	assertContains(t, h.plainView(), "重试书")
}

func TestDownloadsFilterClearDoneProgressAndCopy(t *testing.T) {
	h := newHarness(t, nil, nil)
	outDir := t.TempDir()
	outFile := filepath.Join(outDir, "完成书.txt")
	if err := os.WriteFile(outFile, []byte("done"), 0o644); err != nil {
		t.Fatal(err)
	}
	running := insertTestTask(t, h, "运行书", store.TaskRunning, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterRunning
		task.CreatedAt = time.Now().Add(-5 * time.Second)
	})
	done := insertTestTask(t, h, "完成书", store.TaskDone, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterDone
		task.OutputTXT = outFile
	})
	h.resize(120, 36)
	h.press("2")
	view := h.plainView()
	assertContains(t, view, "筛选: 全部")
	assertContains(t, view, "当前《第二章》")
	assertContains(t, view, "用时")
	if h.app.downloads.selectedID != running.ID {
		t.Fatalf("selected = %d, want running %d", h.app.downloads.selectedID, running.ID)
	}
	h.press("enter")
	assertContains(t, h.plainView(), "当前章节: 《第二章》")
	assertContains(t, h.plainView(), "用时:")
	h.press("esc")

	// f cycles filters; active shows only the running task, done only the done one.
	h.press("f")
	if h.app.downloads.filter != downloadsFilterActive {
		t.Fatalf("filter = %v, want active", h.app.downloads.filter)
	}
	assertContains(t, h.plainView(), "运行书")
	assertNotContains(t, h.plainView(), "完成书")
	h.press("f")
	if h.app.downloads.filter != downloadsFilterAttention {
		t.Fatalf("filter = %v, want attention", h.app.downloads.filter)
	}
	assertContains(t, h.plainView(), "当前筛选“需要处理”下没有任务")
	h.press("f")
	if h.app.downloads.filter != downloadsFilterDone {
		t.Fatalf("filter = %v, want done", h.app.downloads.filter)
	}
	assertContains(t, h.plainView(), "完成书")
	var copied string
	h.app.copyText = func(text string) error { copied = text; return nil }
	h.press("y")
	if copied != outFile {
		t.Fatalf("copied output path = %q, want %q", copied, outFile)
	}

	// Clearing completed records starts on Cancel; Tab confirms and keeps files.
	h.press("C")
	if h.app.overlay == nil || h.app.overlay.id != "clearDoneTasks" || h.app.overlay.confirmFocus != 1 {
		t.Fatalf("clear confirmation = %+v", h.app.overlay)
	}
	h.press("enter") // cancels
	if h.app.overlay != nil {
		t.Fatal("Enter on safe default should cancel")
	}
	if _, err := h.st.GetTask(done.ID); err != nil {
		t.Fatalf("cancel removed task: %v", err)
	}
	h.press("C")
	h.press("tab")
	h.press("enter")
	if _, err := h.st.GetTask(done.ID); err == nil {
		t.Fatal("completed task record was not removed")
	}
	if _, err := h.st.GetTask(running.ID); err != nil {
		t.Fatalf("running task was removed: %v", err)
	}
	if _, err := os.Stat(outFile); err != nil {
		t.Fatalf("exported file was removed: %v", err)
	}
	h.press("esc") // clear filter
	if h.app.downloads.filter != downloadsFilterAll {
		t.Fatalf("Esc should clear filter, got %v", h.app.downloads.filter)
	}
	h.press("esc") // back to find
	if h.app.section != secFind {
		t.Fatalf("Esc from downloads returned to %v", h.app.section)
	}
}

func TestSettingsNumberEditDescriptionWritableAndOpenOutput(t *testing.T) {
	h := newHarness(t, nil, nil)
	h.resize(100, 30)
	var copied string
	h.app.copyText = func(text string) error { copied = text; return nil }
	h.press("esc")
	h.press("4")
	settingsCursorTo(h, "sourceConcurrency")
	assertContains(t, h.plainView(), "说明:")
	assertContains(t, h.plainView(), "同时发出的请求数")
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.id != "setting:number:sourceConcurrency" {
		t.Fatalf("number editor missing: %+v", h.app.overlay)
	}
	h.press("ctrl+u")
	h.typeText("5")
	h.press("enter")
	if h.app.settings.draft.SourceConcurrency != 5 {
		t.Fatalf("sourceConcurrency = %d, want 5", h.app.settings.draft.SourceConcurrency)
	}
	// Out-of-range typed value keeps the editor open with an inline error.
	h.press("enter")
	h.press("ctrl+u")
	h.typeText("99")
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.errorText == "" {
		t.Fatal("out-of-range value should keep the editor open")
	}
	h.press("esc")

	// y copies the selected field value.
	settingsCursorTo(h, "outputDir")
	h.press("y")
	if copied != h.app.settings.draft.OutputDir {
		t.Fatalf("copied field value = %q", copied)
	}
	// O opens the output directory.
	h.press("O")
	if len(h.opened) == 0 || h.opened[len(h.opened)-1] != h.app.settings.draft.OutputDir {
		t.Fatalf("opened = %v", h.opened)
	}

	// A file path cannot be used as the output directory.
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.press("enter")
	h.press("ctrl+u")
	h.typeText(notDir)
	h.press("enter")
	h.press("s")
	if h.app.settings.errors["outputDir"] == "" || !strings.Contains(h.app.settings.errors["outputDir"], "不可写") {
		t.Fatalf("outputDir errors = %v", h.app.settings.errors)
	}
	if h.app.settings.dirty == false {
		t.Fatal("failed save should keep the draft dirty")
	}
}

func TestOverlayInputClearAndSelectedRowGlyphs(t *testing.T) {
	h := newHarness(t, []sourceFile{{"s.json", minimalSourceJSON("https://a.test", "甲源")}}, nil)
	h.resize(100, 30)
	// Ctrl+U clears the whole overlay input, not only text before the cursor.
	h.press("esc")
	h.press("4")
	settingsCursorTo(h, "outputDir")
	h.press("enter")
	h.press("ctrl+u")
	h.typeText("abc")
	h.press("left")
	h.press("left")
	h.press("ctrl+u")
	if got := h.app.overlay.input.Value(); got != "" {
		t.Fatalf("Ctrl+U left %q, want empty", got)
	}
	h.press("esc")
	h.press("1")

	// Selected rows carry a glyph prefix so the cursor is visible without color.
	h.app.find.books = []bookEntry{{
		Key: "k", Title: "测试书", Author: "作者",
		Matches: []bookMatch{{SourceURL: "https://a.test", SourceName: "甲源",
			Book: engine.Book{Name: "测试书", Author: "作者", BookURL: "https://a.test/book"}}},
	}}
	h.app.find.selectedKey = "k"
	h.app.find.focus = findFocusList
	h.app.find.input.Blur()
	h.view()
	assertContains(t, h.plainView(), "› 测试书")

	h.press("3")
	h.view()
	assertContains(t, h.plainView(), "› ●")

	h.press("2")
	insertTestTask(t, h, "运行书", store.TaskRunning, nil)
	h.press("2")
	h.view()
	assertContains(t, h.plainView(), "› [")
}

func TestBarOverflowShowsEllipsis(t *testing.T) {
	site := newFakeBookSite(t, false)
	h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, nil)
	h.resize(60, 18)
	searchAndOpenBook(t, h, "测试书")
	h.view()
	assertContains(t, h.plainView(), "…")
}
