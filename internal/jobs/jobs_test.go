package jobs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"legado-tui/internal/config"
	"legado-tui/internal/engine"
	"legado-tui/internal/source"
	"legado-tui/internal/store"
)

func waitForTask(t *testing.T, st *store.Store, id int64, timeout time.Duration, condition func(*store.Task) bool) *store.Task {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		task, err := st.GetTask(id)
		if err == nil && condition(task) {
			return task
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %d did not reach expected state in time; last=%+v err=%v", id, task, err)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTask(t *testing.T, serverURL string, chapters []store.TaskChapter, formats store.Formats) *store.Task {
	t.Helper()
	src := &source.BookSource{
		BookSourceURL: serverURL, BookSourceName: "下载源",
		RuleContent: &source.ContentRule{Content: "id.content@html", NextContentURL: "class.next@href"},
	}
	sourceJSON, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	return &store.Task{
		SourceURL: serverURL, SourceJSON: sourceJSON,
		Book:     engine.Book{Name: "下载书", Author: "作者", BookURL: serverURL + "/book/1", SourceURL: serverURL, SourceName: "下载源"},
		Chapters: chapters, Formats: formats,
	}
}

func testSettings(outputDir, proxy string) config.Settings {
	return config.Settings{
		OutputDir: outputDir, SourceConcurrency: 1, HTTPTimeoutSec: 10, Proxy: proxy,
		EmbedImages: true, EmbedCover: true, ImageMaxMiB: 2,
	}
}

func TestManagerPauseResumeAndExport(t *testing.T) {
	var hits atomic.Int32
	gate := make(chan struct{})
	firstHit := make(chan struct{}, 1)
	pngBytes := testPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/c/1":
			n := hits.Add(1)
			if n == 1 {
				select {
				case firstHit <- struct{}{}:
				default:
				}
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
			}
			_, _ = w.Write([]byte(`<div id="content"><p>第一章</p><img src="/img.png" alt="图"></div><a class="next" href="/c/2">下一章</a>`))
		case "/c/2":
			_, _ = w.Write([]byte(`<div id="content"><p>第二章</p></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	st, err := store.Open(t.TempDir() + string(os.PathSeparator) + "state.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	outputDir := t.TempDir()
	manager := NewManager(st, t.TempDir(), t.TempDir(), testSettings(outputDir, ""), nil)
	manager.Start()
	defer manager.Close()

	task := makeTask(t, server.URL, []store.TaskChapter{
		{Index: 0, Title: "第一章", URL: server.URL + "/c/1", NextURL: server.URL + "/c/2"},
		{Index: 1, Title: "第二章", URL: server.URL + "/c/2"},
	}, store.Formats{TXT: true, EPUB: true})
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstHit:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not request the first chapter")
	}
	waitForTask(t, st, task.ID, 3*time.Second, func(task *store.Task) bool { return task.Status == store.TaskRunning })
	if err := manager.Pause(task.ID); err != nil {
		t.Fatal(err)
	}
	paused := waitForTask(t, st, task.ID, 3*time.Second, func(task *store.Task) bool { return task.Status == store.TaskPaused })
	if paused.Chapters[0].Status != store.ChapterPending {
		t.Fatalf("paused chapter state = %+v", paused.Chapters[0])
	}
	if hits.Load() != 1 {
		t.Fatalf("hits after pause = %d", hits.Load())
	}
	close(gate)
	if err := manager.Resume(task.ID); err != nil {
		t.Fatal(err)
	}
	done := waitForTask(t, st, task.ID, 5*time.Second, func(task *store.Task) bool {
		return task.Status == store.TaskDone || task.Status == store.TaskFailed
	})
	if done.Status != store.TaskDone || done.DoneCount != 2 || done.OutputTXT == "" || done.OutputEPUB == "" {
		t.Fatalf("done task = %+v", done)
	}
	if hits.Load() != 2 {
		t.Fatalf("chapter 1 hits = %d, want 2 (once canceled, once completed)", hits.Load())
	}
	txt, err := os.ReadFile(done.OutputTXT)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(txt), "第一章") || !strings.Contains(string(txt), "第二章") {
		t.Fatalf("txt content = %s", txt)
	}
	if info, err := os.Stat(done.OutputEPUB); err != nil || info.Size() == 0 {
		t.Fatalf("epub output invalid: %v", err)
	}
}

func TestManagerRetriesFailedChapterAfterPartialFailure(t *testing.T) {
	var badHits atomic.Int32
	var c3Hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/c/1":
			_, _ = w.Write([]byte(`<div id="content"><p>第一章</p></div><a class="next" href="/c/2">下一章</a>`))
		case "/c/2":
			if badHits.Add(1) == 1 {
				http.Error(w, "temporary failure", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`<div id="content"><p>第二章</p></div><a class="next" href="/c/3">下一章</a>`))
		case "/c/3":
			c3Hits.Add(1)
			_, _ = w.Write([]byte(`<div id="content"><p>第三章</p></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	st, err := store.Open(t.TempDir() + string(os.PathSeparator) + "state.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	outputDir := t.TempDir()
	manager := NewManager(st, t.TempDir(), t.TempDir(), testSettings(outputDir, ""), nil)
	manager.Start()
	defer manager.Close()
	task := makeTask(t, server.URL, []store.TaskChapter{
		{Index: 0, Title: "第一章", URL: server.URL + "/c/1", NextURL: server.URL + "/c/2"},
		{Index: 1, Title: "第二章", URL: server.URL + "/c/2", NextURL: server.URL + "/c/3"},
		{Index: 2, Title: "第三章", URL: server.URL + "/c/3"},
	}, store.Formats{TXT: true})
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	failed := waitForTask(t, st, task.ID, 5*time.Second, func(task *store.Task) bool { return task.Status == store.TaskFailed })
	if failed.DoneCount != 2 || failed.Chapters[1].Status != store.ChapterFailed || failed.Chapters[2].Status != store.ChapterDone {
		t.Fatalf("failed task = %+v", failed)
	}
	if c3Hits.Load() != 1 {
		t.Fatalf("chapter 3 fetch count = %d, want 1 (not swallowed as chapter 2 pagination)", c3Hits.Load())
	}
	if failed.OutputTXT != "" {
		t.Fatalf("partial task should not export, got %q", failed.OutputTXT)
	}
	if err := manager.Resume(task.ID); err != nil {
		t.Fatal(err)
	}
	done := waitForTask(t, st, task.ID, 5*time.Second, func(task *store.Task) bool { return task.Status == store.TaskDone })
	if done.DoneCount != 3 || done.OutputTXT == "" || badHits.Load() != 2 || c3Hits.Load() != 1 {
		t.Fatalf("resumed task = %+v badHits=%d c3Hits=%d", done, badHits.Load(), c3Hits.Load())
	}
	txt, _ := os.ReadFile(done.OutputTXT)
	if !strings.Contains(string(txt), "第三章") || !strings.Contains(string(txt), "第二章") {
		t.Fatalf("txt = %s", txt)
	}
}

func TestManagerClosePausesActiveTask(t *testing.T) {
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	st, err := store.Open(t.TempDir() + string(os.PathSeparator) + "state.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := NewManager(st, t.TempDir(), t.TempDir(), testSettings(t.TempDir(), ""), nil)
	manager.Start()
	task := makeTask(t, server.URL, []store.TaskChapter{{Index: 0, Title: "一", URL: server.URL + "/c/1"}}, store.Formats{TXT: true})
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request never started")
	}
	if err := manager.DeleteTask(task.ID); err == nil {
		t.Fatal("an active task must not be deletable")
	}
	manager.Close()
	saved, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != store.TaskPaused || saved.Chapters[0].Status != store.ChapterPending {
		t.Fatalf("task after manager close = %+v", saved)
	}
}

func TestFrozenExportOptionsAndDeleteTask(t *testing.T) {
	var imageHits atomic.Int32
	pngBytes := testPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/c/1":
			_, _ = w.Write([]byte(`<div id="content"><p>冻结参数正文</p><img src="/img.png"></div>`))
		case "/img.png":
			imageHits.Add(1)
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	settingsOut := filepath.Join(t.TempDir(), "from-settings")
	frozenOut := filepath.Join(t.TempDir(), "frozen-output")
	cacheRoot := t.TempDir()
	manager := NewManager(st, cacheRoot, t.TempDir(), testSettings(settingsOut, ""), nil)
	manager.Start()
	defer manager.Close()

	task := makeTask(t, server.URL, []store.TaskChapter{{Index: 0, Title: "第一章", URL: server.URL + "/c/1"}}, store.Formats{EPUB: true})
	task.ExportOptions = &store.ExportOptions{
		OutputDir: frozenOut, EmbedImages: false, EmbedCover: false, ImageMaxMiB: 2,
	}
	if err := st.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if err := manager.Enqueue(task.ID); err != nil {
		t.Fatal(err)
	}
	done := waitForTask(t, st, task.ID, 6*time.Second, func(task *store.Task) bool {
		return task.Status == store.TaskDone || task.Status == store.TaskFailed
	})
	if done.Status != store.TaskDone {
		t.Fatalf("task failed: %+v", done)
	}
	if filepath.Dir(done.OutputEPUB) != frozenOut {
		t.Fatalf("EPUB output dir = %q, want frozen %q", filepath.Dir(done.OutputEPUB), frozenOut)
	}
	if _, err := os.Stat(settingsOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("current settings output dir should not be used, stat err=%v", err)
	}
	if imageHits.Load() != 0 {
		t.Fatalf("EmbedImages=false still downloaded %d images", imageHits.Load())
	}
	cacheDir := filepath.Join(cacheRoot, "tasks", fmt.Sprint(task.ID))
	if _, err := os.Stat(cacheDir); err != nil {
		t.Fatalf("chapter cache missing before delete: %v", err)
	}
	// The worker clears its in-memory active id just after it writes the final
	// status, so a delete that lands in that window is told to retry.
	var deleteErr error
	for deadline := time.Now().Add(3 * time.Second); ; {
		deleteErr = manager.DeleteTask(task.ID)
		if deleteErr == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if deleteErr != nil {
		t.Fatalf("DeleteTask: %v", deleteErr)
	}
	if _, err := st.GetTask(task.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("task still present after delete: %v", err)
	}
	if _, err := os.Stat(cacheDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cache dir was not removed: %v", err)
	}
	if _, err := os.Stat(done.OutputEPUB); err != nil {
		t.Fatalf("DeleteTask must not touch exported files: %v", err)
	}
}
