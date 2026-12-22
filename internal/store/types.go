package store

import (
	"time"

	"legado-tui/internal/engine"
)

const (
	TaskQueued   = "queued"
	TaskRunning  = "running"
	TaskPaused   = "paused"
	TaskDone     = "done"
	TaskFailed   = "failed"
	TaskCanceled = "canceled"
)

const (
	ChapterPending = "pending"
	ChapterRunning = "running"
	ChapterDone    = "done"
	ChapterFailed  = "failed"
)

const (
	ActivityDownloading = "downloading"
	ActivityRetrying    = "retrying"
	ActivityFallback    = "fallback"
	ActivityExporting   = "exporting"
)

// TaskActivity is the explicit current activity of a running task. It is
// persisted in the same task row as the chapter states so the UI can show the
// current chapter/retry/source-fallback phase without guessing from timestamps.
type TaskActivity struct {
	Kind         string `json:"kind,omitempty"`
	ChapterIndex int    `json:"chapterIndex,omitempty"`
	ChapterTitle string `json:"chapterTitle,omitempty"`
	Text         string `json:"text,omitempty"`
}

func (a TaskActivity) Active() bool {
	return a.Kind != "" || a.ChapterTitle != "" || a.Text != ""
}

// TaskProgress is a live count snapshot derived from the chapter list.
type TaskProgress struct {
	Total     int
	Done      int
	Failed    int
	Pending   int
	Running   int
	Processed int
}

type Formats struct {
	TXT  bool `json:"txt"`
	EPUB bool `json:"epub"`
}

func (f Formats) Any() bool { return f.TXT || f.EPUB }

// ExportOptions are frozen when a task is confirmed so changing settings
// later cannot move or alter an already queued task's output.
type ExportOptions struct {
	OutputDir   string `json:"outputDir"`
	TXTBOM      bool   `json:"txtBom"`
	EmbedImages bool   `json:"embedImages"`
	EmbedCover  bool   `json:"embedCover"`
	ImageMaxMiB int    `json:"imageMaxMiB"`
}

type TaskChapter struct {
	Index     int    `json:"index"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	NextURL   string `json:"nextUrl,omitempty"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	CacheFile string `json:"cacheFile,omitempty"`
	Attempts  int    `json:"attempts,omitempty"`
	ErrorKind string `json:"errorKind,omitempty"`
}

type Task struct {
	ID         int64
	SourceURL  string
	SourceJSON []byte
	Book       engine.Book
	Chapters   []TaskChapter
	Formats    Formats
	// ExportOptions is nil for tasks created before frozen options existed;
	// the worker falls back to current settings for those rows.
	ExportOptions *ExportOptions
	// AttemptedSources records the original source and alternative sources
	// tried by automatic source fallback so it never retries the same source.
	AttemptedSources []string
	Activity         TaskActivity
	Status           string
	Error            string
	OutputTXT        string
	OutputEPUB       string
	Warnings         []string
	ChapterCount     int
	DoneCount        int
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (t *Task) RefreshCounts() {
	t.ChapterCount = len(t.Chapters)
	t.DoneCount = 0
	for _, chapter := range t.Chapters {
		if chapter.Status == ChapterDone {
			t.DoneCount++
		}
	}
}

func (t *Task) AllChaptersDone() bool {
	if len(t.Chapters) == 0 {
		return false
	}
	for _, chapter := range t.Chapters {
		if chapter.Status != ChapterDone {
			return false
		}
	}
	return true
}

func (t *Task) FailedChapters() int {
	count := 0
	for _, chapter := range t.Chapters {
		if chapter.Status == ChapterFailed {
			count++
		}
	}
	return count
}

func (t *Task) PendingChapters() int {
	count := 0
	for _, chapter := range t.Chapters {
		if chapter.Status == ChapterPending || chapter.Status == ChapterRunning {
			count++
		}
	}
	return count
}

// Progress counts chapter states directly from the chapter list. Processed is
// done + failed so the UI progress bar advances when a chapter finishes even
// if it failed, matching the worker moving on to the next chapter.
func (t *Task) Progress() TaskProgress {
	progress := TaskProgress{Total: len(t.Chapters)}
	for _, chapter := range t.Chapters {
		switch chapter.Status {
		case ChapterDone:
			progress.Done++
		case ChapterFailed:
			progress.Failed++
		case ChapterRunning:
			progress.Running++
		default:
			progress.Pending++
		}
	}
	progress.Processed = progress.Done + progress.Failed
	return progress
}
