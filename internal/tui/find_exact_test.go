package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newResultServer serves a search page listing the given (title, author) pairs.
func newResultServer(t *testing.T, books [][2]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/s/search", func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		b.WriteString(`<div class="result"><ul>`)
		for i, book := range books {
			fmt.Fprintf(&b, `<li><a href="/s/book/%d">%s</a><span class="author">%s</span></li>`, i+1, book[0], book[1])
		}
		b.WriteString(`</ul></div>`)
		_, _ = w.Write([]byte(b.String()))
	})
	mux.HandleFunc("/s/book/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><h1 class="name">书</h1></body></html>`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func bookRows(f *findModel) []findRow {
	var out []findRow
	for _, row := range f.resultRows() {
		if row.isBook {
			out = append(out, row)
		}
	}
	return out
}

func moreRows(f *findModel) []findRow {
	var out []findRow
	for _, row := range f.resultRows() {
		if row.isMore {
			out = append(out, row)
		}
	}
	return out
}

func TestExactSearchFilterAndRestore(t *testing.T) {
	server := newResultServer(t, [][2]string{
		{"搜神记", "干宝"},
		{"搜神记外传", "某人"},
		{"搜神传", "某人"},
		{"another title", "搜神记"},
	})
	h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "甲源")}}, nil)
	h.resize(120, 36)

	h.typeText("搜神记")
	h.drainSearch(h.press("enter"))
	if got := len(bookRows(&h.app.find)); got != 4 {
		t.Fatalf("rows before filtering = %d, want 4", got)
	}

	// Ctrl+E filters instantly, without another search.
	h.press("ctrl+e")
	if !h.app.find.exact {
		t.Fatal("ctrl+e did not enable exact matching")
	}
	rows := bookRows(&h.app.find)
	if len(rows) != 2 {
		t.Fatalf("exact rows = %d, want 2 (name match + author match): %+v", len(rows), rows)
	}
	view := h.plainView()
	assertContains(t, view, "精准: 开")
	assertContains(t, view, "4 条结果 · 精准匹配 2 本（过滤 2 本）")
	if !strings.Contains(h.app.notice.text, "4 本书中 2 本") {
		t.Fatalf("toggle notice = %+v", h.app.notice)
	}
	// The bar exposes the switch in both states.
	assertContains(t, view, "Ctrl+E 精准:开")

	// Turning it off restores everything, still without refetching.
	h.press("ctrl+e")
	if h.app.find.exact {
		t.Fatal("ctrl+e did not disable exact matching")
	}
	if got := len(bookRows(&h.app.find)); got != 4 {
		t.Fatalf("rows after restore = %d, want 4", got)
	}
	assertNotContains(t, h.plainView(), "精准: 开")
	assertContains(t, h.plainView(), "Ctrl+E 精准:关")
}

func TestExactSearchWithNoMatchExplainsItself(t *testing.T) {
	server := newResultServer(t, [][2]string{
		{"搜神记外传", "某人"},
		{"搜神杂谈", "某人"},
	})
	h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "甲源")}}, nil)
	h.resize(120, 36)
	h.typeText("搜神记")
	h.drainSearch(h.press("enter"))
	h.press("ctrl+e")
	if got := len(bookRows(&h.app.find)); got != 0 {
		t.Fatalf("rows = %d, want 0", got)
	}
	// The page says why nothing matched instead of looking like a failed search.
	view := h.plainView()
	assertContains(t, view, "精准匹配 0 本（过滤 2 本）")
	assertContains(t, view, "没有书名或作者与“搜神记”完全一致的书")
	assertContains(t, view, "精准: 开")
	// Relaxing the switch brings the rows straight back.
	h.press("ctrl+e")
	if got := len(bookRows(&h.app.find)); got != 2 {
		t.Fatalf("rows after relaxing = %d, want 2", got)
	}
}

