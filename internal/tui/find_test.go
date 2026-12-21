package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"legado-tui/internal/config"
	"legado-tui/internal/engine"
)

type fakeBookSite struct {
	server *httptest.Server
	mu     sync.Mutex
	phase  int

	tocGate   chan struct{}
	gateOnce  sync.Once
	gateClose bool
}

func newFakeBookSite(t *testing.T, blockTOC bool) *fakeBookSite {
	t.Helper()
	s := &fakeBookSite{tocGate: make(chan struct{})}
	if !blockTOC {
		close(s.tocGate)
		s.gateClose = true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/s/search", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<div class="result"><ul>
			<li><a href="/s/book/1">测试书</a><span class="author">作者甲</span></li>
		</ul></div>`))
	})
	mux.HandleFunc("/s/book/1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body>
			<h1 class="name">测试书</h1><span class="author">作者甲</span>
			<p class="intro">一本用于测试的书</p><span class="kind">玄幻</span><span class="last">第五章</span>
			<a class="toc" href="/s/toc/1">目录</a>
		</body></html>`))
	})
	mux.HandleFunc("/s/toc/1", func(w http.ResponseWriter, r *http.Request) {
		<-s.tocGate
		s.mu.Lock()
		phase := s.phase
		s.mu.Unlock()
		switch phase {
		case 2:
			http.Error(w, "目录暂时不可用", http.StatusNotFound)
		case 1:
			_, _ = w.Write([]byte(`<ul class="chapters">
				<li><span class="vol">1</span><a>第一卷 起始</a></li>
				<li><a href="/s/c/0">序章</a></li>
				<li><a href="/s/c/1">第一章</a></li>
				<li><a href="/s/c/2">第二章</a></li>
				<li><a href="/s/c/3">第三章</a></li>
				<li><a href="/s/c/4">第四章</a></li>
			</ul>`))
		default:
			_, _ = w.Write([]byte(`<ul class="chapters">
				<li><span class="vol">1</span><a>第一卷 起始</a></li>
				<li><a href="/s/c/1">第一章</a></li>
				<li><a href="/s/c/2">第二章</a></li>
				<li><a href="/s/c/3">第三章</a></li>
				<li><a href="/s/c/4">第四章</a></li>
				<li><a href="/s/c/5">第五章</a></li>
			</ul>`))
		}
	})
	mux.HandleFunc("/s/c/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/s/c/")
		_, _ = fmt.Fprintf(w, `<div id="content"><p>%s 正文内容。</p></div>`, name)
	})
	s.server = httptest.NewServer(mux)
	t.Cleanup(func() {
		// Release any handler still waiting on the TOC gate before closing:
		// httptest.Server.Close waits for in-flight requests, so closing first
		// would deadlock whenever a test fails before releasing the gate.
		s.releaseTOC()
		s.server.Close()
	})
	return s
}

func (s *fakeBookSite) setPhase(phase int) {
	s.mu.Lock()
	s.phase = phase
	s.mu.Unlock()
}

func (s *fakeBookSite) releaseTOC() {
	s.gateOnce.Do(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.gateClose {
			close(s.tocGate)
			s.gateClose = true
		}
	})
}

func (s *fakeBookSite) sourceJSON(t *testing.T) string {
	t.Helper()
	return fakeSourceJSON(t, s.server.URL+"/s", "测试源")
}

func searchAndOpenBook(t *testing.T, h *harness, keyword string) {
	t.Helper()
	h.typeText(keyword)
	h.drainSearch(h.press("enter"))
	if h.app.find.focus != findFocusInput {
		t.Fatalf("focus after search = %v, want input", h.app.find.focus)
	}
	h.runTOC(h.press("enter"))
	if h.app.find.currentBookKey == "" {
		t.Fatal("book page did not open")
	}
}

