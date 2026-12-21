package source

import (
	"fmt"
	"regexp"
	"strings"
)

type SupportLevel string

const (
	SupportDirect      SupportLevel = "可用"
	SupportNeedsJS     SupportLevel = "需要脚本"
	SupportUnsupported SupportLevel = "不支持"
)

type Capability struct {
	Level   SupportLevel
	Reasons []string
}

var legacyWebViewPattern = regexp.MustCompile(`(?i)(webview["']?[[:space:]]*:[[:space:]]*(true|["']))|@webjs:|java\.webview|webviewgetsource`)

// AnalyzeCapability identifies the features that are known to fall outside
// the first-version compatibility contract. It is intentionally conservative:
// it only detects explicit markers, actual execution remains authoritative.
func AnalyzeCapability(s *BookSource) Capability {
	c := Capability{Level: SupportDirect}
	if s == nil {
		return Capability{Level: SupportUnsupported, Reasons: []string{"空书源"}}
	}
	if s.BookSourceType != 0 {
		c.Level = SupportUnsupported
		c.Reasons = append(c.Reasons, fmt.Sprintf("暂只支持文本书源，当前类型为 %d", s.BookSourceType))
	}
	if strings.TrimSpace(s.MainJS) != "" {
		c.Level = SupportUnsupported
		c.Reasons = append(c.Reasons, "单文件 JavaScript 书源（mainJs）暂不支持")
	}

	urlTexts := []string{s.SearchURL, s.ExploreURL}
	texts := []string{
		s.JSLib, s.LoginCheckJS, s.CoverDecodeJS,
	}
	if s.RuleSearch != nil {
		texts = append(texts,
			s.RuleSearch.BookList, s.RuleSearch.Name, s.RuleSearch.Author,
			s.RuleSearch.Intro, s.RuleSearch.Kind, s.RuleSearch.BookURL,
			s.RuleSearch.CoverURL, s.RuleSearch.LastChapter, s.RuleSearch.WordCount,
		)
	}
	if s.RuleBookInfo != nil {
		texts = append(texts,
			s.RuleBookInfo.Init, s.RuleBookInfo.Name, s.RuleBookInfo.Author,
			s.RuleBookInfo.Intro, s.RuleBookInfo.Kind, s.RuleBookInfo.CoverURL,
			s.RuleBookInfo.TOCURL, s.RuleBookInfo.LastChapter, s.RuleBookInfo.WordCount,
		)
	}
	if s.RuleTOC != nil {
		texts = append(texts,
			s.RuleTOC.PreUpdateJS, s.RuleTOC.ChapterList, s.RuleTOC.ChapterName,
			s.RuleTOC.ChapterURL, s.RuleTOC.FormatJS, s.RuleTOC.NextTOCURL,
		)
	}
	if s.RuleContent != nil {
		texts = append(texts,
			s.RuleContent.Content, s.RuleContent.SubContent, s.RuleContent.Title,
			s.RuleContent.NextContentURL, s.RuleContent.WebJS, s.RuleContent.ReplaceRegex,
			s.RuleContent.ContentBatch, s.RuleContent.PayAction,
		)
	}

	browser, js := false, strings.TrimSpace(s.JSLib) != ""
	for _, text := range urlTexts {
		if text == "" {
			continue
		}
		if legacyWebViewPattern.MatchString(text) {
			browser = true
		}
		// {{key}} and {{page}} are ordinary URL templates. Only explicit script
		// markers make a URL rule script-dependent.
		if strings.Contains(text, "@js:") || strings.Contains(text, "<js>") ||
			strings.Contains(text, `"js"`) || strings.Contains(text, `"bodyJs"`) {
			js = true
		}
	}
	for _, text := range texts {
		if text == "" {
			continue
		}
		if legacyWebViewPattern.MatchString(text) {
			browser = true
		}
		if strings.Contains(text, "@js:") || strings.Contains(text, "{{") || strings.Contains(text, "<js>") {
			js = true
		}
	}
	if s.RuleContent != nil && strings.TrimSpace(s.RuleContent.WebJS) != "" {
		browser = true
	}
	if browser {
		c.Level = SupportUnsupported
		c.Reasons = append(c.Reasons, "规则要求 webView，需要真实浏览器环境")
	}
	if js {
		if c.Level != SupportUnsupported {
			c.Level = SupportNeedsJS
		}
		c.Reasons = append(c.Reasons, "包含脚本规则，仅支持常用 JS 子集")
	}
	if strings.TrimSpace(s.LoginCheckJS) != "" {
		c.Level = SupportUnsupported
		c.Reasons = append(c.Reasons, "书源明确要求登录校验（Cookie），当前不支持")
	} else if strings.TrimSpace(s.LoginURL) != "" || strings.TrimSpace(s.LoginUI) != "" {
		// A login entry is optional for many sources; only report it as a soft
		// note and still attempt anonymous search/download.
		c.Reasons = append(c.Reasons, "书源提供登录入口，将以未登录状态尝试")
	}
	if len(c.Reasons) == 0 {
		c.Reasons = []string{"未发现已知的不支持标记"}
	}
	return c
}
