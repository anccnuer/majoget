package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPutGetAndInitElement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/book/1":
			_, _ = w.Write([]byte(`<html><head>
			<meta property="book_name" content="变量之书">
			<meta property="author" content="变量作者">
			</head><body><div class="main"><span class="intro">简介内容</span></div></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	src := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "变量源",
		"searchUrl": "/s?q={{key}}",
		"ruleSearch": {"bookList": ".item", "name": "tag.a@text", "bookUrl": "tag.a@href"},
		"ruleBookInfo": {
			"init": "@put:{n:\"[property$=book_name]@content\",a:\"[property$=author]@content\"}",
			"name": "@get:{n}",
			"author": "@get:{a}",
			"tocUrl": "<js>baseUrl.replace('/book/','/toc/')</js>"
		}
	}`)
	session := newTestSession(t, src)
	book, _, _, err := session.BookInfo(context.Background(), Book{BookURL: server.URL + "/book/1"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if book.Name != "变量之书" || book.Author != "变量作者" || book.TOCURL != server.URL+"/toc/1" {
		t.Fatalf("book = %+v", book)
	}

	src2 := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "init元素源",
		"ruleBookInfo": {
			"init": "class.main",
			"intro": "class.intro@text",
			"name": "<js>result</js>"
		}
	}`)
	session2 := newTestSession(t, src2)
	book2, _, _, err := session2.BookInfo(context.Background(), Book{BookURL: server.URL + "/book/1"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if book2.Intro != "简介内容" {
		t.Fatalf("book2 = %+v", book2)
	}
}

func TestItemSrcBindingAndJSONAutoDetection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/html" {
			_, _ = w.Write([]byte(`<ul><li class="item"><a href="/b/1">书名一</a><span class="nick">作者甲</span></li></ul>`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"items":[{"title":"接口书","writer":"接口作者"}]}}`))
	}))
	defer server.Close()

	src := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "src源",
		"searchUrl": "/html?q={{key}}",
		"ruleSearch": {
			"bookList": "class.item",
			"name": "tag.a@text",
			"author": "<js>src.select('span.nick').first().text()</js>",
			"bookUrl": "tag.a@href"
		}
	}`)
	session := newTestSession(t, src)
	books, err := session.Search(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].Author != "作者甲" {
		t.Fatalf("src binding books = %+v", books)
	}

	srcJSON := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "JSON自动源",
		"searchUrl": "/json?q={{key}}",
		"ruleSearch": {
			"bookList": "data.items",
			"name": "title",
			"author": "writer",
			"bookUrl": "<js>'/b/' + result.title</js>"
		}
	}`)
	jsonSession := newTestSession(t, srcJSON)
	jsonBooks, err := jsonSession.Search(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(jsonBooks) != 1 || jsonBooks[0].Name != "接口书" || jsonBooks[0].Author != "接口作者" {
		t.Fatalf("json auto books = %+v", jsonBooks)
	}
}

func TestRegexListRuleAndCaptureGroups(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<div class="list"><a href="/book/1">第一本</a><a href="/book/2">第二本</a></div>`))
	}))
	defer server.Close()
	src := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "正则源",
		"searchUrl": "/search?q={{key}}",
		"ruleSearch": {
			"bookList": ":(<a[^>]*href=\"([^\"]+)\"[^>]*>([^<]+)</a>)",
			"name": "$3",
			"bookUrl": "$2"
		}
	}`)
	session := newTestSession(t, src)
	books, err := session.Search(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 2 || books[0].Name != "第一本" || books[0].BookURL != server.URL+"/book/1" || books[1].Name != "第二本" {
		t.Fatalf("regex books = %+v", books)
	}
}

