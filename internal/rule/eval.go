package rule

import (
	"regexp"
	"strings"

	"legado-tui/internal/dom"
	"legado-tui/internal/jsenv"
)

// String evaluates a rule and joins all non-empty string results with a
// newline, matching Legado's JSoup getString behaviour (multiple paragraphs or
// fields are not silently reduced to the first match).
func (e *Engine) String(ruleText string, input any, ctx *Context) (string, error) {
	values, err := e.Strings(ruleText, input, ctx)
	if err != nil {
		return "", err
	}
	nonEmpty := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			nonEmpty = append(nonEmpty, value)
		}
	}
	return strings.Join(nonEmpty, "\n"), nil
}

// FirstString returns only the first non-empty result. Legado uses this
// behaviour for URL-valued fields even when a selector matches several nodes.
func (e *Engine) FirstString(ruleText string, input any, ctx *Context) (string, error) {
	values, err := e.Strings(ruleText, input, ctx)
	if err != nil {
		return "", err
	}
	for _, value := range values {
		if value != "" {
			return value, nil
		}
	}
	return "", nil
}

// Strings evaluates a rule and returns all string values in document order.
func (e *Engine) Strings(ruleText string, input any, ctx *Context) ([]string, error) {
	if strings.TrimSpace(ruleText) == "" {
		return nil, nil
	}
	result, err := e.run(ruleText, input, ctx)
	if err != nil {
		return nil, err
	}
	return valueStrings(result), nil
}

// Elements evaluates a list rule. HTML selections, JSON arrays and JavaScript
// arrays are all returned as an ordered list of items.
func (e *Engine) Elements(ruleText string, input any, ctx *Context) ([]any, error) {
	if strings.TrimSpace(ruleText) == "" {
		return nil, nil
	}
	result, err := e.run(ruleText, input, ctx)
	if err != nil {
		return nil, err
	}
	return valueItems(result), nil
}

func (e *Engine) run(ruleText string, input any, ctx *Context) (any, error) {
	if ctx == nil {
		ctx = &Context{}
	}
	segments := splitJSSegments(ruleText)
	if len(segments) == 0 {
		return nil, nil
	}
	current := input
	for _, segment := range segments {
		text := strings.TrimSpace(segment.text)
		if segment.isJS {
			if text == "" {
				continue
			}
			env := scriptEnv(ctx, scriptInput(current), input)
			value, err := jsenv.Eval(text, env)
			if err != nil {
				return nil, classifyScriptError(err)
			}
			current = normalizeScriptResult(value)
			continue
		}
		if text == "" {
			continue
		}
		value, err := e.evalBase(text, current, ctx)
		if err != nil {
			return nil, err
		}
		current = value
	}
	return current, nil
}

func (e *Engine) evalBase(text string, input any, ctx *Context) (any, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	base, post, hasPost := splitPostRule(text)
	var result any
	var err error
	if strings.TrimSpace(base) == "" && hasPost {
		result = input
	} else {
		result, err = e.evalOperators(base, input, ctx)
		if err != nil {
			return nil, err
		}
	}
	if !hasPost {
		return result, nil
	}
	return applyPostRule(result, post.regex, post.replacement, post.firstOnly)
}

func (e *Engine) evalOperators(text string, input any, ctx *Context) (any, error) {
	text = strings.TrimSpace(text)
	for _, op := range []string{"||", "&&", "%%"} {
		parts := splitTopLevel(text, op)
		if len(parts) < 2 {
			continue
		}
		results := make([]any, 0, len(parts))
		for _, part := range parts {
			value, err := e.run(strings.TrimSpace(part), input, ctx)
			if err != nil {
				return nil, err
			}
			results = append(results, value)
			if op == "||" && hasContent(value) {
				return value, nil
			}
		}
		switch op {
		case "&&", "||":
			var combined []any
			for _, value := range results {
				combined = append(combined, valueItems(value)...)
			}
			return combined, nil
		case "%%":
			lists := make([][]any, len(results))
			maxLen := 0
			for i, value := range results {
				lists[i] = valueItems(value)
				if len(lists[i]) > maxLen {
					maxLen = len(lists[i])
				}
			}
			var interleaved []any
			for i := 0; i < maxLen; i++ {
				for _, list := range lists {
					if i < len(list) {
						interleaved = append(interleaved, list[i])
					}
				}
			}
			return interleaved, nil
		}
	}
	return e.evalSingle(text, input, ctx)
}

