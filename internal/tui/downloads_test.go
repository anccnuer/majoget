package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"legado-tui/internal/engine"
	"legado-tui/internal/store"
)

func TestDownloadsGroupingSelectionActionsDetailAndDelete(t *testing.T) {
	h := newHarness(t, nil, nil)
	outDir := t.TempDir()
	txtPath := filepath.Join(outDir, "完成书.txt")
	epubPath := filepath.Join(outDir, "完成书.epub")
	if err := os.WriteFile(txtPath, []byte("txt content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(epubPath, []byte("epub content"), 0o644); err != nil {
		t.Fatal(err)
	}
	longChapterError := "章节抓取失败: " + strings.Repeat("远端返回了很长的错误说明", 6)
	warningTail := "警告乙-尾部标记"
	longWarnings := []string{"警告甲-" + strings.Repeat("很长的警告内容", 12), warningTail}

	running := insertTestTask(t, h, "运行书", store.TaskRunning, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterRunning
	})
	queued := insertTestTask(t, h, "排队书", store.TaskQueued, nil)
	paused := insertTestTask(t, h, "暂停书", store.TaskPaused, nil)
	failed := insertTestTask(t, h, "失败书", store.TaskFailed, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterFailed
		task.Chapters[1].Error = longChapterError
		task.Error = "有 1 个章节下载失败"
		task.Warnings = longWarnings
	})
	exportFailed := insertTestTask(t, h, "导出失败书", store.TaskFailed, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterDone
		task.Error = "导出 TXT 失败: 磁盘已满"
	})
	done := insertTestTask(t, h, "完成书", store.TaskDone, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterDone
		task.OutputTXT = txtPath
		task.OutputEPUB = epubPath
		task.Warnings = longWarnings
	})
	canceled := insertTestTask(t, h, "取消书", store.TaskCanceled, nil)

	h.resize(120, 36)
	h.press("2")
	if h.app.section != secDownloads {
		t.Fatalf("section = %v, want downloads", h.app.section)
	}
	plain := h.plainView()
	assertViewFits(t, h.view(), 120, 36)
	for _, want := range []string{"进行中 / 排队（2）", "需要处理（4）", "已完成（1）", "运行书", "排队书", "暂停书", "失败书", "导出失败书", "完成书", "取消书", "1-4 切换"} {
		assertContains(t, plain, want)
	}

	// Selection moves between task rows, skipping section headers.
	if h.app.downloads.selectedID != running.ID {
		t.Fatalf("initial selected task = %d, want running %d", h.app.downloads.selectedID, running.ID)
	}
	h.press("down")
	if h.app.downloads.selectedID != canceled.ID {
		t.Fatalf("down from %d selected %d, want first task of next section %d", running.ID, h.app.downloads.selectedID, canceled.ID)
	}
	h.press("home")
	if h.app.downloads.selectedID != queued.ID {
		t.Fatalf("home selected %d, want first row task %d", h.app.downloads.selectedID, queued.ID)
	}
	h.press("down")
	if h.app.downloads.selectedID != running.ID {
		t.Fatalf("down selected %d, want %d", h.app.downloads.selectedID, running.ID)
	}

	fullHints := func() string {
		full, _ := h.app.downloads.hints(h.app)
		return full
	}

	// Running: only pause/cancel/detail actions; delete and open are absent.
	hints := fullHints()
	assertContains(t, hints, "p 暂停")
	assertContains(t, hints, "x 取消")
	assertContains(t, hints, "Enter 详情")
	assertNotContains(t, hints, "移除记录")
	assertNotContains(t, hints, "打开文件夹")
	h.press("d")
	if h.app.overlay != nil {
		t.Fatalf("d on running task must not offer deletion: %+v", h.app.overlay)
	}
	h.press("o")
	if h.app.notice.kind != "warn" || !strings.Contains(h.app.notice.text, "还没有导出的文件") {
		t.Fatalf("o on task without outputs notice = %+v", h.app.notice)
	}
	if len(h.opened) != 0 {
		t.Fatalf("opener was called without outputs: %v", h.opened)
	}

	// Pausing a queued task moves it to 需要处理 without moving the cursor.
	h.selectTaskByID(queued.ID)
	hints = fullHints()
	assertContains(t, hints, "p 暂停")
	assertContains(t, hints, "x 取消")
	h.press("p")
	if h.app.downloads.selectedID != queued.ID {
		t.Fatalf("selection jumped after pause: %d -> %d", queued.ID, h.app.downloads.selectedID)
	}
	stored, err := h.st.GetTask(queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != store.TaskPaused {
		t.Fatalf("queued task status after p = %s, want paused", stored.Status)
	}
	if !strings.Contains(h.app.notice.text, "可继续") {
		t.Fatalf("pause notice should say the task can be resumed: %+v", h.app.notice)
	}
	plain = h.plainView()
	assertContains(t, plain, "需要处理（5）")
	assertContains(t, plain, "‖ 暂停")
	hints = fullHints()
	assertContains(t, hints, "r 继续")
	assertNotContains(t, hints, "p 暂停")

	// Resume and cancel keep selection on the same task ID as it changes section.
	h.press("r")
	if h.app.downloads.selectedID != queued.ID {
		t.Fatalf("selection jumped after resume: %d -> %d", queued.ID, h.app.downloads.selectedID)
	}
	stored, _ = h.st.GetTask(queued.ID)
	if stored.Status != store.TaskQueued {
		t.Fatalf("status after resume = %s, want queued", stored.Status)
	}
	h.press("x")
	if h.app.downloads.selectedID != queued.ID {
		t.Fatalf("selection jumped after cancel: %d -> %d", queued.ID, h.app.downloads.selectedID)
	}
	stored, _ = h.st.GetTask(queued.ID)
	if stored.Status != store.TaskCanceled {
		t.Fatalf("status after cancel = %s, want canceled", stored.Status)
	}
	if !strings.Contains(fullHints(), "r 继续") {
		t.Fatalf("canceled task hints = %q", fullHints())
	}
	h.press("r")
	stored, _ = h.st.GetTask(queued.ID)
	if stored.Status != store.TaskQueued {
		t.Fatalf("status after second resume = %s, want queued", stored.Status)
	}

	// Retry labels follow the failure kind.
	h.selectTaskByID(failed.ID)
	hints = fullHints()
	assertContains(t, hints, "r 重试失败章节")
	assertContains(t, hints, "d 移除记录")
	assertNotContains(t, hints, "p 暂停")
	h.selectTaskByID(exportFailed.ID)
	assertContains(t, fullHints(), "r 重新导出")
	h.selectTaskByID(paused.ID)
	assertContains(t, fullHints(), "r 继续")
	h.selectTaskByID(canceled.ID)
	assertContains(t, fullHints(), "r 继续")
	assertContains(t, fullHints(), "d 移除记录")

	// Failed task detail shows complete errors, failed chapters and warnings in
	// a scrollable overlay; End reaches the tail even at 60 columns.
	h.resize(60, 18)
	h.selectTaskByID(failed.ID)
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.id != "taskDetail" {
		t.Fatalf("Enter did not open task detail: %+v", h.app.overlay)
	}
	assertViewFits(t, h.view(), 60, 18)
	assertContains(t, h.plainView(), "书名: 失败书")
	assertContains(t, h.plainView(), "任务 #")
	// Raw detail data keeps the full message, not a truncated row value.
	joined := strings.Join(h.app.overlay.lines, "\n")
	assertContains(t, joined, longChapterError)
	assertContains(t, joined, warningTail)
	h.press("end")
	assertViewFits(t, h.view(), 60, 18)
	tail := h.plainView()
	assertContains(t, tail, warningTail)
	assertNotContains(t, tail, "书名: 失败书")
	h.press("home")
	assertViewFits(t, h.view(), 60, 18)
	assertContains(t, h.plainView(), "书名: 失败书")
	h.press("pgdown")
	assertViewFits(t, h.view(), 60, 18)
	if h.app.overlay.scroll <= 0 {
		t.Fatalf("PgDn did not scroll detail: %d", h.app.overlay.scroll)
	}
	h.press("esc")
	if h.app.overlay != nil {
		t.Fatal("Esc did not close task detail")
	}
	h.resize(120, 36)

	// Open output folder uses the existing exported file's directory.
	h.selectTaskByID(done.ID)
	hints = fullHints()
	assertContains(t, hints, "o 打开文件夹")
	assertContains(t, hints, "d 移除记录")
	assertNotContains(t, hints, "r 继续")
	assertNotContains(t, hints, "r 重试")
	h.press("o")
	if len(h.opened) != 1 || h.opened[0] != outDir {
		t.Fatalf("opened = %v, want %s", h.opened, outDir)
	}
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "输出文件夹") {
		t.Fatalf("open folder notice = %+v", h.app.notice)
	}
	h.openErr = errors.New("没有图形环境")
	h.press("o")
	if h.app.notice.kind != "err" || !strings.Contains(h.app.notice.text, "无法打开输出文件夹") || !strings.Contains(h.app.notice.text, outDir) {
		t.Fatalf("open failure notice = %+v", h.app.notice)
	}
	h.openErr = nil

	// Removing a finished record needs confirmation and never deletes outputs.
	cacheDir := filepath.Join(h.paths.CacheDir, "tasks", strconv.FormatInt(done.ID, 10))
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "chapter.txt"), []byte("cache"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.press("d")
	if h.app.overlay == nil || h.app.overlay.id != "deleteTask" {
		t.Fatalf("d did not open delete confirmation: %+v", h.app.overlay)
	}
	confirmText := h.plainView()
	assertContains(t, confirmText, "移除任务记录")
	assertContains(t, confirmText, "不会删除")
	assertContains(t, confirmText, "已导出的文件会原样保留")
	h.press("esc")
	if h.app.overlay != nil {
		t.Fatal("Esc did not cancel deletion")
	}
	if _, err := h.st.GetTask(done.ID); err != nil {
		t.Fatalf("canceling confirmation still deleted task: %v", err)
	}
	h.press("d")
	// Destructive dialogs start on Cancel; Tab moves to Confirm.
	h.press("tab")
	h.press("enter")
	if h.app.overlay != nil {
		t.Fatal("overlay should close after confirming deletion")
	}
	if _, err := h.st.GetTask(done.ID); err == nil {
		t.Fatal("task record was not deleted")
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("task cache was not removed: %v", err)
	}
	for _, path := range []string{txtPath, epubPath} {
		if data, err := os.ReadFile(path); err != nil {
			t.Fatalf("exported file %s was deleted or unreadable: %v", path, err)
		} else if len(data) == 0 {
			t.Fatalf("exported file %s became empty", path)
		}
	}
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "已导出的文件没有被删除") {
		t.Fatalf("delete notice = %+v", h.app.notice)
	}
	for _, task := range h.app.tasks {
		if task.ID == done.ID {
			t.Fatalf("deleted task still shown in app.tasks: %+v", h.app.tasks)
		}
	}

	// Active tasks cannot be deleted through the manager either.
	if err := h.manager.DeleteTask(running.ID); err == nil {
		t.Fatal("manager.DeleteTask must refuse an active task")
	}
	if _, err := h.st.GetTask(running.ID); err != nil {
		t.Fatalf("running task disappeared after refused delete: %v", err)
	}
}