func TestMultiPageTOCAndContent(t *testing.T) {
	var extraHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/toc/1":
			_, _ = w.Write([]byte(`<ul><li><a href="/c/1">第一章</a></li></ul><js-next></js-next>`))
		case "/toc/2":
			_, _ = w.Write([]byte(`<ul><li><a href="/c/2">第二章</a></li></ul>`))
		case "/toc/3":
			_, _ = w.Write([]byte(`<ul><li><a href="/c/3">第三章</a></li></ul>`))
		case "/c/1":
			if r.URL.Query().Get("page") == "2" {
				_, _ = w.Write([]byte(`<div id="content">第二页</div>`))
				return
			}
			if r.URL.Query().Get("page") == "3" {
				_, _ = w.Write([]byte(`<div id="content">第三页</div>`))
				return
			}
			_, _ = w.Write([]byte(`<div id="content">第一页</div>`))
		default:
			extraHits.Add(1)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	src := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "多页源",
		"searchUrl": "/search?q={{key}}",
		"ruleSearch": {"bookList": ".item", "name": "tag.a@text", "bookUrl": "tag.a@href"},
		"ruleToc": {
			"chapterList": "li",
			"chapterName": "tag.a@text",
			"chapterUrl": "tag.a@href",
			"nextTocUrl": "<js>baseUrl.endsWith('/toc/1') ? ['/toc/2','/toc/3'] : ''</js>"
		},
		"ruleContent": {
			"content": "id.content@text",
			"nextContentUrl": "<js>baseUrl.endsWith('/c/1') && !baseUrl.includes('page=') ? ['/c/1?page=2','/c/1?page=3'] : ''</js>"
		}
	}`)
	session := newTestSession(t, src)
	book := Book{BookURL: server.URL + "/book/1", TOCURL: server.URL + "/toc/1"}
	chapters, err := session.TOC(context.Background(), &book, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 3 || chapters[2].Title != "第三章" {
		t.Fatalf("toc = %+v", chapters)
	}
	content, err := session.ChapterContent(context.Background(), book, chapters[0], chapters[1].URL)
	if err != nil {
		t.Fatal(err)
	}
	html := content.HTML()
	if len(content.Pages) != 3 || !strings.Contains(html, "第一页") || !strings.Contains(html, "第二页") || !strings.Contains(html, "第三页") {
		t.Fatalf("content pages=%d html=%q", len(content.Pages), html)
	}
	if extraHits.Load() != 0 {
		t.Fatalf("unexpected extra hits %d", extraHits.Load())
	}
}

func TestFormatJSAndJSoupJavaGetElements(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/toc":
			_, _ = w.Write([]byte(`<ul><li><a href="/c/1">第一章</a></li><li><a href="/c/2">第二章</a></li></ul>`))
		case "/toc-jsoup":
			_, _ = w.Write([]byte(`<ul><li><a href="/c/1">第一章</a></li><li><a href="/c/2">第二章</a></li></ul>`))
		case "/toc-getelements":
			_, _ = w.Write([]byte(`<ul><li><a href="/c/1">第一章</a></li><li><a href="/c/2">第二章</a></li></ul>`))
		case "/api/raw":
			_, _ = w.Write([]byte(`<div id="content"><p>来自ajax</p></div>`))
		default:
			if strings.HasSuffix(r.URL.Path, "/api/raw") {
				_, _ = w.Write([]byte(`<div id="content"><p>来自ajax</p></div>`))
				return
			}
			if strings.HasPrefix(r.URL.Path, "/c/") {
				_, _ = w.Write([]byte(`<div id="content"><p>正文</p></div>`))
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// Legado formatJs semantics (per chapter).
	src := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "format源",
		"searchUrl": "/s?q={{key}}",
		"ruleSearch": {"bookList": ".item", "name": "tag.a@text", "bookUrl": "tag.a@href"},
		"ruleToc": {
			"chapterList": "li",
			"chapterName": "tag.a@text",
			"chapterUrl": "tag.a@href",
			"formatJs": "index + ':' + title"
		}
	}`)
	session := newTestSession(t, src)
	book := Book{BookURL: server.URL + "/b/1", TOCURL: server.URL + "/toc"}
	chapters, err := session.TOC(context.Background(), &book, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 2 || chapters[0].Title != "1:第一章" || chapters[1].Title != "2:第二章" {
		t.Fatalf("formatJs chapters = %+v", chapters)
	}

	// chapters-array formatJs extension (dedupe by URL).
	srcArr := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "format数组源",
		"ruleToc": {
			"chapterList": "li",
			"chapterName": "tag.a@text",
			"chapterUrl": "tag.a@href",
			"formatJs": "var out=[]; for (var i=0;i<chapters.length;i++){ if (chapters[i].url.indexOf('/c/2')<0) out.push(chapters[i]); } chapters=out;"
		}
	}`)
	sessionArr := newTestSession(t, srcArr)
	bookArr := Book{BookURL: server.URL + "/b/1", TOCURL: server.URL + "/toc"}
	chaptersArr, err := sessionArr.TOC(context.Background(), &bookArr, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(chaptersArr) != 1 || chaptersArr[0].Title != "第一章" {
		t.Fatalf("formatJs array chapters = %+v", chaptersArr)
	}

	// org.jsoup and java.getElements returning DOM elements in an array.
	for _, tc := range []struct{ name, listRule string }{
		{"jsoup", `<js>var es=org.jsoup.Jsoup.parse(String(result)).select('a');var out=[];for(var i=0;i<es.size();i++){out.push(es.get(i));}out</js>`},
		{"getelements", `<js>var es=java.getElements('tag.li@tag.a');var out=[];for(var i=0;i<es.size();i++){out.push(es.get(i));}out</js>`},
	} {
		raw := `{
			"bookSourceUrl": "` + server.URL + `",
			"bookSourceName": "` + tc.name + `源",
			"ruleToc": {"chapterList": ` + quoteJSON(tc.listRule) + `, "chapterName": "@text", "chapterUrl": "@href"}
		}`
		s := newTestSession(t, mustTestSource(t, raw))
		b := Book{BookURL: server.URL + "/b/1", TOCURL: server.URL + "/toc"}
		ch, err := s.TOC(context.Background(), &b, "", "")
		if err != nil {
			t.Fatalf("%s toc error: %v", tc.name, err)
		}
		if len(ch) != 2 || ch[1].URL != server.URL+"/c/2" {
			t.Fatalf("%s chapters = %+v", tc.name, ch)
		}
	}

	// java.ajax inside a content JS script.
	srcAjax := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "ajax源",
		"ruleContent": {"content": "<js>var h=String(java.ajax(baseUrl + '/api/raw')); org.jsoup.Jsoup.parse(h).select('#content').first().html()</js>"}
	}`)
	sessionAjax := newTestSession(t, srcAjax)
	content, err := sessionAjax.ChapterContent(context.Background(), Book{BookURL: server.URL + "/b/1"}, Chapter{URL: server.URL + "/c/1"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content.HTML(), "来自ajax") {
		t.Fatalf("ajax content = %q", content.HTML())
	}
}

