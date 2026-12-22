package export

import (
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// inlineEPUBTags are inline elements that can live inside a paragraph.
var inlineEPUBTags = map[string]bool{
	"a": true, "span": true, "em": true, "strong": true, "b": true, "i": true,
	"u": true, "s": true, "sub": true, "sup": true, "code": true, "small": true,
	"mark": true, "cite": true, "q": true, "time": true,
}

// paragraphContainerTags are containers whose direct inline runs are split into
// paragraphs at newline and <br> boundaries.
var paragraphContainerTags = map[string]bool{
	"body": true, "div": true, "section": true, "article": true, "aside": true,
	"blockquote": true, "header": true, "footer": true, "details": true,
}

// preserveEPUBTags keep their inner structure untouched: headings, preformatted
// text, lists, tables and figures must not be rewritten into paragraphs.
var preserveEPUBTags = map[string]bool{
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"pre": true, "ul": true, "ol": true, "li": true, "dl": true, "dt": true, "dd": true,
	"table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true,
	"td": true, "th": true, "caption": true, "figure": true, "figcaption": true,
	"summary": true, "hr": true,
}

// blockEPUBTags are tags that break the inline flow of a container.
var blockEPUBTags = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "aside": true,
	"header": true, "footer": true, "blockquote": true, "pre": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"ul": true, "ol": true, "li": true, "dl": true, "dt": true, "dd": true,
	"table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true,
	"td": true, "th": true, "caption": true, "figure": true, "figcaption": true,
	"details": true, "summary": true, "hr": true,
}

// normalizeParagraphs converts newline-separated and <br>-separated text inside
// block containers into real <p> elements, so the stylesheet's text-indent
// applies and readers do not collapse all lines into a single paragraph.
func normalizeParagraphs(container *html.Node) {
	if container == nil {
		return
	}
	var pending []*html.Node
	var out []*html.Node
	flush := func() {
		if p := buildParagraph(pending); p != nil {
			out = append(out, p)
		}
		pending = nil
	}
	for child := container.FirstChild; child != nil; {
		next := child.NextSibling
		container.RemoveChild(child)
		collectParagraphChild(child, &pending, &out, flush)
		child = next
	}
	flush()
	for _, node := range out {
		container.AppendChild(node)
	}
}

func collectParagraphChild(node *html.Node, pending *[]*html.Node, out *[]*html.Node, flush func()) {
	switch node.Type {
	case html.TextNode:
		appendTextSegments(node.Data, pending, flush)
		return
	case html.ElementNode:
	default:
		return
	}
	tag := strings.ToLower(node.Data)
	if droppedEPUBTags[tag] {
		return
	}
	switch {
	case tag == "br":
		flush()
	case tag == "img":
		flush()
		*out = append(*out, node)
	case tag == "p":
		flush()
		*out = append(*out, splitParagraphElement(node)...)
	case inlineEPUBTags[tag]:
		if containsBlockDescendant(node) {
			flush()
			normalizeParagraphs(node)
			*out = append(*out, node)
			return
		}
		appendInlineElement(node, pending, flush)
	case paragraphContainerTags[tag]:
		flush()
		normalizeParagraphs(node)
		*out = append(*out, node)
	case preserveEPUBTags[tag]:
		flush()
		*out = append(*out, node)
	case containsBlockDescendant(node):
		flush()
		normalizeParagraphs(node)
		*out = append(*out, node)
	default:
		// Unknown or disallowed wrapper: drop the wrapper itself (the XHTML
		// renderer would do the same) but keep and paragraphize its content.
		appendInlineElement(node, pending, flush)
	}
}

func appendTextSegments(data string, pending *[]*html.Node, flush func()) {
	for i, part := range splitTextByNewline(data) {
		if i > 0 {
			flush()
		}
		if part == "" {
			continue
		}
		*pending = append(*pending, &html.Node{Type: html.TextNode, Data: part})
	}
}

