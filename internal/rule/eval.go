package rule

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
	"golang.org/x/net/html"

	"legado-tui/internal/dom"
	"legado-tui/internal/jsenv"
)

type ruleMode int

const (
	modeDefault ruleMode = iota
	modeJSON
	modeXPath
	modeRegex
	modeJS
)

type evalOptions struct {
	forElements bool
	allInOne    bool
	regexFirst  bool
}

// captureGroups is the list of regex groups for one regex list item. It is a
// distinct type from []string so accessor lists and capture groups do not get
// confused by scriptInput/expandDynamic.
type captureGroups []string

// String evaluates a rule and joins all non-empty string results with a
// newline, matching Legado's JSoup getString behaviour.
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
	joined := strings.Join(nonEmpty, "\n")
	if ctx == nil || !ctx.NoUnescape {
		if strings.Contains(joined, "&") {
			joined = html.UnescapeString(joined)
		}
	}
	return joined, nil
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
	result, err := e.runWithOptions(ruleText, input, ctx, evalOptions{})
	if err != nil {
		return nil, err
	}
	return valueStrings(result), nil
}

// Elements evaluates a list rule. HTML selections, JSON arrays, JavaScript
// arrays and regex capture groups are all returned as an ordered list of items.
func (e *Engine) Elements(ruleText string, input any, ctx *Context) ([]any, error) {
	if strings.TrimSpace(ruleText) == "" {
		return nil, nil
	}
	result, err := e.runWithOptions(ruleText, input, ctx, evalOptions{
		forElements: true, allInOne: true,
	})
	if err != nil {
		return nil, err
	}
	return valueItems(result), nil
}

// Element evaluates a rule and returns its raw result (element selection, JSON
// object, string, etc.). Legado uses this for ruleBookInfo.init.
func (e *Engine) Element(ruleText string, input any, ctx *Context) (any, error) {
	if strings.TrimSpace(ruleText) == "" {
		return input, nil
	}
	return e.runWithOptions(ruleText, input, ctx, evalOptions{
		allInOne: true, regexFirst: true,
	})
}

func (e *Engine) run(ruleText string, input any, ctx *Context) (any, error) {
	return e.runWithOptions(ruleText, input, ctx, evalOptions{})
}

