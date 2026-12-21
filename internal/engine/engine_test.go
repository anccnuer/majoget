package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"legado-tui/internal/netx"
	"legado-tui/internal/rule"
	"legado-tui/internal/source"
)

const testSourceJSON = `{
  "bookSourceUrl": "https://source.test",
  "bookSourceName": "测试源",
  "searchUrl": "/search?q={{key}}",
  "ruleSearch": {
    "bookList": "class.result@tag.li",
    "name": "tag.a@text",
    "author": "class.author@text",
    "bookUrl": "tag.a@href"
  },
  "ruleBookInfo": {
    "name": "class.name@text",
    "author": "class.author@text",
    "intro": "class.intro@text",
    "coverUrl": "class.cover@src",
    "tocUrl": "class.toc@href"
  },
  "ruleToc": {
    "chapterList": "class.chapters@tag.li",
    "chapterName": "tag.a@text",
    "chapterUrl": "tag.a@href",
    "nextTocUrl": "class.next@href"
  },
  "ruleContent": {
    "content": "id.content@html",
    "nextContentUrl": "class.next@href",
    "replaceRegex": "##广告##"
  }
}`

func mustTestSource(t *testing.T, raw string) *source.BookSource {
	t.Helper()
	var src source.BookSource
	if err := json.Unmarshal([]byte(raw), &src); err != nil {
		t.Fatal(err)
	}
	return &src
}

