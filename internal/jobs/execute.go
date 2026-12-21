package jobs

import (
	"context"
	"encoding/json"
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
	task.Status = store.TaskFailed
	task.Error = truncate(message, 800)
	_ = st.UpdateTask(task)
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
	state, err := m.store.GetSourceState(task.SourceURL)
	if err != nil {
		failTask(m.store, task, "读取书源状态失败: "+err.Error())
		return nil
	}
	jar := netx.NewJar()
	jar.Load(state.Cookies)
	client, err := netx.NewClient(src.BookSourceURL, src.HeaderMap(), jar, netx.Config{
		Timeout: time.Duration(settings.HTTPTimeoutSec) * time.Second, Proxy: settings.Proxy,
		MaxBytes: 16 << 20, SourceConcurrency: settings.SourceConcurrency,
	})
	if err != nil {
		failTask(m.store, task, "初始化网络客户端失败: "+err.Error())
		return nil
	}
	defer client.Close()
	session := engine.NewSession(&src, client, rule.New())
	session.SetVariable(state.Variable)
	session.SetSourceKV(state.SourceKV)
	persist := func() {
		_ = m.store.SaveCookies(task.SourceURL, client.Jar().Records())
		_ = m.store.SaveVariable(task.SourceURL, session.Variable())
		_ = m.store.SaveSourceKV(task.SourceURL, session.SourceKV())
	}
	defer persist()

	for i := range task.Chapters {
		if err := ctx.Err(); err != nil {
			return err
		}
		chapter := &task.Chapters[i]
		cachePath := m.chapterCachePath(task.ID, chapter.Index)
		chapter.CacheFile = cachePath
		if chapter.Status == store.ChapterDone {
			if _, statErr := os.Stat(cachePath); statErr == nil {
				continue
			}
			chapter.Status = store.ChapterPending
			chapter.Error = ""
		}
		if chapter.Status == store.ChapterFailed || chapter.Status == store.ChapterRunning {
			chapter.Status = store.ChapterPending
			chapter.Error = ""
		}
		chapter.Status = store.ChapterRunning
		chapter.Error = ""
		_ = m.store.UpdateTask(task)

		content, contentErr := session.ChapterContent(ctx, task.Book, engine.Chapter{
			Index: chapter.Index, Title: chapter.Title, URL: chapter.URL,
		}, chapter.NextURL)
		if err := ctx.Err(); err != nil {
			return err
		}
		if contentErr != nil {
			chapter.Status = store.ChapterFailed
			chapter.Error = truncate(contentErr.Error(), 600)
			_ = m.store.UpdateTask(task)
			persist()
			continue
		}
		if err := writeCachedContent(cachePath, content); err != nil {
			chapter.Status = store.ChapterFailed
			chapter.Error = truncate("保存章节缓存失败: "+err.Error(), 600)
			_ = m.store.UpdateTask(task)
			continue
		}
		chapter.Status = store.ChapterDone
		chapter.Error = ""
		_ = m.store.UpdateTask(task)
		persist()
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if !task.AllChaptersDone() {
		failTask(m.store, task, fmt.Sprintf("%d 章下载失败，可重试失败章节", task.FailedChapters()))
		return nil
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

	exportOptions := resolveExportOptions(task, settings)
	var exportErrors []string
	var warnings []string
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
	persist()
	if len(exportErrors) > 0 {
		task.Warnings = warnings
		failTask(m.store, task, strings.Join(exportErrors, "；"))
		return nil
	}
	task.Warnings = warnings
	task.Status = store.TaskDone
	task.Error = ""
	_ = m.store.UpdateTask(task)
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
