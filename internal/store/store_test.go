package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"legado-tui/internal/engine"
	"legado-tui/internal/netx"
	"legado-tui/internal/source"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestStoreManualSourcesAndState(t *testing.T) {
	s := openTestStore(t)
	raw := []byte(`{"bookSourceUrl":"https://a.test","bookSourceName":"A"}`)
	src, err := source.ParseSingleObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveManualSource(raw, src); err != nil {
		t.Fatal(err)
	}
	items, err := s.ListManualSources()
	if err != nil || len(items) != 1 || items[0].Source.BookSourceName != "A" {
		t.Fatalf("manual sources = %+v, %v", items, err)
	}

	disabled := false
	if err := s.SetSourceEnabled("https://a.test", &disabled); err != nil {
		t.Fatal(err)
	}
	cookies := []netx.CookieRecord{{Name: "sid", Value: "1", Domain: "a.test", Path: "/", HostOnly: true}}
	if err := s.SaveCookies("https://a.test", cookies); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveVariable("https://a.test", `{"token":"x"}`); err != nil {
		t.Fatal(err)
	}
	state, err := s.GetSourceState("https://a.test")
	if err != nil {
		t.Fatal(err)
	}
	if state.Enabled == nil || *state.Enabled || state.Variable != `{"token":"x"}` || len(state.Cookies) != 1 {
		t.Fatalf("state = %+v", state)
	}
	// Saving cookies or variables again must not clear the enable override.
	if err := s.SaveCookies("https://a.test", cookies); err != nil {
		t.Fatal(err)
	}
	state, _ = s.GetSourceState("https://a.test")
	if state.Enabled == nil || *state.Enabled {
		t.Fatalf("enable override lost: %+v", state)
	}
	if err := s.SetSourceEnabled("https://a.test", nil); err != nil {
		t.Fatal(err)
	}
	state, _ = s.GetSourceState("https://a.test")
	if state.Enabled != nil {
		t.Fatalf("enable override not cleared: %+v", state)
	}
	if err := s.SaveVariable("https://a.test", "updated"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteManualSource("https://a.test"); err != nil {
		t.Fatal(err)
	}
	items, _ = s.ListManualSources()
	if len(items) != 0 {
		t.Fatalf("manual source not deleted: %+v", items)
	}
}

func TestStoreTasksAndRecovery(t *testing.T) {
	s := openTestStore(t)
	sourceJSON, _ := json.Marshal(&source.BookSource{BookSourceURL: "https://a.test", BookSourceName: "A"})
	task := &Task{
		SourceURL: "https://a.test", SourceJSON: sourceJSON,
		Book: engine.Book{Name: "书", BookURL: "https://a.test/b", SourceURL: "https://a.test", SourceName: "A"},
		Chapters: []TaskChapter{
			{Index: 0, Title: "一", URL: "https://a.test/1"},
			{Index: 1, Title: "二", URL: "https://a.test/2"},
		},
		Formats:       Formats{TXT: true, EPUB: true},
		ExportOptions: &ExportOptions{OutputDir: "D:/books", TXTBOM: true, EmbedImages: true, EmbedCover: false, ImageMaxMiB: 4},
	}
	if err := s.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	if task.ID == 0 || task.DoneCount != 0 || task.ChapterCount != 2 || task.Status != TaskQueued {
		t.Fatalf("inserted task = %+v", task)
	}
	task.Status = TaskRunning
	task.Chapters[0].Status = ChapterDone
	task.Chapters[0].CacheFile = "cache.json"
	task.Chapters[1].Status = ChapterRunning
	task.Warnings = []string{"warning"}
	if err := s.UpdateTask(task); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.GetTask(task.ID)
	if err != nil || loaded.DoneCount != 1 || loaded.Chapters[0].CacheFile != "cache.json" || loaded.Formats != task.Formats {
		t.Fatalf("loaded = %+v, %v", loaded, err)
	}
	if loaded.ExportOptions == nil || *loaded.ExportOptions != *task.ExportOptions {
		t.Fatalf("frozen export options lost: %+v", loaded.ExportOptions)
	}

	recovered, err := s.RecoverInterrupted()
	if err != nil || recovered != 1 {
		t.Fatalf("recovered = %d, %v", recovered, err)
	}
	loaded, _ = s.GetTask(task.ID)
	if loaded.Status != TaskPaused || loaded.Chapters[1].Status != ChapterPending || loaded.DoneCount != 1 {
		t.Fatalf("recovered task = %+v", loaded)
	}
	if _, err := s.GetTask(99999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing task error = %v", err)
	}
}

func TestOpenAddsExportOptionsColumnToLegacyTasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`ALTER TABLE tasks DROP COLUMN export_options_json`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("opening a legacy database failed: %v", err)
	}
	defer reopened.Close()
	legacy := &Task{
		SourceURL: "https://a.test", SourceJSON: []byte(`{}`),
		Book:     engine.Book{Name: "旧任务", BookURL: "https://a.test/b"},
		Chapters: []TaskChapter{{Index: 0, Title: "一", URL: "https://a.test/1"}},
		Formats:  Formats{TXT: true},
	}
	if err := reopened.InsertTask(legacy); err != nil {
		t.Fatal(err)
	}
	loaded, err := reopened.GetTask(legacy.ID)
	if err != nil || loaded.ExportOptions != nil || loaded.Book.Name != "旧任务" {
		t.Fatalf("legacy task = %+v, %v", loaded, err)
	}
}

