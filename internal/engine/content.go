package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"legado-tui/internal/dom"
	"legado-tui/internal/retrypolicy"
	"legado-tui/internal/rule"
)

const maxContentPages = 40

var imgTagPattern = regexp.MustCompile(`(?i)<img\b`)

// ChapterContent downloads and parses one chapter, including nextContentUrl
// pagination, subContent and the content replace rule.
func (s *Session) ChapterContent(ctx context.Context, book Book, chapter Chapter, nextChapterURL string) (Content, error) {
	contentRule := s.Source.RuleContent
	if contentRule == nil || strings.TrimSpace(contentRule.Content) == "" {
		if contentRule != nil && strings.TrimSpace(contentRule.ContentBatch) != "" {
			return Content{}, stageErr(StageContent, s.Source.BookSourceURL, chapter.URL,
				&rule.UnsupportedError{Feature: "批量正文规则 contentBatch"})
		}
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, chapter.URL, errors.New("书源未配置正文规则"))
	}
	if strings.TrimSpace(contentRule.ImageDecode) != "" {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, chapter.URL,
			&rule.UnsupportedError{Feature: "图片解码规则 imageDecode"})
	}
	if strings.TrimSpace(contentRule.WebJS) != "" {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, chapter.URL,
			&rule.UnsupportedError{Feature: "正文规则包含 webJs（需要浏览器）"})
	}
	if strings.TrimSpace(chapter.URL) == "" {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, "", errors.New("章节没有可下载的地址"))
	}
	if !isHTTPURL(chapter.URL) {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, chapter.URL, fmt.Errorf("章节地址不是 HTTP(S): %s", chapter.URL))
	}

	bookVars := s.bookVarsFor(book)
	chapterVars := s.chapterVarsFor(book.BookURL, chapter.URL, chapter)
	prepare := func(rc *rule.Context) {
		rc.Vars.Book = bookVars
		rc.Vars.Chapter = chapterVars
		rc.Book = s.bookObjectMap(book, bookVars)
		rc.Chapter = s.chapterObjectMap(book, chapter, chapterVars)
		rc.NextChapterURL = nextChapterURL
	}

	firstResponse, firstCtx, err := s.fetchPrepared(ctx, chapter.URL, chapter.URL, "", 1, prepare)
	if err != nil {
		return Content{}, wrapFetchError(StageContent, s.Source.BookSourceURL, chapter.URL, chapter.URL, err)
	}
	firstRequestedURL := firstCtx.BaseURL
	firstFinalURL := firstResponse.URL
	s.prepareContentContext(firstCtx, book, chapter, firstResponse.Body, firstRequestedURL, firstFinalURL, nextChapterURL, bookVars, chapterVars)

	firstFragment, titleOverride, err := s.extractContent(firstResponse.Body, firstRequestedURL, firstFinalURL, firstCtx, chapter.URL)
	if err != nil {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, firstResponse.URL, s.annotateBodyError(firstResponse.URL, firstResponse.Body, err))
	}
	result := Content{
		Pages: []ContentPage{{HTML: firstFragment, BaseURL: firstFinalURL}},
		Title: titleOverride, URL: firstFinalURL,
	}
	firstBody := firstResponse.Body
	firstPageCtx := firstCtx
	firstPageURL := firstFinalURL
	_ = firstPageURL

	currentBody := firstResponse.Body
	currentCtx := firstCtx
	currentURL := firstFinalURL
	currentRequestedURL := firstRequestedURL
	stopNext := canonicalPageURL(nextChapterURL)
	visited := map[string]bool{
		canonicalPageURL(chapter.URL):       true,
		canonicalPageURL(firstRequestedURL): true,
		canonicalPageURL(firstFinalURL):     true,
	}

	nextRule := strings.TrimSpace(contentRule.NextContentURL)
	resolveNextURLs := func(body string, rc *rule.Context, requestedURL, finalURL string) ([]string, error) {
		if nextRule == "" {
			return nil, nil
		}
		values, nextErr := s.Rules.Strings(nextRule, body, rc)
		if nextErr != nil {
			return nil, nextErr
		}
		var out []string
		seen := map[string]bool{}
		base := rc.Redirect
		if base == "" {
			base = finalURL
		}
		for _, value := range values {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			resolved := resolveReference(base, value)
			if resolved == "" || !isHTTPURL(resolved) {
				continue
			}
			key := canonicalPageURL(resolved)
			if visited[key] || seen[key] {
				continue
			}
			if stopNext != "" && key == stopNext {
				continue
			}
			seen[key] = true
			out = append(out, resolved)
		}
		_ = requestedURL
		return out, nil
	}

	firstNext, err := resolveNextURLs(currentBody, currentCtx, currentRequestedURL, currentURL)
	if err != nil {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, currentURL, fmt.Errorf("下一页正文规则: %w", err))
	}

	pagesFetched := 1
	if len(firstNext) > 1 {
		// Multi-URL pagination is fetched concurrently by Legado without
		// recursively requesting next pages of those responses.
		for _, nextURL := range firstNext {
			if err := ctx.Err(); err != nil {
				return Content{}, err
			}
			if pagesFetched >= maxContentPages {
				return Content{}, stageErr(StageContent, s.Source.BookSourceURL, nextURL,
					fmt.Errorf("本章正文分页超过 %d 页上限，已停止以避免不完整正文", maxContentPages))
			}
			nextResponse, nextCtx, fetchErr := s.fetchPrepared(ctx, nextURL, nextURL, "", pagesFetched+1, prepare)
			if fetchErr != nil {
				return Content{}, wrapFetchError(StageContent, s.Source.BookSourceURL, nextURL, nextURL, fetchErr)
			}
			requestedURL := nextCtx.BaseURL
			finalURL := nextResponse.URL
			s.prepareContentContext(nextCtx, book, chapter, nextResponse.Body, requestedURL, finalURL, nextChapterURL, bookVars, chapterVars)
			fragment, _, extractErr := s.extractContent(nextResponse.Body, requestedURL, finalURL, nextCtx, chapter.URL)
			if extractErr != nil {
				return Content{}, stageErr(StageContent, s.Source.BookSourceURL, finalURL, s.annotateBodyError(finalURL, nextResponse.Body, extractErr))
			}
			result.Pages = append(result.Pages, ContentPage{HTML: fragment, BaseURL: finalURL})
			visited[canonicalPageURL(nextURL)] = true
			visited[canonicalPageURL(requestedURL)] = true
			visited[canonicalPageURL(finalURL)] = true
			pagesFetched++
		}
	} else if len(firstNext) == 1 {
		nextURL := firstNext[0]
		for nextURL != "" {
			if err := ctx.Err(); err != nil {
				return Content{}, err
			}
			if pagesFetched >= maxContentPages {
				return Content{}, stageErr(StageContent, s.Source.BookSourceURL, currentURL,
					fmt.Errorf("本章正文分页超过 %d 页上限，已停止以避免不完整正文", maxContentPages))
			}
			nextResponse, nextCtx, fetchErr := s.fetchPrepared(ctx, nextURL, nextURL, "", pagesFetched+1, prepare)
			if fetchErr != nil {
				return Content{}, wrapFetchError(StageContent, s.Source.BookSourceURL, nextURL, nextURL, fetchErr)
			}
			requestedURL := nextCtx.BaseURL
			finalURL := nextResponse.URL
			s.prepareContentContext(nextCtx, book, chapter, nextResponse.Body, requestedURL, finalURL, nextChapterURL, bookVars, chapterVars)
			fragment, _, extractErr := s.extractContent(nextResponse.Body, requestedURL, finalURL, nextCtx, chapter.URL)
			if extractErr != nil {
				return Content{}, stageErr(StageContent, s.Source.BookSourceURL, finalURL, s.annotateBodyError(finalURL, nextResponse.Body, extractErr))
			}
			result.Pages = append(result.Pages, ContentPage{HTML: fragment, BaseURL: finalURL})
			visited[canonicalPageURL(nextURL)] = true
			visited[canonicalPageURL(requestedURL)] = true
			visited[canonicalPageURL(finalURL)] = true
			currentBody = nextResponse.Body
			currentCtx = nextCtx
			currentURL = finalURL
			currentRequestedURL = requestedURL
			result.URL = finalURL
			pagesFetched++

			nextList, nextErr := resolveNextURLs(currentBody, currentCtx, currentRequestedURL, currentURL)
			if nextErr != nil {
				return Content{}, stageErr(StageContent, s.Source.BookSourceURL, currentURL, fmt.Errorf("下一页正文规则: %w", nextErr))
			}
			if len(nextList) == 0 {
				nextURL = ""
			} else {
				nextURL = nextList[0]
			}
		}
	}

	if strings.TrimSpace(contentRule.SubContent) != "" {
		subContent, subErr := s.Rules.String(contentRule.SubContent, firstBody, firstPageCtx)
		if subErr == nil && strings.TrimSpace(subContent) != "" {
			raw := strings.TrimSpace(subContent)
			baseURL := firstPageURL
			if strings.HasPrefix(strings.ToLower(raw), "http") {
				if resp, respCtx, fetchErr := s.fetchPrepared(ctx, raw, raw, "", 1, prepare); fetchErr == nil {
					raw = resp.Body
					baseURL = resp.URL
					_ = respCtx
				} else {
					raw = ""
				}
			}
			if raw != "" {
				result.Pages = append(result.Pages, ContentPage{HTML: raw, BaseURL: baseURL})
			}
		}
	}

	if strings.TrimSpace(contentRule.ReplaceRegex) != "" {
		joined := result.HTML()
		lines := strings.Split(joined, "\n")
		for i := range lines {
			lines[i] = strings.TrimSpace(lines[i])
		}
		joined = strings.Join(lines, "\n")
		replaceCtx := *firstPageCtx
		replaceCtx.Src = firstBody
		replaced, replaceErr := s.Rules.String(contentRule.ReplaceRegex, joined, &replaceCtx)
		if replaceErr != nil {
			return Content{}, stageErr(StageContent, s.Source.BookSourceURL, firstFinalURL,
				retrypolicy.WithKind(retrypolicy.KindPermanent, fmt.Errorf("正文替换规则: %w", replaceErr)))
		}
		if strings.TrimSpace(replaced) == "" {
			// Legado replaces the whole content string; preserve an empty result
			// so the normal empty-content validation below reports it.
			result.Pages = []ContentPage{{HTML: replaced, BaseURL: firstFinalURL}}
		} else {
			result.Pages = []ContentPage{{HTML: replaced, BaseURL: firstFinalURL}}
		}
	}

	chapter.Variable = encodeVars(chapterVars)
	s.rememberBookVars(book, bookVars)
	s.rememberChapterVars(book.BookURL, chapter.URL, chapter, chapterVars)

	html := result.HTML()
	if strings.TrimSpace(html) == "" ||
		(dom.ParagraphText(html, result.URL) == "" && !imgTagPattern.MatchString(html)) {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, result.URL,
			s.annotateEmptyBodyError(result.URL, currentBody, ErrEmptyContent))
	}
	return result, nil
}

