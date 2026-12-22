package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"legado-tui/internal/config"
)

func readConfigFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config %s: %v", path, err)
	}
	return string(data)
}

func settingsCursorTo(h *harness, key string) {
	h.t.Helper()
	target := -1
	for i, field := range settingFields {
		if field.key == key {
			target = i
			break
		}
	}
	if target < 0 {
		h.t.Fatalf("unknown setting field %q", key)
	}
	for steps := 0; steps < len(settingFields)*2 && h.app.settings.cursor != target; steps++ {
		if h.app.settings.cursor < target {
			h.press("down")
		} else {
			h.press("up")
		}
	}
	if h.app.settings.cursor != target {
		h.t.Fatalf("could not move settings cursor to %s (cursor=%d)", key, h.app.settings.cursor)
	}
}

func TestSettingsFormValidationDiscardResetAndSave(t *testing.T) {
	h := newHarness(t, []sourceFile{{"nav.json", minimalSourceJSON("https://nav.test", "导航源")}}, nil)
	h.resize(80, 32)
	h.press("esc") // leave the find input so digits act as navigation
	h.press("4")
	if h.app.section != secSettings {
		t.Fatalf("section = %v, want settings", h.app.section)
	}
	plain := h.plainView()
	assertViewFits(t, h.view(), 80, 32)
	for _, want := range []string{"设置", "已保存", "输出目录", "默认格式 TXT", "默认格式 EPUB", "代理", "每源并发数", "HTTP 超时", "章节重试次数", "请求间隔", "最大退避", "轮换 User-Agent", "失败自动换源", "最多换源次数", "嵌入正文图片", "嵌入封面", "TXT 写入 BOM", "单图上限", "书源目录:", "配置文件:", "数据文件:", "缓存目录:", "s 保存", "? 帮助"} {
		assertContains(t, plain, want)
	}
	full, _ := h.app.settings.hints(h.app)
	for _, want := range []string{"↑↓ 选择字段", "Enter 编辑/切换", "←→ 调整数值", "s 保存", "R 恢复默认", "o 打开书源目录", "Esc 返回", "? 帮助"} {
		assertContains(t, full, want)
	}
	h.press("o")
	if len(h.opened) != 1 || h.opened[0] != h.sourceDir {
		t.Fatalf("opened = %v, want source dir %s", h.opened, h.sourceDir)
	}

	// Toggling the last default format off is rejected in place; saving a valid
	// draft persists config, manager settings and search defaults.
	settingsCursorTo(h, "defaultTXT")
	h.press("enter")
	if h.app.settings.draft.DefaultTXT || !h.app.settings.draft.DefaultEPUB || !h.app.settings.dirty {
		t.Fatalf("toggle defaultTXT: %+v dirty=%v", h.app.settings.draft, h.app.settings.dirty)
	}
	assertContains(t, h.plainView(), "有未保存修改")
	settingsCursorTo(h, "defaultEPUB")
	h.press("enter")
	if !h.app.settings.draft.DefaultEPUB || h.app.settings.errors["defaultEPUB"] == "" {
		t.Fatalf("last format should stay enabled with error: %+v errors=%v", h.app.settings.draft, h.app.settings.errors)
	}
	assertContains(t, h.plainView(), "至少保留一种默认格式")
	h.press("s")
	if h.app.settings.dirty || h.app.notice.kind != "ok" {
		t.Fatalf("save state: dirty=%v notice=%+v", h.app.settings.dirty, h.app.notice)
	}
	content := readConfigFile(t, h.paths.ConfigFile)
	assertContains(t, content, `"defaultTxt": false`)
	if h.manager.Settings().DefaultTXT || !h.manager.Settings().DefaultEPUB || h.app.savedSettings.DefaultTXT {
		t.Fatalf("saved defaults not applied: manager=%+v saved=%+v", h.manager.Settings(), h.app.savedSettings)
	}

	// Empty output directory fails validation next to the field and is not saved.
	settingsCursorTo(h, "outputDir")
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.id != "setting:outputDir" {
		t.Fatalf("outputDir input overlay missing: %+v", h.app.overlay)
	}
	h.press("ctrl+u")
	h.press("enter")
	if h.app.overlay != nil {
		t.Fatal("outputDir overlay should close after Enter")
	}
	if h.app.settings.draft.OutputDir != "" || !h.app.settings.dirty {
		t.Fatalf("empty outputDir draft = %q dirty=%v", h.app.settings.draft.OutputDir, h.app.settings.dirty)
	}
	h.press("s")
	if h.app.settings.errors["outputDir"] == "" || !strings.Contains(h.app.settings.formError, "输出目录不能为空") {
		t.Fatalf("empty outputDir errors: %v form=%q", h.app.settings.errors, h.app.settings.formError)
	}
	if h.app.settings.dirty == false || h.app.notice.kind != "err" {
		t.Fatalf("failed save state: dirty=%v notice=%+v", h.app.settings.dirty, h.app.notice)
	}
	assertContains(t, h.plainView(), "输出目录不能为空")
	if strings.Contains(readConfigFile(t, h.paths.ConfigFile), `"outputDir": ""`) {
		t.Fatal("invalid output directory was persisted")
	}

	// Valid directory edit + invalid proxy: proxy error is shown and blocks save.
	newDir := filepath.Join(t.TempDir(), "books")
	h.press("enter")
	h.typeText(newDir)
	h.press("enter")
	if h.app.settings.draft.OutputDir != newDir {
		t.Fatalf("outputDir draft = %q, want %q", h.app.settings.draft.OutputDir, newDir)
	}
	settingsCursorTo(h, "proxy")
	h.press("enter")
	h.typeText("ftp://127.0.0.1:21")
	h.press("enter")
	if h.app.settings.draft.Proxy != "ftp://127.0.0.1:21" {
		t.Fatalf("proxy draft = %q", h.app.settings.draft.Proxy)
	}
	h.press("s")
	if h.app.settings.errors["proxy"] == "" || !strings.Contains(h.app.settings.errors["proxy"], "代理只支持") {
		t.Fatalf("proxy errors: %v", h.app.settings.errors)
	}
	assertContains(t, h.plainView(), "代理只支持")
	if strings.Contains(readConfigFile(t, h.paths.ConfigFile), "ftp://") {
		t.Fatal("invalid proxy was persisted")
	}

	// Esc with dirty draft asks; discarding restores the saved draft and returns.
	h.press("esc")
	if h.app.overlay == nil || h.app.overlay.id != "settingsDirty" {
		t.Fatalf("Esc with dirty settings should ask: %+v", h.app.overlay)
	}
	plain = h.plainView()
	assertContains(t, plain, "设置页有尚未保存的修改")
	assertContains(t, plain, "当前草稿未通过校验")
	assertContains(t, plain, "保存并返回")
	assertContains(t, plain, "放弃修改并返回")
	assertContains(t, plain, "继续编辑")
	h.press("down")
	h.press("enter")
	if h.app.overlay != nil || h.app.settings.dirty || h.app.section != secFind {
		t.Fatalf("discard state: overlay=%v dirty=%v section=%v", h.app.overlay, h.app.settings.dirty, h.app.section)
	}
	if h.app.settings.draft.OutputDir != h.paths.DefaultOutputDir || h.app.settings.draft.Proxy != "" {
		t.Fatalf("discard did not restore saved draft: %+v", h.app.settings.draft)
	}
	if strings.Contains(readConfigFile(t, h.paths.ConfigFile), "ftp://") || strings.Contains(readConfigFile(t, h.paths.ConfigFile), newDir) {
		t.Fatal("discarded draft leaked into config file")
	}

	// Numeric fields clamp and reset-to-defaults only touches the draft until s.
	h.press("4")
	settingsCursorTo(h, "sourceConcurrency")
	start := h.app.settings.draft.SourceConcurrency
	h.press("right")
	if h.app.settings.draft.SourceConcurrency != start+1 {
		t.Fatalf("right did not increase concurrency: %d -> %d", start, h.app.settings.draft.SourceConcurrency)
	}
	for i := 0; i < 12; i++ {
		h.press("left")
	}
	if h.app.settings.draft.SourceConcurrency != 1 {
		t.Fatalf("concurrency should clamp to 1, got %d", h.app.settings.draft.SourceConcurrency)
	}
	settingsCursorTo(h, "httpTimeoutSec")
	timeout := h.app.settings.draft.HTTPTimeoutSec
	h.press("right")
	if h.app.settings.draft.HTTPTimeoutSec != timeout+5 {
		t.Fatalf("timeout step: %d -> %d", timeout, h.app.settings.draft.HTTPTimeoutSec)
	}
	settingsCursorTo(h, "imageMaxMiB")
	imageMax := h.app.settings.draft.ImageMaxMiB
	h.press("-")
	if h.app.settings.draft.ImageMaxMiB != imageMax-1 {
		t.Fatalf("imageMax decrement: %d -> %d", imageMax, h.app.settings.draft.ImageMaxMiB)
	}
	h.press("R")
	if h.app.overlay == nil || h.app.overlay.id != "resetSettings" {
		t.Fatalf("R did not open reset confirmation: %+v", h.app.overlay)
	}
	assertContains(t, h.plainView(), "恢复默认设置")
	h.press("tab")
	h.press("enter")
	if h.app.overlay != nil || !h.app.settings.dirty {
		t.Fatalf("reset state: overlay=%v dirty=%v", h.app.overlay, h.app.settings.dirty)
	}
	defaults := config.Defaults(h.paths)
	if h.app.settings.draft != defaults {
		t.Fatalf("reset draft = %+v, want defaults %+v", h.app.settings.draft, defaults)
	}
	if !strings.Contains(h.app.notice.text, "恢复为默认值") {
		t.Fatalf("reset notice = %+v", h.app.notice)
	}
	h.press("s")
	if h.app.settings.dirty {
		t.Fatal("save after reset failed")
	}
	if content := readConfigFile(t, h.paths.ConfigFile); !strings.Contains(content, `"defaultTxt": true`) || !strings.Contains(content, `"sourceConcurrency": 2`) {
		t.Fatalf("config after reset = %s", content)
	}

	// Esc with dirty settings -> 保存并返回 saves and returns.
	settingsCursorTo(h, "embedImages")
	before := h.app.settings.draft.EmbedImages
	h.press("enter")
	if h.app.settings.draft.EmbedImages == before {
		t.Fatal("embedImages toggle did nothing")
	}
	h.press("esc")
	h.press("enter") // 保存并返回
	if h.app.overlay != nil || h.app.settings.dirty || h.app.section != secFind {
		t.Fatalf("save-and-return state: overlay=%v dirty=%v section=%v", h.app.overlay, h.app.settings.dirty, h.app.section)
	}
	if h.manager.Settings().EmbedImages == before || h.app.savedSettings.EmbedImages == before {
		t.Fatal("save-and-return did not apply settings")
	}

	// A failed save from the dirty overlay keeps the draft and stays in settings.
	h.press("4")
	settingsCursorTo(h, "proxy")
	h.press("enter")
	h.typeText("not a proxy")
	h.press("enter")
	h.press("esc")
	h.press("enter") // 保存并返回 -> validation fails
	if h.app.overlay != nil || h.app.section != secSettings || !h.app.settings.dirty || h.app.settings.errors["proxy"] == "" {
		t.Fatalf("failed save-and-return state: overlay=%v section=%v dirty=%v errors=%v", h.app.overlay, h.app.section, h.app.settings.dirty, h.app.settings.errors)
	}
	if h.app.notice.kind != "err" || !strings.Contains(h.app.notice.text, "设置校验失败") {
		t.Fatalf("failed save notice = %+v", h.app.notice)
	}
	h.press("esc")
	h.press("down")
	h.press("enter") // discard and return
	if h.app.settings.dirty || h.app.section != secFind {
		t.Fatalf("discard after failed save: dirty=%v section=%v", h.app.settings.dirty, h.app.section)
	}
	if h.app.settings.draft.Proxy != "" {
		t.Fatalf("discard kept invalid proxy: %q", h.app.settings.draft.Proxy)
	}
}

