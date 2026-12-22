package jobs

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"legado-tui/internal/config"
	"legado-tui/internal/store"
)

func writeCandidateSource(t *testing.T, dir, filename, sourceURL, sourceName string, chapters [][2]string) {
	t.Helper()
	var list strings.Builder
	for _, chapter := range chapters {
		list.WriteString(fmt.Sprintf(`<li><a href="%s">%s</a></li>`, chapter[1], chapter[0]))
	}
	_ = list
	raw := fmt.Sprintf(`{
  "bookSourceUrl": %q,
  "bookSourceName": %q,
  "searchUrl": "/search?q={{key}}",
  "ruleSearch": {"bookList": "class.result@tag.li", "name": "tag.a@text", "author": "class.author@text", "bookUrl": "tag.a@href"},
  "ruleBookInfo": {"name": "class.name@text", "author": "class.author@text", "tocUrl": "class.toc@href"},
  "ruleToc": {"chapterList": "class.chapters@tag.li", "chapterName": "tag.a@text", "chapterUrl": "tag.a@href"},
  "ruleContent": {"content": "id.content@html"}
}`, sourceURL, sourceName)
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newCandidateSite(t *testing.T, name string, chapters [][2]string, contents map[string]string, counts *map[string]*atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if counts != nil {
			if counter, ok := (*counts)[r.URL.Path]; ok {
				counter.Add(1)
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/search":
			_, _ = fmt.Fprintf(w, `<ul class="result"><li><a href="/book/1">换源之书</a><span class="author">作者</span></li></ul>`)
		case "/book/1":
			_, _ = fmt.Fprintf(w, `<h1 class="name">换源之书</h1><span class="author">作者</span><a class="toc" href="/toc">目录</a>`)
		case "/toc":
			var list strings.Builder
			for _, chapter := range chapters {
				list.WriteString(fmt.Sprintf(`<li><a href="%s">%s</a></li>`, chapter[1], chapter[0]))
			}
			_, _ = fmt.Fprintf(w, `<ul class="chapters">%s</ul>`, list.String())
		default:
			if content, ok := contents[r.URL.Path]; ok {
				_, _ = fmt.Fprintf(w, `<div id="content"><p>%s</p></div>`, content)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestAutoSourceFallbackReusesDoneCacheAndUpdatesTask(t *testing.T) {
	var a1, a2 atomic.Int32
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/c/1":
			a1.Add(1)
			_, _ = w.Write([]byte(`<div id="content"><p>第一章来自A</p></div>`))
		case "/c/2":
			a2.Add(1)
			http.Error(w, "blocked", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer serverA.Close()

	b1, b2 := atomic.Int32{}, atomic.Int32{}
	counts := map[string]*atomic.Int32{"/b/c/1": &b1, "/b/c/2": &b2}
	serverB := newCandidateSite(t, "B", [][2]string{
		{"第一章", "/b/c/1"}, {"第二章", "/b/c/2"},
	}, map[string]string{"/b/c/1": "第一章来自B", "/b/c/2": "第二章来自新源"}, &counts)

	sourceDir := t.TempDir()
	writeCandidateSource(t, sourceDir, "b.json", serverB.URL, "候选源B", nil)

	st, manager, _ := newRetryTestManager(t, t.TempDir(), sourceDir, func(s *config.Settings) {
		s.AutoSwitchSource = true
		s.MaxSourceSwitches = 3
	})
	_ = st
	outDir := t.TempDir()
	manager.SetSettings(func() config.Settings {
		s := testSettings(outDir, "")
		s.ChapterRetries = 0
		s.RequestIntervalMs = 2
		s.MaxBackoffSec = 5
		s.AutoSwitchSource = true
		s.MaxSourceSwitches = 3
		return s
	}())
	task := makeTask(t, serverA.URL, []store.TaskChapter{
		{Index: 0, Title: "第一章", URL: serverA.URL + "/c/1"},
		{Index: 1, Title: "第二章", URL: serverA.URL + "/c/2"},
	}, store.Formats{TXT: true})
	task.Book.Name = "换源之书"
	task.Book.Author = "作者"
	task.Book.BookURL = serverA.URL + "/book/1"
	task.Book.SourceName = "源A"
	if err := manager.store.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	done := waitForTask(t, manager.store, task.ID, 8*time.Second, func(task *store.Task) bool {
		return task.Status == store.TaskDone || task.Status == store.TaskFailed
	})
	if done.Status != store.TaskDone {
		t.Fatalf("task = %+v, want done after source fallback", done)
	}
	if a1.Load() != 1 || a2.Load() != 1 {
		t.Fatalf("source A counts a1=%d a2=%d, want 1 each", a1.Load(), a2.Load())
	}
	if b1.Load() != 0 || b2.Load() != 1 {
		t.Fatalf("source B content counts b1=%d b2=%d, want 0/1 (done cache reused)", b1.Load(), b2.Load())
	}
	if done.SourceURL != serverB.URL || !strings.Contains(string(done.SourceJSON), serverB.URL) {
		t.Fatalf("task source = %q json=%s", done.SourceURL, done.SourceJSON)
	}
	if done.Book.SourceName != "候选源B" || done.Book.SourceURL != serverB.URL {
		t.Fatalf("task book source = %+v", done.Book)
	}
	if !containsString(done.AttemptedSources, serverA.URL) || !containsString(done.AttemptedSources, serverB.URL) {
		t.Fatalf("attempted sources = %v", done.AttemptedSources)
	}
	foundWarning := false
	for _, warning := range done.Warnings {
		if strings.Contains(warning, "已自动切换到书源《候选源B》") {
			foundWarning = true
		}
	}
	if !foundWarning {
		t.Fatalf("warnings = %v, want source switch notice", done.Warnings)
	}
	txt, err := os.ReadFile(done.OutputTXT)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(txt), "第一章来自A") || !strings.Contains(string(txt), "第二章来自新源") {
		t.Fatalf("txt = %s", txt)
	}
	if done.Chapters[0].URL != serverB.URL+"/b/c/1" || done.Chapters[1].URL != serverB.URL+"/b/c/2" {
		t.Fatalf("chapter URLs not remapped: %+v", done.Chapters)
	}
}

func TestAutoSourceFallbackDisabledDoesNotSearchCandidates(t *testing.T) {
	var a1 atomic.Int32
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a1.Add(1)
		http.Error(w, "blocked", http.StatusInternalServerError)
	}))
	defer serverA.Close()
	var bSearch atomic.Int32
	serverB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			bSearch.Add(1)
		}
		http.NotFound(w, r)
	}))
	defer serverB.Close()
	sourceDir := t.TempDir()
	writeCandidateSource(t, sourceDir, "b.json", serverB.URL, "候选源B", nil)

	_, manager, _ := newRetryTestManager(t, t.TempDir(), sourceDir, func(s *config.Settings) {
		s.AutoSwitchSource = false
		s.MaxSourceSwitches = 0
	})
	outDir := t.TempDir()
	manager.SetSettings(func() config.Settings {
		s := testSettings(outDir, "")
		s.ChapterRetries = 0
		s.RequestIntervalMs = 2
		s.MaxBackoffSec = 5
		s.AutoSwitchSource = false
		s.MaxSourceSwitches = 0
		return s
	}())
	task := makeTask(t, serverA.URL, []store.TaskChapter{{Index: 0, Title: "第一章", URL: serverA.URL + "/c/1"}}, store.Formats{TXT: true})
	task.Book.Name = "换源之书"
	task.Book.Author = "作者"
	if err := manager.store.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	failed := waitForTask(t, manager.store, task.ID, 5*time.Second, func(task *store.Task) bool { return task.Status == store.TaskFailed })
	if bSearch.Load() != 0 {
		t.Fatalf("candidate search hits = %d, want 0 when disabled", bSearch.Load())
	}
	if failed.OutputTXT != "" {
		t.Fatalf("failed task should not export: %+v", failed)
	}
}

