package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourcesEmptyStateRescanAndOpenDir(t *testing.T) {
	h := newHarness(t, nil, nil)
	h.resize(120, 30)

	// Find page with no sources shows onboarding and does not let the hidden
	// input swallow typing.
	plain := h.plainView()
	assertViewFits(t, h.view(), 120, 30)
	assertContains(t, plain, "还没有可搜索的书源")
	assertContains(t, plain, h.sourceDir)
	assertContains(t, plain, "3 书源")
	if h.app.find.focus != findFocusList || h.app.find.input.Focused() {
		t.Fatalf("focus with no sources: %v focused=%v", h.app.find.focus, h.app.find.input.Focused())
	}
	h.press("/")
	h.typeText("a")
	if h.app.find.focus != findFocusList || h.app.find.input.Value() != "" {
		t.Fatalf("hidden input accepted text with no sources: focus=%v value=%q", h.app.find.focus, h.app.find.input.Value())
	}
	assertNotContains(t, h.plainView(), "Enter 搜索")

	h.press("3")
	if h.app.section != secSources {
		t.Fatalf("section = %v, want sources", h.app.section)
	}
	plain = h.plainView()
	assertViewFits(t, h.view(), 120, 30)
	assertContains(t, plain, "source 目录里还没有可用的书源文件")
	assertContains(t, plain, h.sourceDir)
	for _, want := range []string{"i 导入", "r 重扫", "o 打开目录", "? 帮助"} {
		assertContains(t, plain, want)
	}

	// o opens the source directory through the injected opener.
	h.press("o")
	if len(h.opened) != 1 || h.opened[0] != h.sourceDir {
		t.Fatalf("opened = %v, want source dir %s", h.opened, h.sourceDir)
	}
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "书源目录") {
		t.Fatalf("open dir notice = %+v", h.app.notice)
	}
	h.openErr = errors.New("没有图形环境")
	h.press("o")
	if h.app.notice.kind != "err" || !strings.Contains(h.app.notice.text, "无法打开书源目录") || !strings.Contains(h.app.notice.text, h.sourceDir) {
		t.Fatalf("open dir failure notice = %+v", h.app.notice)
	}
	h.openErr = nil

	// r rescans the empty directory and finds a newly added file.
	h.press("r")
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "0 条书源") {
		t.Fatalf("rescan empty notice = %+v", h.app.notice)
	}
	writeSourceFile(t, h.sourceDir, "nav.json", minimalSourceJSON("https://nav.test", "导航源"))
	h.press("r")
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "1 条书源") {
		t.Fatalf("rescan notice = %+v", h.app.notice)
	}
	if len(h.app.catalog.Entries) != 1 {
		t.Fatalf("catalog entries = %+v", h.app.catalog.Entries)
	}
	plain = h.plainView()
	assertViewFits(t, h.view(), 120, 30)
	assertContains(t, plain, "导航源")
	full, _ := h.app.sources.hints(h.app)
	for _, want := range []string{"Enter 搜索", "Space 禁用", "c Cookie", "i 导入", "r 重扫", "o 打开目录", "? 帮助"} {
		assertContains(t, full, want)
	}
	assertNotContains(t, full, "x 删除")

	// Back on find, onboarding is gone and / now focuses the input.
	h.press("1")
	plain = h.plainView()
	assertNotContains(t, plain, "还没有可搜索的书源")
	h.press("/")
	if h.app.find.focus != findFocusInput || !h.app.find.input.Focused() {
		t.Fatalf("focus after adding source: %v focused=%v", h.app.find.focus, h.app.find.input.Focused())
	}
}

