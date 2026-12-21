package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// BookSource mirrors the JSON fields used by Legado book sources. Unknown
// fields are ignored by the typed view but retained in the original document.
type BookSource struct {
	BookSourceURL   string `json:"bookSourceUrl"`
	BookSourceName  string `json:"bookSourceName"`
	BookSourceGroup string `json:"bookSourceGroup,omitempty"`
	BookSourceType  int    `json:"bookSourceType,omitempty"`
	BookURLPattern  string `json:"bookUrlPattern,omitempty"`
	CustomOrder     int    `json:"customOrder,omitempty"`
	Enabled         *bool  `json:"enabled,omitempty"`
	EnabledExplore  *bool  `json:"enabledExplore,omitempty"`
	JSLib           string `json:"jsLib,omitempty"`
	EnabledCookie   *bool  `json:"enabledCookieJar,omitempty"`
	ConcurrentRate  string `json:"concurrentRate,omitempty"`
	Header          string `json:"header,omitempty"`
	LoginURL        string `json:"loginUrl,omitempty"`
	LoginUI         string `json:"loginUi,omitempty"`
	LoginCheckJS    string `json:"loginCheckJs,omitempty"`
	CoverDecodeJS   string `json:"coverDecodeJs,omitempty"`
	Comment         string `json:"bookSourceComment,omitempty"`
	VariableComment string `json:"variableComment,omitempty"`

	ExploreURL    string        `json:"exploreUrl,omitempty"`
	ExploreScreen string        `json:"exploreScreen,omitempty"`
	RuleExplore   *ExploreRule  `json:"ruleExplore,omitempty"`
	SearchURL     string        `json:"searchUrl,omitempty"`
	RuleSearch    *SearchRule   `json:"ruleSearch,omitempty"`
	RuleBookInfo  *BookInfoRule `json:"ruleBookInfo,omitempty"`
	RuleTOC       *TocRule      `json:"ruleToc,omitempty"`
	RuleContent   *ContentRule  `json:"ruleContent,omitempty"`

	MainJS string `json:"mainJs,omitempty"`
}

// InitiallyEnabled reports the source's own enabled flag. A user override is
// stored separately and applied by the catalog.
func (s *BookSource) InitiallyEnabled() bool {
	return s.Enabled == nil || *s.Enabled
}

func (s *BookSource) ExploreEnabled() bool {
	return s.EnabledExplore == nil || *s.EnabledExplore
}

func (s *BookSource) CookieJarEnabled() bool {
	return s.EnabledCookie == nil || *s.EnabledCookie
}

func (s *BookSource) Groups() []string {
	if strings.TrimSpace(s.BookSourceGroup) == "" {
		return nil
	}
	parts := strings.FieldsFunc(s.BookSourceGroup, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if g := strings.TrimSpace(part); g != "" {
			out = append(out, g)
		}
	}
	return out
}

func (s *BookSource) HeaderMap() map[string]string {
	headers := map[string]string{}
	raw := strings.TrimSpace(s.Header)
	if raw == "" {
		return headers
	}
	var values map[string]any
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return headers
	}
	for k, v := range values {
		headers[k] = fmt.Sprint(v)
	}
	return headers
}

type SearchRule struct {
	CheckKeyWord string `json:"checkKeyWord,omitempty"`
	BookList     string `json:"bookList,omitempty"`
	Name         string `json:"name,omitempty"`
	Author       string `json:"author,omitempty"`
	Intro        string `json:"intro,omitempty"`
	Kind         string `json:"kind,omitempty"`
	LastChapter  string `json:"lastChapter,omitempty"`
	UpdateTime   string `json:"updateTime,omitempty"`
	BookURL      string `json:"bookUrl,omitempty"`
	CoverURL     string `json:"coverUrl,omitempty"`
	WordCount    string `json:"wordCount,omitempty"`
}

