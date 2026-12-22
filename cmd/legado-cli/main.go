package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"legado-tui/internal/catalog"
	"legado-tui/internal/config"
	"legado-tui/internal/engine"
	"legado-tui/internal/export"
	"legado-tui/internal/netx"
	"legado-tui/internal/retrypolicy"
	"legado-tui/internal/source"
	"legado-tui/internal/sourceclient"
	"legado-tui/internal/sourcefetch"
	"legado-tui/internal/store"
)

// version is stamped at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func usage() {
	fmt.Fprintln(os.Stderr, `legado-cli — Legado 书源命令行工具（与 TUI 共用引擎）

用法:
  legado-cli sources  [--source-dir DIR]
  legado-cli import   本地文件|http(s)链接|-  [更多...] [--source-dir DIR] [--dry-run]
  legado-cli search   --key 关键词 [--source 名称或URL] [--source-dir DIR]
  legado-cli download --source 名称或URL --book 详情页URL [--out 目录] [--format txt,epub]
                      [--chapters all|1-5,8] [--bom] [--no-images] [--no-cover] [--source-dir DIR]
  legado-cli version

import 可以从本地文件、http(s) 链接或标准输入（-）导入书源；网络导入会使用
配置文件里的代理和超时设置。

不传 --source-dir 时读取可执行文件旁的 source 目录（与 TUI 一致）。`)
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}
	switch args[0] {
	case "sources":
		return runSources(args[1:])
	case "import":
		return runImport(args[1:])
	case "search":
		return runSearch(args[1:])
	case "download":
		return runDownload(args[1:])
	case "help", "-h", "--help":
		usage()
		return 0
	case "version", "-version", "--version":
		fmt.Println("legado-cli", version)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n", args[0])
		usage()
		return 2
	}
}

type env struct {
	paths    config.Paths
	settings config.Settings
	store    *store.Store
	catalog  *catalog.Catalog
	limiter  *netx.Limiter
}

func openEnv(sourceOverride string) (*env, error) {
	paths, err := config.DefaultPaths()
	if err != nil {
		return nil, err
	}
	settings, err := config.Load(paths)
	if err != nil {
		fmt.Fprintln(os.Stderr, "配置文件读取失败，使用默认设置:", err)
	}
	sourceDir, err := source.ResolveDir(sourceOverride)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(paths.DBFile)
	if err != nil {
		return nil, err
	}
	cat, err := catalog.Load(st, sourceDir)
	if err != nil {
		st.Close()
		return nil, err
	}
	return &env{paths: paths, settings: settings, store: st, catalog: cat, limiter: sourceclient.NewLimiter(settings)}, nil
}

func (e *env) close() { _ = e.store.Close() }