func TestSourcesDetailsIssuesCookieImportAndManualDelete(t *testing.T) {
	validWithGroup := `{"bookSourceUrl":"https://a.test","bookSourceName":"甲源","bookSourceGroup":"历史","searchUrl":"/s?q={{key}}","ruleSearch":{"bookList":".item","name":"tag.a@text","bookUrl":"tag.a@href"}}`
	files := []sourceFile{
		{"a.json", validWithGroup},
		{"b.json", minimalSourceJSON("https://b.test", "乙源")},
		{"bad.json", `{not json`},
		{"u.json", `{"bookSourceUrl":"https://u.test","bookSourceName":"不支持源","mainJs":"function search(){}"}`},
		{"x1.json", `{"bookSourceUrl":"https://conflict.test","bookSourceName":"冲突甲"}`},
		{"x2.json", `{"bookSourceUrl":"https://conflict.test","bookSourceName":"冲突乙"}`},
	}
	h := newHarness(t, files, nil)
	h.resize(80, 24)

	if len(h.app.catalog.Entries) != 3 || len(h.app.catalog.Issues) != 2 {
		t.Fatalf("catalog entries=%d issues=%d", len(h.app.catalog.Entries), len(h.app.catalog.Issues))
	}
	h.press("esc") // leave the find input so 3 switches sections
	h.press("3")
	plain := h.plainView()
	assertViewFits(t, h.view(), 80, 24)
	for _, want := range []string{"3 条", "启用 3", "不兼容 1", "2 个书源问题", "按 v", "甲源", "乙源", "不支持源", "启用", "source 文件", "https://a.test", "Cookie 0 条", "历史", "不能在这里删除"} {
		assertContains(t, plain, want)
	}
	full, _ := h.app.sources.hints(h.app)
	for _, want := range []string{"Enter 搜索", "Space 禁用", "c Cookie", "i 导入", "r 重扫", "v 问题", "o 打开目录", "? 帮助"} {
		assertContains(t, full, want)
	}
	assertNotContains(t, full, "x 删除")

	// v shows complete issue details including file, kind and conflict files.
	h.press("v")
	if h.app.overlay == nil || h.app.overlay.id != "sourceIssues" {
		t.Fatalf("v did not open source issues: %+v", h.app.overlay)
	}
	issues := h.plainView()
	assertContains(t, issues, "共 2 个问题")
	assertContains(t, issues, "bad.json")
	joined := strings.Join(h.app.overlay.lines, "\n")
	for _, want := range []string{"bad.json", "[条目]", "JSON 解析失败", "https://conflict.test", "[冲突]", "x1.json", "x2.json"} {
		assertContains(t, joined, want)
	}
	h.resize(60, 18)
	assertViewFits(t, h.view(), 60, 18)
	h.press("esc")
	if h.app.overlay != nil {
		t.Fatal("Esc did not close issue overlay")
	}
	h.resize(80, 24)

	// Space toggles enabled state and changes the main action hint.
	h.press("space")
	if entry, ok := h.app.catalog.Find("https://a.test"); !ok || entry.Enabled {
		t.Fatalf("甲源 should be disabled: %+v ok=%v", entry, ok)
	}
	if h.app.notice.kind != "" || !strings.Contains(h.app.notice.text, "已禁用《甲源》") {
		t.Fatalf("disable notice = %+v", h.app.notice)
	}
	plain = h.plainView()
	assertContains(t, plain, "○")
	assertContains(t, plain, "禁用")
	full, _ = h.app.sources.hints(h.app)
	assertContains(t, full, "Enter 启用并搜索")
	assertContains(t, full, "Space 启用")
	h.press("space")
	if entry, ok := h.app.catalog.Find("https://a.test"); !ok || !entry.Enabled {
		t.Fatalf("甲源 should be enabled again: %+v ok=%v", entry, ok)
	}
	assertContains(t, h.app.notice.text, "已启用《甲源》")

	// Enter on an enabled source opens find scoped only to it.
	h.press("down")
	h.press("enter")
	if h.app.section != secFind || h.app.find.scope.All || h.app.find.scope.SourceName != "乙源" {
		t.Fatalf("scoped search state: section=%v scope=%+v", h.app.section, h.app.find.scope)
	}
	if h.app.find.focus != findFocusInput || h.app.find.input.Value() != "" {
		t.Fatalf("scoped find focus/value: focus=%v value=%q", h.app.find.focus, h.app.find.input.Value())
	}
	assertContains(t, h.plainView(), "范围: 仅《乙源》")

	// Unsupported source: Enter explains why, footer does not advertise search.
	h.press("esc") // leave the focused find input before switching sections
	h.press("3")
	h.press("down")
	if h.app.section != secSources {
		t.Fatalf("section = %v, want sources", h.app.section)
	}
	full, _ = h.app.sources.hints(h.app)
	assertNotContains(t, full, "Enter 搜索")
	assertNotContains(t, full, "Enter 启用并搜索")
	assertContains(t, h.plainView(), "不支持")
	assertContains(t, h.plainView(), "mainJs")
	h.press("enter")
	if h.app.overlay != nil || h.app.section != secSources {
		t.Fatalf("unsupported source Enter state: overlay=%v section=%v", h.app.overlay, h.app.section)
	}
	if h.app.notice.kind != "err" || !strings.Contains(h.app.notice.text, "暂不支持") {
		t.Fatalf("unsupported notice = %+v", h.app.notice)
	}

	// Cookie input: empty is rejected in place; valid cookie is persisted.
	h.press("home")
	h.press("c")
	if h.app.overlay == nil || h.app.overlay.id != "cookie" {
		t.Fatalf("c did not open cookie input: %+v", h.app.overlay)
	}
	assertContains(t, h.plainView(), "设置 Cookie")
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.errorText != "Cookie 不能为空" {
		t.Fatalf("empty cookie should stay open: %+v", h.app.overlay)
	}
	assertContains(t, h.plainView(), "Cookie 不能为空")
	h.typeText("sid=abc; theme=dark")
	h.press("enter")
	if h.app.overlay != nil {
		t.Fatalf("valid cookie left overlay open: %+v", h.app.overlay)
	}
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "Cookie 已保存") {
		t.Fatalf("cookie notice = %+v", h.app.notice)
	}
	state, err := h.st.GetSourceState("https://a.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Cookies) < 1 {
		t.Fatalf("cookie was not persisted: %+v", state)
	}
	foundSID := false
	for _, cookie := range state.Cookies {
		if cookie.Name == "sid" && cookie.Value == "abc" {
			foundSID = true
		}
	}
	if !foundSID {
		t.Fatalf("sid cookie missing: %+v", state.Cookies)
	}
	assertContains(t, h.plainView(), "Cookie 2 条")

	// Importing a mixed document reports success and skipped entries.
	importPath := filepath.Join(t.TempDir(), "manual.json")
	importContent := `[
		{"bookSourceUrl":"https://manual.test","bookSourceName":"手动源","searchUrl":"/s?q={{key}}","ruleSearch":{"bookList":".item","name":"tag.a@text","bookUrl":"tag.a@href"}},
		{"bookSourceName":"缺少地址"}
	]`
	if err := os.WriteFile(importPath, []byte(importContent), 0o644); err != nil {
		t.Fatal(err)
	}
	h.press("i")
	if h.app.overlay == nil || h.app.overlay.id != "import" {
		t.Fatalf("i did not open import input: %+v", h.app.overlay)
	}
	h.typeText(importPath)
	cmd := h.press("enter")
	h.runImport(cmd)
	if h.app.overlay == nil || h.app.overlay.id != "importResult" {
		t.Fatalf("import result overlay missing: %+v", h.app.overlay)
	}
	result := h.plainView()
	assertContains(t, result, "成功导入 1 条")
	assertContains(t, result, "手动源")
	assertContains(t, result, "跳过 1 条")
	assertContains(t, result, "缺少 bookSourceUrl")
	if entry, ok := h.app.catalog.Find("https://manual.test"); !ok || !entry.Manual || !entry.Enabled {
		t.Fatalf("manual source missing/incorrect: %+v ok=%v", entry, ok)
	}
	if h.app.sources.selectedURL != "https://manual.test" {
		t.Fatalf("manual source not selected after import: %q", h.app.sources.selectedURL)
	}
	assertContains(t, h.app.notice.text, "已导入 1 条书源")
	h.press("esc")
	plain = h.plainView()
	assertContains(t, plain, "手动源")
	assertContains(t, plain, "手动导入")
	assertContains(t, plain, "可按 x 删除")
	full, _ = h.app.sources.hints(h.app)
	assertContains(t, full, "x 删除")

	// Deleting a manual source requires confirmation and leaves source files alone.
	h.press("x")
	if h.app.overlay == nil || h.app.overlay.id != "deleteSource" {
		t.Fatalf("x did not open delete confirmation: %+v", h.app.overlay)
	}
	confirm := h.plainView()
	assertContains(t, confirm, "删除手动导入的书源《手动源》？")
	assertContains(t, confirm, "只删除手动导入的副本")
	assertContains(t, confirm, "不会修改 source 目录")
	h.press("esc")
	if h.app.overlay != nil {
		t.Fatal("Esc did not cancel manual source deletion")
	}
	if _, ok := h.app.catalog.Find("https://manual.test"); !ok {
		t.Fatal("manual source was deleted despite cancel")
	}
	h.press("x")
	h.press("enter")
	if h.app.overlay != nil {
		t.Fatal("overlay should close after source deletion")
	}
	if _, ok := h.app.catalog.Find("https://manual.test"); ok {
		t.Fatal("manual source still present after delete")
	}
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "已删除手动导入的书源") {
		t.Fatalf("delete source notice = %+v", h.app.notice)
	}
	if _, err := os.Stat(filepath.Join(h.sourceDir, "a.json")); err != nil {
		t.Fatalf("source directory file was modified: %v", err)
	}

	// Import failure is shown with the full reason in a result overlay.
	h.press("i")
	missing := filepath.Join(t.TempDir(), "missing.json")
	h.typeText(missing)
	h.runImport(h.press("enter"))
	if h.app.overlay == nil || h.app.overlay.id != "importResult" {
		t.Fatalf("failed import overlay missing: %+v", h.app.overlay)
	}
	failed := h.plainView()
	assertContains(t, failed, "导入书源结果")
	assertContains(t, failed, "读取失败")
	assertContains(t, failed, "请检查本地路径或 URL")
	h.press("esc")

	// Rescan surfaces the same issue count.
	h.press("r")
	if h.app.notice.kind != "warn" || !strings.Contains(h.app.notice.text, "2 个问题可按 v 查看") {
		t.Fatalf("rescan notice = %+v", h.app.notice)
	}
}
