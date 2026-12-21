package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"legado-tui/internal/config"
	"legado-tui/internal/store"
)

func waitForTaskStatus(t *testing.T, h *harness, id int64, timeout time.Duration) *store.Task {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		task, err := h.st.GetTask(id)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status == store.TaskDone {
			return task
		}
		if task.Status == store.TaskFailed {
			t.Fatalf("task failed: %s\nchapters: %+v", task.Error, task.Chapters)
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %d did not finish in %s (status=%s done=%d/%d)", id, timeout, task.Status, task.DoneCount, task.ChapterCount)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEndToEndScopedSearchDownloadFrozenOptionsAndOpenFolder(t *testing.T) {
	site := newFakeBookSite(t, false)
	outA := filepath.Join(t.TempDir(), "books-a")
	outB := filepath.Join(t.TempDir(), "books-b")
	h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, func(settings *config.Settings) {
		settings.OutputDir = outA
		settings.EmbedImages = true
		settings.EmbedCover = true
		settings.DefaultTXT = true
		settings.DefaultEPUB = true
	})
	h.resize(100, 30)

	// Source page Enter scopes find to the selected source and focuses input.
	h.press("esc") // leave the find input before using navigation keys
	h.press("3")
	h.press("enter")
	if h.app.section != secFind || h.app.find.scope.All || h.app.find.scope.SourceName != "测试源" {
		t.Fatalf("source Enter scoped search state: section=%v scope=%+v", h.app.section, h.app.find.scope)
	}
	if h.app.find.focus != findFocusInput || !h.app.find.input.Focused() {
		t.Fatalf("scope search input not focused: %v", h.app.find.focus)
	}

	// Search -> open book -> range select -> download sheet -> confirm.
	h.typeText("测试书")
	h.drainSearch(h.press("enter"))
	h.runTOC(h.press("enter"))
	draft := h.app.currentDraft()
	if draft == nil || !draft.Loaded || selectedCount(draft) != 5 {
		t.Fatalf("draft after TOC = %+v", draft)
	}
	h.press("r")
	h.typeText("2-3") // 第一章 + 第二章
	h.press("enter")
	if selectedCount(draft) != 2 {
		t.Fatalf("selected after range = %d", selectedCount(draft))
	}
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.kind != overlayDownload {
		t.Fatalf("download sheet not open: %+v", h.app.overlay)
	}
	h.press("enter") // confirm with defaults
	if h.app.section != secDownloads || len(h.app.tasks) != 1 {
		t.Fatalf("after confirm: section=%v tasks=%d", h.app.section, len(h.app.tasks))
	}
	created := h.app.tasks[0]
	if created.Status != store.TaskQueued || h.app.downloads.selectedID != created.ID {
		t.Fatalf("created task state: %+v selected=%d", created, h.app.downloads.selectedID)
	}
	if created.ExportOptions == nil || created.ExportOptions.OutputDir != outA || !created.ExportOptions.EmbedImages || !created.ExportOptions.EmbedCover {
		t.Fatalf("frozen options = %+v", created.ExportOptions)
	}
	if !created.Formats.TXT || !created.Formats.EPUB || len(created.Chapters) != 2 {
		t.Fatalf("created formats/chapters: %+v chapters=%d", created.Formats, len(created.Chapters))
	}

	// Change settings via the real settings page while the task is queued.
	h.press("4")
	settingsCursorTo(h, "outputDir")
	h.press("enter")
	h.press("ctrl+u")
	h.typeText(outB)
	h.press("enter")
	settingsCursorTo(h, "embedImages")
	h.press("enter") // turn images off
	h.press("s")
	if h.app.settings.dirty || h.manager.Settings().OutputDir != outB || h.manager.Settings().EmbedImages {
		t.Fatalf("settings update failed: dirty=%v manager=%+v", h.app.settings.dirty, h.manager.Settings())
	}
	if loaded, err := config.Load(h.paths); err != nil || loaded.OutputDir != outB || loaded.EmbedImages {
		t.Fatalf("config not persisted with new values: loaded=%+v err=%v", loaded, err)
	}
	// The queued task keeps its frozen parameters.
	stored, err := h.st.GetTask(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ExportOptions == nil || stored.ExportOptions.OutputDir != outA || !stored.ExportOptions.EmbedImages {
		t.Fatalf("queued task options changed with settings: %+v", stored.ExportOptions)
	}

	// Start the worker now: it must export with the frozen options into outA.
	h.manager.Start()
	finished := waitForTaskStatus(t, h, created.ID, 8*time.Second)
	if finished.OutputTXT == "" || finished.OutputEPUB == "" {
		t.Fatalf("finished task outputs missing: %+v", finished)
	}
	if filepath.Dir(finished.OutputTXT) != outA || filepath.Dir(finished.OutputEPUB) != outA {
		t.Fatalf("outputs did not use frozen dir %s: txt=%s epub=%s", outA, finished.OutputTXT, finished.OutputEPUB)
	}
	txtData, err := os.ReadFile(finished.OutputTXT)
	if err != nil {
		t.Fatalf("read txt export: %v", err)
	}
	if !strings.Contains(string(txtData), "正文内容") {
		t.Fatalf("txt export missing chapter text: %q", string(txtData))
	}
	if info, err := os.Stat(finished.OutputEPUB); err != nil || info.Size() == 0 {
		t.Fatalf("epub export missing or empty: info=%v err=%v", info, err)
	}
	if entries, err := os.ReadDir(outB); err == nil && len(entries) > 0 {
		t.Fatalf("new output dir was used by the queued task: %v", entries)
	}

	// UI refreshes to show completion; open folder points at the frozen output.
	h.send(tickMsg(time.Now()))
	h.press("2")
	h.selectTaskByID(created.ID)
	plain := h.plainView()
	assertViewFits(t, h.view(), 100, 30)
	assertContains(t, plain, "已完成（1）")
	assertContains(t, plain, "✓ 完成")
	assertContains(t, plain, "测试书")
	assertContains(t, plain, "EPUB")
	h.press("o")
	if len(h.opened) != 1 || h.opened[0] != outA {
		t.Fatalf("opened = %v, want frozen output dir %s", h.opened, outA)
	}
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "输出文件夹") {
		t.Fatalf("open output notice = %+v", h.app.notice)
	}

	// Removing the record through the UI keeps the exported files.
	h.press("d")
	if h.app.overlay == nil || h.app.overlay.id != "deleteTask" {
		t.Fatalf("delete confirmation missing: %+v", h.app.overlay)
	}
	h.press("tab")
	h.press("enter")
	if _, err := h.st.GetTask(created.ID); err == nil {
		t.Fatal("task record still exists after UI delete")
	}
	for _, path := range []string{finished.OutputTXT, finished.OutputEPUB} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("exported file %s disappeared after record deletion: %v", path, err)
		}
	}
	if len(h.app.tasks) != 0 {
		t.Fatalf("app tasks not refreshed after delete: %+v", h.app.tasks)
	}
}
