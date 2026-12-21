package export

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"legado-tui/internal/engine"
	"legado-tui/internal/netx"
)

func testImage(t *testing.T, format string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 50), G: 100, B: uint8(y * 80), A: 255})
		}
	}
	var buf bytes.Buffer
	var err error
	switch format {
	case "jpeg":
		err = jpeg.Encode(&buf, img, nil)
	case "png":
		err = png.Encode(&buf, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sampleBookWithContent() (engine.Book, []ChapterText) {
	book := engine.Book{
		Name: "测试书", Author: "作者甲", Intro: "简介 <内容>", BookURL: "https://site.test/book/1",
		SourceURL: "https://source.test", CoverURL: "https://site.test/cover.jpg",
	}
	chapters := []ChapterText{
		{
			Chapter: engine.Chapter{Index: 0, Title: "第一章 开始", URL: "https://site.test/book/1/c/1"},
			Content: engine.Content{
				Pages: []engine.ContentPage{
					{HTML: `<div id="content"><p>第一段<script>alert(1)</script></p><img src="/img/a.png" alt="插图" onerror="bad()"><a href="javascript:alert(1)">坏链接</a><iframe src="https://evil.test"></iframe><table><tr><td colspan="2">单元格</td></tr></table></div>`, BaseURL: "https://site.test/book/1/c/1"},
					{HTML: `<p>第二页 <b>加粗</b> &amp; 结尾</p><img src="/img/broken.jpg">`, BaseURL: "https://site.test/book/1/c/1?page=2"},
				},
			},
		},
		{
			Chapter: engine.Chapter{Index: 1, Title: "第二章 继续", URL: "https://site.test/book/1/c/2"},
			Content: engine.Content{
				Pages: []engine.ContentPage{{HTML: `<p>第二章正文。</p><img data-src="/img/a.png" src="data:image/gif;base64,R0lGODlhAQABAAAAACw=" alt="重复图">`, BaseURL: "https://site.test/book/1/c/2"}},
			},
		},
	}
	return book, chapters
}

func TestWriteEPUBStructureContentAndImages(t *testing.T) {
	dir := t.TempDir()
	book, chapters := sampleBookWithContent()
	coverBytes := testImage(t, "jpeg")
	pngBytes := testImage(t, "png")
	calls := map[string]int{}
	loader := func(ctx context.Context, rawURL, referer string) (*netx.Response, error) {
		calls[rawURL]++
		switch rawURL {
		case "https://site.test/cover.jpg":
			return &netx.Response{URL: rawURL, Bytes: coverBytes}, nil
		case "https://site.test/img/a.png":
			return &netx.Response{URL: rawURL, Bytes: pngBytes}, nil
		default:
			return &netx.Response{URL: rawURL, Bytes: []byte("not an image")}, nil
		}
	}
	report, err := WriteEPUB(context.Background(), dir, book, chapters, EPUBOptions{
		LoadAsset: loader, Modified: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Chapters != 2 || report.ImagesEmbedded != 1 || len(report.Warnings) == 0 {
		t.Fatalf("report = %+v", report)
	}
	if calls["https://site.test/img/a.png"] != 1 || calls["https://site.test/img/broken.jpg"] != 1 || calls["https://site.test/cover.jpg"] != 1 {
		t.Fatalf("asset calls = %+v", calls)
	}
	if filepath.Ext(report.Path) != ".epub" {
		t.Fatalf("path = %q", report.Path)
	}

	reader, err := zip.OpenReader(report.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	files := map[string][]byte{}
	for _, file := range reader.File {
		rc, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[file.Name] = data
	}
	first := reader.File[0]
	if first.Name != "mimetype" || first.Method != zip.Store || string(files["mimetype"]) != "application/epub+zip" {
		t.Fatalf("first zip entry = %+v data=%q", first, files["mimetype"])
	}
	expected := []string{
		"META-INF/container.xml", "OEBPS/content.opf", "OEBPS/nav.xhtml", "OEBPS/toc.ncx",
		"OEBPS/styles/book.css", "OEBPS/cover.xhtml",
		"OEBPS/text/chapter-001.xhtml", "OEBPS/text/chapter-002.xhtml",
		"OEBPS/images/cover.jpg", "OEBPS/images/img-001.png",
	}
	for _, name := range expected {
		if _, ok := files[name]; !ok {
			t.Fatalf("missing epub entry %q; have %v", name, mapKeys(files))
		}
	}
	if _, ok := files["OEBPS/images/img-002.png"]; ok {
		t.Fatal("duplicate image was embedded twice")
	}

	for name, data := range files {
		if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".opf") || strings.HasSuffix(name, ".xhtml") || strings.HasSuffix(name, ".ncx") {
			if err := validateXML(data); err != nil {
				t.Fatalf("%s is not well-formed XML: %v\n%s", name, err, data)
			}
		}
	}

	chapter1 := string(files["OEBPS/text/chapter-001.xhtml"])
	for _, forbidden := range []string{"<script", "onerror", "javascript:", "<iframe", "alert(1)"} {
		if strings.Contains(chapter1, forbidden) {
			t.Fatalf("chapter contains forbidden %q:\n%s", forbidden, chapter1)
		}
	}
	for _, required := range []string{"第一段", "第二页", "../images/img-001.png", "missing-image", "[图片无法显示]", "colspan=\"2\""} {
		if !strings.Contains(chapter1, required) {
			t.Fatalf("chapter missing %q:\n%s", required, chapter1)
		}
	}
	if !strings.Contains(chapter1, "&lt;script&gt;") && strings.Contains(chapter1, "alert") {
		t.Fatalf("script text was not neutralised:\n%s", chapter1)
	}
	chapter2 := string(files["OEBPS/text/chapter-002.xhtml"])
	if !strings.Contains(chapter2, "../images/img-001.png") || strings.Contains(chapter2, "data:image") {
		t.Fatalf("chapter2 image rewrite failed:\n%s", chapter2)
	}

	opf := string(files["OEBPS/content.opf"])
	manifest := map[string]string{}
	for _, match := range regexp.MustCompile(`<item id="([^"]+)" href="([^"]+)"`).FindAllStringSubmatch(opf, -1) {
		manifest[match[1]] = match[2]
		if _, ok := files["OEBPS/"+match[2]]; !ok {
			t.Fatalf("manifest item %s points to missing file %q", match[1], match[2])
		}
	}
	spineIDs := regexp.MustCompile(`<itemref idref="([^"]+)"/>`).FindAllStringSubmatch(opf, -1)
	if len(spineIDs) != 3 {
		t.Fatalf("spine entries = %v", spineIDs)
	}
	for _, match := range spineIDs {
		if _, ok := manifest[match[1]]; !ok {
			t.Fatalf("spine references unknown manifest id %q", match[1])
		}
	}
	if !strings.Contains(opf, `properties="cover-image"`) || !strings.Contains(opf, `name="cover"`) || !strings.Contains(opf, "dcterms:modified") {
		t.Fatalf("opf metadata missing:\n%s", opf)
	}
	// Ensure no temporary files remain next to the final EPUB.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(report.Path) {
		t.Fatalf("output directory contains leftovers: %v", entries)
	}
}

func TestWriteEPUBWithoutImagesStillProducesValidBook(t *testing.T) {
	dir := t.TempDir()
	book := engine.Book{Name: "纯文字", BookURL: "https://site.test/b", SourceURL: "https://s.test"}
	chapters := []ChapterText{{
		Chapter: engine.Chapter{Index: 0, Title: "第一章"},
		Content: engine.Content{Pages: []engine.ContentPage{{HTML: `<p>正文内容</p><img src="https://site.test/x.jpg">`, BaseURL: "https://site.test/b/1"}}},
	}}
	report, err := WriteEPUB(context.Background(), dir, book, chapters, EPUBOptions{LoadAsset: nil})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Warnings) == 0 || report.ImagesEmbedded != 0 {
		t.Fatalf("report = %+v", report)
	}
	reader, err := zip.OpenReader(report.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		if strings.HasSuffix(file.Name, ".opf") || strings.HasSuffix(file.Name, ".xhtml") || strings.HasSuffix(file.Name, ".ncx") {
			rc, _ := file.Open()
			data, _ := io.ReadAll(rc)
			rc.Close()
			if err := validateXML(data); err != nil {
				t.Fatalf("%s invalid: %v", file.Name, err)
			}
		}
		if file.Name == "OEBPS/text/chapter-001.xhtml" {
			rc, _ := file.Open()
			data, _ := io.ReadAll(rc)
			rc.Close()
			if !strings.Contains(string(data), "missing-image") || !strings.Contains(string(data), "正文内容") {
				t.Fatalf("missing image placeholder absent: %s", data)
			}
		}
	}
}

func TestWriteTXTAtomicAndReadable(t *testing.T) {
	dir := t.TempDir()
	book, chapters := sampleBookWithContent()
	report, err := WriteTXT(dir, book, chapters, TXTOptions{BOM: true})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(report.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("TXT BOM missing")
	}
	text := string(data[3:])
	for _, want := range []string{"测试书\n", "作者：作者甲\n", "第一章 开始\n", "　　第一段\n", "　　第二页 加粗 & 结尾\n", "第二章 继续\n", "　　第二章正文。\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("TXT missing %q:\n%s", want, text)
		}
	}
	for _, forbidden := range []string{"<script", "<p>", "alert(1)", "<div", "<iframe"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("TXT contains HTML fragment %q:\n%s", forbidden, text)
		}
	}
	if filepath.Base(report.Path) != "测试书 - 作者甲.txt" {
		t.Fatalf("TXT filename = %q", report.Path)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

func TestSafeFileName(t *testing.T) {
	cases := map[string]string{
		`  书名: 上/下?  `: "书名_ 上_下_",
		"CON":          "_CON",
		"a\x00b.txt ":  "ab.txt",
		"///":          "___",
	}
	for input, want := range cases {
		if got := SafeFileName(input); got != want {
			t.Errorf("SafeFileName(%q) = %q, want %q", input, got, want)
		}
	}
}

func validateXML(data []byte) error {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		_, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func mapKeys(files map[string][]byte) []string {
	keys := make([]string, 0, len(files))
	for key := range files {
		keys = append(keys, key)
	}
	return keys
}