func TestFindSearchGroupsAsyncAcrossPagesAndStableSelection(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseB := func() { releaseOnce.Do(func() { close(release) }) }

	mux := http.NewServeMux()
	mux.HandleFunc("/a/search", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<div class="result"><ul>
			<li><a href="/a/book/1">甲书一</a><span class="author">作者甲</span></li>
			<li><a href="/a/book/2">甲书二</a><span class="author">作者甲</span></li>
		</ul></div>`))
	})
	mux.HandleFunc("/b/search", func(w http.ResponseWriter, r *http.Request) {
		<-release
		_, _ = w.Write([]byte(`<div class="result"><ul>
			<li><a href="/b/book/1">乙书一</a><span class="author">作者乙</span></li>
		</ul></div>`))
	})
	mux.HandleFunc("/c/search", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "后端故障详情-丙源", http.StatusNotFound)
	})
	server := httptest.NewServer(mux)
	// Registered after Close so it runs first (defers are LIFO); otherwise a
	// failure above would block Close forever on the still-gated 乙源 request.
	defer server.Close()
	defer releaseB()

	h := newHarness(t, []sourceFile{
		{"a.json", fakeSourceJSON(t, server.URL+"/a", "甲源")},
		{"b.json", fakeSourceJSON(t, server.URL+"/b", "乙源")},
		{"c.json", fakeSourceJSON(t, server.URL+"/c", "丙源")},
	}, nil)
	h.resize(120, 36)
	h.typeText("测试")

	cmd := h.press("enter")
	// 甲源 and 丙源 respond immediately while 乙源 is still blocked, so the
	// first two messages must come from those two groups.
	for i := 0; i < 2; i++ {
		msg := cmd()
		if msg == nil {
			t.Fatalf("search message %d was nil", i)
		}
		if _, ok := msg.(searchDoneMsg); !ok {
			t.Fatalf("unexpected message %T", msg)
		}
		cmd = h.send(msg)
	}
	f := &h.app.find
	if !f.running || f.pending != 1 {
		t.Fatalf("running=%v pending=%d, want running with 1 pending", f.running, f.pending)
	}
	if len(f.groups) != 3 {
		t.Fatalf("groups = %d, want 3", len(f.groups))
	}
	if f.groups[0].SourceName != "甲源" || f.groups[1].SourceName != "乙源" || f.groups[2].SourceName != "丙源" {
		t.Fatalf("group order changed: %+v", f.groups)
	}
	if f.groups[0].State != groupDone || len(f.groups[0].Books) != 2 {
		t.Fatalf("甲源 group = %+v", f.groups[0])
	}
	if f.groups[1].State != groupRunning {
		t.Fatalf("乙源 should still be running: %+v", f.groups[1])
	}
	if f.groups[2].State != groupFailed || !strings.Contains(f.groups[2].Err, "后端故障详情-丙源") {
		t.Fatalf("丙源 failure = %+v", f.groups[2])
	}
	if f.focus != findFocusInput || !f.input.Focused() {
		t.Fatalf("focus must stay in the input after results arrive: focus=%v focused=%v", f.focus, f.input.Focused())
	}
	// Selection is tracked by the merged book identity (title + author).
	if f.selectedKey != bookIdentity("甲书一", "作者甲") {
		t.Fatalf("initial selected key = %q", f.selectedKey)
	}

	// First Down enters the result list, the second moves to the second book of
	// 甲源; later appends from other sources must not move the selection.
	h.press("down")
	h.press("down")
	selected := f.selectedKey
	if selected != bookIdentity("甲书二", "作者甲") {
		t.Fatalf("selected key after down = %q", selected)
	}
	plain := h.plainView()
	assertViewFits(t, h.view(), 120, 36)
	// Per-source headers are gone: one summary line reports the merge, what is
	// still running and which sources failed.
	for _, want := range []string{"甲书一", "甲书二", "2 条结果合并为 2 本书", "搜索中 1/3 个书源", "1 个书源失败，按 v 查看"} {
		assertContains(t, plain, want)
	}
	assertContains(t, h.plainView(), "找书…")

	// Result list is scrolled/stable; v opens full source errors.
	h.press("v")
	if h.app.overlay == nil || h.app.overlay.id != "sourceStatus" {
		t.Fatalf("v did not open source status: %+v", h.app.overlay)
	}
	status := h.plainView()
	assertContains(t, status, "丙源")
	assertContains(t, status, "后端故障详情-丙源")
	assertNotContains(t, status, "已停止")
	h.press("esc")

	// Leave the find page while 乙源 is still running; results keep arriving
	// in the background and are visible when returning.
	h.press("2")
	if h.app.section != secDownloads {
		t.Fatalf("section = %v, want downloads", h.app.section)
	}
	releaseB()
	msg := cmd()
	if msg == nil {
		t.Fatal("expected the slow source result")
	}
	if cmd := h.send(msg); cmd != nil {
		t.Fatalf("expected no further wait command, got %T", cmd)
	}
	if f.running || f.pending != 0 {
		t.Fatalf("search still running: running=%v pending=%d", f.running, f.pending)
	}
	if f.selectedKey != selected {
		t.Fatalf("selection moved after slow source finished: %q -> %q", selected, f.selectedKey)
	}
	if f.groups[1].State != groupDone || len(f.groups[1].Books) != 1 {
		t.Fatalf("乙源 group = %+v", f.groups[1])
	}
	h.press("1")
	if h.app.section != secFind {
		t.Fatalf("section = %v, want find", h.app.section)
	}
	plain = h.plainView()
	assertViewFits(t, h.view(), 120, 36)
	assertContains(t, plain, "乙书一")
	assertNotContains(t, plain, "1 找书…")
	f.ensureSelection()
	rows := f.resultRows()
	idx := f.selectedRowIndex(rows)
	if idx < 0 || rows[idx].key != selected || rows[idx].key != bookIdentity("甲书二", "作者甲") {
		t.Fatalf("selection index = %d rows=%+v", idx, rows)
	}
}

func TestFindSearchCancelAndNoFocusSteal(t *testing.T) {
	t.Run("cancel keeps results", func(t *testing.T) {
		release := make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		mux := http.NewServeMux()
		mux.HandleFunc("/fast/search", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<div class="result"><ul><li><a href="/fast/book/1">快书</a><span class="author">甲</span></li></ul></div>`))
		})
		mux.HandleFunc("/slow/search", func(w http.ResponseWriter, r *http.Request) {
			<-release
			_, _ = w.Write([]byte(`<div class="result"><ul><li><a href="/slow/book/1">慢书</a><span class="author">乙</span></li></ul></div>`))
		})
		server := httptest.NewServer(mux)
		defer server.Close()
		h := newHarness(t, []sourceFile{
			{"a.json", fakeSourceJSON(t, server.URL+"/fast", "快源")},
			{"b.json", fakeSourceJSON(t, server.URL+"/slow", "慢源")},
		}, nil)
		h.resize(120, 36)
		h.typeText("测试")
		cmd := h.press("enter")
		msg := cmd()
		if msg == nil {
			t.Fatal("fast source did not answer")
		}
		cmd = h.send(msg)
		f := &h.app.find
		if !f.running || f.pending != 1 || len(f.groups[0].Books) != 1 {
			t.Fatalf("state after fast result: running=%v pending=%d groups=%+v", f.running, f.pending, f.groups)
		}
		selected := f.selectedKey
		h.press("esc")
		if f.running || f.pending != 0 {
			t.Fatalf("cancel did not stop waiting: running=%v pending=%d", f.running, f.pending)
		}
		if f.groups[0].State != groupDone || len(f.groups[0].Books) != 1 {
			t.Fatalf("fast results were lost: %+v", f.groups[0])
		}
		if f.groups[1].State != groupStopped {
			t.Fatalf("slow source state = %v, want stopped", f.groups[1].State)
		}
		if f.selectedKey != selected {
			t.Fatalf("cancel changed selection: %q -> %q", selected, f.selectedKey)
		}
		if h.app.notice.kind != "warn" || !strings.Contains(h.app.notice.text, "已停止") {
			t.Fatalf("cancel notice = %+v", h.app.notice)
		}
		plain := h.plainView()
		assertContains(t, plain, "快书")
		assertContains(t, plain, "1 个已停止")
		once.Do(func() { close(release) })
		// The late result belongs to the canceled generation and is ignored.
		if cmd == nil {
			t.Fatal("expected pending wait command")
		}
		_ = cmd
	})

	t.Run("esc on focused input cancels", func(t *testing.T) {
		release := make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-release
		}))
		defer server.Close()
		h := newHarness(t, []sourceFile{{"a.json", fakeSourceJSON(t, server.URL+"/s", "很慢源")}}, nil)
		h.resize(80, 24)
		h.typeText("测试")
		_ = h.press("enter")
		f := &h.app.find
		if !f.running || f.focus != findFocusInput {
			t.Fatalf("running=%v focus=%v, want running input focus", f.running, f.focus)
		}
		h.press("esc")
		if f.running || f.focus != findFocusInput {
			t.Fatalf("Esc while searching should cancel only: running=%v focus=%v", f.running, f.focus)
		}
		if len(f.groups) != 1 || f.groups[0].State != groupStopped {
			t.Fatalf("group after input cancel = %+v", f.groups)
		}
		once.Do(func() { close(release) })
	})

	t.Run("typing prevents auto focus steal", func(t *testing.T) {
		release := make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-release
			_, _ = w.Write([]byte(`<div class="result"><ul><li><a href="/s/book/1">结果书</a><span class="author">甲</span></li></ul></div>`))
		}))
		defer server.Close()
		h := newHarness(t, []sourceFile{{"a.json", fakeSourceJSON(t, server.URL+"/s", "慢源")}}, nil)
		h.resize(80, 24)
		h.typeText("旧")
		cmd := h.press("enter")
		h.typeText("新")
		f := &h.app.find
		if got := f.input.Value(); got != "旧新" {
			t.Fatalf("input while searching = %q, want 旧新", got)
		}
		once.Do(func() { close(release) })
		msg := cmd()
		if msg == nil {
			t.Fatal("no search result")
		}
		h.send(msg)
		if f.focus != findFocusInput || !f.input.Focused() {
			t.Fatalf("focus was stolen: focus=%v focused=%v", f.focus, f.input.Focused())
		}
		if got := f.input.Value(); got != "旧新" {
			t.Fatalf("input after results = %q", got)
		}
		if len(f.groups) != 1 || len(f.groups[0].Books) != 1 {
			t.Fatalf("groups = %+v", f.groups)
		}
	})
}

