package rule

import (
	"fmt"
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
	roots, err := htmlRoots(input, ctx)
	if err != nil {
		return nil, err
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