func (e *Engine) runWithOptions(ruleText string, input any, ctx *Context, opts evalOptions) (any, error) {
	if ctx == nil {
		ctx = &Context{}
	}
	segments := splitJSSegments(ruleText)
	if len(segments) == 0 {
		return nil, nil
	}
	current := input
	root := input
	inheritedRegex := false
	for _, segment := range segments {
		if segment.isJS {
			value, err := e.evalSegment(segment.text, modeJS, false, current, root, ctx, opts, true)
			if err != nil {
				return nil, err
			}
			current = value
			continue
		}
		text := segment.text
		initialMode := modeDefault
		if inheritedRegex {
			initialMode = modeRegex
		}
		if opts.allInOne && strings.HasPrefix(strings.TrimSpace(text), ":") {
			trimmed := strings.TrimSpace(text)
			text = trimmed[1:]
			initialMode = modeRegex
			inheritedRegex = true
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		value, err := e.evalSegment(text, initialMode, false, current, root, ctx, opts, false)
		if err != nil {
			return nil, err
		}
		current = value
	}
	return current, nil
}

var (
	captureSyntaxPattern = regexp.MustCompile(`\$\d{1,2}`)
	ruleGetPattern       = regexp.MustCompile(`(?i)@get:\{([^{}]+?)\}`)
	ruleTemplatePattern  = regexp.MustCompile(`\{\{([\s\S]*?)\}\}`)
)

func (e *Engine) evalSegment(raw string, initialMode ruleMode, initialForceCSS bool, current, root any, ctx *Context, opts evalOptions, isJS bool) (any, error) {
	work, putMap := extractPutRules(raw)
	if len(putMap) > 0 {
		keys := make([]string, 0, len(putMap))
		for key := range putMap {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value, err := e.String(putMap[key], root, ctx)
			if err != nil {
				return nil, err
			}
			ctx.putVarValue(key, value)
		}
	}

	base, post, hasPost := parsePostRule(work)
	rawBaseTrimmed := strings.TrimSpace(base)
	hadRuleText := rawBaseTrimmed != ""
	hadCaptureSyntax := captureSyntaxPattern.MatchString(base)
	standaloneDynamic := isStandaloneDynamic(rawBaseTrimmed)

	// Mode and prefix detection happens on the unexpanded rule, matching
	// Legado's SourceRule init (dynamic expansion happens later in makeUpRule).
	mode := initialMode
	forceCSS := initialForceCSS
	if !isJS && mode == modeDefault {
		lower := strings.ToLower(rawBaseTrimmed)
		switch {
		case strings.HasPrefix(lower, "@webjs:"):
			return nil, &UnsupportedError{Feature: "@webjs 规则"}
		case strings.HasPrefix(lower, "@css:"):
			forceCSS = true
			base = strings.TrimSpace(rawBaseTrimmed[len("@css:"):])
		case strings.HasPrefix(rawBaseTrimmed, "@@"):
			base = strings.TrimSpace(rawBaseTrimmed[2:])
		case strings.HasPrefix(lower, "@xpath:"):
			mode = modeXPath
			base = strings.TrimSpace(rawBaseTrimmed[len("@xpath:"):])
		case strings.HasPrefix(lower, "@json:"):
			mode = modeJSON
			base = strings.TrimSpace(rawBaseTrimmed[len("@json:"):])
		case strings.HasPrefix(rawBaseTrimmed, "$.") || strings.HasPrefix(rawBaseTrimmed, "$["):
			mode = modeJSON
		case strings.HasPrefix(rawBaseTrimmed, "/"):
			mode = modeXPath
		case isJSONContent(root):
			mode = modeJSON
		}
		if mode == modeDefault && hadCaptureSyntax {
			mode = modeRegex
		}
	}

	expanded, usedCapture, err := e.expandDynamic(base, current, root, ctx)
	if err != nil {
		return nil, err
	}

	if isJS {
		if strings.TrimSpace(expanded) == "" {
			if hasPost && !opts.forElements {
				return applyPostRule(current, post.regex, post.replacement, post.firstOnly)
			}
			return current, nil
		}
		value, scriptErr := e.evalScript(expanded, current, root, ctx)
		if scriptErr != nil {
			return nil, classifyScriptError(scriptErr)
		}
		if hasPost && !opts.forElements {
			return applyPostRule(value, post.regex, post.replacement, post.firstOnly)
		}
		return value, nil
	}

	trimmed := strings.TrimSpace(expanded)
	if trimmed == "" {
		if hasPost && !opts.forElements {
			return applyPostRule(current, post.regex, post.replacement, post.firstOnly)
		}
		if !hadRuleText {
			return current, nil
		}
		return "", nil
	}

	if standaloneDynamic && mode != modeXPath && mode != modeJSON && mode != modeJS {
		var value any = expanded
		if hasPost && !opts.forElements {
			value, err = applyPostRule(value, post.regex, post.replacement, post.firstOnly)
			if err != nil {
				return nil, err
			}
		}
		return value, nil
	}

	var result any
	switch mode {
	case modeRegex:
		if !opts.forElements {
			result = trimmed
			if usedCapture {
				result = expanded
			}
			if hasPost {
				result, err = applyPostRule(result, post.regex, post.replacement, post.firstOnly)
				if err != nil {
					return nil, err
				}
			}
			return result, nil
		}
		result, err = evalRegexRules(trimmed, ruleInputString(current), opts.regexFirst)
		if err != nil {
			return nil, err
		}
	case modeJSON:
		result, err = e.evalWithOperators(trimmed, modeJSON, false, current, root, ctx, opts)
		if err != nil {
			return nil, err
		}
	case modeXPath:
		result, err = e.evalWithOperators(trimmed, modeXPath, false, current, root, ctx, opts)
		if err != nil {
			return nil, err
		}
	default:
		result, err = e.evalWithOperators(trimmed, modeDefault, forceCSS, current, root, ctx, opts)
		if err != nil {
			return nil, err
		}
	}
	if hasPost && !opts.forElements {
		result, err = applyPostRule(result, post.regex, post.replacement, post.firstOnly)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func isStandaloneDynamic(text string) bool {
	if text == "" {
		return false
	}
	if strings.HasPrefix(text, "{{") {
		loc := ruleTemplatePattern.FindStringIndex(text)
		return loc != nil && loc[0] == 0 && loc[1] == len(text)
	}
	if strings.HasPrefix(strings.ToLower(text), "@get:{") {
		loc := ruleGetPattern.FindStringIndex(text)
		return loc != nil && loc[0] == 0 && loc[1] == len(text)
	}
	return false
}

func (e *Engine) expandDynamic(text string, current, root any, ctx *Context) (string, bool, error) {
	var firstErr error
	changed := false
	out := ruleGetPattern.ReplaceAllStringFunc(text, func(match string) string {
		if firstErr != nil {
			return ""
		}
		key := strings.TrimSpace(match[len("@get:{") : len(match)-1])
		changed = true
		return ctx.getVarValue(key)
	})

	out = ruleTemplatePattern.ReplaceAllStringFunc(out, func(match string) string {
		if firstErr != nil {
			return ""
		}
		changed = true
		expr := strings.TrimSpace(match[2 : len(match)-2])
		if isNestedRule(expr) {
			value, err := e.runWithOptions(expr, root, ctx, evalOptions{})
			if err != nil {
				firstErr = err
				return ""
			}
			return strings.Join(valueStrings(value), "\n")
		}
		env := e.scriptEnv(ctx, current, root)
		value, err := jsenv.Eval(expr, env)
		if err != nil {
			firstErr = classifyScriptError(err)
			return ""
		}
		return formatInterpolatedValue(normalizeScriptResult(value))
	})
	if firstErr != nil {
		return "", false, firstErr
	}

	usedCapture := false
	if groups, ok := current.(captureGroups); ok {
		out = captureSyntaxPattern.ReplaceAllStringFunc(out, func(match string) string {
			n, err := strconv.Atoi(match[1:])
			if err != nil {
				return match
			}
			usedCapture = true
			if n >= 0 && n < len(groups) {
				return groups[n]
			}
			return ""
		})
	} else if groups, ok := current.([]string); ok && hadCaptureTokens(text) {
		// Compatibility for callers that hand a plain string list to a regex
		// field rule.
		out = captureSyntaxPattern.ReplaceAllStringFunc(out, func(match string) string {
			n, err := strconv.Atoi(match[1:])
			if err != nil {
				return match
			}
			usedCapture = true
			if n >= 0 && n < len(groups) {
				return groups[n]
			}
			return ""
		})
	}
	_ = changed
	return out, usedCapture, nil
}

func hadCaptureTokens(text string) bool { return captureSyntaxPattern.MatchString(text) }

func isNestedRule(expr string) bool {
	return strings.HasPrefix(expr, "@") || strings.HasPrefix(expr, "$.") ||
		strings.HasPrefix(expr, "$[") || strings.HasPrefix(expr, "//")
}

func formatInterpolatedValue(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		if v == math.Trunc(v) {
			return strconv.FormatFloat(v, 'f', 0, 64)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	case bool:
		return strconv.FormatBool(v)
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, formatInterpolatedValue(item))
		}
		return strings.Join(parts, ",")
	case []string:
		return strings.Join(v, ",")
	default:
		values := valueStrings(v)
		if len(values) == 0 {
			return ""
		}
		return strings.Join(values, "\n")
	}
}

func (e *Engine) evalScript(script string, current, root any, ctx *Context) (any, error) {
	env := e.scriptEnv(ctx, scriptInput(current), root)
	value, err := jsenv.Eval(script, env)
	if err != nil {
		return nil, err
	}
	return normalizeScriptResult(value), nil
}

func (e *Engine) evalWithOperators(text string, mode ruleMode, forceCSS bool, current, root any, ctx *Context, opts evalOptions) (any, error) {
	op, _ := findTopLevelOperator(text)
	if op == "" {
		return e.evalSingleMode(text, mode, forceCSS, current, root, ctx, opts)
	}
	parts := splitTopLevel(text, op)
	if len(parts) < 2 {
		return e.evalSingleMode(text, mode, forceCSS, current, root, ctx, opts)
	}
	results := make([]any, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			results = append(results, nil)
			continue
		}
		value, err := e.evalWithOperators(part, mode, forceCSS, current, root, ctx, opts)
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
	return nil, nil
}

func (e *Engine) evalSingleMode(text string, mode ruleMode, forceCSS bool, input, root any, ctx *Context, opts evalOptions) (any, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return input, nil
	}
	if values, ok := input.(map[string]any); ok {
		if value, exists := values[text]; exists {
			return value, nil
		}
		if mode == modeDefault {
			lower := strings.ToLower(text)
			if !strings.HasPrefix(text, "$") && !strings.HasPrefix(lower, "@json:") &&
				!strings.HasPrefix(lower, "@xpath:") && !strings.HasPrefix(lower, "@css:") {
				return nil, nil
			}
		}
	}

	switch mode {
	case modeJSON:
		return e.evalJSONPath(text, input, ctx)
	case modeXPath:
		return evalXPath(text, input, ctx)
	default:
		return evalHTML(text, input, ctx, forceCSS, opts.forElements)
	}
}