func TestFindScopeAppliesAndHandlesDisabledScope(t *testing.T) {
	var aHits, bHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/a/search", func(w http.ResponseWriter, r *http.Request) {
		aHits.Add(1)
		_, _ = w.Write([]byte(`<div class="result"><ul><li><a href="/a/book/1">甲书</a><span class="author">甲</span></li></ul></div>`))
	})
	mux.HandleFunc("/b/search", func(w http.ResponseWriter, r *http.Request) {
		bHits.Add(1)
		_, _ = w.Write([]byte(`<div class="result"><ul><li><a href="/b/book/1">乙书</a><span class="author">乙</span></li></ul></div>`))
	})
	mux.HandleFunc("/c/search", func(w http.ResponseWriter, r *http.Request) {
		t.Error("disabled source should not be searched")
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	disabled := strings.Replace(fakeSourceJSON(t, server.URL+"/c", "禁用源"), "{", `{"enabled":false,`, 1)
	unsupported := strings.Replace(minimalSourceJSON("https://unsupported.test", "不支持源"), "{", `{"mainJs":"function search(){}",`, 1)
	h := newHarness(t, []sourceFile{
		{"a.json", fakeSourceJSON(t, server.URL+"/a", "甲源")},
		{"b.json", fakeSourceJSON(t, server.URL+"/b", "乙源")},
		{"c.json", disabled},
		{"d.json", unsupported},
	}, nil)
	h.resize(120, 36)
	h.typeText("书")
	h.drainSearch(h.press("enter"))
	f := &h.app.find
	if len(f.groups) != 2 || aHits.Load() != 1 || bHits.Load() != 1 {
		t.Fatalf("initial search groups=%+v aHits=%d bHits=%d", f.groups, aHits.Load(), bHits.Load())
	}
	if f.focus != findFocusInput {
		t.Fatalf("focus after search = %v", f.focus)
	}

	h.press("ctrl+f")
	o := h.app.overlay
	if o == nil || o.id != "scope" {
		t.Fatalf("scope overlay missing: %+v", o)
	}
	if len(o.choices) != 3 {
		t.Fatalf("scope choices = %v, want all + 2 searchable sources", o.choices)
	}
	for _, choice := range o.choices {
		if strings.Contains(choice, "禁用源") || strings.Contains(choice, "不支持源") {
			t.Fatalf("disabled/unsupported source offered in scope: %v", o.choices)
		}
	}
	h.press("down")
	cmd := h.press("enter") // choose 仅《甲源》; keyword is non-empty so it re-searches immediately
	if cmd == nil {
		t.Fatal("changing scope with a keyword should start a search")
	}
	msg := cmd()
	if msg == nil {
		t.Fatal("scoped search produced no message")
	}
	h.send(msg)
	if f.scope.All || f.scope.SourceName != "甲源" || len(f.groups) != 1 || aHits.Load() != 2 || bHits.Load() != 1 {
		t.Fatalf("scoped search state: scope=%+v groups=%+v aHits=%d bHits=%d", f.scope, f.groups, aHits.Load(), bHits.Load())
	}
	assertContains(t, h.plainView(), "范围: 仅《甲源》")
	assertContains(t, h.plainView(), "甲书")
	assertNotContains(t, h.plainView(), "乙书")

	// Disabling the only in-scope source keeps the scope and warns instead of
	// silently falling back to all sources.
	h.press("esc") // leave the keyword box before using global page shortcuts
	h.press("3")
	if h.app.section != secSources {
		t.Fatalf("section = %v", h.app.section)
	}
	h.press("space")
	if entry, ok := h.app.catalog.Find(server.URL + "/a"); !ok || entry.Enabled {
		t.Fatalf("甲源 should be disabled in catalog: %+v ok=%v", entry, ok)
	}
	h.press("1")
	plain := h.plainView()
	assertContains(t, plain, "范围: 仅《甲源》")
	assertContains(t, plain, "已禁用或不可用")
	h.press("/")
	if f.focus != findFocusInput {
		t.Fatalf("focus = %v, want input", f.focus)
	}
	if cmd := h.press("enter"); cmd != nil {
		t.Fatal("disabled scope must not start a network search")
	}
	if !strings.Contains(f.lastErr, "已禁用或不可用") || len(f.groups) != 0 {
		t.Fatalf("disabled scope error=%q groups=%+v", f.lastErr, f.groups)
	}
	assertContains(t, h.plainView(), "当前范围的书源已禁用或不可用")
	if aHits.Load() != 2 {
		t.Fatalf("disabled source was searched: aHits=%d", aHits.Load())
	}

	// Scope chooser now only lists 乙源 plus "all"; choosing all searches 乙源.
	h.press("ctrl+f")
	o = h.app.overlay
	if o == nil || o.id != "scope" || len(o.choices) != 2 {
		t.Fatalf("scope overlay after disable = %+v", o)
	}
	cmd = h.press("enter")
	if cmd == nil {
		t.Fatal("selecting all should search again")
	}
	msg = cmd()
	if msg == nil {
		t.Fatal("all-scope search produced no message")
	}
	h.send(msg)
	if !f.scope.All || len(f.groups) != 1 || f.groups[0].SourceName != "乙源" || bHits.Load() != 2 || aHits.Load() != 2 {
		t.Fatalf("all-scope search state: scope=%+v groups=%+v aHits=%d bHits=%d", f.scope, f.groups, aHits.Load(), bHits.Load())
	}
	assertContains(t, h.plainView(), "范围: 全部已启用（1）")
	assertContains(t, h.plainView(), "乙书")

	// Enter on the disabled source asks to enable-and-search, then switches to
	// find scoped to it with an empty focused input.
	h.press("esc")
	h.press("3")
	h.press("enter")
	o = h.app.overlay
	if o == nil || o.id != "enableSearch" {
		t.Fatalf("disabled source Enter should ask to enable: %+v", o)
	}
	assertContains(t, h.plainView(), "启用并搜索")
	quitCheck := h.press("enter")
	if quitCheck != nil {
		t.Fatalf("unexpected cmd from enable-and-search: %T", quitCheck)
	}
	if entry, ok := h.app.catalog.Find(server.URL + "/a"); !ok || !entry.Enabled {
		t.Fatalf("甲源 should be enabled again: %+v", entry)
	}
	if h.app.section != secFind || f.scope.All || f.scope.SourceName != "甲源" || f.focus != findFocusInput || f.input.Value() != "" {
		t.Fatalf("enable-and-search state: section=%v scope=%+v focus=%v value=%q", h.app.section, f.scope, f.focus, f.input.Value())
	}
	assertContains(t, h.plainView(), "范围: 仅《甲源》")
}

func TestFindBookDraftRangeJumpRefreshSheetAndFrozenTask(t *testing.T) {
	site := newFakeBookSite(t, false)
	outA := t.TempDir()
	h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, func(settings *config.Settings) {
		settings.OutputDir = outA
		settings.EmbedImages = true
		settings.EmbedCover = true
		settings.TXTBOM = false
	})
	h.resize(120, 36)
	searchAndOpenBook(t, h, "测试书")
	f := &h.app.find
	draft := h.app.currentDraft()
	if draft == nil || !draft.Loaded {
		t.Fatalf("draft not loaded: %+v", draft)
	}
	if len(draft.Chapters) != 6 || downloadableCount(draft.Chapters) != 5 || selectedCount(draft) != 5 {
		t.Fatalf("toc=%d downloadable=%d selected=%d", len(draft.Chapters), downloadableCount(draft.Chapters), selectedCount(draft))
	}
	if h.app.notice.kind != "ok" || !strings.Contains(h.app.notice.text, "已加载《测试书》目录，共 6 项") {
		t.Fatalf("load notice = %+v", h.app.notice)
	}
	plain := h.plainView()
	assertViewFits(t, h.view(), 120, 36)
	for _, want := range []string{"找书 › 《测试书》", "作者: 作者甲", "来源: 测试源", "目录 6 项", "[卷]", "已选 5 / 可下载 5 章", "Enter 下载选项", "? 帮助"} {
		assertContains(t, plain, want)
	}

	// Volume rows cannot be toggled.
	h.press("space")
	if selectedCount(draft) != 5 || h.app.notice.kind != "warn" || !strings.Contains(h.app.notice.text, "卷标题不能下载") {
		t.Fatalf("space on volume: selected=%d notice=%+v", selectedCount(draft), h.app.notice)
	}
	h.press("down")
	h.press("space")
	if selectedCount(draft) != 4 || draft.Selected[1] {
		t.Fatalf("space toggle failed: selected=%d map=%v", selectedCount(draft), draft.Selected)
	}
	h.press("n")
	if selectedCount(draft) != 0 {
		t.Fatalf("n did not clear selection: %d", selectedCount(draft))
	}
	h.press("a")
	if selectedCount(draft) != 5 {
		t.Fatalf("a did not select all downloadable chapters: %d", selectedCount(draft))
	}

	// Range selection replaces the selection and skips volume rows.
	h.press("r")
	if h.app.overlay == nil || h.app.overlay.id != "range" {
		t.Fatalf("r did not open range input: %+v", h.app.overlay)
	}
	h.typeText("1-2,6-")
	h.press("enter")
	if h.app.overlay != nil {
		t.Fatalf("valid range left overlay open: %+v", h.app.overlay.errorText)
	}
	if !draft.Selected[1] || !draft.Selected[5] || len(draft.Selected) != 2 {
		t.Fatalf("range selection = %v", draft.Selected)
	}
	assertContains(t, h.app.notice.text, "跳过 1 个卷标题")

	h.press("r")
	h.typeText("99")
	h.press("enter")
	if h.app.overlay == nil || !strings.Contains(h.app.overlay.errorText, "超出范围") {
		t.Fatalf("invalid range should stay open with error: %+v", h.app.overlay)
	}
	assertContains(t, h.plainView(), "超出范围")
	if len(draft.Selected) != 2 {
		t.Fatalf("invalid range changed selection: %v", draft.Selected)
	}
	h.press("esc")
	if h.app.overlay != nil {
		t.Fatal("Esc did not close range overlay")
	}
	h.press("r")
	h.typeText("2-3")
	h.press("enter")
	if !draft.Selected[1] || !draft.Selected[2] || len(draft.Selected) != 2 {
		t.Fatalf("second range selection = %v", draft.Selected)
	}

	// Jump moves the cursor only and validates input.
	h.press("g")
	h.typeText("4")
	h.press("enter")
	if h.app.overlay != nil || draft.Cursor != 3 {
		t.Fatalf("jump 4: overlay=%v cursor=%d", h.app.overlay, draft.Cursor)
	}
	h.press("g")
	h.typeText("99")
	h.press("enter")
	if h.app.overlay == nil || !strings.Contains(h.app.overlay.errorText, "超出范围") {
		t.Fatalf("invalid jump should stay open: %+v", h.app.overlay)
	}
	h.press("esc")
	h.press("g")
	h.typeText("第五章")
	h.press("enter")
	if draft.Cursor != 5 {
		t.Fatalf("title jump cursor = %d, want 5", draft.Cursor)
	}
	h.press("g")
	h.typeText("第一章")
	h.press("enter")
	if draft.Cursor != 1 {
		t.Fatalf("wrapped title jump cursor = %d, want 1", draft.Cursor)
	}
	if selectedCount(draft) != 2 {
		t.Fatalf("jump changed selection: %d", selectedCount(draft))
	}

	// Refresh keeps chapters matched by URL + title and warns about dropped ones.
	h.press("r")
	h.typeText("2-6")
	h.press("enter")
	if selectedCount(draft) != 5 {
		t.Fatalf("select all range = %d", selectedCount(draft))
	}
	site.setPhase(1)
	h.runTOC(h.press("ctrl+r"))
	if len(draft.Chapters) != 6 || draft.Chapters[1].Title != "序章" {
		t.Fatalf("refreshed toc = %+v", draft.Chapters)
	}
	if selectedCount(draft) != 4 || !draft.Selected[2] || !draft.Selected[3] || !draft.Selected[4] || !draft.Selected[5] {
		t.Fatalf("selection after refresh = %v", draft.Selected)
	}
	if h.app.notice.kind != "warn" || !strings.Contains(h.app.notice.text, "1 个已选章节已不存在") {
		t.Fatalf("refresh notice = %+v", h.app.notice)
	}
	// A failed refresh keeps the existing chapters and selection.
	site.setPhase(2)
	h.runTOC(h.press("ctrl+r"))
	if !draft.Loaded || len(draft.Chapters) != 6 || selectedCount(draft) != 4 {
		t.Fatalf("failed refresh damaged draft: loaded=%v chapters=%d selected=%d", draft.Loaded, len(draft.Chapters), selectedCount(draft))
	}
	if h.app.notice.kind != "err" || !strings.Contains(h.app.notice.text, "保留原目录") {
		t.Fatalf("failed refresh notice = %+v", h.app.notice)
	}

	// Switching pages while the book page is open keeps it; Esc returns to
	// results with search context intact, and reopening restores the draft
	// without issuing another TOC request.
	h.press("2")
	h.press("1")
	if f.currentBookKey == "" || !strings.Contains(h.plainView(), "找书 › 《测试书》") {
		t.Fatalf("switching pages lost the open book page: key=%q", f.currentBookKey)
	}
	h.press("esc")
	if f.currentBookKey != "" || !strings.Contains(h.plainView(), "测试书") {
		t.Fatalf("Esc did not return to results: currentBook=%q", f.currentBookKey)
	}
	if f.input.Value() != "测试书" || len(f.groups) != 1 || f.selectedKey == "" {
		t.Fatalf("results context lost: value=%q groups=%d key=%q", f.input.Value(), len(f.groups), f.selectedKey)
	}
	if cmd := h.press("enter"); cmd != nil {
		t.Fatal("reopening a loaded draft should not reload its TOC")
	}
	if h.app.currentDraft() != draft || selectedCount(draft) != 4 || draft.Cursor != 1 {
		t.Fatalf("draft was not restored: draft=%p selected=%d cursor=%d", h.app.currentDraft(), selectedCount(draft), draft.Cursor)
	}

	// Download sheet: zero chapters cannot be confirmed and Esc cancels without
	// touching the chapter selection.
	h.press("n")
	h.press("enter")
	if h.app.overlay == nil || h.app.overlay.kind != overlayDownload || draft.Sheet == nil {
		t.Fatalf("download sheet missing: overlay=%+v sheet=%+v", h.app.overlay, draft.Sheet)
	}
	if !draft.Sheet.TXT || !draft.Sheet.EPUB || !draft.Sheet.Cover || !draft.Sheet.Images || draft.Sheet.OutputDir != outA {
		t.Fatalf("sheet defaults = %+v", draft.Sheet)
	}
	sheetText := h.plainView()
	assertViewFits(t, h.view(), 120, 36)
	for _, want := range []string{"下载《测试书》", "已选        0 / 可下载 5 章", "[x] TXT", "[x] EPUB", "输出目录", "默认值来自设置页", "Enter 开始下载", "Esc 返回"} {
		assertContains(t, sheetText, want)
	}
	// The full output directory wraps instead of losing its tail.
	flat := strings.NewReplacer("│", "", "╭", "", "╮", "", "╰", "", "╯", "", "─", "").Replace(sheetText)
	assertContains(t, strings.Join(strings.Fields(flat), ""), outA)
	h.press("enter")
	if h.app.overlay == nil || draft.Sheet == nil || !strings.Contains(draft.Sheet.Err, "至少勾选一个可下载章节") {
		t.Fatalf("zero chapters confirmation should stay open: overlay=%v sheet=%+v", h.app.overlay, draft.Sheet)
	}
	assertContains(t, h.plainView(), "至少勾选一个可下载章节")
	h.press("esc")
	if h.app.overlay != nil || draft.Sheet != nil {
		t.Fatalf("Esc did not cancel the sheet: overlay=%v sheet=%+v", h.app.overlay, draft.Sheet)
	}

	// Select 第一章 and 第二章 in the refreshed TOC (display positions 3-4).
	h.press("r")
	h.typeText("3-4")
	h.press("enter")
	if selectedCount(draft) != 2 || draft.Chapters[2].Title != "第一章" || draft.Chapters[3].Title != "第二章" {
		t.Fatalf("selection for sheet = %v", draft.Selected)
	}
	h.press("enter")
	if draft.Sheet == nil {
		t.Fatal("sheet not reopened")
	}
	// Toggle TXT off, move to EPUB, toggle EPUB off -> no format selected.
	h.press("space")
	h.press("tab")
	h.press("space")
	if draft.Sheet.TXT || draft.Sheet.EPUB {
		t.Fatalf("expected both formats off: %+v", draft.Sheet)
	}
	assertContains(t, h.plainView(), "（需 EPUB）")
	h.press("tab") // skips disabled cover/image rows and lands on output directory
	if draft.Sheet.Cursor != 4 {
		t.Fatalf("cursor after tab = %d, want 4", draft.Sheet.Cursor)
	}
	h.press("enter")
	if h.app.overlay == nil || !strings.Contains(draft.Sheet.Err, "至少选择一种导出格式") {
		t.Fatalf("zero formats should stay open: overlay=%v sheet=%+v", h.app.overlay, draft.Sheet)
	}
	assertContains(t, h.plainView(), "至少选择一种导出格式")
	h.press("tab") // output directory -> TXT
	h.press("tab") // TXT -> EPUB
	h.press("space")
	if !draft.Sheet.EPUB || draft.Sheet.TXT {
		t.Fatalf("expected EPUB only: %+v", draft.Sheet)
	}
	// Confirm: creates a task with frozen export options and jumps to downloads.
	if cmd := h.press("enter"); cmd != nil {
		t.Fatalf("confirm should not return a background command: %T", cmd)
	}
	if h.app.overlay != nil || draft.Sheet != nil {
		t.Fatalf("overlay not closed after confirm: %v sheet=%+v", h.app.overlay, draft.Sheet)
	}
	if h.app.section != secDownloads {
		t.Fatalf("section after confirm = %v, want downloads", h.app.section)
	}
	if len(h.app.tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(h.app.tasks))
	}
	task := h.app.tasks[0]
	if h.app.downloads.selectedID != task.ID {
		t.Fatalf("new task not selected: selected=%d want=%d", h.app.downloads.selectedID, task.ID)
	}
	if task.Formats.TXT || !task.Formats.EPUB {
		t.Fatalf("task formats = %+v", task.Formats)
	}
	if task.ExportOptions == nil {
		t.Fatal("task must freeze export options")
	}
	if task.ExportOptions.OutputDir != outA || task.ExportOptions.TXTBOM || !task.ExportOptions.EmbedImages || !task.ExportOptions.EmbedCover || task.ExportOptions.ImageMaxMiB != h.app.savedSettings.ImageMaxMiB {
		t.Fatalf("frozen options = %+v", task.ExportOptions)
	}
	if len(task.Chapters) != 2 || task.Chapters[0].Title != "第一章" || task.Chapters[1].Title != "第二章" {
		t.Fatalf("task chapters = %+v", task.Chapters)
	}
	if !strings.HasSuffix(task.Chapters[0].URL, "/s/c/1") || !strings.HasSuffix(task.Chapters[1].URL, "/s/c/2") {
		t.Fatalf("task chapter urls = %+v", task.Chapters)
	}
	if !strings.HasSuffix(task.Chapters[0].NextURL, "/s/c/2") || !strings.HasSuffix(task.Chapters[1].NextURL, "/s/c/3") {
		t.Fatalf("task chapter next urls = %+v", task.Chapters)
	}
	if task.Book.Name != "测试书" || task.Book.SourceName != "测试源" {
		t.Fatalf("task book = %+v", task.Book)
	}
	// Sheet-only toggles never leak into saved defaults.
	if h.app.savedSettings.DefaultTXT != true || h.app.savedSettings.DefaultEPUB != true || h.app.savedSettings.OutputDir != outA {
		t.Fatalf("saved settings were modified by sheet: %+v", h.app.savedSettings)
	}
	plain = h.plainView()
	assertViewFits(t, h.view(), 120, 36)
	assertContains(t, plain, "测试书")
	assertContains(t, plain, "… 排队")
	assertContains(t, plain, "EPUB")
}