func TestOpenAddsAttemptedSourcesColumnAndTaskSourceUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`ALTER TABLE tasks DROP COLUMN attempted_sources_json`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`ALTER TABLE tasks DROP COLUMN activity_json`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("opening legacy database failed: %v", err)
	}
	defer reopened.Close()
	task := &Task{
		SourceURL: "https://a.test", SourceJSON: []byte(`{"bookSourceUrl":"https://a.test"}`),
		Book:     engine.Book{Name: "旧书", SourceURL: "https://a.test", SourceName: "A"},
		Chapters: []TaskChapter{{Index: 0, Title: "一", URL: "https://a.test/1"}},
		Formats:  Formats{TXT: true},
	}
	if err := reopened.InsertTask(task); err != nil {
		t.Fatal(err)
	}
	loaded, err := reopened.GetTask(task.ID)
	if err != nil || len(loaded.AttemptedSources) != 0 {
		t.Fatalf("legacy task attempted sources = %+v err=%v", loaded, err)
	}
	loaded.SourceURL = "https://b.test"
	loaded.SourceJSON = []byte(`{"bookSourceUrl":"https://b.test"}`)
	loaded.Book = engine.Book{Name: "旧书", SourceURL: "https://b.test", SourceName: "B"}
	loaded.Book.BookURL = "https://b.test/book"
	loaded.Chapters[0].URL = "https://b.test/1"
	loaded.Chapters[0].Attempts = 2
	loaded.Chapters[0].ErrorKind = "timeout"
	loaded.AttemptedSources = []string{"https://a.test", "https://b.test"}
	loaded.Activity = TaskActivity{Kind: ActivityRetrying, ChapterIndex: 1, ChapterTitle: "二", Text: "第 1/2 次重试等待中"}
	if err := reopened.UpdateTask(loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := reopened.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.SourceURL != "https://b.test" || reloaded.Book.SourceName != "B" || reloaded.Book.BookURL != "https://b.test/book" {
		t.Fatalf("source fields not updated: %+v", reloaded)
	}
	if len(reloaded.AttemptedSources) != 2 || reloaded.AttemptedSources[1] != "https://b.test" {
		t.Fatalf("attempted sources = %v", reloaded.AttemptedSources)
	}
	if reloaded.Chapters[0].URL != "https://b.test/1" || reloaded.Chapters[0].Attempts != 2 || reloaded.Chapters[0].ErrorKind != "timeout" {
		t.Fatalf("chapter retry fields not persisted: %+v", reloaded.Chapters[0])
	}
	if reloaded.Activity.Kind != ActivityRetrying || reloaded.Activity.ChapterTitle != "二" || reloaded.Activity.ChapterIndex != 1 {
		t.Fatalf("activity not persisted: %+v", reloaded.Activity)
	}
}

func TestTaskProgressCountsAndActivityActive(t *testing.T) {
	task := &Task{Chapters: []TaskChapter{
		{Index: 0, Status: ChapterDone},
		{Index: 1, Status: ChapterFailed},
		{Index: 2, Status: ChapterRunning},
		{Index: 3, Status: ChapterPending},
	}}
	progress := task.Progress()
	if progress.Total != 4 || progress.Done != 1 || progress.Failed != 1 || progress.Running != 1 || progress.Pending != 1 || progress.Processed != 2 {
		t.Fatalf("progress = %+v", progress)
	}
	if (TaskActivity{}).Active() {
		t.Fatal("zero activity should be inactive")
	}
	if !(TaskActivity{Kind: ActivityFallback, Text: "正在搜索"}).Active() {
		t.Fatal("fallback activity should be active")
	}
}