func TestAutoSourceFallbackSkipsUnmatchedCandidateAndRespectsLimit(t *testing.T) {
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blocked", http.StatusInternalServerError)
	}))
	defer serverA.Close()

	// First candidate lacks 第二章 and must be rejected without blind ordinal mapping.
	bad1 := newCandidateSite(t, "bad1", [][2]string{{"第一章", "/b/c/1"}}, map[string]string{"/b/c/1": "B1"}, nil)
	good := newCandidateSite(t, "good", [][2]string{{"第一章", "/b/c/1"}, {"第二章", "/b/c/2"}}, map[string]string{
		"/b/c/1": "第一章来自好源", "/b/c/2": "第二章来自好源",
	}, nil)
	sourceDir := t.TempDir()
	writeCandidateSource(t, sourceDir, "a_bad.json", bad1.URL, "残缺源", nil)
	writeCandidateSource(t, sourceDir, "b_good.json", good.URL, "好源", nil)

	newTask := func() *store.Task {
		task := makeTask(t, serverA.URL, []store.TaskChapter{
			{Index: 0, Title: "第一章", URL: serverA.URL + "/c/1"},
			{Index: 1, Title: "第二章", URL: serverA.URL + "/c/2"},
		}, store.Formats{TXT: true})
		task.Book.Name = "换源之书"
		task.Book.Author = "作者"
		return task
	}

	// Budget of 1 lets only the first (bad) candidate be tried.
	_, manager1, _ := newRetryTestManager(t, t.TempDir(), sourceDir, func(s *config.Settings) {
		s.AutoSwitchSource = true
		s.MaxSourceSwitches = 1
	})
	manager1.SetSettings(func() config.Settings {
		s := testSettings(t.TempDir(), "")
		s.ChapterRetries = 0
		s.RequestIntervalMs = 2
		s.MaxBackoffSec = 5
		s.AutoSwitchSource = true
		s.MaxSourceSwitches = 1
		return s
	}())
	task1 := newTask()
	if err := manager1.store.InsertTask(task1); err != nil {
		t.Fatal(err)
	}
	if err := manager1.Enqueue(task1.ID); err != nil {
		t.Fatal(err)
	}
	failed := waitForTask(t, manager1.store, task1.ID, 8*time.Second, func(task *store.Task) bool { return task.Status == store.TaskFailed })
	if len(failed.AttemptedSources) != 2 || failed.AttemptedSources[1] != bad1.URL {
		t.Fatalf("attempted = %v, want original + first candidate only", failed.AttemptedSources)
	}
	if !strings.Contains(failed.Error, "已自动尝试 1 个替代书源") {
		t.Fatalf("failure summary = %q", failed.Error)
	}

	// Budget of 2 skips the unmatched candidate and succeeds on the next source.
	_, manager2, _ := newRetryTestManager(t, t.TempDir(), sourceDir, func(s *config.Settings) {
		s.AutoSwitchSource = true
		s.MaxSourceSwitches = 2
	})
	manager2.SetSettings(func() config.Settings {
		s := testSettings(t.TempDir(), "")
		s.ChapterRetries = 0
		s.RequestIntervalMs = 2
		s.MaxBackoffSec = 5
		s.AutoSwitchSource = true
		s.MaxSourceSwitches = 2
		return s
	}())
	task2 := newTask()
	if err := manager2.store.InsertTask(task2); err != nil {
		t.Fatal(err)
	}
	if err := manager2.Enqueue(task2.ID); err != nil {
		t.Fatal(err)
	}
	done := waitForTask(t, manager2.store, task2.ID, 8*time.Second, func(task *store.Task) bool {
		return task.Status == store.TaskDone || task.Status == store.TaskFailed
	})
	if done.Status != store.TaskDone || done.Book.SourceName != "好源" {
		t.Fatalf("task = %+v, want done on good source", done)
	}
	if len(done.AttemptedSources) != 3 {
		t.Fatalf("attempted = %v, want original + bad + good", done.AttemptedSources)
	}
}

