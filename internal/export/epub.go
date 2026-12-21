package export

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"legado-tui/internal/engine"
	"legado-tui/internal/netx"
)

type AssetLoader func(ctx context.Context, rawURL, referer string) (*netx.Response, error)

type EPUBOptions struct {
	Language           string
	LoadAsset          AssetLoader
	DisableImages      bool
	DisableCover       bool
	MaxImageBytes      int64
	MaxTotalImageBytes int64
	MaxPixels          int64
	MaxImages          int
	FetchTimeout       time.Duration
	Modified           time.Time
}

type epubAsset struct {
	ID        string
	Href      string
	MediaType string
	Data      []byte
}

type epubBuilder struct {
	ctx          context.Context
	opts         EPUBOptions
	cover        *epubAsset
	content      []epubAsset
	byURL        map[string]string
	failed       map[string]bool
	totalBytes   int64
	imageCount   int
	chapterNo    int
	warnings     []string
	warningSeen  map[string]bool
	noLoaderWarn bool
}

func normalizeEPUBOptions(opts EPUBOptions) EPUBOptions {
	if strings.TrimSpace(opts.Language) == "" {
		opts.Language = "zh-CN"
	}
	if opts.MaxImageBytes <= 0 {
		opts.MaxImageBytes = 8 << 20
	}
	if opts.MaxTotalImageBytes <= 0 {
		opts.MaxTotalImageBytes = 80 << 20
	}
	if opts.MaxPixels <= 0 {
		opts.MaxPixels = 40_000_000
	}
	if opts.MaxImages <= 0 {
		opts.MaxImages = 500
	}
	if opts.FetchTimeout <= 0 {
		opts.FetchTimeout = 20 * time.Second
	}
	if opts.Modified.IsZero() {
		opts.Modified = time.Now().UTC()
	} else {
		opts.Modified = opts.Modified.UTC()
	}
	return opts
}

func (b *epubBuilder) addWarning(message string) {
	const maxWarnings = 60
	if b.warningSeen[message] || len(b.warnings) >= maxWarnings {
		return
	}
	b.warningSeen[message] = true
	b.warnings = append(b.warnings, message)
}

func (b *epubBuilder) loadCover(book engine.Book) {
	if b.opts.DisableCover || strings.TrimSpace(book.CoverURL) == "" {
		return
	}
	if b.opts.LoadAsset == nil {
		if !b.noLoaderWarn {
			b.addWarning("未配置图片下载器，封面与插图未嵌入")
			b.noLoaderWarn = true
		}
		return
	}
	abs := resolveAssetReference(book.BookURL, book.CoverURL)
	if !isHTTPAssetURL(abs) {
		b.addWarning("封面地址不是 HTTP(S)，未嵌入封面")
		return
	}
	ctx, cancel := context.WithTimeout(b.ctx, b.opts.FetchTimeout)
	defer cancel()
	response, err := b.opts.LoadAsset(ctx, abs, book.BookURL)
	if err != nil {
		b.addWarning("封面下载失败：" + hostOfURL(abs))
		return
	}
	image, err := normalizeImage(response.Bytes, b.opts.MaxImageBytes, b.opts.MaxPixels)
	if err != nil {
		b.addWarning("封面无法嵌入：" + err.Error())
		return
	}
	if b.totalBytes+int64(len(image.Data)) > b.opts.MaxTotalImageBytes {
		b.addWarning("图片总量超过限制，封面未嵌入")
		return
	}
	name := "cover" + image.Ext
	b.cover = &epubAsset{ID: "cover-image", Href: "images/" + name, MediaType: image.MediaType, Data: image.Data}
	b.totalBytes += int64(len(image.Data))
}

