package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"legado-tui/internal/catalog"
	"legado-tui/internal/config"
	"legado-tui/internal/netx"
	"legado-tui/internal/source"
	"legado-tui/internal/sourceclient"
	"legado-tui/internal/store"
)

// sourceTestKeyword is searched on every source during a health check. A
// popular title is used so a working source usually returns something; an
// empty result is reported but never treated as a deletion reason.
const sourceTestKeyword = "剑来"

// sourceTestConcurrency bounds how many sources are contacted at once.
const sourceTestConcurrency = 6

type sourceTestVerdict int

const (
	sourceTestOK sourceTestVerdict = iota
	sourceTestNoResults
	sourceTestFailed
	sourceTestIncompatible
)

func (v sourceTestVerdict) label() string {
	switch v {
	case sourceTestOK:
		return "可用"
	case sourceTestNoResults:
		return "无结果"
	case sourceTestFailed:
		return "请求失败"
	case sourceTestIncompatible:
		return "不兼容"
	}
	return "未知"
}

type sourceTestResult struct {
	URL      string
	Name     string
	Manual   bool
	Verdict  sourceTestVerdict
	Reason   string
	Books    int
	Duration time.Duration
}

type sourceCheckResult struct {
	Books    int
	Duration time.Duration
	Err      error
}

// sourceCheckFunc lets tests replace the real network probe.
type sourceCheckFunc func(context.Context, *source.BookSource, *store.Store, config.Settings) sourceCheckResult

type sourceTestMsg struct {
	gen    int
	result sourceTestResult
}

type sourceTestFinishedMsg struct {
	gen int
}

func defaultSourceCheck(ctx context.Context, src *source.BookSource, st *store.Store, settings config.Settings) sourceCheckResult {
	return defaultSourceCheckWithLimiter(ctx, src, st, settings, nil)
}

func defaultSourceCheckWithLimiter(ctx context.Context, src *source.BookSource, st *store.Store, settings config.Settings, limiter *netx.Limiter) sourceCheckResult {
	bundle, err := sourceclient.Open(src, st, settings, limiter)
	if err != nil {
		return sourceCheckResult{Err: err}
	}
	defer bundle.Close()
	start := time.Now()
	books, err := bundle.Session.Search(ctx, sourceTestKeyword)
	bundle.Persist()
	return sourceCheckResult{Books: len(books), Duration: time.Since(start), Err: err}
}

