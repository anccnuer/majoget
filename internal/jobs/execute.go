package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"legado-tui/internal/config"
	"legado-tui/internal/engine"
	"legado-tui/internal/export"
	"legado-tui/internal/netx"
	"legado-tui/internal/retrypolicy"
	"legado-tui/internal/rule"
	"legado-tui/internal/source"
	"legado-tui/internal/store"
)

func truncate(text string, limit int) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func (m *Manager) chapterCachePath(taskID int64, index int) string {
	return filepath.Join(m.cacheDir, "tasks", strconv.FormatInt(taskID, 10), fmt.Sprintf("%04d.json", index))
}

func writeCachedContent(path string, content engine.Content) error {
	encoded, err := json.Marshal(content)
	if err != nil {
		return err
	}
	return export.WriteFileAtomic(path, encoded)
}

func readCachedContent(path string) (engine.Content, error) {
	var content engine.Content
	data, err := os.ReadFile(path)
	if err != nil {
		return content, err
	}
	if err := json.Unmarshal(data, &content); err != nil {
		return content, fmt.Errorf("章节缓存损坏: %w", err)
	}
	return content, nil
}

func failTask(st *store.Store, task *store.Task, message string) {
	_ = markTaskFailed(st, task, message)
}

// markTaskFailed centralizes failed-task finalization so a worker error can
// never leave a stale running chapter or activity behind.
func markTaskFailed(st *store.Store, task *store.Task, message string) error {
	task.Status = store.TaskFailed
	task.Error = truncate(message, 800)
	task.Activity = store.TaskActivity{}
	resetRunningChapters(task)
	return st.UpdateTask(task)
}

func chapterDisplayTitle(chapter *store.TaskChapter) string {
	if chapter == nil {
		return ""
	}
	if strings.TrimSpace(chapter.Title) != "" {
		return chapter.Title
	}
	return fmt.Sprintf("#%d", chapter.Index+1)
}

func setChapterActivity(task *store.Task, kind string, chapter *store.TaskChapter, text string) {
	activity := store.TaskActivity{Kind: kind, Text: text}
	if chapter != nil {
		activity.ChapterIndex = chapter.Index
		activity.ChapterTitle = chapterDisplayTitle(chapter)
	}
	task.Activity = activity
}

func setStatusActivity(task *store.Task, kind, text string) {
	task.Activity = store.TaskActivity{Kind: kind, Text: text}
}

type sourceRuntime struct {
	client  *netx.Client
	session *engine.Session
	persist func()
}

func (rt *sourceRuntime) close() {
	if rt != nil && rt.client != nil {
		rt.client.Close()
	}
}

func (m *Manager) openSourceRuntime(src *source.BookSource, settings config.Settings) (*sourceRuntime, error) {
	state, err := m.store.GetSourceState(src.BookSourceURL)
	if err != nil {
		return nil, err
	}
	jar := netx.NewJar()
	jar.Load(state.Cookies)
	maxBackoff := time.Duration(settings.MaxBackoffSec) * time.Second
	client, err := netx.NewClient(src.BookSourceURL, src.HeaderMap(), jar, netx.Config{
		Timeout: time.Duration(settings.HTTPTimeoutSec) * time.Second, Proxy: settings.Proxy,
		MaxBytes: 16 << 20, SourceConcurrency: settings.SourceConcurrency,
		RetryMaxDelay: maxBackoff, RotateUA: settings.RotateUA, Limiter: m.limiter,
		// Download jobs own retries per chapter so request-level and chapter-level
		// retries do not multiply; explicit source `retry` options still apply.
		DefaultRetries: -1,
	})
	if err != nil {
		return nil, err
	}
	session := engine.NewSession(src, client, rule.New())
	session.SetVariable(state.Variable)
	session.SetSourceKV(state.SourceKV)
	rt := &sourceRuntime{client: client, session: session}
	rt.persist = func() {
		_ = m.store.SaveCookies(src.BookSourceURL, client.Jar().Records())
		_ = m.store.SaveVariable(src.BookSourceURL, session.Variable())
		_ = m.store.SaveSourceKV(src.BookSourceURL, session.SourceKV())
	}
	return rt, nil
}

