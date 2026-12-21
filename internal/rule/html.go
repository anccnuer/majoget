package rule

import (
	"fmt"
	"strings"

	"legado-tui/internal/dom"
)

func evalHTML(ruleText string, input any, ctx *Context, explicitCSS bool) (any, error) {
	ruleText = strings.TrimSpace(ruleText)
	if explicitCSS {
		if len(ruleText) >= len("@css:") && strings.EqualFold(ruleText[:len("@css:")], "@css:") {
			ruleText = strings.TrimSpace(ruleText[len("@css:"):])
		}
	}
	if ruleText == "" {
		return nil, nil
	}
	roots, err := htmlRoots(input, ctx)
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		return nil, nil
	}
	parts := splitChain(ruleText)
	if len(parts) == 0 {
		return nil, nil
	}
	current := roots
	for i, part := range parts {
		forceCSS := explicitCSS && i == 0
		if i == len(parts)-1 && isAccessor(part, forceCSS) {
			return applyAccessor(current, part, ctx), nil
		}
		next, err := applyHTMLSelector(current, part, forceCSS)
		if err != nil {
			return nil, err
		}
		current = next
		if len(current) == 0 {
			return []*dom.Node{}, nil
		}
	}
	return current, nil
}

func htmlRoots(input any, ctx *Context) ([]*dom.Node, error) {
	base := ""
	if ctx != nil {
		base = ctx.BaseURL
		if base == "" {
			base = ctx.Redirect
		}
	}
	switch v := input.(type) {
	case nil:
		return nil, nil
	case *dom.Node:
		if v == nil || v.N == nil {
			return nil, nil
		}
		return []*dom.Node{v}, nil
	case []*dom.Node:
		return v, nil
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, nil
		}
		root, err := dom.ParseHTML(v, base)
		if err != nil {
			return nil, fmt.Errorf("HTML 解析失败: %w", err)
		}
		return []*dom.Node{root}, nil
	case []byte:
		return htmlRoots(string(v), ctx)
	default:
		return nil, fmt.Errorf("HTML 规则无法处理输入类型 %T", input)
	}
}

func isAccessor(part string, forceCSS bool) bool {
	if forceCSS {
		return false
	}
	part = strings.TrimSpace(part)
	if part == "" {
		return false
	}
	lower := strings.ToLower(part)
	switch lower {
	case "text", "owntext", "textnodes", "html", "all":
		return true
	}
	if strings.HasPrefix(lower, "abs:") || strings.HasPrefix(lower, "attr(") || strings.HasPrefix(lower, "attr.") {
		return true
	}
	if lower == "children" || lower == "tag" || lower == "class" || lower == "id" || lower == "text" {
		return false
	}
	if strings.ContainsAny(part, ".#[]():>+~*, \t") {
		return false
	}
	return true
}

func applyHTMLSelector(nodes []*dom.Node, selector string, forceCSS bool) ([]*dom.Node, error) {
	selector = strings.TrimSpace(selector)
	lower := strings.ToLower(selector)
	var out []*dom.Node
	for _, node := range nodes {
		var selected []*dom.Node
		var err error
		switch {
		case forceCSS:
			selected, err = node.Select(selector)
		case selector == "children":
			selected = node.Children()
		case strings.HasPrefix(lower, "class."):
			class := strings.TrimSpace(selector[len("class."):])
			selected, err = node.Select("." + class)
		case strings.HasPrefix(lower, "tag."):
			tag := strings.TrimSpace(selector[len("tag."):])
			selected, err = node.Select(tag)
		case strings.HasPrefix(lower, "id."):
			id := strings.TrimSpace(selector[len("id."):])
			selected, err = node.Select("#" + id)
		case strings.HasPrefix(lower, "text."):
			needle := strings.ToLower(strings.TrimSpace(selector[len("text."):]))
			candidates, selectErr := node.Select("*")
			if selectErr != nil {
				err = selectErr
				break
			}
			if strings.Contains(strings.ToLower(node.OwnText()), needle) {
				selected = append(selected, node)
			}
			for _, candidate := range candidates {
				if strings.Contains(strings.ToLower(candidate.OwnText()), needle) {
					selected = append(selected, candidate)
				}
			}
		default:
			selected, err = node.Select(selector)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, selected...)
	}
	return out, nil
}

func applyAccessor(nodes []*dom.Node, accessor string, ctx *Context) []string {
	accessor = strings.TrimSpace(accessor)
	lower := strings.ToLower(accessor)
	if lower == "html" || lower == "all" {
		var b strings.Builder
		for _, node := range nodes {
			if node == nil {
				continue
			}
			b.WriteString(node.OuterHTML())
		}
		if b.Len() == 0 {
			return nil
		}
		return []string{b.String()}
	}
	out := make([]string, 0, len(nodes))
	seen := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		if node == nil {
			continue
		}
		var values []string
		switch {
		case lower == "text":
			values = []string{node.Text()}
		case lower == "owntext":
			values = []string{node.OwnText()}
		case lower == "textnodes":
			values = strings.Split(node.OwnText(), " ")
		case strings.HasPrefix(lower, "abs:"):
			values = []string{node.AbsAttr(accessor[len("abs:"):])}
		case strings.HasPrefix(lower, "attr(") && strings.HasSuffix(accessor, ")"):
			values = []string{node.Attr(accessor[len("attr(") : len(accessor)-1])}
		case strings.HasPrefix(lower, "attr."):
			values = []string{node.Attr(accessor[len("attr."):])}
		default:
			values = []string{node.Attr(accessor)}
		}
		for _, value := range values {
			if value == "" || seen[value] {
				continue
			}
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}
