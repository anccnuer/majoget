package tui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"legado-tui/internal/store"
)

var layoutSizes = [][2]int{{60, 18}, {80, 24}, {120, 36}}

func checkLayoutSizes(t *testing.T, h *harness, mustContain ...string) {
	t.Helper()
	for _, size := range layoutSizes {
		h.resize(size[0], size[1])
		raw := h.view()
		assertViewFits(t, raw, size[0], size[1])
		plain := ansi.Strip(raw)
		for _, want := range mustContain {
			if !strings.Contains(plain, want) {
				t.Fatalf("%dx%d: missing %q in:\n%s", size[0], size[1], want, plain)
			}
		}
	}
}

func TestLayoutOnboardingFindResultsAndBook(t *testing.T) {
	t.Run("empty states", func(t *testing.T) {
		h := newHarness(t, nil, nil)
		checkLayoutSizes(t, h, "还没有可搜索的书源", "? 帮助")
		h.press("3")
		checkLayoutSizes(t, h, "source 目录里还没有可用的书源文件", "? 帮助")
	})

	t.Run("search results and preview breakpoints", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<div class="result"><ul>
				<li><a href="/s/book/1">一本名字非常非常非常长的中文书名用于检查截断不会破坏布局</a><span class="author">作者甲甲甲</span></li>
				<li><a href="/s/book/2">第二本书</a><span class="author">作者乙</span></li>
				<li><a href="/s/book/3">第三本书</a><span class="author">作者丙</span></li>
			</ul></div>`))
		}))
		defer server.Close()
		h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "排版源")}}, nil)
		h.resize(120, 36)
		h.typeText("书")
		h.drainSearch(h.press("enter"))
		if h.app.find.focus != findFocusInput {
			t.Fatalf("focus = %v, want input", h.app.find.focus)
		}
		checkLayoutSizes(t, h, "第二本书", "第三本书", "? 帮助")
		// Wide layout shows list and preview side by side; narrower layouts move
		// the preview below (medium) or collapse it (compact).
		h.resize(120, 36)
		wide := h.plainView()
		assertContains(t, wide, " │ ")
		assertContains(t, wide, "作者: 作者甲甲甲")
		h.resize(80, 24)
		medium := h.plainView()
		assertNotContains(t, medium, " │ ")
		assertContains(t, medium, "作者: 作者甲甲甲")
		h.resize(60, 18)
		compact := h.plainView()
		assertNotContains(t, compact, " │ ")
		assertNotContains(t, compact, "作者: 作者甲甲甲")
		assertContains(t, compact, "第二本书")
		assertContains(t, compact, "第三本书")
	})

	t.Run("book page and download sheet", func(t *testing.T) {
		site := newFakeBookSite(t, false)
		h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, nil)
		h.resize(120, 36)
		searchAndOpenBook(t, h, "测试书")
		checkLayoutSizes(t, h, "找书 › 《测试书》", "已选 5 / 可下载 5 章", "? 帮助")
		h.resize(120, 36)
		h.press("enter")
		if h.app.overlay == nil {
			t.Fatal("download sheet not open")
		}
		checkLayoutSizes(t, h, "下载《测试书》", "Enter 开始下载", "Esc 返回")
		h.press("esc")
	})

	t.Run("loading state fits compact terminal", func(t *testing.T) {
		site := newFakeBookSite(t, true)
		h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, nil)
		h.resize(80, 24)
		h.typeText("测试书")
		h.drainSearch(h.press("enter"))
		_ = h.press("enter") // start loading; do not execute the command yet
		h.resize(60, 18)
		assertViewFits(t, h.view(), 60, 18)
		plain := h.plainView()
		assertContains(t, plain, "正在加载目录")
		assertContains(t, plain, "Esc 取消")
		h.press("esc")
		site.releaseTOC()
	})
}

func TestLayoutDownloadsSourcesSettingsAndOverlays(t *testing.T) {
	outDir := t.TempDir()
	txtPath := filepath.Join(outDir, "x.txt")
	if err := os.WriteFile(txtPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	longError := "失败原因: " + strings.Repeat("很长的错误文本", 15)
	longWarning := "警告: " + strings.Repeat("很长的警告文本", 12)

	h := newHarness(t, []sourceFile{
		{"a.json", minimalSourceJSON("https://a.test", "源一")},
		{"bad.json", `{oops`},
		{"x1.json", `{"bookSourceUrl":"https://c.test","bookSourceName":"冲突一"}`},
		{"x2.json", `{"bookSourceUrl":"https://c.test","bookSourceName":"冲突二"}`},
	}, nil)
	h.resize(120, 36)
	h.press("esc")
	insertTestTask(t, h, "运行书", store.TaskRunning, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterRunning
	})
	failed := insertTestTask(t, h, "失败书", store.TaskFailed, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterFailed
		task.Chapters[1].Error = longError
		task.Error = longError
		task.Warnings = []string{longWarning}
	})
	insertTestTask(t, h, "完成书", store.TaskDone, func(task *store.Task) {
		task.Chapters[0].Status = store.ChapterDone
		task.Chapters[1].Status = store.ChapterDone
		task.OutputTXT = txtPath
	})

	h.press("2")
	checkLayoutSizes(t, h, "进行中 / 排队", "需要处理", "已完成", "? 帮助")

	// Failed task detail scrolls at every supported size.
	h.resize(120, 36)
	h.selectTaskByID(failed.ID)
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.id != "taskDetail" {
		t.Fatalf("detail overlay missing: %+v", h.app.overlay)
	}
	checkLayoutSizes(t, h, "失败书", "Esc 关闭")
	h.press("end")
	checkLayoutSizes(t, h, "Esc 关闭")
	h.press("esc")

	// Quit confirmation and help overlays stay within the frame.
	h.resize(120, 36)
	h.press("q")
	if h.app.overlay == nil || h.app.overlay.id != "quit" {
		t.Fatalf("quit overlay missing: %+v", h.app.overlay)
	}
	checkLayoutSizes(t, h, "确认退出", "Enter 确认", "Esc 取消")
	h.press("esc")
	h.resize(120, 36)
	h.press("?")
	if h.app.overlay == nil || h.app.overlay.id != "help" {
		t.Fatalf("help overlay missing: %+v", h.app.overlay)
	}
	checkLayoutSizes(t, h, "按键帮助", "Esc 关闭")
	h.press("esc")

	// Source page with issues and the issues overlay.
	h.press("3")
	checkLayoutSizes(t, h, "个书源问题", "源一", "? 帮助")
	assertContains(t, h.plainView(), " │ ")
	h.resize(120, 36)
	h.press("v")
	if h.app.overlay == nil || h.app.overlay.id != "sourceIssues" {
		t.Fatalf("source issues overlay missing: %+v", h.app.overlay)
	}
	checkLayoutSizes(t, h, "书源问题", "Esc 关闭")
	h.press("esc")

	// Settings form and its footer paths.
	h.press("4")
	checkLayoutSizes(t, h, "设置", "输出目录", "书源目录:", "? 帮助")
	h.resize(120, 36)
	settingsCursorTo(h, "imageMaxMiB")
	checkLayoutSizes(t, h, "单图上限（MiB）", "? 帮助")
	// Dirty settings title and reset confirmation still fit.
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.id != "setting:number:imageMaxMiB" {
		t.Fatalf("number editor missing: %+v", h.app.overlay)
	}
	h.press("esc")
	h.resize(120, 36)
	h.press("R")
	if h.app.overlay == nil || h.app.overlay.id != "resetSettings" {
		t.Fatalf("reset settings overlay missing: %+v", h.app.overlay)
	}
	checkLayoutSizes(t, h, "恢复默认设置", "Enter 确认", "Esc 取消")
	h.press("esc")
}
