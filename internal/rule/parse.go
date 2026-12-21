package rule

import "strings"

type postRule struct {
	regex       string
	replacement string
	firstOnly   bool
}

func splitPostRule(text string) (string, postRule, bool) {
	index := strings.Index(text, "##")
	if index < 0 {
		return text, postRule{}, false
	}
	base := text[:index]
	rest := text[index+2:]
	firstOnly := strings.HasSuffix(rest, "###")
	if firstOnly {
		rest = rest[:len(rest)-3]
	}
	parts := strings.SplitN(rest, "##", 2)
	regex := parts[0]
	if regex == "" {
		return base, postRule{}, false
	}
	replacement := ""
	if len(parts) == 2 {
		replacement = parts[1]
	}
	return base, postRule{regex: regex, replacement: replacement, firstOnly: firstOnly}, true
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
			if depthBrace > 0 {
				depthBrace++
			}
		case '}':
			if depthBrace > 0 {
				depthBrace--
			}
		}
		// Braces are only structural after a '[' or '$' context. Treating them
		// as transparent avoids surprising CSS selectors while still protecting
		// JSONPath filter expressions.
		if depthSquare == 0 && depthRound == 0 && quote == 0 && strings.HasPrefix(text[i:], sep) {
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
