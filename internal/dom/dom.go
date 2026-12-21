package dom

import (
	"bytes"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Node is an HTML node together with the URL used to resolve relative links.
type Node struct {
	N    *html.Node
	Base string
}

func ParseHTML(content, base string) (*Node, error) {
	doc, err := html.Parse(strings.NewReader(content))
	if err != nil {
		return nil, err
	}
	return &Node{N: doc, Base: base}, nil
}

func (n *Node) IsDocument() bool { return n != nil && n.N != nil && n.N.Type == html.DocumentNode }

func (n *Node) Select(selector string) ([]*Node, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return []*Node{n}, nil
	}
	base, pseudo, err := splitTrailingPseudo(selector)
	if err != nil {
		return nil, err
	}
	matcher, err := cascadia.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("CSS 选择器 %q 无效或暂不支持: %w", base, err)
	}
	htmlNodes := cascadia.QueryAll(n.N, matcher)
	out := make([]*Node, 0, len(htmlNodes))
	for _, node := range htmlNodes {
		out = append(out, &Node{N: node, Base: n.Base})
	}
	if pseudo != "" {
		out, err = filterPseudo(out, pseudo)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

var trailingPseudoPattern = regexp.MustCompile(`^(.*?)(:(eq|lt|gt|contains)\((?:[^()"']|"[^"]*"|'[^']*')*\))\s*$`)

func splitTrailingPseudo(selector string) (base, pseudo string, err error) {
	m := trailingPseudoPattern.FindStringSubmatch(selector)
	if m == nil {
		return selector, "", nil
	}
	base = strings.TrimSpace(m[1])
	if base == "" {
		base = "*"
	}
	return base, m[2], nil
}

func filterPseudo(nodes []*Node, pseudo string) ([]*Node, error) {
	m := regexp.MustCompile(`^:(eq|lt|gt|contains)\((.*)\)$`).FindStringSubmatch(pseudo)
	if m == nil {
		return nodes, nil
	}
	arg := strings.TrimSpace(m[2])
	switch m[1] {
	case "eq":
		index, err := strconv.Atoi(strings.Trim(arg, `"'`))
		if err != nil {
			return nil, fmt.Errorf("无效的 :eq 参数 %q", arg)
		}
		if index < 0 {
			index += len(nodes)
		}
		if index < 0 || index >= len(nodes) {
			return nil, nil
		}
		return []*Node{nodes[index]}, nil
	case "lt", "gt":
		index, err := strconv.Atoi(strings.Trim(arg, `"'`))
		if err != nil {
			return nil, fmt.Errorf("无效的 :%s 参数 %q", m[1], arg)
		}
		if index < 0 {
			index += len(nodes)
		}
		if m[1] == "lt" {
			if index <= 0 {
				return nil, nil
			}
			if index > len(nodes) {
				index = len(nodes)
			}
			return nodes[:index], nil
		}
		start := index + 1
		if start < 0 {
			start = 0
		}
		if start >= len(nodes) {
			return nil, nil
		}
		return nodes[start:], nil
	case "contains":
		needle := strings.ToLower(strings.Trim(arg, `"'`))
		var out []*Node
		for _, node := range nodes {
			if strings.Contains(strings.ToLower(node.Text()), needle) {
				out = append(out, node)
			}
		}
		return out, nil
	}
	return nodes, nil
}

func (n *Node) Attr(name string) string {
	if n == nil || n.N == nil {
		return ""
	}
	for _, attr := range n.N.Attr {
		if attr.Key == name {
			return attr.Val
		}
	}
	return ""
}

func (n *Node) AttrNames() []string {
	if n == nil || n.N == nil {
		return nil
	}
	out := make([]string, 0, len(n.N.Attr))
	for _, attr := range n.N.Attr {
		out = append(out, attr.Key)
	}
	return out
}

func (n *Node) AbsAttr(name string) string {
	value := strings.TrimSpace(n.Attr(name))
	if value == "" || n.Base == "" {
		return value
	}
	base, err := url.Parse(n.Base)
	if err != nil {
		return value
	}
	ref, err := url.Parse(value)
	if err != nil {
		return value
	}
	return base.ResolveReference(ref).String()
}

func (n *Node) Children() []*Node {
	if n == nil || n.N == nil {
		return nil
	}
	var out []*Node
	for child := n.N.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			out = append(out, &Node{N: child, Base: n.Base})
		}
	}
	return out
}

