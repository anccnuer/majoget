package rule

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"legado-tui/internal/dom"
	"legado-tui/internal/jsenv"
)

func evalHTML(ruleText string, input any, ctx *Context, explicitCSS bool, forElements bool) (any, error) {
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
		if !forElements && i == len(parts)-1 && isAccessor(part, forceCSS) {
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
		base = ctx.Redirect
		if base == "" {
			base = ctx.BaseURL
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
	case *jsenv.DOMNodes:
		if v == nil {
			return nil, nil
		}
		return v.Nodes, nil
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
	if lower == "children" || lower == "tag" || lower == "class" || lower == "id" {
		return false
	}
	if strings.ContainsAny(part, ".#[]():>+~*, \t") {
		return false
	}
	return true
}

// htmlIndexSpec describes Legado's JSoup element index extensions:
// tag.div.-1, tag.div!0, tag.div[1,3:-2:-10,2], tag.div[-1:0].
type htmlIndexSpec struct {
	exclude bool
	bracket bool
	tokens  []string
	dotNums []int
}

var (
	bracketIndexPattern = regexp.MustCompile(`^\s*!?\s*(?:(?:-?\d+)?(?::-?\d+){0,2}|-?\d+)(?:\s*,\s*(?:(?:-?\d+)?(?::-?\d+){0,2}|-?\d+))*\s*$`)
	dotIndexPattern     = regexp.MustCompile(`^(.*?)([.!])(-?\d+(?::-?\d+)*)$`)
)

func splitSelectorIndex(selector string) (base string, spec htmlIndexSpec, ok bool) {
	selector = strings.TrimSpace(selector)
	if strings.HasSuffix(selector, "]") {
		if open := strings.LastIndex(selector, "["); open >= 0 {
			content := selector[open+1 : len(selector)-1]
			if bracketIndexPattern.MatchString(content) {
				base = strings.TrimSpace(selector[:open])
				spec.bracket = true
				if strings.HasPrefix(base, "!") {
					spec.exclude = true
					base = strings.TrimSpace(strings.TrimPrefix(base, "!"))
				}
				trimmed := strings.TrimSpace(content)
				if strings.HasPrefix(trimmed, "!") {
					spec.exclude = true
					trimmed = strings.TrimSpace(trimmed[1:])
				}
				for _, token := range strings.Split(trimmed, ",") {
					spec.tokens = append(spec.tokens, strings.TrimSpace(token))
				}
				return base, spec, true
			}
		}
	}
	if match := dotIndexPattern.FindStringSubmatch(selector); match != nil {
		base = strings.TrimSpace(match[1])
		spec.exclude = match[2] == "!"
		for _, numText := range strings.Split(match[3], ":") {
			if numText == "" {
				continue
			}
			n, err := strconv.Atoi(numText)
			if err != nil {
				return selector, htmlIndexSpec{}, false
			}
			spec.dotNums = append(spec.dotNums, n)
		}
		return base, spec, true
	}
	return selector, htmlIndexSpec{}, false
}

func applyHTMLSelector(nodes []*dom.Node, selector string, forceCSS bool) ([]*dom.Node, error) {
	selector = strings.TrimSpace(selector)
	lower := strings.ToLower(selector)
	baseSelector := selector
	var indexSpec htmlIndexSpec
	hasIndex := false
	if !forceCSS {
		if b, spec, ok := splitSelectorIndex(selector); ok {
			baseSelector = b
			indexSpec = spec
			hasIndex = true
		}
	}
	var out []*dom.Node
	for _, node := range nodes {
		if node == nil {
			continue
		}
		var selected []*dom.Node
		var err error
		baseLower := strings.ToLower(baseSelector)
		switch {
		case forceCSS:
			if baseSelector == "" {
				selected = node.Children()
			} else {
				selected, err = node.Select(baseSelector)
			}
		case baseSelector == "" || strings.EqualFold(baseSelector, "children"):
			selected = node.Children()
		case strings.HasPrefix(baseLower, "class."):
			class := strings.TrimSpace(baseSelector[len("class."):])
			selected, err = node.Select("." + class)
		case strings.HasPrefix(baseLower, "tag."):
			tag := strings.TrimSpace(baseSelector[len("tag."):])
			selected, err = node.Select(tag)
		case strings.HasPrefix(baseLower, "id."):
			id := strings.TrimSpace(baseSelector[len("id."):])
			selected, err = node.Select("#" + id)
		case strings.HasPrefix(baseLower, "text."):
			needle := strings.ToLower(strings.TrimSpace(baseSelector[len("text."):]))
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
			selected, err = node.Select(baseSelector)
		}
		if err != nil {
			return nil, err
		}
		if hasIndex {
			selected, err = applyHTMLIndex(selected, indexSpec)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, selected...)
	}
	_ = lower
	return out, nil
}

func applyHTMLIndex(nodes []*dom.Node, spec htmlIndexSpec) ([]*dom.Node, error) {
	length := len(nodes)
	if length == 0 {
		return nil, nil
	}
	var indexes []int
	seen := map[int]bool{}
	add := func(index int) {
		if index >= 0 && index < length && !seen[index] {
			seen[index] = true
			indexes = append(indexes, index)
		}
	}
	resolveSingle := func(n int) (int, bool) {
		if n >= 0 && n < length {
			return n, true
		}
		if n < 0 && -n <= length {
			return n + length, true
		}
		return 0, false
	}
	if !spec.bracket {
		for _, n := range spec.dotNums {
			if resolved, ok := resolveSingle(n); ok {
				add(resolved)
			}
		}
	} else {
		for _, token := range spec.tokens {
			if !strings.Contains(token, ":") {
				n, err := strconv.Atoi(strings.TrimSpace(token))
				if err != nil {
					continue
				}
				if resolved, ok := resolveSingle(n); ok {
					add(resolved)
				}
				continue
			}
			parts := strings.Split(token, ":")
			if len(parts) < 2 || len(parts) > 3 {
				continue
			}
			startHas := strings.TrimSpace(parts[0]) != ""
			endHas := strings.TrimSpace(parts[1]) != ""
			var start, end, step int
			start = 0
			end = length - 1
			step = 1
			if startHas {
				parsed, err := strconv.Atoi(strings.TrimSpace(parts[0]))
				if err != nil {
					continue
				}
				start = parsed
			}
			if endHas {
				parsed, err := strconv.Atoi(strings.TrimSpace(parts[1]))
				if err != nil {
					continue
				}
				end = parsed
			}
			if len(parts) == 3 && strings.TrimSpace(parts[2]) != "" {
				parsed, err := strconv.Atoi(strings.TrimSpace(parts[2]))
				if err != nil || parsed == 0 {
					continue
				}
				step = parsed
			}
			if start < 0 {
				start += length
			}
			if end < 0 {
				end += length
			}
			if (start < 0 && end < 0) || (start >= length && end >= length) {
				continue
			}
			if start >= length {
				start = length - 1
			} else if start < 0 {
				start = 0
			}
			if end >= length {
				end = length - 1
			} else if end < 0 {
				end = 0
			}
			if start == end || step >= length {
				add(start)
				continue
			}
			if step < 0 {
				if -step < length {
					step += length
				} else {
					step = 1
				}
			}
			if step <= 0 {
				step = 1
			}
			if end > start {
				for i := start; i <= end; i += step {
					add(i)
				}
			} else {
				for i := start; i >= end; i -= step {
					add(i)
				}
			}
		}
	}
	if spec.exclude {
		remove := map[int]bool{}
		for _, idx := range indexes {
			remove[idx] = true
		}
		out := make([]*dom.Node, 0, length-len(remove))
		for i, node := range nodes {
			if !remove[i] {
				out = append(out, node)
			}
		}
		return out, nil
	}
	out := make([]*dom.Node, 0, len(indexes))
	for _, idx := range indexes {
		out = append(out, nodes[idx])
	}
	return out, nil
}

var (
	htmlScriptStylePattern = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>[\s\S]*?</(?:script|style)>`)
)

func applyAccessor(nodes []*dom.Node, accessor string, ctx *Context) []string {
	accessor = strings.TrimSpace(accessor)
	lower := strings.ToLower(accessor)
	if lower == "html" || lower == "all" {
		var b strings.Builder
		for _, node := range nodes {
			if node == nil {
				continue
			}
			htmlText := node.OuterHTML()
			if lower == "html" {
				htmlText = htmlScriptStylePattern.ReplaceAllString(htmlText, "")
			}
			b.WriteString(htmlText)
		}
		if b.Len() == 0 {
			return nil
		}
		return []string{b.String()}
	}
	out := make([]string, 0, len(nodes))
	seen := map[string]bool{}
	for _, node := range nodes {
		if node == nil {
			continue
		}
		var values []string
		dedupe := false
		switch {
		case lower == "text":
			values = []string{node.Text()}
		case lower == "owntext":
			values = []string{node.OwnText()}
		case lower == "textnodes":
			values = []string{ownTextNodesJoined(node)}
		case strings.HasPrefix(lower, "abs:"):
			values = []string{node.AbsAttr(accessor[len("abs:"):])}
			dedupe = true
		case strings.HasPrefix(lower, "attr(") && strings.HasSuffix(accessor, ")"):
			values = []string{node.Attr(accessor[len("attr(") : len(accessor)-1])}
			dedupe = true
		case strings.HasPrefix(lower, "attr."):
			values = []string{node.Attr(accessor[len("attr."):])}
			dedupe = true
		default:
			values = []string{node.Attr(accessor)}
			dedupe = true
		}
		for _, value := range values {
			if value == "" {
				continue
			}
			if dedupe {
				if seen[value] {
					continue
				}
				seen[value] = true
			}
			out = append(out, value)
		}
	}
	return out
}

func ownTextNodesJoined(node *dom.Node) string {
	if node == nil || node.N == nil {
		return ""
	}
	var parts []string
	for child := node.N.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			if text := strings.TrimSpace(child.Data); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "\n")
}
