package export

import (
	"archive/zip"
	"context"
	"io"
	"strings"
	"testing"

	"legado-tui/internal/engine"
)

func renderTestBody(t *testing.T, content string) string {
	t.Helper()
	builder := &epubBuilder{
		ctx:         context.Background(),
		opts:        normalizeEPUBOptions(EPUBOptions{DisableImages: true}),
		byURL:       map[string]string{},
		failed:      map[string]bool{},
		warningSeen: map[string]bool{},
	}
	body, err := renderPageBody(context.Background(), content, "https://site.test/book/1/c/1", builder)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateXML([]byte("<root>" + body + "</root>")); err != nil {
		t.Fatalf("fragment is not well-formed XML: %v\n%s", err, body)
	}
	return body
}

func TestNormalizeParagraphsFromNewlines(t *testing.T) {
	body := renderTestBody(t, "<div id=\"content\">\u3000第一行\n第二行\n\n&nbsp; 第三行  </div>")
	want := `<div><p>第一行</p><p>第二行</p><p>第三行</p></div>`
	if body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
	if strings.Contains(body, "\n") {
		t.Fatalf("raw newlines remained in body: %q", body)
	}
}

func TestNormalizeParagraphsFromBr(t *testing.T) {
	body := renderTestBody(t, "<div>第一行<br>第二行<br><br>第三行</div>")
	want := `<div><p>第一行</p><p>第二行</p><p>第三行</p></div>`
	if body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
}

func TestNormalizeParagraphsSplitInlineMarkup(t *testing.T) {
	body := renderTestBody(t, "<div>前文<b>加粗\n跨行</b>后文\n下一段</div>")
	want := `<div><p>前文<b>加粗</b></p><p><b>跨行</b>后文</p><p>下一段</p></div>`
	if body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
}

func TestNormalizeParagraphsKeepsExistingParagraphs(t *testing.T) {
	body := renderTestBody(t, `<div><p class="x">第一段</p><p>甲<br>乙</p></div>`)
	want := `<div><p class="x">第一段</p><p>甲</p><p>乙</p></div>`
	if body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
	if strings.Contains(body, "<p><p") {
		t.Fatalf("nested paragraphs produced: %s", body)
	}
}

func TestNormalizeParagraphsPreservesPreListsAndTables(t *testing.T) {
	body := renderTestBody(t, "<div><pre>甲\n乙</pre><ul><li>项一\n项二</li></ul><table><tr><td>单元\n格</td></tr></table></div>")
	if strings.Contains(body, "<p>") || strings.Contains(body, "<p ") {
		t.Fatalf("pre/list/table content was wrapped into paragraphs: %s", body)
	}
	for _, want := range []string{"<pre>甲\n乙</pre>", "项一\n项二", "单元\n格"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q: %s", want, body)
		}
	}
}

func TestNormalizeParagraphsKeepsImagesOutsideParagraphs(t *testing.T) {
	body := renderTestBody(t, `<div>文字
<img src="https://site.test/a.png" alt="图">
后面</div>`)
	want := `<div><p>文字</p><span class="missing-image">[图片：图]</span><p>后面</p></div>`
	if body != want {
		t.Fatalf("body = %q, want %q", body, want)
	}
	if strings.Contains(body, `<p><span class="missing-image"`) {
		t.Fatalf("image placeholder was wrapped into a paragraph: %s", body)
	}
}

func TestWriteEPUBParagraphsFromNewlineText(t *testing.T) {
	dir := t.TempDir()
	book := engine.Book{Name: "排版测试", BookURL: "https://site.test/b", SourceURL: "https://s.test"}
	chapters := []ChapterText{{
		Chapter: engine.Chapter{Index: 0, Title: "第一章"},
		Content: engine.Content{Pages: []engine.ContentPage{{
			HTML:    "<div class=\"content\">第一段。\n第二段。\n\n第三段。</div>",
			BaseURL: "https://site.test/b/1",
		}}},
	}}
	report, err := WriteEPUB(context.Background(), dir, book, chapters, EPUBOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(report.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var chapter string
	for _, file := range reader.File {
		if file.Name != "OEBPS/text/chapter-001.xhtml" {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		chapter = string(data)
	}
	if chapter == "" {
		t.Fatal("chapter-001.xhtml missing")
	}
	for _, want := range []string{"<p>第一段。</p>", "<p>第二段。</p>", "<p>第三段。</p>"} {
		if !strings.Contains(chapter, want) {
			t.Fatalf("chapter missing %q:\n%s", want, chapter)
		}
	}
	if strings.Contains(chapter, "第一段。\n第二段。") {
		t.Fatalf("newline-separated text was not split into paragraphs:\n%s", chapter)
	}
	if strings.Contains(chapter, "<p><p") {
		t.Fatalf("nested paragraphs in chapter:\n%s", chapter)
	}
}