func (n *Node) Parent() *Node {
	if n == nil || n.N == nil || n.N.Parent == nil {
		return nil
	}
	return &Node{N: n.N.Parent, Base: n.Base}
}

// Text mirrors the commonly used Jsoup text() behaviour: visible text with
// whitespace collapsed.
func (n *Node) Text() string {
	if n == nil || n.N == nil {
		return ""
	}
	var b strings.Builder
	appendText(&b, n.N, false)
	return strings.Join(strings.Fields(b.String()), " ")
}

// OwnText returns only text nodes that are direct children of this node.
func (n *Node) OwnText() string {
	if n == nil || n.N == nil {
		return ""
	}
	var b strings.Builder
	for child := n.N.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			b.WriteString(child.Data)
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func appendText(b *strings.Builder, node *html.Node, preserveBreaks bool) {
	if node.Type == html.TextNode {
		b.WriteString(node.Data)
		if preserveBreaks {
			b.WriteByte(' ')
		} else {
			b.WriteByte(' ')
		}
		return
	}
	if node.Type == html.ElementNode && (node.DataAtom == atom.Script || node.DataAtom == atom.Style || node.DataAtom == atom.Noscript) {
		return
	}
	if node.Type == html.ElementNode && isBlock(node.DataAtom) {
		b.WriteByte('\n')
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		appendText(b, child, preserveBreaks)
	}
	if node.Type == html.ElementNode && isBlock(node.DataAtom) {
		b.WriteByte('\n')
	}
}

func isBlock(a atom.Atom) bool {
	switch a {
	case atom.P, atom.Div, atom.Br, atom.Li, atom.Tr, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Blockquote, atom.Section, atom.Article, atom.Pre, atom.Dd, atom.Dt:
		return true
	}
	return false
}

// ParagraphText converts HTML into readable plain text while preserving
// paragraph and line boundaries. It is used by TXT export and diagnostics.
func ParagraphText(content, base string) string {
	root, err := ParseHTML(content, base)
	if err != nil {
		return strings.TrimSpace(content)
	}
	var b strings.Builder
	appendReadableText(&b, root.N)
	lines := strings.Split(strings.ReplaceAll(b.String(), "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func appendReadableText(b *strings.Builder, node *html.Node) {
	if node.Type == html.TextNode {
		b.WriteString(node.Data)
		return
	}
	if node.Type == html.ElementNode {
		switch node.DataAtom {
		case atom.Script, atom.Style, atom.Noscript, atom.Head:
			return
		case atom.Br:
			b.WriteByte('\n')
			return
		case atom.P, atom.Div, atom.Li, atom.Tr, atom.Blockquote, atom.Section, atom.Article,
			atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Pre, atom.Dt, atom.Dd:
			b.WriteByte('\n')
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				appendReadableText(b, child)
			}
			b.WriteByte('\n')
			return
		}
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		appendReadableText(b, child)
	}
}

func (n *Node) InnerHTML() string {
	if n == nil || n.N == nil {
		return ""
	}
	var b bytes.Buffer
	for child := n.N.FirstChild; child != nil; child = child.NextSibling {
		_ = html.Render(&b, child)
	}
	return b.String()
}

func (n *Node) OuterHTML() string {
	if n == nil || n.N == nil {
		return ""
	}
	if n.N.Type == html.DocumentNode {
		return n.InnerHTML()
	}
	var b bytes.Buffer
	_ = html.Render(&b, n.N)
	return b.String()
}

func (n *Node) Tag() string {
	if n == nil || n.N == nil {
		return ""
	}
	return strings.ToLower(n.N.Data)
}

// Document returns the owning document, used when an absolute selector needs
// to run from the root.
func (n *Node) Document() *Node {
	if n == nil || n.N == nil {
		return nil
	}
	node := n.N
	for node.Parent != nil {
		node = node.Parent
	}
	return &Node{N: node, Base: n.Base}
}

func SelectNodes(root *html.Node, selector string) ([]*html.Node, error) {
	matcher, err := cascadia.Parse(selector)
	if err != nil {
		return nil, err
	}
	return cascadia.QueryAll(root, matcher), nil
}
