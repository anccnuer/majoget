package rule

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/PaesslerAG/gval"
	"github.com/PaesslerAG/jsonpath"
)

var jsonPathLanguage = gval.Full(jsonpath.Language())

func evalJSONPath(path string, input any, ctx *Context) (any, error) {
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
	evaluable, err := jsonPathLanguage.NewEvaluable(path)
	if err != nil {
		return nil, fmt.Errorf("JSONPath %q 无效或暂不支持: %w", path, err)
	}
	value, err := evaluable(context.Background(), root)
	if err != nil {
		return nil, nil
	}
	return value, nil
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