func appendInlineElement(node *html.Node, pending *[]*html.Node, flush func()) {
	for i, segment := range splitInlineChildren(node) {
		if i > 0 {
			flush()
		}
		if len(segment) == 0 {
			continue
		}
		wrapper := cloneShallow(node)
		for _, child := range segment {
			wrapper.AppendChild(child)
		}
		*pending = append(*pending, wrapper)
	}
}

// splitInlineChildren splits the children of node into paragraph segments at
// literal newlines and <br> elements, cloning inline wrappers per segment so
// every segment stays well-formed when moved into its own <p>.
func splitInlineChildren(node *html.Node) [][]*html.Node {
	var segments [][]*html.Node
	var current []*html.Node
	flush := func() {
		segments = append(segments, current)
		current = nil
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		switch child.Type {
		case html.TextNode:
			for i, part := range splitTextByNewline(child.Data) {
				if i > 0 {
					flush()
				}
				if part != "" {
					current = append(current, &html.Node{Type: html.TextNode, Data: part})
				}
			}
		case html.ElementNode:
			tag := strings.ToLower(child.Data)
			if droppedEPUBTags[tag] {
				continue
			}
			if tag == "br" {
				flush()
				continue
			}
			if tag == "img" {
				current = append(current, cloneShallow(child))
				continue
			}
			for i, segment := range splitInlineChildren(child) {
				if i > 0 {
					flush()
				}
				if len(segment) == 0 {
					continue
				}
				wrapper := cloneShallow(child)
				for _, grandchild := range segment {
					wrapper.AppendChild(grandchild)
				}
				current = append(current, wrapper)
			}
		}
	}
	segments = append(segments, current)
	return segments
}

// splitTextByNewline returns the text split on literal newlines. Whitespace
// adjacent to a newline boundary is removed because it belongs to the source
// line indentation, not to the paragraph text.
func splitTextByNewline(data string) []string {
	data = strings.ReplaceAll(data, "\r\n", "\n")
	data = strings.ReplaceAll(data, "\r", "\n")
	if !strings.Contains(data, "\n") {
		return []string{data}
	}
	parts := strings.Split(data, "\n")
	for i := range parts {
		switch {
		case i == 0:
			parts[i] = strings.TrimRightFunc(parts[i], unicode.IsSpace)
		case i == len(parts)-1:
			parts[i] = strings.TrimLeftFunc(parts[i], unicode.IsSpace)
		default:
			parts[i] = strings.TrimFunc(parts[i], unicode.IsSpace)
		}
	}
	return parts
}

func splitParagraphElement(p *html.Node) []*html.Node {
	segments := splitInlineChildren(p)
	if len(segments) <= 1 {
		return []*html.Node{p}
	}
	out := make([]*html.Node, 0, len(segments))
	for _, segment := range segments {
		if len(segment) == 0 {
			continue
		}
		clone := cloneShallow(p)
		for _, child := range segment {
			clone.AppendChild(child)
		}
		if !trimParagraphElement(clone) {
			continue
		}
		out = append(out, clone)
	}
	return out
}

func buildParagraph(nodes []*html.Node) *html.Node {
	nodes = trimParagraphEdges(nodes)
	if len(nodes) == 0 || !nodesVisible(nodes) {
		return nil
	}
	p := &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
	for _, node := range nodes {
		p.AppendChild(node)
	}
	return p
}

func trimParagraphElement(p *html.Node) bool {
	children := childNodes(p)
	for _, child := range children {
		p.RemoveChild(child)
	}
	children = trimParagraphEdges(children)
	if len(children) == 0 || !nodesVisible(children) {
		return false
	}
	for _, child := range children {
		p.AppendChild(child)
	}
	return true
}

func childNodes(parent *html.Node) []*html.Node {
	var out []*html.Node
	for child := parent.FirstChild; child != nil; child = child.NextSibling {
		out = append(out, child)
	}
	return out
}

