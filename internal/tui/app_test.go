package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"legado-tui/internal/store"
)

func TestNavigationFocusOverlaysAndQuitRules(t *testing.T) {
	h := newHarness(t, []sourceFile{{"a.json", minimalSourceJSON("https://nav.test", "导航源")}}, nil)
	h.resize(80, 24)

	if h.app.section != secFind || h.app.find.focus != findFocusInput {
		t.Fatalf("initial state = section %v focus %v", h.app.section, h.app.find.focus)
	}

	// While the keyword input is focused, printable characters (including
	// digits, 'q' and '?') are text, not shortcuts.
	h.typeText("12q?")
	if got := h.app.find.input.Value(); got != "12q?" {
		t.Fatalf("input value = %q, want 12q?", got)
	}
	if h.app.section != secFind || h.app.overlay != nil {
		t.Fatalf("typing triggered global actions: section=%v overlay=%v", h.app.section, h.app.overlay)
	}

	// Ctrl+F works inside the input, and an open overlay blocks numeric keys
	// and q while Esc only closes the overlay.
	h.press("ctrl+f")
	if h.app.overlay == nil || h.app.overlay.id != "scope" {
		t.Fatalf("ctrl+f did not open the scope chooser: %+v", h.app.overlay)
	}
	h.press("2")
	h.press("q")
	if h.app.section != secFind || h.app.overlay == nil {
		t.Fatalf("overlay leaked keys: section=%v overlay=%v", h.app.section, h.app.overlay)
	}
	h.press("esc")
	if h.app.overlay != nil || h.app.find.focus != findFocusInput {
		t.Fatalf("Esc closed overlay but changed input focus: overlay=%v focus=%v", h.app.overlay, h.app.find.focus)
	}

	// Esc on an idle input only blurs it, keeping the text.
	h.press("esc")
	if h.app.find.focus != findFocusList || h.app.find.input.Focused() {
		t.Fatalf("Esc did not blur input: focus=%v focused=%v", h.app.find.focus, h.app.find.input.Focused())
	}
	if got := h.app.find.input.Value(); got != "12q?" {
		t.Fatalf("blurring lost input: %q", got)
	}
	// Esc again has nothing to dismiss and must not clear results/input.
	h.press("esc")
	if got := h.app.find.input.Value(); got != "12q?" {
		t.Fatalf("second Esc changed input: %q", got)
	}

	// 1-4 switch pages and preserve find input state.
	h.press("3")
	if h.app.section != secSources {
		t.Fatalf("3 did not switch to sources: %v", h.app.section)
	}
	h.press("?")
	if h.app.overlay == nil || h.app.overlay.id != "help" {
		t.Fatalf("help overlay missing: %+v", h.app.overlay)
	}
	h.press("2")
	h.press("q")
	if h.app.section != secSources || h.app.overlay == nil {
		t.Fatalf("help overlay leaked global keys: section=%v overlay=%v", h.app.section, h.app.overlay)
	}
	h.press("esc")
	h.press("4")
	if h.app.section != secSettings {
		t.Fatalf("4 did not switch to settings: %v", h.app.section)
	}
	h.press("1")
	if h.app.section != secFind || h.app.find.input.Value() != "12q?" {
		t.Fatalf("find state was not preserved: section=%v value=%q", h.app.section, h.app.find.input.Value())
	}

	// '/' returns focus to the input; then q, 1 and ? are text again.
	h.press("/")
	if h.app.find.focus != findFocusInput {
		t.Fatalf("/ did not focus input: %v", h.app.find.focus)
	}
	h.press("q")
	h.press("1")
	h.press("?")
	if got := h.app.find.input.Value(); got != "12q?q1?" {
		t.Fatalf("input after typing = %q, want 12q?q1?", got)
	}
	if h.app.section != secFind || h.app.overlay != nil {
		t.Fatalf("typing while focused triggered shortcuts: section=%v overlay=%v", h.app.section, h.app.overlay)
	}

	// Ctrl+C always quits immediately, even while typing.
	quitMsgFrom(t, h.press("ctrl+c"))

	// q on a list page with no tasks quits directly.
	h.press("esc")
	quitMsgFrom(t, h.press("q"))

	// Small terminals show a clear notice instead of a broken layout.
	h.resize(59, 18)
	assertContains(t, h.plainView(), "终端窗口过小")
	h.resize(60, 18)
	assertNotContains(t, h.plainView(), "终端窗口过小")
	assertViewFits(t, h.view(), 60, 18)

	// With active and failed tasks, the 60-column header keeps all four
	// destinations and badges visible.
	insertTestTask(t, h, "排队书", store.TaskQueued, nil)
	insertTestTask(t, h, "失败书", store.TaskFailed, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterFailed
		task.Error = "搜索失败"
	})
	h.resize(60, 18)
	raw := h.view()
	assertViewFits(t, raw, 60, 18)
	header := ansiFirstLine(h.plainView())
	for _, want := range []string{"1 找书", "2 下载 (1)!", "3 书源", "4 设置"} {
		assertContains(t, header, want)
	}
	for _, size := range [][2]int{{80, 24}, {120, 36}} {
		h.resize(size[0], size[1])
		assertViewFits(t, h.view(), size[0], size[1])
	}
}