// imageHref downloads one content image and returns its path relative to a
// chapter XHTML file. Failures are warnings and produce no href.
func (b *epubBuilder) imageHref(rawURL, referer string) (string, bool) {
	if strings.TrimSpace(rawURL) == "" || !isHTTPAssetURL(rawURL) {
		return "", false
	}
	if href, ok := b.byURL[rawURL]; ok {
		return "../" + href, true
	}
	if b.failed[rawURL] {
		return "", false
	}
	failed := func(reason string) (string, bool) {
		b.failed[rawURL] = true
		label := fmt.Sprintf("第%d章有图片未嵌入（%s）：%s", b.chapterNo, hostOfURL(rawURL), reason)
		b.addWarning(label)
		return "", false
	}
	if b.opts.DisableImages {
		return "", false
	}
	if b.opts.LoadAsset == nil {
		if !b.noLoaderWarn {
			b.addWarning("未配置图片下载器，封面与插图未嵌入")
			b.noLoaderWarn = true
		}
		return "", false
	}
	if b.imageCount >= b.opts.MaxImages {
		return failed("超过数量上限")
	}
	ctx, cancel := context.WithTimeout(b.ctx, b.opts.FetchTimeout)
	defer cancel()
	response, err := b.opts.LoadAsset(ctx, rawURL, referer)
	if err != nil {
		return failed("下载失败")
	}
	image, err := normalizeImage(response.Bytes, b.opts.MaxImageBytes, b.opts.MaxPixels)
	if err != nil {
		return failed(err.Error())
	}
	if b.totalBytes+int64(len(image.Data)) > b.opts.MaxTotalImageBytes {
		return failed("超过整书大小上限")
	}
	b.imageCount++
	name := fmt.Sprintf("img-%03d%s", b.imageCount, image.Ext)
	href := "images/" + name
	b.content = append(b.content, epubAsset{
		ID: fmt.Sprintf("img-%03d", b.imageCount), Href: href, MediaType: image.MediaType, Data: image.Data,
	})
	b.byURL[rawURL] = href
	b.totalBytes += int64(len(image.Data))
	return "../" + href, true
}

func isHTTPAssetURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func hostOfURL(raw string) string {
	if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return "未知地址"
}

// WriteEPUB produces an EPUB 3 file (with an NCX for older readers) from
// already downloaded chapters. Broken images never remove text: they become
// placeholders and warnings.
func WriteEPUB(ctx context.Context, dir string, book engine.Book, items []ChapterText, opts EPUBOptions) (Report, error) {
	if err := ensureChapters(items); err != nil {
		return Report{}, err
	}
	opts = normalizeEPUBOptions(opts)
	builder := &epubBuilder{
		ctx: ctx, opts: opts, byURL: map[string]string{}, failed: map[string]bool{}, warningSeen: map[string]bool{},
	}
	builder.loadCover(book)

	chapterBodies := make([]string, len(items))
	chapterTitles := make([]string, len(items))
	for i, item := range items {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		builder.chapterNo = i + 1
		title := strings.TrimSpace(item.Content.Title)
		if title == "" {
			title = strings.TrimSpace(item.Chapter.Title)
		}
		if title == "" {
			title = fmt.Sprintf("第%d章", i+1)
		}
		chapterTitles[i] = title
		var pageParts []string
		for _, page := range item.Content.Pages {
			fragment, err := renderPageBody(ctx, page.HTML, page.BaseURL, builder)
			if err != nil {
				return Report{}, fmt.Errorf("清理章节《%s》失败: %w", title, err)
			}
			if strings.TrimSpace(fragment) == "" {
				continue
			}
			pageParts = append(pageParts, `<div class="page">`+fragment+`</div>`)
		}
		chapterBodies[i] = chapterXHTML(opts.Language, book.Name, title, strings.Join(pageParts, `<hr class="page-break"/>`))
	}

	identifier := bookIdentifier(book)
	files := buildEPUBFiles(book, chapterTitles, chapterBodies, builder, opts, identifier)
	archive, err := buildEPUBZip(files)
	if err != nil {
		return Report{}, err
	}
	path := filepath.Join(dir, BookFileName(book, ".epub"))
	if err := WriteFileAtomic(path, archive); err != nil {
		return Report{}, err
	}
	report, err := reportFromFile(path, len(items))
	if err != nil {
		return Report{}, err
	}
	report.ImagesEmbedded = len(builder.content)
	report.Warnings = append([]string(nil), builder.warnings...)
	return report, nil
}

type epubFile struct {
	Name string
	Data []byte
}