func evalRegexRules(ruleText, input string, firstOnly bool) (any, error) {
	patterns := make([]string, 0)
	for _, part := range strings.Split(ruleText, "&&") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			patterns = append(patterns, trimmed)
		}
	}
	if len(patterns) == 0 {
		return nil, nil
	}
	current := input
	for i, pattern := range patterns {
		re, err := regexp2.Compile(pattern, regexp2.None)
		if err != nil {
			return nil, fmt.Errorf("正则规则 %q 无效: %w", pattern, err)
		}
		re.MatchTimeout = 2 * time.Second
		if i < len(patterns)-1 {
			var b strings.Builder
			match, err := re.FindStringMatch(current)
			if err != nil {
				return nil, err
			}
			for match != nil {
				b.WriteString(match.String())
				match, err = re.FindNextMatch(match)
				if err != nil {
					return nil, err
				}
			}
			current = b.String()
			continue
		}
		match, err := re.FindStringMatch(current)
		if err != nil {
			return nil, err
		}
		if firstOnly {
			if match == nil {
				return nil, nil
			}
			return captureGroupsFromMatch(match), nil
		}
		if match == nil {
			return []any{}, nil
		}
		items := make([]any, 0)
		for match != nil {
			items = append(items, captureGroupsFromMatch(match))
			match, err = re.FindNextMatch(match)
			if err != nil {
				return nil, err
			}
		}
		return items, nil
	}
	return nil, nil
}