func TestAutoSourceFallbackShowsFallbackActivityDuringSearch(t *testing.T) {
	serverA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer serverA.Close()

	searchStarted := make(chan struct{}, 1)
	releaseSearch := make(chan struct{})
	serverB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/search":
			select {
			case searchStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseSearch:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`<ul class="result"><li><a href="/book/1">换源之书</a><span class="author">作者</span></li></ul>`))
		case "/book/1":
			_, _ = w.Write([]byte(`<h1 class="name">换源之书</h1><span class="author">作者</span><a class="toc" href="/toc">目录</a>`))
		case "/toc":
			_, _ = w.Write([]byte(`<ul class="chapters"><li><a href="/b/c/1">第一章</a></li></ul>`))
		case "/b/c/1":
			_, _ = w.Write([]byte(`<div id="content"><p>换源后的正文</p></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer serverB.Close()
	sourceDir := t.TempDir()
	writeCandidateSource(t, sourceDir, "b.json", serverB.URL, "候选源B", nil)

	_, manager, _ := newRetryTestManager(t, t.TempDir(), sourceDir, func(s *config.Settings) {
		s.AutoSwitchSource = true
		s.MaxSourceSwitches = 1
	})
	manager.SetSettings(func() config.Settings {
		s := testSettings(t.TempDir(), "")
		s.ChapterRetries = 0
		s.RequestIntervalMs = 2
		s.MaxBackoffSec = 5
		s.AutoSwitchSource = true
		s.MaxSourceSwitches = 1
		return s
	}())
	task := makeTask(t, serverA.URL, []store.TaskChapter{{Index: 0, Title: "第一章", URL: serverA.URL + "/c/1"}}, store.Formats{TXT: true})
	task.Book.Name = "换源之书"
	task.Book.Author = "作者"
	if err := manager.store.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-searchStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("fallback candidate search never started")
	}
	snapshot := waitForTask(t, manager.store, task.ID, 3*time.Second, func(task *store.Task) bool {
		return task.Status == store.TaskRunning &&
			task.Activity.Kind == store.ActivityFallback &&
			strings.Contains(task.Activity.Text, "正在尝试替代书源")
	})
	if snapshot.Activity.ChapterTitle != "" {
		t.Fatalf("fallback activity should not carry stale chapter title: %+v", snapshot.Activity)
	}
	if tp := snapshot.Progress(); tp.Total != 1 || tp.Done != 0 || tp.Failed != 1 || tp.Processed != 1 || tp.Running != 0 {
		t.Fatalf("progress while fallback searches = %+v", tp)
	}
	close(releaseSearch)
	done := waitForTask(t, manager.store, task.ID, 8*time.Second, func(task *store.Task) bool {
		return task.Status == store.TaskDone || task.Status == store.TaskFailed
	})
	if done.Status != store.TaskDone || done.Book.SourceName != "候选源B" {
		t.Fatalf("task after fallback = %+v", done)
	}
	if done.Activity != (store.TaskActivity{}) {
		t.Fatalf("activity after done not cleared: %+v", done.Activity)
	}
	if tp := done.Progress(); tp.Done != 1 || tp.Failed != 0 || tp.Processed != 1 {
		t.Fatalf("progress after fallback = %+v", tp)
	}
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
