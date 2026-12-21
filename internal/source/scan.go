package source

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	IssueDirectory = "目录"
	IssueFile      = "文件"
	IssueEntry     = "条目"
	IssueConflict  = "冲突"

	maxSourceFileBytes = 16 << 20
)

type Origin struct {
	File  string `json:"file"`
	Index int    `json:"index"` // -1 when the file contains a single object
}

type ScannedSource struct {
	Source      *BookSource `json:"source"`
	Origins     []Origin    `json:"origins"`
	Fingerprint string      `json:"fingerprint"`
}

type Issue struct {
	File    string `json:"file"`
	Index   int    `json:"index"`
	URL     string `json:"url,omitempty"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
	// Blocking is true for conflicts: conflicting sources are not searchable.
	Blocking bool `json:"blocking,omitempty"`
}

type Conflict struct {
	URL   string   `json:"url"`
	Files []string `json:"files"`
}

type ScanResult struct {
	Dir       string          `json:"dir"`
	Sources   []ScannedSource `json:"sources"`
	Issues    []Issue         `json:"issues"`
	Conflicts []Conflict      `json:"conflicts"`
}

// DirBesideExecutable returns the source directory next to an executable.
func DirBesideExecutable(executable string) string {
	return filepath.Join(filepath.Dir(executable), "source")
}

// ResolveDir resolves the user override, or the source directory beside the
// running executable. It never depends on the process working directory.
func ResolveDir(override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return filepath.Abs(override)
	}
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("无法定位程序自身: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	absolute, err := filepath.Abs(executable)
	if err != nil {
		return "", fmt.Errorf("无法解析程序路径: %w", err)
	}
	return DirBesideExecutable(absolute), nil
}

type candidate struct {
	source      *BookSource
	origin      Origin
	fingerprint string
}

// ScanDir loads top-level .json files, creates the directory when it is
// missing, and isolates every failure to the affected file or entry. It never
// executes scripts and never writes or deletes source files.
func ScanDir(dir string) ScanResult {
	result := ScanResult{Sources: []ScannedSource{}, Issues: []Issue{}, Conflicts: []Conflict{}}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		result.Dir = dir
		result.Issues = append(result.Issues, Issue{File: dir, Index: -1, Kind: IssueDirectory, Message: err.Error()})
		return result
	}
	result.Dir = absolute
	if err := os.MkdirAll(absolute, 0o755); err != nil {
		result.Issues = append(result.Issues, Issue{
			File: absolute, Index: -1, Kind: IssueDirectory,
			Message: fmt.Sprintf("无法创建书源目录: %v", err),
		})
		return result
	}
	entries, err := os.ReadDir(absolute)
	if err != nil {
		result.Issues = append(result.Issues, Issue{
			File: absolute, Index: -1, Kind: IssueDirectory,
			Message: fmt.Sprintf("无法读取书源目录: %v", err),
		})
		return result
	}

	var candidates []candidate
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		data, err := readFileLimited(filepath.Join(absolute, entry.Name()), maxSourceFileBytes)
		if err != nil {
			result.Issues = append(result.Issues, Issue{
				File: entry.Name(), Index: -1, Kind: IssueFile, Message: err.Error(),
			})
			continue
		}
		data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
		items, err := splitSourceDocument(data)
		if err != nil {
			result.Issues = append(result.Issues, Issue{
				File: entry.Name(), Index: -1, Kind: IssueFile, Message: err.Error(),
			})
			continue
		}
		for i, item := range items {
			index := i
			if len(items) == 1 && !isJSONArray(data) {
				index = -1
			}
			parsed, fingerprint, err := parseSource(item)
			if err != nil {
				result.Issues = append(result.Issues, Issue{
					File: entry.Name(), Index: index, Kind: IssueEntry, Message: err.Error(),
				})
				continue
			}
			if parsed.BookSourceType != 0 {
				result.Issues = append(result.Issues, Issue{
					File: entry.Name(), Index: index, URL: parsed.BookSourceURL, Kind: IssueEntry,
					Message: fmt.Sprintf("暂只支持文本书源（bookSourceType=0），已跳过类型 %d", parsed.BookSourceType),
				})
				continue
			}
			candidates = append(candidates, candidate{
				source:      parsed,
				origin:      Origin{File: entry.Name(), Index: index},
				fingerprint: fingerprint,
			})
		}
	}
	result.Sources, result.Conflicts = mergeCandidates(candidates, &result.Issues)
	return result
}

func mergeCandidates(candidates []candidate, issues *[]Issue) ([]ScannedSource, []Conflict) {
	groupOrder := make([]string, 0)
	groups := make(map[string][]candidate)
	for _, c := range candidates {
		url := c.source.BookSourceURL
		if _, ok := groups[url]; !ok {
			groupOrder = append(groupOrder, url)
		}
		groups[url] = append(groups[url], c)
	}

	sources := make([]ScannedSource, 0, len(groupOrder))
	var conflicts []Conflict
	for _, url := range groupOrder {
		group := groups[url]
		unique := make(map[string]candidate)
		for _, c := range group {
			unique[c.fingerprint] = c
		}
		if len(unique) > 1 {
			files := uniqueFiles(group)
			conflicts = append(conflicts, Conflict{URL: url, Files: files})
			*issues = append(*issues, Issue{
				URL: url, Index: -1, Kind: IssueConflict, Blocking: true,
				Message: fmt.Sprintf("同名书源在多个文件中定义不同，已全部跳过；涉及文件: %s", strings.Join(files, "、")),
			})
			continue
		}
		first := group[0]
		origins := make([]Origin, 0, len(group))
		seen := make(map[Origin]bool)
		for _, c := range group {
			if !seen[c.origin] {
				seen[c.origin] = true
				origins = append(origins, c.origin)
			}
		}
		sources = append(sources, ScannedSource{Source: first.source, Origins: origins, Fingerprint: first.fingerprint})
	}
	return sources, conflicts
}

func uniqueFiles(group []candidate) []string {
	seen := make(map[string]bool)
	var files []string
	for _, c := range group {
		if !seen[c.origin.File] {
			seen[c.origin.File] = true
			files = append(files, c.origin.File)
		}
	}
	sort.Strings(files)
	return files
}

func parseSource(raw []byte) (*BookSource, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, "", errors.New("书源必须是 JSON 对象")
	}
	parseData := trimmed
	normalized, err := canonicalJSON(parseData)
	if err != nil {
		sanitized := sanitizeJSON(trimmed)
		if normalized2, err2 := canonicalJSON(sanitized); err2 == nil {
			normalized = normalized2
			parseData = sanitized
		} else {
			return nil, "", fmt.Errorf("JSON 解析失败: %w", err)
		}
	}
	var parsed BookSource
	if err := json.Unmarshal(parseData, &parsed); err != nil {
		// Retry after stripping comments/trailing commas when strict decode got
		// past canonicalJSON (rare invalid escapes inside forgiving GSON input).
		sanitized := sanitizeJSON(trimmed)
		if err2 := json.Unmarshal(sanitized, &parsed); err2 != nil {
			return nil, "", fmt.Errorf("书源字段解析失败: %w", err)
		}
	}
	parsed.BookSourceURL = strings.TrimSpace(parsed.BookSourceURL)
	if parsed.BookSourceURL == "" {
		return nil, "", errors.New("缺少 bookSourceUrl")
	}
	parsed.BookSourceName = strings.TrimSpace(parsed.BookSourceName)
	sum := sha256.Sum256(normalized)
	return &parsed, hex.EncodeToString(sum[:]), nil
}

func canonicalJSON(raw []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, errors.New("JSON 后存在多余内容")
		}
		return nil, err
	}
	return json.Marshal(value)
}

func splitSourceDocument(data []byte) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("文件为空")
	}
	switch trimmed[0] {
	case '{':
		return []json.RawMessage{trimmed}, nil
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			sanitized := sanitizeJSON(trimmed)
			if err2 := json.Unmarshal(sanitized, &items); err2 != nil {
				return nil, fmt.Errorf("书源数组解析失败: %w", err)
			}
		}
		return items, nil
	default:
		return nil, errors.New("顶层必须是书源对象或书源数组")
	}
}

func isJSONArray(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	return len(trimmed) > 0 && trimmed[0] == '['
}

func readFileLimited(name string, limit int64) ([]byte, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("文件超过 %d MiB 限制", limit>>20)
	}
	return data, nil
}
