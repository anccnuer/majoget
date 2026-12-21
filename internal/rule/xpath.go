package rule

import (
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/antchfx/htmlquery"
	"github.com/antchfx/xpath"
	"golang.org/x/net/html"

	"legado-tui/internal/dom"
)

func evalXPath(expr string, input any, ctx *Context) (any, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, nil
	}
	var roots []*dom.Node
	var err error
	if text, ok := input.(string); ok && strings.HasPrefix(strings.TrimSpace(text), "<?xml") {
		base := ""
		if ctx != nil {
			base = ctx.Redirect
			if base == "" {
				base = ctx.BaseURL
			}
		}
		root, parseErr := parseXMLDocument(text, base)
		if parseErr != nil {
			return nil, parseErr
		}
		roots = []*dom.Node{root}
	} else {
		if text, ok := input.(string); ok {
			trimmed := strings.TrimSpace(text)
			// Legado wraps table fragments the same way browser parsers do.
			if strings.HasSuffix(trimmed, "</td>") || strings.HasSuffix(trimmed, "</th>") {
				input = "<table><tbody><tr>" + trimmed + "</tr></tbody></table>"
			} else if strings.HasSuffix(trimmed, "</tr>") {
				input = "<table><tbody>" + trimmed + "</tbody></table>"
			} else if strings.HasSuffix(trimmed, "</tbody>") || strings.HasSuffix(trimmed, "</thead>") || strings.HasSuffix(trimmed, "</tfoot>") {
				input = "<table>" + trimmed + "</table>"
			}
		}
		roots, err = htmlRoots(input, ctx)
		if err != nil {
			return nil, err
		}
	}
	if len(roots) == 0 {
		return nil, nil
	}
	compiled, err := xpath.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("XPath %q 无效或暂不支持: %w", expr, err)
	}
	var nodes []*dom.Node
	var values []string
	for _, root := range roots {
		navigator := htmlquery.CreateXPathNavigator(root.N)
		evaluated := compiled.Evaluate(navigator)
		switch v := evaluated.(type) {
		case *xpath.NodeIterator:
			for v.MoveNext() {
				current := v.Current()
				switch current.NodeType() {
				case xpath.ElementNode:
					if typed, ok := current.(*htmlquery.NodeNavigator); ok {
						if htmlNode := typed.Current(); htmlNode != nil && htmlNode.Type == html.ElementNode {
							nodes = append(nodes, &dom.Node{N: htmlNode, Base: root.Base})
						}
					}
				case xpath.TextNode, xpath.AttributeNode:
					if text := strings.TrimSpace(current.Value()); text != "" {
						values = append(values, text)
					}
				default:
					if text := strings.TrimSpace(fmt.Sprint(current.Value())); text != "" {
						values = append(values, text)
					}
				}
			}
		case string:
			if text := strings.TrimSpace(v); text != "" {
				values = append(values, text)
			}
		case float64:
			values = append(values, strconv.FormatFloat(v, 'f', -1, 64))
		case bool:
			values = append(values, strconv.FormatBool(v))
		case nil:
		default:
			if text := strings.TrimSpace(fmt.Sprint(v)); text != "" {
				values = append(values, text)
			}
		}
	}
	if len(nodes) > 0 && len(values) == 0 {
		return nodes, nil
	}
	if len(nodes) > 0 {
		out := make([]any, 0, len(nodes)+len(values))
		for _, node := range nodes {
			out = append(out, node)
		}
		for _, value := range values {
			out = append(out, value)
		}
		return out, nil
	}
	return values, nil
}

func parseXMLDocument(content, base string) (*dom.Node, error) {
	decoder := xml.NewDecoder(strings.NewReader(content))
	decoder.Strict = false
	root := &html.Node{Type: html.DocumentNode}
	stack := []*html.Node{root}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("XML 解析失败: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			node := &html.Node{Type: html.ElementNode, Data: t.Name.Local}
			for _, attr := range t.Attr {
				name := attr.Name.Local
				if attr.Name.Space != "" && attr.Name.Space != "xmlns" {
					name = attr.Name.Space + ":" + attr.Name.Local
				}
				node.Attr = append(node.Attr, html.Attribute{Key: name, Val: attr.Value})
			}
			parent := stack[len(stack)-1]
			parent.AppendChild(node)
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) > 0 {
				text := string(t)
				if strings.TrimSpace(text) != "" {
					stack[len(stack)-1].AppendChild(&html.Node{Type: html.TextNode, Data: text})
				}
			}
		}
	}
	return &dom.Node{N: root, Base: base}, nil
}