func (s *Session) prepareContentContext(rc *rule.Context, book Book, chapter Chapter, body, baseURL, redirectURL, nextChapterURL string, bookVars, chapterVars map[string]string) {
	rc.Book = s.bookObjectMap(book, bookVars)
	rc.Chapter = s.chapterObjectMap(book, chapter, chapterVars)
	rc.Src = body
	rc.BaseURL = baseURL
	rc.Redirect = redirectURL
	rc.NextChapterURL = nextChapterURL
	rc.FromBookInfo = false
	if rc.Vars == nil {
		rc.Vars = &rule.Vars{}
	}
	rc.Vars.Book = bookVars
	rc.Vars.Chapter = chapterVars
}

func (s *Session) extractContent(body, baseURL, redirectURL string, rc *rule.Context, chapterURL string) (string, string, error) {
	contentRule := s.Source.RuleContent
	evalCtx := *rc
	evalCtx.BaseURL = baseURL
	evalCtx.Redirect = redirectURL
	evalCtx.Src = body
	contentCtx := evalCtx
	contentCtx.NoUnescape = true
	fragment, err := s.Rules.String(contentRule.Content, body, &contentCtx)
	if err != nil {
		return "", "", retrypolicy.WithKind(retrypolicy.KindPermanent, fmt.Errorf("正文规则: %w", err))
	}
	if strings.TrimSpace(fragment) == "" {
		return "", "", retrypolicy.WithKind(retrypolicy.KindContent, fmt.Errorf("正文规则未取到内容: %s", redirectURL))
	}
	titleOverride := ""
	if strings.TrimSpace(contentRule.Title) != "" {
		title, titleErr := s.Rules.String(contentRule.Title, body, &evalCtx)
		if titleErr != nil {
			return "", "", retrypolicy.WithKind(retrypolicy.KindPermanent, fmt.Errorf("正文标题规则: %w", titleErr))
		}
		titleOverride = formatName(title)
	}
	return fragment, titleOverride, nil
}