type ExploreRule struct {
	BookList    string `json:"bookList,omitempty"`
	Name        string `json:"name,omitempty"`
	Author      string `json:"author,omitempty"`
	Intro       string `json:"intro,omitempty"`
	Kind        string `json:"kind,omitempty"`
	LastChapter string `json:"lastChapter,omitempty"`
	UpdateTime  string `json:"updateTime,omitempty"`
	BookURL     string `json:"bookUrl,omitempty"`
	CoverURL    string `json:"coverUrl,omitempty"`
	WordCount   string `json:"wordCount,omitempty"`
}

type BookInfoRule struct {
	Init         string `json:"init,omitempty"`
	Name         string `json:"name,omitempty"`
	Author       string `json:"author,omitempty"`
	Intro        string `json:"intro,omitempty"`
	Kind         string `json:"kind,omitempty"`
	LastChapter  string `json:"lastChapter,omitempty"`
	UpdateTime   string `json:"updateTime,omitempty"`
	CoverURL     string `json:"coverUrl,omitempty"`
	TOCURL       string `json:"tocUrl,omitempty"`
	WordCount    string `json:"wordCount,omitempty"`
	CanRename    string `json:"canReName,omitempty"`
	DownloadURLs string `json:"downloadUrls,omitempty"`
}

type TocRule struct {
	PreUpdateJS string `json:"preUpdateJs,omitempty"`
	ChapterList string `json:"chapterList,omitempty"`
	ChapterName string `json:"chapterName,omitempty"`
	ChapterURL  string `json:"chapterUrl,omitempty"`
	FormatJS    string `json:"formatJs,omitempty"`
	IsVolume    string `json:"isVolume,omitempty"`
	IsVip       string `json:"isVip,omitempty"`
	IsPay       string `json:"isPay,omitempty"`
	UpdateTime  string `json:"updateTime,omitempty"`
	NextTOCURL  string `json:"nextTocUrl,omitempty"`
}

type ContentRule struct {
	Content        string `json:"content,omitempty"`
	SubContent     string `json:"subContent,omitempty"`
	Title          string `json:"title,omitempty"`
	NextContentURL string `json:"nextContentUrl,omitempty"`
	WebJS          string `json:"webJs,omitempty"`
	SourceRegex    string `json:"sourceRegex,omitempty"`
	ReplaceRegex   string `json:"replaceRegex,omitempty"`
	ImageStyle     string `json:"imageStyle,omitempty"`
	ImageDecode    string `json:"imageDecode,omitempty"`
	PayAction      string `json:"payAction,omitempty"`
	CallBackJS     string `json:"callBackJs,omitempty"`
	ContentBatch   string `json:"contentBatch,omitempty"`
	MaxBatchSize   int    `json:"maxBatchSize,omitempty"`
}

func unmarshalRule(data []byte, dst any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var encoded string
		if err := json.Unmarshal(trimmed, &encoded); err != nil {
			return err
		}
		trimmed = bytes.TrimSpace([]byte(encoded))
		if len(trimmed) == 0 {
			return nil
		}
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("rule must be an object or an object encoded as a string")
	}
	return json.Unmarshal(trimmed, dst)
}

func (r *SearchRule) UnmarshalJSON(data []byte) error {
	type plain SearchRule
	var p plain
	if err := unmarshalRule(data, &p); err != nil {
		return err
	}
	*r = SearchRule(p)
	return nil
}

func (r *ExploreRule) UnmarshalJSON(data []byte) error {
	type plain ExploreRule
	var p plain
	if err := unmarshalRule(data, &p); err != nil {
		return err
	}
	*r = ExploreRule(p)
	return nil
}

func (r *BookInfoRule) UnmarshalJSON(data []byte) error {
	type plain BookInfoRule
	var p plain
	if err := unmarshalRule(data, &p); err != nil {
		return err
	}
	*r = BookInfoRule(p)
	return nil
}

func (r *TocRule) UnmarshalJSON(data []byte) error {
	type plain TocRule
	var p plain
	if err := unmarshalRule(data, &p); err != nil {
		return err
	}
	*r = TocRule(p)
	return nil
}

func (r *ContentRule) UnmarshalJSON(data []byte) error {
	type plain ContentRule
	var p plain
	if err := unmarshalRule(data, &p); err != nil {
		return err
	}
	*r = ContentRule(p)
	return nil
}