func ansiFirstLine(text string) string {
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			return text[:i]
		}
	}
	return text
}

func TestQuitConfirmAndImmediateExit(t *testing.T) {
	h := newHarness(t, nil, nil)
	h.resize(80, 24)
	queued := insertTestTask(t, h, "排队书", store.TaskQueued, nil)
	insertTestTask(t, h, "失败书", store.TaskFailed, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterFailed
		task.Error = "boom"
	})

	h.press("2")
	h.press("q")
	if h.app.overlay == nil || h.app.overlay.id != "quit" {
		t.Fatalf("q with active tasks should open quit confirmation: %+v", h.app.overlay)
	}
	lines := h.plainView()
	assertContains(t, lines, "确认退出")
	assertContains(t, lines, "1 个运行或排队中的任务")
	assertContains(t, lines, "失败任务")
	if h.app.section != secDownloads {
		t.Fatalf("section = %v, want downloads", h.app.section)
	}
	// Global shortcuts do not leak while the confirmation is open.
	h.press("1")
	if h.app.section != secDownloads {
		t.Fatalf("number key leaked through quit confirmation: %v", h.app.section)
	}
	h.press("esc")
	if h.app.overlay != nil {
		t.Fatal("Esc did not close quit confirmation")
	}
	h.press("q")
	quitMsgFrom(t, h.press("enter"))
	if queued.Status != store.TaskQueued && queued.ID != h.app.tasks[0].ID {
		t.Fatalf("unexpected task state: %+v", queued)
	}

	// Ctrl+C bypasses overlays and confirmations.
	h.press("?")
	if h.app.overlay == nil {
		t.Fatal("help overlay should be open")
	}
	quitMsgFrom(t, h.press("ctrl+c"))

	// With settings dirty, q asks about saving before quitting. Choosing
	// "继续编辑" keeps the draft and the app open.
	h.press("esc")
	h.press("4")
	h.press("down") // defaultTXT
	h.press("enter")
	if !h.app.settings.dirty {
		t.Fatal("toggle should make settings dirty")
	}
	h.press("q")
	if h.app.overlay == nil || h.app.overlay.id != "settingsDirty" {
		t.Fatalf("q with dirty settings should prompt: %+v", h.app.overlay)
	}
	assertContains(t, h.plainView(), "保存修改并退出")
	h.press("down")
	h.press("down")
	h.press("enter") // 继续编辑
	if h.app.overlay != nil || h.app.section != secSettings || !h.app.settings.dirty {
		t.Fatalf("continue editing state: overlay=%v section=%v dirty=%v", h.app.overlay, h.app.section, h.app.settings.dirty)
	}
}

func TestCtrlCIsAlwaysImmediate(t *testing.T) {
	h := newHarness(t, nil, nil)
	h.resize(60, 18)
	cmd := h.send(tea.KeyMsg{Type: tea.KeyCtrlC})
	quitMsgFrom(t, cmd)
}
