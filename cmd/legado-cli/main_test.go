package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
