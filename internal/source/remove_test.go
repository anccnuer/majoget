package source

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func sourceURLs(t *testing.T, path string) []string {
	t.Helper()
	data := strings.TrimPrefix(readTestFile(t, path), "\xEF\xBB\xBF")
	items, err := splitSourceDocument([]byte(data))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var urls []string
	for _, item := range items {
		var probe struct {
			BookSourceURL string `json:"bookSourceUrl"`
		}
		if err := json.Unmarshal(item, &probe); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		urls = append(urls, probe.BookSourceURL)
	}
	return urls
}

func TestRemoveFromDirRewritesFiltersAndDeletesFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	arrayPath := filepath.Join(dir, "array.json")
	writeTestFile(t, dir, "array.json", `[
		{"bookSourceUrl":"https://remove.test","bookSourceName":"删除我"},
		{"bookSourceUrl":"https://keep.test","bookSourceName":"保留我"},
		{"bookSourceName":"缺少地址"}
	]`)
	singleRemove := filepath.Join(dir, "single-remove.json")
	writeTestFile(t, dir, "single-remove.json", `{"bookSourceUrl":"https://remove.test","bookSourceName":"删除我"}`)
	singleKeep := filepath.Join(dir, "single-keep.json")
	writeTestFile(t, dir, "single-keep.json", `{"bookSourceUrl":"https://keep.test","bookSourceName":"保留我"}`)
	brokenPath := filepath.Join(dir, "broken.json")
	writeTestFile(t, dir, "broken.json", `{"bookSourceUrl":`)
	writeTestFile(t, dir, "notes.txt", `{"bookSourceUrl":"https://remove.test"}`)

	report, err := RemoveFromDir(dir, map[string]bool{"https://remove.test": true})
	if err != nil {
		t.Fatal(err)
	}
	if report.Removed != 2 {
		t.Fatalf("removed = %d, want 2: %+v", report.Removed, report)
	}
	if _, err := os.Stat(singleRemove); !os.IsNotExist(err) {
		t.Fatalf("single-remove.json still exists: %v", err)
	}
	if _, err := os.Stat(singleKeep); err != nil {
		t.Fatalf("single-keep.json was touched: %v", err)
	}
	if got := sourceURLs(t, arrayPath); len(got) != 2 || got[0] != "https://keep.test" || got[1] != "" {
		t.Fatalf("array URLs after removal = %v", got)
	}
	if got := readTestFile(t, brokenPath); got != `{"bookSourceUrl":` {
		t.Fatalf("broken file changed: %q", got)
	}
	if got := readTestFile(t, filepath.Join(dir, "notes.txt")); got != `{"bookSourceUrl":"https://remove.test"}` {
		t.Fatalf("non-JSON file changed: %q", got)
	}
	if len(report.Issues) != 1 || report.Issues[0].File != "broken.json" {
		t.Fatalf("issues = %+v", report.Issues)
	}
	if len(report.FilesChanged) != 1 || report.FilesChanged[0] != "array.json" {
		t.Fatalf("changed files = %v", report.FilesChanged)
	}
	if len(report.FilesDeleted) != 1 || report.FilesDeleted[0] != "single-remove.json" {
		t.Fatalf("deleted files = %v", report.FilesDeleted)
	}

	scan := ScanDir(dir)
	if len(scan.Issues) != 2 {
		t.Fatalf("scan issues after removal = %+v", scan.Issues)
	}
	for _, item := range scan.Sources {
		if item.Source.BookSourceURL == "https://remove.test" {
			t.Fatal("removed source is still scanned")
		}
	}
}

func TestRemoveFromDirAcrossDuplicateFiles(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "one.json", `{"bookSourceUrl":"https://dupe.test","bookSourceName":"重复"}  `+"\n"+`{"bookSourceUrl":"https://other.test","bookSourceName":"其他"}`)
	writeTestFile(t, dir, "two.json", `[{"bookSourceUrl":"https://dupe.test","bookSourceName":"重复"}]`)
	// The first file is not valid JSON (two top-level objects); it must be
	// reported instead of being rewritten.
	report, err := RemoveFromDir(dir, map[string]bool{"https://dupe.test": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Issues) != 1 || report.Issues[0].File != "one.json" {
		t.Fatalf("issues = %+v", report.Issues)
	}
	if _, err := os.Stat(filepath.Join(dir, "two.json")); !os.IsNotExist(err) {
		t.Fatalf("two.json should have been deleted: %v", err)
	}
	if !strings.Contains(readTestFile(t, filepath.Join(dir, "one.json")), "https://dupe.test") {
		t.Fatal("invalid file should have been left untouched")
	}
}
