package rule

import (
	"encoding/json"
	"fmt"
	"strconv"

	"legado-tui/internal/dom"
	"legado-tui/internal/jsenv"
)

func valueStrings(value any) []string {
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if item != "" {
				out = append(out, item)
			}
		}
		return out
	case *jsenv.DOMNodes:
		if v == nil {
			return nil
		}
		return nodeTexts(v.Nodes)
	case []*dom.Node:
		return nodeTexts(v)
	case *dom.Node:
		return nodeTexts([]*dom.Node{v})
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, valueStrings(item)...)
		}
		return out
	case json.Number:
		return []string{v.String()}
	case float64:
		return []string{strconv.FormatFloat(v, 'f', -1, 64)}
	case float32:
		return []string{strconv.FormatFloat(float64(v), 'f', -1, 32)}
	case int:
		return []string{strconv.Itoa(v)}
	case int64:
		return []string{strconv.FormatInt(v, 10)}
	case bool:
		return []string{strconv.FormatBool(v)}
	case map[string]any:
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		return []string{string(encoded)}
	default:
		text := fmt.Sprint(v)
		if text == "" || text == "<nil>" {
			return nil
		}
		return []string{text}
	}
}

func nodeTexts(nodes []*dom.Node) []string {
	out := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if node == nil {
			continue
		}
		if text := node.Text(); text != "" {
			out = append(out, text)
		}
	}
	return out
}

func valueItems(value any) []any {
	switch v := value.(type) {
	case nil:
		return nil
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			switch node := item.(type) {
			case *jsenv.DOMNodes:
				if node != nil {
					for _, n := range node.Nodes {
						out = append(out, n)
					}
				}
			case []any:
				out = append(out, valueItems(node)...)
			default:
				out = append(out, item)
			}
		}
		return out
	case []string:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, item)
		}
		return out
	case []*dom.Node:
		if len(v) == 0 {
			return nil
		}
		out := make([]any, 0, len(v))
		for _, node := range v {
			out = append(out, node)
		}
		return out
	case *jsenv.DOMNodes:
		if v == nil || len(v.Nodes) == 0 {
			return nil
		}
		out := make([]any, 0, len(v.Nodes))
		for _, node := range v.Nodes {
			out = append(out, node)
		}
		return out
	case *dom.Node:
		if v == nil {
			return nil
		}
		return []any{v}
	case map[string]any:
		return []any{v}
	default:
		return []any{value}
	}
}

func valueString(value any) string {
	values := valueStrings(value)
	return firstNonEmpty(values)
}

func toDOMNodes(value any) []*dom.Node {
	switch v := value.(type) {
	case *jsenv.DOMNodes:
		if v == nil {
			return nil
		}
		return v.Nodes
	case []*dom.Node:
		return v
	case *dom.Node:
		if v == nil {
			return nil
		}
		return []*dom.Node{v}
	case []any:
		var out []*dom.Node
		for _, item := range v {
			out = append(out, toDOMNodes(item)...)
		}
		return out
	}
	return nil
}

func isScalarString(value any) bool {
	switch value.(type) {
	case string, json.Number, float64, float32, int, int64, bool:
		return true
	}
	return false
}