func newTestSession(t *testing.T, src *source.BookSource) *Session {
	t.Helper()
	client, err := netx.NewClient(src.BookSourceURL, src.HeaderMap(), netx.NewJar(), netx.Config{
		Timeout: 5 * time.Second, MaxBytes: 1 << 20, SourceConcurrency: 2, RetryBaseDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return NewSession(src, client, rule.New())
}

func TestHTMLSourceSearchInfoTOCAndContent(t *testing.T) {
	var c3Hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "测试" {
			http.Error(w, "keyword was not encoded correctly", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`<div class="result"><ul>
			<li><a href="/book/1">测试书</a><span class="author">作者甲</span></li>
			<li><a href="/book/2">第二本</a><span class="author">作者乙</span></li>
		</ul></div>`))
	})
	mux.HandleFunc("/book/1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body>
			<h1 class="name">测试书</h1><span class="author">作者甲</span>
			<img class="cover" src="/cover.jpg"><p class="intro">一本书的简介</p>
			<a class="toc" href="/toc/1">目录</a>
		</body></html>`))
	})
	mux.HandleFunc("/toc/1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(`<ul class="chapters">
				<li><a href="/book/1/c/2">第二章 继续</a></li>
				<li><a href="/book/1/c/3">第三章 结束</a></li>
			</ul>`))
			return
		}
		_, _ = w.Write([]byte(`<ul class="chapters">
			<li><a href="/book/1/c/1">第一章 开始</a></li>
			<li><a href="/book/1/c/2">第二章 继续</a></li>
		</ul><a class="next" href="/toc/1?page=2">下一页</a>`))
	})
	mux.HandleFunc("/book/1/c/1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(`<div id="content"><p>第一段续。</p></div>`))
			return
		}
		_, _ = w.Write([]byte(`<div id="content"><p>第一段。</p><p>广告</p></div><a class="next" href="/book/1/c/1?page=2">下一页</a>`))
	})
	mux.HandleFunc("/book/1/c/2", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<div id="content"><p>第二章正文。</p></div><a class="next" href="/book/1/c/3">下一章</a>`))
	})
	mux.HandleFunc("/book/1/c/3", func(w http.ResponseWriter, r *http.Request) {
		c3Hits.Add(1)
		_, _ = w.Write([]byte(`<div id="content"><p>第三章正文。</p></div>`))
	})
	mux.HandleFunc("/cover.jpg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("not really a jpeg"))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	src := mustTestSource(t, strings.ReplaceAll(testSourceJSON, "https://source.test", server.URL))
	session := newTestSession(t, src)
	ctx := context.Background()

	books, err := session.Search(ctx, "测试")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 2 || books[0].Name != "测试书" || books[0].Author != "作者甲" || books[0].BookURL != server.URL+"/book/1" {
		t.Fatalf("search books = %+v", books)
	}

	book, body, bodyURL, err := session.BookInfo(ctx, books[0], "", "")
	if err != nil {
		t.Fatal(err)
	}
	if book.Name != "测试书" || book.Author != "作者甲" || book.Intro != "一本书的简介" ||
		book.CoverURL != server.URL+"/cover.jpg" || book.TOCURL != server.URL+"/toc/1" {
		t.Fatalf("book info = %+v", book)
	}
	if body == "" || bodyURL != server.URL+"/book/1" {
		t.Fatalf("info body/url = %q %q", body, bodyURL)
	}

	chapters, err := session.TOC(ctx, &book, body, bodyURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 3 || chapters[0].Title != "第一章 开始" || chapters[2].URL != server.URL+"/book/1/c/3" {
		t.Fatalf("chapters = %+v", chapters)
	}
	for i, chapter := range chapters {
		if chapter.Index != i {
			t.Fatalf("chapter index = %d, want %d: %+v", chapter.Index, i, chapter)
		}
	}

	content, err := session.ChapterContent(ctx, book, chapters[0], chapters[1].URL)
	if err != nil {
		t.Fatal(err)
	}
	html := content.HTML()
	if len(content.Pages) != 2 || !strings.Contains(html, "第一段。") || !strings.Contains(html, "第一段续。") || strings.Contains(html, "广告") {
		t.Fatalf("content = %q pages=%d", html, len(content.Pages))
	}

	second, err := session.ChapterContent(ctx, book, chapters[1], chapters[2].URL)
	if err != nil {
		t.Fatal(err)
	}
	if c3Hits.Load() != 0 || len(second.Pages) != 1 || !strings.Contains(second.HTML(), "第二章正文") {
		t.Fatalf("next chapter was fetched as content pagination: hits=%d pages=%d html=%q", c3Hits.Load(), len(second.Pages), second.HTML())
	}
}

func TestJSONSearchWithDirectKeysAndScriptURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/search" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"items":[{"title":"接口之书","writer":"某人","id":"77"}]}}`))
	}))
	defer server.Close()
	src := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "接口源",
		"searchUrl": "/json/search?q={{key}}",
		"ruleSearch": {
			"bookList": "$.data.items",
			"name": "title",
			"author": "writer",
			"bookUrl": "@js:'/json/book/' + result.id"
		}
	}`)
	session := newTestSession(t, src)
	books, err := session.Search(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].Name != "接口之书" || books[0].Author != "某人" || books[0].BookURL != server.URL+"/json/book/77" {
		t.Fatalf("json search = %+v", books)
	}
}

func TestErrorsCarryStageAndUnsupportedCapability(t *testing.T) {
	src := mustTestSource(t, `{
		"bookSourceUrl": "https://source.test", "bookSourceName": "缺规则源",
		"searchUrl": "/s?q={{key}}", "ruleSearch": {"bookList": ".item", "name": "tag.a@text"}
	}`)
	session := newTestSession(t, src)
	_, err := session.ChapterContent(context.Background(), Book{Name: "x"}, Chapter{URL: "https://source.test/c/1"}, "")
	var stageErr *StageError
	if !errors.As(err, &stageErr) || stageErr.Stage != StageContent {
		t.Fatalf("content error = %v", err)
	}

	src.RuleContent = &source.ContentRule{Content: "id.content@html", WebJS: "window.x=1"}
	_, err = session.ChapterContent(context.Background(), Book{Name: "x"}, Chapter{URL: "https://source.test/c/1"}, "")
	var unsupported *rule.UnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("webJs error = %v, want UnsupportedError", err)
	}

	mainJSSource := &source.BookSource{BookSourceURL: "https://x.test", BookSourceName: "脚本源", MainJS: "function search(){}"}
	mainJSSession := newTestSession(t, mainJSSource)
	_, err = mainJSSession.Search(context.Background(), "x")
	if !errors.As(err, &unsupported) {
		t.Fatalf("mainJs search error = %v, want UnsupportedError", err)
	}
}
