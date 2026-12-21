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
	Status        string
	Error         string
	OutputTXT     string
	OutputEPUB    string
	Warnings      []string
	ChapterCount  int
	DoneCount     int
	CreatedAt     time.Time
	UpdatedAt     time.Time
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
