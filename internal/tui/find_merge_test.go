package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"legado-tui/internal/store"
)

// newDualSourceServer serves two sources that both return the same book, so the
// merging and the source picker can be exercised end to end.
func newDualSourceServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	search := func(base, own string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `<div class="result"><ul>
				<li><a href="%s/book/1">共享书</a><span class="author">同一作者</span></li>
				<li><a href="%s/book/2">%s独有</a><span class="author">作者乙</span></li>
			</ul></div>`, base, base, own)
		}
	}
	mux.HandleFunc("/a/search", search("/a", "甲源"))
	mux.HandleFunc("/b/search", search("/b", "乙源"))

	info := func(base string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `<html><body><h1 class="name">共享书</h1>
				<span class="author">同一作者</span><p class="intro">简介</p>
				<a class="toc" href="%s/toc">目录</a></body></html>`, base)
		}
	}
	mux.HandleFunc("/a/book/1", info("/a"))
	mux.HandleFunc("/b/book/1", info("/b"))

	toc := func(titles ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var b strings.Builder
			b.WriteString(`<ul class="chapters">`)
			for i, title := range titles {
				fmt.Fprintf(&b, `<li><a href="/c/%d">%s</a></li>`, i, title)
			}
			b.WriteString(`</ul>`)
			_, _ = w.Write([]byte(b.String()))
		}
	}
	mux.HandleFunc("/a/toc", toc("第一章", "第二章", "第三章"))
	mux.HandleFunc("/b/toc", toc("第一章", "第二章"))
	mux.HandleFunc("/c/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<div id="content"><p>正文</p></div>`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestResultsMergeSameTitleAndAuthorIntoOneBook(t *testing.T) {
	server := newDualSourceServer(t)
	h := newHarness(t, []sourceFile{
		{"a.json", fakeSourceJSON(t, server.URL+"/a", "甲源")},
		{"b.json", fakeSourceJSON(t, server.URL+"/b", "乙源")},
	}, nil)
	h.resize(120, 36)
	h.typeText("书")
	h.drainSearch(h.press("enter"))

	f := &h.app.find
	if len(f.groups) != 2 || len(f.groups[0].Books) != 2 || len(f.groups[1].Books) != 2 {
		t.Fatalf("raw results = %+v", f.groups)
	}
	// 4 raw rows, but 共享书 is the same title+author in both sources.
	if len(f.books) != 3 {
		t.Fatalf("merged books = %d, want 3: %+v", len(f.books), f.books)
	}
	shared, ok := f.entryByKey(bookIdentity("共享书", "同一作者"))
	if !ok || len(shared.Matches) != 2 {
		t.Fatalf("shared book = %+v", shared)
	}
	if len(bookRows(f)) != 3 {
		t.Fatalf("rows = %d, want one row per book", len(bookRows(f)))
	}
	view := h.plainView()
	assertContains(t, view, "共享书")
	assertContains(t, view, "[2 个源]")
	assertContains(t, view, "4 条结果合并为 3 本书")
	// The book appears once, not once per source.
	if strings.Count(view, "共享书 — 同一作者") != 1 {
		t.Fatalf("duplicate book rows:\n%s", view)
	}
}