func TestDownloadsEmptyStateAndShortcutsDoNothing(t *testing.T) {
	h := newHarness(t, nil, nil)
	h.resize(60, 18)
	h.press("2")
	plain := h.plainView()
	assertViewFits(t, h.view(), 60, 18)
	assertContains(t, plain, "还没有下载任务")
	assertContains(t, plain, "? 帮助")
	for _, key := range []string{"p", "x", "r", "d", "o", "enter"} {
		h.press(key)
		if h.app.overlay != nil {
			t.Fatalf("%s on empty downloads opened overlay: %+v", key, h.app.overlay)
		}
	}
	if h.app.notice.text != "" {
		t.Fatalf("empty downloads shortcuts set notice: %+v", h.app.notice)
	}
	if len(h.opened) != 0 {
		t.Fatalf("opener called on empty downloads: %v", h.opened)
	}
}

func TestTaskDetailShowsRetryInfoAndWarningLabel(t *testing.T) {
	task := store.Task{
		Book: engine.Book{Name: "重试书", Author: "作者", SourceName: "源A"},
		Chapters: []store.TaskChapter{
			{Index: 0, Title: "第一章", Status: store.ChapterDone},
			{Index: 1, Title: "第二章", Status: store.ChapterFailed, Error: "服务端错误", Attempts: 3, ErrorKind: "server"},
			{Index: 2, Title: "第三章", Status: store.ChapterRunning, Error: "第 1/2 次重试等待中（超时）: request timeout"},
		},
		Warnings: []string{"已自动切换到书源《源B》继续下载"},
	}
	lines := strings.Join(taskDetailLines(task), "\n")
	assertContains(t, lines, "重试状态: 第 1/2 次重试等待中")
	assertContains(t, lines, "尝试 3 次")
	assertContains(t, lines, "类型：服务端错误")
	assertContains(t, lines, "提示与警告（1）")
	assertContains(t, lines, "已自动切换到书源《源B》")
}

