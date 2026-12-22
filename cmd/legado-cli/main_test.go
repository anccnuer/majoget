package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"legado-tui/internal/config"
	"legado-tui/internal/source"
)

func testSettings() config.Settings {
	return config.Settings{HTTPTimeoutSec: 5}
}

func TestReadImportTargetFromHTTPAndFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"bookSourceUrl":"https://net.test","bookSourceName":"网络源"}]`))
	}))
	defer server.Close()

	result, err := readImportTarget(context.Background(), server.URL, testSettings())
	if err != nil {
		t.Fatal(err)
	}
	if !result.FromNetwork || result.Origin != server.URL || !strings.Contains(string(result.Data), "网络源") {
		t.Fatalf("network result = %+v", result)
	}

	path := filepath.Join(t.TempDir(), "sources.json")
	if err := os.WriteFile(path, []byte(`{"bookSourceUrl":"https://file.test","bookSourceName":"文件源"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	local, err := readImportTarget(context.Background(), path, testSettings())
	if err != nil {
		t.Fatal(err)
	}
	if local.FromNetwork || local.Origin != path || !strings.Contains(string(local.Data), "文件源") {
		t.Fatalf("local result = %+v", local)
	}

	if _, err := readImportTarget(context.Background(), filepath.Join(t.TempDir(), "missing.json"), testSettings()); err == nil {
		t.Fatal("missing file should fail")
	}
}

func TestReadImportTargetFromStdin(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() {
		os.Stdin = old
		_ = reader.Close()
	})
	content := `{"bookSourceUrl":"https://stdin.test","bookSourceName":"标准输入源"}`
	go func() {
		_, _ = writer.WriteString(content)
		_ = writer.Close()
	}()

	result, err := readImportTarget(context.Background(), "-", testSettings())
	if err != nil {
		t.Fatal(err)
	}
	if result.Origin != "标准输入" || string(result.Data) != content {
		t.Fatalf("stdin result = %+v", result)
	}
}

func TestImportIssueText(t *testing.T) {
	text := importIssueText(source.Issue{Index: 2, URL: "https://a.test", Kind: source.IssueEntry, Message: "缺少 bookSourceUrl"})
	if !strings.Contains(text, "[2]") || !strings.Contains(text, "https://a.test") || !strings.Contains(text, "[条目]") || !strings.Contains(text, "缺少 bookSourceUrl") {
		t.Fatalf("issue text = %q", text)
	}
}

func TestRunImportRequiresTarget(t *testing.T) {
	if code := runImport(nil); code != 2 {
		t.Fatalf("runImport(nil) = %d, want 2", code)
	}
}

func TestRunDownloadRetriesTransientChapterFailure(t *testing.T) {
	var chapterHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/book/1":
			_, _ = w.Write([]byte(`<h1 class="name">重试书</h1><span class="author">作者</span><a class="toc" href="/toc">目录</a>`))
		case "/toc":
			_, _ = w.Write([]byte(`<ul class="chapters"><li><a href="/c/1">第一章</a></li></ul>`))
		case "/c/1":
			if chapterHits.Add(1) == 1 {
				http.Error(w, "busy", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`<div id="content"><p>重试成功</p></div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	home := t.TempDir()
	t.Setenv("LEGADO_TUI_HOME", home)
	outDir := t.TempDir()
	configJSON := `{"outputDir":` + strconv.Quote(outDir) + `,"requestIntervalMs":1,"maxBackoffSec":5,"chapterRetries":2}`
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(configJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceDir := t.TempDir()
	sourceJSON := `{
  "bookSourceUrl": "` + server.URL + `",
  "bookSourceName": "重试源",
  "ruleBookInfo": {"name": "class.name@text", "author": "class.author@text", "tocUrl": "class.toc@href"},
  "ruleToc": {"chapterList": "class.chapters@tag.li", "chapterName": "tag.a@text", "chapterUrl": "tag.a@href"},
  "ruleContent": {"content": "id.content@html"}
}`
	if err := os.WriteFile(filepath.Join(sourceDir, "retry.json"), []byte(sourceJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	code := runDownload([]string{
		"--source-dir", sourceDir, "--source", "重试源", "--book", server.URL + "/book/1",
		"--out", outDir, "--format", "txt",
	})
	if code != 0 {
		t.Fatalf("runDownload exit = %d", code)
	}
	if chapterHits.Load() != 2 {
		t.Fatalf("chapter hits = %d, want 2 (one failure + one retry)", chapterHits.Load())
	}
	entries, err := os.ReadDir(outDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("out dir entries = %v err=%v", entries, err)
	}
	data, err := os.ReadFile(filepath.Join(outDir, entries[0].Name()))
	if err != nil || !strings.Contains(string(data), "重试成功") {
		t.Fatalf("exported txt = %s err=%v", data, err)
	}
}
