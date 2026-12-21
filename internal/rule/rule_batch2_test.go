package rule

import (
	"errors"
	"strings"
	"testing"
)

func TestHTMLIndexAndAccessorCompatibility(t *testing.T) {
	engine := New()
	ctx := &Context{BaseURL: "https://example.com/list/"}

	if got, err := engine.String("tag.li.-1@text", sampleHTML, ctx); err != nil || got != "Second" {
		t.Fatalf("negative index = %q, %v", got, err)
	}
	if got, err := engine.String("tag.li!0@text", sampleHTML, ctx); err != nil || got != "Second" {
		t.Fatalf("exclude index = %q, %v", got, err)
	}
	if got, err := engine.Strings("tag.li[-1:0]@text", sampleHTML, ctx); err != nil || strings.Join(got, "|") != "Second|First" {
		t.Fatalf("reverse range = %#v, %v", got, err)
	}
	if got, err := engine.Strings("tag.li[0,1]@text", sampleHTML, ctx); err != nil || strings.Join(got, "|") != "First|Second" {
		t.Fatalf("index list = %#v, %v", got, err)
	}
	if got, err := engine.Strings("tag.li[!0]@text", sampleHTML, ctx); err != nil || strings.Join(got, "|") != "Second" {
		t.Fatalf("exclude bracket = %#v, %v", got, err)
	}
	if got, err := engine.String("id.chapters@tag.li.0@text", sampleHTML, ctx); err != nil || got != "First" {
		t.Fatalf("id index = %q, %v", got, err)
	}
	if got, err := engine.String("@@text.link@text", `<div><a href="/1">link</a></div>`, ctx); err != nil || got != "link" {
		t.Fatalf("@@ css = %q, %v", got, err)
	}
	if got, err := engine.String("tag.a@abs:href", `<a href="/x">x</a>`, ctx); err != nil || got != "https://example.com/x" {
		t.Fatalf("abs href = %q, %v", got, err)
	}
	// html accessor strips script/style; all keeps it.
	if got, err := engine.String("class.content@html", sampleHTML, ctx); err != nil || strings.Contains(got, "<script") {
		t.Fatalf("html stripped script = %q, %v", got, err)
	}
	if got, err := engine.String("class.content@all", sampleHTML, ctx); err != nil || !strings.Contains(got, "<script") {
		t.Fatalf("all kept script = %q, %v", got, err)
	}
	if got, err := engine.Strings("text.Alice@text", sampleHTML, ctx); err != nil || strings.Join(got, "|") != "Alice" {
		t.Fatalf("text selector = %#v, %v", got, err)
	}
	if got, err := engine.String("class.x@textnodes", `<div class="x">a<span>b</span>c</div>`, ctx); err != nil || got != "a\nc" {
		t.Fatalf("textnodes = %q, %v", got, err)
	}
	if _, err := engine.String("@webjs:document.body.innerText", sampleHTML, ctx); err == nil {
		t.Fatalf("expected unsupported error for @webjs")
	} else {
		var unsupported *UnsupportedError
		if !errors.As(err, &unsupported) {
			t.Fatalf("expected UnsupportedError, got %v", err)
		}
	}
	// @css: uses the last top-level @ as accessor separator.
	if got, err := engine.String("@css:.book-list > .item > a@text", sampleHTML, ctx); err != nil || got != "One\nTwo" {
		t.Fatalf("css with @ accessor = %q, %v", got, err)
	}
}

func TestXPathXMLAndTableFragments(t *testing.T) {
	engine := New()
	ctx := &Context{}
	xmlDoc := `<?xml version="1.0" encoding="UTF-8"?><rss><channel><item><title><![CDATA[Hi & Bye]]></title><link>http://a/1</link></item></channel></rss>`
	if got, err := engine.String("//item/title/text()", xmlDoc, ctx); err != nil || got != "Hi & Bye" {
		t.Fatalf("xml title = %q, %v", got, err)
	}
	if got, err := engine.String("//item/link/text()", xmlDoc, ctx); err != nil || got != "http://a/1" {
		t.Fatalf("xml link = %q, %v", got, err)
	}
	if got, err := engine.String("//td/a/@href", `<td><a href="/1">1</a></td>`, ctx); err != nil || got != "/1" {
		t.Fatalf("table fragment xpath = %q, %v", got, err)
	}
}

func TestJSONPathExtendedSyntax(t *testing.T) {
	engine := New()
	ctx := &Context{}
	input := `{"store":{"book":[{"title":"A","price":1},{"title":"B","price":2}],"id":"A"}}`
	if got, err := engine.String("$.store.book[?(@.title =~ /A|B/)].title", input, ctx); err != nil || got != "A\nB" {
		t.Fatalf("regex filter = %q, %v", got, err)
	}
	if got, err := engine.String("$.store.book[?(@.title =~ /a/i)].title", input, ctx); err != nil || got != "A" {
		t.Fatalf("regex filter i = %q, %v", got, err)
	}
	if got, err := engine.String("$.store.book.length()", input, ctx); err != nil || got != "2" {
		t.Fatalf("length = %q, %v", got, err)
	}
	if got, err := engine.String("$.store.book[?(@.title == '{$..id}')].price", input, ctx); err != nil {
		t.Fatalf("inner rule error: %v", err)
	} else if got != "1" {
		t.Fatalf("inner rule price = %q, want 1", got)
	}
	if got, err := engine.String("store.book[0].title", input, ctx); err != nil || got != "A" {
		t.Fatalf("auto dollar = %q, %v", got, err)
	}
}

func TestStringUnescapesHTMLAndOperatorPrecedence(t *testing.T) {
	engine := New()
	ctx := &Context{}
	input := `<div class="x">&lt;b&gt;Hello&lt;/b&gt;</div>`
	if got, err := engine.String("class.x@html", input, ctx); err != nil || got != "<div class=\"x\"><b>Hello</b></div>" {
		t.Fatalf("unescape = %q, %v", got, err)
	}
	noUnescape := &Context{NoUnescape: true}
	if got, err := engine.String("class.x@html", input, noUnescape); err != nil || got != `<div class="x">&lt;b&gt;Hello&lt;/b&gt;</div>` {
		t.Fatalf("no unescape = %q, %v", got, err)
	}
	// && binds tighter than || in Legado's splitRule (leftmost op wins on
	// first pass, then the remainder is recursively AND-ed).
	if got, err := engine.String("class.missing@text&&class.author@text||class.intro@text", sampleHTML, ctx); err != nil {
		t.Fatalf("operator error: %v", err)
	} else if got == "" {
		t.Fatalf("expected non-empty operator result")
	}
}
