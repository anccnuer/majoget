package rule

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type postRule struct {
	regex       string
	replacement string
	firstOnly   bool
}

// parsePostRule follows Legado's split-on-"##" convention:
//
//	rule##regex##replacement       -> replace all matches
//	rule##regex##replacement###    -> only the first matched fragment is kept
//
// Splitting the whole string (instead of SplitN) keeps the trailing "###"
// marker visible as an extra segment, which is how Legado detects first-only.
func parsePostRule(text string) (string, postRule, bool) {
	if !strings.Contains(text, "##") {
		return text, postRule{}, false
	}
	parts := strings.Split(text, "##")
	base := strings.TrimSpace(parts[0])
	var post postRule
	if len(parts) > 1 {
		post.regex = parts[1]
	}
	if len(parts) > 2 {
		post.replacement = parts[2]
	}
	if len(parts) > 3 {
		post.firstOnly = true
	}
	if post.regex == "" {
		return base, postRule{}, false
	}
	return base, post, true
}

// splitPostRule is kept as a compatibility wrapper for callers that only need
// the old return shape.
func splitPostRule(text string) (string, postRule, bool) {
	return parsePostRule(text)
}

// splitTopLevel splits on a separator that appears outside brackets, braces,
// parentheses and quoted strings. It keeps selectors such as
// `a[href="x&&y"]` and nested JSONPath filters intact.
func splitTopLevel(text, sep string) []string {
	if sep == "" {
		return []string{text}
	}
	var parts []string
	start := 0
	depthSquare, depthRound, depthBrace := 0, 0, 0
	var quote byte
	escaped := false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '[':
			depthSquare++
		case ']':
			if depthSquare > 0 {
				depthSquare--
			}
		case '(':
			depthRound++
		case ')':
			if depthRound > 0 {
				depthRound--
			}
		case '{':
			depthBrace++
		case '}':
			if depthBrace > 0 {
				depthBrace--
			}
		}
		if depthSquare == 0 && depthRound == 0 && depthBrace == 0 && quote == 0 && strings.HasPrefix(text[i:], sep) {
			parts = append(parts, text[start:i])
			i += len(sep) - 1
			start = i + 1
		}
	}
	if len(parts) == 0 {
		return []string{text}
	}
	parts = append(parts, text[start:])
	return parts
}

// findTopLevelOperator finds the earliest rule operator among &&, || and %%
// at nesting depth zero. This mirrors RuleAnalyzer.splitRule, which chooses the
// first operator that appears in the string instead of using a fixed priority.
func findTopLevelOperator(text string) (string, int) {
	ops := []string{"&&", "||", "%%"}
	depthSquare, depthRound, depthBrace := 0, 0, 0
	var quote byte
	escaped := false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
			continue
		case '[':
			depthSquare++
			continue
		case ']':
			if depthSquare > 0 {
				depthSquare--
			}
			continue
		case '(':
			depthRound++
			continue
		case ')':
			if depthRound > 0 {
				depthRound--
			}
			continue
		case '{':
			depthBrace++
			continue
		case '}':
			if depthBrace > 0 {
				depthBrace--
			}
			continue
		}
		if depthSquare != 0 || depthRound != 0 || depthBrace != 0 {
			continue
		}
		for _, op := range ops {
			if strings.HasPrefix(text[i:], op) {
				return op, i
			}
		}
	}
	return "", -1
}

func splitChain(text string) []string {
	parts := splitTopLevel(text, "@")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	if len(out) == 0 {
		return []string{strings.TrimSpace(text)}
	}
	return out
}

var putRulePattern = regexp.MustCompile(`(?is)@put:\{([^{}]*)\}`)

// extractPutRules removes @put:{...} directives and returns their key -> rule
// map. Legado evaluates these before the segment itself.
func extractPutRules(text string) (string, map[string]string) {
	matches := putRulePattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text, nil
	}
	put := make(map[string]string)
	var b strings.Builder
	cursor := 0
	for _, match := range matches {
		b.WriteString(text[cursor:match[0]])
		cursor = match[1]
		body := text[match[2]:match[3]]
		parsed := map[string]string{}
		if err := json.Unmarshal([]byte("{"+body+"}"), &parsed); err != nil {
			// Accept GSON-like lenient input for simple maps.
			var raw map[string]any
			if err2 := json.Unmarshal([]byte("{"+body+"}"), &raw); err2 == nil {
				for key, value := range raw {
					parsed[key] = fmt.Sprint(value)
				}
			} else {
				if lenient, ok := looseMap(body); ok {
					parsed = lenient
				}
			}
		}
		for key, value := range parsed {
			put[key] = value
		}
	}
	b.WriteString(text[cursor:])
	return b.String(), put
}

// looseMap handles the common malformed-map cases seen in real book sources:
// single quoted keys/values and trailing commas.
func looseMap(body string) (map[string]string, bool) {
	fixed := "{" + strings.TrimSpace(body) + "}"
	fixed = strings.ReplaceAll(fixed, "'", `"`)
	fixed = regexp.MustCompile(`,\s*}`).ReplaceAllString(fixed, "}")
	fixed = regexp.MustCompile(`([{,{]\s*)([A-Za-z_][A-Za-z0-9_-]*)(\s*:)`).ReplaceAllString(fixed, `$1"$2"$3`)
	var parsed map[string]string
	if err := json.Unmarshal([]byte(fixed), &parsed); err != nil {
		return nil, false
	}
	return parsed, true
}
