package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"legado-tui/internal/catalog"
	"legado-tui/internal/config"
	"legado-tui/internal/engine"
	"legado-tui/internal/retrypolicy"
	"legado-tui/internal/source"
	"legado-tui/internal/sourceclient"
	"legado-tui/internal/store"
)

const fallbackCandidateTimeout = 120 * time.Second

func (m *Manager) shouldTrySourceFallback(task *store.Task, settings config.Settings) bool {
	if !settings.AutoSwitchSource || settings.MaxSourceSwitches <= 0 {
		return false
	}
	for _, chapter := range task.Chapters {
		if chapter.Status == store.ChapterDone {
			continue
		}
		kind := retrypolicy.Kind(chapter.ErrorKind)
		if kind == "" || kind == retrypolicy.KindUnknown || retrypolicy.SourceRecoverable(kind) {
			return true
		}
	}
	return false
}

func ensureAttemptedSources(task *store.Task) {
	if len(task.AttemptedSources) == 0 {
		task.AttemptedSources = []string{task.SourceURL}
		return
	}
	for _, url := range task.AttemptedSources {
		if url == task.SourceURL {
			return
		}
	}
	task.AttemptedSources = append(task.AttemptedSources, task.SourceURL)
}

func switchesUsed(task *store.Task) int {
	ensureAttemptedSources(task)
	if len(task.AttemptedSources) <= 1 {
		return 0
	}
	return len(task.AttemptedSources) - 1
}

func attemptedContains(list []string, url string) bool {
	for _, item := range list {
		if item == url {
			return true
		}
	}
	return false
}

func normalizeChapterTitle(title string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(title)), " "))
}

func nextDownloadableURL(chapters []engine.Chapter, position int) string {
	for j := position + 1; j < len(chapters); j++ {
		if !chapters[j].IsVolume && strings.TrimSpace(chapters[j].URL) != "" {
			return chapters[j].URL
		}
	}
	return ""
}

type chapterMapping struct {
	taskIndex int
	tocIndex  int
}

func mapTaskChapters(task *store.Task, toc []engine.Chapter) ([]chapterMapping, error) {
	byTitle := map[string][]int{}
	for pos, chapter := range toc {
		if chapter.IsVolume || strings.TrimSpace(chapter.URL) == "" {
			continue
		}
		key := normalizeChapterTitle(chapter.Title)
		if key == "" {
			continue
		}
		byTitle[key] = append(byTitle[key], pos)
	}
	used := map[string]int{}
	mappings := make([]chapterMapping, 0, len(task.Chapters))
	for i := range task.Chapters {
		chapter := &task.Chapters[i]
		key := normalizeChapterTitle(chapter.Title)
		positions := byTitle[key]
		pick := -1
		if len(positions) > 0 {
			idx := used[key]
			if idx >= len(positions) {
				idx = len(positions) - 1
			}
			pick = positions[idx]
			used[key] = idx + 1
		}
		if pick < 0 {
			if chapter.Status != store.ChapterDone {
				return nil, fmt.Errorf("新书源目录缺少章节《%s》", chapter.Title)
			}
			continue
		}
		mappings = append(mappings, chapterMapping{taskIndex: i, tocIndex: pick})
	}
	return mappings, nil
}

func matchCandidateBook(books []engine.Book, want engine.Book) (engine.Book, bool) {
	wantTitle := normalizeChapterTitle(want.Name)
	if wantTitle == "" {
		return engine.Book{}, false
	}
	wantKey := engine.BookKey(want.Name, want.Author)
	for _, book := range books {
		if strings.TrimSpace(book.BookURL) == "" {
			continue
		}
		if engine.BookKey(book.Name, book.Author) == wantKey {
			return book, true
		}
	}
	wantAuthor := normalizeChapterTitle(want.Author)
	var fallback *engine.Book
	for i := range books {
		book := books[i]
		if strings.TrimSpace(book.BookURL) == "" || normalizeChapterTitle(book.Name) != wantTitle {
			continue
		}
		if wantAuthor != "" && normalizeChapterTitle(book.Author) == wantAuthor {
			return book, true
		}
		if fallback == nil {
			candidate := book
			fallback = &candidate
		}
	}
	if fallback != nil {
		return *fallback, true
	}
	return engine.Book{}, false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// switchToAlternativeSource tries available sources in catalog order until one
// can provide the same book with every non-completed chapter mapped by title.
// Tried source URLs are persisted in AttemptedSources so neither this run nor
// a manual resume retries the same candidates.
func (m *Manager) switchToAlternativeSource(ctx context.Context, task *store.Task, settings config.Settings) (*sourceRuntime, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	ensureAttemptedSources(task)
	if task.Activity.Kind != store.ActivityFallback {
		setStatusActivity(task, store.ActivityFallback, "正在搜索可用的替代书源…")
	}
	if err := m.store.UpdateTask(task); err != nil {
		return nil, false, fmt.Errorf("保存换源记录失败: %w", err)
	}
	cat, err := catalog.Load(m.store, m.sourceDir)
	if err != nil {
		return nil, false, nil
	}
	for _, entry := range cat.Searchable() {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if switchesUsed(task) >= settings.MaxSourceSwitches {
			break
		}
		if entry.Source == nil {
			continue
		}
		sourceURL := entry.Source.BookSourceURL
		if attemptedContains(task.AttemptedSources, sourceURL) {
			continue
		}
		task.AttemptedSources = append(task.AttemptedSources, sourceURL)
		setStatusActivity(task, store.ActivityFallback, fmt.Sprintf("正在尝试替代书源《%s》…", entry.Source.BookSourceName))
		if err := m.store.UpdateTask(task); err != nil {
			return nil, false, fmt.Errorf("保存换源记录失败: %w", err)
		}
		newRT, err := m.trySourceCandidate(ctx, task, entry.Source, settings)
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			continue
		}
		if newRT != nil {
			return newRT, true, nil
		}
	}
	return nil, false, nil
}

