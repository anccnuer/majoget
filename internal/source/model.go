package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"legado-tui/internal/jsenv"
)

// flexibleString accepts scalar JSON values (string/number/bool) as text,
// matching GSON's coercion for fields such as canReName.
type flexibleString string

func (f *flexibleString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		*f = flexibleString(text)
		return nil
	}
	if trimmed[0] == '[' || trimmed[0] == '{' {
		*f = flexibleString(string(trimmed))
		return nil
	}
	*f = flexibleString(string(trimmed))
	return nil
}

// flexibleInt accepts JSON numbers and numeric strings, matching Legado's
// lenient GSON parsing (e.g. bookSourceType: "0").
type flexibleInt int

func (f *flexibleInt) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		*f = 0
		return nil
	}
	if len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
		text = strings.TrimSpace(text[1 : len(text)-1])
		if text == "" {
			*f = 0
			return nil
		}
	}
	if value, err := strconv.ParseFloat(text, 64); err == nil {
		*f = flexibleInt(int(value))
		return nil
	}
	if strings.EqualFold(text, "true") {
		*f = 1
		return nil
	}
	if strings.EqualFold(text, "false") {
		*f = 0
		return nil
	}
	return fmt.Errorf("无法解析整数 %q", string(data))
}

// BookSource mirrors the JSON fields used by Legado book sources. Unknown
// fields are ignored by the typed view but retained in the original document.
type BookSource struct {
	BookSourceURL   string        `json:"bookSourceUrl"`
	BookSourceName  string        `json:"bookSourceName"`
	BookSourceGroup string        `json:"bookSourceGroup,omitempty"`
	BookSourceType  flexibleInt   `json:"bookSourceType,omitempty"`
	BookURLPattern  string        `json:"bookUrlPattern,omitempty"`
	CustomOrder     flexibleInt   `json:"customOrder,omitempty"`
	Enabled         *flexibleBool `json:"enabled,omitempty"`
	EnabledExplore  *flexibleBool `json:"enabledExplore,omitempty"`
	JSLib           string        `json:"jsLib,omitempty"`
	EnabledCookie   *flexibleBool `json:"enabledCookieJar,omitempty"`
	ConcurrentRate  string        `json:"concurrentRate,omitempty"`
	Header          string        `json:"header,omitempty"`
	LoginURL        string        `json:"loginUrl,omitempty"`
	LoginUI         string        `json:"loginUi,omitempty"`
	LoginCheckJS    string        `json:"loginCheckJs,omitempty"`
	CoverDecodeJS   string        `json:"coverDecodeJs,omitempty"`
	Comment         string        `json:"bookSourceComment,omitempty"`
	VariableComment string        `json:"variableComment,omitempty"`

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
	return s.Enabled == nil || bool(*s.Enabled)
}

func (s *BookSource) ExploreEnabled() bool {
	return s.EnabledExplore == nil || bool(*s.EnabledExplore)
}

func (s *BookSource) CookieJarEnabled() bool {
	return s.EnabledCookie == nil || bool(*s.EnabledCookie)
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

var headerJSPattern = regexp.MustCompile(`(?is)^\s*(?:<js>([\s\S]*?)</js>|@js:([\s\S]*))\s*$`)

func (s *BookSource) HeaderMap() map[string]string {
	headers := map[string]string{}
	raw := strings.TrimSpace(s.Header)
	if raw == "" {
		return headers
	}
	if match := headerJSPattern.FindStringSubmatch(raw); match != nil {
		script := match[1]
		if script == "" {
			script = match[2]
		}
		env := jsenv.Env{
			Source: map[string]any{
				"bookSourceUrl":  s.BookSourceURL,
				"bookSourceName": s.BookSourceName,
			},
		}
		if value, err := jsenv.Eval(script, env); err == nil {
			switch v := value.(type) {
			case string:
				raw = v
			case map[string]any:
				for key, item := range v {
					headers[key] = fmt.Sprint(item)
				}
				return headers
			default:
				if value != nil {
					raw = fmt.Sprint(value)
				}
			}
		}
	}
	var values map[string]any
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		// A common malformed form is trailing commas; make one lenient retry.
		cleaned := regexp.MustCompile(`,(\s*})`).ReplaceAllString(raw, "$1")
		if err2 := json.Unmarshal([]byte(cleaned), &values); err2 != nil {
			for _, line := range strings.Split(raw, "\n") {
				if name, headerValue, ok := strings.Cut(line, ":"); ok {
					headers[strings.TrimSpace(name)] = strings.Trim(strings.TrimSpace(headerValue), `"`)
				}
			}
			return headers
		}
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
	Init         string         `json:"init,omitempty"`
	Name         string         `json:"name,omitempty"`
	Author       string         `json:"author,omitempty"`
	Intro        string         `json:"intro,omitempty"`
	Kind         string         `json:"kind,omitempty"`
	LastChapter  string         `json:"lastChapter,omitempty"`
	UpdateTime   string         `json:"updateTime,omitempty"`
	CoverURL     string         `json:"coverUrl,omitempty"`
	TOCURL       string         `json:"tocUrl,omitempty"`
	WordCount    string         `json:"wordCount,omitempty"`
	CanRename    flexibleString `json:"canReName,omitempty"`
	DownloadURLs string         `json:"downloadUrls,omitempty"`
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
	if trimmed[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return err
		}
		// Lenient import: some exported sources use [] (or an array of rule
		// objects/strings) where Legado's model expects a single object.
		for _, item := range items {
			item = bytes.TrimSpace(item)
			if len(item) == 0 || bytes.Equal(item, []byte("null")) {
				continue
			}
			if err := unmarshalRule(item, dst); err != nil {
				return err
			}
			break
		}
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("rule must be an object or an object encoded as a string")
	}
	if err := json.Unmarshal(trimmed, dst); err == nil {
		return nil
	} else {
		normalized, coerceErr := coerceRuleScalars(trimmed)
		if coerceErr != nil {
			return err
		}
		if retryErr := json.Unmarshal(normalized, dst); retryErr != nil {
			return err
		}
		return nil
	}
}

// coerceRuleScalars converts boolean/number rule fields to strings, matching
// Gson's forgiving conversion into Legado's String fields.
func coerceRuleScalars(trimmed []byte) ([]byte, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(raw))
	for key, value := range raw {
		value = bytes.TrimSpace(value)
		if len(value) == 0 || bytes.Equal(value, []byte("null")) {
			out[key] = ""
			continue
		}
		switch value[0] {
		case '"', '{', '[':
			var decoded any
			if err := json.Unmarshal(value, &decoded); err != nil {
				return nil, err
			}
			if text, ok := decoded.(string); ok {
				out[key] = text
			} else {
				encoded, _ := json.Marshal(decoded)
				out[key] = string(encoded)
			}
		default:
			out[key] = string(value)
		}
	}
	return json.Marshal(out)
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