func TestSettingsQuitFlowsWithDirtyDraftAndActiveTasks(t *testing.T) {
	h := newHarness(t, nil, nil)
	h.resize(80, 24)
	insertTestTask(t, h, "排队书", "queued", nil)
	h.press("4")
	settingsCursorTo(h, "defaultTXT")
	h.press("enter")
	if !h.app.settings.dirty {
		t.Fatal("toggle did not dirty settings")
	}
	// q -> save-and-quit -> because a task is active, a second quit confirmation
	// explains that the task will be paused.
	h.press("q")
	if h.app.overlay == nil || h.app.overlay.id != "settingsDirty" {
		t.Fatalf("q should prompt about dirty settings: %+v", h.app.overlay)
	}
	h.press("enter") // 保存修改并退出
	if h.app.overlay == nil || h.app.overlay.id != "quit" {
		t.Fatalf("active tasks should trigger quit confirmation after save: %+v", h.app.overlay)
	}
	assertContains(t, h.plainView(), "退出会暂停当前任务")
	h.press("enter")
	if _, err := os.Stat(h.paths.ConfigFile); err != nil {
		t.Fatalf("save-and-quit did not write config: %v", err)
	}
	if h.app.settings.dirty {
		t.Fatal("save-and-quit left settings dirty")
	}

	// Fresh harness: discard-and-quit quits immediately without saving.
	h2 := newHarness(t, nil, nil)
	h2.resize(80, 24)
	h2.press("4")
	settingsCursorTo(h2, "defaultTXT")
	h2.press("enter")
	h2.press("q")
	h2.press("down")
	cmd := h2.press("enter") // 放弃修改并退出
	quitMsgFrom(t, cmd)
	if h2.app.settings.dirty {
		t.Fatal("discard-and-quit left settings dirty")
	}
	if h2.app.settings.draft != h2.app.settings.saved {
		t.Fatalf("discard-and-quit draft=%+v saved=%+v", h2.app.settings.draft, h2.app.settings.draft)
	}
	if _, err := os.Stat(h2.paths.ConfigFile); err == nil {
		t.Fatal("discard-and-quit should not write config")
	}
}
