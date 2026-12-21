package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFormatIntroAuthorAndCanRename(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/s":
			_, _ = w.Write([]byte(`<div class="item"><a href="/book/1">原名</a><span class="author">作者：某人 著</span><span class="intro">简介<br>第一段&nbsp;&nbsp;第二段</span></div>`))
		case "/book/1":
			_, _ = w.Write([]byte(`<h1 property="book_name">原名</h1><meta property="author" content="作者: 新作者"><div class="html-intro">&lt;usehtml&gt;保留&lt;/usehtml&gt;</div>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	base := `{
		"bookSourceUrl": "` + server.URL + `",
		"bookSourceName": "简介源",
		"searchUrl": "/s?q={{key}}",
		"ruleSearch": {"bookList": "class.item", "name": "tag.a@text", "author": "class.author@text", "intro": "class.intro@text", "bookUrl": "tag.a@href"}
	}`
	session := newTestSession(t, mustTestSource(t, base))
	books, err := session.Search(context.Background(), "x")
	if err != nil || len(books) != 1 {
		t.Fatalf("search = %+v err=%v", books, err)
	}
	book := books[0]
	if book.Author != "某人" {
		t.Fatalf("author = %q", book.Author)
	}
	if book.Intro != "简介 第一段 第二段" {
		t.Fatalf("intro = %q", book.Intro)
	}

	// Without canReName, detail rules cannot overwrite the existing name.
	rawNoRename := `{
		"bookSourceUrl": "` + server.URL + `",
		"bookSourceName": "不改名源",
		"ruleBookInfo": {"name": "[property$=book_name]@text", "author": "[property$=author]@content"}
	}`
	noRename := newTestSession(t, mustTestSource(t, rawNoRename))
	existing := Book{BookURL: server.URL + "/book/1", Name: "搜索名", Author: "搜索作者"}
	got, _, _, err := noRename.BookInfo(context.Background(), existing, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "搜索名" || got.Author != "搜索作者" {
		t.Fatalf("without canReName = %+v", got)
	}
	rawRename := strings.Replace(rawNoRename, `"ruleBookInfo": {`, `"ruleBookInfo": {"canReName": true, `, 1)
	canRename := newTestSession(t, mustTestSource(t, rawRename))
	got2, _, _, err := canRename.BookInfo(context.Background(), existing, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got2.Name != "原名" || got2.Author != "新作者" {
		t.Fatalf("with canReName = %+v", got2)
	}

	rawUseHTML := `{
		"bookSourceUrl": "` + server.URL + `",
		"bookSourceName": "usehtml源",
		"ruleBookInfo": {"intro": "class.html-intro@html"}
	}`
	useHTML := newTestSession(t, mustTestSource(t, rawUseHTML))
	got3, _, _, err := useHTML.BookInfo(context.Background(), Book{BookURL: server.URL + "/book/1"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got3.Intro != "<usehtml>保留</usehtml>" {
		t.Fatalf("usehtml intro = %q", got3.Intro)
	}
}

func TestJSGetStringAndSourceGetVariableMap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/s":
			_, _ = w.Write([]byte(`<div class="item"><a href="/b/1">标题A</a><span class="x" data-id="42">描述</span></div>`))
		default:
			_, _ = w.Write([]byte(`<div id="content">正文</div>`))
		}
	}))
	defer server.Close()
	// Use a JSON URL-rule path where java.getString(..., isUrl?) stays plain text.
	src := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "getString源",
		"searchUrl": "/s?q={{key}}",
		"ruleSearch": {
			"bookList": "<js>java.getElements('class.item')</js>",
			"name": "tag.a@text",
			"bookUrl": "tag.a@href",
			"intro": "<js>source.put('token','abc'); java.getString('class.x@attr(data-id)', result)</js>"
		},
		"ruleToc": {
			"chapterList": "<js>source.put('token','abc'); java.getElements('li')</js>",
			"chapterName": "text",
			"chapterUrl": "a@href"
		},
		"ruleContent": {"content": "<js>source.get('token') + ':' + source.getVariableMap().token</js>"}
	}`)
	session := newTestSession(t, src)
	books, err := session.Search(context.Background(), "x")
	if err != nil || len(books) != 1 {
		t.Fatalf("search = %+v err=%v", books, err)
	}
	if books[0].Name != "标题A" || books[0].Intro != "42" {
		t.Fatalf("book = %+v", books[0])
	}
	if got := session.SourceKV()["token"]; got != "abc" {
		t.Fatalf("source kv = %#v", session.SourceKV())
	}
}
