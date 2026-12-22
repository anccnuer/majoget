package engine

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"legado-tui/internal/jsenv"
	"legado-tui/internal/rule"
	"legado-tui/internal/source"
)

const maxTOCPages = 100

var formatJsChaptersPattern = regexp.MustCompile(`\bchapters\b`)

// TOC fetches and parses the complete table of contents, following
// nextTocUrl pagination (including multi-URL page lists). It returns an error
// rather than a partial TOC if a later page fails.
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
	bookVars := s.bookVarsFor(*book)
	s.runPreUpdateJS(ctx, book, bookVars, tocURL)
	// preUpdateJs may update book.tocUrl through the source's own logic; if a
	// script changed the variable map only, the URL stays as configured.
	if strings.TrimSpace(book.TOCURL) != "" {
		tocURL = strings.TrimSpace(book.TOCURL)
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
		firstBody         string
		firstRequestedURL string
		firstFinalURL     string
		firstCtx          *rule.Context
	)
	if strings.TrimSpace(prefetchedBody) != "" && sameURL(prefetchedURL, tocURL) {
		firstBody = prefetchedBody
		firstRequestedURL = tocURL
		firstFinalURL = prefetchedURL
		if firstFinalURL == "" {
			firstFinalURL = tocURL
		}
		firstCtx = s.newRuleContext(ctx, firstRequestedURL, "", 0)
		firstCtx.Redirect = firstFinalURL
	} else {
		response, responseCtx, fetchErr := s.fetchPrepared(ctx, tocURL, baseForToc, "", 1, func(rc *rule.Context) {
			rc.Vars.Book = bookVars
			rc.Book = s.bookObjectMap(*book, bookVars)
		})
		if fetchErr != nil {
			return nil, wrapFetchError(StageTOC, s.Source.BookSourceURL, tocURL, tocURL, fetchErr)
		}
		firstBody = response.Body
		firstRequestedURL = responseCtx.BaseURL
		firstFinalURL = response.URL
		firstCtx = responseCtx
		firstCtx.Redirect = firstFinalURL
	}
	firstCtx.Src = firstBody
	firstCtx.Vars.Book = bookVars
	firstCtx.Book = s.bookObjectMap(*book, bookVars)
	if strings.TrimSpace(book.TOCURL) == "" {
		book.TOCURL = firstRequestedURL
	}

	visited := map[string]bool{
		canonicalPageURL(firstRequestedURL): true,
		canonicalPageURL(firstFinalURL):     true,
	}
	var chapters []Chapter
	pageCount := 0

	parseAndCollect := func(body, requestedURL, finalURL string, pageCtx *rule.Context, allowNext bool) ([]string, error) {
		pageCtx.BaseURL = requestedURL
		pageCtx.Redirect = finalURL
		pageCtx.Src = body
		pageCtx.Vars.Book = bookVars
		pageCtx.Book = s.bookObjectMap(*book, bookVars)
		pageChapters, parseErr := s.parseTOCPage(ctx, tocRule, listRule, body, pageCtx, book, bookVars)
		if parseErr != nil {
			return nil, s.annotateBodyError(finalURL, body, parseErr)
		}
		chapters = append(chapters, pageChapters...)
		pageCount++
		if !allowNext || strings.TrimSpace(tocRule.NextTOCURL) == "" {
			return nil, nil
		}
		values, nextErr := s.Rules.Strings(tocRule.NextTOCURL, body, pageCtx)
		if nextErr != nil {
			return nil, s.annotateBodyError(finalURL, body, fmt.Errorf("下一页目录规则: %w", nextErr))
		}
		base := pageCtx.Redirect
		if base == "" {
			base = finalURL
		}
		var nextURLs []string
		seenNext := map[string]bool{}
		for _, candidate := range values {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" {
				continue
			}
			resolved := resolveReference(base, candidate)
			if resolved == "" || !isHTTPURL(resolved) {
				continue
			}
			key := canonicalPageURL(resolved)
			if key == canonicalPageURL(requestedURL) || key == canonicalPageURL(finalURL) || seenNext[key] {
				continue
			}
			seenNext[key] = true
			nextURLs = append(nextURLs, resolved)
		}
		return nextURLs, nil
	}

	firstNext, err := parseAndCollect(firstBody, firstRequestedURL, firstFinalURL, firstCtx, true)
	if err != nil {
		return nil, stageErr(StageTOC, s.Source.BookSourceURL, firstFinalURL, err)
	}

	type pendingTOCPage struct {
		url       string
		allowNext bool
	}
	var queue []pendingTOCPage
	enqueue := func(urls []string, allowNext bool) {
		for _, nextURL := range urls {
			queue = append(queue, pendingTOCPage{url: nextURL, allowNext: allowNext})
		}
	}
	if len(firstNext) == 1 {
		enqueue(firstNext, true)
	} else if len(firstNext) > 1 {
		// Legado fetches every URL in a multi-page list concurrently and does
		// not recursively discover next pages from those responses.
		enqueue(firstNext, false)
	}

	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pending := queue[0]
		queue = queue[1:]
		if visited[canonicalPageURL(pending.url)] {
			continue
		}
		if pageCount >= maxTOCPages {
			return nil, stageErr(StageTOC, s.Source.BookSourceURL, pending.url,
				fmt.Errorf("目录分页超过 %d 页上限，已停止以避免不完整目录", maxTOCPages))
		}
		response, pageCtx, fetchErr := s.fetchPrepared(ctx, pending.url, pending.url, "", pageCount+1, func(rc *rule.Context) {
			rc.Vars.Book = bookVars
			rc.Book = s.bookObjectMap(*book, bookVars)
		})
		if fetchErr != nil {
			return nil, wrapFetchError(StageTOC, s.Source.BookSourceURL, pending.url, pending.url, fetchErr)
		}
		visited[canonicalPageURL(pending.url)] = true
		visited[canonicalPageURL(pageCtx.BaseURL)] = true
		visited[canonicalPageURL(response.URL)] = true
		nextURLs, parseErr := parseAndCollect(response.Body, pageCtx.BaseURL, response.URL, pageCtx, pending.allowNext)
		if parseErr != nil {
			return nil, stageErr(StageTOC, s.Source.BookSourceURL, response.URL, parseErr)
		}
		if pending.allowNext {
			if len(nextURLs) == 1 {
				enqueue(nextURLs, true)
			} else if len(nextURLs) > 1 {
				enqueue(nextURLs, false)
			}
		}
	}

	if len(chapters) == 0 {
		return nil, stageErr(StageTOC, s.Source.BookSourceURL, firstFinalURL,
			s.annotateEmptyBodyError(firstFinalURL, firstBody, ErrEmptyTOC))
	}

	if reverse {
		for i, j := 0, len(chapters)-1; i < j; i, j = i+1, j-1 {
			chapters[i], chapters[j] = chapters[j], chapters[i]
		}
	}
	// Legado deduplicates chapters by URL (BookChapter.equals compares url).
	deduped := make([]Chapter, 0, len(chapters))
	seenURL := map[string]bool{}
	for _, chapter := range chapters {
		key := chapter.URL
		if key == "" {
			key = "title:" + chapter.Title
		}
		if seenURL[key] {
			continue
		}
		seenURL[key] = true
		deduped = append(deduped, chapter)
	}
	chapters = deduped
	for i := range chapters {
		chapters[i].Index = i
	}

	if strings.TrimSpace(tocRule.FormatJS) != "" {
		chapters = s.applyFormatJS(book, bookVars, chapters, tocRule.FormatJS)
		for i := range chapters {
			chapters[i].Index = i
		}
	}

	contentChapters := 0
	for i := range chapters {
		if !chapters[i].IsVolume && strings.TrimSpace(chapters[i].URL) != "" {
			contentChapters++
		}
	}
	if contentChapters == 0 {
		return nil, stageErr(StageTOC, s.Source.BookSourceURL, firstFinalURL,
			s.annotateEmptyBodyError(firstFinalURL, firstBody, ErrEmptyTOC))
	}
	book.Variable = encodeVars(bookVars)
	s.rememberBookVars(*book, bookVars)
	return chapters, nil
}

