package rule

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/PaesslerAG/gval"
	"github.com/PaesslerAG/jsonpath"
)

var jsonPathLanguage = gval.Full(
	jsonpath.Language(),
	gval.Function("match", func(args ...any) (any, error) {
		if len(args) < 2 {
			return false, nil
		}
		value := scalarString(args[0])
		pattern := scalarString(args[1])
		flags := ""
		if len(args) > 2 {
			flags = scalarString(args[2])
		}
		prefix := ""
		if strings.Contains(flags, "i") {
			prefix += "i"
		}
		if strings.Contains(flags, "m") {
			prefix += "m"
		}
		if prefix != "" {
			prefix = "(?" + prefix + ")"
		}
		re, err := regexp.Compile(prefix + pattern)
		if err != nil {
			return false, nil
		}
		return re.MatchString(value), nil
	}),
	gval.Function("length", func(args ...any) (any, error) {
		if len(args) == 0 || args[0] == nil {
			return 0, nil
		}
		switch v := args[0].(type) {
		case string:
			return len([]rune(v)), nil
		case []any:
			return len(v), nil
		case []string:
			return len(v), nil
		case map[string]any:
			return len(v), nil
		default:
			return 0, nil
		}
	}),
	gval.Function("size", func(args ...any) (any, error) {
		return jsonPathLength(args)
	}),
	gval.Function("min", func(args ...any) (any, error) { return jsonPathAggregate(args, "min") }),
	gval.Function("max", func(args ...any) (any, error) { return jsonPathAggregate(args, "max") }),
	gval.Function("avg", func(args ...any) (any, error) { return jsonPathAggregate(args, "avg") }),
	gval.Function("sum", func(args ...any) (any, error) { return jsonPathAggregate(args, "sum") }),
)

func jsonPathLength(args []any) (any, error) {
	if len(args) == 0 {
		return 0, nil
	}
	switch v := args[0].(type) {
	case string:
		return len([]rune(v)), nil
	case []any:
		return len(v), nil
	case map[string]any:
		return len(v), nil
	default:
		return 0, nil
	}
}

func scalarString(value any) string {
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
	default:
		return fmt.Sprint(v)
	}
}

func jsonPathAggregate(args []any, kind string) (any, error) {
	var values []float64
	var collect func(any)
	collect = func(value any) {
		switch v := value.(type) {
		case float64:
			values = append(values, v)
		case int:
			values = append(values, float64(v))
		case int64:
			values = append(values, float64(v))
		case json.Number:
			if f, err := v.Float64(); err == nil {
				values = append(values, f)
			}
		case []any:
			for _, item := range v {
				collect(item)
			}
		}
	}
	for _, arg := range args {
		collect(arg)
	}
	if len(values) == 0 {
		return nil, nil
	}
	result := 0.0
	switch kind {
	case "min":
		result = values[0]
		for _, v := range values[1:] {
			if v < result {
				result = v
			}
		}
	case "max":
		result = values[0]
		for _, v := range values[1:] {
			if v > result {
				result = v
			}
		}
	case "sum", "avg":
		for _, v := range values {
			result += v
		}
		if kind == "avg" {
			result /= float64(len(values))
		}
	}
	return result, nil
}

func (e *Engine) evalJSONPath(path string, input any, ctx *Context) (any, error) {
	path = trimSpace(path)
	if path == "" {
		return input, nil
	}
	var root any
	switch v := input.(type) {
	case nil:
		return nil, nil
	case string:
		if trimSpace(v) == "" {
			return nil, nil
		}
		if err := json.Unmarshal([]byte(v), &root); err != nil {
			return nil, fmt.Errorf("响应不是有效 JSON，无法执行 %s: %w", path, err)
		}
	case []byte:
		if err := json.Unmarshal(v, &root); err != nil {
			return nil, fmt.Errorf("响应不是有效 JSON，无法执行 %s: %w", path, err)
		}
	default:
		root = input
	}
	if ctx == nil {
		ctx = &Context{}
	}
	resolvedPath, err := e.interpolateJSONPath(path, root, ctx, 0)
	if err != nil {
		return nil, err
	}
	resolvedPath = preprocessJSONPath(resolvedPath)
	evaluable, err := jsonPathLanguage.NewEvaluable(resolvedPath)
	if err != nil {
		// Legado logs unsupported JSONPath expressions and treats them as empty.
		return nil, nil
	}
	value, err := evaluable(context.Background(), root)
	if err != nil {
		return nil, nil
	}
	return value, nil
}