func buildEPUBFiles(book engine.Book, titles, chapterBodies []string, builder *epubBuilder, opts EPUBOptions, identifier string) []epubFile {
	bookTitle := strings.TrimSpace(book.Name)
	if bookTitle == "" {
		bookTitle = "未命名书籍"
	}
	files := []epubFile{
		{Name: "META-INF/container.xml", Data: []byte(containerXML)},
	}
	var manifest strings.Builder
	var spine strings.Builder
	manifest.WriteString(`    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>` + "\n")
	manifest.WriteString(`    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>` + "\n")
	manifest.WriteString(`    <item id="css" href="styles/book.css" media-type="text/css"/>` + "\n")

	if builder.cover != nil {
		manifest.WriteString(fmt.Sprintf(`    <item id="%s" href="%s" media-type="%s" properties="cover-image"/>`+"\n",
			builder.cover.ID, xmlEscape(builder.cover.Href), builder.cover.MediaType))
		manifest.WriteString(`    <item id="cover-page" href="cover.xhtml" media-type="application/xhtml+xml"/>` + "\n")
		spine.WriteString(`    <itemref idref="cover-page"/>` + "\n")
		files = append(files,
			epubFile{Name: "OEBPS/" + builder.cover.Href, Data: builder.cover.Data},
			epubFile{Name: "OEBPS/cover.xhtml", Data: []byte(coverXHTML(opts.Language, bookTitle, builder.cover.Href))},
		)
	}
	for _, asset := range builder.content {
		manifest.WriteString(fmt.Sprintf(`    <item id="%s" href="%s" media-type="%s"/>`+"\n",
			asset.ID, xmlEscape(asset.Href), asset.MediaType))
		files = append(files, epubFile{Name: "OEBPS/" + asset.Href, Data: asset.Data})
	}

	var navItems, ncxPoints strings.Builder
	for i, title := range titles {
		id := fmt.Sprintf("chapter-%03d", i+1)
		href := fmt.Sprintf("text/chapter-%03d.xhtml", i+1)
		manifest.WriteString(fmt.Sprintf(`    <item id="%s" href="%s" media-type="application/xhtml+xml"/>`+"\n", id, href))
		spine.WriteString(fmt.Sprintf(`    <itemref idref="%s"/>`+"\n", id))
		navItems.WriteString(fmt.Sprintf(`      <li><a href="%s">%s</a></li>`+"\n", href, xmlEscape(title)))
		ncxPoints.WriteString(fmt.Sprintf(`    <navPoint id="navPoint-%d" playOrder="%d"><navLabel><text>%s</text></navLabel><content src="%s"/></navPoint>`+"\n",
			i+1, i+1, xmlEscape(title), href))
		files = append(files, epubFile{Name: "OEBPS/" + href, Data: []byte(chapterBodies[i])})
	}

	metadata := strings.Builder{}
	metadata.WriteString("    <dc:identifier id=\"pub-id\">" + xmlEscape(identifier) + "</dc:identifier>\n")
	metadata.WriteString("    <dc:title>" + xmlEscape(bookTitle) + "</dc:title>\n")
	if author := strings.TrimSpace(book.Author); author != "" {
		metadata.WriteString("    <dc:creator>" + xmlEscape(author) + "</dc:creator>\n")
	}
	metadata.WriteString("    <dc:language>" + xmlEscape(opts.Language) + "</dc:language>\n")
	if intro := strings.TrimSpace(book.Intro); intro != "" {
		metadata.WriteString("    <dc:description>" + xmlEscape(intro) + "</dc:description>\n")
	}
	if book.BookURL != "" {
		metadata.WriteString("    <dc:source>" + xmlEscape(book.BookURL) + "</dc:source>\n")
	}
	metadata.WriteString("    <meta property=\"dcterms:modified\">" + opts.Modified.Format("2006-01-02T15:04:05Z") + "</meta>\n")
	if builder.cover != nil {
		metadata.WriteString("    <meta name=\"cover\" content=\"cover-image\"/>\n")
	}

	opf := "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n" +
		"<package xmlns=\"http://www.idpf.org/2007/opf\" version=\"3.0\" unique-identifier=\"pub-id\" xml:lang=\"" + xmlEscape(opts.Language) + "\">\n" +
		"  <metadata xmlns:dc=\"http://purl.org/dc/elements/1.1/\">\n" + metadata.String() + "  </metadata>\n" +
		"  <manifest>\n" + manifest.String() + "  </manifest>\n" +
		"  <spine toc=\"ncx\">\n" + spine.String() + "  </spine>\n" +
		"</package>\n"
	files = append(files,
		epubFile{Name: "OEBPS/content.opf", Data: []byte(opf)},
		epubFile{Name: "OEBPS/nav.xhtml", Data: []byte(navXHTML(opts.Language, bookTitle, navItems.String()))},
		epubFile{Name: "OEBPS/toc.ncx", Data: []byte(ncxXML(bookTitle, identifier, ncxPoints.String()))},
		epubFile{Name: "OEBPS/styles/book.css", Data: []byte(bookCSS)},
	)
	return files
}