func sourceTestTimeout(settings config.Settings) time.Duration {
	timeout := time.Duration(settings.HTTPTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	// Give the engine a little room to classify the request timeout itself
	// instead of surfacing a bare context cancellation.
	return timeout + 5*time.Second
}

func (a *App) confirmSourceTest() {
	s := &a.sources
	if s.testing {
		a.setNotice("", "书源测试正在进行中，等结果出来再说")
		return
	}
	if a.catalog == nil || len(a.catalog.Entries) == 0 {
		a.setNotice("warn", "没有可测试的书源")
		return
	}
	count := len(a.catalog.Entries)
	a.openDangerConfirmOverlay("testSources", "测试书源", []string{
		fmt.Sprintf("测试全部 %d 条书源，搜索关键词“%s”。", count, sourceTestKeyword),
		"不兼容（需要 Cookie、webView、mainJs 等）和请求失败的书源会被删除。",
		"source 目录里的 JSON 文件会被改写；手动导入的书源会从本机数据库删除。",
		"搜索无结果的源会保留，只在结果里提示。",
	}, "", 0, false)
}

func (a *App) startSourceTest() tea.Cmd {
	s := &a.sources
	if s.testing || a.catalog == nil || len(a.catalog.Entries) == 0 {
		return nil
	}
	entries := append([]catalog.Entry(nil), a.catalog.Entries...)
	s.testGen++
	s.testing = true
	s.testTotal = len(entries)
	s.testDone = 0
	s.testResults = nil
	ch := make(chan sourceTestMsg, len(entries)+1)
	s.testCh = ch
	ctx, cancel := context.WithCancel(context.Background())
	s.testCancel = cancel
	a.setNotice("", fmt.Sprintf("正在测试 %d 条书源，关键词“%s”…", len(entries), sourceTestKeyword))
	check := a.checkSource
	if check == nil {
		check = defaultSourceCheck
	}
	return startSourceTestsCmd(ctx, s.testGen, entries, a.st, a.savedSettings, check, ch)
}

func (a *App) cancelSourceTest() {
	s := &a.sources
	if !s.testing {
		return
	}
	if s.testCancel != nil {
		s.testCancel()
		s.testCancel = nil
	}
	s.testing = false
	s.testGen++
	s.testCh = nil
	a.setNotice("warn", "已停止测试书源，没有删除任何书源")
}

func startSourceTestsCmd(ctx context.Context, gen int, entries []catalog.Entry, st *store.Store, settings config.Settings, check sourceCheckFunc, ch chan sourceTestMsg) tea.Cmd {
	go func() {
		defer close(ch)
		sem := make(chan struct{}, sourceTestConcurrency)
		var wg sync.WaitGroup
		for _, entry := range entries {
			entry := entry
			if entry.Capability.Level == source.SupportUnsupported {
				ch <- sourceTestMsg{gen: gen, result: sourceTestResult{
					URL: entry.Source.BookSourceURL, Name: entry.Source.BookSourceName,
					Manual: entry.Manual, Verdict: sourceTestIncompatible,
					Reason: strings.Join(entry.Capability.Reasons, "；"),
				}}
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				reqCtx, cancel := context.WithTimeout(ctx, sourceTestTimeout(settings))
				defer cancel()
				res := check(reqCtx, entry.Source, st, settings)
				result := sourceTestResult{
					URL: entry.Source.BookSourceURL, Name: entry.Source.BookSourceName,
					Manual: entry.Manual, Books: res.Books, Duration: res.Duration,
				}
				switch {
				case res.Err != nil:
					result.Verdict = sourceTestFailed
					result.Reason = res.Err.Error()
				case res.Books == 0:
					result.Verdict = sourceTestNoResults
					result.Reason = "搜索无结果（已保留）"
				default:
					result.Verdict = sourceTestOK
					result.Reason = fmt.Sprintf("搜索到 %d 本", res.Books)
				}
				ch <- sourceTestMsg{gen: gen, result: result}
			}()
		}
		wg.Wait()
	}()
	return waitSourceTestCmd(ch, gen)
}

func waitSourceTestCmd(ch <-chan sourceTestMsg, gen int) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return sourceTestFinishedMsg{gen: gen}
		}
		return msg
	}
}

func (a *App) onSourceTestMsg(msg sourceTestMsg) tea.Cmd {
	s := &a.sources
	if !s.testing || msg.gen != s.testGen {
		return nil
	}
	s.testDone++
	s.testResults = append(s.testResults, msg.result)
	a.setNotice("", fmt.Sprintf("正在测试书源 %d/%d…", s.testDone, s.testTotal))
	return waitSourceTestCmd(s.testCh, s.testGen)
}