func TestEnterOpensSourcePickerThenLoadsChosenSource(t *testing.T) {
	server := newDualSourceServer(t)
	h := newHarness(t, []sourceFile{
		{"a.json", fakeSourceJSON(t, server.URL+"/a", "甲源")},
		{"b.json", fakeSourceJSON(t, server.URL+"/b", "乙源")},
	}, nil)
	h.resize(120, 36)
	h.typeText("书")
	h.drainSearch(h.press("enter"))

	f := &h.app.find
	// Make 乙源 the fastest so the ordering is deterministic.
	for i := range f.groups {
		if f.groups[i].SourceName == "甲源" {
			f.groups[i].Duration = 900 * time.Millisecond
		} else {
			f.groups[i].Duration = 120 * time.Millisecond
		}
	}
	// Matches snapshot the duration when a source answers, so rebuild the
	// merged list after overriding it.
	f.rebuildBooks()
	// Put the cursor on the shared book.
	f.selectedKey = bookIdentity("共享书", "同一作者")
	key := h.press("enter")
	if key != nil {
		t.Fatalf("opening the picker must not start a load: %T", key)
	}
	if h.app.overlay == nil || h.app.overlay.id != "bookSource" {
		t.Fatalf("source picker missing: %+v", h.app.overlay)
	}
	o := h.app.overlay
	if len(o.choices) != 2 {
		t.Fatalf("choices = %+v", o.choices)
	}
	// Fastest first, with its search time and result position.
	assertContains(t, o.choices[0], "乙源")
	assertContains(t, o.choices[0], "★ 最快")
	assertContains(t, o.choices[0], "120ms")
	assertContains(t, o.choices[1], "甲源")
	assertContains(t, o.choices[1], "900ms")
	assertContains(t, o.choices[1], "第 1 条结果")
	assertContains(t, h.plainView(), "选择下载来源")

	// Confirming the first choice loads that source's TOC.
	cmd := h.press("enter")
	if h.app.overlay != nil {
		t.Fatalf("picker stayed open: %+v", h.app.overlay)
	}
	h.runTOC(cmd)
	draft := h.app.currentDraft()
	if draft == nil || !draft.Loaded {
		t.Fatalf("book did not load: %+v", draft)
	}
	if draft.SourceURL != server.URL+"/b" {
		t.Fatalf("loaded source = %q, want 乙源", draft.SourceURL)
	}
	if len(draft.Chapters) != 2 {
		t.Fatalf("乙源 chapters = %d, want 2", len(draft.Chapters))
	}
}

func TestSwitchSourceKeepsSelectionByTitle(t *testing.T) {
	server := newDualSourceServer(t)
	h := newHarness(t, []sourceFile{
		{"a.json", fakeSourceJSON(t, server.URL+"/a", "甲源")},
		{"b.json", fakeSourceJSON(t, server.URL+"/b", "乙源")},
	}, nil)
	h.resize(120, 36)
	h.typeText("书")
	h.drainSearch(h.press("enter"))
	h.app.find.selectedKey = bookIdentity("共享书", "同一作者")
	h.press("enter")
	// 甲源 has 3 chapters; the picker is ordered by duration, so pick by value.
	cur := h.app.overlay
	if cur == nil || len(cur.values) != 2 {
		t.Fatalf("picker = %+v", cur)
	}
	wantA := server.URL + "/a"
	index := 0
	for i, v := range cur.values {
		if v == wantA {
			index = i
		}
	}
	for i := 0; i < index; i++ {
		h.press("down")
	}
	h.runTOC(h.press("enter"))
	draft := h.app.currentDraft()
	if draft == nil || draft.SourceURL != wantA || len(draft.Chapters) != 3 {
		t.Fatalf("draft = %+v", draft)
	}
	if selectedCount(draft) != 3 {
		t.Fatalf("selected = %d, want all 3", selectedCount(draft))
	}

	// s reopens the picker with the current source marked.
	h.press("s")
	if h.app.overlay == nil || h.app.overlay.id != "bookSource" {
		t.Fatalf("s did not open the picker: %+v", h.app.overlay)
	}
	marked := -1
	for i, choice := range h.app.overlay.choices {
		if strings.Contains(choice, "● 当前") {
			marked = i
			assertContains(t, choice, "甲源")
		}
	}
	if marked < 0 {
		t.Fatalf("current source not marked: %+v", h.app.overlay.choices)
	}
	// Move to 乙源 and switch.
	other := 0
	for i, v := range h.app.overlay.values {
		if v == server.URL+"/b" {
			other = i
		}
	}
	moves := other - marked
	for moves > 0 {
		h.press("down")
		moves--
	}
	for moves < 0 {
		h.press("up")
		moves++
	}
	h.runTOC(h.press("enter"))

	if h.app.overlay != nil {
		t.Fatalf("picker stayed open after switching: %+v", h.app.overlay)
	}
	if draft.SourceURL != server.URL+"/b" || len(draft.Chapters) != 2 {
		t.Fatalf("switch result = %+v", draft)
	}
	// 乙源 only has 第一章/第二章, so the third selection disappears.
	if selectedCount(draft) != 2 {
		t.Fatalf("selection after switching = %d, want 2 kept by title", selectedCount(draft))
	}
	assertContains(t, h.app.notice.text, "按标题保留 2 个已选章节")
}