func buildEPUBZip(files []epubFile) ([]byte, error) {
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	// OCF requires this exact uncompressed first entry without extra fields.
	mimeHeader := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	mimeWriter, err := writer.CreateHeader(mimeHeader)
	if err != nil {
		return nil, err
	}
	if _, err := mimeWriter.Write([]byte("application/epub+zip")); err != nil {
		return nil, err
	}
	for _, file := range files {
		header := &zip.FileHeader{Name: file.Name, Method: zip.Deflate}
		w, err := writer.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(file.Data); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const containerXML = `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>
`

const bookCSS = `html { font-size: 100%; }
body { margin: 0 5%; line-height: 1.7; text-align: justify; word-wrap: break-word; }
h1.chapter-title { font-size: 1.45em; text-align: center; margin: 1em 0 1.5em; line-height: 1.4; }
p { margin: 0.5em 0; text-indent: 2em; }
div.page > p:first-child { text-indent: 2em; }
blockquote { margin: 0.8em 2em; color: #333; }
pre { white-space: pre-wrap; font-family: monospace; }
img { max-width: 100%; height: auto; }
hr.page-break { border: 0; border-top: 1px dashed #bbb; margin: 1.2em 0; }
.missing-image { color: #777; font-style: italic; }
.cover { text-align: center; margin: 0; padding: 0; }
.cover img { max-width: 100%; max-height: 100vh; }
nav ol { list-style: none; padding-left: 0; }
nav li { margin: 0.4em 0; }
`

func chapterXHTML(language, bookTitle, chapterTitle, bodyHTML string) string {
	return "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<!DOCTYPE html>\n" +
		"<html xmlns=\"http://www.w3.org/1999/xhtml\" xmlns:epub=\"http://www.idpf.org/2007/ops\" xml:lang=\"" + xmlEscape(language) + "\" lang=\"" + xmlEscape(language) + "\">\n" +
		"<head><meta charset=\"utf-8\"/><title>" + xmlEscape(bookTitle+" - "+chapterTitle) + "</title>" +
		"<link rel=\"stylesheet\" type=\"text/css\" href=\"../styles/book.css\"/></head>\n" +
		"<body><section epub:type=\"chapter\" class=\"chapter\"><h1 class=\"chapter-title\">" + xmlEscape(chapterTitle) + "</h1>\n" +
		bodyHTML + "\n</section></body></html>\n"
}

func coverXHTML(language, bookTitle, coverHref string) string {
	return "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<!DOCTYPE html>\n" +
		"<html xmlns=\"http://www.w3.org/1999/xhtml\" xmlns:epub=\"http://www.idpf.org/2007/ops\" xml:lang=\"" + xmlEscape(language) + "\" lang=\"" + xmlEscape(language) + "\">\n" +
		"<head><meta charset=\"utf-8\"/><title>" + xmlEscape(bookTitle) + "</title>" +
		"<link rel=\"stylesheet\" type=\"text/css\" href=\"styles/book.css\"/></head>\n" +
		"<body><section epub:type=\"cover\" class=\"cover\"><img src=\"" + xmlEscape(coverHref) + "\" alt=\"" + xmlEscape(bookTitle) + "\"/></section></body></html>\n"
}

func navXHTML(language, bookTitle, items string) string {
	return "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<!DOCTYPE html>\n" +
		"<html xmlns=\"http://www.w3.org/1999/xhtml\" xmlns:epub=\"http://www.idpf.org/2007/ops\" xml:lang=\"" + xmlEscape(language) + "\" lang=\"" + xmlEscape(language) + "\">\n" +
		"<head><meta charset=\"utf-8\"/><title>" + xmlEscape(bookTitle) + "</title>" +
		"<link rel=\"stylesheet\" type=\"text/css\" href=\"styles/book.css\"/></head>\n" +
		"<body><nav epub:type=\"toc\" id=\"toc\"><h1>目录</h1><ol>\n" + items + "    </ol></nav></body></html>\n"
}

func ncxXML(bookTitle, identifier, points string) string {
	return "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n" +
		"<ncx xmlns=\"http://www.daisy.org/z3986/2005/ncx/\" version=\"2005-1\">\n" +
		"  <head>\n" +
		"    <meta name=\"dtb:uid\" content=\"" + xmlEscape(identifier) + "\"/>\n" +
		"    <meta name=\"dtb:depth\" content=\"1\"/>\n" +
		"    <meta name=\"dtb:totalPageCount\" content=\"0\"/>\n" +
		"    <meta name=\"dtb:maxPageNumber\" content=\"0\"/>\n" +
		"  </head>\n" +
		"  <docTitle><text>" + xmlEscape(bookTitle) + "</text></docTitle>\n" +
		"  <navMap>\n" + points + "  </navMap>\n" +
		"</ncx>\n"
}

func bookIdentifier(book engine.Book) string {
	sum := sha256.Sum256([]byte(book.SourceURL + "\x00" + book.BookURL + "\x00" + book.Name))
	raw := sum[:16]
	raw[6] = (raw[6] & 0x0f) | 0x50
	raw[8] = (raw[8] & 0x3f) | 0x80
	hexed := hex.EncodeToString(raw)
	return fmt.Sprintf("urn:uuid:%s-%s-%s-%s-%s", hexed[0:8], hexed[8:12], hexed[12:16], hexed[16:20], hexed[20:32])
}
