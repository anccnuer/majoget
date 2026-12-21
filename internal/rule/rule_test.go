package rule

import (
	"errors"
	"strings"
	"testing"
	"time"

	"legado-tui/internal/jsenv"
)

const sampleHTML = `<html><body>
<div class="book-list">
  <div class="item"><a href="/book/1">One</a><span class="author">Alice</span><span class="intro">Intro A</span></div>
  <div class="item"><a href="/book/2">Two</a><span class="author">Bob</span><span class="intro">Intro B</span></div>
</div>
<ul id="chapters"><li><a href="/c/1">First</a></li><li><a href="/c/2">Second</a></li></ul>
<div class="content"><p>正文广告123</p><p>第二段</p><script>alert(1)</script></div>
</body></html>`

func TestHTMLRules(t *testing.T) {
	engine := New()
	ctx := &Context{BaseURL: "https://example.com/list"}

	elements, err := engine.Elements("class.book-list@tag.div", sampleHTML, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(elements) != 2 {
		t.Fatalf("list items = %d, want 2", len(elements))
	}
	first := elements[0]
	name, err := engine.String("tag.a@text", first, ctx)
	if err != nil || name != "One" {
		t.Fatalf("name = %q, %v", name, err)
	}
	href, err := engine.String("tag.a@href", first, ctx)
	if err != nil || href != "/book/1" {
		t.Fatalf("href = %q, %v", href, err)
	}
	abs, err := engine.String("tag.a@abs:href", first, ctx)
	if err != nil || abs != "https://example.com/book/1" {
		t.Fatalf("abs href = %q, %v", abs, err)
	}

	values, err := engine.Strings(".book-list a@href", sampleHTML, ctx)
	if err != nil || len(values) != 2 || values[1] != "/book/2" {
		t.Fatalf("hrefs = %#v, %v", values, err)
	}
	text, err := engine.String("li:eq(1)@text", sampleHTML, ctx)
	if err != nil || text != "Second" {
		t.Fatalf("eq selection = %q, %v", text, err)
	}
	htmlValue, err := engine.String("class.content@html", sampleHTML, ctx)
	if err != nil || !strings.HasPrefix(htmlValue, `<div class="content">`) {
		t.Fatalf("html accessor = %q, %v", htmlValue, err)
	}
	fallback, err := engine.String("class.missing@text||class.author@text", sampleHTML, ctx)
	if err != nil || fallback != "Alice\nBob" {
		t.Fatalf("fallback = %q, %v", fallback, err)
	}
	paragraphs, err := engine.String("class.content@tag.p@text", sampleHTML, ctx)
	if err != nil || paragraphs != "正文广告123\n第二段" {
		t.Fatalf("joined paragraphs = %q, %v", paragraphs, err)
	}
	if first, err := engine.FirstString("class.content@tag.p@text", sampleHTML, ctx); err != nil || first != "正文广告123" {
		t.Fatalf("first paragraph = %q, %v", first, err)
	}
	joinedJS, err := engine.String("class.author@text@js:result.replace(/\\n/g, ',')", sampleHTML, ctx)
	if err != nil || joinedJS != "Alice,Bob" {
		t.Fatalf("joined js input = %q, %v", joinedJS, err)
	}
	both, err := engine.Strings("class.author@text&&class.intro@text", sampleHTML, ctx)
	if err != nil || len(both) != 4 || both[0] != "Alice" || both[1] != "Bob" || both[2] != "Intro A" {
		t.Fatalf("combined = %#v, %v", both, err)
	}
}

func TestJSONAndXRules(t *testing.T) {
	engine := New()
	ctx := &Context{}
	input := `{"data":{"list":[{"id":1,"name":"One","author":{"name":"Alice"}},{"id":2,"name":"Two","author":{"name":"Bob"}}]}}`
	elements, err := engine.Elements("$.data.list", input, ctx)
	if err != nil || len(elements) != 2 {
		t.Fatalf("json list = %#v, %v", elements, err)
	}
	name, err := engine.String("name", elements[1], ctx)
	if err != nil || name != "Two" {
		t.Fatalf("direct key = %q, %v", name, err)
	}
	author, err := engine.String("$.author.name", elements[1], ctx)
	if err != nil || author != "Bob" {
		t.Fatalf("nested key = %q, %v", author, err)
	}
	filtered, err := engine.String("$.data.list[?(@.id > 1)].name", input, ctx)
	if err != nil || filtered != "Two" {
		t.Fatalf("filter = %q, %v", filtered, err)
	}

	xpathValues, err := engine.Strings("//ul[@id='chapters']/li/a/@href", sampleHTML, ctx)
	if err != nil || len(xpathValues) != 2 || xpathValues[0] != "/c/1" {
		t.Fatalf("xpath hrefs = %#v, %v", xpathValues, err)
	}
	xpathElements, err := engine.Elements("//ul[@id='chapters']/li", sampleHTML, ctx)
	if err != nil || len(xpathElements) != 2 {
		t.Fatalf("xpath elements = %#v, %v", xpathElements, err)
	}
	xpathText, err := engine.String("//ul[@id='chapters']/li[2]/a/text()", sampleHTML, ctx)
	if err != nil || xpathText != "Second" {
		t.Fatalf("xpath text = %q, %v", xpathText, err)
	}
}

func TestScriptRulesAndPostReplacement(t *testing.T) {
	engine := New()
	calls := 0
	ctx := &Context{
		BaseURL: "https://example.com",
		HTTP: func(req jsenv.HTTPRequest) (jsenv.HTTPResponse, error) {
			calls++
			return jsenv.HTTPResponse{URL: req.URL, Code: 200, Body: "remote-body"}, nil
		},
		Source: map[string]any{"bookSourceUrl": "https://source.test"},
	}
	value, err := engine.String(`class.content@html@js:result.replace(/<script>[\s\S]*?<\/script>/g, '')`, sampleHTML, ctx)
	if err != nil || strings.Contains(value, "<script>") || !strings.Contains(value, "正文广告123") {
		t.Fatalf("js replace = %q, %v", value, err)
	}
	domText, err := engine.String(`class.content@js:result.select('p').text()`, sampleHTML, ctx)
	if err != nil || domText != "正文广告123 第二段" {
		t.Fatalf("js dom = %q, %v", domText, err)
	}
	remote, err := engine.String(`@js:java.ajax(baseUrl + '/api')`, sampleHTML, ctx)
	if err != nil || remote != "remote-body" || calls != 1 {
		t.Fatalf("js http = %q calls=%d err=%v", remote, calls, err)
	}
	replaced, err := engine.String(`class.content@text##广告(?=\d+)##`, sampleHTML, ctx)
	if err != nil || replaced != "正文123 第二段" {
		t.Fatalf("lookahead replace = %q, %v", replaced, err)
	}
	libCtx := *ctx
	libCtx.JSLib = `function wrapLib(value) { return "[" + value + "]"; }`
	fromLib, err := engine.String(`@js:wrapLib("ok")`, sampleHTML, &libCtx)
	if err != nil || fromLib != "[ok]" {
		t.Fatalf("jsLib result = %q, %v", fromLib, err)
	}
	limited, err := engine.String(`class.content@text##正文##X###`, sampleHTML, ctx)
	if err != nil || !strings.HasPrefix(limited, "X") {
		t.Fatalf("first-only replace = %q, %v", limited, err)
	}
}

func TestScriptFailuresAreClassified(t *testing.T) {
	engine := New()
	_, err := engine.String(`@js:java.webView('x')`, "", &Context{})
	var unsupported *UnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("missing API error = %v, want UnsupportedError", err)
	}
	start := time.Now()
	_, err = engine.String(`@js:while (true) {}`, "", &Context{ScriptTime: 40 * time.Millisecond})
	if err == nil {
		t.Fatal("infinite script did not time out")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
}

func TestBuildURL(t *testing.T) {
	engine := New()
	ctx := &Context{BaseURL: "https://example.com/", Key: "斗破", Page: 2}
	spec, err := engine.BuildURL(`/search?q={{key}},{"method":"POST","body":"searchkey={{key}}&page={{page}}","charset":"gbk","headers":{"X-Test":"1"},"retry":2}`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantKey := EncodeKey("斗破", "gbk", false)
	if spec.Method != "POST" || spec.Retry != 2 || spec.Headers["X-Test"] != "1" || spec.Charset != "gbk" {
		t.Fatalf("spec = %+v", spec)
	}
	if spec.URL != "https://example.com/search?q="+wantKey {
		t.Fatalf("url = %q", spec.URL)
	}
	if spec.Body != "searchkey="+EncodeKey("斗破", "gbk", true)+"&page=2" {
		t.Fatalf("body = %q", spec.Body)
	}

	jsonSpec, err := engine.BuildURL(`/api/search,{"method":"POST","body":"{\"kw\":\"{{key}}\"}","headers":{"Content-Type":"application/json"}}`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if jsonSpec.Body != `{"kw":"斗破"}` {
		t.Fatalf("json body = %q", jsonSpec.Body)
	}

	scripted, err := engine.BuildURL(`/api/list?q={{key}},{"js":"result.replace('/api/','/v2/api/')"}`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(scripted.URL, "https://example.com/v2/api/list?q=") {
		t.Fatalf("scripted url = %q", scripted.URL)
	}

	_, err = engine.BuildURL(`/search?q={{key}},{"webView":true}`, ctx)
	var unsupported *UnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("webView error = %v", err)
	}
}

func TestEncodeKeyUsesCharset(t *testing.T) {
	gbk := EncodeKey("中", "gbk", false)
	if gbk != "%D6%D0" {
		t.Fatalf("gbk = %q", gbk)
	}
	utf8 := EncodeKey("a b", "", false)
	if utf8 != "a%20b" {
		t.Fatalf("utf8 = %q", utf8)
	}
	if got := EncodeKey("a b", "", true); got != "a+b" {
		t.Fatalf("form = %q", got)
	}
}

func TestURLEncodingScriptsAndJSONDetection(t *testing.T) {
	engine := New()
	// Static Chinese form values must be encoded with the declared charset.
	ctx := &Context{BaseURL: "https://example.com/", Key: "斗破", Page: 1}
	spec, err := engine.BuildURL(`/search,{"method":"POST","body":"submit=搜索&k={{key}}","charset":"gbk"}`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantBody := "submit=" + EncodeKey("搜索", "gbk", true) + "&k=" + EncodeKey("斗破", "gbk", true)
	if spec.Method != "POST" || spec.Body != wantBody {
		t.Fatalf("post body = %q want %q spec=%+v", spec.Body, wantBody, spec)
	}

	// JSON bodies are not form-encoded and get a JSON content type.
	jsonSpec, err := engine.BuildURL(`/api,{"method":"POST","body":"{\"kw\":\"{{key}}\"}"}`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if jsonSpec.Body != `{"kw":"斗破"}` || !strings.Contains(strings.ToLower(jsonSpec.Headers["Content-Type"]), "application/json") {
		t.Fatalf("json post = %+v", jsonSpec)
	}

	// Inline JS + @result and page placeholders <a,b>.
	urlCtx := &Context{BaseURL: "https://example.com/", Key: "k", Page: 2}
	jsSpec, err := engine.BuildURL(`<js>'https://example.com/<p1,p2>/v/' + (10 + 2)</js>,{"method":"GET"}`, urlCtx)
	if err != nil {
		t.Fatal(err)
	}
	if jsSpec.URL != "https://example.com/p2/v/12" {
		t.Fatalf("inline js url = %q", jsSpec.URL)
	}

	// bodyJs is carried to the response phase, not applied to the request.
	bodyJSSpec, err := engine.BuildURL(`/api,{"method":"POST","body":"raw","bodyJs":"result.toUpperCase()"}`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if bodyJSSpec.Body != "raw" || bodyJSSpec.BodyJS != "result.toUpperCase()" {
		t.Fatalf("bodyJs spec = %+v", bodyJSSpec)
	}

	// JSON content auto-detection: bare field paths evaluate as JSONPath.
	autoJSON, err := engine.String("data.items[0].title", `{"data":{"items":[{"title":"自动JSON"}]}}`, &Context{})
	if err != nil || autoJSON != "自动JSON" {
		t.Fatalf("auto json = %q, %v", autoJSON, err)
	}

	// first-only ### keeps only the first matched fragment.
	only, err := engine.String(`class.content@text##正文##X###`, sampleHTML, &Context{})
	if err != nil || only != "X" {
		t.Fatalf("first-only = %q, %v", only, err)
	}
}
