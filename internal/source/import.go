package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ParsedSource is one validated text book source from a pasted/imported JSON
// document. Raw is the original object bytes and is what gets persisted.
type ParsedSource struct {
	Source      *BookSource
	Raw         json.RawMessage
	Index       int
	Fingerprint string
}

// ParseDocument parses a single source object or an array of sources. Invalid
// entries are reported as issues without discarding valid siblings.
func ParseDocument(data []byte) ([]ParsedSource, []Issue) {
	var parsed []ParsedSource
	var issues []Issue
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	items, err := splitSourceDocument(data)
	if err != nil {
		return nil, []Issue{{Index: -1, Kind: IssueFile, Message: err.Error()}}
	}
	arrayDocument := isJSONArray(data)
	for i, item := range items {
		index := i
		if !arrayDocument {
			index = -1
		}
		src, fingerprint, err := parseSource(item)
		if err != nil {
			issues = append(issues, Issue{Index: index, Kind: IssueEntry, Message: err.Error()})
			continue
		}
		if src.BookSourceType != 0 {
			issues = append(issues, Issue{
				Index: index, URL: src.BookSourceURL, Kind: IssueEntry,
				Message: fmt.Sprintf("暂只支持文本书源（bookSourceType=0），已跳过类型 %d", src.BookSourceType),
			})
			continue
		}
		rawItem := bytes.TrimSpace(item)
		if !json.Valid(rawItem) {
			rawItem = sanitizeJSON(rawItem)
		}
		rawCopy := append(json.RawMessage(nil), rawItem...)
		parsed = append(parsed, ParsedSource{Source: src, Raw: rawCopy, Index: index, Fingerprint: fingerprint})
	}
	return parsed, issues
}

// ParseSingleObject is used when an import contains exactly one source and the
// caller wants to preserve its original JSON text.
func ParseSingleObject(raw []byte) (*BookSource, error) {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("书源必须是单个 JSON 对象")
	}
	src, _, err := parseSource(trimmed)
	if err != nil {
		return nil, err
	}
	if src.BookSourceType != 0 {
		return nil, fmt.Errorf("暂只支持文本书源（bookSourceType=0），当前类型为 %d", src.BookSourceType)
	}
	return src, nil
}

// LooksLikeJSONArray reports whether the document is an array, useful for
// import summaries.
func LooksLikeJSONArray(data []byte) bool {
	return strings.HasPrefix(strings.TrimSpace(string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))), "[")
}
