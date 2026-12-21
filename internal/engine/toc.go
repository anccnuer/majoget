package engine

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"legado-tui/internal/rule"
)

const maxTOCPages = 100

// TOC fetches and parses the complete table of contents, following
// nextTocUrl pagination. It returns an error rather than a partial TOC if a
// later page fails.
func (s *Session) TOC(ctx context.Context, book *Book, prefetchedBody, prefetchedURL string) ([]Chapter, error) {
	tocRule := s.Source.RuleTOC
	if tocRule == nil || strings.TrimSpace(tocRule.ChapterList) == "" {
		return nil, stageErr(StageTOC, s.Source.BookSourceURL, book.TOCURL, errors.New("书源未配置目录规则"))
	}
	tocURL := strings.TrimSpace(book.TOCURL)
	if tocURL == "" {
		tocURL = book.BookURL
	}
	baseForToc := book.BookURL
	if baseForToc == "" {
		baseForToc = s.Source.BookSourceURL
	}
	if strings.TrimSpace(tocRule.PreUpdateJS) != "" {
		s.runPreUpdateJS(ctx, book)
	}

	listRule := strings.TrimSpace(tocRule.ChapterList)
	reverse := false
	if strings.HasPrefix(listRule, "-") {
		reverse = true
		listRule = strings.TrimSpace(listRule[1:])
	}
	if strings.HasPrefix(listRule, "+") {
		listRule = strings.TrimSpace(listRule[1:])
	}

	var (
		body    string
		pageURL string
		pageCtx *rule.Context
	)
	if strings.TrimSpace(prefetchedBody) != "" && sameURL(prefetchedURL, tocURL) {
		body = prefetchedBody
		pageURL = prefetchedURL
		pageCtx = s.newRuleContext(ctx, pageURL, "", 0)
		pageCtx.Redirect = pageURL
	} else {
		response, responseCtx, fetchErr := s.fetch(ctx, tocURL, baseForToc, "", 1)
		if fetchErr != nil {
			return nil, wrapFetchError(StageTOC, s.Source.BookSourceURL, tocURL, tocURL, fetchErr)
		}
		body = response.Body
		pageURL = response.URL
		pageCtx = responseCtx
	}
	pageCtx.Src = body
	book.TOCURL = pageURL

	visited := map[string]bool{canonicalPageURL(pageURL): true}
	var chapters []Chapter
	seen := map[string]bool{}
	reachedLimit := false

	for pageNumber := 1; ; pageNumber++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pageChapters, parseErr := s.parseTOCPage(ctx, tocRule.ChapterList, listRule, body, pageCtx, seen)
		if parseErr != nil {
			return nil, stageErr(StageTOC, s.Source.BookSourceURL, pageURL, parseErr)
		}
		chapters = append(chapters, pageChapters...)

		if strings.TrimSpace(tocRule.NextTOCURL) == "" {
			break
		}
		nextValues, nextErr := s.Rules.Strings(tocRule.NextTOCURL, body, pageCtx)
		if nextErr != nil {
			return nil, stageErr(StageTOC, s.Source.BookSourceURL, pageURL, fmt.Errorf("下一页目录规则: %w", nextErr))
		}
		nextURL := ""
		for _, candidate := range nextValues {
			resolved := resolveReference(pageURL, candidate)
			if resolved == "" || visited[canonicalPageURL(resolved)] || !isHTTPURL(resolved) {
				continue
			}
			nextURL = resolved
			break
		}
		if nextURL == "" {
			break
		}
		if pageNumber >= maxTOCPages {
			reachedLimit = true
			break
		}
		nextBody, nextCtx, fetchErr := s.fetch(ctx, nextURL, pageURL, "", pageNumber+1)
		if fetchErr != nil {
			return nil, wrapFetchError(StageTOC, s.Source.BookSourceURL, nextURL, nextURL, fetchErr)
		}
		body = nextBody.Body
		pageURL = nextBody.URL
		pageCtx = nextCtx
		pageCtx.Src = body
		visited[canonicalPageURL(pageURL)] = true
		visited[canonicalPageURL(nextURL)] = true
	}
	if reachedLimit {
		return nil, stageErr(StageTOC, s.Source.BookSourceURL, pageURL,
			fmt.Errorf("目录分页超过 %d 页上限，已停止以避免不完整目录", maxTOCPages))
	}

	if reverse {
		for i, j := 0, len(chapters)-1; i < j; i, j = i+1, j-1 {
			chapters[i], chapters[j] = chapters[j], chapters[i]
		}
	}
	contentChapters := 0
	for i := range chapters {
		chapters[i].Index = i
		if !chapters[i].IsVolume && strings.TrimSpace(chapters[i].URL) != "" {
			contentChapters++
		}
	}
	if contentChapters == 0 {
		return nil, stageErr(StageTOC, s.Source.BookSourceURL, pageURL, ErrEmptyTOC)
	}
	return chapters, nil
}