func TestDownloadUsesTheChosenSource(t *testing.T) {
	server := newDualSourceServer(t)
	h := newHarness(t, []sourceFile{
		{"a.json", fakeSourceJSON(t, server.URL+"/a", "甲源")},
		{"b.json", fakeSourceJSON(t, server.URL+"/b", "乙源")},
	}, nil)
	h.resize(120, 36)
	h.typeText("书")
	h.drainSearch(h.press("enter"))
	h.app.find.selectedKey = bookIdentity("共享书", "同一作者")
	h.press("enter")
	// Choose 乙源 explicitly.
	wantB := server.URL + "/b"
	index := 0
	for i, v := range h.app.overlay.values {
		if v == wantB {
			index = i
		}
	}
	for i := 0; i < index; i++ {
		h.press("down")
	}
	h.runTOC(h.press("enter"))
	h.press("enter") // download sheet
	if h.app.overlay == nil || h.app.overlay.kind != overlayDownload {
		t.Fatalf("download sheet missing: %+v", h.app.overlay)
	}
	h.press("enter") // confirm
	if len(h.app.tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(h.app.tasks))
	}
	task, err := h.st.GetTask(h.app.tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.SourceURL != wantB {
		t.Fatalf("task source = %q, want 乙源", task.SourceURL)
	}
	if task.Status != store.TaskQueued {
		t.Fatalf("task status = %s", task.Status)
	}
}

func TestSingleSourceBookSkipsPicker(t *testing.T) {
	server := newResultServer(t, [][2]string{{"独苗书", "作者"}})
	h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "甲源")}}, nil)
	h.resize(100, 30)
	h.typeText("独苗")
	h.drainSearch(h.press("enter"))
	cmd := h.press("enter")
	if h.app.overlay != nil {
		t.Fatalf("single-source book should not ask: %+v", h.app.overlay)
	}
	if cmd == nil {
		t.Fatal("expected a TOC load for a single-source book")
	}
	// Reopening a loaded draft must not ask again either.
	h.app.find.selectedKey = bookIdentity("独苗书", "作者")
	h.press("enter")
	if h.app.overlay != nil {
		t.Fatalf("reopening a loaded draft asked again: %+v", h.app.overlay)
	}
	if h.app.find.currentBookKey == "" {
		t.Fatal("reopening did not return to the book page")
	}
}

func TestPreviewShowsSourceSpeed(t *testing.T) {
	server := newDualSourceServer(t)
	h := newHarness(t, []sourceFile{
		{"a.json", fakeSourceJSON(t, server.URL+"/a", "甲源")},
		{"b.json", fakeSourceJSON(t, server.URL+"/b", "乙源")},
	}, nil)
	h.resize(120, 36)
	h.typeText("书")
	h.drainSearch(h.press("enter"))
	f := &h.app.find
	for i := range f.groups {
		if f.groups[i].SourceName == "甲源" {
			f.groups[i].Duration = 2 * time.Second
		} else {
			f.groups[i].Duration = 80 * time.Millisecond
		}
	}
	f.rebuildBooks()
	f.selectedKey = bookIdentity("共享书", "同一作者")
	view := h.plainView()
	assertContains(t, view, "来源: 2 个（最快 乙源 · 80ms）")
	assertContains(t, view, "可用的书源（快→慢）")
	assertContains(t, view, "乙源  80ms  第 1 条")
	assertContains(t, view, "甲源  2.0s  第 1 条")
}
