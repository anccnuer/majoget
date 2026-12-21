package catalog

import (
	"os"
	"path/filepath"
	"testing"

	"legado-tui/internal/source"
	"legado-tui/internal/store"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogMergesDirectoryManualAndUserState(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := filepath.Join(t.TempDir(), "source")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "a.json"), `{"bookSourceUrl":"https://a.test","bookSourceName":"目录A","searchUrl":"/s?q={{key}}","ruleSearch":{"bookList":".item","name":"tag.a@text","bookUrl":"tag.a@href"}}`)
	writeFile(t, filepath.Join(dir, "a-copy.json"), `{"bookSourceUrl":"https://a.test","bookSourceName":"目录A","searchUrl":"/s?q={{key}}","ruleSearch":{"bookList":".item","name":"tag.a@text","bookUrl":"tag.a@href"}}`)
	writeFile(t, filepath.Join(dir, "c1.json"), `{"bookSourceUrl":"https://c.test","bookSourceName":"冲突C1"}`)
	writeFile(t, filepath.Join(dir, "c2.json"), `{"bookSourceUrl":"https://c.test","bookSourceName":"冲突C2"}`)
	writeFile(t, filepath.Join(dir, "d.json"), `{"bookSourceUrl":"https://d.test","bookSourceName":"单文件脚本D","mainJs":"function search(){}"}`)

	manual := func(raw string) {
		src, err := source.ParseSingleObject([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SaveManualSource([]byte(raw), src); err != nil {
			t.Fatal(err)
		}
	}
	manual(`{"bookSourceUrl":"https://a.test","bookSourceName":"手动A"}`)
	manual(`{"bookSourceUrl":"https://b.test","bookSourceName":"手动B","searchUrl":"/s?q={{key}}","ruleSearch":{"bookList":".item","name":"tag.a@text","bookUrl":"tag.a@href"}}`)
	manual(`{"bookSourceUrl":"https://c.test","bookSourceName":"手动C"}`)

	cat, err := Load(st, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Entries) != 3 {
		t.Fatalf("entries = %d (%+v), want directory A, manual B and unsupported directory D", len(cat.Entries), cat.Entries)
	}
	if entry, ok := cat.Find("https://a.test"); !ok || entry.Manual || entry.Source.BookSourceName != "目录A" || len(entry.Origins) != 2 {
		t.Fatalf("A should be the deduplicated directory version: %+v", entry)
	}
	if entry, ok := cat.Find("https://b.test"); !ok || !entry.Manual || entry.OriginLabel() != "手动导入" {
		t.Fatalf("B should be the manual source: %+v", entry)
	}
	if _, ok := cat.Find("https://c.test"); ok {
		t.Fatal("conflicting directory source C must be excluded, including its manual copy")
	}
	// Conflicts are surfaced as blocking issues.
	foundConflict := false
	for _, issue := range cat.Issues {
		if issue.Blocking && issue.Kind == source.IssueConflict {
			foundConflict = true
		}
	}
	if !foundConflict {
		t.Fatalf("blocking conflict issue missing: %+v", cat.Issues)
	}
	searchable := cat.Searchable()
	if len(searchable) != 2 {
		t.Fatalf("searchable = %+v, want A and B (D unsupported)", searchable)
	}

	disabled := false
	if err := st.SetSourceEnabled("https://a.test", &disabled); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSourceEnabled("https://b.test", &disabled); err != nil {
		t.Fatal(err)
	}
	cat, err = Load(st, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Searchable()) != 0 {
		t.Fatalf("disabled sources still searchable: %+v", cat.Searchable())
	}
	if err := st.SetSourceEnabled("https://b.test", nil); err != nil {
		t.Fatal(err)
	}
	// Removing the directory definition must let the manual copy of A reappear.
	if err := os.Remove(filepath.Join(dir, "a.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "a-copy.json")); err != nil {
		t.Fatal(err)
	}
	cat, err = Load(st, dir)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := cat.Find("https://a.test")
	if !ok || !a.Manual || a.Source.BookSourceName != "手动A" {
		t.Fatalf("manual A should reappear after directory files are removed: %+v ok=%v", a, ok)
	}
	// State is keyed by bookSourceUrl, so the earlier disable override still
	// applies even though the definition now comes from the manual copy.
	if a.Enabled {
		t.Fatal("manual A should keep the per-source enabled override saved earlier")
	}
	if len(cat.Searchable()) != 1 {
		t.Fatalf("searchable = %+v, want only B until A is re-enabled", cat.Searchable())
	}
	if err := st.SetSourceEnabled("https://a.test", nil); err != nil {
		t.Fatal(err)
	}
	cat, err = Load(st, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Searchable()) != 2 {
		t.Fatalf("searchable after clearing A override = %+v, want A and B", cat.Searchable())
	}
}