func quoteJSON(text string) string {
	encoded := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(text)
	return `"` + encoded + `"`
}

func TestPostEncodingBodyJSSourceKVAndRedirectBase(t *testing.T) {
	var gotFormBody atomic.Value
	var gotContentType atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/search":
			data := make([]byte, r.ContentLength)
			_, _ = r.Body.Read(data)
			gotFormBody.Store(string(data))
			gotContentType.Store(r.Header.Get("Content-Type"))
			_, _ = w.Write([]byte(`<div class="item"><a href="/b/1">搜索结果</a></div>`))
		case r.URL.Path == "/fixed":
			_, _ = w.Write([]byte(`<div class="item"><a href="/b/1">OLD</a></div>`))
		case r.URL.Path == "/cat":
			_, _ = w.Write([]byte(`<div class="item"><a href="/b/1">源变量</a></div>`))
		case r.URL.Path == "/book/start":
			http.Redirect(w, r, "/final/book/1", http.StatusFound)
		case r.URL.Path == "/final/book/1":
			_, _ = w.Write([]byte(`<html><body><h1 class="name">重定向书</h1><a class="toc" href="toc.html">目录</a></body></html>`))
		case r.URL.Path == "/c/1":
			_, _ = w.Write([]byte(`<div id="content">正文一</div>`))
		case r.URL.Path == "/sub":
			_, _ = w.Write([]byte(`<p>副文内容</p>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// POST GBK static + templated values.
	srcPost := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "POST源",
		"searchUrl": "/search,{\"method\":\"POST\",\"body\":\"submit=搜索&k={{key}}\",\"charset\":\"gbk\"}",
		"ruleSearch": {"bookList": "class.item", "name": "tag.a@text", "bookUrl": "tag.a@href"}
	}`)
	postSession := newTestSession(t, srcPost)
	if books, err := postSession.Search(context.Background(), "斗破"); err != nil || len(books) != 1 {
		t.Fatalf("post search books=%+v err=%v", books, err)
	}
	wantBody := "submit=%CB%D1%CB%F7&k=%B6%B7%C6%C6"
	if gotFormBody.Load() != wantBody {
		t.Fatalf("form body = %q want %q", gotFormBody.Load(), wantBody)
	}
	if ct, _ := gotContentType.Load().(string); !strings.Contains(ct, "application/x-www-form-urlencoded") {
		t.Fatalf("content type = %q", ct)
	}

	// bodyJs transforms the response body before rule parsing.
	srcBodyJS := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "bodyJs源",
		"searchUrl": "/fixed?q={{key}},{\"bodyJs\":\"result.replace('OLD','NEW')\"}",
		"ruleSearch": {"bookList": "class.item", "name": "tag.a@text", "bookUrl": "tag.a@href"}
	}`)
	bodyJSSession := newTestSession(t, srcBodyJS)
	books, err := bodyJSSession.Search(context.Background(), "x")
	if err != nil || len(books) != 1 || books[0].Name != "NEW" {
		t.Fatalf("bodyJs books=%+v err=%v", books, err)
	}

	// source.put/get persists in the session's keyed source variables.
	srcKV := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "KV源",
		"searchUrl": "/cat?q={{key}}",
		"ruleSearch": {
			"bookList": "class.item",
			"name": "<js>source.put('token','abc'); source.get('token') === 'abc' ? 'ok' : 'fallback'</js>",
			"bookUrl": "tag.a@href"
		}
	}`)
	kvSession := newTestSession(t, srcKV)
	kvBooks, err := kvSession.Search(context.Background(), "x")
	if err != nil || len(kvBooks) != 1 || kvBooks[0].Name != "ok" {
		t.Fatalf("kv books=%+v err=%v", kvBooks, err)
	}
	if kvSession.SourceKV()["token"] != "abc" {
		t.Fatalf("source kv = %#v", kvSession.SourceKV())
	}

	// baseUrl stays the original URL while relative links resolve against the
	// redirect target.
	srcRedirect := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "重定向源",
		"ruleBookInfo": {
			"name": "<js>baseUrl</js>",
			"tocUrl": "class.toc@href"
		}
	}`)
	redirectSession := newTestSession(t, srcRedirect)
	infoBook, _, pageURL, err := redirectSession.BookInfo(context.Background(), Book{BookURL: server.URL + "/book/start"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if pageURL != server.URL+"/final/book/1" || infoBook.TOCURL != server.URL+"/final/book/toc.html" {
		t.Fatalf("redirect urls page=%q toc=%q", pageURL, infoBook.TOCURL)
	}
	if infoBook.Name != server.URL+"/book/start" {
		t.Fatalf("js baseUrl = %q", infoBook.Name)
	}

	// subContent fetch + joined replaceRegex.
	srcSub := mustTestSource(t, `{
		"bookSourceUrl": "`+server.URL+`",
		"bookSourceName": "副文源",
		"ruleContent": {
			"content": "id.content@html",
			"subContent": "<js>baseUrl.substring(0, baseUrl.indexOf('/c/')) + '/sub'</js>",
			"replaceRegex": "##正文##"
		}
	}`)
	subSession := newTestSession(t, srcSub)
	content, err := subSession.ChapterContent(context.Background(), Book{BookURL: server.URL + "/b/1"}, Chapter{URL: server.URL + "/c/1"}, "")
	if err != nil {
		t.Fatal(err)
	}
	html := content.HTML()
	if strings.Contains(html, "正文") || !strings.Contains(html, "副文内容") {
		t.Fatalf("sub/replace content = %q", html)
	}
}