func (m *Manager) chapterBackoff(settings config.Settings) retrypolicy.Backoff {
	base := time.Duration(settings.RequestIntervalMs) * time.Millisecond
	if base <= 0 {
		base = 300 * time.Millisecond
	}
	maxDelay := time.Duration(settings.MaxBackoffSec) * time.Second
	if maxDelay <= 0 {
		maxDelay = 30 * time.Second
	}
	return retrypolicy.Backoff{Base: base, Max: maxDelay, Jitter: 0.25}
}

func retryAfterFromError(err error) time.Duration {
	var httpErr *netx.HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.RetryAfter
	}
	return 0
}

// downloadChapters downloads pending/failed chapters sequentially. Completed
// chapters with valid cache files are skipped; corrupt cache files are removed
// and fetched again. Retryable failures are retried within the task using
// bounded exponential backoff; permanent/local failures fail immediately.
func (m *Manager) downloadChapters(ctx context.Context, task *store.Task, rt *sourceRuntime, settings config.Settings) error {
	if rt == nil || rt.session == nil {
		return errors.New("下载会话未初始化")
	}
	backoff := m.chapterBackoff(settings)
	maxRetries := settings.ChapterRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	attempts := maxRetries + 1
	for i := range task.Chapters {
		if err := ctx.Err(); err != nil {
			return err
		}
		chapter := &task.Chapters[i]
		cachePath := m.chapterCachePath(task.ID, chapter.Index)
		chapter.CacheFile = cachePath
		if chapter.Status == store.ChapterDone {
			if _, err := readCachedContent(cachePath); err == nil {
				continue
			}
			// Self-heal a missing or corrupted cache file instead of failing
			// export repeatedly on a stale "done" chapter.
			_ = os.Remove(cachePath)
			chapter.Status = store.ChapterPending
			chapter.Error = ""
			chapter.ErrorKind = ""
			chapter.Attempts = 0
		}
		if chapter.Status == store.ChapterFailed || chapter.Status == store.ChapterRunning {
			chapter.Status = store.ChapterPending
			chapter.Error = ""
			chapter.ErrorKind = ""
		}
		for attempt := 0; attempt < attempts; attempt++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			chapter.Status = store.ChapterRunning
			chapter.Error = ""
			chapter.Attempts = attempt + 1
			setChapterActivity(task, store.ActivityDownloading, chapter, fmt.Sprintf("正在下载《%s》", chapterDisplayTitle(chapter)))
			if err := m.store.UpdateTask(task); err != nil {
				return fmt.Errorf("更新章节状态失败: %w", err)
			}
			content, contentErr := rt.session.ChapterContent(ctx, task.Book, engine.Chapter{
				Index: chapter.Index, Title: chapter.Title, URL: chapter.URL,
			}, chapter.NextURL)
			if err := ctx.Err(); err != nil {
				return err
			}
			if contentErr == nil {
				if writeErr := writeCachedContent(cachePath, content); writeErr != nil {
					localErr := retrypolicy.WithKind(retrypolicy.KindLocal, fmt.Errorf("保存章节缓存失败: %w", writeErr))
					chapter.Status = store.ChapterFailed
					chapter.Error = truncate(localErr.Error(), 600)
					chapter.ErrorKind = string(retrypolicy.KindLocal)
					setStatusActivity(task, store.ActivityDownloading, fmt.Sprintf("《%s》缓存保存失败，已跳过", chapterDisplayTitle(chapter)))
					if err := m.store.UpdateTask(task); err != nil {
						return fmt.Errorf("保存章节失败状态失败: %w", err)
					}
					rt.persist()
					break
				}
				chapter.Status = store.ChapterDone
				chapter.Error = ""
				chapter.ErrorKind = ""
				if err := m.store.UpdateTask(task); err != nil {
					return fmt.Errorf("保存章节完成状态失败: %w", err)
				}
				rt.persist()
				break
			}
			kind := retrypolicy.Classify(contentErr)
			chapter.ErrorKind = string(kind)
			if !retrypolicy.Retryable(kind) || attempt == attempts-1 {
				chapter.Status = store.ChapterFailed
				chapter.Error = truncate(contentErr.Error(), 600)
				setStatusActivity(task, store.ActivityDownloading, fmt.Sprintf("《%s》下载失败，已跳过", chapterDisplayTitle(chapter)))
				if err := m.store.UpdateTask(task); err != nil {
					return fmt.Errorf("保存章节失败状态失败: %w", err)
				}
				rt.persist()
				break
			}
			delay := backoff.Delay(attempt, retryAfterFromError(contentErr))
			chapter.Status = store.ChapterRunning
			retryMessage := fmt.Sprintf("第 %d/%d 次重试等待中（%s）: %s",
				attempt+1, maxRetries, kind.Label(), contentErr.Error())
			chapter.Error = truncate(retryMessage, 600)
			setChapterActivity(task, store.ActivityRetrying, chapter, truncate(retryMessage, 600))
			if err := m.store.UpdateTask(task); err != nil {
				return fmt.Errorf("保存重试状态失败: %w", err)
			}
			rt.persist()
			if err := retrypolicy.Sleep(ctx, delay); err != nil {
				return err
			}
		}
	}
	return nil
}