func TestDownloadSheetEnqueueFailureKeepsPanelAndSelection(t *testing.T) {
	site := newFakeBookSite(t, false)
	h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, nil)
	h.resize(120, 36)
	searchAndOpenBook(t, h, "测试书")
	draft := h.app.currentDraft()
	h.manager.Close() // closed manager rejects enqueue

	h.press("enter")
	if h.app.overlay == nil || draft.Sheet == nil {
		t.Fatal("sheet did not open")
	}
	h.press("enter")
	if h.app.overlay == nil || draft.Sheet == nil {
		t.Fatal("failed creation must keep the panel open")
	}
	if !strings.Contains(draft.Sheet.Err, "创建任务失败") || !strings.Contains(draft.Sheet.Err, "未能加入下载队列") {
		t.Fatalf("sheet error = %q", draft.Sheet.Err)
	}
	if selectedCount(draft) != 5 {
		t.Fatalf("chapter selection lost: %d", selectedCount(draft))
	}
	tasks, err := h.st.ListTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("failed enqueue left a task behind: %+v", tasks)
	}
	if h.app.section != secFind {
		t.Fatalf("section changed after failed creation: %v", h.app.section)
	}
	assertContains(t, h.plainView(), "未能加入下载队列")
}

func TestTOCLoadFailureRetryAndCancel(t *testing.T) {
	t.Run("failure then retry", func(t *testing.T) {
		site := newFakeBookSite(t, false)
		site.setPhase(2)
		h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, nil)
		h.resize(60, 18)
		h.typeText("测试书")
		h.drainSearch(h.press("enter"))
		h.runTOC(h.press("enter"))
		draft := h.app.currentDraft()
		if draft == nil || draft.Loaded || !strings.Contains(draft.Err, "加载目录失败") || !strings.Contains(draft.Err, "目录暂时不可用") {
			t.Fatalf("failed draft = %+v", draft)
		}
		plain := h.plainView()
		assertViewFits(t, h.view(), 60, 18)
		assertContains(t, plain, "加载目录失败")
		assertContains(t, plain, "目录暂时不可用")
		assertContains(t, plain, "Ctrl+R 重试")
		site.setPhase(0)
		h.runTOC(h.press("ctrl+r"))
		if !draft.Loaded || draft.Err != "" || selectedCount(draft) != 5 {
			t.Fatalf("retry did not load TOC: loaded=%v err=%q selected=%d", draft.Loaded, draft.Err, selectedCount(draft))
		}
	})

	t.Run("cancel loading then reopen", func(t *testing.T) {
		site := newFakeBookSite(t, true)
		h := newHarness(t, []sourceFile{{"s.json", site.sourceJSON(t)}}, nil)
		h.resize(80, 24)
		h.typeText("测试书")
		h.drainSearch(h.press("enter"))
		cmd := h.press("enter")
		if cmd == nil {
			t.Fatal("opening book did not start TOC load")
		}
		draft := h.app.currentDraft()
		if draft == nil || !draft.Loading || draft.Loaded {
			t.Fatalf("draft should be loading: %+v", draft)
		}
		assertContains(t, h.plainView(), "正在加载目录")
		done := make(chan tea.Msg, 1)
		go func() { done <- cmd() }()
		h.press("esc")
		if h.app.find.currentBookKey != "" || draft.Loading {
			t.Fatalf("Esc did not cancel loading: book=%q loading=%v", h.app.find.currentBookKey, draft.Loading)
		}
		site.releaseTOC()
		select {
		case msg := <-done:
			h.send(msg)
		case <-time.After(2 * time.Second):
			t.Fatal("TOC command did not return after cancel")
		}
		if draft.Loaded {
			t.Fatal("late TOC result was applied after cancel")
		}
		// Reopen the same book; the request now succeeds and loads normally.
		h.runTOC(h.press("enter"))
		if !draft.Loaded || selectedCount(draft) != 5 {
			t.Fatalf("reopen did not load TOC: loaded=%v selected=%d", draft.Loaded, selectedCount(draft))
		}
	})
}