func (a *App) onSourceTestFinished(msg sourceTestFinishedMsg) tea.Cmd {
	s := &a.sources
	if !s.testing || msg.gen != s.testGen {
		return nil
	}
	s.testing = false
	s.testCh = nil
	if s.testCancel != nil {
		s.testCancel()
		s.testCancel = nil
	}
	results := append([]sourceTestResult(nil), s.testResults...)
	intended := map[string]bool{}
	for _, result := range results {
		if result.Verdict == sourceTestFailed || result.Verdict == sourceTestIncompatible {
			intended[result.URL] = true
		}
	}

	var report source.RemoveReport
	var removeErr error
	if len(intended) > 0 {
		report, removeErr = source.RemoveFromDir(a.sourceDir, intended)
		for url := range intended {
			if err := a.st.DeleteManualSource(url); err != nil && removeErr == nil {
				removeErr = err
			}
		}
	}
	removed := intended
	if err := a.reloadCatalog(); err != nil {
		removeErr = fmt.Errorf("刷新书源列表失败: %w", err)
	} else {
		s.sync(a.catalog)
		// Only count sources that actually disappeared; a broken file can make
		// a rewrite fail even though the test marked the source as bad.
		removed = map[string]bool{}
		for url := range intended {
			if _, ok := a.catalog.Find(url); !ok {
				removed[url] = true
			}
		}
	}

	a.openDetailOverlay("sourceTestResult", "测试书源结果", a.sourceTestLines(results, removed, report, removeErr))
	switch {
	case removeErr != nil:
		a.setNotice("err", "书源测试完成，但删除时出错: "+removeErr.Error())
	case len(removed) > 0:
		a.setNotice("ok", fmt.Sprintf("已测试 %d 条书源，删除 %d 条不可用/不兼容的书源", len(results), len(removed)))
	default:
		a.setNotice("ok", fmt.Sprintf("已测试 %d 条书源，没有需要删除的书源", len(results)))
	}
	return nil
}

func (a *App) sourceTestLines(results []sourceTestResult, removed map[string]bool, report source.RemoveReport, removeErr error) []string {
	okCount, emptyCount, incompatibleCount, failedCount := 0, 0, 0, 0
	for _, result := range results {
		switch result.Verdict {
		case sourceTestOK:
			okCount++
		case sourceTestNoResults:
			emptyCount++
		case sourceTestIncompatible:
			incompatibleCount++
		case sourceTestFailed:
			failedCount++
		}
	}
	lines := []string{
		fmt.Sprintf("共测试 %d 条书源，搜索关键词“%s”。", len(results), sourceTestKeyword),
		"",
		fmt.Sprintf("可用 %d · 无结果 %d · 不兼容 %d · 请求失败 %d", okCount, emptyCount, incompatibleCount, failedCount),
		fmt.Sprintf("删除 %d 条；保留 %d 条。", len(removed), len(results)-len(removed)),
	}
	var removedResults, empty []sourceTestResult
	for _, result := range results {
		if removed[result.URL] {
			removedResults = append(removedResults, result)
		} else if result.Verdict == sourceTestNoResults {
			empty = append(empty, result)
		}
	}
	if len(removedResults) > 0 {
		lines = append(lines, "", "已删除：")
		for _, result := range removedResults {
			label := result.Name
			if strings.TrimSpace(label) == "" {
				label = result.URL
			}
			detail := "[" + result.Verdict.label() + "] " + label
			if result.Reason != "" {
				detail += " — " + result.Reason
			}
			lines = append(lines, wrapPrefixed("  - ", detail, 84)...)
		}
	}
	if len(empty) > 0 {
		lines = append(lines, "", "搜索无结果（已保留）：")
		for _, result := range empty {
			label := result.Name
			if strings.TrimSpace(label) == "" {
				label = result.URL
			}
			lines = append(lines, "  - "+label)
		}
	}
	if len(report.FilesChanged) > 0 || len(report.FilesDeleted) > 0 {
		lines = append(lines, "", fmt.Sprintf("source 目录：改写 %d 个文件，删除 %d 个文件。", len(report.FilesChanged), len(report.FilesDeleted)))
	}
	if len(report.Issues) > 0 {
		lines = append(lines, "", fmt.Sprintf("有 %d 个文件没能处理：", len(report.Issues)))
		for _, issue := range report.Issues {
			lines = append(lines, wrapPrefixed("  ! ", sourceIssueText(issue), 84)...)
		}
	}
	if removeErr != nil {
		lines = append(lines, "", "删除时出错: "+removeErr.Error())
	}
	lines = append(lines, "", "删除只影响书源定义，不会删除已经下载的书籍。")
	return lines
}