func (e *Engine) interpolateJSONPath(path string, root any, ctx *Context, depth int) (string, error) {
	if depth > 8 || !strings.Contains(path, "{$") {
		return path, nil
	}
	var b strings.Builder
	changed := false
	for i := 0; i < len(path); {
		start := strings.Index(path[i:], "{$")
		if start < 0 {
			b.WriteString(path[i:])
			break
		}
		start += i
		b.WriteString(path[i:start])
		depthCount := 0
		end := -1
		var quote byte
		for j := start; j < len(path); j++ {
			ch := path[j]
			if quote != 0 {
				if ch == '\\' {
					j++
					continue
				}
				if ch == quote {
					quote = 0
				}
				continue
			}
			if ch == '\'' || ch == '"' {
				quote = ch
				continue
			}
			if ch == '{' {
				depthCount++
			} else if ch == '}' {
				depthCount--
				if depthCount == 0 {
					end = j
					break
				}
			}
		}
		if end < 0 {
			b.WriteString(path[start:])
			break
		}
		inner := strings.TrimSpace(path[start+1 : end])
		value, err := e.evalJSONPath(inner, root, ctx)
		if err != nil {
			return "", err
		}
		b.WriteString(jsonPathInterpolationValue(value))
		changed = true
		i = end + 1
	}
	if !changed {
		return path, nil
	}
	return e.interpolateJSONPath(b.String(), root, ctx, depth+1)
}

func jsonPathInterpolationValue(value any) string {
	if value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return scalarString(v)
	case bool:
		return strconv.FormatBool(v)
	case []any:
		if len(v) > 0 {
			return jsonPathInterpolationValue(v[0])
		}
		return ""
	default:
		values := valueStrings(value)
		if len(values) > 0 {
			return values[0]
		}
		return fmt.Sprint(v)
	}
}

var (
	jsonPathRegexFilter = regexp.MustCompile(`(@(?:\.[A-Za-z0-9_]+|\[[^\]]*\])*)\s*=~\s*/((?:\\.|[^/])*)/([a-zA-Z]*)`)
	jsonPathMethodCall  = regexp.MustCompile(`([A-Za-z0-9_$@\.\[\]\*'"]+)\.(length|size|min|max|avg|sum)\(\)`)
)

func preprocessJSONPath(path string) string {
	path = jsonPathRegexFilter.ReplaceAllStringFunc(path, func(match string) string {
		groups := jsonPathRegexFilter.FindStringSubmatch(match)
		if len(groups) < 4 {
			return match
		}
		pattern := strings.ReplaceAll(groups[2], `\`, `\\`)
		return fmt.Sprintf("match(%s,%q,%q)", groups[1], pattern, groups[3])
	})
	for i := 0; i < 4; i++ {
		next := jsonPathMethodCall.ReplaceAllString(path, "$2($1)")
		if next == path {
			break
		}
		path = next
	}
	return path
}

func normalizeJSONPath(path string) string {
	path = trimSpace(path)
	if path == "" || strings.HasPrefix(path, "$") {
		return path
	}
	if strings.HasPrefix(path, "[") || strings.HasPrefix(path, ".") {
		return "$" + path
	}
	return "$." + path
}

func trimSpace(text string) string {
	start, end := 0, len(text)
	for start < end && (text[start] == ' ' || text[start] == '\t' || text[start] == '\n' || text[start] == '\r') {
		start++
	}
	for end > start && (text[end-1] == ' ' || text[end-1] == '\t' || text[end-1] == '\n' || text[end-1] == '\r') {
		end--
	}
	return text[start:end]
}