// execute downloads missing chapters, writes caches, and exports the requested
// formats. Normal failures are recorded on the task and return nil; a
// non-nil return means the worker itself could not finalize the task.
func (m *Manager) execute(ctx context.Context, task *store.Task, settings config.Settings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var src source.BookSource
	if err := json.Unmarshal(task.SourceJSON, &src); err != nil {
		failTask(m.store, task, "冻结的书源数据损坏: "+err.Error())
		return nil
	}
	if capability := source.AnalyzeCapability(&src); capability.Level == source.SupportUnsupported {
		failTask(m.store, task, "书源不受支持: "+strings.Join(capability.Reasons, "；"))
		return nil
	}
	rt, err := m.openSourceRuntime(&src, settings)
	if err != nil {
		failTask(m.store, task, "初始化网络客户端失败: "+err.Error())
		return nil
	}
	defer func() {
		if rt != nil {
			rt.persist()
			rt.close()
		}
	}()

	for {
		if err := m.downloadChapters(ctx, task, rt, settings); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if task.AllChaptersDone() {
			break
		}
		if !m.shouldTrySourceFallback(task, settings) {
			break
		}
		setStatusActivity(task, store.ActivityFallback, "正在搜索可用的替代书源…")
		if err := m.store.UpdateTask(task); err != nil {
			return fmt.Errorf("保存换源状态失败: %w", err)
		}
		old := rt
		old.persist()
		old.close()
		rt = nil
		newRT, switched, err := m.switchToAlternativeSource(ctx, task, settings)
		if err != nil {
			return err
		}
		if !switched {
			break
		}
		rt = newRT
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !task.AllChaptersDone() {
		summary := fmt.Sprintf("%d 章下载失败，可重试失败章节", task.FailedChapters())
		if switches := switchesUsed(task); switches > 0 {
			summary += fmt.Sprintf("（已自动尝试 %d 个替代书源）", switches)
		}
		failTask(m.store, task, summary)
		return nil
	}
	if rt == nil {
		return errors.New("下载会话意外丢失")
	}
	return m.exportTask(ctx, task, settings, rt.session)
}

func (m *Manager) exportTask(ctx context.Context, task *store.Task, settings config.Settings, session *engine.Session) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !task.Formats.Any() {
		failTask(m.store, task, "没有选择导出格式")
		return nil
	}
	items, err := loadChapterTexts(task)
	if err != nil {
		failTask(m.store, task, "读取章节缓存失败: "+err.Error())
		return nil
	}
	setStatusActivity(task, store.ActivityExporting, "正在导出 TXT/EPUB…")
	if err := m.store.UpdateTask(task); err != nil {
		return fmt.Errorf("保存导出状态失败: %w", err)
	}

	exportOptions := resolveExportOptions(task, settings)
	var exportErrors []string
	var warnings []string
	if task.Warnings != nil {
		warnings = append(warnings, task.Warnings...)
	}
	task.Warnings = nil
	if task.Formats.TXT {
		task.OutputTXT = ""
		report, exportErr := export.WriteTXT(exportOptions.OutputDir, task.Book, items, export.TXTOptions{BOM: exportOptions.TXTBOM})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if exportErr != nil {
			exportErrors = append(exportErrors, "TXT 导出失败: "+exportErr.Error())
		} else {
			task.OutputTXT = report.Path
		}
	}
	if task.Formats.EPUB {
		task.OutputEPUB = ""
		maxImageBytes := int64(exportOptions.ImageMaxMiB) << 20
		opts := export.EPUBOptions{
			LoadAsset: func(loadCtx context.Context, rawURL, referer string) (*netx.Response, error) {
				return session.FetchAsset(loadCtx, rawURL, referer)
			},
			DisableImages:      !exportOptions.EmbedImages,
			DisableCover:       !exportOptions.EmbedCover,
			MaxImageBytes:      maxImageBytes,
			MaxTotalImageBytes: maxImageBytes * 16,
		}
		report, exportErr := export.WriteEPUB(ctx, exportOptions.OutputDir, task.Book, items, opts)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if exportErr != nil {
			exportErrors = append(exportErrors, "EPUB 导出失败: "+exportErr.Error())
		} else {
			task.OutputEPUB = report.Path
			warnings = append(warnings, report.Warnings...)
		}
	}
	if len(exportErrors) > 0 {
		task.Warnings = warnings
		failTask(m.store, task, strings.Join(exportErrors, "；"))
		return nil
	}
	task.Warnings = warnings
	task.Status = store.TaskDone
	task.Error = ""
	task.Activity = store.TaskActivity{}
	if err := m.store.UpdateTask(task); err != nil {
		return fmt.Errorf("保存完成状态失败: %w", err)
	}
	return nil
}