func captureGroupsFromMatch(match *regexp2.Match) captureGroups {
	groups := match.Groups()
	out := make(captureGroups, 0, len(groups))
	for _, group := range groups {
		out = append(out, group.String())
	}
	return out
}

func ruleInputString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	default:
		values := valueStrings(value)
		if len(values) > 0 {
			return strings.Join(values, "\n")
		}
		return fmt.Sprint(v)
	}
}

func (e *Engine) scriptEnv(ctx *Context, result, root any) jsenv.Env {
	if ctx == nil {
		ctx = &Context{}
	}
	src := root
	if ctx.Src != nil {
		src = ctx.Src
	}
	content := src
	if content == nil {
		content = root
	}
	env := jsenv.Env{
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
	if ctx.Vars != nil {
		env.JavaPut = func(key, value string) string { return ctx.Vars.Put(key, value) }
		env.JavaGet = ctx.Vars.Get
		env.SourceGetVariable = ctx.Vars.GetSourceVariable
		env.SourceSetVariable = ctx.Vars.SetSourceVariable
		env.SourceKVGet = ctx.Vars.GetSourceKV
		env.SourceKVPut = ctx.Vars.PutSourceKV
		env.SourceKVAll = ctx.Vars.SnapshotSourceKV
	} else {
		env.JavaPut = func(key, value string) string {
			ctx.putVarValue(key, value)
			return value
		}
		env.JavaGet = func(key string) string { return ctx.getVarValue(key) }
		if ctx.GetVar != nil {
			env.SourceGetVariable = ctx.GetVar
		}
		if ctx.SetVar != nil {
			env.SourceSetVariable = ctx.SetVar
		}
	}
	env.EvalRule = func(ruleText string, explicitContent any, isURL bool) (string, error) {
		target := content
		if explicitContent != nil {
			target = explicitContent
		}
		childCtx := *ctx
		if explicitContent != nil {
			childCtx.Src = explicitContent
		}
		var value string
		var err error
		if isURL {
			value, err = e.FirstString(ruleText, target, &childCtx)
			if err == nil && value != "" {
				base := ctx.Redirect
				if base == "" {
					base = ctx.BaseURL
				}
				if resolved, resolveErr := resolveURL(base, strings.TrimSpace(value)); resolveErr == nil {
					value = resolved
				}
			}
		} else {
			value, err = e.String(ruleText, target, &childCtx)
		}
		return value, err
	}
	env.EvalStrings = func(ruleText string, explicitContent any, isURL bool) ([]string, error) {
		target := content
		if explicitContent != nil {
			target = explicitContent
		}
		childCtx := *ctx
		if explicitContent != nil {
			childCtx.Src = explicitContent
		}
		values, err := e.Strings(ruleText, target, &childCtx)
		if err != nil {
			return nil, err
		}
		if isURL {
			base := ctx.Redirect
			if base == "" {
				base = ctx.BaseURL
			}
			out := make([]string, 0, len(values))
			seen := map[string]bool{}
			for _, value := range values {
				resolved, resolveErr := resolveURL(base, strings.TrimSpace(value))
				if resolveErr != nil || resolved == "" || seen[resolved] {
					continue
				}
				seen[resolved] = true
				out = append(out, resolved)
			}
			return out, nil
		}
		return values, nil
	}
	env.EvalElements = func(ruleText string, explicitContent any) ([]any, error) {
		target := content
		if explicitContent != nil {
			target = explicitContent
		}
		childCtx := *ctx
		if explicitContent != nil {
			childCtx.Src = explicitContent
		}
		return e.Elements(ruleText, target, &childCtx)
	}
	env.Globals = map[string]any{}
	if ctx.NextChapterURL != "" {
		env.Globals["nextChapterUrl"] = ctx.NextChapterURL
	}
	if ctx.FromBookInfo {
		env.Globals["fromBookInfo"] = true
	}
	if ctx.Chapter != nil {
		if title, ok := ctx.Chapter["title"]; ok {
			env.Globals["title"] = title
		}
	}
	return env
}

func normalizeScriptResult(value any) any {
	switch v := value.(type) {
	case *jsenv.DOMNodes:
		return v
	case captureGroups:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = item
		}
		return out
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
	unsupportedMemberPattern  = regexp.MustCompile(`(?i)(has no member|is not a function)`)
	unavailableGlobalPattern  = regexp.MustCompile(`\b(java|cookie|cache|source|book|chapter|result|baseUrl|key) is not defined`)
	unsupportedFeaturePattern = regexp.MustCompile(`(?i)(不支持|需要浏览器|webview|webView|cookie)`)
)

func classifyScriptError(err error) error {
	if err == nil {
		return nil
	}
	var unsupported *UnsupportedError
	if errors.As(err, &unsupported) {
		return err
	}
	message := err.Error()
	if unsupportedMemberPattern.MatchString(message) || unavailableGlobalPattern.MatchString(message) || unsupportedFeaturePattern.MatchString(message) {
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

func scriptInput(value any) any {
	switch v := value.(type) {
	case []string:
		if len(v) == 0 {
			return nil
		}
		// Legado's getString step joins multiple matches before the following
		// @js rule runs, so scripts see one string rather than an array.
		return strings.Join(v, "\n")
	case captureGroups:
		return []string(v)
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

func isJSONContent(value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(text)
	if len(trimmed) < 2 {
		return false
	}
	return (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
		(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]"))
}