func (e *Engine) evalSingle(text string, input any, ctx *Context) (any, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	if strings.Contains(text, "{{") && strings.Contains(text, "}}") {
		return e.evalTemplate(text, input, ctx)
	}
	if values, ok := input.(map[string]any); ok {
		if value, exists := values[text]; exists {
			return value, nil
		}
		lower := strings.ToLower(text)
		if !strings.HasPrefix(text, "$") && !strings.HasPrefix(lower, "@json:") &&
			!strings.HasPrefix(lower, "@xpath:") && !strings.HasPrefix(lower, "@css:") {
			return nil, nil
		}
	}

	lower := strings.ToLower(text)
	switch {
	case strings.HasPrefix(lower, "@json:"):
		return evalJSONPath(strings.TrimSpace(text[len("@json:"):]), input, ctx)
	case strings.HasPrefix(text, "$"):
		return evalJSONPath(text, input, ctx)
	case strings.HasPrefix(lower, "@xpath:"):
		return evalXPath(strings.TrimSpace(text[len("@xpath:"):]), input, ctx)
	case strings.HasPrefix(text, "/"):
		return evalXPath(text, input, ctx)
	case strings.HasPrefix(lower, "@css:"):
		return evalHTML(text, input, ctx, true)
	default:
		return evalHTML(text, input, ctx, false)
	}
}

func (e *Engine) evalTemplate(text string, input any, ctx *Context) (string, error) {
	env := scriptEnv(ctx, input, input)
	value, err := jsenv.EvalTemplate(text, env)
	if err != nil {
		return "", classifyScriptError(err)
	}
	return value, nil
}

func scriptEnv(ctx *Context, result any, src any) jsenv.Env {
	if ctx.Src != nil {
		src = ctx.Src
	}
	return jsenv.Env{
		Result:  result,
		Src:     src,
		BaseURL: ctx.BaseURL,
		Key:     ctx.Key,
		Page:    ctx.Page,
		Book:    ctx.Book,
		Chapter: ctx.Chapter,
		Source:  ctx.Source,
		GetVar:  ctx.GetVar,
		SetVar:  ctx.SetVar,
		HTTP:    ctx.HTTP,
		Log:     ctx.Log,
		Lib:     ctx.JSLib,
		Timeout: ctx.ScriptTime,
	}
}

func normalizeScriptResult(value any) any {
	switch v := value.(type) {
	case *jsenv.DOMNodes:
		return v
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, normalizeScriptResult(item))
		}
		return out
	default:
		return value
	}
}

var (
	unsupportedMemberPattern = regexp.MustCompile(`(?i)(has no member|is not a function)`)
	unavailableGlobalPattern = regexp.MustCompile(`\b(java|cookie|cache|source|book|chapter|result|baseUrl|key) is not defined`)
)

func classifyScriptError(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	if unsupportedMemberPattern.MatchString(message) || unavailableGlobalPattern.MatchString(message) {
		return &UnsupportedError{Feature: "脚本 API 不在当前子集中: " + firstLine(message)}
	}
	return err
}

func firstLine(text string) string {
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		text = text[:idx]
	}
	if len(text) > 240 {
		text = text[:240] + "..."
	}
	return strings.TrimSpace(text)
}

// scriptInput adapts rule results to the shape Legado scripts usually see:
// a single string accessor result is a JS string, while an element selection
// remains a DOM collection with select/text/attr methods.
func scriptInput(value any) any {
	switch v := value.(type) {
	case []string:
		if len(v) == 0 {
			return nil
		}
		// Legado's getString step joins multiple matches before the following
		// @js rule runs, so scripts see one string rather than an array.
		return strings.Join(v, "\n")
	case []any:
		allScalar := len(v) > 0
		for _, item := range v {
			if !isScalarString(item) {
				allScalar = false
				break
			}
		}
		if allScalar {
			return strings.Join(valueStrings(v), "\n")
		}
	}
	return value
}

func hasContent(value any) bool {
	if value == nil {
		return false
	}
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v) != ""
	case []string:
		for _, item := range v {
			if strings.TrimSpace(item) != "" {
				return true
			}
		}
		return false
	case []any:
		for _, item := range v {
			if hasContent(item) {
				return true
			}
		}
		return false
	case []*dom.Node:
		return len(v) > 0
	case *dom.Node:
		return v != nil
	case *jsenv.DOMNodes:
		return v != nil && len(v.Nodes) > 0
	}
	return true
}

type jsSegment struct {
	text string
	isJS bool
}

var jsSegmentPattern = regexp.MustCompile(`(?is)<js>([\s\S]*?)</js>|@js:([\s\S]*)`)

func splitJSSegments(ruleText string) []jsSegment {
	matches := jsSegmentPattern.FindAllStringSubmatchIndex(ruleText, -1)
	if len(matches) == 0 {
		return []jsSegment{{text: ruleText}}
	}
	segments := make([]jsSegment, 0, len(matches)*2)
	cursor := 0
	for _, match := range matches {
		if match[0] > cursor {
			segments = append(segments, jsSegment{text: ruleText[cursor:match[0]]})
		}
		var script string
		if match[2] >= 0 {
			script = ruleText[match[2]:match[3]]
		} else if match[4] >= 0 {
			script = ruleText[match[4]:match[5]]
		}
		segments = append(segments, jsSegment{text: script, isJS: true})
		cursor = match[1]
	}
	if cursor < len(ruleText) {
		segments = append(segments, jsSegment{text: ruleText[cursor:]})
	}
	return segments
}

func firstNonEmpty(values []string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