func nodesVisible(nodes []*html.Node) bool {
	for _, node := range nodes {
		if hasVisibleContent(node) {
			return true
		}
	}
	return false
}

func hasVisibleContent(node *html.Node) bool {
	switch node.Type {
	case html.TextNode:
		return strings.TrimFunc(node.Data, unicode.IsSpace) != ""
	case html.ElementNode:
		tag := strings.ToLower(node.Data)
		if droppedEPUBTags[tag] {
			return false
		}
		if tag == "img" {
			return true
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if hasVisibleContent(child) {
				return true
			}
		}
	}
	return false
}

func trimParagraphEdges(nodes []*html.Node) []*html.Node {
	for len(nodes) > 0 {
		first := nodes[0]
		if first.Type == html.TextNode {
			first.Data = strings.TrimLeftFunc(first.Data, unicode.IsSpace)
			if first.Data == "" {
				nodes = nodes[1:]
				continue
			}
			break
		}
		if first.Type == html.ElementNode {
			if trimLeadingInline(first) {
				break
			}
			nodes = nodes[1:]
			continue
		}
		break
	}
	for len(nodes) > 0 {
		last := nodes[len(nodes)-1]
		if last.Type == html.TextNode {
			last.Data = strings.TrimRightFunc(last.Data, unicode.IsSpace)
			if last.Data == "" {
				nodes = nodes[:len(nodes)-1]
				continue
			}
			break
		}
		if last.Type == html.ElementNode {
			if trimTrailingInline(last) {
				break
			}
			nodes = nodes[:len(nodes)-1]
			continue
		}
		break
	}
	return nodes
}

func trimLeadingInline(node *html.Node) bool {
	if node.Type == html.TextNode {
		node.Data = strings.TrimLeftFunc(node.Data, unicode.IsSpace)
		return node.Data != ""
	}
	if node.Type != html.ElementNode {
		return false
	}
	tag := strings.ToLower(node.Data)
	if droppedEPUBTags[tag] {
		return false
	}
	if tag == "img" {
		return true
	}
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		switch child.Type {
		case html.TextNode:
			child.Data = strings.TrimLeftFunc(child.Data, unicode.IsSpace)
			if child.Data == "" {
				node.RemoveChild(child)
				child = next
				continue
			}
			return true
		case html.ElementNode:
			if trimLeadingInline(child) {
				return true
			}
			node.RemoveChild(child)
			child = next
		default:
			return true
		}
	}
	return false
}

func trimTrailingInline(node *html.Node) bool {
	if node.Type == html.TextNode {
		node.Data = strings.TrimRightFunc(node.Data, unicode.IsSpace)
		return node.Data != ""
	}
	if node.Type != html.ElementNode {
		return false
	}
	tag := strings.ToLower(node.Data)
	if droppedEPUBTags[tag] {
		return false
	}
	if tag == "img" {
		return true
	}
	for child := node.LastChild; child != nil; {
		prev := child.PrevSibling
		switch child.Type {
		case html.TextNode:
			child.Data = strings.TrimRightFunc(child.Data, unicode.IsSpace)
			if child.Data == "" {
				node.RemoveChild(child)
				child = prev
				continue
			}
			return true
		case html.ElementNode:
			if trimTrailingInline(child) {
				return true
			}
			node.RemoveChild(child)
			child = prev
		default:
			return true
		}
	}
	return false
}

func containsBlockDescendant(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		if blockEPUBTags[strings.ToLower(child.Data)] {
			return true
		}
		if containsBlockDescendant(child) {
			return true
		}
	}
	return false
}

func cloneShallow(node *html.Node) *html.Node {
	clone := &html.Node{
		Type:      node.Type,
		DataAtom:  node.DataAtom,
		Data:      node.Data,
		Namespace: node.Namespace,
	}
	if len(node.Attr) > 0 {
		clone.Attr = append([]html.Attribute(nil), node.Attr...)
	}
	return clone
}