func TestPreserveSelectionMatchesURLAndTitleOccurrences(t *testing.T) {
	oldChapters := []engine.Chapter{
		{Index: 0, Title: "第一章", URL: "u1"},
		{Index: 1, Title: "特别章", URL: "u2"},
		{Index: 2, Title: "特别章", URL: "u2"},
		{Index: 3, Title: "第二章", URL: "u3"},
	}
	oldSelected := map[int]bool{0: true, 1: true, 2: true, 3: true}
	newChapters := []engine.Chapter{
		{Index: 0, Title: "序章", URL: "u0"},
		{Index: 1, Title: "第一章", URL: "u1"},
		{Index: 2, Title: "特别章", URL: "u2"},
		{Index: 3, Title: "特别章", URL: "u2"},
		{Index: 4, Title: "第二章", URL: "u3"},
	}
	selected, dropped := preserveSelection(oldChapters, oldSelected, newChapters)
	if dropped != 0 {
		t.Fatalf("dropped = %d, want 0", dropped)
	}
	if selected[0] || !selected[1] || !selected[2] || !selected[3] || !selected[4] {
		t.Fatalf("selected = %v", selected)
	}
	// A removed chapter is dropped from the selection and counted.
	oldSelected = map[int]bool{0: true, 3: true}
	newChapters = []engine.Chapter{
		{Index: 0, Title: "序章", URL: "u0"},
		{Index: 1, Title: "第一章", URL: "u1"},
	}
	selected, dropped = preserveSelection(oldChapters, oldSelected, newChapters)
	if dropped != 1 || len(selected) != 1 || !selected[1] {
		t.Fatalf("dropped=%d selected=%v", dropped, selected)
	}
}