func (s *Session) runPreUpdateJS(ctx context.Context, book *Book, bookVars map[string]string, tocURL string) {
	tocRule := s.Source.RuleTOC
	if tocRule == nil || strings.TrimSpace(tocRule.PreUpdateJS) == "" {
		return
	}
	rc := s.newRuleContext(ctx, tocURL, "", 0)
	rc.Vars.Book = bookVars
	rc.Book = s.bookObjectMap(*book, bookVars)
	// Legado logs preUpdateJs failures and continues with the TOC.
	_, _ = s.Rules.String("@js:"+tocRule.PreUpdateJS, nil, rc)
}

func (s *Session) parseTOCPage(ctx context.Context, tocRule *source.TocRule, listRule, body string, rc *rule.Context, book *Book, bookVars map[string]string) ([]Chapter, error) {
	elements, err := s.Rules.Elements(listRule, body, rc)
	if err != nil {
		return nil, err
	}
	var chapters []Chapter
	for index, element := range elements {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		chapterVars := map[string]string{}
		scope := &rule.Vars{Chapter: chapterVars}
		if bookVars != nil {
			scope.Book = bookVars
		}
		if rc.Vars != nil {
			scope.Rule = rc.Vars.Rule
			scope.SourceKV = rc.Vars.SourceKV
			scope.SourceGet = rc.Vars.SourceGet
			scope.SourceSet = rc.Vars.SourceSet
		}
		itemCtx := *rc
		// Legado setContent(item) makes the current element visible as src.
		itemCtx.Src = element
		itemCtx.Vars = scope
		chapter := Chapter{}
		chapterObj := s.chapterObjectMap(*book, chapter, chapterVars)
		itemCtx.Chapter = chapterObj

		title, err := s.Rules.String(tocRule.ChapterName, element, &itemCtx)
		if err != nil {
			return nil, fmt.Errorf("章节名规则: %w", err)
		}
		title = formatName(title)
		if title == "" {
			if node := tocTitleFallback(element); node != "" {
				title = formatName(node)
			}
		}
		chapter.Title = title
		chapterObj["title"] = title

		chapterURLRaw, err := s.Rules.FirstString(tocRule.ChapterURL, element, &itemCtx)
		if err != nil {
			return nil, fmt.Errorf("章节链接规则: %w", err)
		}
		chapterURLRaw = strings.TrimSpace(chapterURLRaw)
		chapterURL := ""
		if chapterURLRaw != "" && !strings.EqualFold(chapterURLRaw, "javascript:;") {
			chapterURL = resolveReference(rc.Redirect, chapterURLRaw)
			if !isHTTPURL(chapterURL) {
				chapterURL = ""
			}
		}
		chapter.URL = chapterURL
		chapterObj["url"] = chapterURL
		chapterObj["index"] = index

		if strings.TrimSpace(tocRule.IsVolume) != "" {
			value, ruleErr := s.Rules.String(tocRule.IsVolume, element, &itemCtx)
			if ruleErr != nil {
				return nil, fmt.Errorf("卷规则: %w", ruleErr)
			}
			chapter.IsVolume = boolRule(value)
		}
		chapterObj["isVolume"] = chapter.IsVolume
		if chapter.URL == "" {
			if chapter.IsVolume {
				chapter.URL = chapter.Title + fmt.Sprint(index)
				chapterObj["url"] = chapter.URL
			} else if chapterURLRaw == "" {
				// Legado falls back to the page base URL when chapterUrl is
				// missing; javascript-only links remain unusable.
				chapter.URL = rc.BaseURL
				chapterObj["url"] = chapter.URL
			}
		}
		if chapter.Title == "" && chapter.URL == "" {
			continue
		}
		if chapter.Title == "" {
			chapter.Title = fmt.Sprintf("第%d章", len(chapters)+1)
			chapterObj["title"] = chapter.Title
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
		chapter.IsVIP = isVIP
		chapterObj["isVip"] = isVIP
		chapterObj["isPay"] = isVIP
		chapter.Variable = encodeVars(chapterVars)
		s.rememberChapterVars(book.BookURL, chapter.URL, chapter, chapterVars)
		chapters = append(chapters, chapter)
	}
	return chapters, nil
}

func (s *Session) applyFormatJS(book *Book, bookVars map[string]string, chapters []Chapter, formatJS string) []Chapter {
	baseURL := book.TOCURL
	if baseURL == "" {
		baseURL = book.BookURL
	}
	if formatJsChaptersPattern.MatchString(formatJS) {
		// Compatibility with scripts that operate on the whole chapters array
		// (an extension used by some sources). Legado's own formatJs is
		// per-chapter and is handled in the else branch below.
		maps := make([]any, len(chapters))
		for i := range chapters {
			chapterVars := decodeVars(chapters[i].Variable)
			obj := s.chapterObjectMap(*book, chapters[i], chapterVars)
			obj["__origIndex"] = i
			maps[i] = obj
		}
		env := jsenv.Env{
			BaseURL: baseURL,
			Source:  s.sourceMap(),
			Book:    s.bookObjectMap(*book, bookVars),
			Globals: map[string]any{"chapters": maps, "gInt": 0},
		}
		result, captured, err := jsenv.EvalWithGlobals(formatJS, env, "chapters")
		if err != nil {
			return chapters
		}
		next := captured["chapters"]
		if next == nil {
			next = result
		}
		if converted, ok := convertChapterSlice(next, chapters); ok && len(converted) > 0 {
			return converted
		}
		return chapters
	}

	for i := range chapters {
		chapterVars := decodeVars(chapters[i].Variable)
		obj := s.chapterObjectMap(*book, chapters[i], chapterVars)
		env := jsenv.Env{
			BaseURL: baseURL,
			Source:  s.sourceMap(),
			Book:    s.bookObjectMap(*book, bookVars),
			Globals: map[string]any{
				"gInt":    0,
				"index":   i + 1,
				"chapter": obj,
				"title":   chapters[i].Title,
			},
		}
		result, err := jsenv.Eval(formatJS, env)
		if err != nil || result == nil {
			continue
		}
		if text := chapterTitleFromJSResult(result); text != "" {
			chapters[i].Title = text
		}
	}
	return chapters
}

func chapterTitleFromJSResult(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		if v == float64(int64(v)) {
			return fmt.Sprintf("%.0f", v)
		}
		return fmt.Sprint(v)
	case bool:
		return fmt.Sprint(v)
	default:
		return fmt.Sprint(v)
	}
}