func selectSource(cat *catalog.Catalog, identifier string) (catalog.Entry, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return catalog.Entry{}, fmt.Errorf("必须用 --source 指定书源名称或 URL")
	}
	var matches []catalog.Entry
	for _, entry := range cat.Entries {
		if entry.Source.BookSourceURL == identifier {
			return entry, nil
		}
		if strings.EqualFold(entry.Source.BookSourceName, identifier) {
			matches = append(matches, entry)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return catalog.Entry{}, fmt.Errorf("有 %d 个同名书源《%s》，请改用完整 bookSourceUrl", len(matches), identifier)
	}
	for _, entry := range cat.Entries {
		if strings.Contains(strings.ToLower(entry.Source.BookSourceName), strings.ToLower(identifier)) {
			matches = append(matches, entry)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return catalog.Entry{}, fmt.Errorf("名称 %q 匹配多个书源，请写得更具体或使用 URL", identifier)
	}
	return catalog.Entry{}, fmt.Errorf("找不到书源 %q（先运行 legado-cli sources 查看）", identifier)
}

func runSources(args []string) int {
	fs := flag.NewFlagSet("sources", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	sourceDir := fs.String("source-dir", "", "书源目录")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	e, err := openEnv(*sourceDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer e.close()
	fmt.Printf("书源目录: %s\n", e.catalog.SourceDir)
	for _, entry := range e.catalog.Entries {
		state := "禁用"
		if entry.Enabled {
			state = "启用"
		}
		fmt.Printf("[%s] [%s] %s  —  %s  (%s)\n", state, entry.Capability.Level, entry.Source.BookSourceName, entry.OriginLabel(), entry.Source.BookSourceURL)
		for _, reason := range entry.Capability.Reasons {
			fmt.Printf("    %s\n", reason)
		}
	}
	for _, issue := range e.catalog.Issues {
		fmt.Fprintf(os.Stderr, "问题: %s\n", issue.Message)
	}
	return 0
}

func runImport(args []string) int {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	sourceDir := fs.String("source-dir", "", "书源目录")
	dryRun := fs.Bool("dry-run", false, "只解析并显示结果，不写入数据库")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	targets := fs.Args()
	if len(targets) == 0 {
		fmt.Fprintln(os.Stderr, "错误: 必须提供本地路径、http(s) 链接，或用 - 从标准输入读取")
		return 2
	}
	e, err := openEnv(*sourceDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer e.close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	savedURLs := make([]string, 0)
	totalSaved, totalSkipped, failures := 0, 0, 0
	for _, target := range targets {
		if ctx.Err() != nil {
			fmt.Fprintln(os.Stderr, "已中断")
			return 1
		}
		label := target
		if strings.TrimSpace(target) == "-" {
			label = "标准输入"
		}
		fmt.Printf("导入: %s\n", label)
		result, err := readImportTarget(ctx, target, e.settings)
		if err != nil {
			fmt.Fprintln(os.Stderr, "  失败:", err)
			failures++
			continue
		}
		if result.FromNetwork {
			fmt.Printf("  下载: %s (%s)\n", result.Origin, sourcefetch.SizeText(result.Bytes))
		}
		parsed, issues := source.ParseDocument(result.Data)
		saved := 0
		for _, item := range parsed {
			if !*dryRun {
				if err := e.store.SaveManualSource(item.Raw, item.Source); err != nil {
					fmt.Fprintln(os.Stderr, "  保存失败:", err)
					failures++
					break
				}
				savedURLs = append(savedURLs, item.Source.BookSourceURL)
			}
			saved++
			fmt.Printf("  + %s  (%s)\n", item.Source.BookSourceName, item.Source.BookSourceURL)
		}
		if len(issues) > 0 {
			fmt.Fprintf(os.Stderr, "  跳过 %d 条:\n", len(issues))
			for _, issue := range issues {
				fmt.Fprintln(os.Stderr, "    -", importIssueText(issue))
			}
		}
		totalSaved += saved
		totalSkipped += len(issues)
		if saved == 0 {
			failures++
			fmt.Fprintln(os.Stderr, "  没有可导入的文本书源")
		} else if *dryRun {
			fmt.Printf("  可导入 %d 条（--dry-run，未保存）\n", saved)
		} else {
			fmt.Printf("  成功导入 %d 条\n", saved)
		}
	}

	if !*dryRun && len(savedURLs) > 0 {
		cat, err := catalog.Load(e.store, e.catalog.SourceDir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "提示: 刷新书源列表失败:", err)
		} else {
			for _, url := range savedURLs {
				entry, ok := cat.Find(url)
				if ok && !entry.Manual {
					fmt.Printf("注意: %s 已被 source 目录里的定义覆盖，目录版本优先\n", url)
				} else if !ok {
					fmt.Printf("注意: %s 没有出现在书源列表中（可能与其他书源冲突）\n", url)
				}
			}
		}
	}
	fmt.Printf("合计: 导入 %d 条，跳过 %d 条，失败 %d 项\n", totalSaved, totalSkipped, failures)
	if failures > 0 || totalSaved == 0 {
		return 1
	}
	return 0
}

func readImportTarget(ctx context.Context, target string, settings config.Settings) (*sourcefetch.Result, error) {
	if strings.TrimSpace(target) == "-" {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, sourcefetch.DefaultMaxBytes+1))
		if err != nil {
			return nil, fmt.Errorf("读取标准输入失败: %w", err)
		}
		if int64(len(data)) > sourcefetch.DefaultMaxBytes {
			return nil, fmt.Errorf("标准输入超过 %d MiB 限制", sourcefetch.DefaultMaxBytes>>20)
		}
		if len(data) == 0 {
			return nil, errors.New("标准输入为空")
		}
		return &sourcefetch.Result{Data: data, Requested: "-", Origin: "标准输入", Bytes: len(data)}, nil
	}
	return sourcefetch.Load(ctx, target, sourcefetch.Options{
		Timeout: time.Duration(settings.HTTPTimeoutSec) * time.Second,
		Proxy:   settings.Proxy,
	})
}

func importIssueText(issue source.Issue) string {
	prefix := ""
	if issue.Index >= 0 {
		prefix = fmt.Sprintf("[%d] ", issue.Index)
	}
	if issue.URL != "" {
		prefix += issue.URL + " "
	}
	if issue.Kind != "" {
		prefix += "[" + issue.Kind + "] "
	}
	return prefix + issue.Message
}

func runSearch(args []string) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	sourceDir := fs.String("source-dir", "", "书源目录")
	key := fs.String("key", "", "搜索关键词")
	sourceID := fs.String("source", "", "书源名称或 URL（不填则搜索所有已启用书源）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*key) == "" {
		fmt.Fprintln(os.Stderr, "错误: 必须提供 --key")
		return 2
	}
	e, err := openEnv(*sourceDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer e.close()

	var entries []catalog.Entry
	if *sourceID != "" {
		entry, err := selectSource(e.catalog, *sourceID)
		if err != nil {
			fmt.Fprintln(os.Stderr, "错误:", err)
			return 1
		}
		entries = []catalog.Entry{entry}
	} else {
		entries = e.catalog.Searchable()
	}
	if len(entries) == 0 {
		fmt.Fprintln(os.Stderr, "没有可搜索的书源")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	found, failed := 0, 0
	for _, entry := range entries {
		if !entry.Enabled {
			fmt.Fprintf(os.Stderr, "[跳过] %s 已禁用\n", entry.Source.BookSourceName)
			continue
		}
		bundle, err := sourceclient.Open(entry.Source, e.store, e.settings, e.limiter)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[失败] %s: %v\n", entry.Source.BookSourceName, err)
			failed++
			continue
		}
		books, searchErr := bundle.Session.Search(ctx, *key)
		bundle.Persist()
		bundle.Close()
		if searchErr != nil {
			fmt.Fprintf(os.Stderr, "[失败] %s: %v\n", entry.Source.BookSourceName, searchErr)
			failed++
			continue
		}
		fmt.Printf("== %s：%d 条 ==\n", entry.Source.BookSourceName, len(books))
		for _, book := range books {
			fmt.Printf("%s\t%s\t%s\n", book.Name, book.Author, book.BookURL)
			found++
		}
	}
	if found == 0 && failed > 0 {
		return 1
	}
	return 0
}

func runDownload(args []string) int {
	fs := flag.NewFlagSet("download", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	sourceDir := fs.String("source-dir", "", "书源目录")
	sourceID := fs.String("source", "", "书源名称或 URL")
	bookURL := fs.String("book", "", "书籍详情页 URL（可由 search 获得）")
	outDir := fs.String("out", "", "输出目录（默认使用配置）")
	formatList := fs.String("format", "txt,epub", "导出格式：txt、epub，逗号分隔")
	chapterSpec := fs.String("chapters", "all", "章节：all 或逗号分隔的序号/区间，如 1-5,8")
	bom := fs.Bool("bom", false, "TXT 写入 UTF-8 BOM")
	noImages := fs.Bool("no-images", false, "EPUB 不嵌入正文图片")
	noCover := fs.Bool("no-cover", false, "EPUB 不嵌入封面")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*sourceID) == "" || strings.TrimSpace(*bookURL) == "" {
		fmt.Fprintln(os.Stderr, "错误: 必须提供 --source 与 --book")
		return 2
	}
	formats := store.Formats{}
	for _, part := range strings.Split(strings.ToLower(*formatList), ",") {
		switch strings.TrimSpace(part) {
		case "txt":
			formats.TXT = true
		case "epub":
			formats.EPUB = true
		case "":
		default:
			fmt.Fprintf(os.Stderr, "错误: 未知格式 %q\n", part)
			return 2
		}
	}
	if !formats.Any() {
		fmt.Fprintln(os.Stderr, "错误: 至少选择 txt 或 epub")
		return 2
	}
	e, err := openEnv(*sourceDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer e.close()
	entry, err := selectSource(e.catalog, *sourceID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	if entry.Capability.Level == source.SupportUnsupported {
		fmt.Fprintln(os.Stderr, "错误: 书源不受支持:", strings.Join(entry.Capability.Reasons, "；"))
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	bundle, err := sourceclient.OpenWithOptions(entry.Source, e.store, e.settings, e.limiter, sourceclient.OpenOptions{DisableDefaultRetries: true})
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer bundle.Close()
	defer bundle.Persist()

	fmt.Fprintf(os.Stderr, "读取详情: %s\n", *bookURL)
	seed := engine.Book{BookURL: *bookURL, SourceURL: entry.Source.BookSourceURL, SourceName: entry.Source.BookSourceName}
	book, body, bodyURL, err := bundle.Session.BookInfo(ctx, seed, "", "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "详情失败:", err)
		return 1
	}
	chapters, err := bundle.Session.TOC(ctx, &book, body, bodyURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "目录失败:", err)
		return 1
	}
	selected, err := selectChapters(chapters, *chapterSpec)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		fmt.Fprintf(os.Stderr, "可用章节序号: 1-%d（卷标题已自动跳过）\n", len(chapters))
		return 2
	}
	fmt.Fprintf(os.Stderr, "《%s》— %s：共 %d 章，选择下载 %d 章\n", book.Name, book.Author, len(chapters), len(selected))

	var items []export.ChapterText
	var failures []string
	chapterBackoff := cliChapterBackoff(e.settings)
	chapterRetries := e.settings.ChapterRetries
	if chapterRetries < 0 {
		chapterRetries = 0
	}
	for n, chapter := range selected {
		if ctx.Err() != nil {
			fmt.Fprintln(os.Stderr, "已中断")
			return 1
		}
		nextURL := nextChapterURL(chapters, chapter.Index)
		fmt.Fprintf(os.Stderr, "[%d/%d] %s\n", n+1, len(selected), chapter.Title)
		var content engine.Content
		var contentErr error
		for attempt := 0; attempt <= chapterRetries; attempt++ {
			if ctx.Err() != nil {
				fmt.Fprintln(os.Stderr, "已中断")
				return 1
			}
			content, contentErr = bundle.Session.ChapterContent(ctx, book, chapter, nextURL)
			bundle.Persist()
			if contentErr == nil {
				break
			}
			kind := retrypolicy.Classify(contentErr)
			if !retrypolicy.Retryable(kind) || attempt == chapterRetries {
				break
			}
			delay := chapterBackoff.Delay(attempt, cliRetryAfter(contentErr))
			fmt.Fprintf(os.Stderr, "  重试 %d/%d（%s），等待 %s…\n", attempt+1, chapterRetries, kind.Label(), delay.Round(time.Millisecond))
			if sleepErr := retrypolicy.Sleep(ctx, delay); sleepErr != nil {
				fmt.Fprintln(os.Stderr, "已中断")
				return 1
			}
		}
		if contentErr != nil {
			fmt.Fprintf(os.Stderr, "  失败: %v\n", contentErr)
			failures = append(failures, fmt.Sprintf("《%s》: %v", chapter.Title, contentErr))
			continue
		}
		items = append(items, export.ChapterText{Chapter: chapter, Content: content})
	}
	if len(failures) > 0 {
		fmt.Fprintf(os.Stderr, "有 %d 章失败，不生成不完整的成书:\n", len(failures))
		for _, failure := range failures {
			fmt.Fprintln(os.Stderr, "  "+failure)
		}
		return 1
	}
	outputDir := *outDir
	if strings.TrimSpace(outputDir) == "" {
		outputDir = e.settings.OutputDir
	}
	if formats.TXT {
		report, err := export.WriteTXT(outputDir, book, items, export.TXTOptions{BOM: *bom})
		if err != nil {
			fmt.Fprintln(os.Stderr, "TXT 导出失败:", err)
			return 1
		}
		fmt.Printf("TXT: %s (%d bytes)\n", report.Path, report.Bytes)
	}
	if formats.EPUB {
		maxImageBytes := int64(e.settings.ImageMaxMiB) << 20
		opts := export.EPUBOptions{
			LoadAsset: func(loadCtx context.Context, rawURL, referer string) (*netx.Response, error) {
				return bundle.Session.FetchAsset(loadCtx, rawURL, referer)
			},
			DisableImages: *noImages, DisableCover: *noCover,
			MaxImageBytes: maxImageBytes, MaxTotalImageBytes: maxImageBytes * 16,
		}
		report, err := export.WriteEPUB(ctx, outputDir, book, items, opts)
		if err != nil {
			fmt.Fprintln(os.Stderr, "EPUB 导出失败:", err)
			return 1
		}
		fmt.Printf("EPUB: %s (%d bytes, 图片 %d 张)\n", report.Path, report.Bytes, report.ImagesEmbedded)
		for _, warning := range report.Warnings {
			fmt.Fprintln(os.Stderr, "警告:", warning)
		}
	}
	return 0
}

func cliChapterBackoff(settings config.Settings) retrypolicy.Backoff {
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

func cliRetryAfter(err error) time.Duration {
	var httpErr *netx.HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.RetryAfter
	}
	return 0
}

func selectChapters(chapters []engine.Chapter, spec string) ([]engine.Chapter, error) {
	spec = strings.TrimSpace(strings.ToLower(spec))
	chosen := map[int]bool{}
	if spec == "" || spec == "all" {
		for _, chapter := range chapters {
			if !chapter.IsVolume && chapter.URL != "" {
				chosen[chapter.Index] = true
			}
		}
	} else {
		for _, part := range strings.Split(spec, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			start, end := 0, 0
			if a, b, ok := strings.Cut(part, "-"); ok {
				left, err1 := strconv.Atoi(strings.TrimSpace(a))
				right, err2 := strconv.Atoi(strings.TrimSpace(b))
				if err1 != nil || err2 != nil || left > right {
					return nil, fmt.Errorf("章节区间 %q 无效", part)
				}
				start, end = left, right
			} else {
				value, err := strconv.Atoi(part)
				if err != nil {
					return nil, fmt.Errorf("章节序号 %q 无效", part)
				}
				start, end = value, value
			}
			if start < 1 || end > len(chapters) {
				return nil, fmt.Errorf("章节序号 %q 超出 1-%d", part, len(chapters))
			}
			for number := start; number <= end; number++ {
				chapter := chapters[number-1]
				if chapter.IsVolume || chapter.URL == "" {
					continue
				}
				chosen[chapter.Index] = true
			}
		}
	}
	var out []engine.Chapter
	for _, chapter := range chapters {
		if chosen[chapter.Index] {
			out = append(out, chapter)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没有选中可下载的章节")
	}
	return out, nil
}

func nextChapterURL(chapters []engine.Chapter, index int) string {
	for i := range chapters {
		if chapters[i].Index != index {
			continue
		}
		for j := i + 1; j < len(chapters); j++ {
			if !chapters[j].IsVolume && chapters[j].URL != "" {
				return chapters[j].URL
			}
		}
		break
	}
	return ""
}
