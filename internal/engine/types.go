package engine

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const ruleRegexTimeout = 2 * time.Second

const (
	StageSearch  = "搜索"
	StageInfo    = "详情"
	StageTOC     = "目录"
	StageContent = "正文"
)

// Book is both a search result and the metadata used to download a book.
type Book struct {
	Name        string `json:"name"`
	Author      string `json:"author"`
	Intro       string `json:"intro,omitempty"`
	Kind        string `json:"kind,omitempty"`
	BookURL     string `json:"bookUrl"`
	TOCURL      string `json:"tocUrl,omitempty"`
	CoverURL    string `json:"coverUrl,omitempty"`
	LastChapter string `json:"lastChapter,omitempty"`
	WordCount   string `json:"wordCount,omitempty"`
	SourceURL   string `json:"sourceUrl"`
	SourceName  string `json:"sourceName"`
	Variable    string `json:"variable,omitempty"`
}

type Chapter struct {
	Index    int    `json:"index"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	IsVolume bool   `json:"isVolume,omitempty"`
	IsVIP    bool   `json:"isVip,omitempty"`
	Variable string `json:"variable,omitempty"`
}

type ContentPage struct {
	HTML    string `json:"html"`
	BaseURL string `json:"baseUrl"`
}

type Content struct {
	Pages []ContentPage
	Title string
	URL   string
}

func (c Content) HTML() string {
	parts := make([]string, 0, len(c.Pages))
	for _, page := range c.Pages {
		if strings.TrimSpace(page.HTML) != "" {
			parts = append(parts, page.HTML)
		}
	}
	return strings.Join(parts, "\n")
}

// StageError records where a source failed so the TUI can explain the failure
// and persist it with a download job.
type StageError struct {
	Stage  string
	Source string
	URL    string
	Err    error
}

func (e *StageError) Error() string {
	prefix := e.Stage
	if e.Source != "" {
		prefix = e.Source + " · " + prefix
	}
	if e.Err == nil {
		return prefix + "失败"
	}
	return fmt.Sprintf("%s失败: %v", prefix, e.Err)
}

func (e *StageError) Unwrap() error { return e.Err }

func stageErr(stage, sourceURL, pageURL string, err error) error {
	if err == nil {
		return nil
	}
	return &StageError{Stage: stage, Source: sourceURL, URL: pageURL, Err: err}
}

var ErrEmptyContent = errors.New("正文为空")
var ErrEmptyTOC = errors.New("目录为空")
var ErrEmptySearch = errors.New("没有解析到书籍")

// BookKey normalizes a book's title and author into a stable key used to
// merge results from different sources and to match books during source
// fallback.
func BookKey(name, author string) string {
	return strings.ToLower(strings.TrimSpace(name)) + "\x00" + strings.ToLower(strings.TrimSpace(author))
}