func (m *Manager) trySourceCandidate(ctx context.Context, task *store.Task, src *source.BookSource, settings config.Settings) (*sourceRuntime, error) {
	if src == nil || strings.TrimSpace(task.Book.Name) == "" {
		return nil, errors.New("缺少可用于搜索的书名")
	}
	bundle, err := sourceclient.Open(src, m.store, settings, m.limiter)
	if err != nil {
		return nil, err
	}
	closed := false
	closeBundle := func() {
		if !closed {
			closed = true
			bundle.Persist()
			bundle.Close()
		}
	}
	defer closeBundle()

	candCtx, cancel := context.WithTimeout(ctx, fallbackCandidateTimeout)
	defer cancel()
	books, err := bundle.Session.Search(candCtx, strings.TrimSpace(task.Book.Name))
	if err != nil {
		return nil, err
	}
	matched, ok := matchCandidateBook(books, task.Book)
	if !ok {
		return nil, fmt.Errorf("候选书源未找到《%s》", task.Book.Name)
	}
	detailed, body, bodyURL, err := bundle.Session.BookInfo(candCtx, matched, "", "")
	if err != nil {
		return nil, err
	}
	chapters, err := bundle.Session.TOC(candCtx, &detailed, body, bodyURL)
	if err != nil {
		return nil, err
	}
	mappings, err := mapTaskChapters(task, chapters)
	if err != nil {
		return nil, err
	}
	sourceJSON, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	newBook := detailed
	if strings.TrimSpace(task.Book.Name) != "" {
		newBook.Name = task.Book.Name
	}
	if strings.TrimSpace(task.Book.Author) != "" {
		newBook.Author = task.Book.Author
	}
	newBook.SourceURL = src.BookSourceURL
	newBook.SourceName = src.BookSourceName
	newBook.BookURL = firstNonEmpty(newBook.BookURL, matched.BookURL, task.Book.BookURL)
	newBook.TOCURL = firstNonEmpty(newBook.TOCURL, task.Book.TOCURL)
	newBook.CoverURL = firstNonEmpty(newBook.CoverURL, matched.CoverURL, task.Book.CoverURL)

	closeBundle()
	newRT, err := m.openSourceRuntime(src, settings)
	if err != nil {
		return nil, err
	}

	task.SourceURL = src.BookSourceURL
	task.SourceJSON = sourceJSON
	task.Book = newBook
	for _, mapping := range mappings {
		chapter := &task.Chapters[mapping.taskIndex]
		chapter.URL = strings.TrimSpace(chapters[mapping.tocIndex].URL)
		chapter.NextURL = nextDownloadableURL(chapters, mapping.tocIndex)
	}
	for i := range task.Chapters {
		chapter := &task.Chapters[i]
		if chapter.Status == store.ChapterDone {
			continue
		}
		chapter.Status = store.ChapterPending
		chapter.Error = ""
		chapter.ErrorKind = ""
		chapter.Attempts = 0
	}
	task.Warnings = append(task.Warnings, fmt.Sprintf("已自动切换到书源《%s》继续下载", src.BookSourceName))
	setStatusActivity(task, store.ActivityFallback, fmt.Sprintf("已切换到书源《%s》，准备继续下载", src.BookSourceName))
	if err := m.store.UpdateTask(task); err != nil {
		newRT.close()
		return nil, fmt.Errorf("保存换源结果失败: %w", err)
	}
	return newRT, nil
}
