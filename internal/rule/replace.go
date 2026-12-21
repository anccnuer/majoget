package rule

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/dlclark/regexp2"

	"legado-tui/internal/dom"
	"legado-tui/internal/jsenv"
)

const regexTimeout = 2 * time.Second

func applyPostRule(result any, pattern, replacement string, firstOnly bool) (any, error) {
	if pattern == "" {
		return result, nil
	}
	re, err := regexp2.Compile(pattern, regexp2.None)
	if err != nil {
		return nil, fmt.Errorf("替换正则 %q 无效: %w", pattern, err)
	}
	re.MatchTimeout = regexTimeout

	replaceString := func(value string) (string, error) {
		if firstOnly {
			// Legado's ### semantics: locate the first match, keep only that
			// matched substring, and apply replaceFirst inside it. If there is
			// no match the result is empty.
			match, findErr := re.FindStringMatch(value)
			if findErr != nil {
				return "", findErr
			}
			if match == nil {
				return "", nil
			}
			matched := match.String()
			replaced, replaceErr := re.Replace(matched, replacement, 0, 1)
			if replaceErr != nil {
				return "", replaceErr
			}
			return replaced, nil
		}
		return re.Replace(value, replacement, 0, -1)
	}

	switch v := result.(type) {
	case nil:
		return nil, nil
	case string:
		return replaceString(v)
	case captureGroups:
		out := make([]string, 0, len(v))
		for _, item := range v {
			replaced, err := replaceString(item)
			if err != nil {
				return nil, err
			}
			out = append(out, replaced)
		}
		return out, nil
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			replaced, err := replaceString(item)
			if err != nil {
				return nil, err
			}
			if replaced != "" {
				out = append(out, replaced)
			}
		}
		return out, nil
	case *jsenv.DOMNodes:
		return applyPostRule(toDOMNodes(v), pattern, replacement, firstOnly)
	case *dom.Node:
		return applyPostRule([]*dom.Node{v}, pattern, replacement, firstOnly)
	case []*dom.Node:
		out := make([]string, 0, len(v))
		for _, node := range v {
			if node == nil {
				continue
			}
			replaced, err := replaceString(node.OuterHTML())
			if err != nil {
				return nil, err
			}
			if replaced != "" {
				out = append(out, replaced)
			}
		}
		return out, nil
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			replaced, err := applyPostRule(item, pattern, replacement, firstOnly)
			if err != nil {
				return nil, err
			}
			out = append(out, replaced)
		}
		return out, nil
	case map[string]any:
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return replaceString(string(encoded))
	default:
		return replaceString(fmt.Sprint(v))
	}
}
