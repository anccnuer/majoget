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

func newRetryTestManager(t *testing.T, outDir, sourceDir string, tweak func(*config.Settings)) (*store.Store, *Manager, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	settings := testSettings(outDir, "")
	settings.ChapterRetries = 2
	settings.RequestIntervalMs = 2
	settings.MaxBackoffSec = 5
	settings.AutoSwitchSource = false
	settings.MaxSourceSwitches = 0
	if tweak != nil {
		tweak(&settings)
	}
	cacheDir := t.TempDir()
	if sourceDir == "" {
		sourceDir = t.TempDir()
	}
	manager := NewManager(st, cacheDir, sourceDir, settings, nil)
	manager.Start()
	t.Cleanup(manager.Close)
	return st, manager, cacheDir
}

func TestChapterAutoRetrySucceedsWithoutManualResume(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/c/1" {
			http.NotFound(w, r)
			return
		}
		if hits.Add(1) == 1 {
			http.Error(w, "busy", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`<div id="content"><p>自动重试成功</p></div>`))
	}))
	defer server.Close()
	st, manager, _ := newRetryTestManager(t, t.TempDir(), "", nil)
	task := makeTask(t, server.URL, []store.TaskChapter{{Index: 0, Title: "第一章", URL: server.URL + "/c/1"}}, store.Formats{TXT: true})
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	done := waitForTask(t, st, task.ID, 5*time.Second, func(task *store.Task) bool {
		return task.Status == store.TaskDone || task.Status == store.TaskFailed
	})
	if done.Status != store.TaskDone {
		t.Fatalf("task = %+v, want done via in-task retry", done)
	}
	if done.Chapters[0].Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", done.Chapters[0].Attempts)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}
}

func TestPermanentErrorIsNotRetried(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	defer server.Close()
	st, manager, _ := newRetryTestManager(t, t.TempDir(), "", func(s *config.Settings) {
		s.ChapterRetries = 3
	})
	task := makeTask(t, server.URL, []store.TaskChapter{{Index: 0, Title: "第一章", URL: server.URL + "/missing"}}, store.Formats{TXT: true})
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	failed := waitForTask(t, st, task.ID, 5*time.Second, func(task *store.Task) bool { return task.Status == store.TaskFailed })
	if hits.Load() != 1 {
		t.Fatalf("404 should not be retried, hits=%d", hits.Load())
	}
	if failed.Chapters[0].Attempts != 1 || failed.Chapters[0].ErrorKind == "" {
		t.Fatalf("chapter = %+v", failed.Chapters[0])
	}
}

func TestCorruptedChapterCacheSelfHeals(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`<div id="content"><p>修复后的正文</p></div>`))
	}))
	defer server.Close()
	st, manager, cacheDir := newRetryTestManager(t, t.TempDir(), "", nil)
	task := makeTask(t, server.URL, []store.TaskChapter{{Index: 0, Title: "第一章", URL: server.URL + "/c/1"}}, store.Formats{TXT: true})
	task.Chapters[0].Status = store.ChapterDone
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(cacheDir, "tasks", fmt.Sprint(task.ID), "0000.json")
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte("{broken json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	done := waitForTask(t, st, task.ID, 5*time.Second, func(task *store.Task) bool {
		return task.Status == store.TaskDone || task.Status == store.TaskFailed
	})
	if done.Status != store.TaskDone || hits.Load() != 1 {
		t.Fatalf("task = %+v hits=%d, want done after refetch", done, hits.Load())
	}
	data, err := os.ReadFile(cachePath)
	if err != nil || !strings.Contains(string(data), "修复后的正文") {
		t.Fatalf("cache not repaired: %v %s", err, data)
	}
}

