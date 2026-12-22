package export

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

var allowedEPUBTags = map[string]bool{
	"p": true, "div": true, "span": true, "br": true, "hr": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"blockquote": true, "pre": true, "code": true, "em": true, "strong": true,
	"b": true, "i": true, "u": true, "s": true, "sub": true, "sup": true,
	"ul": true, "ol": true, "li": true, "dl": true, "dt": true, "dd": true,
	"table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true,
	"td": true, "th": true, "caption": true, "figure": true, "figcaption": true,
	"img": true, "a": true, "small": true, "mark": true, "cite": true, "q": true,
	"section": true, "article": true, "aside": true, "header": true, "footer": true,
	"details": true, "summary": true, "time": true,
}

var droppedEPUBTags = map[string]bool{
	"script": true, "style": true, "iframe": true, "frame": true, "frameset": true,
	"object": true, "embed": true, "form": true, "input": true, "button": true,
	"select": true, "textarea": true, "option": true, "video": true, "audio": true,
	"source": true, "track": true, "canvas": true, "svg": true, "math": true,
	"link": true, "meta": true, "base": true, "noscript": true, "template": true,
}

// renderPageBody parses a chapter fragment, removes active/external content,
// downloads images through the builder, and serialises well-formed XHTML.
func renderPageBody(ctx context.Context, content, baseURL string, builder *epubBuilder) (string, error) {
	doc, err := html.Parse(strings.NewReader(content))
	if err != nil {
		return "", fmt.Errorf("正文 HTML 解析失败: %w", err)
	}
	body := findHTMLBody(doc)
	if body == nil {
		return "", nil
	}
	normalizeParagraphs(body)
	var b strings.Builder
	if err := renderXHTMLChildren(ctx, body, baseURL, builder, &b); err != nil {
		return "", err
	}
	return b.String(), nil
}

func findHTMLBody(node *html.Node) *html.Node {
	if node == nil {
		return nil
	}
	if node.Type == html.ElementNode && strings.EqualFold(node.Data, "body") {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findHTMLBody(child); found != nil {
			return found
		}
	}
	return nil
}

func renderXHTMLChildren(ctx context.Context, parent *html.Node, baseURL string, builder *epubBuilder, out *strings.Builder) error {
	for child := parent.FirstChild; child != nil; child = child.NextSibling {
		if err := renderXHTMLNode(ctx, child, baseURL, builder, out); err != nil {
			return err
		}
	}
	return nil
}

func renderXHTMLNode(ctx context.Context, node *html.Node, baseURL string, builder *epubBuilder, out *strings.Builder) error {
	switch node.Type {
	case html.TextNode:
		out.WriteString(xmlEscape(node.Data))
		return nil
	case html.ElementNode:
	default:
		return nil
	}
	tag := strings.ToLower(node.Data)
	if tag == "img" {
		renderImageNode(node, baseURL, builder, out)
		return nil
	}
	if droppedEPUBTags[tag] {
		return nil
	}
	if !allowedEPUBTags[tag] {
		return renderXHTMLChildren(ctx, node, baseURL, builder, out)
	}
	out.WriteString("<")
	out.WriteString(tag)
	writeSanitizedAttrs(node, tag, baseURL, out)
	if tag == "br" || tag == "hr" {
		out.WriteString("/>")
		return nil
	}
	out.WriteString(">")
	if err := renderXHTMLChildren(ctx, node, baseURL, builder, out); err != nil {
		return err
	}
	out.WriteString("</")
	out.WriteString(tag)
	out.WriteString(">")
	return nil
}

func writeSanitizedAttrs(node *html.Node, tag, baseURL string, out *strings.Builder) {
	for _, attr := range node.Attr {
		key := strings.ToLower(attr.Key)
		if strings.HasPrefix(key, "on") || key == "style" || strings.HasPrefix(key, "data-") ||
			key == "srcset" || key == "id" {
			continue
		}
		value := attr.Val
		switch key {
		case "class", "title", "lang", "dir":
		case "href":
			if tag != "a" {
				continue
			}
			value = sanitizedHref(baseURL, value)
			if value == "" {
				continue
			}
		case "colspan", "rowspan", "span":
			if tag != "td" && tag != "th" && tag != "col" && tag != "colgroup" {
				continue
			}
		case "start", "reversed":
			if tag != "ol" {
				continue
			}
		default:
			continue
		}
		out.WriteString(" ")
		out.WriteString(key)
		out.WriteString(`="`)
		out.WriteString(xmlEscape(value))
		out.WriteString(`"`)
	}
}

func sanitizedHref(baseURL, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	if strings.HasPrefix(href, "#") {
		return href
	}
	resolved := resolveAssetReference(baseURL, href)
	parsed, err := url.Parse(resolved)
	if err != nil {
		return ""
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "mailto":
		return resolved
	default:
		return ""
	}
}

func renderImageNode(node *html.Node, baseURL string, builder *epubBuilder, out *strings.Builder) {
	src := nodeAttr(node, "src")
	alt := strings.TrimSpace(nodeAttr(node, "alt"))
	for _, lazy := range []string{"data-src", "data-original", "data-lazy-src"} {
		if candidate := strings.TrimSpace(nodeAttr(node, lazy)); candidate != "" &&
			(src == "" || strings.HasPrefix(strings.ToLower(src), "data:")) {
			src = candidate
		}
	}
	src = strings.TrimSpace(src)
	href := ""
	if src != "" {
		resolved := resolveAssetReference(baseURL, src)
		href, _ = builder.imageHref(resolved, baseURL)
	}
	if href != "" {
		out.WriteString(`<img src="`)
		out.WriteString(xmlEscape(href))
		out.WriteString(`" alt="`)
		out.WriteString(xmlEscape(alt))
		out.WriteString(`"/>`)
		return
	}
	out.WriteString(`<span class="missing-image">`)
	if alt != "" {
		out.WriteString(xmlEscape("[图片：" + alt + "]"))
	} else {
		out.WriteString("[图片无法显示]")
	}
	out.WriteString(`</span>`)
}

func nodeAttr(node *html.Node, name string) string {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, name) {
			return attr.Val
		}
	}
	return ""
}

func resolveAssetReference(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	parsed, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if parsed.IsAbs() {
		return parsed.String()
	}
	if base == "" {
		return ""
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return baseURL.ResolveReference(parsed).String()
}

// xmlEscape escapes text for XML and drops characters that are illegal in XML
// 1.0, so a malformed source page cannot corrupt the whole EPUB.
func xmlEscape(text string) string {
	var b strings.Builder
	for _, r := range text {
		if !validXMLRune(r) {
			continue
		}
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&#39;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func validXMLRune(r rune) bool {
	return r == 0x09 || r == 0x0A || r == 0x0D ||
		(r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF)
}