func TestLargeResultSetFoldsAndExpands(t *testing.T) {
	books := make([][2]string, 0, 45)
	for i := 1; i <= 45; i++ {
		books = append(books, [2]string{fmt.Sprintf("搜神记 第%02d卷", i), "作者"})
	}
	server := newResultServer(t, books)
	h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "甲源")}}, nil)
	h.resize(120, 36)
	h.typeText("搜神记")
	h.drainSearch(h.press("enter"))

	f := &h.app.find
	if len(f.groups) != 1 || len(f.groups[0].Books) != 45 {
		t.Fatalf("groups = %+v", f.groups)
	}
	if len(f.books) != 45 {
		t.Fatalf("merged books = %d, want 45", len(f.books))
	}
	if got := len(bookRows(f)); got != bookPreviewLimit {
		t.Fatalf("visible rows = %d, want the preview cap %d", got, bookPreviewLimit)
	}
	more := moreRows(f)
	if len(more) != 1 || more[0].hidden != 45-bookPreviewLimit {
		t.Fatalf("more rows = %+v", more)
	}
	view := h.plainView()
	assertContains(t, view, fmt.Sprintf("已折叠 %d 本", 45-bookPreviewLimit))
	assertContains(t, view, "[x 展开/收起]")

	// The folded page still fits the smallest supported terminal, with and
	// without the exact filter.
	for _, size := range [][2]int{{60, 18}, {80, 24}, {120, 36}} {
		h.resize(size[0], size[1])
		assertViewFits(t, h.view(), size[0], size[1])
		assertContains(t, h.plainView(), "[x 展开/收起]")
		h.press("ctrl+e")
		assertViewFits(t, h.view(), size[0], size[1])
		h.press("ctrl+e")
	}
	h.resize(120, 36)

	// x unfolds the list, showing everything plus a way back.
	h.press("x")
	if got := len(bookRows(f)); got != 45 {
		t.Fatalf("rows after expanding = %d, want 45", got)
	}
	assertContains(t, h.plainView(), "已展开全部，按 x 收起")

	// x again folds it back.
	h.press("x")
	if got := len(bookRows(f)); got != bookPreviewLimit {
		t.Fatalf("rows after folding = %d, want %d", got, bookPreviewLimit)
	}

	// Clicking the folded row expands it too. The row sits after the cap, so
	// scroll to the end of the list first.
	h.press("end")
	if !h.hasTarget(func(t hitTarget) bool { return t.kind == hitMoreRow }) {
		t.Fatalf("folded row is not clickable at the bottom of the list:\n%s", h.plainView())
	}
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitMoreRow })
	if got := len(bookRows(f)); got != 45 {
		t.Fatalf("rows after expand click = %d, want 45", got)
	}
	h.press("end")
	h.clickTarget(func(t hitTarget) bool { return t.kind == hitMoreRow })
	if got := len(bookRows(f)); got != bookPreviewLimit {
		t.Fatalf("rows after collapse click = %d, want %d", got, bookPreviewLimit)
	}

	// The folded row is not a selectable book, and selection stays on a book.
	for i := 0; i < 30; i++ {
		h.press("down")
	}
	if f.selectedKey == "" {
		t.Fatal("selection lost while scrolling a long list")
	}
	if f.currentBookKey != "" {
		t.Fatal("scrolling must not open a book")
	}
}

func TestExactSearchAppliesToAuthorOnly(t *testing.T) {
	server := newResultServer(t, [][2]string{
		{"无关书名", "干宝"},
		{"干宝选集", "编者"},
	})
	h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "甲源")}}, nil)
	h.resize(100, 30)
	h.typeText("干宝")
	h.drainSearch(h.press("enter"))
	h.press("ctrl+e")
	rows := bookRows(&h.app.find)
	if len(rows) != 1 || !strings.Contains(rows[0].text, "无关书名") {
		t.Fatalf("author-only match rows = %+v", rows)
	}
}

func TestExactSearchBarButtonWorksWhileTyping(t *testing.T) {
	server := newResultServer(t, [][2]string{{"甲书", "作者甲"}, {"甲书续", "作者甲"}})
	h := newHarness(t, []sourceFile{{"s.json", fakeSourceJSON(t, server.URL+"/s", "甲源")}}, nil)
	h.resize(120, 36)
	h.typeText("甲书")
	h.drainSearch(h.press("enter"))
	// Search finished with results; force focus back to the box to check the
	// button path.
	h.press("/")
	if h.app.find.focus != findFocusInput {
		t.Fatalf("focus = %v", h.app.find.focus)
	}
	cmd := h.clickText("[Ctrl+E 精准:关]")
	if cmd != nil {
		t.Fatalf("toggling the filter should not start a search: %T", cmd)
	}
	if !h.app.find.exact {
		t.Fatal("bar button did not enable exact matching")
	}
	if got := h.app.find.input.Value(); got != "甲书" {
		t.Fatalf("bar click typed into the keyword box: %q", got)
	}
	assertContains(t, h.plainView(), "[Ctrl+E 精准:开]")
}