func convertChapterSlice(value any, previous []Chapter) ([]Chapter, bool) {
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make([]Chapter, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		chapter := Chapter{}
		if orig, ok := mapInt(obj["__origIndex"]); ok && orig >= 0 && orig < len(previous) {
			chapter = previous[orig]
		}
		if title, ok := obj["title"]; ok {
			chapter.Title = formatName(fmt.Sprint(title))
		}
		if chapterURL, ok := obj["url"]; ok {
			chapter.URL = fmt.Sprint(chapterURL)
		}
		if idx, ok := mapInt(obj["index"]); ok {
			chapter.Index = idx
		}
		if volume, ok := obj["isVolume"].(bool); ok {
			chapter.IsVolume = volume
		}
		if vip, ok := obj["isVip"].(bool); ok {
			chapter.IsVIP = vip
		}
		if chapter.Title == "" && chapter.URL == "" {
			continue
		}
		out = append(out, chapter)
	}
	return out, len(out) > 0
}

func mapInt(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case string:
		var parsed int
		if _, err := fmt.Sscan(v, &parsed); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func tocTitleFallback(element any) string {
	type texter interface{ Text() string }
	if node, ok := element.(texter); ok {
		return node.Text()
	}
	return ""
}

func isHTTPURL(raw string) bool {
	urlPart, _ := splitURLSuffixOptions(strings.TrimSpace(raw))
	parsed, err := url.Parse(urlPart)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func canonicalPageURL(raw string) string {
	urlPart, _ := splitURLSuffixOptions(strings.TrimSpace(raw))
	parsed, err := url.Parse(urlPart)
	if err != nil {
		return raw
	}
	parsed.Fragment = ""
	return parsed.String()
}