func TestPauseDuringRetryBackoff(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	st, manager, _ := newRetryTestManager(t, t.TempDir(), "", func(s *config.Settings) {
		s.ChapterRetries = 3
		s.RequestIntervalMs = 400
	})
	task := makeTask(t, server.URL, []store.TaskChapter{{Index: 0, Title: "第一章", URL: server.URL + "/c/1"}}, store.Formats{TXT: true})
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	waitForTask(t, st, task.ID, 3*time.Second, func(task *store.Task) bool {
		return task.Status == store.TaskRunning && len(task.Chapters) > 0 && strings.Contains(task.Chapters[0].Error, "重试等待")
	})
	snapshot, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Activity.Kind != store.ActivityRetrying || snapshot.Activity.ChapterTitle != "第一章" || snapshot.Activity.ChapterIndex != 0 {
		t.Fatalf("retrying activity = %+v", snapshot.Activity)
	}
	if tp := snapshot.Progress(); tp.Total != 1 || tp.Done != 0 || tp.Failed != 0 || tp.Running != 1 || tp.Processed != 0 {
		t.Fatalf("progress during retry wait = %+v", tp)
	}
	start := time.Now()
	if err := manager.Pause(task.ID); err != nil {
		t.Fatal(err)
	}
	paused := waitForTask(t, st, task.ID, 2*time.Second, func(task *store.Task) bool { return task.Status == store.TaskPaused })
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("pause during backoff took %v", elapsed)
	}
	if paused.Chapters[0].Status != store.ChapterPending {
		t.Fatalf("paused chapter = %+v", paused.Chapters[0])
	}
	if paused.Activity != (store.TaskActivity{}) {
		t.Fatalf("paused activity not cleared: %+v", paused.Activity)
	}
	if hits.Load() != 1 {
		t.Fatalf("pause should stop before retry, hits=%d", hits.Load())
	}
}

func TestChapterFailureProgressAndActivityAdvanceTogether(t *testing.T) {
	thirdStarted := make(chan struct{}, 1)
	gate := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/c/1":
			_, _ = w.Write([]byte(`<div id="content"><p>第一章</p></div>`))
		case "/c/2":
			http.NotFound(w, r)
		case "/c/3":
			select {
			case thirdStarted <- struct{}{}:
			default:
			}
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`<div id="content"><p>第三章</p></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	st, manager, _ := newRetryTestManager(t, t.TempDir(), "", func(s *config.Settings) {
		s.ChapterRetries = 2
		s.AutoSwitchSource = false
	})
	task := makeTask(t, server.URL, []store.TaskChapter{
		{Index: 0, Title: "第一章", URL: server.URL + "/c/1"},
		{Index: 1, Title: "第二章", URL: server.URL + "/c/2"},
		{Index: 2, Title: "第三章", URL: server.URL + "/c/3"},
	}, store.Formats{TXT: true})
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-thirdStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("third chapter never started")
	}
	snapshot := waitForTask(t, st, task.ID, 3*time.Second, func(task *store.Task) bool {
		tp := task.Progress()
		return task.Status == store.TaskRunning &&
			task.Activity.Kind == store.ActivityDownloading &&
			task.Activity.ChapterTitle == "第三章" &&
			tp.Total == 3 && tp.Done == 1 && tp.Failed == 1 && tp.Running == 1 && tp.Processed == 2
	})
	if snapshot.Chapters[1].Status != store.ChapterFailed || snapshot.Chapters[1].Attempts != 1 {
		t.Fatalf("failed chapter = %+v", snapshot.Chapters[1])
	}
	close(gate)
	failed := waitForTask(t, st, task.ID, 5*time.Second, func(task *store.Task) bool { return task.Status == store.TaskFailed })
	if failed.Activity != (store.TaskActivity{}) {
		t.Fatalf("failed task activity not cleared: %+v", failed.Activity)
	}
	tp := failed.Progress()
	if tp.Done != 2 || tp.Failed != 1 || tp.Processed != 3 || tp.Running != 0 {
		t.Fatalf("final progress = %+v", tp)
	}
}

func TestMarkTaskFailedResetsRunningChapterAndActivity(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	task := makeTask(t, "http://127.0.0.1", []store.TaskChapter{{Index: 0, Title: "一", URL: "http://127.0.0.1/1"}}, store.Formats{TXT: true})
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	task.Status = store.TaskRunning
	task.Chapters[0].Status = store.ChapterRunning
	task.Activity = store.TaskActivity{Kind: store.ActivityExporting, Text: "正在导出 TXT/EPUB…"}
	if err := st.UpdateTask(task); err != nil {
		t.Fatal(err)
	}
	if err := markTaskFailed(st, task, "boom"); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != store.TaskFailed || loaded.Error != "boom" {
		t.Fatalf("failed task = %+v", loaded)
	}
	if loaded.Activity != (store.TaskActivity{}) {
		t.Fatalf("activity not cleared: %+v", loaded.Activity)
	}
	if loaded.Chapters[0].Status != store.ChapterPending {
		t.Fatalf("running chapter not reset: %+v", loaded.Chapters[0])
	}
}