// resolveExportOptions prefers the options frozen when the task was
// confirmed. Tasks created by older versions have none and fall back to the
// worker's settings.
func resolveExportOptions(task *store.Task, settings config.Settings) store.ExportOptions {
	options := store.ExportOptions{
		OutputDir: settings.OutputDir, TXTBOM: settings.TXTBOM,
		EmbedImages: settings.EmbedImages, EmbedCover: settings.EmbedCover, ImageMaxMiB: settings.ImageMaxMiB,
	}
	if task.ExportOptions != nil {
		options = *task.ExportOptions
	}
	if strings.TrimSpace(options.OutputDir) == "" {
		options.OutputDir = settings.OutputDir
	}
	if options.ImageMaxMiB <= 0 {
		options.ImageMaxMiB = settings.ImageMaxMiB
		if options.ImageMaxMiB <= 0 {
			options.ImageMaxMiB = 8
		}
	}
	return options
}

func loadChapterTexts(task *store.Task) ([]export.ChapterText, error) {
	items := make([]export.ChapterText, 0, len(task.Chapters))
	for _, chapter := range task.Chapters {
		content, err := readCachedContent(chapter.CacheFile)
		if err != nil {
			return nil, fmt.Errorf("《%s》: %w", chapter.Title, err)
		}
		items = append(items, export.ChapterText{
			Chapter: engine.Chapter{Index: chapter.Index, Title: chapter.Title, URL: chapter.URL},
			Content: content,
		})
	}
	return items, nil
}