func TestTaskProgressAndActivityDisplayStayInSync(t *testing.T) {
	base := store.Task{
		Status: store.TaskRunning,
		Book:   engine.Book{Name: "混合书", Author: "作者", SourceName: "任务源"},
		Chapters: []store.TaskChapter{
			{Index: 0, Title: "第一章", Status: store.ChapterDone},
			{Index: 1, Title: "第二章", Status: store.ChapterFailed, Error: "服务端错误", Attempts: 3, ErrorKind: "server"},
			{Index: 2, Title: "第三章", Status: store.ChapterRunning},
		},
		Activity: store.TaskActivity{Kind: store.ActivityDownloading, ChapterIndex: 2, ChapterTitle: "第三章", Text: "正在下载《第三章》"},
	}
	lines := strings.Join(taskDetailLines(base), "\n")
	assertContains(t, lines, "已处理 2/3 章（完成 1 · 失败 1 · 未完成 1）")
	assertContains(t, lines, "当前章节: 《第三章》")

	// Explicit activity wins over stale chapter statuses.
	overridden := base
	overridden.Activity = store.TaskActivity{Kind: store.ActivityDownloading, ChapterIndex: 0, ChapterTitle: "第一章", Text: "正在下载《第一章》"}
	if got := taskCurrentChapter(overridden); got != "第一章" {
		t.Fatalf("activity chapter override = %q, want 第一章", got)
	}

	retrying := base
	retrying.Chapters = []store.TaskChapter{
		{Index: 0, Title: "第一章", Status: store.ChapterDone},
		{Index: 1, Title: "第二章", Status: store.ChapterRunning, Error: "legacy error"},
		{Index: 2, Title: "第三章", Status: store.ChapterPending},
	}
	retrying.Activity = store.TaskActivity{
		Kind: store.ActivityRetrying, ChapterIndex: 1, ChapterTitle: "第二章",
		Text: "第 1/2 次重试等待中（超时）: request timeout",
	}
	retryLines := strings.Join(taskDetailLines(retrying), "\n")
	assertContains(t, retryLines, "已处理 1/3 章（完成 1 · 失败 0 · 未完成 2）")
	assertContains(t, retryLines, "当前章节: 《第二章》")
	assertContains(t, retryLines, "重试状态: 第 1/2 次重试等待中（超时）")
	assertNotContains(t, retryLines, "第三章")

	fallback := base
	fallback.Chapters = []store.TaskChapter{
		{Index: 0, Title: "第一章", Status: store.ChapterDone},
		{Index: 1, Title: "第二章", Status: store.ChapterFailed, Error: "blocked"},
		{Index: 2, Title: "第三章", Status: store.ChapterPending},
	}
	fallback.Activity = store.TaskActivity{Kind: store.ActivityFallback, Text: "正在尝试替代书源《源B》…"}
	if got := taskCurrentChapter(fallback); got != "" {
		t.Fatalf("fallback should not show a stale current chapter: %q", got)
	}
	fallbackLines := strings.Join(taskDetailLines(fallback), "\n")
	assertContains(t, fallbackLines, "已处理 2/3 章（完成 1 · 失败 1 · 未完成 1）")
	assertContains(t, fallbackLines, "当前状态: 正在尝试替代书源《源B》…")
	assertNotContains(t, fallbackLines, "当前章节:")

	// The downloads page uses the same processed progress and activity text.
	h := newHarness(t, nil, nil)
	h.resize(120, 36)
	task := insertTestTask(t, h, "混合书", store.TaskRunning, func(task *store.Task) {
		task.Chapters = []store.TaskChapter{
			{Index: 0, Title: "第一章", Status: store.ChapterDone},
			{Index: 1, Title: "第二章", Status: store.ChapterFailed, Error: "失败"},
			{Index: 2, Title: "第三章", Status: store.ChapterRunning},
		}
		task.Activity = store.TaskActivity{Kind: store.ActivityDownloading, ChapterIndex: 2, ChapterTitle: "第三章", Text: "正在下载《第三章》"}
	})
	h.press("2")
	h.selectTaskByID(task.ID)
	plain := h.plainView()
	assertContains(t, plain, "2/3")
	assertContains(t, plain, "完成 1 · 失败 1")
	assertContains(t, plain, "已处理 2/3 章（完成 1 · 失败 1 · 未完成 1）")
	assertContains(t, plain, "当前《第三章》")
}

func TestRetryLabelAndExistingOutputPath(t *testing.T) {
	if got := retryLabel(store.Task{Status: store.TaskFailed, Chapters: []store.TaskChapter{{Status: store.ChapterFailed}}}); got != "重试失败章节" {
		t.Fatalf("failed chapters retry label = %q", got)
	}
	if got := retryLabel(store.Task{Status: store.TaskFailed, Chapters: []store.TaskChapter{{Status: store.ChapterDone}}}); got != "重新导出" {
		t.Fatalf("failed export retry label = %q", got)
	}
	if got := retryLabel(store.Task{Status: store.TaskPaused}); got != "继续" {
		t.Fatalf("paused retry label = %q", got)
	}
	task := store.Task{OutputTXT: filepath.Join(t.TempDir(), "missing.txt"), OutputEPUB: filepath.Join(t.TempDir(), "missing.epub")}
	if _, err := existingOutputPath(task); err == nil || !strings.Contains(err.Error(), "已不存在") {
		t.Fatalf("missing output error = %v", err)
	}
	if _, err := existingOutputPath(store.Task{}); err == nil {
		t.Fatal("expected error for task without outputs")
	}
}