func (s *Session) runPreUpdateJS(ctx context.Context, book *Book) {
	tocRule := s.Source.RuleTOC
	if tocRule == nil || strings.TrimSpace(tocRule.PreUpdateJS) == "" {
		return
	}
	rc := s.newRuleContext(ctx, book.TOCURL, "", 0)
	rc.Book = bookObjectMap(*book)
	// Legado logs preUpdateJs failures and continues with the TOC. It is used
	// for source bookkeeping, not as the primary content rule.
	_, _ = s.Rules.String("@js:"+tocRule.PreUpdateJS, nil, rc)
}

func (s *Session) parseTOCPage(ctx context.Context, rawListRule, listRule, body string, rc *rule.Context, seen map[string]bool) ([]Chapter, error) {
	_ = rawListRule
	elements, err := s.Rules.Elements(listRule, body, rc)
	if err != nil {
		return nil, err
	}
	tocRule := s.Source.RuleTOC
	var chapters []Chapter
	for _, element := range elements {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		itemCtx := *rc
		itemCtx.Src = body
		title, err := s.Rules.String(tocRule.ChapterName, element, &itemCtx)
		if err != nil {
			return nil, fmt.Errorf("章节名规则: %w", err)
		}
		title = formatName(title)
		chapterURLRaw, err := s.Rules.FirstString(tocRule.ChapterURL, element, &itemCtx)
		if err != nil {
			return nil, fmt.Errorf("章节链接规则: %w", err)
		}
		chapterURL := resolveReference(rc.BaseURL, strings.TrimSpace(chapterURLRaw))
		if !isHTTPURL(chapterURL) && !strings.EqualFold(strings.TrimSpace(chapterURLRaw), "javascript:;") {
			chapterURL = ""
		}
		if title == "" {
			if node := tocTitleFallback(element); node != "" {
				title = formatName(node)
			}
		}
		if title == "" && chapterURL == "" {
			continue
		}

		isVolume := false
		if strings.TrimSpace(tocRule.IsVolume) != "" {
			value, ruleErr := s.Rules.String(tocRule.IsVolume, element, &itemCtx)
			if ruleErr != nil {
				return nil, fmt.Errorf("卷规则: %w", ruleErr)
			}
			isVolume = boolRule(value)
		}
		if chapterURL == "" && !isVolume {
			continue
		}
		if title == "" {
			title = fmt.Sprintf("第%d章", len(chapters)+1)
		}
		isVIP := false
		for _, ruleText := range []string{tocRule.IsVip, tocRule.IsPay} {
			if strings.TrimSpace(ruleText) == "" {
				continue
			}
			value, ruleErr := s.Rules.String(ruleText, element, &itemCtx)
			if ruleErr != nil {
				return nil, fmt.Errorf("VIP 规则: %w", ruleErr)
			}
			if boolRule(value) {
				isVIP = true
			}
		}
		key := chapterURL + "\x00" + title
		if seen[key] {
			continue
		}
		seen[key] = true
		chapters = append(chapters, Chapter{Title: title, URL: chapterURL, IsVolume: isVolume, IsVIP: isVIP})
	}
	return chapters, nil
}

func tocTitleFallback(element any) string {
	type texter interface{ Text() string }
	if node, ok := element.(texter); ok {
		return node.Text()
	}
	return ""
}

func isHTTPURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func canonicalPageURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	parsed.Fragment = ""
	return parsed.String()
}
